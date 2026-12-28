package parser

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestOfficeTruncation(t *testing.T) {
	header := append([]byte{0xd0, 0xcf, 0x11, 0xe0, 0xa1, 0xb1, 0x1a, 0xe1}, make([]byte, 1528)...)
	header[28], header[29], header[30] = 0xfe, 0xff, 9
	for _, ext := range []string{"doc", "xls", "ppt", "wps", "et", "dps"} {
		for _, size := range []int{64, 512, 1024, 1535} {
			if Validate("broken."+ext, header[:size]) == nil {
				t.Fatal(ext, size)
			}
		}
	}
	header[48] = 2
	if Validate("out.doc", header) == nil {
		t.Fatal("目录扇区越界")
	}
}

func TestOfficeFailureCleanup(t *testing.T) {
	py, err := exec.LookPath("python")
	if err != nil {
		t.Skip("缺少 Python")
	}
	fixture := `import runpy
from unittest.mock import patch
reader = runpy.run_path('reader.py')
legacy = reader['legacy']
Path = reader['Path']
subprocess = reader['subprocess']
folders = []
def convert(args, **options):
    src = Path(args[-1])
    assert src.read_bytes() == b'fixture'
    folders.append(src.parent)
    if case == 'timeout':
        raise subprocess.TimeoutExpired(args, options['timeout'])
    if case == 'missing':
        raise FileNotFoundError()
    if case == 'error':
        raise subprocess.CalledProcessError(1, args)
    src.with_suffix('.xlsx').write_bytes(b'broken')
with patch('shutil.which', return_value='soffice'), patch('subprocess.run', side_effect=convert):
    for case in ('timeout','missing','error','invalid'):
        try:
            list(legacy('et', b'fixture'))
        except subprocess.TimeoutExpired:
            assert case == 'timeout'
        except ValueError as e:
            assert str(e) == ('NEED_OFFICE' if case == 'missing' else 'OFFICE_OUTPUT')
        else:
            raise AssertionError(case)
        assert not folders[-1].exists()
assert len(folders) == 4`
	cmd := exec.CommandContext(t.Context(), py, "-I", "-B", "-c", fixture)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
}

func TestOfficeConversion(t *testing.T) {
	if os.Getenv("WEKBGO_TEST_OFFICE") != "1" {
		t.Skip("需启用 LibreOffice 本地验收")
	}
	dir := t.TempDir()
	fixture := `import docx, openpyxl, pptx, subprocess, sys, os, shutil
from pathlib import Path
folder=Path(sys.argv[1])
word=docx.Document();word.add_paragraph('valve');word.save(folder/'doc.docx')
book=openpyxl.Workbook();book.active.append(['valve','item']);book.active.append(['A',12]);book.save(folder/'xls.xlsx')
deck=pptx.Presentation();deck.slides.add_slide(deck.slide_layouts[0]).shapes.title.text='valve';deck.save(folder/'ppt.pptx')
exe=shutil.which('soffice') or str(Path(os.environ['ProgramFiles'])/'LibreOffice/program/soffice.com')
for ext in ('doc','xls','ppt','ods'):
    name='xls' if ext=='ods' else ext
    subprocess.run([exe,'-env:UserInstallation='+(folder/'profile').as_uri(),'--headless','--convert-to',ext,'--outdir',str(folder),str(folder/(name+'.'+name+'x'))],check=True,timeout=90)`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-", dir)
	cmd.Stdin = strings.NewReader(fixture)
	if b, e := cmd.CombinedOutput(); e != nil {
		t.Fatal(e, string(b))
	}
	damaged, e := os.ReadFile(filepath.Join(dir, "doc.doc"))
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Parse(t.Context(), "damaged.doc", damaged[:64], Options{Mode: "local"}); e == nil {
		t.Fatal("损坏文档不可入库")
	}
	for _, file := range []string{"doc.doc", "xls.xls", "xls.ods", "ppt.ppt"} {
		t.Run(file, func(t *testing.T) {
			data, e := os.ReadFile(filepath.Join(dir, file))
			if e != nil {
				t.Fatal(e)
			}
			doc, e := Parse(t.Context(), file, data, Options{Mode: "local"})
			if e != nil || !strings.Contains(doc.Text, "valve") || doc.Hash != fmt.Sprintf("%x", sha256.Sum256(data)) {
				t.Fatal(e, doc.Text)
			}
		})
	}
}
