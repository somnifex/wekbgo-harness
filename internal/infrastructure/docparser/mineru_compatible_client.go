package docparser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/models/limiter"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
	"image"
	_ "image/jpeg"
	"image/png"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const MinerUCompatibleEngineName = "mineru_compatible"

type mcEngine struct{}

func (mcEngine) Name() string        { return MinerUCompatibleEngineName }
func (mcEngine) Description() string { return "MinerU Compatible" }
func (mcEngine) FileTypes(_ bool) []string {
	a := []string{"png", "jpg", "jpeg"}
	if mcPreflight("pdf", false) == nil {
		a = append(a, "pdf")
	}
	return a
}
func mcPreflight(ft string, isURL bool) error {
	if !isURL {
		switch ft {
		case "png", "jpg", "jpeg":
			return nil
		case "pdf":
			for _, exe := range []string{"pdfinfo", "pdftoppm"} {
				if _, err := exec.LookPath(exe); err != nil {
					return errors.New("缺少 poppler-utils")
				}
			}
			return nil
		}
	}
	return errors.New("MinerU Compatible 仅接受 PDF、PNG、JPEG 文件")
}
func MinerUCompatibleEndpoint(raw string) (string, error) {
	u, e := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if e != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("模型服务地址无效")
	}
	u.Path = strings.TrimSuffix(u.Path, "/chat/completions")
	if !strings.HasSuffix(u.Path, "/v1") {
		u.Path += "/v1"
	}
	u.Path += "/chat/completions"
	return u.String(), nil
}
func (mcEngine) CheckAvailable(_ bool, o map[string]string) (bool, string) {
	if _, err := MinerUCompatibleEndpoint(o["mineru_compatible_base_url"]); err != nil {
		return false, err.Error()
	}
	if strings.TrimSpace(o["mineru_compatible_model"]) == "" || o["mineru_compatible_configured"] != "true" {
		return false, "缺少模型或密钥"
	}
	return true, ""
}
func (e mcEngine) NewReader(_ context.Context, d ReaderDeps) (interfaces.DocReader, error) {
	if ok, why := e.CheckAvailable(false, d.Overrides); !ok {
		return nil, errors.New(why)
	}
	endpoint, _ := MinerUCompatibleEndpoint(d.Overrides["mineru_compatible_base_url"])
	if strings.TrimSpace(d.MinerUCompatibleKey) == "" || validateMinerUOutboundURL(endpoint) != nil {
		return nil, errors.New("模型配置不可用")
	}
	insecure := parseBoolOr(d.Overrides["mineru_insecure_tls"], os.Getenv("WEKBGO_MINERU_INSECURE_TLS") == "true")
	client := minerUServiceClient(utils.SSRFSafeHTTPClientConfig{Timeout: 120 * time.Second, SameOriginRedirectsOnly: true}, insecure)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &mcReader{endpoint: endpoint, model: d.Overrides["mineru_compatible_model"], key: d.MinerUCompatibleKey, client: client, beforeInference: d.BeforeInference}, nil
}

type mcReader struct {
	beforeInference      func(page int) error
	page                 int
	endpoint, model, key string
	client               *http.Client
}

const mcText = "\nText Recognition:"
const mcDetect = "\nLayout Detection:"

func (c *mcReader) predict(ctx context.Context, img image.Image, prompt string) (string, error) {
	release := limiter.GateResource(ctx, fmt.Sprintf("mineru:infer:%x", sha256.Sum256([]byte(c.endpoint))), 4)
	defer release()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	var pngData bytes.Buffer
	if e := png.Encode(&pngData, img); e != nil {
		return "", e
	}
	if pngData.Len() > 20<<20 {
		return "", errors.New("推理图片超过预算")
	}
	parts := []any{map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData.Bytes())}}, map[string]string{"type": "text", "text": prompt}}
	body, e := json.Marshal(map[string]any{"model": c.model, "temperature": 0, "skip_special_tokens": false, "max_tokens": 4096, "messages": []any{map[string]string{"role": "system", "content": "You are a helpful assistant."}, map[string]any{"role": "user", "content": parts}}})
	if e != nil {
		return "", e
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if e != nil {
		return "", errors.New("请求配置无效")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.key)
	if c.beforeInference != nil {
		if err := c.beforeInference(c.page); err != nil {
			return "", err
		}
	}
	resp, e := c.client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", errors.New("MinerU 推理请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("MinerU HTTP %d", resp.StatusCode)
	}
	data, e := readCapped(resp.Body, 1<<20)
	if e != nil {
		return "", errors.New("模型响应读取失败或超限")
	}
	var result struct {
		Choices []struct {
			Finish  string `json:"finish_reason"`
			Message struct{ Content string }
		}
	}
	if json.Unmarshal(data, &result) != nil || len(result.Choices) != 1 || result.Choices[0].Finish != "stop" || strings.TrimSpace(result.Choices[0].Message.Content) == "" {
		return "", errors.New("模型响应为空、截断或不完整")
	}
	return result.Choices[0].Message.Content, nil
}

var mcPageCount = regexp.MustCompile(`(?m)^Pages:[ \t]+([0-9]+)\s*$`)

func mcPages(ctx context.Context, req *types.ReadRequest, visit func(int, image.Image) error) error {
	if e := mcPreflight(req.FileType, req.URL != ""); e != nil {
		return e
	}
	if req.FileType != "pdf" {
		cfg, format, e := image.DecodeConfig(bytes.NewReader(req.FileContent))
		if e != nil || (format != "png" && format != "jpeg") || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 16000000 {
			return errors.New("图片格式或尺寸无效")
		}
		im, _, e := image.Decode(bytes.NewReader(req.FileContent))
		if e != nil {
			return e
		}
		return visit(1, im)
	}
	dir, err := os.MkdirTemp("", "mc-pdf-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "input.pdf")
	if err = os.WriteFile(input, req.FileContent, 0600); err != nil {
		return err
	}
	run := func(maxBytes int64, tool string, args ...string) ([]byte, error) {
		child, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		cmd := exec.CommandContext(child, tool, args...)
		stdout, e := cmd.StdoutPipe()
		if e != nil {
			return nil, e
		}
		if e = cmd.Start(); e != nil {
			return nil, e
		}
		data, e := readCapped(stdout, maxBytes)
		if e != nil {
			cancel()
		}
		err := cmd.Wait()
		if e != nil || err != nil {
			return nil, errors.New("PDF 检查或渲染失败")
		}
		return data, nil
	}
	info, e := run(1<<20, "pdfinfo", input)
	if e != nil {
		return e
	}
	matches := mcPageCount.FindAllSubmatch(info, 2)
	if len(matches) != 1 {
		return errors.New("无法读取 PDF 页数")
	}
	n, e := strconv.Atoi(string(matches[0][1]))
	if e != nil || n < 1 || n > 200 {
		return errors.New("单次 MinerU 解析支持 1 至 200 页 PDF")
	}
	for i := 1; i <= n; i++ {
		p := strconv.Itoa(i)
		data, e := run(20<<20, "pdftoppm", "-f", p, "-l", p, "-singlefile", "-cropbox", "-scale-to", "2000", "-png", input)
		if e != nil {
			return e
		}
		im, e := png.Decode(bytes.NewReader(data))
		if e != nil {
			return e
		}
		if e = visit(i, im); e != nil {
			return e
		}
	}
	return nil
}
