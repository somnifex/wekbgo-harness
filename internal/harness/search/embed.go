package search

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	vec "github.com/asg017/sqlite-vec-go-bindings/cgo"
)

type model struct {
	budget                                      tokenBudget
	provider, endpoint, name, key, pkg, profile string
	rankURL, rankName, rankKey                  string
}

func fromEnv() (model, error) {
	get := os.Getenv
	m := model{provider: get("WEKBGO_EMBEDDING_PROVIDER"), endpoint: get("WEKBGO_EMBEDDING_URL"), name: get("WEKBGO_EMBEDDING_MODEL"), key: get("WEKBGO_EMBEDDING_KEY"), pkg: get("WEKBGO_EMBEDDING_PACKAGE"), rankURL: get("WEKBGO_RERANK_URL"), rankName: get("WEKBGO_RERANK_MODEL"), rankKey: get("WEKBGO_RERANK_KEY")}
	switch m.provider {
	case "", "local":
		m.provider = "local"
		m.name = "feature-hash-v1"
		m.endpoint = ""
		if m.pkg != "" {
			pin := get("WEKBGO_EMBEDDING_MANIFEST_SHA256")
			if dir, digest, ok := strings.Cut(m.pkg, "#sha256="); ok {
				m.pkg, pin = dir, digest
			}
			digest, err := verifyPackage(m.pkg, pin)
			if err != nil {
				return m, err
			}
			m.name = digest
		}
	case "openai", "ollama":
		var err error
		m.budget, err = loadBudget()
		if err != nil {
			return m, err
		}
		suffix := "/embeddings"
		if m.provider == "ollama" {
			suffix = "/api/embed"
			if m.endpoint == "" {
				m.endpoint = "http://127.0.0.1:11434"
			}
		}
		if m.endpoint == "" || m.name == "" {
			return m, errors.New("请配置嵌入服务地址与模型")
		}
		m.endpoint = strings.TrimRight(m.endpoint, "/")
		if !strings.HasSuffix(m.endpoint, suffix) {
			m.endpoint += suffix
		}
	default:
		return m, errors.New("不支持的嵌入方式")
	}
	m.profile = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{"harness-v1-cjk-cosine", m.provider, m.name, m.endpoint, get("WEKBGO_EMBEDDING_REVISION")}, "\x00"))))
	if m.budget.file != "" {
		m.profile = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{m.profile, m.budget.digest, m.budget.limit, m.budget.queryPrefix}, "\x00"))))
	}
	return m, nil
}

// Signed feature hashing keeps offline retrieval deterministic. This vectorizer
// encodes lexical similarity only. Learned semantic models use ONNX or an API.
func localVector(text string) []float32 {
	v := make([]float32, 1024)
	words := terms(text, false)
	if len(words) == 0 {
		words = []string{text}
	}
	for _, word := range words {
		h := fnv.New32a()
		_, _ = h.Write([]byte(word))
		x := h.Sum32()
		sign := float32(1)
		if x&0x80000000 != 0 {
			sign = -1
		}
		v[x%uint32(len(v))] += sign
	}
	// 短文本中的特征可能恰好相消，仅在本地编码时用整段文本回退。
	nonzero := false
	for i, x := range v {
		if x != 0 {
			nonzero = true
			v[i] = float32(math.Asinh(float64(x)))
		}
	}
	if !nonzero {
		h := fnv.New32a()
		_, _ = h.Write([]byte(text))
		v[h.Sum32()%uint32(len(v))] = 1
	}
	return v
}
func encode(v []float32, dim int) ([]byte, error) {
	if len(v) < 1 || len(v) > 8192 || dim > 0 && len(v) != dim {
		return nil, errors.New("向量维度无效或模型已变更，请重建索引")
	}
	norm := 0.0
	for _, x := range v {
		norm += float64(x) * float64(x)
	}
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil, errors.New("模型返回无效向量")
	}
	norm = math.Sqrt(norm)
	for i, x := range v {
		v[i] = float32(float64(x) / norm)
	}
	return vec.SerializeFloat32(v)
}

var client = &http.Client{Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func post(ctx context.Context, address, key string, data, out any) error {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("模型地址无效")
	}
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, "POST", address, bytes.NewReader(body))
		if err != nil {
			return errors.New("模型地址无效")
		}
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		res, err := client.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt < 2 {
				continue
			}
			return errors.New("模型服务连接失败")
		}
		if res.StatusCode < 200 || res.StatusCode > 299 {
			res.Body.Close()
			if attempt < 2 && (res.StatusCode == 429 || res.StatusCode >= 500) {
				continue
			}
			return fmt.Errorf("模型服务 HTTP %d", res.StatusCode)
		}
		const capBytes = 16 << 20
		buf, e := io.ReadAll(io.LimitReader(res.Body, capBytes+1))
		res.Body.Close()
		if e != nil || len(buf) > capBytes || json.Unmarshal(buf, out) != nil {
			return errors.New("模型响应无效或超出限制")
		}
		return nil
	}
	return errors.New("模型重试次数已耗尽")
}
func (m model) embed(ctx context.Context, inputs []string) ([][]float32, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	n := len(inputs)
	if n == 0 {
		return nil, nil
	}
	vectors := make([][]float32, n)
	if m.provider == "local" {
		if m.pkg != "" {
			return onnx(ctx, m.pkg, inputs)
		}
		for i, input := range inputs {
			vectors[i] = localVector(input)
		}
		return vectors, nil
	}
	req := map[string]any{"model": m.name, "input": inputs}
	if m.provider == "ollama" {
		req["truncate"] = false
		var out struct{ Embeddings [][]float32 }
		if e := post(ctx, m.endpoint, m.key, req, &out); e != nil {
			return nil, e
		}
		if len(out.Embeddings) != n {
			return nil, errors.New("模型返回的向量数量不符（Ollama）")
		}
		return out.Embeddings, nil
	}
	var out struct {
		Data []struct {
			Index     *int
			Embedding []float32
		}
	}
	if e := post(ctx, m.endpoint, m.key, req, &out); e != nil {
		return nil, e
	}
	if len(out.Data) != n {
		return nil, errors.New("嵌入向量数量不符")
	}
	for _, it := range out.Data {
		if it.Index == nil || *it.Index < 0 || *it.Index >= n || vectors[*it.Index] != nil || len(it.Embedding) == 0 {
			return nil, errors.New("嵌入向量序号或内容无效")
		}
		vectors[*it.Index] = it.Embedding
	}
	return vectors, nil
}
func (m model) rerank(ctx context.Context, query string, hits []Hit) ([]Hit, error) {
	n := min(30, len(hits))
	if n == 0 || m.rankURL == "" {
		return hits, nil
	}
	docs := make([]string, n)
	for i, h := range hits[:n] {
		docs[i] = h.Snippet
	}
	req := map[string]any{"query": query, "documents": docs, "model": m.rankName, "top_n": n}
	var out struct {
		Results []struct {
			Index *int
			Score *float64 `json:"relevance_score"`
		}
	}
	if err := post(ctx, m.rankURL, m.rankKey, req, &out); err != nil {
		return nil, err
	}
	if len(out.Results) != n {
		return nil, errors.New("重排结果不完整")
	}
	// 给融合结果里最靠前的关键词证据保留一个位置，避免设备编号和短实体被重排完全挤出。
	lexical := slices.IndexFunc(hits[:n], func(h Hit) bool { return slices.Contains(h.Channels, "keyword") })
	reordered := make([]Hit, 0, len(hits))
	seen := map[int]bool{}
	for _, r := range out.Results {
		if r.Index == nil || *r.Index < 0 || *r.Index >= n || seen[*r.Index] || r.Score == nil {
			return nil, errors.New("重排结果无效")
		}
		seen[*r.Index] = true
		h := hits[*r.Index]
		h.Score = *r.Score
		h.Channels = append(h.Channels, "rerank")
		if *r.Index == lexical && len(reordered) > 1 {
			reordered = slices.Insert(reordered, 1, h)
		} else {
			reordered = append(reordered, h)
		}
	}
	return append(reordered, hits[n:]...), nil
}
