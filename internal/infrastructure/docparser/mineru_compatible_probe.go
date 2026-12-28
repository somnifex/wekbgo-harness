package docparser

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/types"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
	"image"
	"image/draw"
	"strings"
	"time"
)

// ProbeMinerUFeature issues one request using a synthetic fixture only.
func ProbeMinerUFeature(ctx context.Context, cfg *types.ParserEngineConfig, feature string) (bool, error) {
	r, e := (mcEngine{}).NewReader(ctx, ReaderDeps{Overrides: cfg.ToOverridesMap(), MinerUCompatibleKey: cfg.MinerUCompatibleAPIKey})
	if e != nil {
		return false, e
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return r.(*mcReader).feature(ctx, feature)
}
func (c *mcReader) feature(ctx context.Context, feature string) (bool, error) {
	im := image.NewRGBA(image.Rect(0, 0, 210, 210))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	label := func(x, y int, s string) {
		d := font.Drawer{Dst: im, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(x, y)}
		d.DrawString(s)
	}
	line := func(x, y, w, h int) { draw.Draw(im, image.Rect(x, y, x+w, y+h), image.Black, image.Point{}, draw.Src) }
	prompt := mcText
	switch feature {
	case "layout", "text":
		label(16, 64, "Document 6729")
		if feature == "layout" {
			prompt = mcDetect
		}
	case "table":
		prompt = "\nTable Recognition:"
		for i := 0; i < 4; i++ {
			line(15+60*i, 60, 1, 81)
		}
		for i := 0; i < 3; i++ {
			line(15, 60+40*i, 181, 1)
		}
		label(30, 85, "A")
		label(90, 85, "B")
		label(150, 85, "C")
		label(30, 125, "17")
		label(150, 125, "89")
	case "formula":
		prompt = "\nFormula Recognition:"
		label(46, 105, "x + 23 = 49")
	case "image":
		prompt = "\nImage Analysis:"
		label(42, 25, "FIG 8723")
		line(42, 105, 36, 60)
		line(120, 55, 36, 110)
		line(22, 165, 155, 2)
	default:
		return false, errors.New("未知检测项目")
	}
	value, err := c.predict(ctx, mcResize(im, 1036, 1036), prompt)
	if err != nil {
		return false, err
	}
	clean := strings.Join(strings.Fields(value), "")
	switch feature {
	case "layout":
		b, e := mcLayout(value)
		return e == nil && len(b) > 0, nil
	case "table":
		want := mcTable("<fcel>A<fcel>B<fcel>C<nl><fcel>17<ecel><fcel>89<nl>")
		return want != "" && mcTable(value) == want, nil
	case "formula":
		return strings.Contains(clean, "x+23=49"), nil
	case "image":
		return strings.Contains(clean, "8723"), nil
	default:
		return strings.Contains(clean, "6729"), nil
	}
}

// 仅由显式测试请求调用，目录查询不消耗推理配额。
func ProbeMinerUCompatible(ctx context.Context, cfg *types.ParserEngineConfig) (bool, string) {
	reader, err := (mcEngine{}).NewReader(ctx, ReaderDeps{Overrides: cfg.ToOverridesMap(), MinerUCompatibleKey: cfg.MinerUCompatibleAPIKey})
	if err != nil {
		return false, err.Error()
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	return reader.(*mcReader).probe(ctx)
}
func (c *mcReader) probe(ctx context.Context) (bool, string) {
	im := image.NewRGBA(image.Rect(0, 0, 210, 210))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: im, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(16, 64)}
	d.DrawString("Document 6729")
	img := mcResize(im, 1036, 1036)
	v, err := c.predict(ctx, img, mcDetect)
	if err != nil {
		return false, err.Error()
	}
	if _, err = mcLayout(v); err != nil {
		return false, "未获得有效 MinerU 版面"
	}
	v, err = c.predict(ctx, img, mcText)
	if err != nil {
		return false, err.Error()
	}
	if !strings.Contains(strings.Join(strings.Fields(v), ""), "6729") {
		return false, "未识别样张编号"
	}
	return true, ""
}
