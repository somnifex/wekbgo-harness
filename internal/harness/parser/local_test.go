package parser

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestReaderFrames(t *testing.T) {
	frame := func(id uint32, kind byte, data string) []byte {
		h := make([]byte, 9)
		binary.BigEndian.PutUint32(h, id)
		h[4] = kind
		binary.BigEndian.PutUint32(h[5:], uint32(len(data)))
		return append(h, data...)
	}
	for code, expected := range map[string]error{"NEED_OFFICE": ErrOfficeMissing, "OFFICE_OUTPUT": ErrOfficeOutput, "READER_TIMEOUT": ErrReaderTimeout} {
		if _, err := readFrames(bytes.NewReader(frame(1, 'X', code)), 1, 0); err != expected {
			t.Fatalf("%s %v", code, err)
		}
	}
	p := frame(1, 'P', "{}")
	end := frame(1, 'E', "")
	good := append(bytes.Clone(p), end...)
	out, e := readFrames(bytes.NewReader(good), 1, 0)
	if e != nil || string(out) != "[{}]" {
		t.Fatal(e)
	}
	partial := append(bytes.Clone(p), frame(1, 'C', "{")...)
	completed := append(append(bytes.Clone(partial), frame(1, 'P', "}")...), end...)
	out, e = readFrames(bytes.NewReader(completed), 1, 0)
	if e != nil || string(out) != "[{},{}]" {
		t.Fatal(e, string(out))
	}
	bad := frame(1, 'P', "")
	binary.BigEndian.PutUint32(bad[5:], maxResult+1)
	for _, data := range [][]byte{append(partial, end...), good[:len(good)-1], p, end, frame(2, 'P', "{}"), frame(1, '?', "{}"), bad, frame(1, 'P', "{},{}"), frame(1, 'X', "format")} {
		if value, e := readFrames(bytes.NewReader(data), 1, 0); e == nil || value != nil {
			t.Fatal(data)
		}
	}
}
func TestSpreadsheetBatches(t *testing.T) {
	py, err := exec.LookPath("python")
	if err != nil {
		t.Skip("缺少 Python")
	}
	fixture := `import openpyxl,datetime,sys,io
book=openpyxl.Workbook()
for s in (book.active,book.create_sheet('二表')):
 s.append(['比例','时间','公式'])
 s.append([0.125,datetime.time(8,30),'=1+1'])
 s['A2'].number_format='0.0%'
 s['B2'].number_format='hh:mm'
 s.append([1,2,3])
b=io.BytesIO();book.save(b);sys.stdout.buffer.write(b.getvalue())`
	data, err := exec.CommandContext(t.Context(), py, "-I", "-B", "-c", fixture).Output()
	if err != nil {
		t.Skip("需要 openpyxl")
	}
	var previous []Page
	for _, batch := range []string{"1", "500"} {
		t.Setenv("WEKBGO_SHEET_ROWS", batch)
		pool := readerPool{slot: make(chan struct{}, 1), timeout: 10 * time.Second}
		out, e := pool.run(t.Context(), py, "xlsx", data, 0)
		pool.close()
		if e != nil || !bytes.Contains(out, []byte("二表")) || bytes.Count(out, []byte("12.5%")) < 2 || !bytes.Contains(out, []byte("08:30")) || !bytes.Contains(out, []byte("公式无缓存")) {
			t.Fatal(e, string(out))
		}
		var pages []Page
		if json.Unmarshal(out, &pages) != nil || len(pages) != 2 || previous != nil && !reflect.DeepEqual(previous, pages) {
			t.Fatal("分批改变表格内容")
		}
		previous = pages
	}
}
func TestReaderReuse(t *testing.T) {
	py, err := exec.LookPath("python")
	if err != nil {
		t.Skip("缺少 Python")
	}
	pool := readerPool{slot: make(chan struct{}, 1), timeout: time.Second}
	defer pool.close()
	read := func() {
		t.Helper()
		out, e := pool.run(t.Context(), py, "html", []byte("<h1>处理记录</h1>\n正文"), 0)
		if e != nil || !bytes.Contains(out, []byte("正文")) {
			t.Fatal(e, string(out))
		}
	}
	read()
	process := pool.current
	read()
	if pool.current != process {
		t.Fatal("未复用进程")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = pool.run(ctx, py, "html", []byte("取消"), 0); err != context.Canceled {
		t.Fatal(err)
	}
	process.terminate()
	if _, err = pool.run(t.Context(), py, "html", []byte("中断"), 0); err == nil {
		t.Fatal("意外退出未报告")
	}
	pool.timeout = 30 * time.Millisecond
	read()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
		pool.slot <- struct{}{}
		closed := pool.current == nil
		<-pool.slot
		if closed {
			return
		}
	}
	t.Fatal("空闲后未退出")
}

func TestReaderReleasesDocuments(t *testing.T) {
	const fixture = `
from unittest.mock import MagicMock, patch
import types
# 中途停止迭代也要关闭工作簿。模拟异常，覆盖解析失败的释放路径。
book = MagicMock()
with patch.dict(sys.modules, openpyxl=types.SimpleNamespace(load_workbook=lambda *a, **k: book)):
    workbook_pages = lambda *args: iter([1,2])
    pages = spreadsheet(b'workbook')
    assert next(pages)==1
    pages.close()
    book.close.assert_called_once()
source = MagicMock()
source.n_frames = 129
with patch.dict(sys.modules, PIL=types.SimpleNamespace(Image=types.SimpleNamespace(open=lambda *_: source),ImageOps=None)):
    try:
        photo(b'image',0)
    except ValueError:
        pass
    else:
        raise AssertionError('帧数超限时应停止')
    source.close.assert_called_once()
document = MagicMock()
document.__enter__.return_value.needs_pass = True
with patch.dict(sys.modules, pymupdf=types.SimpleNamespace(open=lambda **kwargs: document,TOOLS=MagicMock())):
    try:
        pdf(b'pdf',0,None)
    except ValueError:
        pass
    else:
        raise AssertionError('加密文件应停止')
    document.__exit__.assert_called_once()
`
	cmd := exec.CommandContext(t.Context(), "python", "-I", "-B", "-X", "utf8", "-")
	cmd.Stdin = strings.NewReader("__name__='test'\n" + script + "\n" + fixture)
	if output, err := cmd.CombinedOutput(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			t.Skip("没有 Python 解释器")
		}
		t.Fatalf("%v %s", err, output)
	}
}
