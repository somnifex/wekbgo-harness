package parser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
)

// 仅复用已完成页。断点只保存结果，文件名按输入与所选服务的身份摘要隔离。
type checkpoints struct {
	root   *os.Root
	prefix string
}

func openCheckpoints(ctx context.Context, hash string, o Options) (*checkpoints, error) {
	dir := os.Getenv("WEKBGO_ROOT")
	if dir == "" {
		return nil, nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const folder = ".wekbgo/checkpoints"
	if err = root.MkdirAll(folder, 0700); err != nil {
		return nil, err
	}
	store, err := root.OpenRoot(folder)
	if err != nil {
		return nil, err
	}
	var layoutVersion string
	if o.Mode == "mineru" && o.LayoutMode == "local" {
		info, e := os.Stat(os.Getenv("WEKBGO_LAYOUT_MODEL"))
		if e != nil || !info.Mode().IsRegular() {
			store.Close()
			return nil, errors.New("找不到本地布局模型")
		}
		layoutVersion = fmt.Sprintf("%d:%d", info.Size(), info.ModTime().UnixNano())
	}
	version := "page-v5"
	if o.MinerUMode == "compatible" {
		version = fmt.Sprintf("page-v7:%x", sha256.Sum256([]byte(o.Key)))
		if o.LayoutMode == "service" {
			layoutVersion = fmt.Sprintf("%x", sha256.Sum256([]byte(os.Getenv("WEKBGO_LAYOUT_KEY"))))
		}
	}
	key, err := json.Marshal([]any{version, layoutVersion, hash, o.Mode, o.MinerUMode, o.Model, o.Endpoint, o.LayoutMode, os.Getenv("WEKBGO_LAYOUT_URL"), os.Getenv("WEKBGO_LAYOUT_MODEL"), os.Getenv("WEKBGO_VLM_MAX_EDGE"), ctx.Value(layoutContextKey{})})
	if err != nil {
		store.Close()
		return nil, err
	}
	return &checkpoints{store, fmt.Sprintf("%x-", sha256.Sum256(key))}, nil
}
func (c *checkpoints) path(n int) string { return fmt.Sprintf("%s%d.json", c.prefix, n) }
func (c *checkpoints) load(ctx context.Context, n int) (Page, bool) {
	if c == nil || ctx.Err() != nil {
		return Page{}, false
	}
	f, e := c.root.Open(c.path(n))
	if e != nil {
		return Page{}, false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, maxResult+1))
	var p Page
	if e != nil || len(b) > maxResult || json.Unmarshal(b, &p) != nil || p.Number != n || p.Review || strings.TrimSpace(p.Text) == "" {
		return Page{}, false
	}
	_, e = (Artifact{Pages: []Page{p}}).Finalize(ctx)
	return p, e == nil
}
func (c *checkpoints) save(ctx context.Context, p Page) error {
	if c == nil || p.Review || p.Blank || strings.TrimSpace(p.Text) == "" {
		return ctx.Err()
	}
	b, e := json.Marshal(p)
	if e != nil {
		return e
	}
	if len(b) > maxResult {
		return ErrLimit
	}
	return c.write(ctx, c.path(p.Number), b)
}

func (c *checkpoints) LoadJob() (docparser.MinerUJobReceipt, error) {
	var receipt docparser.MinerUJobReceipt
	f, err := c.root.Open(c.path(0))
	if errors.Is(err, os.ErrNotExist) {
		return receipt, nil
	}
	if err != nil {
		return receipt, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(b) > 4096 || json.Unmarshal(b, &receipt) != nil || !validReceipt(receipt) {
		return receipt, ErrFormat
	}
	return receipt, nil
}

func validReceipt(r docparser.MinerUJobReceipt) bool {
	return r.JobID != "" && r.JobID != "." && r.JobID != ".." && r.FileID != "" && !strings.ContainsAny(r.JobID+r.FileID+r.UploadID, "/\\?#\r\n")
}

func (c *checkpoints) SaveJob(ctx context.Context, r docparser.MinerUJobReceipt) error {
	b, err := json.Marshal(r)
	if err != nil || !validReceipt(r) || len(b) > 4096 {
		return ErrFormat
	}
	return c.write(ctx, c.path(0), b)
}
func (c *checkpoints) ClearJob() error { return c.root.Remove(c.path(0)) }

func (c *checkpoints) write(ctx context.Context, path string, b []byte) error {
	tmp := "pending-" + rand.Text()
	f, e := c.root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer c.root.Remove(tmp)
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.root.Rename(tmp, path)
}
