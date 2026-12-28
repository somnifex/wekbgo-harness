package parser

import (
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

type TableImage struct {
	Ref    string    `json:"ref"`
	Box    []float64 `json:"box"`
	Table  int       `json:"table"`
	Row    int       `json:"row"`
	Column int       `json:"column"`
}
type TableLayout struct {
	Cells   [][][]float64 `json:"cells,omitempty"`
	Box     []float64     `json:"box"`
	Columns []float64     `json:"columns"`
	Title   string        `json:"title,omitempty"`
}
type CellPart struct {
	Page   int    `json:"page"`
	Table  int    `json:"table"`
	Row    int    `json:"row"`
	Column int    `json:"column"`
	Text   string `json:"text"`
}
type Continuation struct {
	PreviousPage  int        `json:"previousPage"`
	PreviousTable int        `json:"previousTable"`
	Parts         []CellPart `json:"parts,omitempty"`
	Text          string     `json:"text,omitempty"`
}

var categoryLine = regexp.MustCompile(`^[0-9]{1,3}(?:\.[0-9]+)?% +[\p{L}].*$`)

func categoryList(text string) bool {
	for _, line := range strings.Split(text, "\n") {
		if !categoryLine.MatchString(strings.TrimSpace(line)) {
			return false
		}
	}
	return true
}

func follows(header, left, right string) bool {
	switch strings.ToLower(strings.TrimSpace(header)) {
	case "编号", "序号", "id", "no.", "no", "#", "number", "block number", "block\nnumber":
		a, e := strconv.Atoi(left)
		b, f := strconv.Atoi(right)
		return e == nil && f == nil && a >= 0 && b > 0 && b == a+1
	case "时间", "时刻", "日期", "time", "date":
		normalize := strings.NewReplacer("a.m.", "am", "p.m.", "pm")
		left, right = normalize.Replace(left), normalize.Replace(right)
		for _, format := range []string{"15:04", "15:04:05", "2006-01-02", "2006-01-02 15:04:05", "2 Jan 2006 03:04:05 pm"} {
			a, e := time.Parse(format, left)
			b, f := time.Parse(format, right)
			if e == nil && f == nil && b.After(a) && b.Sub(a) <= 24*time.Hour {
				return true
			}
		}
	}
	return false
}

// Keep the physical rows for citations. Only the rendered text loses the duplicate header.
func linkTables(prev, next *Page) {
	next.Continuation = nil
	next.ContinuationReview = ""
	if next.Number != prev.Number+1 || prev.Review || next.Review || len(prev.Tables) == 0 || len(next.Tables) == 0 || len(prev.Layouts) != len(prev.Tables) || len(next.Layouts) != len(next.Tables) {
		return
	}
	last := len(prev.Tables) - 1
	a, b := prev.Layouts[last], next.Layouts[0]
	before, after := prev.Tables[last], next.Tables[0]
	if len(before) < 2 || len(after) < 2 || len(before[0]) < 2 || !slices.Equal(before[0], after[0]) {
		return
	}
	// 同标题的多行表头只构成候选。证据不够时保留两张表供逐页核对。
	if a.Title != "" && a.Title == b.Title && slices.Equal(before[1], after[1]) && strings.TrimSpace(strings.Join(before[1], "")) != "" {
		next.ContinuationReview = "表头相同，跨页关系不明确"
	}
	if len(a.Box) != 4 || len(b.Box) != 4 || a.Box[3] < .68 || b.Box[1] > .2 || b.Title != "" && a.Title != b.Title {
		return
	}
	header := before[0]
	// 表格因下一行过高而提前换页时，还需确认表下没有其他正文。
	if a.Box[3] < .8 {
		if len(prev.Regions) == 0 || b.Box[1] > .12 {
			return
		}
		for _, r := range prev.Regions {
			if !r.Margin && len(r.Box) == 4 && r.Box[1] > a.Box[3] && r.Box[1] < .9 {
				return
			}
		}
	}
	if len(a.Columns) != len(header) || len(b.Columns) != len(header) || math.Abs(a.Box[2]-b.Box[2]) > .01 {
		return
	}
	for j, col := range a.Columns {
		if math.Abs(col-b.Columns[j]) > .01 {
			return
		}
	}
	left, right := before[len(before)-1], after[1]
	if len(left) != len(header) || len(right) != len(header) {
		return
	}
	link := &Continuation{PreviousPage: prev.Number, PreviousTable: last + 1}
	if right[0] == "" {
		if len(after) < 3 || len(after[2]) != len(header) {
			return
		}
		for j, s := range right {
			if s == "" {
				continue
			}
			if left[j] == "" {
				return
			}
			switch strings.ToLower(header[j]) {
			case "描述", "内容", "详情", "说明", "备注", "description", "notes":
				link.Text = left[j] + s
			default:
				// 只续接带分类标签的完整百分比列表，禁止将两页金额拼成一个数字。
				if !categoryList(left[j]) || !categoryList(s) {
					next.ContinuationReview = "跨页单元格内容无法确认"
					return
				}
			}
			link.Parts = append(link.Parts, CellPart{prev.Number, last + 1, len(before), j + 1, left[j]}, CellPart{next.Number, 1, 2, j + 1, s})
			if len(link.Parts) > 2 {
				link.Text = ""
			}
		}
		if len(link.Parts) == 0 {
			return
		}
		right = after[2]
	}
	if !follows(header[0], left[0], right[0]) {
		return
	}
	next.ContinuationReview = ""
	next.Continuation = link
	escaped := make([]string, len(header))
	for j, v := range header {
		escaped[j] = strings.NewReplacer("|", "\\|", "\n", "<br>").Replace(v)
	}
	heading := "| " + strings.Join(escaped, " | ") + " |\n|" + strings.Repeat(" --- |", len(header)) + "\n"
	if strings.Count(next.Text, heading) == 1 {
		next.Text = strings.Replace(next.Text, heading, "", 1)
	}
}
