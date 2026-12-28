package parser

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
)

func TestMinerUDevice(t *testing.T) {
	for _, data := range []string{"", "{}", `{"device":"cpu","pdf_image_tiers":["basic"]}`, `{"device":"cpu","small_backend":"onnx","pdf_image_tiers":["flash"]}`} {
		if basicDevice([]byte(data)) {
			t.Fatal(data)
		}
	}
	if !basicDevice([]byte(`{"device":"cpu","small_backend":"onnx","pdf_image_tiers":["flash","basic"]}`)) {
		t.Fatal("CPU 检测失败")
	}
}

func TestMinerUKitOffline(t *testing.T) {
	if os.Getenv("WEKBGO_TEST_MINERU") != "1" {
		t.Skip("需要 MinerU Kit、Basic 离线模型和 PyMuPDF")
	}
	sample := `import pymupdf as pdf, sys
with pdf.open() as doc:
 for i in (1,2):
  page=doc.new_page(width=600,height=760)
  page.insert_text((60,100),('Pressure valve' if i==1 else 'Storage tank')+' inspection', fontsize=28)
  page.insert_text((60,165),'Recorded sample '+str(i*247)+' after the monthly review.',fontsize=18)
  page.insert_text((60,200),'The inspection team signed the maintenance report.',fontsize=16)
 sys.stdout.buffer.write(doc.tobytes())`
	raw, e := exec.CommandContext(t.Context(), os.Getenv("WEKBGO_PYTHON"), "-I", "-B", "-c", sample).Output()
	if e != nil {
		t.Fatal(e)
	}
	options := Options{Mode: "mineru", MinerUMode: "local"}
	a, e := Parse(t.Context(), "离线试验.pdf", raw, options)
	if e != nil || !strings.HasPrefix(a.Engine, "mineru/local/basic/onnx/cpu/4.") || len(a.Pages) != 2 {
		t.Fatal(a.Engine, e, len(a.Pages))
	}
	for i, number := range []string{"247", "494"} {
		p := a.Pages[i]
		if p.Number != i+1 || !strings.Contains(p.Text, number) || len(p.Regions) < 2 || p.Review {
			t.Fatal(p)
		}
	}
	t.Log(a.Engine, len(a.Pages[0].Regions), len(a.Pages[1].Regions))
	t.Setenv("MINERU_MODEL_BASE_DIR", t.TempDir())
	if _, e = Parse(t.Context(), "缺模型.pdf", raw, options); e == nil || !strings.Contains(e.Error(), "离线模型") {
		t.Fatal(e)
	}
}

func TestLocalDiagnostics(t *testing.T) {
	for _, s := range []string{"mineru, version 2.5.4", "MinerU 4.0.0", "v3.1.2"} {
		if !minerVersion.MatchString(s) {
			t.Fatal(s)
		}
	}
	if minerVersion.MatchString("python 3.12.0") {
		t.Fatal("误用 Python 版本")
	}
	for log, label := range map[string]string{"CUDA out of memory": "显存", "cuda unavailable": "设备", "FileNotFoundError": "模型"} {
		if !strings.Contains(localFailure([]byte(log)).Error(), label) {
			t.Fatal(label)
		}
	}
}

func TestMinerULocalPages(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"document.md": "设备试验记录\n\n复核压力 25 MPa", "document_content_list.json": `[{"type":"text","text":"设备试验记录","page_idx":0,"bbox":[0,0,900,60]},{"type":"text","text":"复核压力 25 MPa","page_idx":1,"bbox":[10,10,900,120]}]`} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pages, err := localResult(t.Context(), dir, &types.ReadRequest{FileType: "pdf", FileContent: []byte("%PDF-1.7")})
	if err != nil || len(pages) != 2 || pages[1].Text != "复核压力 25 MPa" || len(pages[1].Regions) != 1 {
		t.Fatal(err, pages)
	}
}
func TestMinerUTableMatrix(t *testing.T) {
	p := Page{Text: `<table><tr><td rowspan="2">编号</td><td colspan="2">压力 MPa</td></tr><tr><td>入口</td><td>出口</td></tr><tr><td></td><td>-12.5</td><td></td></tr></table>`}
	extractTables(&p)
	if p.Review || len(p.Tables) != 1 || len(p.TableSpans) != 2 || p.Headers[2] != "压力 MPa / 出口" || p.Tables[0][2][0] != "" || p.Tables[0][2][1] != "-12.5" || p.Tables[0][2][2] != "" {
		t.Fatal(p)
	}
	for _, s := range []string{`<table><tr><td>A</td><td>B</td></tr><tr><td>1</td></tr></table>`, `<table><tr><td rowspan="3">A</td></tr><tr><td>2</td></tr></table>`} {
		p = Page{Text: s}
		extractTables(&p)
		if !p.Review || len(p.Tables) > 0 {
			t.Fatal(s)
		}
	}
}
