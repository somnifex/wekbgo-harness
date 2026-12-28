package docparser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/somnifex/wekbgo/internal/types"
	"html"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type mcTransport func(*http.Request) (*http.Response, error)

func (f mcTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type mcStep struct {
	prompt, reply string
	w, h          int
}

func mcMock(t *testing.T, steps []mcStep) *mcReader {
	n := 0
	t.Cleanup(func() {
		if n != len(steps) {
			t.Errorf("calls %d expected %d", n, len(steps))
		}
	})
	tr := mcTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/v1/chat/completions" || req.Header.Get("Authorization") != "Bearer synthetic" || req.Method != "POST" || n >= len(steps) {
			t.Fatal("unexpected request")
		}
		s := steps[n]
		n++
		var body struct {
			Model    string
			Skip     *bool `json:"skip_special_tokens"`
			Messages []struct{ Content json.RawMessage }
		}
		if json.NewDecoder(req.Body).Decode(&body) != nil || body.Skip == nil || *body.Skip || body.Model != "MinerU-4.0" || len(body.Messages) != 2 {
			t.Fatal("request contract")
		}
		var parts []struct {
			Type, Text string
			Image      struct{ URL string } `json:"image_url"`
		}
		if json.Unmarshal(body.Messages[1].Content, &parts) != nil || len(parts) != 2 || parts[0].Type != "image_url" || parts[1].Text != s.prompt {
			t.Fatalf("prompt mismatch at %d", n)
		}
		data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(parts[0].Image.URL, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		im, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		b := im.Bounds()
		if s.w > 0 && (b.Dx() != s.w || b.Dy() != s.h) {
			t.Fatalf("step %d got %v expected %dx%d", n, b, s.w, s.h)
		}
		if s.prompt != mcDetect && mcWhite(im) {
			t.Fatalf("empty crop %d", n)
		}
		v, _ := json.Marshal(s.reply)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"choices":[{"finish_reason":"stop","message":{"content":%s}}]}`, v)))}, nil
	})
	return &mcReader{endpoint: "https://example.invalid/v1/chat/completions", model: "MinerU-4.0", key: "synthetic", client: &http.Client{Transport: tr}}
}
func TestCompatibleInferenceConsent(t *testing.T) {
	r := mcMock(t, []mcStep{{mcDetect, "010 010 900 900text", 1036, 1036}})
	checks := 0
	r.beforeInference = func(n int) error {
		if n != 1 {
			t.Fatalf("unexpected page %d", n)
		}
		checks++
		if checks > 1 {
			return fmt.Errorf("consent revoked")
		}
		return nil
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 200, 200))); err != nil {
		t.Fatal(err)
	}
	_, err := r.Read(t.Context(), &types.ReadRequest{FileType: "png", FileContent: data.Bytes()})
	if checks != 2 || err == nil || !strings.Contains(err.Error(), "consent revoked") {
		t.Fatalf("checks=%d err=%v", checks, err)
	}
}

func TestCompatibleReportsReplay(t *testing.T) {
	root := os.Getenv("MC_FIXTURES")
	if root == "" {
		t.Skip("未提供离线样本")
	}
	type block struct {
		Box         [4]int
		Kind, Value string
	}
	for _, name := range []string{"maoming", "csb031", "HSE07", "liansheng"} {
		t.Run(name, func(t *testing.T) {
			read := func(ext string) []byte {
				b, e := os.ReadFile(filepath.Join(root, name+ext))
				if e != nil {
					t.Fatal(e)
				}
				return b
			}
			var pages [][]block
			if err := json.Unmarshal(read(".json"), &pages); err != nil {
				t.Fatal(err)
			}
			var steps []mcStep
			var expected []block
			var pageIDs []int
			for i, blocks := range pages {
				if len(blocks) == 0 {
					continue
				}
				var lines []string
				for _, b := range blocks {
					a := b.Box
					box := fmt.Sprintf("%03d %03d %03d %03d", a[0], a[1], a[2], a[3])
					if i%2 == 0 {
						lines = append(lines, box+b.Kind)
					} else {
						lines = append(lines, "<|box_start|>"+box+"<|box_end|><|ref_start|>"+b.Kind+"<|ref_end|><|rotate_up|>")
					}
				}
				steps = append(steps, mcStep{mcDetect, strings.Join(lines, "\n"), 1036, 1036})
				for _, b := range blocks {
					expected = append(expected, b)
					pageIDs = append(pageIDs, i+1)
					prompt := mcText
					switch b.Kind {
					case "table":
						steps = append(steps, mcStep{"\nTable Recognition:", "粘连样例", 0, 0})
					case "image":
						prompt = "\nImage Analysis:"
					}
					steps = append(steps, mcStep{prompt, b.Value, 0, 0})
				}
			}
			res, e := mcMock(t, steps).Read(context.Background(), &types.ReadRequest{FileType: "pdf", FileContent: read(".pdf")})
			if e != nil {
				t.Fatal(e)
			}
			if len(res.SourceBlocks) != len(expected) || res.Metadata["page_count"] != fmt.Sprint(len(pages)) {
				t.Fatal("missing page or block")
			}
			r := []rune(res.MarkdownContent)
			end := 0
			imageIndex := 0
			for i, s := range res.SourceBlocks {
				if s.Start < end || s.End <= s.Start || s.End > len(r) || s.Locator.Page != pageIDs[i] {
					t.Fatal("source offset or page mismatch")
				}
				end = s.End
				v := string(r[s.Start:s.End])
				for j, x := range expected[i].Box {
					if s.Locator.BBox[j] != float64(x)/1000 {
						t.Fatal("bbox mismatch")
					}
				}
				switch expected[i].Kind {
				case "title", "text":
					if !strings.Contains(v, html.EscapeString(strings.TrimSpace(expected[i].Value))) {
						t.Fatalf("text mismatch block %d", i)
					}
				case "table":
					var grid strings.Builder
					grid.WriteString("<table>")
					for _, row := range strings.Split(expected[i].Value, "\n") {
						grid.WriteString("<tr>")
						for _, cell := range strings.Split(row, "\t") {
							grid.WriteString("<td>" + html.EscapeString(strings.TrimSpace(cell)) + "</td>")
						}
						grid.WriteString("</tr>")
					}
					grid.WriteString("</table>")
					if grid.String() != v {
						t.Fatal("cell content or order mismatch")
					}
					if strings.Count(v, "<td>") != []int{72, 410}[i] || res.Metadata[s.Locator.SourceID] != "table_text_retry" {
						t.Fatal("table grid mismatch")
					}
				case "image":
					if imageIndex >= len(res.ImageRefs) {
						t.Fatal("missing image")
					}
					ref := res.ImageRefs[imageIndex]
					imageIndex++
					if len(ref.SourceLocators) != 1 || ref.SourceLocators[0].Page != s.Locator.Page || ref.SourceLocators[0].SourceID != s.Locator.SourceID || len(ref.ImageData) == 0 {
						t.Fatal("figure locator mismatch")
					}
					for j, x := range s.Locator.BBox {
						if ref.SourceLocators[0].BBox[j] != x {
							t.Fatal("figure bbox mismatch")
						}
					}
					if len(res.ImageRefs) != 9 || !strings.Contains(v, s.Locator.SourceID+".png") {
						t.Fatal("figure mismatch")
					}
				}
			}
			if name == "maoming" && res.Metadata["p1"] != "blank" {
				t.Fatal("blank page lost")
			}
			t.Logf("pages=%d calls=%d blocks=%d refs=%d runes=%d", len(pages), len(steps), len(expected), len(res.ImageRefs), len(r))
		})
	}
}
func TestDocumentCaptions(t *testing.T) {
	var src bytes.Buffer
	if err := png.Encode(&src, image.NewGray(image.Rect(0, 0, 400, 400))); err != nil {
		t.Fatal(err)
	}
	req := &types.ReadRequest{FileType: "png", FileContent: src.Bytes()}
	layout := mcStep{mcDetect, "0 0 1000 1000image", 1036, 1036}
	for _, test := range []struct{ raw, expected string }{
		{"<|class_start|>flowchart<|class_end|><|caption_start|>A < B<|caption_end|><|content_start|>A --> B<|content_end|>", "A &lt; B\n```text\nA --> B\n```"},
		{"<|class_start|>chemical<|class_end|><|content_start|>guess<|content_end|>", ""},
		{"估算 17.5%", ""},
	} {
		step := mcStep{"\nImage Analysis:", test.raw, 400, 400}
		steps := []mcStep{layout, step, layout}
		if test.expected == "" {
			steps = append(steps, step)
		}
		reader := mcMock(t, steps)
		ctx := WithDocumentCaptions(t.Context())
		for range 2 {
			result, e := reader.Read(ctx, req)
			if e != nil || len(result.ImageRefs) != 1 {
				t.Fatal(e)
			}
			img := result.ImageRefs[0]
			if len(img.ImageData) == 0 || len(img.SourceLocators) != 1 || img.ParserCaption != test.expected {
				t.Fatal(img.ParserCaption)
			}
			if test.expected == "" {
				if result.Metadata["p1-b1"] != "image_review" || strings.Contains(result.MarkdownContent, "guess") || strings.Contains(result.MarkdownContent, "17.5%") {
					t.Fatal(result.Metadata)
				}
			} else if !img.SkipMultimodal || !strings.Contains(result.MarkdownContent, test.expected) {
				t.Fatal("图注未绑定")
			}
		}
	}
	if mcFormula("$$\\[x^2\\]$$") != "$$\nx^2\n$$" || mcFormula("\\input{file}") != "" {
		t.Fatal("公式处理失败")
	}
}

func TestCompatibleExtra(t *testing.T) {
	var src bytes.Buffer
	png.Encode(&src, image.NewGray(image.Rect(0, 0, 400, 400)))
	var b strings.Builder
	for i, k := range []string{"title", "text", "text", "equation", "chart"} {
		fmt.Fprintf(&b, "<|box_start|>0 %d 1000 %d<|box_end|><|ref_start|>%s<|ref_end|><|rotate_up|>", i*200, (i+1)*200, k)
		if k == "text" {
			b.WriteString("<|txt_contd_tgt|>")
		}
	}
	steps := []mcStep{{mcDetect, b.String(), 1036, 1036}, {mcText, "标题", 400, 80}, {mcText, "Two", 400, 80}, {mcText, "words", 400, 80}, {"\nFormula Recognition:", "x^2", 400, 80}, {"\nImage Analysis:", "<|class_start|>pure_table<|class_end|><|content_start|><fcel>A<ecel><nl><|content_end|>", 400, 80}}
	res, e := mcMock(t, steps).Read(context.Background(), &types.ReadRequest{FileType: "png", FileContent: src.Bytes()})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(res.MarkdownContent, "# 标题\n\nTwo words\n\n$$\nx^2\n$$") || !strings.Contains(res.MarkdownContent, "<td>A</td>") || strings.Contains(res.MarkdownContent, "pure_table") {
		t.Fatal("formula/continuation/chart")
	}
}
func TestCompatibleSample(t *testing.T) {
	var src bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, 1120, 680))
	png.Encode(&src, im)
	steps := []mcStep{{mcDetect, "317 067 681 150title\n061 210 354 263text\n624 210 875 263text\n062 322 938 825table\n061 879 377 939text", 1036, 1036}, {mcText, "办公用品采购清单", 408, 56}, {mcText, "单号", 328, 36}, {mcText, "日期", 281, 36}, {"\nTable Recognition:", "品名数量单价（元）金额（元）\nA4 复印纸1223.50282.00", 982, 342}, {mcText, "品名\t数量\t单价（元）\t金额（元）\nA4 复印纸\t12\t23.50\t282.00\n黑色签字笔\t30\t2.80\t84.00\n文件夹\t8\t6.25\t50.00", 982, 342}, {mcText, "合计金额：416.00 元", 354, 41}}
	res, e := mcMock(t, steps).Read(context.Background(), &types.ReadRequest{FileType: "png", FileContent: src.Bytes()})
	if e != nil {
		t.Fatal(e)
	}
	if len(res.SourceBlocks) != 5 || strings.Count(res.MarkdownContent, "<td>") != 16 || !strings.Contains(NormalizeHTMLTables(res.MarkdownContent), "282.00") {
		t.Fatal("sample mismatch")
	}
}
func TestCompatibleLayouts(t *testing.T) {
	tag := "<|box_start|>0 0 400 200<|box_end|><|ref_start|>text<|ref_end|><|rotate_right|>"
	a, e := mcLayout(tag + tag)
	if e != nil || len(a) != 1 {
		t.Fatal(e)
	}
	im := image.NewRGBA(image.Rect(0, 0, 200, 200))
	im.Set(79, 0, color.White)
	rot := mcCrop(im, a[0])
	if rot.Bounds().Dx() != 40 || rot.Bounds().Dy() != 80 || color.GrayModel.Convert(rot.At(0, 0)).(color.Gray).Y != 255 {
		t.Fatal("rotation")
	}
	for _, x := range []string{"", tag + "<|box_start|>", "1 2 3 1001text", "1 1 1 1text", "1 2 3 4text\n正文"} {
		if _, err := mcLayout(x); err == nil {
			t.Fatal("bad layout accepted")
		}
	}
	b, e := mcLayout("100 100 200 200text\n0 0 300 300table")
	if e != nil || len(b) != 1 || b[0].kind != "table" {
		t.Fatal("overlap")
	}
}
func TestCompatibleTable(t *testing.T) {
	s := mcTable("<fcel>A&B<lcel><nl><ucel><xcel><nl>")
	if !strings.Contains(s, `rowspan="2" colspan="2">A&amp;B`) || mcTable("<fcel>A<lcel><nl><ucel><ecel><nl>") != "" || mcTable("1\t2\n3") != "" || strings.Count(mcTable("\tB\t\n\tC\t"), "<td>") != 6 {
		t.Fatal(s)
	}
}
func TestCompatibleConfig(t *testing.T) {
	cfg := &types.ParserEngineConfig{MinerUCompatibleBaseURL: "https://example.invalid/v1", MinerUCompatibleAPIKey: "synthetic", MinerUCompatibleModel: "MinerU-4.0"}
	o := cfg.ToOverridesMap()
	for _, s := range o {
		if strings.Contains(s, "synthetic") {
			t.Fatal("key in overrides")
		}
	}
	if !IsKnownEngine(MinerUCompatibleEngineName) {
		t.Fatal("registration")
	}
	masked := types.ParserEngineConfigForResponse(cfg, true)
	masked.MinerUCompatibleBaseURL = "https://other.invalid"
	if types.MergeParserEngineConfigForUpdate(masked, cfg).MinerUCompatibleAPIKey != "" {
		t.Fatal("key transferred")
	}
	if ok, _ := (mcEngine{}).CheckAvailable(false, o); !ok {
		t.Fatal("needs remote docreader")
	}
	if mcPreflight("docx", false) == nil {
		t.Fatal("office")
	}
	t.Setenv("PATH", t.TempDir())
	if mcPreflight("pdf", false) == nil {
		t.Fatal("missing renderer")
	}
}
func TestCompatibleFailures(t *testing.T) {
	for _, v := range []string{
		`{"choices":[]}`, `{}`,
		`{"choices":[{"finish_reason":"length","message":{"content":"truncated"}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"content":" "}}]}`,
		`{"choices":[{"finish_reason":"stop","message":{"content":"1"}},{"finish_reason":"stop","message":{"content":"2"}}]}`,
		strings.Repeat(" ", 1<<20) + `{"choices":[{"finish_reason":"stop","message":{"content":"1"}}]}`,
	} {
		r := mcReader{endpoint: "https://example.invalid", client: &http.Client{Transport: mcTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(v))}, nil
		})}}
		if _, e := r.predict(context.Background(), image.NewGray(image.Rect(0, 0, 20, 20)), mcText); e == nil {
			t.Fatal("partial accepted")
		}
	}
}
