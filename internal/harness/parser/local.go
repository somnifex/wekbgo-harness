package parser

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

//go:embed reader.py
var script string

type limitedOutput struct {
	buf   bytes.Buffer
	limit int
}

func (b *limitedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.limit {
		return 0, ErrLimit
	}
	return b.buf.Write(p)
}
func (b *limitedOutput) Bytes() []byte { return b.buf.Bytes() }
func localEnv() []string {
	var env []string
	for _, k := range []string{"PATH", "ProgramFiles", "SYSTEMROOT", "TMPDIR", "TEMP", "TMP", "WINDIR", "LANG", "HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA", "TESSDATA_PREFIX", "WEKBGO_SHEET_ROWS", "WEKBGO_FIGURES", "WEKBGO_READER_LIB"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}
func runLocal(ctx context.Context, format string, b []byte, page int) ([]byte, error) {
	limit := 5 * time.Minute
	if (format == "pdf" || format == "native-pdf" || format == "text-pdf") && page == 0 {
		limit = 6 * time.Hour
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if py := os.Getenv("WEKBGO_PYTHON"); py != "" {
		return runReader(ctx, py, format, b, page)
	}
	interpreters := []string{"python", "python3"}
	if local := os.Getenv("LOCALAPPDATA"); filepath.IsAbs(local) {
		interpreters = append(interpreters, filepath.Join(local, "Programs", "DeepSeek Harness", "resources", "runtime", "primary-runtime", "dependencies", "python", "python.exe"))
	}
	var failure error
	for _, candidate := range interpreters {
		py, err := exec.LookPath(candidate)
		if err != nil || strings.Contains(strings.ToLower(filepath.ToSlash(py)), "/microsoft/windowsapps/") {
			continue
		}
		data, err := runReader(ctx, py, format, b, page)
		if !errors.Is(err, errDependency) {
			return data, err
		}
		failure = err
	}
	if failure == nil {
		failure = errors.New("本地文档解析需要 Python 3")
	}
	return nil, failure
}

var errDependency = errors.New("本地文档解析组件缺失")

var (
	ErrCheckpoint     = errors.New("页面断点缺失或写入失败，请检查磁盘并重试整件")
	ErrOfficeMissing  = errors.New("旧版 Office 需要安装 LibreOffice")
	ErrOfficeOutput   = errors.New("旧版 Office 转换结果无效，请检查格式或另存为新版文档")
	ErrPDFPassword    = errors.New("PDF 需要打开密码，请提供可直接打开的副本")
	ErrStartupTimeout = errors.New("本地文档解析器启动超时，请检查 Python 组件")
	ErrReaderTimeout  = errors.New("本地文档转换或识别超时")
)

type readerProcess struct {
	terminate func()
	py        string
	cmd       *exec.Cmd
	input     io.WriteCloser
	output    io.ReadCloser
	serial    uint32
	idle      *time.Timer
}

// 同一进程只处理一件原件，等待队列允许取消。超时与协议异常后丢弃整个进程。
type readerPool struct {
	slot    chan struct{}
	current *readerProcess
	timeout time.Duration
}

var localReader = readerPool{slot: make(chan struct{}, 1), timeout: 30 * time.Second}

var previewReader = readerPool{slot: make(chan struct{}, 1), timeout: 30 * time.Second}

func CloseReader() { localReader.close(); previewReader.close() }
func (pool *readerPool) close() {
	pool.slot <- struct{}{}
	defer func() { <-pool.slot }()
	pool.stop()
}
func (pool *readerPool) stop() {
	p := pool.current
	if p == nil {
		return
	}
	pool.current = nil
	if p.idle != nil {
		p.idle.Stop()
	}
	p.terminate()
	p.input.Close()
	p.output.Close()
	p.cmd.Wait()
}
func (pool *readerPool) start(py string) error {
	// Windows 的命令行有长度上限。只加载内嵌脚本，握手成功后才发送文档。
	bootstrap := fmt.Sprintf("import sys;exec(compile(sys.stdin.buffer.read(%d),'reader.py','exec'))", len(script))
	cmd := exec.Command(py, "-I", "-B", "-X", "utf8", "-c", bootstrap)
	cmd.Env = localEnv()
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return err
	}
	terminate, err := startProcess(cmd)
	if err != nil {
		input.Close()
		output.Close()
		return errDependency
	}
	pool.current = &readerProcess{terminate: sync.OnceFunc(terminate), py: py, cmd: cmd, input: input, output: output}
	return nil
}
func runReader(ctx context.Context, py, format string, data []byte, page int) ([]byte, error) {
	if page > 0 || format == "pdfinfo" || format == "components" {
		return previewReader.run(ctx, py, format, data, page)
	}
	return localReader.run(ctx, py, format, data, page)
}
func (pool *readerPool) run(ctx context.Context, py, format string, data []byte, page int) ([]byte, error) {
	select {
	case pool.slot <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-pool.slot }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p := pool.current; p != nil && (p.py != py || !slices.Equal(p.cmd.Env, localEnv())) {
		pool.stop()
	}
	if pool.current == nil {
		if err := pool.start(py); err != nil {
			return nil, err
		}
	}
	p := pool.current
	if p.idle != nil {
		p.idle.Stop()
	}
	cancel := context.AfterFunc(ctx, p.terminate)
	stream, _ := ctx.Value(streamKey{}).(*pdfStream)
	if format != "pdf" || page != 0 {
		stream = nil
	}
	window := 5 * time.Minute
	if p.serial == 0 {
		window = 30 * time.Second
	}
	idle := time.AfterFunc(window, p.terminate)
	out, err := p.exchange(format, data, page, stream, idle)
	if !idle.Stop() && ctx.Err() == nil {
		err = ErrReaderTimeout
		if p.serial == 0 {
			err = ErrStartupTimeout
		}
	}
	if !cancel() || err != nil {
		pool.stop()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}
	serial := p.serial
	p.idle = time.AfterFunc(pool.timeout, func() {
		pool.slot <- struct{}{}
		defer func() { <-pool.slot }()
		if pool.current == p && p.serial == serial {
			pool.stop()
		}
	})
	return out, nil
}
func (p *readerProcess) exchange(format string, data []byte, page int, stream *pdfStream, idle *time.Timer) ([]byte, error) {
	if p.serial == 0 {
		if _, err := io.WriteString(p.input, script); err != nil {
			return nil, errDependency
		}
		var hello [4]byte
		if _, err := io.ReadFull(p.output, hello[:]); err != nil || string(hello[:]) != "WKR1" {
			return nil, errDependency
		}
		if !idle.Reset(5 * time.Minute) {
			idle.Stop()
			return nil, ErrStartupTimeout
		}
	}
	p.serial++
	var skip string
	if stream != nil {
		skip = string(stream.skip)
	}
	if _, err := fmt.Fprintf(p.input, "%d %s %d %d%s\n", p.serial, format, len(data), page, skip); err != nil {
		return nil, ErrFormat
	}
	if _, err := p.input.Write(data); err != nil {
		return nil, ErrFormat
	}
	return receiveFrames(p.output, p.serial, page, stream, idle)
}
func readFrames(r io.Reader, serial uint32, page int) ([]byte, error) {
	return receiveFrames(r, serial, page, nil, nil)
}
func receiveFrames(r io.Reader, serial uint32, page int, stream *pdfStream, idle *time.Timer) ([]byte, error) {
	var buf bytes.Buffer
	count, begin, parts := 0, 0, 0
	if page == 0 {
		buf.WriteByte('[')
	}
	for {
		var h [9]byte
		if _, err := io.ReadFull(r, h[:]); err != nil || binary.BigEndian.Uint32(h[:]) != serial {
			return nil, ErrFormat
		}
		size := binary.BigEndian.Uint32(h[5:])
		if size > maxResult || buf.Len()+int(size) > maxResult-2 {
			return nil, ErrLimit
		}
		if h[4] == 'E' {
			if size != 0 || count == 0 || parts != 0 {
				return nil, ErrFormat
			}
			if page == 0 {
				buf.WriteByte(']')
			}
			return buf.Bytes(), nil
		}
		if h[4] == 'X' {
			if size > 128 {
				return nil, ErrFormat
			}
			code := make([]byte, size)
			if _, err := io.ReadFull(r, code); err != nil {
				return nil, ErrFormat
			}
			switch string(code) {
			case "READER_MEMORY":
				return nil, errors.New("本地解析内存不足，请分割文档后重试")
			case "NEED_RENDERER":
				return nil, fmt.Errorf("%w，请安装 pypdfium2、PyMuPDF 或 Poppler，或导入 PNG 页图", errDependency)
			case "NEED_OFFICE":
				return nil, ErrOfficeMissing
			case "OFFICE_OUTPUT":
				return nil, ErrOfficeOutput
			case "PDF_PASSWORD":
				return nil, ErrPDFPassword
			case "READER_TIMEOUT":
				return nil, ErrReaderTimeout
			case "MISSING_CHAPTER":
				return nil, errors.New("电子书章节缺失或不可读取")
			}
			if name, ok := strings.CutPrefix(string(code), "missing "); ok {
				switch name {
				case "pymupdf", "docx", "pptx", "openpyxl", "PIL", "pypdf", "numpy":
					return nil, fmt.Errorf("%w %s", errDependency, name)
				}
				return nil, errDependency
			}
			return nil, ErrFormat
		}
		if size == 0 || count >= maxPages || page == 0 && h[4] != 'P' && h[4] != 'C' || page > 0 && (h[4] != 'I' || count != 0) {
			return nil, ErrFormat
		}
		if parts == 0 {
			if count > 0 {
				buf.WriteByte(',')
			}
			begin = buf.Len()
		}
		if _, err := io.CopyN(&buf, r, int64(size)); err != nil {
			return nil, ErrFormat
		}
		if h[4] == 'C' {
			parts++
			if parts > 500000 {
				return nil, ErrLimit
			}
			continue
		}
		parts = 0
		if page == 0 && (buf.Bytes()[begin] != '{' || !json.Valid(buf.Bytes()[begin:])) {
			return nil, ErrFormat
		}
		count++
		if stream != nil {
			payload, err := stream.receive(count, buf.Bytes()[begin:])
			if err != nil {
				return nil, err
			}
			if payload != nil {
				if begin+len(payload) > maxResult-2 {
					return nil, ErrLimit
				}
				buf.Truncate(begin)
				buf.Write(payload)
			}
		}
		if idle != nil {
			if !idle.Reset(5 * time.Minute) {
				idle.Stop()
				return nil, ErrReaderTimeout
			}
		}
	}
}
func readLocal(ctx context.Context, format string, b []byte) ([]Page, error) {
	out, e := runLocal(ctx, format, b, 0)
	if e != nil {
		return nil, e
	}
	var pages []Page
	if json.Unmarshal(out, &pages) != nil {
		return nil, ErrFormat
	}
	return pages, nil
}
func Render(ctx context.Context, name string, data []byte, page int) ([]byte, error) {
	if e := preflight(name, data); e != nil {
		return nil, e
	}
	if !isVisual(ext(name)) || page < 1 || page > maxPages {
		return nil, ErrFormat
	}
	b, e := runLocal(ctx, ext(name), data, page)
	if e != nil {
		return nil, e
	}
	if !bytes.HasPrefix(b, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, ErrFormat
	}
	return b, nil
}
