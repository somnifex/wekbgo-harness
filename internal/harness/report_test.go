package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/search"
)

// 使用本地授权的公开 CSB 报告，行号与表格边界由原页标注。原件不随仓库分发。
func TestReportTables(t *testing.T) {
	path := os.Getenv("WEKBGO_CSB051")
	if path == "" {
		t.Skip("未指定 CSB051 样本")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const file = "CSB051.pdf"
	c := newCore(t)
	if err = c.store.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	imported := call(t, c, "import", result{"path": file})
	if imported["indexed"] != true {
		t.Fatal(imported)
	}
	raw, err := c.store.Cache(file)
	var doc parser.Artifact
	if err != nil || json.Unmarshal(raw, &doc) != nil || len(doc.Pages) != 107 || !strings.HasPrefix(doc.Hash, "c6f116a076a1539af892") {
		t.Fatal("原件版本不匹配", err)
	}
	// 时间表中的月份按原件保留，不自动修正。
	times := []string{"03:34:06.000 03:34:18.000 03:55:06.000 04:00:14.100 04:00:16.901 04:00:17.000 04:00:17.901 04:00:21.750", "04:00:24.983 04:00:26.233 04:00:30.000 04:00:32.873 04:00:37.101 04:01:01.100 04:01:11.505 04:01:12.101 04:01:13.101 04:01:13.250 04:01:37.101", "04:01:47.800 04:01:53.800 04:02:06.000 04:02:06.600 04:02:10.601 04:02:15.600 04:02:37.700 04:04:31.000 04:12:42.101 04:15:00.000", "04:19:00.000 04:22:00.000 04:39:00.000"}
	id, checked, chars, reads := 0, 0, 0, 0
	check := func(page int, got, want string) {
		if got != want {
			t.Fatalf("第 %d 页单元格不符", page)
		}
		checked++
		chars += len(want)
	}
	for n := 89; n <= 105; n++ {
		p := doc.Pages[n-1]
		want := n >= 90 && n <= 92 || n >= 99
		if (p.Continuation != nil) != want {
			t.Errorf("第 %d 页续表不符，表数 %d，待复核 %v", n, len(p.Tables), p.Review)
		}
		if n > 92 && n < 98 {
			continue
		}
		if len(p.Tables) != 1 || p.Review {
			t.Fatal(n)
		}
		rows := p.Tables[0][1:]
		if n < 93 {
			fields := strings.Fields(times[n-89])
			if len(rows) != len(fields) {
				t.Fatal(n)
			}
			for i, v := range fields {
				month := "Jun"
				if n == 90 && i == 2 {
					month = "Jan"
				}
				check(n, rows[i][0], "21 "+month+" 2019 "+v+" a.m.")
			}
		} else {
			if n > 98 {
				parts := []int{4, 4, 4, 2, 4, 2, 4}[n-99]
				if p.Continuation == nil || len(p.Continuation.Parts) != parts {
					t.Errorf("第 %d 页跨页列来源不符", n)
				}
				for _, col := range []int{0, 1, 2, 4, 5} {
					check(n, rows[0][col], "")
				}
				rows = rows[1:]
			}
			for _, r := range rows {
				id++
				check(n, r[0], fmt.Sprint(id))
			}
			check(n, rows[0][1], []string{"1,347", "642", "0", "807", "1,259", "365", "1,194", "1,565"}[n-98])
		}
	}
	if id != 107 {
		t.Fatal(id)
	}
	for _, q := range []struct {
		page int
		term string
	}{{89, "stripper"}, {90, "Depropanizer"}, {91, "UPS Failure"}, {92, "BLEVE"}, {99, "19,320"}, {105, "34,847"}} {
		for _, kw := range []bool{true, false} {
			found := false
			r, err := c.index.Search(t.Context(), search.Query{Query: q.term, KeywordsOnly: kw, Limit: 20})
			if err != nil {
				t.Fatal(err)
			}
			for _, hit := range r.Results {
				if hit.Kind != "table" || hit.Page != q.page || !strings.Contains(hit.Snippet, q.term) {
					continue
				}
				read := call(t, c, "read", result{"path": file, "page": hit.Page, "revision": hit.Revision})
				if !strings.Contains(read["content"].(string), q.term) {
					t.Fatal(hit.Page)
				}
				reads++
				found = true
				break
			}
			if !found {
				t.Errorf("第 %d 页缺少表格检索结果，关键词模式 %v", q.page, kw)
			}
		}
	}
	t.Logf("单元格 %d，字符 %d，原页回读 %d，导入至回读耗时 %s", checked, chars, reads, time.Since(start))
	checkReportTiles(t, file, data, doc.Pages[99])
}

// 第 100 页按原表的第 7 列、第 18 行切分。只回放本地文字层，原图不发送到模型。
func checkReportTiles(t *testing.T, file string, data []byte, page parser.Page) {
	t.Helper()
	const edge = 1250
	t.Setenv("WEKBGO_VLM_MAX_EDGE", "2200")
	img, err := parser.Render(t.Context(), file, data, page.Number)
	if err != nil {
		t.Fatal(err)
	}
	tiles, err := parser.PreviewTiles(t.Context(), img, page, edge)
	if err != nil || len(tiles) != 4 {
		t.Fatal(err, len(tiles))
	}
	table := page.Tables[0]
	if len(table) != 26 || len(table[0]) != 7 {
		t.Fatal("原表行列变化")
	}
	for i, tile := range tiles {
		cfg, e := png.DecodeConfig(bytes.NewReader(tile.Image))
		if e != nil || max(cfg.Width, cfg.Height) > edge {
			t.Fatal(i, e)
		}
		lo, hi := 0, 6
		if i%2 == 1 {
			lo, hi = 6, 7
		}
		var lines []string
		for j, row := range table {
			if j > 0 && (j < 17) != (i < 2) {
				continue
			}
			lines = append(lines, "|"+strings.ReplaceAll(strings.Join(row[lo:hi], "|"), "\n", "<br>")+"|")
			if j == 0 {
				lines = append(lines, "|"+strings.Repeat("---|", hi-lo))
			}
		}
		tiles[i] = parser.Tile{Region: tile.Region, Text: strings.Join(lines, "\n")}
	}
	slices.Reverse(tiles)
	merged, err := parser.MergeTiles(t.Context(), img, page, edge, tiles)
	if err != nil || merged.Review || len(merged.Regions) != 4 {
		t.Fatal(err, merged.Review)
	}
	b := merged.Regions[0].Box
	if math.Abs(b[2]*1623-1095) > 1 || math.Abs(b[3]*2100-1144) > 1 {
		t.Fatal("分区未落在原件行列边界", b)
	}
	lines := strings.Split(merged.Text, "\n")
	if len(lines) != len(table)+1 {
		t.Fatal("表头重复或数据缺失")
	}
	for i, row := range table {
		j := i
		if i > 0 {
			j++
		}
		if lines[j] != "|"+strings.ReplaceAll(strings.Join(row, "|"), "\n", "<br>")+"|" {
			t.Fatal("回放错行", i)
		}
	}
	t.Log("第 100 页四块逆序回放，26 行 7 列，边界误差不超过一个像素")
}
