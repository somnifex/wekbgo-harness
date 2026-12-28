package parser

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

func marker(i int) string { return fmt.Sprintf("IMG%03d", i+1) }

// 只改写临时页图。框太小或标记冲突时保留原图，结果必须复核。
func MarkTableImages(data []byte, page Page) ([]byte, error) {
	if len(page.Images) == 0 {
		return data, nil
	}
	if len(page.Images) > 999 {
		return nil, ErrReview
	}
	src, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	bounds := src.Bounds()
	out := image.NewRGBA(bounds)
	draw.Draw(out, bounds, src, image.Point{}, draw.Src)
	for i, img := range page.Images {
		b := img.Box
		if len(b) != 4 || b[0] < 0 || b[1] < 0 || b[2] > 1 || b[3] > 1 || b[2] <= b[0] || b[3] <= b[1] || strings.Contains(page.Text, marker(i)) {
			return nil, ErrReview
		}
		w, h := float64(bounds.Dx()), float64(bounds.Dy())
		r := image.Rect(int(b[0]*w), int(b[1]*h), int(b[2]*w), int(b[3]*h))
		if r.Dx() < 44 || r.Dy() < 15 {
			return nil, ErrReview
		}
		draw.Draw(out, r, image.White, image.Point{}, draw.Src)
		d := font.Drawer{Dst: out, Src: image.Black, Face: basicfont.Face7x13, Dot: fixed.P(r.Min.X+(r.Dx()-42)/2, r.Min.Y+r.Dy()/2+5)}
		d.DrawString(marker(i))
	}
	var buf bytes.Buffer
	err = png.Encode(&buf, out)
	return buf.Bytes(), err
}

// 核对页、表、行、列和标记数量后才恢复原件引用。模型无法改变原图归属。
func ReconcileVision(original Page, result *Page) {
	if result.Review {
		return
	}
	if len(original.Images) > 0 {
		tables := transcriptionTables(result.Text)
		for i, img := range original.Images {
			token := marker(i)
			t, r, c := img.Table-1, img.Row-1, img.Column-1
			if t < 0 || t >= len(tables) || r < 0 || r >= len(tables[t]) || c < 0 || c >= len(tables[t][r]) || strings.Count(result.Text, token) != 1 || !strings.Contains(tables[t][r][c], token) {
				result.Review = true
				return
			}
			ref := "![](" + img.Ref + ")"
			result.Text = strings.Replace(result.Text, token, ref, 1)
			for j := range result.Regions {
				result.Regions[j].Text = strings.Replace(result.Regions[j].Text, token, ref, 1)
			}
		}
	}
	result.Review = ConflictingNumbers(original, result.Text)
	if !result.Review && len(original.Tables) > 0 {
		result.Tables = transcriptionTables(result.Text)
		if len(result.Tables) == len(original.Tables) {
			result.Images = original.Images
			result.Layouts = original.Layouts
		}
	}
}
