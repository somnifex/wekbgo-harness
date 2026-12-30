package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"unicode/utf8"
)

// A parent is a bounded run of consecutive text leaves under one heading.
// 结构化行保留原始单元格。已确认的续格另存两页来源。
func attachSources(ctx context.Context, tx *sql.Tx, doc prepared, ids []int64) error {
	for i := 0; i < len(ids); {
		c := doc.chunks[i]
		j := i + 1
		var parent any
		if c.Kind == "" {
			var buf strings.Builder
			buf.WriteString(c.Snippet)
			for j < len(ids) {
				next := doc.chunks[j]
				if next.Kind != "" || next.Page != c.Page || next.Sheet != c.Sheet || next.Heading != c.Heading || next.Start != doc.chunks[j-1].End || next.End-c.Start > 1600 {
					break
				}
				buf.WriteString(next.Snippet)
				j++
			}
			if j > i+1 {
				parent = ids[i]
				if _, err := tx.ExecContext(ctx, "INSERT INTO parents(id,path,body) VALUES(?,?,?)", parent, c.Path, buf.String()); err != nil {
					return err
				}
			}
		}
		for k := i; k < j; k++ {
			raw, e := json.Marshal(doc.chunks[k].Source)
			if e != nil {
				return e
			}
			if _, e = tx.ExecContext(ctx, "INSERT INTO sources(id,parent_id,source) VALUES(?,?,?)", ids[k], parent, string(raw)); e != nil {
				return e
			}
		}
		i = j
	}
	for _, p := range doc.Pages {
		if p.Review {
			continue
		}
		for _, r := range p.Regions {
			if !r.Review && r.Attachment != "" && strings.TrimSpace(r.Text) == "" {
				if _, e := tx.ExecContext(ctx, "INSERT OR IGNORE INTO attachments(path,page,attachment) VALUES(?,?,?)", doc.Path, p.Page, r.Attachment); e != nil {
					return e
				}
			}
		}
	}
	return nil
}

// 表框可供回读，但只有一一对应且在表内的框能作为单元格位置。
func tablePosition(g TableGeometry, table [][]string, row int) ([]float64, [][]float64) {
	valid := func(b []float64) bool {
		return len(b) == 4 && b[0] >= 0 && b[1] >= 0 && b[2] <= 1 && b[3] <= 1 && b[0] < b[2] && b[1] < b[3]
	}
	b := g.Box
	if !valid(b) {
		return nil, nil
	}
	if len(g.Cells) != len(table) || len(g.Cells[row]) != len(table[row]) {
		return b, nil
	}
	cells := g.Cells[row]
	for i, c := range cells {
		if !valid(c) || c[0] < b[0] || c[1] < b[1] || c[2] > b[2] || c[3] > b[3] || slices.Equal(b, c) {
			return b, nil
		}
		if i > 0 {
			prev := cells[i-1]
			if c[0] < prev[2] && c[2] > prev[0] && c[1] < prev[3] && c[3] > prev[1] {
				return b, nil
			}
		}
	}
	return b, cells
}

func extraChunks(d Document, p Page) ([]chunk, error) {
	var result []chunk
	add := func(src Source, text string, line int) {
		body := []rune(text)
		for start := 0; start < len(body); start += chunkRunes {
			end := min(start+chunkRunes, len(body))
			part := string(body[start:end])
			if strings.TrimSpace(part) == "" {
				continue
			}
			h := Hit{Path: d.Path, Revision: d.Revision, Title: d.Title, Page: p.Page, Sheet: p.Sheet, StartLine: line, EndLine: line, Source: src, Snippet: part, Start: start, End: end}
			result = append(result, chunk{Hit: h, prefix: clip(d.Title, 128) + "\n", input: clip(d.Title, 128) + "\n" + part})
		}
	}
	tables := p.Tables
	if len(tables) == 0 && !p.OmitTables {
		tables = markdownTables(p.Text)
	}
	for t, table := range tables {
		if len(table) < 2 {
			continue
		}
		headers := table[0]
		depth := 1
		if t == 0 && p.HeaderRows > 0 && p.HeaderRows <= len(table) && len(p.Headers) == len(headers) {
			headers, depth = p.Headers, p.HeaderRows
		}
		for i, row := range table[depth:] {
			rowNumber := i + depth + 1
			if len(row) != len(headers) || len(row) == 0 {
				continue
			}
			var parts []CellPart
			for k := 0; k+1 < len(p.Continuation); k += 2 {
				left, right := p.Continuation[k], p.Continuation[k+1]
				if right.Page == p.Page && right.Table == t+1 && right.Row == rowNumber && right.Column > 0 && right.Column <= len(row) && row[right.Column-1] == right.Text && left.Column == right.Column && left.Page+1 == right.Page {
					parts = append(parts, left, right)
				}
			}
			var pairs []string
			empty := true
			for j, value := range row {
				for k := 0; k < len(parts); k += 2 {
					if j+1 == parts[k].Column {
						sep := ""
						if strings.Contains(parts[k].Text, "% ") && strings.Contains(value, "% ") {
							sep = "\n"
						}
						value = parts[k].Text + sep + value
						break
					}
				}
				name := strings.TrimSpace(headers[j])
				if name == "" {
					name = fmt.Sprintf("第%d列", j+1)
				}
				if strings.TrimSpace(value) == "" {
					value = "（空）"
					if t == 0 {
						if parent := p.Inherited[rowNumber][j+1]; parent != "" {
							value = "（合并自上行）" + parent
						}
					}
				} else {
					empty = false
				}
				pairs = append(pairs, name+"="+value)
			}
			if empty {
				continue
			}
			src := Source{Kind: "table", Table: t + 1, Row: rowNumber, Headers: headers, Cells: row, CellParts: parts}
			if len(p.Geometry) == len(tables) {
				src.TableBox, src.CellBoxes = tablePosition(p.Geometry[t], table, rowNumber-1)
			}
			add(src, strings.Join(pairs, "  "), 0)
		}
	}
	seen := map[string]bool{}
	for _, region := range p.Regions {
		if region.Review || strings.TrimSpace(region.Text) == "" {
			continue
		}
		kind := region.Kind
		if kind == "" {
			kind = "ocr"
		}
		if !slices.Contains([]string{"ocr", "caption", "formula"}, kind) {
			return nil, errors.New("未知媒体来源类型")
		}
		box := region.Box
		if len(box) != 0 {
			if len(box) != 4 || box[2] <= box[0] || box[3] <= box[1] {
				return nil, errors.New("无效区域边界")
			}
			for _, v := range box {
				if math.IsNaN(v) || v < 0 || v > 1 {
					return nil, errors.New("区域超出原页")
				}
			}
		}
		k := fmt.Sprintf("%q:%q:%v:%q", kind, region.Attachment, box, region.Text)
		if seen[k] {
			continue
		}
		seen[k] = true
		add(Source{Kind: kind, Attachment: region.Attachment, Box: box, Caption: region.Caption, Generated: kind == "caption" && !region.Manual, Manual: region.Manual, FigureContext: region.Context}, region.Text, 0)
	}
	return result, nil
}

// Accept only simple Markdown tables; preserve ambiguous or escaped cells in
// the original text instead of guessing their column boundaries.
func markdownTables(text string) [][][]string {
	if !strings.Contains(text, "|") {
		return nil
	}
	var tables [][][]string
	var header []string
	var table [][]string
	flush := func() {
		if len(table) > 1 {
			tables = append(tables, table)
		}
		header = nil
		table = nil
	}
	fence := ""
	for line := range strings.SplitSeq(text, "\n") {
		v := strings.TrimSpace(line)
		if strings.HasPrefix(v, "~~~") || strings.HasPrefix(v, "\x60\x60\x60") {
			if fence == "" {
				fence = v[:3]
			} else if strings.HasPrefix(v, fence) {
				fence = ""
			}
		}
		if fence != "" || !strings.Contains(v, "|") || strings.Contains(v, "\\|") {
			flush()
			continue
		}
		row := strings.Split(strings.TrimSuffix(strings.TrimPrefix(v, "|"), "|"), "|")
		sep := true
		for i, val := range row {
			row[i] = strings.TrimSpace(val)
			x := strings.Trim(row[i], ":")
			sep = sep && len(x) >= 3 && strings.Trim(x, "-") == ""
		}
		if sep && len(row) == len(header) {
			table = [][]string{header}
			continue
		}
		if len(table) > 0 {
			if len(row) == len(header) {
				table = append(table, row)
				continue
			}
			flush()
		}
		header = row
	}
	flush()
	return tables
}

// MergeAdjacent requires both matching source coordinates and identical shared
// runes. Text repetition alone (for example, a running header) is not evidence.
func MergeAdjacent(hits []Hit) []Hit {
	out := make([]Hit, 0, len(hits))
	for _, h := range hits {
		if len(h.Sources) == 0 {
			h.Sources = []Span{{Page: h.Page, Start: h.Start, End: h.End}}
		}
		merged := false
		for i := range out {
			a := &out[i]
			if a.Path != h.Path || a.Revision != h.Revision || a.Page != h.Page || a.Sheet != h.Sheet || a.Kind != "" || h.Kind != "" || a.Heading != h.Heading || a.Page <= 0 || a.Revision == "" {
				continue
			}
			left, right := *a, h
			if right.Start < left.Start {
				left, right = right, left
			}
			if left.Start < 0 || left.End <= right.Start || right.End <= right.Start || max(left.End, right.End)-left.Start > 1280 || left.End-left.Start != utf8.RuneCountInString(left.Snippet) || right.End-right.Start != utf8.RuneCountInString(right.Snippet) {
				continue
			}
			l, r := []rune(left.Snippet), []rune(right.Snippet)
			overlap := min(left.End, right.End) - right.Start
			if !slices.Equal(l[right.Start-left.Start:right.Start-left.Start+overlap], r[:overlap]) {
				continue
			}
			a.Snippet = left.Snippet + string(r[overlap:])
			a.Start = left.Start
			a.End = max(left.End, right.End)
			a.StartLine = left.StartLine
			a.EndLine = max(left.EndLine, right.EndLine)
			a.Sources = append(a.Sources, h.Sources...)
			for _, ch := range h.Channels {
				if !slices.Contains(a.Channels, ch) {
					a.Channels = append(a.Channels, ch)
				}
			}
			merged = true
			break
		}
		if !merged {
			out = append(out, h)
		}
	}
	return out
}
