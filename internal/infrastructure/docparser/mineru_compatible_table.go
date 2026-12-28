package docparser

import (
	"fmt"
	"html"
	"regexp"
	"strings"
)

var mcToken = regexp.MustCompile(`<([felux]cel|nl)>`)

type mcCell struct {
	row, col, h, w int
	text           string
}

// OTSL 的延伸格引用左方或上方的起始格，只有完整矩形能导出跨度。
func mcTable(s string) string {
	s = strings.Trim(s, " \r\n")
	var rows [][]*mcCell
	if strings.HasPrefix(s, "<fcel>") || strings.HasPrefix(s, "<ecel>") {
		matches := mcToken.FindAllStringSubmatchIndex(s, 10001)
		if len(matches) > 10000 {
			return ""
		}
		var row []*mcCell
		for i, m := range matches {
			end := len(s)
			if i+1 < len(matches) {
				end = matches[i+1][0]
			}
			v := strings.TrimSpace(s[m[1]:end])
			tag := s[m[2]:m[3]]
			if tag != "fcel" && v != "" {
				return ""
			}
			r, c := len(rows), len(row)
			var cell *mcCell
			switch tag {
			case "nl":
				if c == 0 || r > 0 && c != len(rows[0]) {
					return ""
				}
				rows = append(rows, row)
				row = nil
				continue
			case "fcel", "ecel":
				cell = &mcCell{r, c, 1, 1, v}
			case "lcel":
				if c == 0 || row[c-1].row != r {
					return ""
				}
				cell = row[c-1]
				cell.w++
			case "ucel":
				if r == 0 || c >= len(rows[r-1]) || rows[r-1][c].col != c {
					return ""
				}
				cell = rows[r-1][c]
				cell.h++
			case "xcel":
				if r == 0 || c == 0 || c >= len(rows[r-1]) || rows[r-1][c] != row[c-1] {
					return ""
				}
				cell = row[c-1]
			}
			row = append(row, cell)
		}
		if len(row) > 0 {
			rows = append(rows, row)
		}
	} else {
		if !strings.Contains(s, "\t") || strings.Count(s, "\t") > 10000 {
			return ""
		}
		for _, line := range strings.Split(s, "\n") {
			line = strings.TrimSuffix(line, "\r")
			if line == "" {
				continue
			}
			cols := strings.Split(line, "\t")
			if len(cols) < 2 {
				return ""
			}
			var row []*mcCell
			for i, v := range cols {
				row = append(row, &mcCell{len(rows), i, 1, 1, strings.TrimSpace(v)})
			}
			rows = append(rows, row)
		}
		if len(rows) < 2 {
			return ""
		}
	}
	if len(rows) == 0 {
		return ""
	}
	var out strings.Builder
	out.WriteString("<table>")
	for r, row := range rows {
		if len(row) != len(rows[0]) {
			return ""
		}
		out.WriteString("<tr>")
		for col, x := range row {
			if x.row != r || x.col != col {
				continue
			}
			if r+x.h > len(rows) || col+x.w > len(row) {
				return ""
			}
			for j := r; j < r+x.h; j++ {
				if len(rows[j]) != len(row) {
					return ""
				}
				for k := col; k < col+x.w; k++ {
					if rows[j][k] != x {
						return ""
					}
				}
			}
			out.WriteString("<td")
			if x.h > 1 {
				fmt.Fprintf(&out, ` rowspan="%d"`, x.h)
			}
			if x.w > 1 {
				fmt.Fprintf(&out, ` colspan="%d"`, x.w)
			}
			out.WriteString(">" + html.EscapeString(x.text) + "</td>")
		}
		out.WriteString("</tr>")
	}
	return out.String() + "</table>"
}
