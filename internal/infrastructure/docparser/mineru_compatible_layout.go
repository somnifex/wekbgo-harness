package docparser

import (
	"errors"
	xdraw "golang.org/x/image/draw"
	"image"
	"image/draw"
	"regexp"
	"strconv"
	"strings"
)

type mcBlock struct {
	kind, rotation string
	box            image.Rectangle
	continued      bool
}

const mcNumbers = `^([0-9]{1,4})\s+([0-9]{1,4})\s+([0-9]{1,4})\s+([0-9]{1,4})`

var mcPlain = regexp.MustCompile(mcNumbers + `\s*([a-zA-Z_]+)$`)
var mcTagged = regexp.MustCompile(mcNumbers + `<\|box_end\|><\|ref_start\|>([a-zA-Z_]+)<\|ref_end\|>(?:<\|rotate_(up|right|down|left)\|>)?(<\|txt_contd_tgt\|>)?$`)
var errInvalidMinerULayout = errors.New("MinerU 布局格式不完整或不支持")

func mcLayout(s string) ([]mcBlock, error) {
	s = strings.TrimSpace(s)
	const tag = "<|box_start|>"
	re := mcPlain
	if len(s) > 128<<10 {
		return nil, errInvalidMinerULayout
	}
	lines := strings.Split(s, "\n")
	if strings.HasPrefix(s, tag) {
		lines = strings.Split(s[len(tag):], tag)
		re = mcTagged
	}
	if len(lines) > 256 {
		return nil, errInvalidMinerULayout
	}
	var blocks []mcBlock
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" && re == mcPlain {
			continue
		}
		m := re.FindStringSubmatch(line)
		if m == nil {
			return nil, errInvalidMinerULayout
		}
		var a [4]int
		for i := range a {
			a[i], _ = strconv.Atoi(m[i+1])
			if a[i] > 1000 {
				return nil, errInvalidMinerULayout
			}
		}
		if a[0] >= a[2] || a[1] >= a[3] {
			return nil, errInvalidMinerULayout
		}
		b := mcBlock{kind: strings.ToLower(m[5]), box: image.Rect(a[0], a[1], a[2], a[3])}
		if re == mcTagged {
			b.rotation = m[6]
			b.continued = m[7] != "" && b.kind == "text"
		}
		switch b.kind {
		case "inline_formula":
			continue
		case "unknown":
			b.kind = "image"
		case "list", "image_block", "equation_block", "image", "chart", "table", "equation", "text", "title", "doc_title", "paragraph_title", "formula_number", "code", "algorithm", "aside_text", "ref_text", "index", "phonetic", "list_item", "caption", "table_caption", "image_caption", "code_caption", "footnote", "table_footnote", "image_footnote", "header", "footer", "page_number", "page_footnote":
		default:
			return nil, errInvalidMinerULayout
		}
		dup := false
		for _, k := range blocks {
			if k.kind == b.kind && k.rotation == b.rotation {
				a := mcArea(k.box.Intersect(b.box))
				if 10*a > 9*(mcArea(k.box)+mcArea(b.box)-a) {
					dup = true
					break
				}
			}
		}
		if !dup {
			blocks = append(blocks, b)
		}
	}
	var result []mcBlock
	for _, b := range blocks {
		skip := false
		for _, k := range blocks {
			if k.kind == "table" && (b.kind == "text" || b.kind == "equation" || b.kind == "equation_block") && 10*mcArea(k.box.Intersect(b.box)) >= 9*mcArea(b.box) {
				skip = true
				break
			}
		}
		if !skip {
			result = append(result, b)
		}
	}
	if len(result) == 0 {
		return nil, errInvalidMinerULayout
	}
	return result, nil
}
func mcArea(r image.Rectangle) int { return r.Dx() * r.Dy() }
func mcResize(src image.Image, w, h int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	xdraw.CatmullRom.Scale(out, out.Bounds(), src, src.Bounds(), draw.Over, nil)
	return out
}
func mcCrop(src image.Image, b mcBlock) image.Image {
	return mcCropPad(src, b, 0)
}
func mcCropPad(src image.Image, b mcBlock, pad int) image.Image {
	r := src.Bounds()
	x := func(i int) int { return r.Min.X + (i*r.Dx()+500)/1000 }
	y := func(i int) int { return r.Min.Y + (i*r.Dy()+500)/1000 }
	q := image.Rect(x(b.box.Min.X), y(b.box.Min.Y), x(b.box.Max.X), y(b.box.Max.Y)).Inset(-pad).Intersect(r)
	if q.Empty() {
		return nil
	}
	w, h := q.Dx(), q.Dy()
	if b.rotation == "right" || b.rotation == "left" {
		w, h = h, w
	}
	pw, ph := max(w, (h+49)/50), max(h, (w+49)/50)
	out := image.NewRGBA(image.Rect(0, 0, pw, ph))
	draw.Draw(out, out.Bounds(), image.White, image.Point{}, draw.Src)
	ox, oy := (pw-w)/2, (ph-h)/2
	if b.rotation == "" || b.rotation == "up" {
		draw.Draw(out, image.Rect(ox, oy, ox+w, oy+h), src, q.Min, draw.Over)
	} else {
		for j := 0; j < h; j++ {
			for i := 0; i < w; i++ {
				u, v := i, j
				switch b.rotation {
				case "right":
					u, v = h-1-j, i
				case "down":
					u, v = w-1-i, h-1-j
				case "left":
					u, v = j, w-1-i
				}
				out.Set(ox+i, oy+j, src.At(q.Min.X+u, q.Min.Y+v))
			}
		}
	}
	if n := min(pw, ph); n < 28 {
		return mcResize(out, (pw*28+n-1)/n, (ph*28+n-1)/n)
	}
	return out
}
