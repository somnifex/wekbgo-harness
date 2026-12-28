package harness

import (
	"encoding/json"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"os"
	"strings"
	"testing"
)

func TestFolderImportPlanAndFiles(t *testing.T) {
	c := newCore(t)
	files := []uploadCandidate{
		{"手册/一/记录.md", 25}, {"手册/二/记录.md", 25}, {"手册/.git/config", 1},
		{"手册/视频.mp4", 1}, {"手册/空.txt", 0}, {"手册/大.pdf", 129 << 20},
		{strings.Repeat("中", 43) + "/a.txt", 1}, {strings.Repeat("a/", 17) + "a.md", 1},
		{"手册/一/记录.md", 25}, {"父./文.txt", 1},
	}
	raw, _ := json.Marshal(result{"mode": "plan", "files": files})
	plan, err := c.Run(t.Context(), "kb_upload", raw)
	if err != nil {
		t.Fatal(err)
	}
	entries := plan.(result)["entries"].([]result)
	for i, row := range entries {
		want := "skipped"
		if i < 2 {
			want = "waiting"
		}
		if row["state"] != want {
			t.Fatalf("%d: %v", i, row)
		}
	}
	for i, name := range []string{files[0].Path, files[1].Path} {
		body := []byte([]string{"# 一号手册\n测试唯一内容甲", "# 二号手册\n测试唯一内容乙"}[i])
		id := call(t, c, "upload", result{"mode": "start", "path": name, "size": len(body)})["id"]
		chunk, _ := json.Marshal(result{"mode": "append", "key": id, "offset": 0, "data": body})
		if _, err := c.Run(t.Context(), "kb_upload", chunk); err != nil {
			t.Fatal(err)
		}
		saved := call(t, c, "upload", result{"mode": "finish", "key": id, "revision": vault.Hash(body)})
		target := "资料/" + name
		if saved["path"] != target {
			t.Fatal(saved)
		}
		got, err := c.store.ReadFile(target)
		if err != nil || string(got) != string(body) {
			t.Fatal(err, string(got))
		}
		imported := call(t, c, "import", saved)
		if imported["indexed"] != true {
			t.Fatal(imported)
		}
		hits := call(t, c, "search", result{"query": []string{"测试唯一内容甲", "测试唯一内容乙"}[i], "mode": "keyword"})["results"].([]search.Hit)
		if len(hits) == 0 || hits[0].Path != target {
			t.Fatalf("导入后无法检索 %s: %v", target, hits)
		}
		if info, err := c.store.Stat(target); err != nil || !info.Mode().IsRegular() {
			t.Fatal(info, err)
		}
	}
	plan, err = c.planUpload(files[:2])
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range plan.(result)["entries"].([]result) {
		if row["state"] != "existing" {
			t.Fatal(row)
		}
	}
	if _, err := c.store.Stat("资料/手册/空.txt"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestUploadPathByteLimits(t *testing.T) {
	valid := []string{"a.md", "目录/子目录/文档.md", strings.Repeat("中", 42) + "/a.txt", strings.Repeat("a/", 16) + "a.md"}
	invalid := []string{"../a.md", "a//b.md", " a/b.md", "a./b.md", "a\\b.md", "C:/a.md", "a/../b.md", "node_modules/a.md", strings.Repeat("中", 43) + "/a.md", strings.Repeat("a/", 17) + "a.md", strings.Repeat(strings.Repeat("a", 128)+"/", 8) + "a.md"}
	for _, p := range valid {
		if err := vault.UploadPath(p); err != nil {
			t.Fatalf("合法路径 %q: %v", p, err)
		}
	}
	for _, p := range invalid {
		if vault.UploadPath(p) == nil {
			t.Fatalf("接受了无效路径 %q", p)
		}
	}
}
