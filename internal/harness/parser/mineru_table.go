package parser

import (
	"encoding/xml"
	"regexp"
	"strings"
)

// 仅处理兼容接口由 OTSL 和 TSV 生成的规则表。复杂 HTML 保留在原文中。
var renderedTable = regexp.MustCompile(`(?s)<table>.*?</table>`)

type TableSpan struct {
	Table int    `json:"table"`
	Range [4]int `json:"range"`
}

type renderedRow struct {
	Cells []struct {
		Width  int        `xml:"colspan,attr"`
		Height int        `xml:"rowspan,attr"`
		Text   string     `xml:",chardata"`
		Nested []struct{} `xml:",any"`
	} `xml:"td"`
}

func extractTables(p *Page) {
	for _, s := range renderedTable.FindAllString(p.Text, 256) {
		var body struct {
			Rows []renderedRow `xml:"tr"`
		}
		if len(s) > 2<<20 || strings.Contains(s, "<th") || strings.Count(s, "<td") > 10000 {
			continue
		}
		if xml.Unmarshal([]byte(s), &body) != nil || len(body.Rows) < 2 || len(body.Rows) > 10000 {
			continue
		}
		rows, spans, depth := tableMatrix(body.Rows, len(p.Tables)+1)
		if rows == nil {
			p.Review = true
			continue
		}
		if len(p.Tables) == 0 && depth > 1 && depth <= 16 && depth < len(rows) {
			p.HeaderRows = depth
			p.Headers = make([]string, len(rows[0]))
			for c := range p.Headers {
				var chain []string
				for r := 0; r < depth; r++ {
					v := rows[r][c]
					for _, span := range spans {
						b := span.Range
						if r+1 >= b[0] && r+1 <= b[2] && c+1 >= b[1] && c+1 <= b[3] {
							v = rows[b[0]-1][b[1]-1]
							break
						}
					}
					if v != "" && (len(chain) == 0 || chain[len(chain)-1] != v) {
						chain = append(chain, v)
					}
				}
				p.Headers[c] = strings.Join(chain, " / ")
			}
		}
		p.TableSpans = append(p.TableSpans, spans...)
		p.Tables = append(p.Tables, rows)
	}
}

func tableMatrix(rows []renderedRow, table int) ([][]string, []TableSpan, int) {
	width := 0
	for _, cell := range rows[0].Cells {
		if cell.Width > 10000 {
			return nil, nil, 0
		}
		width += max(1, cell.Width)
	}
	if width == 0 || width > 10000/len(rows) {
		return nil, nil, 0
	}
	matrix := make([][]string, len(rows))
	occupied := make([]int, width)
	depth := 1
	var spans []TableSpan
	for r, row := range rows {
		matrix[r] = make([]string, width)
		col := 0
		for _, cell := range row.Cells {
			for col < width && occupied[col] > r {
				col++
			}
			w, h := max(1, cell.Width), max(1, cell.Height)
			if len(cell.Nested) > 0 || cell.Width < 0 || cell.Height < 0 || w > width-col || h > len(rows)-r {
				return nil, nil, 0
			}
			for c := col; c < col+w; c++ {
				if occupied[c] > r {
					return nil, nil, 0
				}
				occupied[c] = r + h
			}
			if h > 1 || w > 1 {
				spans = append(spans, TableSpan{table, [4]int{r + 1, col + 1, r + h, col + w}})
			}
			if r == 0 {
				depth = max(depth, h)
			}
			matrix[r][col] = cell.Text
			col += w
		}
		for _, end := range occupied {
			if end <= r {
				return nil, nil, 0
			}
		}
	}
	return matrix, spans, depth
}
