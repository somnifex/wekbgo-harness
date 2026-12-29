package harness

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
)

func TestRecognitionRetryAndRollback(t *testing.T) {
	root := t.TempDir()
	c, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	data := []byte("synthetic PDF source")
	rev := vault.Hash(data)
	name := "manual.pdf"
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	c.previewNative = true
	c.previewDoc = parser.Artifact{Version: 1, Hash: rev, Engine: "local", Pages: []parser.Page{{Number: 1, Review: true}, {Number: 2, Review: true}}}
	a := args{Path: name, Revision: rev, NativeOnly: true, Pages: []visualPage{{Page: 1, Text: "保留第一页"}, {Page: 2, Review: true}}}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.Page = 2
	a.Pages = []visualPage{{Page: 2, Text: "补录第二页"}}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	d, err := c.document(ctx, name)
	if err != nil || len(d.Pages) != 2 || d.Pages[0].Text != "保留第一页" || d.Pages[1].Text != "补录第二页" || len(d.Review) > 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if !c.previewDoc.Pages[0].Review {
		t.Fatal("预检被改写")
	}
	a.Page = 1
	if _, err = c.ingest(ctx, a); !errors.Is(err, parser.ErrFormat) {
		t.Fatalf("页号错配 %v", err)
	}
	a.Page = 2
	previous, err := c.store.Cache(name)
	if err != nil {
		t.Fatal(err)
	}
	c.index.Close()
	a.Pages[0].Text = "不应保留的改动"
	if _, err = c.ingest(ctx, a); err == nil {
		t.Fatal("关闭索引后仍可写入")
	}
	after, err := c.store.Cache(name)
	if err != nil || !bytes.Equal(previous, after) {
		t.Fatalf("缓存恢复失败 %v", err)
	}
	if err = os.WriteFile(filepath.Join(root, name), []byte("new revision"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ingest(ctx, a); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("原件已变更 %v", err)
	}
}
