package harness

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"os"
	"strings"
	"testing"
)

func newCore(t *testing.T) *Core {
	t.Helper()
	for _, k := range []string{"WEKBGO_EMBEDDING_PROVIDER", "WEKBGO_EMBEDDING_PACKAGE", "WEKBGO_RERANK_URL", "WEKBGO_PARSER", "WEKBGO_ALLOW_REMOTE_PARSE"} {
		t.Setenv(k, "")
	}
	c, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(c.Close)
	return c
}
func call(t *testing.T, c *Core, method string, p result) result {
	t.Helper()
	raw, e := json.Marshal(p)
	if e != nil {
		t.Fatal(e)
	}
	v, e := c.Run(t.Context(), "kb_"+method, raw)
	if e != nil {
		t.Fatal(method, e)
	}
	if m, ok := v.(result); ok {
		return m
	}
	b, _ := json.Marshal(v)
	m := result{}
	if e = json.Unmarshal(b, &m); e != nil {
		t.Fatal(e)
	}
	return m
}
func TestPrivateFolder(t *testing.T) {
	c := newCore(t)
	const file = ".private/设备.md"
	if err := c.store.MkdirAll(".private", 0700); err != nil {
		t.Fatal(err)
	}
	if err := c.store.WriteFile(file, []byte("受限样本"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{"read", "import", "preview", "preflight"} {
		raw, _ := json.Marshal(result{"path": file})
		if _, err := c.Run(t.Context(), "kb_"+op, raw); err == nil {
			t.Fatal(op)
		}
	}
	for _, op := range []string{"list", "inspect", "reindex", "search"} {
		out := call(t, c, op, result{"query": "受限样本"})
		b, _ := json.Marshal(out)
		if strings.Contains(string(b), ".private") || strings.Contains(string(b), "受限样本") {
			t.Fatal(op)
		}
	}
	versions, err := c.index.Versions(t.Context())
	if err != nil || len(versions) != 0 {
		t.Fatal(versions, err)
	}
}

func TestRecentList(t *testing.T) {
	c := newCore(t)
	for _, p := range []string{"乙.md", "甲.md"} {
		call(t, c, "save", result{"path": p, "content": "记录"})
	}
	first := call(t, c, "list", result{"mode": "recent", "limit": 1})
	second := call(t, c, "list", result{"mode": "recent", "limit": 1, "cursor": first["cursor"]})
	a, b := first["items"].([]vault.Entry)[0], second["items"].([]vault.Entry)[0]
	if a.Path == b.Path || a.Updated < b.Updated {
		t.Fatal(a, b)
	}
}
func TestExplicitKeyword(t *testing.T) {
	c := newCore(t)
	call(t, c, "save", result{"path": "记录.md", "content": "仅供查阅的阀门报告"})
	query := result{"query": "阀门报告", "mode": "keyword"}
	out := call(t, c, "search", query)
	if out["mode"] != "keyword" || out["warning"] == "" || len(out["results"].([]search.Hit)) == 0 || out["pending"] != 0 {
		t.Fatal(out)
	}
	state, _ := c.index.Inspect(t.Context())
	if state["embeddingRequests"] != uint64(0) {
		t.Fatal(state)
	}
	call(t, c, "search", result{"query": "阀门报告"})
	state, _ = c.index.Inspect(t.Context())
	if state["embeddingRequests"] != uint64(1) || state["embeddingErrors"] != uint64(0) {
		t.Fatal(state)
	}
}
func TestNotebook(t *testing.T) {
	c := newCore(t)
	p := "资料/巡查.md"
	note := call(t, c, "save", result{"path": p, "content": "# 记录\n## 风险\n阀门泄漏\n## 已完成\n归档", "tags": []string{"安全"}})
	if note["indexed"] != true {
		t.Fatal(note)
	}
	s := call(t, c, "search", result{"query": "阀门泄漏", "tag": "安全", "folder": "资料"})
	hits := s["results"].([]search.Hit)
	if len(hits) == 0 || hits[0].Path != p || len(hits[0].Channels) < 2 {
		t.Fatal(s)
	}
	r := call(t, c, "read", result{"path": p, "heading": "风险"})
	if r["content"] != "## 风险\n阀门泄漏" {
		t.Fatal(r)
	}
	a := call(t, c, "update", result{"path": p, "mode": "append", "expectedHash": r["hash"], "content": "已复查"})
	if a["revision"] == r["revision"] {
		t.Fatal(a)
	}
	if _, e := c.change(t.Context(), args{Path: p, ExpectedHash: r["hash"].(string), Content: "旧写入"}, false); !errors.Is(e, vault.ErrConflict) {
		t.Fatal(e)
	}
	v := call(t, c, "update", result{"path": p, "mode": "restore", "expectedHash": a["hash"], "version": r["hash"]})
	if v["hash"] != r["hash"] {
		t.Fatal(v)
	}
	call(t, c, "save", result{"question": "如何复核？", "answer": "[[巡查]] [[待写]]"})
	inspection := call(t, c, "inspect", result{})
	if len(inspection["broken"].(map[string][]string)) != 1 {
		t.Fatal(inspection)
	}
	m := result{"mode": "move", "moves": []vault.Move{{From: p, To: "归档/结果.md", Revision: r["hash"].(string)}}}
	call(t, c, "update", m)
	if _, e := c.store.Stat(p); e != nil {
		t.Fatal(e)
	}
	m["confirm"] = true
	call(t, c, "update", m)
	old := call(t, c, "read", result{"path": "归档/结果.md", "version": a["hash"]})
	if !strings.Contains(old["content"].(string), "已复查") {
		t.Fatal(old)
	}
	if _, e := c.store.Stat(p); !errors.Is(e, os.ErrNotExist) {
		t.Fatal(e)
	}
	x := call(t, c, "search", result{"query": "泄漏"})
	for _, h := range x["results"].([]search.Hit) {
		if h.Path == p {
			t.Fatal(h)
		}
	}
	call(t, c, "reindex", result{})
}
func TestBoundaries(t *testing.T) {
	c := newCore(t)
	for _, p := range []string{"../escape.md", "a/../b.md", ".wekbgo/test.md", ".env", "D:/doc.md", "/tmp.md", "x/y/.git/index.md"} {
		if _, e := c.store.Save(p, []byte("x"), ""); e == nil {
			t.Fatal(p)
		}
	}
	if _, e := c.Run(t.Context(), "kb_list", json.RawMessage(`{"root":"outside"}`)); e == nil {
		t.Fatal("unexpected field")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := c.change(ctx, args{Path: "x.md", Content: "x"}, true); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
func TestImportAndRefresh(t *testing.T) {
	c := newCore(t)
	p := "数据.csv"
	if e := c.store.WriteFile(p, []byte("指标,结果\n温度,0\n"), 0600); e != nil {
		t.Fatal(e)
	}
	a := call(t, c, "import", result{"path": p})
	if !strings.Contains(call(t, c, "read", result{"path": p, "page": 1})["content"].(string), "0") {
		t.Fatal(a)
	}
	if e := c.store.WriteFile(p, []byte("指标,结果\n压力,30"), 0600); e != nil {
		t.Fatal(e)
	}
	call(t, c, "search", result{"query": "压力"})
	r := call(t, c, "read", result{"path": p})
	if r["hash"] == a["revision"] {
		t.Fatal(r)
	}
	if e := c.store.Remove(p); e != nil {
		t.Fatal(e)
	}
	q := call(t, c, "search", result{"query": "压力"})
	if len(q["results"].([]search.Hit)) != 0 {
		t.Fatal(q)
	}
}
