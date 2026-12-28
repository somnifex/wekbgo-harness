package main

import (
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/transport"
	"github.com/somnifex/wekbgo/internal/logger"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, "WeKBGo-Harness:", e)
		os.Exit(1)
	}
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
		return e
	}
	defer core.Close()
	return transport.ServeSession(os.Stdin, os.Stdout, core.Run)
}
