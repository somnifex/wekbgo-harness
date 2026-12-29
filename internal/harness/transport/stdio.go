// Package transport serves a bounded, cancellable JSON-lines stream.
package transport

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/progress"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
)

func publicError(err error) string {
	var pathErr *os.PathError
	var linkErr *os.LinkError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) {
		return "无法访问文件，请检查路径与权限"
	}
	msg := err.Error()
	for _, name := range []string{"WEKBGO_MINERU_KEY", "WEKBGO_EMBEDDING_KEY", "WEKBGO_RERANK_KEY", "WEKBGO_LAYOUT_KEY", "WEKBGO_ROOT", "WEKBGO_VLM_KEY"} {
		if value := os.Getenv(name); value != "" {
			msg = strings.ReplaceAll(msg, value, "***")
		}
	}
	if len(msg) > 1024 {
		return "操作失败，请检查配置或文件格式"
	}
	return msg
}

type request struct {
	Track      bool
	V          int
	ID, Method string
	Params     json.RawMessage
}
type Handler func(context.Context, string, json.RawMessage) (any, error)

// Serve 处理完整的批量输入，读完后排空队列。
func Serve(in io.Reader, out io.Writer, run Handler) error {
	return serve(in, out, run, nil)
}

// ServeSession 的输入管道由宿主持有。断连时撤销正在执行和仍在排队的请求。
func ServeSession(in io.ReadCloser, out io.Writer, run Handler) error {
	return serve(in, out, run, in.Close)
}

func serve(in io.Reader, out io.Writer, run Handler, disconnect func() error) error {
	session, stop := context.WithCancel(context.Background())
	defer stop()
	var mu, output sync.Mutex
	var writeErr error
	write := func(frame map[string]any) {
		output.Lock()
		defer output.Unlock()
		if writeErr != nil {
			return
		}
		data, err := json.Marshal(frame)
		// 超大页图或目录只拒绝当前请求，避免宿主因超长帧关闭整个进程。
		if err == nil && len(data) >= 24<<20 {
			data, err = json.Marshal(map[string]any{"v": 1, "id": frame["id"], "error": map[string]string{"code": "TOO_LARGE", "message": "响应过大"}})
		}
		if err == nil {
			_, err = out.Write(append(data, '\n'))
		}
		if writeErr = err; writeErr != nil {
			stop()
			if disconnect != nil {
				_ = disconnect()
			}
		}
	}
	active := map[string]context.CancelFunc{}
	send := func(id string, result any, code, msg string, reviewPage int) {
		r := map[string]any{"v": 1, "id": id}
		if code != "" {
			details := map[string]any{"code": code, "message": msg}
			if reviewPage > 0 {
				details["reviewPage"] = reviewPage
			}
			r["error"] = details
		} else {
			r["result"] = result
		}
		write(r)
	}
	type work struct {
		request
		ctx context.Context
	}
	queue := make(chan work, 16)
	// 浏览只读取文件及已提交索引，不共享模型预览状态。单独排队，避免等待整份文档解析。
	browse := make(chan work, cap(queue))
	records := make(chan work, cap(queue))
	queries := make(chan work, cap(queue))
	var workers sync.WaitGroup

	process := func(items <-chan work) {
		defer workers.Done()
		for r := range items {
			ctx := r.ctx
			var res any
			err := ctx.Err()
			if err == nil {
				res, err = run(ctx, r.Method, r.Params)
			}
			mu.Lock()
			active[r.ID]()
			delete(active, r.ID)
			mu.Unlock()
			if err == nil {
				send(r.ID, res, "", "", 0)
			} else {
				code := "CORE_ERROR"
				var minerErr parser.MinerUError
				var budget parser.BudgetError
				switch {
				case errors.As(err, &budget):
					code, err = "PARSE_BUDGET", budget
				case errors.As(err, &minerErr):
					code = "MINERU_LOCAL"
					err = minerErr
				case errors.Is(err, parser.ErrOfficeMissing):
					code, err = "OFFICE_MISSING", parser.ErrOfficeMissing
				case errors.Is(err, parser.ErrOfficeOutput):
					code, err = "OFFICE_OUTPUT", parser.ErrOfficeOutput
				case errors.Is(err, parser.ErrCheckpoint):
					code, err = "CHECKPOINT", parser.ErrCheckpoint
				case errors.Is(err, parser.ErrPDFPassword):
					code, err = "PDF_PASSWORD", parser.ErrPDFPassword
				case errors.Is(err, parser.ErrFormat):
					code, err = "FORMAT", parser.ErrFormat
				case errors.Is(err, parser.ErrLimit):
					code, err = "LIMIT", parser.ErrLimit
				case errors.Is(err, parser.ErrStartupTimeout):
					code, err = "READER_START_TIMEOUT", parser.ErrStartupTimeout
				case errors.Is(err, parser.ErrReaderTimeout):
					code, err = "READER_TIMEOUT", parser.ErrReaderTimeout
				case search.IsFull(err):
					code = "INDEX_FULL"
				case errors.Is(err, vault.ErrConflict), errors.Is(err, os.ErrExist):
					code = "CONFLICT"
				case errors.Is(err, os.ErrNotExist):
					code = "NOT_FOUND"
				case errors.Is(err, vault.ErrPath):
					code = "BAD_PATH"
				case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
					code = "CANCELLED"
				}
				send(r.ID, nil, code, publicError(err), budget.Page)
			}
		}
	}
	workers.Add(4)
	go process(records)
	go process(queries)
	go process(queue)
	go process(browse)
	scan := bufio.NewScanner(in)
	scan.Buffer(make([]byte, 65536), 24<<20)
	for session.Err() == nil && scan.Scan() {
		var r request
		invalid := json.Unmarshal(scan.Bytes(), &r) != nil
		mu.Lock()
		if invalid || r.V != 1 || r.ID == "" || len(r.ID) > 128 || r.Method == "" || active[r.ID] != nil {
			mu.Unlock()
			send("", nil, "BAD_FRAME", "请求格式错误或编号重复", 0)
		} else if r.Method == "cancel" {
			var p struct{ ID string }
			_ = json.Unmarshal(r.Params, &p)
			cancel := active[p.ID]
			if cancel != nil {
				cancel()
			}
			mu.Unlock()
			send(r.ID, cancel != nil, "", "", 0)
		} else if len(active) >= cap(queue) {
			mu.Unlock()
			send(r.ID, nil, "BUSY", "任务队列已满", 0)
		} else {
			limit := 15 * time.Minute
			if r.Method == "kb_import" || r.Method == "kb_reindex" {
				limit = 6 * time.Hour
			}
			ctx, cancel := context.WithTimeout(session, limit)
			if r.Track {
				id := r.ID
				ctx = progress.With(ctx, func(event progress.Event) {
					mu.Lock()
					live := active[id] != nil
					mu.Unlock()
					if live {
						write(map[string]any{"v": 1, "id": id, "progress": event})
					}
				})
			}
			active[r.ID] = cancel
			mu.Unlock()
			if disconnect != nil && r.Method == "kb_record" {
				records <- work{r, ctx}
			} else if disconnect != nil && r.Method == "kb_search" {
				queries <- work{r, ctx}
			} else if disconnect != nil && (r.Method == "kb_components" || r.Method == "kb_list" || r.Method == "kb_read" || r.Method == "kb_render" || r.Method == "kb_original") {
				browse <- work{r, ctx}
			} else {
				queue <- work{r, ctx}
			}
		}
	}
	if disconnect != nil || scan.Err() != nil {
		stop()
	}
	close(queue)
	close(browse)
	close(records)
	close(queries)
	workers.Wait()
	return errors.Join(scan.Err(), writeErr)
}
