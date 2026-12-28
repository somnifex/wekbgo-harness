package parser

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

func TestFinancialStatements(t *testing.T) {
	path := os.Getenv("WEKBGO_BERKSHIRE_2024")
	if path == "" {
		t.Skip("需要伯克希尔 2024 年报及 PyMuPDF")
	}
	data, err := exec.CommandContext(t.Context(), os.Getenv("WEKBGO_PYTHON"), "-I", "-B", "-c", `import hashlib,sys,pymupdf
from pathlib import Path
raw=Path(sys.argv[1]).read_bytes()
assert hashlib.sha256(raw).hexdigest()=='6aa0a501680c50a57e0a1a2e841b46800e1fed828a8a7889d83d8eae7953e4bb'
with pymupdf.open(stream=raw,filetype='pdf') as source,pymupdf.open() as doc:
 doc.insert_pdf(source,from_page=87,to_page=91)
 sys.stdout.buffer.write(doc.tobytes())`, path).Output()
	if err != nil {
		t.Fatal(err)
	}
	a, err := Parse(t.Context(), "年报.pdf", data, Options{Mode: "local"})
	if err != nil || len(a.Pages) != 5 || len(a.Review) != 0 {
		t.Fatal(err, a.Review)
	}
	for i, p := range a.Pages {
		if len(p.Tables) == 0 || p.Continuation != nil || !strings.Contains(p.Text, "dollars in millions") {
			t.Fatal(i+88, p.Continuation)
		}
		for _, table := range p.Tables {
			for _, row := range table {
				for _, v := range row {
					if v == ")" {
						t.Errorf("第 %d 页金额拆分 %v", i+88, row)
					}
				}
			}
		}
	}
	if len(a.Pages[0].Tables[0]) != 28 || len(a.Pages[1].Tables[0]) != 32 || a.Pages[1].ContinuationReview == "" {
		t.Fatal("资产与负债两张表应独立保留并提示核对")
	}
	if !slices.Equal(a.Pages[1].Tables[0][25], []string{"Accumulated other comprehensive income", "", "(3,584)", "", "", "", "(3,763)", ""}) {
		t.Fatal(a.Pages[1].Tables[0][25])
	}
	for i, value := range []string{"(67,899)", "(21,998)", "(21,998)"} {
		if !strings.Contains(a.Pages[i+2].Text, value) {
			t.Fatal(i+90, value)
		}
	}
}

func TestGeometry(t *testing.T) {
	const fixture = `
import pymupdf as fitz
from PIL import Image
values=[['(12.50',')','','(wrong',')','(33',')']]
boxes=[[[0,0,.15,.2],[.15,0,.16,.2],None,[.2,0,.4,.2],[.4,0,.41,.2],[.5,0,.7,.2],[.7,0,.9,.2]]]
join_accounting_marks(values,boxes)
assert values==[['(12.50)','','','(wrong',')','(33',')']]
assert boxes[0][:2]==[[0,0,.16,.2],None]
# 正文分两栏，右侧另有一条短注，正文行宽超过页面中线。
parts=[(fitz.Rect(x,y,x+w,y+10),label+str(y)) for y in range(10,60,10) for x,w,label in [(30,290,'A'),(350,100,'B')]]
parts.append((fitz.Rect(530,20,590,30),'Side'))
assert reading_order(parts,600).splitlines()==[s+str(y) for s in 'AB' for y in range(10,60,10)]+['Side']
rows=[(fitz.Rect(x,y,x+80,y+10),label+str(y)) for y in range(10,60,10) for x,label in [(30,'A'),(210,'B'),(410,'C')]]
assert reading_order(rows,600).splitlines()==[s+str(y) for s in 'ABC' for y in range(10,60,10)]
unsplit=[(fitz.Rect(x,y,x+220,y+10),str(y)) for y,x in enumerate([10,135,25,140,50,150])]
assert reading_order(unsplit,600).splitlines()==list('012345')
# 左栏内的小标题跨两列子栏，右栏从顶到底连续，插图旁的行宽缩短。
left=[(fitz.Rect(30,5,283,15),'## Head')]
left += [(fitz.Rect(x,y,x+90,y+9),tag+str(y)) for y in [20,30,40] for x,tag in [(30,'L'),(178,'M')]]
right=[(fitz.Rect(340,y,420 if 20<=y<=40 else 550,y+9),'R'+str(y)) for y in [5,15,25,35,45,55]]
assert reading_order(left+right,600).splitlines()==['## Head','L20','L30','L40','M20','M30','M40']+[v for _,v in right]
wrap=fitz.open()
p=wrap.new_page(width=600,height=400)
im=Image.new('RGB',(60,60),'grey')
p.insert_image(fitz.Rect(452,98,540,186),stream=output_image(im))
for n in range(8):
    p.insert_text((30,80+n*20),'Left row '+str(n))
    p.insert_text((320,80+n*20),('Right' if 1<=n<=5 else 'Right column')+' row '+str(n))
p=wrap.new_page(width=600,height=400)
for i in range(2):p.insert_text((50,100),'Same position')
items=[]
pdf(wrap.tobytes(),0,items.append)
assert items[0]['text'].splitlines()==['Left row '+str(n) for n in range(8)]+[('Right' if 1<=n<=5 else 'Right column')+' row '+str(n) for n in range(8)]
assert not items[0]['review'] and items[1]['review'] and len(items[1]['regions'])==2
source=fitz.open()
for angle in range(0,360,90):
    p=source.new_page(width=360,height=260)
    p.insert_text((90,95),'A92')
    p.set_cropbox(fitz.Rect(30,30,330,230))
    p.set_rotation(angle)
data=source.tobytes()
results=[]
pdf(data,0,results.append)
assert len(results)==4
for i,item in enumerate(results):
    g=item['geometry']
    im=Image.open(io.BytesIO(pdf(data,i+1,None)))
    assert g['rotation']==i*90 and g['crop']==[30,30,330,230]
    if shutil.which('pdftoppm'):
        independent=Image.open(io.BytesIO(render_poppler(data,i+1)))
        assert all(abs(x-y)<=1 for x,y in zip(im.size,independent.size)),(im.size,independent.size)
    expected=fitz.Rect(source[i].get_text('words')[0][:4]) * source[i].rotation_matrix
    for j,v in enumerate(item['regions'][0]['box']):
        assert abs(v*im.size[j%2]-expected[j]*g['scale'])<=1
ocr=lambda im:[]
frames=[Image.new('RGB',(128,64),v) for v in ['white','black','red']]
b=io.BytesIO();frames[0].save(b,format='TIFF',save_all=True,append_images=frames[1:])
assert [p['geometry']['frame'] for p in photo(b.getvalue(),0)]==[1,2,3]
original_limit=MAX_PIXELS
MAX_PIXELS=128*64-1
try:
    photo(b.getvalue(),0)
    raise AssertionError('未限制像素')
except ValueError:
    pass
finally:
    MAX_PIXELS=original_limit
many=io.BytesIO();frames[0].save(many,format='TIFF',save_all=True,append_images=[frames[1]]*128)
try:
    photo(many.getvalue(),0)
    raise AssertionError('未限制帧数')
except ValueError:
    pass
assert Image.open(io.BytesIO(photo(b.getvalue(),3))).getpixel((10,10))==(255,0,0)
exif=Image.Exif();exif[274]=6
b=io.BytesIO();frames[0].save(b,format='JPEG',exif=exif)
g=photo(b.getvalue(),0)[0]['geometry']
assert g['orientation']==6 and g['pixels']==[64,128] and g['inverseGrid']==[1,0,0,0,1,0,0,0,1]
import math
source=frames[0]
rot=source.rotate(4,expand=True)
a,b,c,d,e,f=inverse_grid(rot,source,4)[:6]
for u,v in [(0,0),(0,1),(1,0),(1,1)]:
    x,y=(u-.5)*source.width,(v-.5)*source.height
    t=math.radians(4)
    x1=(math.cos(t)*x+math.sin(t)*y)/rot.width+.5
    y1=(-math.sin(t)*x+math.cos(t)*y)/rot.height+.5
    assert abs(a*x1+b*y1+c-u)<1e-6 and abs(d*x1+e*y1+f-v)<1e-6
`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-X", "utf8", "-")
	cmd.Stdin = strings.NewReader("__name__='test'\n" + script + "\n" + fixture)
	if output, err := cmd.CombinedOutput(); err != nil {
		if strings.Contains(string(output), "ModuleNotFoundError") || errors.Is(err, exec.ErrNotFound) {
			t.Skip("缺少文档组件")
		}
		t.Fatalf("%v %s", err, output)
	}
}
