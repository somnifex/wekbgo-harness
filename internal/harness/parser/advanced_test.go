package parser

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPageCheckpoints(t *testing.T) {
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	ctx := t.Context()
	open := func(hash, model string) *checkpoints {
		store, err := openCheckpoints(ctx, hash, Options{Model: model, Mode: "vlm"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { store.root.Close() })
		return store
	}
	store := open("a", "m1")
	p := Page{Number: 1, Text: "已识别"}
	if err := store.save(ctx, p); err != nil {
		t.Fatal(err)
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if err := store.save(stop, Page{Number: 2, Text: "迟到结果"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, ok := store.load(stop, 1); ok {
		t.Fatal("任务已取消")
	}
	if _, ok := store.load(ctx, 2); ok {
		t.Fatal("缓存了迟到结果")
	}
	for _, other := range []*checkpoints{open("b", "m1"), open("a", "m2")} {
		if _, ok := other.load(ctx, 1); ok {
			t.Fatal("错误复用")
		}
	}
	resumed := open("a", "m1")
	if got, ok := resumed.load(ctx, 1); !ok || got.Text != p.Text {
		t.Fatal(got)
	}
	if err := store.root.WriteFile(store.path(1), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, ok := resumed.load(ctx, 1); ok {
		t.Fatal("损坏缓存")
	}
}

func TestInterruptedParse(t *testing.T) {
	fixture := "from PIL import Image; import io,sys; out=io.BytesIO(); im=Image.new('RGB',(50,50),'red'); im.save(out,'TIFF',save_all=True,append_images=[Image.new('RGB',(50,50),'blue')]);sys.stdout.buffer.write(out.getvalue())"
	data, e := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", fixture).Output()
	if e != nil {
		t.Skip("需要 Pillow")
	}
	t.Setenv("WEKBGO_ROOT", t.TempDir())
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		result, _ := json.Marshal(map[string]any{"page": n, "text": fmt.Sprint(n), "review": false})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": string(result)}}}})
	}))
	defer server.Close()
	o := Options{Mode: "vlm", Endpoint: server.URL, Model: "sample", AllowRemote: true, AllPages: true, MaxRequests: 1}
	var exhausted BudgetError
	if _, e = Parse(t.Context(), "scan.tiff", data, o); !errors.As(e, &exhausted) || exhausted.Page != 2 || calls.Load() != 1 {
		t.Fatal(e)
	}
	o.AllowRemote = false
	if _, e = Parse(t.Context(), "scan.tiff", data, o); e == nil || !strings.Contains(e.Error(), "授权") {
		t.Fatal(e)
	}
	o.AllowRemote = true
	doc, e := Parse(t.Context(), "scan.tiff", data, o)
	if e != nil || calls.Load() != 2 || doc.Text != "1\n\n2" {
		t.Fatal(doc, e, calls.Load())
	}
}

func TestVisionTiles(t *testing.T) {
	t.Setenv("WEKBGO_VLM_MAX_EDGE", "256")
	var imageBytes bytes.Buffer
	if err := png.Encode(&imageBytes, image.NewGray(image.Rect(0, 0, 450, 180))); err != nil {
		t.Fatal(err)
	}
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []struct{ Content []struct{ Text string } }
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Error("bad request")
			return
		}
		msg := request.Messages[0].Content[0].Text
		_, region, _ := strings.Cut(msg, "值为 ")
		text := "| 编号 |\n| --- |\n| 1 |"
		if strings.HasPrefix(region, "1-") {
			text = "| 数量 |\n| --- |\n| 0 |"
		}
		result, _ := json.Marshal(map[string]any{"region": strings.TrimSuffix(region, "。"), "page": 1, "text": text, "review": false})
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": string(result)}}}})
	}))
	defer server.Close()
	o := Options{Endpoint: server.URL, Model: "test"}
	p, err := visionPage(t.Context(), imageBytes.Bytes(), 1, o, func(int) error { calls++; return nil })
	if err != nil || p.Review || calls != 2 || len(p.Regions) != 2 || p.Text != "| 编号 | 数量 |\n| --- | --- |\n| 1 | 0 |" {
		t.Fatal(p, err, calls)
	}
	if _, ok := joinTileColumns([]string{p.Text, p.Text + "\n| 2 | 3 |"}); ok {
		t.Fatal("行数冲突")
	}
	if _, err = visionPage(t.Context(), imageBytes.Bytes(), 1, o, func(int) error { return context.Canceled }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestMultiColumnContinuation(t *testing.T) {
	head := []string{"Block\nNumber", "Category", "Structure"}
	layout := TableLayout{Box: []float64{.1, .1, .9, .9}, Columns: []float64{.1, .35, .7}}
	a := Page{Number: 3, Tables: [][][]string{{head, {"3", "80% A", "40% B"}}}, Layouts: []TableLayout{layout}}
	b := Page{Number: 4, Tables: [][][]string{{head, {"", "20% C", "60% D"}, {"4", "100% A", "100% B"}}}, Layouts: []TableLayout{layout}}
	linkTables(&a, &b)
	if b.Continuation == nil || len(b.Continuation.Parts) != 4 || b.Continuation.Parts[2].Column != 3 {
		t.Fatal(b.Continuation)
	}
	b.Tables[0][1][2] = "56.00"
	linkTables(&a, &b)
	if b.Continuation != nil {
		t.Fatal("金额误合并")
	}
	if !follows("Time", "3 Oct 2024 11:55:00.101 a.m.", "3 Oct 2024 12:00:00.100 p.m.") || follows("Time", "3 Oct 2024 11:55:00.101 a.m.", "3 Oct 2024 11:55:00.100 a.m.") {
		t.Fatal("时间顺序错误")
	}
}

func TestContinuation(t *testing.T) {
	head := []string{"编号", "描述", "金额"}
	layout := TableLayout{Box: []float64{.1, .1, .9, .9}, Columns: []float64{.1, .4, .8}, Title: "日报"}
	a := Page{Number: 1, Tables: [][][]string{{head, {"12", "前半段", "0"}}}, Layouts: []TableLayout{layout}}
	b := Page{Number: 2, Tables: [][][]string{{head, {"", "后半段", ""}, {"13", "下一条", "12"}}}, Layouts: []TableLayout{layout}, Text: "| 编号 | 描述 | 金额 |\n| --- | --- | --- |\n|  | 后半段 |  |"}
	linkTables(&a, &b)
	if b.Continuation == nil || b.Continuation.Text != "前半段后半段" || b.Continuation.Parts[1].Page != 2 || strings.Contains(b.Text, "编号") {
		t.Fatal(b)
	}
	b.Tables[0][1][2] = "100"
	linkTables(&a, &b)
	if b.Continuation != nil || b.ContinuationReview == "" {
		t.Fatal("金额不可拼接")
	}
	b.Tables[0][1][2] = ""
	b.Layouts[0].Title = "月报"
	linkTables(&a, &b)
	if b.Continuation != nil {
		t.Fatal("表名不匹配")
	}
	b.Layouts[0].Title = "日报"
	b.Number = 3
	linkTables(&a, &b)
	if b.Continuation != nil {
		t.Fatal("缺页")
	}
	if !follows("时间", "12:01", "12:02") || follows("时间", "12:03", "12:02") {
		t.Fatal("时间次序")
	}
}

func TestTableImageRefs(t *testing.T) {
	fixture := `
import pymupdf, io, sys
from PIL import Image
pdf=pymupdf.open()
for cross in (False, True):
    p=pdf.new_page(width=400,height=300)
    for x in range(50,351,100): p.draw_line((x,50),(x,250))
    for y in range(50,251,50): p.draw_line((50,y),(350,y))
    for i,label in enumerate(('ID','Image','State')): p.insert_text((65+100*i,80),label)
    for i in range(3):
        y=110+50*i
        p.insert_text((65,y+15),str(i+1));p.insert_text((270,y+15),'ok')
        out=io.BytesIO();Image.new('RGB',(12,12),(200,0,i*50)).save(out,format='PNG')
        x=140 if cross else 170
        p.insert_image((x,y,x+25,y+25),stream=out.getvalue())
sys.stdout.buffer.write(pdf.tobytes())
`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", fixture)
	data, err := cmd.Output()
	if err != nil {
		var ex *exec.ExitError
		if errors.Is(err, exec.ErrNotFound) || errors.As(err, &ex) && strings.Contains(string(ex.Stderr), "ModuleNotFoundError") {
			t.Skip("缺少 PDF 测试依赖")
		}
		t.Fatal(err)
	}
	a, err := Parse(t.Context(), "table.pdf", data, Options{Mode: "local"})
	if err != nil || len(a.Pages) != 2 || len(a.Pages[0].Images) != 3 || !a.Pages[1].Review || len(a.Pages[1].Images) != 0 {
		t.Fatal(err, a)
	}
	if cells := a.Pages[0].Layouts[0].Cells; len(cells) != 4 || len(cells[1][1]) != 4 || cells[1][1][1] >= cells[2][1][1] {
		t.Fatal(cells)
	}
	source := a.Pages[0]
	raster, e := Render(t.Context(), "table.pdf", data, 1)
	if e != nil {
		t.Fatal(e)
	}
	marked, e := MarkTableImages(raster, source)
	if e != nil || bytes.Equal(raster, marked) {
		t.Fatal(e)
	}
	response := "|ID|Image|State|\n|---|---|---|\n|1|IMG001|ok|\n|2|IMG002|ok|\n|3|IMG003|ok|"
	result := Page{Number: 1, Text: response}
	ReconcileVision(source, &result)
	if result.Review || len(result.Images) != 3 || len(result.Tables) != 1 || strings.Contains(result.Text, "IMG") {
		t.Fatal(result)
	}
	for _, bad := range []string{strings.Replace(response, "IMG002", "", 1), strings.Replace(response, "IMG002", "IMG001", 1), strings.NewReplacer("IMG002", "IMG001", "IMG001", "IMG002").Replace(response)} {
		test := Page{Number: 1, Text: bad}
		ReconcileVision(source, &test)
		if !test.Review || len(test.Images) > 0 {
			t.Fatal(test)
		}
	}
	for i, v := range a.Pages[0].Images {
		if !strings.Contains(result.Tables[0][i+1][1], v.Ref) || v.Row != i+2 || v.Column != 2 || len(v.Box) != 4 || !strings.Contains(a.Pages[0].Tables[0][i+1][1], v.Ref) {
			t.Fatal(v)
		}
	}
}
