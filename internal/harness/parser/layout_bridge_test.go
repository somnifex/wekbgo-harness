package parser

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestPageOnlyRequiresReview(t *testing.T) {
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	a := Artifact{Pages: []Page{{Number: 1, Complex: true, Text: "原始表格"}, {Number: 2, Review: true}, {Number: 3, Text: "原始正文"}}}
	o := Options{Mode: "mineru", LayoutMode: "page", AllowRemote: true}
	if err := enhance(t.Context(), &a, "sample.pdf", nil, o); err != nil {
		t.Fatal(err)
	}
	doc, err := a.Finalize(t.Context())
	if err != nil || len(doc.Review) != 2 || doc.Text != "原始正文" {
		t.Fatal(doc, err)
	}
}

func TestLocalLayoutDetector(t *testing.T) {
	model := os.Getenv("WEKBGO_TEST_LAYOUT")
	if model == "" {
		t.Skip("需要 DocLayNet 检测模型和合成样张")
	}
	t.Setenv("WEKBGO_LAYOUT_MODEL", model)
	if err := CheckLayout(); err != nil {
		t.Fatal(err)
	}
	for _, sample := range []string{"layout.png", "blank.png"} {
		data, err := os.ReadFile(filepath.Join(os.Getenv("WEKBGO_VISION_FIXTURES"), sample))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := localLayout(t.Context(), 1, data)
		if err != nil {
			t.Fatal(err)
		}
		var layout Layout
		if err := json.Unmarshal(raw, &layout); err != nil {
			t.Fatal(err)
		}
		_, err = layout.normalize(1, image.Pt(900, 1200))
		if sample == "blank.png" {
			if !errors.Is(err, ErrReview) {
				t.Fatal("空白页没有进入复核", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var title, body, table bool
		for _, block := range layout.Blocks {
			switch block.Kind {
			case "title", "paragraph_title":
				title = true
			case "text":
				body = true
			case "table":
				b := block.Box
				table = b[0] > .07 && b[0] < .14 && b[1] > .38 && b[1] < .45 && b[2] > .74 && b[2] < .81 && b[3] > .60 && b[3] < .68
			}
		}
		if !title || !body || !table {
			t.Fatal(string(raw))
		}
	}
}

func TestLayoutUnitsAndService(t *testing.T) {
	var a, b Layout
	json.Unmarshal([]byte(`{"page":2,"width":100,"height":200,"unit":"pixel","blocks":[{"kind":"text","box":[10,20,80,160]}]}`), &a)
	json.Unmarshal([]byte(`{"page":2,"width":100,"height":200,"unit":"normalized","blocks":[{"kind":"text","box":[0.1,0.1,0.8,0.8]}]}`), &b)
	size := image.Pt(100, 200)
	x, e := a.normalize(2, size)
	y, e2 := b.normalize(2, size)
	if e != nil || e2 != nil || x != y || x == "" {
		t.Fatal(e, e2, x, y)
	}
	if _, e = a.normalize(1, size); e == nil {
		t.Fatal("错页")
	}
	duplicate := b
	duplicate.Blocks = append(duplicate.Blocks, b.Blocks[0])
	if _, err := duplicate.normalize(2, size); err == nil {
		t.Fatal("重复框")
	}
	a.Unit = ""
	if _, e = a.normalize(2, size); e == nil {
		t.Fatal("缺少单位")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer sample" {
			t.Error("凭据未传递")
		}
		json.NewEncoder(w).Encode(b)
	}))
	defer srv.Close()
	t.Setenv("WEKBGO_LAYOUT_URL", srv.URL)
	t.Setenv("WEKBGO_LAYOUT_KEY", "sample")
	if _, e = layoutService(context.Background(), 2, size, []byte("test")); e != nil {
		t.Fatal(e)
	}
}

func TestServicePreflightAndIsolation(t *testing.T) {
	var requests int
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var in struct {
			Page, Width, Height int
			Image               []byte
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Page != 1 || in.Width != 440 || in.Height != 360 || len(in.Image) == 0 {
			t.Error("合成样张无效", err)
		}
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/", http.StatusTemporaryRedirect)
			return
		case "/oversized":
			w.Write(make([]byte, 256<<10))
			w.Write([]byte("x"))
			return
		case "/page":
			in.Page++
		}
		block := map[string]any{"kind": "text", "box": []int{24, 36, 380, 210}}
		if r.URL.Path == "/rotation" {
			block["rotation"] = "diagonal"
		}
		if r.URL.Path == "/category" {
			block["kind"] = "unknown"
		}
		json.NewEncoder(w).Encode(map[string]any{"page": in.Page, "width": in.Width, "height": in.Height, "unit": "pixel", "blocks": []any{block}})
	}))
	defer s.Close()
	for _, path := range []string{"/", "/redirect", "/oversized", "/page", "/rotation", "/category"} {
		t.Setenv("WEKBGO_LAYOUT_URL", s.URL+path)
		if err := CheckLayoutService(); (err == nil) != (path == "/") {
			t.Fatal(path, err)
		}
	}
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	o := Options{Mode: "mineru", MinerUMode: "compatible", LayoutMode: "service", AllowRemote: true, Endpoint: "https://example.invalid", AllPages: true, MaxRequests: 4}
	o.Authorize = func(hash, address string, n int) bool { return address == o.Endpoint }
	a := Artifact{Hash: "doc", Pages: []Page{{Number: 1}}}
	if err := enhance(t.Context(), &a, "doc.png", nil, o); err == nil || err.Error() != "页面外发未授权" || requests != 6 {
		t.Fatal(err, requests)
	}
	open := func() *checkpoints {
		c, err := openCheckpoints(t.Context(), "doc", o)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.root.Close() })
		return c
	}
	c := open()
	if err := c.save(t.Context(), Page{Number: 1, Text: "sample"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := open().load(t.Context(), 1); !ok {
		t.Fatal("断点未复用")
	}
	if _, ok := open().load(t.Context(), 2); ok {
		t.Fatal("错页复用")
	}
	t.Setenv("WEKBGO_LAYOUT_KEY", "rotated")
	if _, ok := open().load(t.Context(), 1); ok {
		t.Fatal("凭据已更新")
	}
	t.Setenv("WEKBGO_LAYOUT_KEY", "")
	t.Setenv("WEKBGO_LAYOUT_URL", s.URL+"/other")
	if _, ok := open().load(t.Context(), 1); ok {
		t.Fatal("服务已换址")
	}
}
