package parser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

type Layout struct {
	Page, Width, Height int
	Unit                string
	Blocks              []struct {
		Kind, Rotation string
		Box            []float64
		Confidence     *float64
	}
}

func (v Layout) normalize(page int, size image.Point) (string, error) {
	if v.Page != page || v.Width != size.X || v.Height != size.Y || size.X <= 0 || size.Y <= 0 || len(v.Blocks) > 256 {
		return "", ErrFormat
	}
	if len(v.Blocks) == 0 {
		return "", fmt.Errorf("未检测到可靠的版面区域，%w", ErrReview)
	}
	var b strings.Builder
	seen := map[[4]int]bool{}
	for _, block := range v.Blocks {
		if len(block.Box) != 4 || block.Confidence != nil && (*block.Confidence < 0.5 || *block.Confidence > 1) {
			return "", ErrReview
		}
		switch block.Kind {
		case "title", "text", "paragraph_title", "table", "equation", "chart", "image", "caption", "footnote", "list_item", "code":
		default:
			return "", ErrFormat
		}
		rotation := block.Rotation
		switch rotation {
		case "":
			rotation = "up"
		case "left", "right", "down", "up":
		default:
			return "", ErrFormat
		}
		var box [4]int
		for i, x := range block.Box {
			switch v.Unit {
			case "pixel":
				x /= float64([]int{size.X, size.Y}[i%2])
			case "normalized":
			default:
				return "", ErrFormat
			}
			if x < 0 || x > 1 {
				return "", ErrFormat
			}
			box[i] = int(math.Round(x * 1000))
		}
		if box[0] >= box[2] || box[1] >= box[3] || seen[box] {
			return "", ErrFormat
		}
		seen[box] = true
		fmt.Fprintf(&b, "<|box_start|>%d %d %d %d<|box_end|><|ref_start|>%s<|ref_end|><|rotate_%s|>", box[0], box[1], box[2], box[3], block.Kind, rotation)
	}
	return b.String(), nil
}

type layoutContextKey struct{}

func WithLayout(ctx context.Context, values []Layout) context.Context {
	return context.WithValue(ctx, layoutContextKey{}, values)
}
func layoutContext(ctx context.Context, mode string, page int, reserve func(int) error) context.Context {
	if mode == "" || mode == "auto" || mode == "native" {
		return ctx
	}
	return docparser.WithLayoutDetector(ctx, func(ctx context.Context, n int, im image.Image) (string, error) {
		if page > 0 {
			n = page
		}
		size := im.Bounds().Size()
		switch mode {
		case "page":
			return "0 0 1000 1000text", nil
		case "vision":
			layouts, _ := ctx.Value(layoutContextKey{}).([]Layout)
			var match *Layout
			for i := range layouts {
				if layouts[i].Page == n {
					if match != nil {
						return "", ErrFormat
					}
					match = &layouts[i]
				}
			}
			if match == nil {
				return "", ErrReview
			}
			return match.normalize(n, size)
		case "service", "local":
			var buf bytes.Buffer
			if err := png.Encode(&buf, im); err != nil {
				return "", err
			}
			ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
			defer cancel()
			var data []byte
			var err error
			if mode == "service" {
				if err = reserve(n); err != nil {
					return "", err
				}
				data, err = layoutService(ctx, n, size, buf.Bytes())
			} else {
				data, err = localLayout(ctx, n, buf.Bytes())
			}
			if err != nil {
				return "", err
			}
			return decodeLayout(data, n, size)
		default:
			return "", errors.New("布局方式无效")
		}
	})
}

func decodeLayout(data []byte, page int, size image.Point) (string, error) {
	var v Layout
	if len(data) > 256<<10 || json.Unmarshal(data, &v) != nil {
		return "", ErrFormat
	}
	return v.normalize(page, size)
}

// CheckLayoutService 仅在用户确认后发送固定样张，复用导入时的版面校验。
func CheckLayoutService() error {
	im := image.NewGray(image.Rect(0, 0, 440, 360))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: im, Src: image.Black, Face: basicfont.Face7x13}
	for i, line := range []string{"Document 6729", "", "Annual inspection report for the maintenance team.", "All equipment was checked during the inspection.", "The team recorded the results in the logbook.", "", "The next inspection is scheduled for September.", "The updated checklist is attached to the report."} {
		d.Dot = fixed.P(40, 56+i*20)
		d.DrawString(line)
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	data, err := layoutService(ctx, 1, im.Bounds().Size(), buf.Bytes())
	if err != nil {
		return err
	}
	_, err = decodeLayout(data, 1, im.Bounds().Size())
	return err
}

func layoutService(ctx context.Context, n int, size image.Point, data []byte) ([]byte, error) {
	u, e := url.Parse(os.Getenv("WEKBGO_LAYOUT_URL"))
	if e != nil || u.User != nil || u.Hostname() == "" || u.RawQuery != "" || u.Fragment != "" || !(u.Scheme == "https" || u.Scheme == "http" && (u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1")) {
		return nil, errors.New("布局服务需要 HTTPS 或本机地址")
	}
	payload, e := json.Marshal(map[string]any{"page": n, "width": size.X, "height": size.Y, "image": data})
	if e != nil {
		return nil, e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", u.String(), bytes.NewReader(payload))
	if e != nil {
		return nil, ErrFormat
	}
	req.Header.Set("Content-Type", "application/json")
	if key := os.Getenv("WEKBGO_LAYOUT_KEY"); key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
		return nil, errors.New("布局服务请求失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("布局服务响应异常 %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, (256<<10)+1))
}

//go:embed layout.py
var layoutScript string

// CheckLayout 用内存中的空白样张验证本地运行环境和模型输入输出，不读取知识库。
func CheckLayout() error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := localLayout(ctx, 0, nil)
	return err
}

func localLayout(ctx context.Context, n int, data []byte) ([]byte, error) {
	model := os.Getenv("WEKBGO_LAYOUT_MODEL")
	if !filepath.IsAbs(model) || !strings.EqualFold(filepath.Ext(model), ".onnx") {
		return nil, errors.New("请指定本地布局模型")
	}
	py := os.Getenv("WEKBGO_PYTHON")
	if py == "" {
		py = "python"
	}
	cmd := exec.CommandContext(ctx, py, "-I", "-B", "-c", layoutScript, model, fmt.Sprint(n))
	cmd.Env = localEnv()
	cmd.Stdin = bytes.NewReader(data)
	output := limitedOutput{limit: 256 << 10}
	cmd.Stdout = &output
	if e := cmd.Run(); e != nil {
		return nil, errors.New("请检查本地布局模型及 ONNX Runtime")
	}
	return output.Bytes(), nil
}
