package parser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
)

func TestLocalText(t *testing.T) {
	for _, tt := range []struct{ name, data, want string }{{"文件.MD", "# 标题\n正文", "# 标题"}, {"金额.csv", "年份,净值,备注\n2026,0,", "| 2026 | 0 |  |"}, {"数据.json", `{"金额":0}`, "金额"}} {
		doc, e := Parse(t.Context(), tt.name, []byte(tt.data), Options{Mode: "local"})
		if e != nil || !strings.Contains(doc.Text, tt.want) || doc.Hash == "" || len(doc.Pages) != 1 {
			t.Fatal(tt.name, doc, e)
		}
	}
	for _, name := range []string{"bad.xlsx", "bad.pdf", "bad.exe", "bad.json"} {
		if _, e := Parse(t.Context(), name, []byte("invalid")); e == nil {
			t.Fatal(name)
		}
	}
}
func TestReviewIsolationAndOffsets(t *testing.T) {
	a := Artifact{Pages: []Page{{Number: 1, Text: "甲🌻"}, {Number: 2, Text: "unverified", Review: true}, {Number: 3, Text: "乙"}}}
	doc, e := a.Finalize(t.Context())
	if e != nil || doc.Text != "甲🌻\n\n乙" || doc.Pages[2].Start != 4 || doc.Pages[2].End != 5 || len(doc.Review) != 1 {
		t.Fatal(doc, e)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = a.Finalize(ctx); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	a.Pages[0].Blank = true
	if _, e = a.Finalize(t.Context()); !errors.Is(e, ErrFormat) {
		t.Fatal(e)
	}
}
func TestPageBoundaries(t *testing.T) {
	result := types.ReadResult{MarkdownContent: "首行\n次行", SourceBlocks: []types.SourceBlock{{Start: 0, End: 2, Locator: types.SourceLocator{Page: 1}}, {Start: 3, End: 5, Locator: types.SourceLocator{Page: 3}}}}
	pages, e := splitPages(&result)
	if e != nil || len(pages) != 2 || pages[1].Text != "次行" || pages[1].Number != 3 {
		t.Fatal(pages, e)
	}
}
func TestVLMContract(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Method != "POST" {
			t.Error("unexpected route")
		}
		json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": `{"page":2,"text":"见表","review":false}`}}}})
	}))
	defer server.Close()
	o := Options{Endpoint: server.URL + "/v1", Model: "fixture"}
	if _, e := vision(t.Context(), []byte("%PDF-1.7"), 2, o); e == nil {
		t.Fatal("PDF 原件不得发往 VLM")
	}
	if _, e := vision(t.Context(), []byte{1}, 1, o); e == nil {
		t.Fatal("拒绝非图片字节")
	}
	p, e := vision(t.Context(), []byte("\x89PNG\r\n\x1a\n"), 2, o)
	if e != nil || p.Text != "见表" {
		t.Fatal(p, e)
	}
	if _, e = Parse(t.Context(), "示例.pdf", []byte("%PDF-1.7"), Options{Mode: "mineru", MinerUMode: "cloud", AllowRemote: true}); e == nil || !strings.Contains(e.Error(), "PDF 原件") {
		t.Fatal(e)
	}
}
func TestLocalReader(t *testing.T) {
	tests := []struct{ name, setup, want string }{
		{"插图.docx", "import docx; from PIL import Image; img=io.BytesIO(); Image.new('RGB',(10,10)).save(img,format='PNG'); d=docx.Document(); d.add_heading('标题',level=1); d.add_picture(img); c=d.add_table(rows=1,cols=1).cell(0,0); c.text='正文'; c.add_table(rows=1,cols=1).cell(0,0).text='嵌套'; d.add_paragraph('结束'); d.save(out)", "嵌套"},
		{"缺图.docx", "import docx,zipfile; from PIL import Image; img=io.BytesIO(); Image.new('RGB',(10,10)).save(img,format='PNG'); d=docx.Document(); d.add_heading('标题',level=2); d.add_picture(img); d.add_paragraph('后续正文'); tmp=io.BytesIO(); d.save(tmp); src=zipfile.ZipFile(tmp); dest=zipfile.ZipFile(out,'w'); [dest.writestr(k,src.read(k)) for k in src.namelist() if not k.startswith('word/media/')]; dest.close()", "后续正文"},
		{"缺列.docx", "import docx; d=docx.Document(); t=d.add_table(rows=2,cols=2); t.cell(0,0).text='类别'; r=t.rows[1]._tr; r.remove(r.tc_lst[1]); d.add_paragraph('核对记录'); d.save(out)", "核对记录"},
		{"合同.docx", "import docx; d=docx.Document(); d.add_paragraph('审批记录'); d.save(out)", "审批记录"},
		{"报表.xlsx", "import openpyxl; d=openpyxl.Workbook(); d.active.append(['项目','百分比']); d.active.append(['完成率',0.25]); d.active['B2'].number_format='0%'; d.active.merge_cells('B1:C1'); d.save(out)", "25%"},
		{"合并.xlsx", "import openpyxl; d=openpyxl.Workbook(); s=d.active; s.append(['工区','进度','']); s.append(['','完成率','预期']); s.append(['甲',0.256,'=1+1']); s.append(['',1,2]); s.merge_cells('A1:A2'); s.merge_cells('B1:C1'); s.merge_cells('A3:A4'); s['B3'].number_format='0.0%'; d.create_sheet('核对').append(['项目']); d.save(out)", "25.6%"},
		{"插图.pptx", "import pptx; from PIL import Image; img=io.BytesIO(); Image.new('RGB',(10,10)).save(img,format='PNG'); d=pptx.Presentation(); a,b,c=[d.slides.add_slide(d.slide_layouts[6]) for _ in range(3)]; a.shapes.add_picture(img,10,10); c.shapes.add_picture(img,10,10); d.save(out)", "attachment:"},
		{"课件.pptx", "import pptx; d=pptx.Presentation(); s=d.slides.add_slide(d.slide_layouts[0]); s.shapes.title.text='演示标题'; d.save(out)", "演示标题"},
		{"双栏.pdf", "import pymupdf; d=pymupdf.open(); pages=[d.new_page() for i in range(3)]; [(p.insert_text((60,32),'Standard report'),p.insert_text((60,94),'Pressure tests',fontsize=21),[p.insert_text((x,140+24*i),f'{label}{i:02d} 25 MPa') for i in range(12) for x,label in [(65,'Left'),(335,'Right')]],p.insert_text((60,700),'[1] Nominal',fontsize=8)) for p in d]; d.save(out)", "Pressure tests"},
		{"报告.pdf", "import pymupdf; d=pymupdf.open(); p=d.new_page(); p.insert_text((60,100),'Annual Results'); d.new_page(); d.save(out)", "Annual Results"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-X", "utf8", "-c", "import io,sys; out=io.BytesIO(); "+tt.setup+"; sys.stdout.buffer.write(out.getvalue())")
			b, e := cmd.Output()
			if e != nil {
				if ex, ok := e.(*exec.ExitError); ok && !strings.Contains(string(ex.Stderr), "ModuleNotFoundError") {
					t.Fatal(string(ex.Stderr))
				}
				t.Skip("未安装对应的 Python 组件")
			}
			a, e := Parse(t.Context(), tt.name, b, Options{Mode: "local"})
			if e != nil || !strings.Contains(a.Text, tt.want) {
				t.Fatal(e, a.Text)
			}
			if tt.name == "缺图.docx" || tt.name == "缺列.docx" {
				p := a.Pages[0]
				if len(p.ReviewBlocks) != 1 || p.ReviewBlocks[0] != len(p.Blocks)-1 || len(p.Attachments) > 0 || p.Review {
					t.Fatal(p)
				}
				if tt.name == "缺图.docx" && p.Text != "## 标题\n\n[图片缺失]\n\n后续正文" {
					t.Fatal(p.Text)
				}
			}
			if tt.name == "插图.docx" {
				p := a.Pages[0]
				if len(p.Blocks) != 4 || len(p.Attachments) != 1 || len(p.Tables) != 2 || string([]rune(p.Text)[p.Blocks[3][0]:p.Blocks[3][1]]) != "结束" {
					t.Fatal(p)
				}
			}
			if tt.name == "插图.pptx" && (len(a.Pages) != 3 || !a.Pages[1].Blank || len(a.Pages[0].Attachments) != 1 || len(a.Pages[2].Attachments) != 1 || a.Pages[0].Attachments[0] != a.Pages[2].Attachments[0]) {
				t.Fatal(a.Pages)
			}
			if tt.name == "合并.xlsx" {
				p := a.Pages[0]
				if len(a.Pages) != 2 || p.HeaderRows != 2 || len(p.Headers) != 3 || p.Headers[1] != "进度 / 完成率" || p.Inherited[4][1] != "甲" || p.Tables[0][3][0] != "" || p.Cells["C3"].Formula != "1+1" || !strings.Contains(p.Text, "公式无缓存") {
					t.Fatal(a.Pages)
				}
			}
			if tt.name == "报表.xlsx" && (len(a.Pages[0].Merged) != 1 || a.Pages[0].Merged[0] != "B1:C1") {
				t.Fatal(a.Pages[0].Merged)
			}
			if tt.name == "双栏.pdf" {
				if len(a.Pages) != 3 || strings.Contains(a.Text, "Standard report") {
					t.Fatal(a.Text)
				}
				for _, p := range a.Pages {
					if !strings.HasPrefix(p.Text, "# Pressure tests") || !strings.HasSuffix(p.Text, "[1] Nominal") || strings.Count(p.Text, "25 MPa") != 24 || !p.Regions[0].Margin || len(p.Regions[1].Characters) != 14 {
						t.Fatal(p.Text)
					}
					pos := -1
					for _, side := range []string{"Left", "Right"} {
						for i := 0; i < 12; i++ {
							label := fmt.Sprintf("%s%02d", side, i)
							next := strings.Index(p.Text, label)
							if next <= pos || strings.Count(p.Text, label) != 1 {
								t.Fatal(p.Text)
							}
							pos = next
						}
					}
				}
			}
			if tt.name == "报告.pdf" {
				if len(a.Pages) != 2 || !a.Pages[1].Blank || len(a.Pages[0].Regions) == 0 {
					t.Fatal(a.Pages)
				}
				png, e := Render(t.Context(), tt.name, b, 1)
				if e != nil || len(png) < 100 {
					t.Fatal(e)
				}
			}
		})
	}
}
func TestEnvironment(t *testing.T) {
	t.Setenv("WEKBGO_MINERU_KEY", "private")
	for _, v := range localEnv() {
		if strings.Contains(v, "WEKBGO_") {
			t.Fatal("credentials passed to local worker")
		}
	}
}

func TestScannedTable(t *testing.T) {
	fixture := `
from PIL import Image, ImageDraw
import numpy
im = Image.new('L', (300, 200), 255)
draw = ImageDraw.Draw(im)
for x in (10, 100, 200, 290):
    draw.line((x, 10, x, 190), fill=140, width=2)
for y in (10, 100, 190):
    draw.line((10, y, 290, y), fill=140, width=2)
words = [dict(text='A', box=[.1, .2, .2, .3]), dict(text='0', box=[.75, .6, .82, .7])]
rows, outside, unsure = scan_grid(im, words)
assert not unsure and not outside and rows == [['A', '', ''], ['', '', '0']]
framed=Image.new('L',(300,260),255)
framed.paste(im,(0,30))
for y in [10,243,249]:ImageDraw.Draw(framed).line((0,y,299,y),fill=100,width=2)
assert len(scan_grid(framed,[])[0])==2
tilted = im.rotate(4, expand=True, fillcolor=255)
fixed, angle = straighten_grid(tilted)
assert abs(angle+4) <= .75, angle
assert len(scan_grid(fixed, [])[0]) == 2
center = dict(box=[.45,.45,.55,.55])
original_box(center, fixed, tilted, angle)
assert abs(center['box'][0] + center['box'][2] - 1) < 1e-6
draw.rectangle((110, 30, 145, 60), fill=0)
assert scan_grid(im, words)[2]
extra = list(words)
cells, _, unsure = scan_grid(im, extra, lambda cut: [dict(text='重读', confidence=.95, box=[.1,.3,.4,.6])])
assert not unsure and cells[0][1] == '重读' and .33 < extra[-1]['box'][0] < .5
attempts=[]
def retry(cut):
    attempts.append(cut.size)
    if len(attempts)==1: return []
    assert cut.getpixel((0,0))==255
    return [dict(text='-15%',confidence=.99,box=[.2,.2,.5,.5])]
extra=list(words)
rows,_,unsure=scan_grid(im,extra,retry)
assert not unsure and rows[0][1]=='-15%' and len(attempts)==2 and attempts[1][0]==attempts[0][0]+24
assert .33 < extra[-1]['box'][0] < .5 and .05 < extra[-1]['box'][1] < .5
busy=im.copy()
for x,y in [(230,30),(30,130),(130,130)]: ImageDraw.Draw(busy).rectangle((x,y,x+18,y+18),fill=0)
attempts.clear()
issues=[]
_,_,unsure=scan_grid(busy,list(words),lambda crop: attempts.append(crop.size),issues=issues)
assert unsure and len(attempts)==4 and len(issues)==4, (attempts,issues)
draw.rectangle((95, 15, 105, 95), fill=255)
issues=[]
suspects=[]
assert scan_grid(im, words, issues=issues, suspects=suspects)[2] and issues==[[1,2]]
assert len(suspects)==1 and suspects[0]['reason']=='表格边界不清'
x,y,x1,y1=suspects[0]['box']
assert .32<x<.35 and .04<y<.07 and .65<x1<.68 and .49<y1<.52
merged=[]
cells,_,unsure=scan_grid(im,[dict(text='合并',box=[.2,.2,.43,.3])],merged=merged)
assert not unsure and merged==[[1,1,1,2]] and cells[0][:2]==['合并','']
`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-X", "utf8", "-")
	cmd.Stdin = strings.NewReader("__name__='test'\n" + script + "\n" + fixture)
	if output, err := cmd.CombinedOutput(); err != nil {
		if strings.Contains(string(output), "ModuleNotFoundError") || errors.Is(err, exec.ErrNotFound) {
			t.Skip("未安装扫描表格 Python 依赖")
		}
		t.Fatalf("%v %s", err, output)
	}
}
