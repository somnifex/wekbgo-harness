package parser

import (
	"bytes"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
)

func TestNumericReview(t *testing.T) {
	p := Page{Text: "金额 −12.5% 0 0", Regions: []Region{{Text: "金额"}}}
	for _, text := range []string{"12.5% 0 0", "-12.5% 0", "-12.5 0 0", "-12.6% 0 0", "-12.5% 0 0 15"} {
		if !ConflictingNumbers(p, text) {
			t.Fatal(text)
		}
	}
	if ConflictingNumbers(p, "|金额| -12.5% | 0 | 0 |") {
		t.Fatal("等价数值被拒")
	}
	p.Regions = nil
	p.Tables = [][][]string{{{"金额", "−12.5%", "0", "0"}}}
	if !ConflictingNumbers(p, "金额 12.5% 0 0") {
		t.Fatal("纯表格页丢失负号")
	}
	if _, ok := joinTileColumns([]string{"|数值|\n|---|\n|1|2|", "|名称|\n|---|\n|A|"}); ok {
		t.Fatal("列数变化被接受")
	}
}

func TestCaptionSource(t *testing.T) {
	var img bytes.Buffer
	if err := png.Encode(&img, image.NewGray(image.Rect(0, 0, 40, 40))); err != nil {
		t.Fatal(err)
	}
	const text = "![](fig.png)\n\n图注"
	r := &types.ReadResult{MarkdownContent: text, Metadata: map[string]string{}, ImageRefs: []types.ImageRef{{OriginalRef: "fig.png", ImageData: img.Bytes()}}, SourceBlocks: []types.SourceBlock{{End: len([]rune(text)), Locator: types.SourceLocator{SourceID: "p1-b1", Page: 1, BBox: []float64{0, 0, 1, 1}}}}}
	for _, status := range []string{"", "image_review", "formula_review"} {
		r.Metadata["p1-b1"] = status
		pages, err := minerPagesByHash(r, "original")
		if err != nil || len(pages) != 1 {
			t.Fatal(err)
		}
		p := pages[0]
		if p.Review != (status != "") || len(p.Attachments) != 1 || !strings.HasPrefix(p.Attachments[0], "wekbgo://document/original/image/") || p.Regions[0].Text != p.Text || !strings.Contains(p.Text, p.Attachments[0]) {
			t.Fatal(p)
		}
	}
}

func TestChartEvidence(t *testing.T) {
	region := func(text string, x, y float64) Region {
		return Region{Text: text, Confidence: .9, Box: []float64{x, y, x + .1, y + .08}}
	}
	p := Page{Regions: []Region{region("流量 (L/min)", .1, .08), region("时间 (s)", .5, .88), region("20", .2, .73), region("30", .5, .73), region("泵 2", .7, .1)}}
	const labels = "横轴 时间 (s)\n纵轴 流量 (L/min)\n图例 泵 2"
	if !ChartCandidate(p) || ConflictingNumbers(p, labels) {
		t.Fatal("图例编号被误拒")
	}
	for _, extra := range []string{"20", "23.5", "2"} {
		if !ConflictingNumbers(p, labels+"\n"+extra) {
			t.Fatal("无证据读数", extra)
		}
	}
	p.Regions[3].Box[1] = .65
	if ChartCandidate(p) {
		t.Fatal("刻度未对齐")
	}
	p.Regions[3].Box[1] = .73
	p.Tables = [][][]string{{{"表头"}}}
	if ChartCandidate(p) {
		t.Fatal("表格误识别为图表")
	}
}

func TestUnexpectedValues(t *testing.T) {
	p := Page{Text: "无读数", Regions: []Region{{Text: "无读数"}}}
	if !ConflictingNumbers(p, "读数 20") {
		t.Fatal("无数据的原件被添加数值")
	}
	if _, ok := joinTileColumns([]string{"|数值|\n|---|---|\n|1|"}); ok {
		t.Fatal("错误的表头分隔列数")
	}
}

func TestTableCellConflict(t *testing.T) {
	p := Page{Text: "甲 乙 12 21", Tables: [][][]string{{{"甲", "乙"}, {"12", "21"}}}}
	const header = "|甲|乙|\n|---|---|\n"
	if ConflictingNumbers(p, header+"|12|21|") || !ConflictingNumbers(p, header+"|21|12|") || !ConflictingNumbers(p, header+"|12||21|") || !ConflictingNumbers(p, "甲 乙 12 21") {
		t.Fatal("未能按原始行列核对")
	}
}

func TestUnevenTableTiles(t *testing.T) {
	t.Setenv("WEKBGO_VLM_MAX_EDGE", "2048")
	// 首行表头不在页顶，两列宽度不同，三行正好跨两块。
	cells := make([][][]float64, 3)
	for i, y := range []float64{0.1, 0.25, 0.6} {
		bottom := []float64{0.25, 0.6, 0.95}[i]
		cells[i] = [][]float64{{.1, y, .42, bottom}, {.42, y, .96, bottom}}
	}
	p := Page{Number: 1, Layouts: []TableLayout{{Cells: cells}}}
	im := image.NewGray(image.Rect(0, 0, 400, 440))
	for i := 44 * 400; i < 110*400; i++ {
		im.Pix[i] = 230
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, im); err != nil {
		t.Fatal(err)
	}
	tiles, err := PreviewTiles(t.Context(), buf.Bytes(), p, 300)
	if err != nil || len(tiles) != 4 {
		t.Fatal(err, len(tiles))
	}
	for i, tile := range tiles {
		pic, e := png.Decode(bytes.NewReader(tile.Image))
		if e != nil || pic.Bounds().Dx() > 300 || pic.Bounds().Dy() > 300 {
			t.Fatal(i, e)
		}
		r, _, _, _ := pic.At(40, 10).RGBA()
		if i >= 2 && r == 0 {
			t.Fatal("续行缺少原表头")
		}
	}
	data := []string{"|Item|\n|---|\n|A|", "|Cost|\n|---|\n|-20|", "| Item |\n| --- |\n|B|", "|Cost|\n|---|\n|0|"}
	var replies []Tile
	for i := len(tiles) - 1; i >= 0; i-- {
		replies = append(replies, Tile{Region: tiles[i].Region, Text: data[i] + "\r\n"})
	}
	got, e := MergeTiles(t.Context(), buf.Bytes(), p, 300, replies)
	if e != nil || got.Review || got.Text != "|Item|Cost|\n|---|---|\n|A|-20|\n|B|0|" || got.Regions[0].Box[2] != .42 {
		t.Fatal(e, got.Text, got.Review)
	}
	replies[0].Text = "|Other|\n|---|\n|0|"
	got, e = MergeTiles(t.Context(), buf.Bytes(), p, 300, replies)
	if e != nil || !got.Review {
		t.Fatal("不一致的续表标题不能自动合并")
	}
}

func TestMergeByRegion(t *testing.T) {
	t.Setenv("WEKBGO_VLM_MAX_EDGE", "256")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 180, 400))); err != nil {
		t.Fatal(err)
	}
	tiles, err := PreviewTiles(t.Context(), buf.Bytes(), Page{Number: 1}, 0)
	if err != nil || len(tiles) != 2 {
		t.Fatal(len(tiles), err)
	}
	top, bottom := Tile{Region: tiles[0].Region, Text: "标题"}, Tile{Region: tiles[1].Region, Text: "正文"}
	got, err := MergeTiles(t.Context(), buf.Bytes(), Page{Number: 1}, 0, []Tile{bottom, top})
	if err != nil || got.Text != "标题\n正文" || len(got.Regions) != 2 || got.Regions[1].Box[1] != 0.5 {
		t.Fatal(err, got)
	}
	for _, invalid := range [][]Tile{{top, top}, {bottom}, {top, bottom, {Region: "x", Text: "额外"}}} {
		if _, err := MergeTiles(t.Context(), buf.Bytes(), Page{Number: 1}, 0, invalid); err == nil {
			t.Fatal("区域校验失败")
		}
	}
}
