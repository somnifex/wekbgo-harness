package parser

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Figure 表示一次出现。同一资源在不同位置可以有不同图注和解释。
type Figure struct {
	ID          string    `json:"id,omitempty"`
	Asset       string    `json:"asset,omitempty"`
	Page        int       `json:"page,omitempty"`
	Box         []float64 `json:"box,omitempty"`
	Crop        []float64 `json:"crop,omitempty"`
	Resource    string    `json:"resource,omitempty"`
	Anchor      string    `json:"anchor,omitempty"`
	Row         int       `json:"row,omitempty"`
	Offset      int       `json:"offset,omitempty"`
	Kind        string    `json:"kind,omitempty"`
	Caption     string    `json:"caption,omitempty"`
	Context     string    `json:"context,omitempty"`
	Status      string    `json:"status,omitempty"`
	Description string    `json:"description,omitempty"`
	Manual      bool      `json:"manual,omitempty"`
	Issue       string    `json:"issue,omitempty"`
	Model       string    `json:"model,omitempty"`
}
type FigureDescription struct {
	ID, Asset, Description, Model, Status, Text, Issue string
}

func (a Artifact) HasDescriptions() bool {
	for _, p := range a.Pages {
		for _, f := range p.Figures {
			if f.Status == "ready" && f.Description != "" {
				return true
			}
		}
	}
	return false
}
func ValidFigureBox(b []float64) bool {
	return len(b) == 4 && b[0] >= 0 && b[1] >= 0 && b[2] <= 1 && b[3] <= 1 && b[0] < b[2] && b[1] < b[3]
}

// ExpandFigureBox 保留模型框，由调用方另存实际裁剪范围。每侧扩大框宽高的 10%。
func ExpandFigureBox(b []float64) []float64 {
	if !ValidFigureBox(b) {
		return nil
	}
	x, y := (b[2]-b[0])*.1, (b[3]-b[1])*.1
	return []float64{max(0, b[0]-x), max(0, b[1]-y), min(1, b[2]+x), min(1, b[3]+y)}
}
func FigureImage(ctx context.Context, name string, data []byte, f Figure) ([]byte, error) {
	box := f.Box
	if len(f.Crop) > 0 || f.Resource != "" {
		box = f.Crop
	}
	if len(box) == 0 {
		box = []float64{0, 0, 1, 1}
	}
	if !ValidFigureBox(box) || len(f.Resource) > 1024 || f.Page < 1 {
		return nil, ErrFormat
	}
	mode := fmt.Sprintf("figure:%s:%.9f,%.9f,%.9f,%.9f:%s", ext(name), box[0], box[1], box[2], box[3], hex.EncodeToString([]byte(f.Resource)))
	out, err := runLocal(ctx, mode, data, f.Page)
	if err != nil {
		return nil, err
	}
	if len(out) > 12<<20 || !bytes.HasPrefix(out, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, ErrFormat
	}
	return out, nil
}

var inlineImage = regexp.MustCompile(`(?i)!\[([^\]]*)\]\(([^\n)]+)\)|<img\b[^>]*?\bsrc=["']([^"']+)["']`)
var figureTitle = regexp.MustCompile(`(?i)^(?:附?图|fig(?:ure)?[.]?)\s*[A-Z]?\d+(?:[.\-–]\d+)*`)

func DetectFigures(name string, data []byte, p *Page) {
	if p.Blank {
		return
	}
	switch ext(name) {
	case "pdf", "xlsx", "xls", "et", "ods", "ppt", "pptx", "dps", "xmind":
		return
	case "png", "jpg", "jpeg", "webp", "bmp", "gif", "tiff", "tif":
		if ext(name) != "gif" || p.Number == 1 {
			p.Figures = []Figure{{Box: []float64{0, 0, 1, 1}, Kind: "original"}}
		}
		return
	}
	text := p.Text
	if ext(name) == "html" || ext(name) == "htm" {
		text = string(data)
	}
	for _, m := range inlineImage.FindAllStringSubmatchIndex(text, -1) {
		var ref, caption string
		if m[2] >= 0 {
			caption = text[m[2]:m[3]]
			ref = text[m[4]:m[5]]
		} else {
			ref = text[m[6]:m[7]]
		}
		if caption == "插图" {
			caption = ""
		}
		ref = strings.TrimPrefix(ref, "attachment:")
		ref, err := url.PathUnescape(ref)
		if err != nil || ref == "" || strings.ContainsAny(ref, "\\:\x00") || len(ref) > 1024 {
			continue
		}
		off := utf8.RuneCountInString(text[:m[0]])
		p.Figures = append(p.Figures, Figure{Caption: caption, Resource: ref, Offset: off, Anchor: fmt.Sprintf("字符 %d", off)})
	}
}
func SameArea(a, b []float64) bool {
	if !ValidFigureBox(a) || !ValidFigureBox(b) {
		return false
	}
	area := func(v []float64) float64 { return (v[2] - v[0]) * (v[3] - v[1]) }
	w := max(0, min(a[2], b[2])-max(a[0], b[0]))
	h := max(0, min(a[3], b[3])-max(a[1], b[1]))
	return w*h >= .7*max(area(a), area(b))
}

// MergeFigureParts 把完整图内的 PDF 位图碎片合并到模型框，保留未覆盖的独立插图。
func MergeFigureParts(complete, native []Figure) []Figure {
	areas := make([][]float64, len(complete))
	bounds := make([][]float64, len(complete))
	for i, f := range complete {
		areas[i] = append([]float64(nil), f.Box...)
		bounds[i] = append([]float64(nil), f.Box...)
	}
	area := func(b []float64) float64 { return (b[2] - b[0]) * (b[3] - b[1]) }
	for _, part := range native {
		covered := false
		if ValidFigureBox(part.Box) && part.Status == "" && part.Description == "" && part.Caption == "" {
			for i, box := range areas {
				if !ValidFigureBox(box) || complete[i].Status == "review" {
					continue
				}
				intersection := func(b []float64) float64 {
					return max(0, min(part.Box[2], b[2])-max(part.Box[0], b[0])) * max(0, min(part.Box[3], b[3])-max(part.Box[1], b[1]))
				}
				aspect := (part.Box[2] - part.Box[0]) / (part.Box[3] - part.Box[1])
				fragment := area(part.Box) <= .1*area(box) && (aspect < .25 || aspect > 4)
				if intersection(box) >= .7*area(part.Box) || fragment && intersection(ExpandFigureBox(box)) >= .25*area(part.Box) {
					b := bounds[i]
					bounds[i] = []float64{min(b[0], part.Box[0]), min(b[1], part.Box[1]), max(b[2], part.Box[2]), max(b[3], part.Box[3])}
					complete[i].Crop = ExpandFigureBox(bounds[i])
					covered = true
					break
				}
			}
		}
		if !covered {
			complete = append(complete, part)
		}
	}
	return complete
}
func short(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(n, len(r))])
}
func FigureContext(p Page, prev string, f *Figure) string {
	if f.Row > 0 && len(p.Tables) > 0 && f.Row <= len(p.Tables[0]) {
		rows := p.Tables[0]
		return short(p.Sheet+" "+f.Anchor+"\n"+strings.Join(rows[0], " | ")+"\n"+strings.Join(rows[f.Row-1], " | "), 1200)
	}
	text := p.Text
	if p.Review {
		text = ""
	}
	r := []rune(text)
	pos := min(max(f.Offset, 0), len(r))
	if pos == 0 && f.Caption != "" {
		if at := strings.Index(text, f.Caption); at >= 0 {
			pos = utf8.RuneCountInString(text[:at])
		}
	}
	if pos == 0 && ValidFigureBox(f.Box) && f.Resource == "" {
		best := math.Inf(1)
		for _, line := range p.Regions {
			if line.Margin || !ValidFigureBox(line.Box) || line.Box[2] < f.Box[0] || line.Box[0] > f.Box[2] {
				continue
			}
			dist := math.Abs(line.Box[1] - f.Box[3])
			if dist >= best {
				continue
			}
			if i := strings.Index(text, line.Text); i >= 0 {
				pos = utf8.RuneCountInString(text[:i])
				best = dist
			}
		}
	}
	// 仅有一张图且唯一的图注行时，缺少文字框也能建立关联。
	if pos == 0 && len(p.Regions) == 0 && len(p.Figures) == 1 && f.Caption == "" && ValidFigureBox(f.Box) {
		start, match := 0, -1
		for _, line := range strings.Split(text, "\n") {
			if figureTitle.MatchString(strings.TrimSpace(line)) {
				if match >= 0 {
					match = -1
					break
				}
				match = start
			}
			start += utf8.RuneCountInString(line) + 1
		}
		if match >= 0 {
			pos = match
		}
	}
	f.Offset = pos
	before := string(r[:pos])
	after := string(r[pos:min(len(r), pos+400)])
	if f.Caption == "" {
		for _, line := range strings.Split(strings.TrimSpace(after), "\n") {
			if figureTitle.MatchString(strings.TrimSpace(line)) {
				f.Caption = short(line, 240)
			}
			break
		}
	}
	heading := p.Sheet
	for _, line := range strings.Split(before, "\n") {
		if strings.HasPrefix(line, "#") {
			heading = short(line, 120)
		}
	}
	parts := []string{heading}
	if label := figureTitle.FindString(f.Caption); label != "" {
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, label) && !strings.HasPrefix(strings.TrimSpace(line), label) {
				parts = append(parts, short(line, 280))
				break
			}
		}
	}
	if pos < 100 && strings.TrimSpace(prev) != "" {
		last := []rune(prev)
		tail := string(last[max(0, len(last)-200):])
		if strings.Contains(tail, "下图") || strings.Contains(tail, "如图") {
			parts = append(parts, tail)
		}
	}
	nearby := string(r[max(0, pos-380):pos]) + "\n" + after
	if len(p.Figures) > 1 && figureTitle.MatchString(f.Caption) {
		lines := strings.Split(nearby, "\n")
		for i, line := range lines {
			line = strings.TrimSpace(line)
			if figureTitle.MatchString(line) && !strings.HasPrefix(line, f.Caption) {
				lines[i] = ""
			}
		}
		nearby = strings.Join(lines, "\n")
	}
	parts = append(parts, nearby)
	return short(inlineImage.ReplaceAllString(strings.Join(parts, "\n"), ""), 1200)
}
