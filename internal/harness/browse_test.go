package harness

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
)

func TestBrowserMetadata(t *testing.T) {
	c := newCore(t)
	path := "资料/部门/第一篇.md"
	a := call(t, c, "save", result{"path": path, "title": "Z", "tags": []string{"设备", "巡检"}, "content": "正文"})
	call(t, c, "save", result{"path": "收件.md", "title": "A", "tags": []string{"设备"}, "content": "新文档"})
	if e := c.store.WriteFile("外部.txt", []byte("资料"), 0600); e != nil {
		t.Fatal(e)
	}
	page := call(t, c, "list", result{"details": true, "limit": 1, "sort": "name"})
	facets := page["facets"].(result)
	if page["items"].([]vault.Entry)[0].Title != "A" || facets["folders"].(map[string]int)["资料"] != 1 || facets["tags"].(map[string]int)["设备"] != 2 || page["total"] != 3 {
		t.Fatal(page)
	}
	filtered := call(t, c, "list", result{"details": true, "tags": []string{"设备", "巡检"}, "types": []string{"md"}, "jobs": result{path: result{"state": "待复核", "revision": a["revision"], "id": "1"}}, "state": "待复核"})
	if filtered["total"] != 1 || filtered["items"].([]vault.Entry)[0].JobID != "1" {
		t.Fatal(filtered)
	}
	if e := c.store.WriteFile(path, []byte("# 新的标题"), 0600); e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(result{"details": true, "cursor": page["cursor"], "sort": "name"})
	if _, e := c.Run(t.Context(), "kb_list", raw); !errors.Is(e, vault.ErrConflict) {
		t.Fatal(e)
	}
	if v := call(t, c, "list", result{"details": true, "state": "未索引"}); v["total"] != 2 {
		t.Fatal(v)
	}
	if e := c.store.Remove(path); e != nil {
		t.Fatal(e)
	}
	if v := call(t, c, "list", result{"details": true, "refresh": true}); v["total"] != 2 || len(c.catalog) != 2 {
		t.Fatal(v)
	}
}

func TestFileOperations(t *testing.T) {
	c := newCore(t)
	for _, p := range []string{"样本.md", "样本.txt"} {
		if e := c.store.WriteFile(p, []byte("源"), 0600); e != nil {
			t.Fatal(e)
		}
		target := "整理/" + p
		preview := call(t, c, "file", result{"mode": "move", "path": p, "to": target})
		if preview["applied"] != false {
			t.Fatal(preview)
		}
		rev := preview["revision"].(string)
		if _, e := c.store.Transfer("move", p, target, "", "stale", true); e == nil {
			t.Fatal("旧版本移动")
		}
		call(t, c, "file", result{"mode": "move", "path": p, "to": target, "revision": rev, "confirm": true})
		call(t, c, "file", result{"mode": "trash", "path": target, "revision": rev, "confirm": true})
		if v := call(t, c, "list", result{}); v["total"] != 0 {
			t.Fatal(v)
		}
		bin := call(t, c, "file", result{"mode": "bin"})["items"].([]result)
		if len(bin) != 1 || bin[0]["path"] != target {
			t.Fatal(bin)
		}
		if e := c.store.WriteFile(target, []byte("同名"), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := c.store.Transfer("restore", target, "", bin[0]["key"].(string), rev, true); e == nil {
			t.Fatal("覆盖同名原件")
		}
		if e := c.store.Remove(target); e != nil {
			t.Fatal(e)
		}
		call(t, c, "file", result{"mode": "restore", "path": target, "key": bin[0]["key"], "revision": rev, "confirm": true})
		after := call(t, c, "list", result{"details": true, "jobs": result{target: result{"state": "已完成", "revision": rev, "id": "old"}}})
		hits := call(t, c, "search", result{"query": "源", "mode": "keyword"})["results"].([]search.Hit)
		if len(hits) == 0 || hits[0].Path != target || hits[0].Revision != rev || after["items"].([]vault.Entry)[0].State != "已完成" {
			t.Fatal(after)
		}
		if data, e := c.store.ReadFile(target); e != nil || string(data) != "源" {
			t.Fatal(e)
		}
		if e := c.store.Remove(target); e != nil {
			t.Fatal(e)
		}
	}
}

func TestImportSizeAndDuplicate(t *testing.T) {
	c := newCore(t)
	p := call(t, c, "upload", result{"mode": "plan", "files": []uploadCandidate{{"a.md", 0}, {"a.md", 2}, {"big.md", vault.MaxNote + 1}}})["entries"].([]result)
	if p[0]["state"] != "skipped" || p[1]["state"] != "waiting" || p[2]["state"] != "skipped" {
		t.Fatal(p)
	}
	for _, pair := range [][]uploadCandidate{{{"a.md", 1}, {"A.md/b.md", 2}}, {{"A.md/b.md", 2}, {"a.md", 1}}} {
		rows := call(t, c, "upload", result{"mode": "plan", "files": pair})["entries"].([]result)
		if rows[0]["state"] != "waiting" || rows[1]["state"] != "skipped" {
			t.Fatal(rows)
		}
	}
	if _, e := c.store.BeginUpload("big.md", vault.MaxNote+1); e == nil {
		t.Fatal("超限笔记")
	}
}

func BenchmarkBrowse(b *testing.B) {
	for _, size := range []int{1000, 3500, 10000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			c, e := Open(b.TempDir())
			if e != nil {
				b.Fatal(e)
			}
			defer c.Close()
			for i := range 50 {
				if err := c.store.Mkdir(fmt.Sprintf("组%02d", i), 0700); err != nil {
					b.Fatal(err)
				}
			}
			for i := range size {
				if e := c.store.WriteFile(fmt.Sprintf("组%02d/%05d.md", i%50, i), []byte("---\ntags: [巡检]\n---\n# 记录\n合成测试"), 0600); e != nil {
					b.Fatal(e)
				}
			}
			run := func(label string, a args) result {
				a.Details = true
				start := time.Now()
				v, e := c.list(b.Context(), a)
				if e != nil {
					b.Fatal(e)
				}
				b.ReportMetric(float64(time.Since(start).Microseconds())/1000, label+"-ms")
				return v.(result)
			}
			b.ResetTimer()
			for range b.N {
				first := run("cold", args{Limit: 50, Refresh: true})
				cursor, _ := json.Marshal(first["cursor"])
				run("page2", args{Limit: 50, Cursor: cursor})
				for _, n := range []int{30, 50, 100} {
					run(fmt.Sprint("warm", n), args{Limit: n})
				}
				run("folder", args{Folder: "组01"})
				run("tag", args{Tag: "巡检"})
				run("recent", args{Mode: "recent"})
				b.StopTimer()
				benchmarkParts(b, c, first)
				b.StartTimer()
			}
			b.StopTimer()
		})
	}
}

func TestOriginalSegments(t *testing.T) {
	c := newCore(t)
	p := "示例.pdf"
	src := bytes.Repeat([]byte("ab"), (1<<19)+5)
	if e := c.store.WriteFile(p, src, 0600); e != nil {
		t.Fatal(e)
	}
	first := call(t, c, "original", result{"path": p})
	rev := first["revision"].(string)
	part := first["data"].([]byte)
	if len(part) != 1<<20 || vault.Hash(src) != rev {
		t.Fatal("首段或版本不符")
	}
	last := call(t, c, "original", result{"path": p, "revision": rev, "offset": len(part)})
	if !bytes.Equal(append(part, last["data"].([]byte)...), src) {
		t.Fatal("分段还原失败")
	}
	for _, bad := range []args{{Path: p, Offset: -1}, {Path: p, Offset: 1}, {Path: p, Offset: int64(len(src)), Revision: rev}, {Path: p, Revision: "old"}, {Path: "笔记.md"}} {
		if _, e := c.original(bad); e == nil {
			t.Fatal(bad)
		}
	}
}

func TestOversizeAndHistory(t *testing.T) {
	c := newCore(t)
	if e := c.store.WriteFile("过大.md", make([]byte, vault.MaxNote+1), 0600); e != nil {
		t.Fatal(e)
	}
	old, e := c.store.Save("源.md", []byte("旧版"), "")
	if e != nil {
		t.Fatal(e)
	}
	rev, e := c.store.Save("源.md", []byte("新版"), old)
	if e != nil {
		t.Fatal(e)
	}
	page := call(t, c, "list", result{"details": true, "state": "不可读"})
	if page["total"] != 1 || page["warning"] == nil {
		t.Fatal(page)
	}
	if _, e = c.store.Transfer("move", "源.md", "新.md", "", rev, true); e != nil {
		t.Fatal(e)
	}
	if _, e = c.store.Transfer("trash", "新.md", "", "", rev, true); e != nil {
		t.Fatal(e)
	}
	bin, e := c.store.Trash()
	if e != nil || len(bin) != 1 {
		t.Fatal(bin, e)
	}
	if _, e = c.store.Transfer("restore", "新.md", "", bin[0].To, rev, true); e != nil {
		t.Fatal(e)
	}
	versions, e := c.store.Versions("新.md")
	if e != nil || !slices.Equal(versions, []string{old}) {
		t.Fatal(versions, e)
	}
}

// 用相同的语料分别计时，读取、摘要等分项不计入浏览结果。
func benchmarkParts(b *testing.B, c *Core, page result) {
	measure := func(label string, fn func()) {
		start := time.Now()
		fn()
		b.ReportMetric(float64(time.Since(start).Microseconds())/1000, label+"-ms")
	}
	var paths []string
	measure("walk", func() {
		if e := c.store.Walk(func(p string, _ fs.FileInfo) error { paths = append(paths, p); return nil }); e != nil {
			b.Fatal(e)
		}
	})
	bodies := make([][]byte, len(paths))
	measure("read", func() {
		for i, p := range paths {
			var e error
			bodies[i], e = c.store.Note(p)
			if e != nil {
				b.Fatal(e)
			}
		}
	})
	measure("hash", func() {
		for _, body := range bodies {
			_ = vault.Hash(body)
		}
	})
	measure("sort", func() {
		slices.SortFunc(paths, func(a, b string) int { return cmp.Compare(c.catalog[b].modified, c.catalog[a].modified) })
	})
	measure("json", func() {
		if _, e := json.Marshal(page); e != nil {
			b.Fatal(e)
		}
	})
}
