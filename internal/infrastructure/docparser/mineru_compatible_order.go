package docparser

import (
	"github.com/somnifex/wekbgo/internal/types"
	"image"
	"sort"
)

// 推理沿用模型顺序。写出前仅在左右两栏有稳定间隙时重排，跨栏元素分隔版段。
func mcGroups(blocks []mcBlock) []mcBlock {
	left, right := 0, 0
	for _, b := range blocks {
		if b.kind != "list" {
			continue
		}
		if b.box.Max.X < 500 {
			left++
		}
		if b.box.Min.X > 500 {
			right++
		}
	}
	if left < 2 || right < 2 {
		return blocks
	}
	var out []mcBlock
	for _, b := range blocks {
		if b.kind == "list" {
			b.kind = "text"
		} else if b.kind == "text" || b.kind == "list_item" {
			skip := false
			for _, a := range blocks {
				if a.kind == "list" && b.box.In(a.box.Inset(-2)) {
					skip = true
					break
				}
			}
			if skip {
				continue
			}
		}
		out = append(out, b)
	}
	return out
}

type mcUnit struct {
	b        mcBlock
	loc      types.SourceLocator
	rendered string
	series   *mcSeries
}

func mcOrder(us []mcUnit) {
	for start := 0; start < len(us); {
		end := start
		left, right := image.Rectangle{}, image.Rectangle{}
		nl, nr := 0, 0
		for end < len(us) {
			b := us[end].b
			if b.kind != "text" && b.kind != "title" && b.kind != "paragraph_title" && b.kind != "aside_text" && b.kind != "list_item" {
				break
			}
			if b.continued || b.rotation != "" && b.rotation != "up" {
				break
			}
			if b.box.Max.X < 500 {
				left = left.Union(b.box)
				nl++
			} else if b.box.Min.X > 500 {
				right = right.Union(b.box)
				nr++
			} else {
				break
			}
			end++
		}
		if nl >= 2 && nr >= 2 && right.Min.X-left.Max.X >= 20 && min(left.Max.Y, right.Max.Y) > max(left.Min.Y, right.Min.Y) {
			span := us[start:end]
			sort.SliceStable(span, func(i, j int) bool {
				a, b := span[i].b.box, span[j].b.box
				if (a.Min.X > 500) != (b.Min.X > 500) {
					return a.Min.X < b.Min.X
				}
				return a.Min.Y < b.Min.Y
			})
		}
		start = end + 1
	}
}
