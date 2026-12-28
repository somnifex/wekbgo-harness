package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"io"
	"strings"
	"testing"
	"time"
)

func TestReaderFailure(t *testing.T) {
	for code, reason := range map[string]error{"PARSE_BUDGET": parser.BudgetError{Page: 7}, "OFFICE_MISSING": parser.ErrOfficeMissing, "OFFICE_OUTPUT": parser.ErrOfficeOutput, "READER_TIMEOUT": parser.ErrReaderTimeout} {
		in := strings.NewReader(`{"id":"x","v":1,"method":"kb_import"}`)
		var out bytes.Buffer
		err := Serve(in, &out, func(context.Context, string, json.RawMessage) (any, error) {
			return nil, fmt.Errorf("private-path: %w", reason)
		})
		if code == "PARSE_BUDGET" && !strings.Contains(out.String(), `"reviewPage":7`) {
			t.Fatal(out.String())
		}
		if err != nil || !strings.Contains(out.String(), code) || strings.Contains(out.String(), "private-path") {
			t.Fatal(code, out.String(), err)
		}
	}
}

func TestCancellation(t *testing.T) {
	in := strings.NewReader(`{"id":"x","v":1,"method":"kb_import"}
{"id":"c","v":1,"method":"cancel","params":{"id":"x"}}
{"id":"z","v":1,"method":"kb_list"}
`)
	var out bytes.Buffer
	e := Serve(in, &out, func(ctx context.Context, m string, p json.RawMessage) (any, error) {
		if m == "kb_import" {
			<-ctx.Done()
			return nil, ctx.Err()
		}
		return "ok", nil
	})
	if e != nil || !strings.Contains(out.String(), "CANCELLED") || !strings.Contains(out.String(), "ok") {
		t.Fatal(e, out.String())
	}
}

func TestSessionDisconnect(t *testing.T) {
	in, host := io.Pipe()
	defer host.Close()
	started := make(chan struct{})
	done := make(chan error, 1)
	var out bytes.Buffer
	go func() {
		done <- ServeSession(in, &out, func(ctx context.Context, method string, _ json.RawMessage) (any, error) {
			if method != "run" {
				t.Error("断连后仍执行排队的写入")
				return nil, nil
			}
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
	}()
	fmt.Fprintln(host, `{"v":1,"id":"1","method":"run"}`)
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("未开始")
	}
	fmt.Fprintln(host, `{"v":1,"id":"2","method":"write"}`)
	host.Close()
	select {
	case err := <-done:
		if err != nil || strings.Count(out.String(), "CANCELLED") != 2 {
			t.Fatal(err, out.String())
		}
	case <-time.After(2 * time.Second):
		t.Fatal("断连后未退出")
	}
}

func TestSessionOutputClosed(t *testing.T) {
	in, host := io.Pipe()
	defer host.Close()
	reader, out := io.Pipe()
	reader.Close()
	done := make(chan error, 1)
	go func() {
		done <- ServeSession(in, out, func(context.Context, string, json.RawMessage) (any, error) { return true, nil })
	}()
	fmt.Fprintln(host, `{"v":1,"id":"1","method":"run"}`)
	select {
	case err := <-done:
		if !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("输出断连后仍在等待输入")
	}
}

func TestOversizedResponseDoesNotDisconnect(t *testing.T) {
	in := strings.NewReader(`{"id":"x","v":1,"method":"kb_render"}
{"id":"y","v":1,"method":"kb_list"}
`)
	var out bytes.Buffer
	err := Serve(in, &out, func(_ context.Context, m string, _ json.RawMessage) (any, error) {
		if m == "kb_render" {
			return strings.Repeat("x", 24<<20), nil
		}
		return "ok", nil
	})
	if err != nil || out.Len() > 512 || !strings.Contains(out.String(), "TOO_LARGE") || !strings.Contains(out.String(), "ok") {
		t.Fatal(err, out.Len())
	}
}
