package parser

import (
	"math"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNoRemotePDF(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(400) }))
	defer server.Close()
	for _, mode := range []string{"self", "cloud"} {
		options := Options{Mode: "mineru", MinerUMode: mode, Endpoint: server.URL, AllPages: true, AllowRemote: true, Key: "fixture"}
		for _, name := range []string{"source.pdf", "renamed.png"} {
			if _, err := Parse(t.Context(), name, []byte("%PDF-1.7"), options); err == nil {
				t.Fatal(name, mode)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatal("不允许发送 PDF")
	}
}

func TestFigureContextAndCoordinates(t *testing.T) {
	for _, box := range [][]float64{nil, {0, 0, 1}, {.5, .1, .3, .5}, {0, 0, 1, 1.01}, {-.1, 0, .5, .5}} {
		if ValidFigureBox(box) {
			t.Fatal(box)
		}
	}
	p := Page{Text: "设备 A\n图 1 压力曲线\n采样完成", Figures: []Figure{{Box: []float64{.1, .2, .6, .5}}}}
	f := p.Figures[0]
	if ctx := FigureContext(p, "", &f); !strings.Contains(ctx, "设备 A") || f.Caption != "图 1 压力曲线" || f.Offset != 5 {
		t.Fatal(ctx, f)
	}
	if !SameArea(f.Box, []float64{.11, .2, .61, .5}) || SameArea(f.Box, []float64{0, 0, 1, 1}) {
		t.Fatal(f)
	}
}

func TestFigureContextSeparatesCaptions(t *testing.T) {
	p := Page{Text: "40\nFigure 5. Roof\nFigure 6. Hole", Figures: []Figure{{Caption: "Figure 5. Roof"}, {Caption: "Figure 6. Hole"}}}
	for i, f := range p.Figures {
		got := FigureContext(p, "", &f)
		if strings.Contains(got, p.Figures[1-i].Caption) || !strings.Contains(got, f.Caption) || f.Offset == 0 {
			t.Fatal(got, f)
		}
	}
}

func TestExpandFigureBox(t *testing.T) {
	original := []float64{.2, .3, .8, .7}
	expanded := ExpandFigureBox(original)
	want := []float64{.14, .26, .86, .74}
	for i, value := range expanded {
		if math.Abs(value-want[i]) > 1e-9 {
			t.Fatal(expanded)
		}
	}
	if original[0] != .2 || original[3] != .7 {
		t.Fatal("原始坐标被修改")
	}
	full := ExpandFigureBox([]float64{0, 0, 1, 1})
	if full[0] != 0 || full[3] != 1 {
		t.Fatal(full)
	}
	if ExpandFigureBox([]float64{.5, 0, .1, 1}) != nil {
		t.Fatal("无效坐标")
	}
}

func TestMergeFigureParts(t *testing.T) {
	original := []float64{.19, .11, .815, .225}
	complete := []Figure{{Box: original, Kind: "diagram"}, {Box: []float64{.25, .46, .755, .605}, Kind: "diagram"}}
	native := []Figure{
		{Box: []float64{.2768, .165, .2885, .2445}},
		{Box: []float64{.3163, .5034, .3288, .5789}},
		{Box: []float64{.6418, .5922, .6535, .6704}},
		{Box: []float64{.1, .8, .3, .95}, Kind: "photo"},
		{Box: []float64{0, 0, 1, 1}, Kind: "photo"},
	}
	got := MergeFigureParts(complete, native)
	if len(got) != 4 || got[0].Box[3] != .225 || got[0].Crop[3] < .2445 || got[1].Crop[3] < .6704 {
		t.Fatal(got)
	}
	if original[3] != .225 || got[2].Kind != "photo" || got[3].Kind != "photo" {
		t.Fatal("原框或独立图片变化", got)
	}
}

func TestMergeFigurePartsKeepsIndependentAndReviewedFigures(t *testing.T) {
	box := []float64{.2, .2, .8, .6}
	for _, status := range []string{"", "review"} {
		parts := []Figure{
			{Box: []float64{.25, .59, .30, .64}}, // 邻近方形独立图片
			{Box: []float64{.3, .3, .4, .4}, Status: "ready", Description: "已核准描述"},
		}
		got := MergeFigureParts([]Figure{{Box: box, Status: status}}, parts)
		if len(got) != 3 || got[2].Description != "已核准描述" {
			t.Fatal("独立图片或已核准描述丢失", got)
		}
	}
	got := MergeFigureParts([]Figure{{Box: box, Status: "review"}}, []Figure{{Box: []float64{.3, .3, .31, .4}}})
	if len(got) != 2 {
		t.Fatal("不可信模型框吞掉原生图片", got)
	}
}

func TestPDFRepeatedImageAtSamePosition(t *testing.T) {
	source := `import io,sys,pymupdf
from PIL import Image
png=io.BytesIO(); Image.new('RGB',(80,60),'red').save(png,format='PNG')
doc=pymupdf.open(); page=doc.new_page(); page.insert_text((60,80),'Repeated image fixture')
rect=pymupdf.Rect(60,120,260,270)
page.insert_image(rect,stream=png.getvalue()); page.insert_image(rect,stream=png.getvalue())
sys.stdout.buffer.write(doc.tobytes())`
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	for _, enabled := range []string{"false", "true", "false", "true"} {
		t.Setenv("WEKBGO_FIGURES", enabled)
		want := 0
		if enabled == "true" {
			want = 1
		}
		doc, err := Parse(t.Context(), "duplicate.pdf", data, Options{Mode: "local", NativeOnly: true})
		if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != want {
			t.Fatalf("图片收集 %s 期望 %d 张，实际 %+v %v", enabled, want, doc.Pages, err)
		}
	}
}

func TestPDFImageStrips(t *testing.T) {
	source := `import io,sys,pymupdf
from PIL import Image
png=io.BytesIO(); Image.new('RGB',(100,10),'blue').save(png,format='PNG')
doc=pymupdf.open(); page=doc.new_page(width=600,height=800); page.insert_text((40,60),'Tiled images test')
for y in [100,350]:
    for i in reversed(range(20)):
        page.insert_image(pymupdf.Rect(50,y+10*i,360,y+10*i+10.4),stream=png.getvalue(), keep_proportion=False)
for i in range(5):
    page.insert_image(pymupdf.Rect(400+i*10,150,410+i*10,350),stream=png.getvalue(),keep_proportion=False)
for y in [620,650,680]:
    page.insert_image(pymupdf.Rect(50,y,360,y+10),stream=png.getvalue(),keep_proportion=False)
sys.stdout.buffer.write(doc.tobytes())`
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	t.Setenv("WEKBGO_FIGURES", "true")
	doc, err := Parse(t.Context(), "strips.pdf", data, Options{Mode: "local", NativeOnly: true})
	if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != 6 {
		t.Fatalf("横纵条带或独立图错误 %+v %v", doc.Pages, err)
	}
}

func TestPDFTiledFigureWithUnequalRows(t *testing.T) {
	source := "import io,sys,pymupdf\nfrom PIL import Image\npng=io.BytesIO(); Image.new('RGB',(90,60),'navy').save(png,format='PNG')\ndoc=pymupdf.open(); page=doc.new_page(width=600,height=800); page.insert_text((40,60),'Tiled figure test')\nxs=[60,275]; widths=[210,215]; ys=[100,195,290]; heights=[95,95,20]\nfor y,h in zip(ys,heights):\n for x,w in zip(xs,widths): page.insert_image(pymupdf.Rect(x,y,x+w-.5,y+h-.5),stream=png.getvalue(),keep_proportion=False)\nsys.stdout.buffer.write(doc.tobytes())"
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	t.Setenv("WEKBGO_FIGURES", "true")
	doc, err := Parse(t.Context(), "tiles.pdf", data, Options{Mode: "local", NativeOnly: true})
	if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != 1 {
		t.Fatalf("拼接的图像网格未还原为完整图片 %+v %v", doc.Pages, err)
	}
	box := doc.Pages[0].Figures[0].Box
	if box[0] > .11 || box[1] > .13 || box[2] < .79 || box[3] < .38 {
		t.Fatalf("拼接范围丢失图块 %+v", box)
	}
}

func TestPDFTiledFigureWithFourPanels(t *testing.T) {
	source := "import io,sys,pymupdf\nfrom PIL import Image\npng=io.BytesIO(); Image.new('RGB',(90,60),'navy').save(png,format='PNG')\ndoc=pymupdf.open(); page=doc.new_page(width=600,height=800); page.insert_text((40,60),'Four tile timeline test')\nfor x,w in [(60,210),(270,215)]:\n for y,h in [(140,125),(265,125)]: page.insert_image(pymupdf.Rect(x,y,x+w-.5,y+h-.5),stream=png.getvalue(),keep_proportion=False)\nsys.stdout.buffer.write(doc.tobytes())"
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	t.Setenv("WEKBGO_FIGURES", "true")
	doc, err := Parse(t.Context(), "four-tiles.pdf", data, Options{Mode: "local", NativeOnly: true})
	if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != 1 {
		t.Fatalf("四块组合图未还原为一幅图片 %+v %v", doc.Pages, err)
	}
}

func TestPDFTiledFigureWithTwoAlignedHalves(t *testing.T) {
	source := "import io,sys,pymupdf\nfrom PIL import Image\npng=io.BytesIO(); Image.new('RGB',(90,60),'navy').save(png,format='PNG')\ndoc=pymupdf.open(); page=doc.new_page(width=600,height=800); page.insert_text((40,60),'Two image halves test')\nfor y,h in [(120,210),(329,210)]: page.insert_image(pymupdf.Rect(72,y,540,y+h),stream=png.getvalue(),keep_proportion=False)\nsys.stdout.buffer.write(doc.tobytes())"
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	t.Setenv("WEKBGO_FIGURES", "true")
	doc, err := Parse(t.Context(), "two-halves.pdf", data, Options{Mode: "local", NativeOnly: true})
	if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != 1 {
		t.Fatalf("两半幅组合图未还原为一幅图片 %+v %v", doc.Pages, err)
	}
}

func TestPDFKeepsTwoSeparateFiguresOnSamePage(t *testing.T) {
	source := "import io,sys,pymupdf\nfrom PIL import Image\npng=io.BytesIO(); Image.new('RGB',(90,60),'navy').save(png,format='PNG')\ndoc=pymupdf.open(); page=doc.new_page(width=600,height=800); page.insert_text((40,60),'Two independent figures test')\nfor x in [70,330]: page.insert_image(pymupdf.Rect(x,180,x+190,360),stream=png.getvalue(),keep_proportion=False)\nsys.stdout.buffer.write(doc.tobytes())"
	data, err := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", source).Output()
	if err != nil {
		t.Skip("需要 PyMuPDF 和 Pillow")
	}
	t.Setenv("WEKBGO_FIGURES", "true")
	doc, err := Parse(t.Context(), "two-figures.pdf", data, Options{Mode: "local", NativeOnly: true})
	if err != nil || len(doc.Pages) != 1 || len(doc.Pages[0].Figures) != 2 {
		t.Fatalf("同页两幅独立图片被错误合并 %+v %v", doc.Pages, err)
	}
}
