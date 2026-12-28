package harness

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/search"
)

// 生成文档与验收标注分离。前 3 页为连续表，第 4 页换标题，第 5 页重新编号。
func TestTableQuality(t *testing.T) {
	if testing.Short() {
		t.Skip("需要 PyMuPDF")
	}
	c := newCore(t)
	const file = "仪表记录.pdf"
	const fixture = `
import sys, pymupdf
pdf=pymupdf.open()
for i in range(5):
    p=pdf.new_page(width=450,height=360)
    p.insert_text((45,35),'Vessels' if i<3 else 'Pumps', fontsize=13)
    for x in [40,120,300,410]: p.draw_line((x,50),(x,320))
    for y in [50,140,230,320]: p.draw_line((40,y),(410,y))
    for r in range(3):
        k=i*2+r
        cells=['ID','Equipment','Change'] if not r else [str(k if i<4 else r),'VALVE%03d'%k, ('-12.5%' if r==1 else '')]
        for x,text in zip([55,140,325],cells):
            if text:p.insert_text((x,95+90*r),text,fontsize=12)
sys.stdout.buffer.write(pdf.tobytes())
`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-c", fixture)
	data, err := cmd.Output()
	if err != nil {
		if ex, ok := err.(*exec.ExitError); ok && strings.Contains(string(ex.Stderr), "ModuleNotFoundError") {
			t.Skip("缺少 PyMuPDF")
		}
		t.Fatal(err)
	}
	if err := c.store.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	imported := call(t, c, "import", result{"path": file})
	if imported["indexed"] != true {
		t.Fatal(imported)
	}
	raw, err := c.store.Cache(file)
	var doc parser.Artifact
	if err != nil || json.Unmarshal(raw, &doc) != nil || len(doc.Pages) != 5 {
		t.Fatal(err)
	}
	cells, reads, chars := 0, 0, 0
	for i, page := range doc.Pages {
		if page.Number != i+1 || len(page.Tables) != 1 || len(page.Tables[0]) != 3 || (page.Continuation != nil) != (i == 1 || i == 2) {
			t.Fatal(i, page.Text, page.Continuation)
		}
		for j, row := range page.Tables[0] {
			expected := []string{"ID", "Equipment", "Change"}
			if j > 0 {
				n := i*2 + j
				id := n
				if i == 4 {
					id = j
				}
				expected = []string{fmt.Sprint(id), fmt.Sprintf("VALVE%03d", n), ""}
				if j == 1 {
					expected[2] = "-12.5%"
				}
			}
			if len(row) != 3 {
				t.Fatal(i, j, row)
			}
			for k, v := range expected {
				if row[k] != v {
					t.Fatal(i, j, k, row, v)
				}
				cells++
				chars += len(v)
			}
			if j == 0 {
				continue
			}
			for _, kw := range []bool{true, false} {
				r, err := c.index.Search(t.Context(), search.Query{Query: expected[1], KeywordsOnly: kw})
				if err != nil {
					t.Fatal(err)
				}
				found := false
				for _, hit := range r.Results {
					if hit.Kind != "table" || len(hit.Cells) != 3 || hit.Cells[1] != expected[1] {
						continue
					}
					if hit.Page != i+1 || hit.Row != j+1 || len(hit.CellBoxes) != 3 {
						t.Fatal(hit)
					}
					read := call(t, c, "read", result{"path": file, "page": hit.Page, "revision": hit.Revision})
					if !strings.Contains(read["content"].(string), expected[1]) {
						t.Fatal(hit)
					}
					reads++
					found = true
					break
				}
				if !found {
					t.Fatal("缺少行", expected[1], kw)
				}
			}
		}
	}
	t.Logf("字符 %d，单元格 %d，连续边界 2，独立边界 2，错并 0，漏行 0，原页回读 %d，外部请求 0，耗时 %s", chars, cells, reads, time.Since(start))
}
