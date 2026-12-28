package harness

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/progress"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"strings"
	"testing"
)

func TestPDFSource(t *testing.T) {
	c := newCore(t)
	data := []byte("%PDF-1.7\nversion A")
	if err := c.store.WriteFile("a.pdf", data, 0600); err != nil {
		t.Fatal(err)
	}
	a := args{Path: "a.pdf", Size: int64(len(data)), Revision: vault.Hash(data), Confirm: true}
	reject := func(b args) {
		t.Helper()
		if _, err := c.pdfSource(b); err == nil {
			t.Fatal("未核实的原件不应传输")
		}
	}
	t.Setenv("WEKBGO_PARSE_ALL", "true")
	reject(a)
	c.previewDoc = parser.Artifact{Hash: a.Revision, Pages: []parser.Page{{Number: 1}}}
	t.Setenv("WEKBGO_PARSE_ALL", "false")
	reject(a)
	t.Setenv("WEKBGO_PARSE_ALL", "true")
	b := a
	b.Confirm = false
	reject(b)
	b = a
	b.Size = 17 << 20
	reject(b)
	b = a
	b.Path = "a.md"
	reject(b)
	if _, err := c.pdfSource(a); err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] = 'B'
	if err := c.store.WriteFile(a.Path, data, 0600); err != nil {
		t.Fatal(err)
	}
	reject(a)
}

func TestPageReferences(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	key, rev := strings.Repeat("f", 64), strings.Repeat("a", 64)
	payload := base64.StdEncoding.EncodeToString([]byte(`{"page":2,"text":"验收记录 <01>","review":false}`))
	raw, _ := json.Marshal(result{"payload": payload})
	signed, _ := json.Marshal([]string{rev, key, payload})
	if _, err := c.record(ctx, args{Mode: "put", Key: key, Record: raw}); err != nil {
		t.Fatal(err)
	}
	ref := pageRef{Key: key, Page: 2, Digest: vault.Hash(signed)}
	ok := args{Revision: rev, PageRefs: []pageRef{ref}}
	if err := c.resolvePages(ctx, &ok); err != nil || len(ok.Pages) != 1 || ok.Pages[0].Text != "验收记录 <01>" {
		t.Fatal(err, ok.Pages)
	}
	for _, bad := range []args{{Revision: key, PageRefs: []pageRef{ref}}, {Revision: rev, PageRefs: []pageRef{ref, ref}}, {Revision: rev, PageRefs: []pageRef{{Key: key, Page: 3, Digest: ref.Digest}}}} {
		if c.resolvePages(ctx, &bad) == nil {
			t.Fatal("错误的断点被接受")
		}
	}
}

func TestSelectedUpload(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	fail := func(in result) {
		t.Helper()
		b, _ := json.Marshal(in)
		if _, e := c.Run(ctx, "kb_upload", b); e == nil {
			t.Fatal(in)
		}
	}
	for _, p := range []string{"../外部.pdf", "C:/记录.md", "http://example.test/a.txt", ".wekbgo", "脚本.exe"} {
		fail(result{"path": p, "mode": "start", "size": 10})
	}
	data := []byte(strings.Repeat("甲", 90000) + "\n新记录")
	start := result{"path": "报告 甲.txt", "mode": "start", "size": len(data)}
	id := call(t, c, "upload", start)["id"]
	fail(result{"key": id, "mode": "append", "offset": 2, "data": data[:1]})
	appendChunk := func(off int, b []byte) {
		t.Helper()
		raw, _ := json.Marshal(result{"mode": "append", "key": id, "offset": off, "data": b})
		if _, e := c.Run(ctx, "kb_upload", raw); e != nil {
			t.Fatal(e)
		}
	}
	appendChunk(0, data[:200000])
	appendChunk(200000, data[200000:])
	if _, err := c.store.Stat("资料/报告 甲.txt"); err == nil {
		t.Fatal("未确认前可见")
	}
	rev := vault.Hash(data)
	saved := call(t, c, "upload", result{"mode": "finish", "key": id, "revision": rev})
	if saved["path"] != "资料/报告 甲.txt" {
		t.Fatal(saved)
	}
	if got := call(t, c, "upload", start); got["exists"] != true {
		t.Fatal(got)
	}
	fail(result{"key": id, "mode": "finish", "revision": rev})
	info := call(t, c, "preflight", result{"mode": "reindex"})
	if info["documents"] != 1 {
		t.Fatal(info)
	}
	if err := c.store.WriteFile("资料/报告 甲.txt", []byte("更新记录"), 0600); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(saved)
	if _, err := c.Run(ctx, "kb_import", raw); err == nil {
		t.Fatal("原件已变化")
	}
	var events []progress.Event
	_, err := c.Run(progress.With(ctx, func(ev progress.Event) { events = append(events, ev) }), "kb_reindex", nil)
	if err != nil || len(events) < 2 {
		t.Fatal(err, events)
	}
}
func TestRecordAndMetadata(t *testing.T) {
	c := newCore(t)
	ctx := context.Background()
	k := strings.Repeat("a", 64)
	for _, op := range []string{"put", "get", "remove", "get"} {
		v := result{"key": k, "mode": op}
		if op == "put" {
			v["record"] = result{"id": "x"}
		}
		raw, _ := json.Marshal(v)
		if _, e := c.Run(ctx, "kb_record", raw); e != nil {
			t.Fatal(e)
		}
	}
	t.Setenv("WEKBGO_KEEP_TABLES", "false")
	if err := c.store.WriteFile("表.csv", []byte("项目,价格\n泵,4"), 0600); err != nil {
		t.Fatal(err)
	}
	doc, e := c.document(ctx, "表.csv")
	if e != nil || len(doc.Pages[0].Tables) != 0 || !strings.Contains(doc.Text, "泵") {
		t.Fatal(e, doc)
	}
}
