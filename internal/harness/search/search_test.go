package search

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func openTest(t *testing.T, p string) *Index {
	t.Helper()
	x, e := Open(p)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { x.Close() })
	return x
}
func setup(t *testing.T) *Index {
	t.Helper()
	for _, k := range []string{"WEKBGO_EMBEDDING_PROVIDER", "WEKBGO_EMBEDDING_PACKAGE", "WEKBGO_RERANK_URL"} {
		t.Setenv(k, "")
	}
	return openTest(t, filepath.Join(t.TempDir(), "中文 % #.db"))
}
func sample(p, text string) Document {
	return Document{Path: p, Revision: "r1", Title: "测试", Tags: []string{"样本"}, Pages: []Page{{Page: 1, Text: text, Sheet: "清单"}, {Page: 3, Review: true, Text: "财务未确认"}}}
}
func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestScopedHybrid(t *testing.T) {
	x := setup(t)
	c := t.Context()
	d := sample("A/年报.md", "# 结果\r\n## 金额\r\n净利润 500 万元")
	must(t, x.Rebuild(c, []Document{d, sample("AB/年报.md", "净利润 净利润")}))
	must(t, x.Upsert(c, d))
	r, e := x.Search(c, Query{Query: "利润", Folder: "A", Tag: "样本", Extensions: []string{"利润", "净利"}})
	must(t, e)
	if len(r.Results) != 1 {
		t.Fatal(r)
	}
	h := r.Results[0]
	if h.Path != d.Path || h.Page != 1 || h.Heading != "结果 / 金额" || h.Sheet != "清单" || !slices.Contains(h.Channels, "keyword") || !slices.Contains(h.Channels, "vector") || h.StartLine != 2 || h.EndLine != 3 {
		t.Fatal(h)
	}
	for _, q := range []Query{{Query: "润", Folder: "A", KeywordsOnly: true}, {Query: "利润", Folder: "%"}, {Query: "利润", Tag: "另一个"}, {Query: "未确认", KeywordsOnly: true}} {
		r, e = x.Search(c, q)
		must(t, e)
		if (q.Query == "润") != (len(r.Results) > 0) {
			t.Fatal(q, r)
		}
	}
}

func TestExactPhraseAcrossPunctuationAndCandidateLimit(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	query := "well, flow rate; which were agreed"
	docs := make([]Document, 0, 90)
	for i := range 80 {
		// Each term is frequent in the decoys, but the precise consecutive sequence is absent.
		body := strings.Repeat("well flow rate agreed which rate flow well ", 24) + fmt.Sprint(i)
		docs = append(docs, Document{Path: fmt.Sprintf("Archive/%03d.md", i), Revision: "r1", Title: "Archive", Pages: []Page{{Page: 1, Text: body}}})
	}
	docs = append(docs, Document{Path: "Reports/target.md", Revision: "r1", Title: "Target", Pages: []Page{{Page: 22, Text: "well, flow rate; which were agreed"}}})
	must(t, x.Rebuild(ctx, docs))
	for _, folder := range []string{"", "Reports"} {
		for _, keywordOnly := range []bool{true, false} {
			r, err := x.Search(ctx, Query{Query: query, Folder: folder, KeywordsOnly: keywordOnly, Limit: 10})
			must(t, err)
			if len(r.Results) == 0 {
				t.Fatalf("folder %q keywordOnly=%v returned no results", folder, keywordOnly)
			}
			if h := r.Results[0]; h.Path != "Reports/target.md" || h.Page != 22 {
				t.Fatalf("exact phrase lost across punctuation or candidate limit in folder %q keywordOnly=%v: %#v", folder, keywordOnly, r.Results)
			}
		}
	}
	r, err := x.Search(ctx, Query{Query: query, Folder: "Archive", KeywordsOnly: true, Limit: 10})
	must(t, err)
	for _, h := range r.Results {
		if h.Path == "Reports/target.md" {
			t.Fatalf("folder filter leaked exact phrase: %#v", r.Results)
		}
	}
}
func TestPublishAndRollback(t *testing.T) {
	x := setup(t)
	c := t.Context()
	d := sample("A.md", "三元乙丙")
	must(t, x.Upsert(c, d))
	newDoc := sample("B.md", "三元乙丙")
	if x.Rebuild(c, []Document{newDoc, newDoc}) == nil {
		t.Fatal("重复路径应当拒绝")
	}
	v, e := x.Versions(c)
	must(t, e)
	if len(v) != 1 || v[d.Path] != "r1" {
		t.Fatal(v)
	}
	d.Revision = "r2"
	d.Pages[0].Text = "新内容"
	must(t, x.Upsert(c, d))
	res, e := x.Search(c, Query{Query: "三元乙丙", KeywordsOnly: true})
	must(t, e)
	if len(res.Results) > 0 {
		t.Fatal(res)
	}
	must(t, x.Remove(c, d.Path))
	must(t, x.Remove(c, d.Path))
	stats, e := x.Inspect(c)
	must(t, e)
	if stats["orphans"] != 0 || stats["chunks"] != 0 {
		t.Fatal(stats)
	}
	must(t, x.Rebuild(c, nil))
	must(t, x.Upsert(c, newDoc))
}

// 仅限制临时数据库的页数，在备份当前代时由 SQLite 实际触发 SQLITE_FULL。
func TestRebuildOutOfSpace(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	x.db.SetMaxOpenConns(1)
	old := sample("A.md", "计量泵校准")
	must(t, x.Rebuild(ctx, []Document{old}))
	var pages, maxPages int
	must(t, x.db.QueryRow("PRAGMA page_count").Scan(&pages))
	must(t, x.db.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", pages)).Scan(&maxPages))
	if maxPages != pages {
		t.Fatal(maxPages, pages)
	}
	next := sample("B.md", "变送器")
	err := x.Rebuild(ctx, []Document{next})
	if !IsFull(err) {
		t.Fatalf("预期容量不足，实际 %v", err)
	}
	x.db.SetMaxOpenConns(3)
	hits, err := x.Search(ctx, Query{Query: "计量泵"})
	must(t, err)
	if len(hits.Results) != 1 || hits.Results[0].Path != old.Path || !slices.Contains(hits.Results[0].Channels, "vector") {
		t.Fatal(hits)
	}
	_, err = x.db.Exec("PRAGMA max_page_count=100000")
	must(t, err)
	must(t, x.Rebuild(ctx, []Document{next}))
	versions, err := x.Versions(ctx)
	must(t, err)
	if len(versions) != 1 || versions[next.Path] != next.Revision {
		t.Fatal(versions)
	}
}

// 两代均已存在时，第三次发布容量不足，回滚后两个版本都应可读。
func TestFullPreservesTwoGenerations(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	x.db.SetMaxOpenConns(1)
	prior := sample("old.md", "上代记录")
	current := sample("current.md", "校准证书")
	must(t, x.Rebuild(ctx, []Document{prior}))
	must(t, x.Rebuild(ctx, []Document{current}))
	previous := func() (string, [32]byte) {
		t.Helper()
		var body string
		var embedding []byte
		must(t, x.db.QueryRow("SELECT body, embedding FROM previous_lex JOIN previous_ann ON previous_lex.rowid=previous_ann.rowid").Scan(&body, &embedding))
		if body == "" || len(embedding) != 1024*4 {
			t.Fatal("上一代索引不完整")
		}
		return body, sha256.Sum256(embedding)
	}
	words, vector := previous()
	var pages, limit int
	must(t, x.db.QueryRow("PRAGMA page_count").Scan(&pages))
	must(t, x.db.QueryRow(fmt.Sprintf("PRAGMA max_page_count=%d", pages)).Scan(&limit))
	if limit != pages {
		t.Fatal(limit, pages)
	}
	if err := x.Rebuild(ctx, evaluationCorpus()); !IsFull(err) {
		t.Fatalf("重建未触发容量不足 %v", err)
	}
	hits, err := x.Search(ctx, Query{Query: "校准证书"})
	must(t, err)
	if len(hits.Results) != 1 || hits.Results[0].Path != current.Path || !slices.Contains(hits.Results[0].Channels, "vector") {
		t.Fatal(hits)
	}
	if body, digest := previous(); body != words || digest != vector {
		t.Fatal("容量不足时上一代词元或向量被修改")
	}
	_, err = x.db.Exec("PRAGMA max_page_count=100000")
	must(t, err)
	must(t, x.Rollback(ctx, []Document{current}))
	versions, err := x.Versions(ctx)
	must(t, err)
	if len(versions) != 1 || versions[current.Path] != current.Revision {
		t.Fatal(versions)
	}
}

func TestModelChange(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	d := sample("A.md", "配方")
	must(t, x.Upsert(ctx, d))
	x.m.profile = "different"
	v, e := x.Versions(ctx)
	must(t, e)
	if len(v) != 0 {
		t.Fatal(v)
	}
	if _, e = x.Search(ctx, Query{Query: "配方"}); !errors.Is(e, ErrProfile) {
		t.Fatal(e)
	}
	must(t, x.Rebuild(ctx, []Document{d}))
	r, e := x.Search(ctx, Query{Query: "配方"})
	must(t, e)
	if len(r.Results) == 0 {
		t.Fatal(r)
	}
}
func TestBadVectors(t *testing.T) {
	for _, v := range [][]float32{nil, {0, 0}, {float32(math.NaN()), 1}, {float32(math.Inf(1)), 1}, {1, 2, 3}} {
		if _, e := encode(v, 2); e == nil {
			t.Fatal(v)
		}
	}
}
func TestCompatible(t *testing.T) {
	x := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Input     []string
			Documents []string
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		switch r.URL.Path {
		case "/v1/embeddings":
			var data []map[string]any
			for i := len(body.Input) - 1; i >= 0; i-- {
				v := []int{1, 0}
				if strings.Contains(body.Input[i], "燃烧") || strings.Contains(body.Input[i], "火灾") {
					v = []int{0, 1}
				}
				data = append(data, map[string]any{"embedding": v, "index": i})
			}
			json.NewEncoder(w).Encode(map[string]any{"data": data})
		case "/api/embed":
			fmt.Fprint(w, `{"embeddings":[[0.2,0.8]]}`)
		case "/rank":
			fmt.Fprint(w, `{"results":[{"index":99,"relevance_score":1}]}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	ctx := t.Context()
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "openai")
	t.Setenv("WEKBGO_EMBEDDING_URL", srv.URL+"/v1")
	t.Setenv("WEKBGO_EMBEDDING_MODEL", "semantic")
	t.Setenv("WEKBGO_RERANK_URL", srv.URL+"/rank")
	m, e := fromEnv()
	must(t, e)
	x.m = m
	d := sample("事故.pdf", "燃烧")
	d.Pages = append(d.Pages, Page{Text: "机械故障", Page: 2})
	must(t, x.Upsert(ctx, d))
	r, e := x.Search(ctx, Query{Query: "火灾"})
	must(t, e)
	if len(r.Results) != 1 || r.Results[0].Page != 1 || r.Warning == "" || !slices.Equal(r.Results[0].Channels, []string{"vector"}) {
		t.Fatal(r)
	}
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "ollama")
	t.Setenv("WEKBGO_EMBEDDING_URL", srv.URL)
	m, e = fromEnv()
	must(t, e)
	v, e := m.embed(ctx, []string{"火灾"})
	must(t, e)
	if len(v) != 1 || v[0][1] != .8 {
		t.Fatal(v)
	}
}
func TestCancelAndFence(t *testing.T) {
	x := setup(t)
	d := sample("报告.md", "# 标题\n~~~\n## 源码\n~~~\n"+strings.Repeat("中文😃", 800))
	cs, e := split(d)
	must(t, e)
	var s string
	for _, v := range cs {
		if v.Heading != "标题" || v.End-v.Start > chunkRunes {
			t.Fatal(v)
		}
		s += v.Snippet
	}
	if s != d.Pages[0].Text {
		t.Fatal("片段丢失")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if e = x.Upsert(ctx, d); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestHighDimensionReopen(t *testing.T) {
	x := setup(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		vec := make([]float32, 4096)
		vec[4070] = 1
		json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"index": 0, "embedding": vec}}})
	}))
	defer srv.Close()
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "openai")
	t.Setenv("WEKBGO_EMBEDDING_URL", srv.URL+"/v1/embeddings")
	t.Setenv("WEKBGO_EMBEDDING_MODEL", "large")
	p := filepath.Join(t.TempDir(), "index.sqlite")
	db := openTest(t, p)
	ctx := t.Context()
	must(t, db.Upsert(ctx, sample("同名.md", "学术论文")))
	must(t, db.Close())
	must(t, x.Upsert(ctx, sample("同名.md", "本地副本")))
	db = openTest(t, p)
	stats, e := db.Inspect(ctx)
	must(t, e)
	if stats["dimension"] != 4096 {
		t.Fatal(stats)
	}
	r, e := db.Search(ctx, Query{Query: "学术"})
	must(t, e)
	if len(r.Results) != 1 || r.Results[0].Snippet != "学术论文" {
		t.Fatal(r)
	}
}

func TestOfflineManifest(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{}
	for _, name := range []string{"model.onnx", "tokenizer.json", "LICENSE"} {
		must(t, os.WriteFile(filepath.Join(root, name), []byte(name), 0600))
		files[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
	}
	raw, e := json.Marshal(files)
	must(t, e)
	must(t, os.WriteFile(filepath.Join(root, "manifest.json"), raw, 0600))
	pin := fmt.Sprintf("%x", sha256.Sum256(raw))
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "local")
	t.Setenv("WEKBGO_EMBEDDING_PACKAGE", root+"#sha256="+pin)
	m, e := fromEnv()
	must(t, e)
	if m.name != pin || m.pkg != root {
		t.Fatal("wrong package")
	}
	must(t, os.WriteFile(filepath.Join(root, "LICENSE"), []byte("changed"), 0600))
	if _, e = fromEnv(); e == nil {
		t.Fatal("inconsistent package")
	}
}

func TestRedactedErrorAndNoRedirect(t *testing.T) {
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("不应发生跨站转发") }))
	defer remote.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/deny" {
			http.Error(w, r.Header.Get("Authorization"), http.StatusUnauthorized)
			return
		}
		http.Redirect(w, r, remote.URL, http.StatusTemporaryRedirect)
	}))
	defer server.Close()
	for _, suffix := range []string{"/deny", "/redirect"} {
		if err := post(t.Context(), server.URL+suffix, "secret", nil, nil); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal(err)
		}
	}
}

func TestResumeBuild(t *testing.T) {
	x := setup(t)
	ctx := t.Context()
	old := sample("旧文.md", "旧版本")
	must(t, x.Upsert(ctx, old))
	oldModel := x.m
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 2 {
			w.WriteHeader(400)
			return
		}
		fmt.Fprint(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
	}))
	defer server.Close()
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "openai")
	t.Setenv("WEKBGO_EMBEDDING_URL", server.URL)
	t.Setenv("WEKBGO_EMBEDDING_MODEL", "new")
	m, e := fromEnv()
	must(t, e)
	x.m = m
	docs := []Document{sample("1.md", "第一个文档"), sample("2.md", "第二个文档")}
	if x.Rebuild(ctx, docs) == nil {
		t.Fatal("未完成的批次应拒绝发布")
	}
	x.m = oldModel
	r, e := x.Search(ctx, Query{Query: "旧版本"})
	must(t, e)
	if len(r.Results) != 1 {
		t.Fatal(r)
	}
	x.m = m
	must(t, x.Rebuild(ctx, docs))
	if calls.Load() != 3 {
		t.Fatal("已完成的批次未能复用")
	}
	var n int
	must(t, x.db.QueryRow("SELECT count(*) FROM build_cache").Scan(&n))
	if n != 0 {
		t.Fatal("暂存向量未清理")
	}
}

func TestWriterCancellationAndPool(t *testing.T) {
	x := setup(t)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	started := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- x.RebuildFrom(ctx, func(ctx context.Context) ([]Document, error) { close(started); <-ctx.Done(); return nil, ctx.Err() })
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("未进入重建")
	}
	waiting, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	removed := make(chan error, 1)
	go func() { removed <- x.Remove(waiting, "a.md") }()
	select {
	case err := <-removed:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		stop()
		<-done
		<-removed
		t.Fatal("写锁等待未响应取消")
	}
	stop()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	must(t, x.Upsert(t.Context(), sample("a.md", "测试记录")))
	for range 30 {
		_, err := x.Search(t.Context(), Query{Query: "测试"})
		must(t, err)
		_, err = x.Inspect(t.Context())
		must(t, err)
		if stats := x.db.Stats(); stats.InUse != 0 {
			t.Fatal("查询后仍占用连接", stats)
		}
	}
	must(t, x.Close())
	if stats := x.db.Stats(); stats.OpenConnections != 0 {
		t.Fatal("关闭后仍有连接", stats)
	}
}
