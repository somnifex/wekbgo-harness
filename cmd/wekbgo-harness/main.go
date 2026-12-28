package main

import (
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/transport"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"github.com/somnifex/wekbgo/internal/logger"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "WeKBGo-Harness:", e)
		// 宿主仅接收分类退出码，不向管理页传递本机路径和底层错误文本。
		var initErr *startupError
		if errors.As(e, &initErr) {
			os.Exit(initErr.code)
		}
		os.Exit(1)
	}
}

type startupError struct {
	error
	code int
}

func run() error {
	// Only protocol frames may reach stdout, including during MinerU requests.
	logger.SetOutput(io.Discard)
	if len(os.Args) == 2 && os.Args[1] == "--check-layout-service" {
		return parser.CheckLayoutService()
	}
	if len(os.Args) == 2 && os.Args[1] == "--check-layout" {
		return parser.CheckLayout()
	}
	if len(os.Args) == 3 && os.Args[1] == "--check-directory" {
		return checkDirectory(os.Args[2])
	}
	dir := os.Getenv("WEKBGO_ROOT")
	if dir == "" {
		home, e := os.UserHomeDir()
		if e != nil {
			return e
		}
		dir = filepath.Join(home, "Knowledge")
	}
	core, e := harness.Open(dir)
	if e != nil {
		var pathErr *os.PathError
		switch {
		case errors.Is(e, vault.ErrPath):
			return &startupError{e, 10}
		case errors.As(e, &pathErr):
			return &startupError{e, 11}
		case errors.Is(e, harness.ErrSearchInit):
			return &startupError{e, 12}
		default:
			return &startupError{e, 13}
		}
	}
	defer core.Close()
	return transport.ServeSession(os.Stdin, os.Stdout, core.Run)
}
