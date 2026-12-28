package search

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// 用 /J 将已关闭的数据库无缓冲复制到新目录，独立进程首次打开并查询。
// 不清空系统缓存，测量范围不包括进程创建、复制或硬件缓存刷新。
func TestColdIndexOpen(t *testing.T) {
	if os.Getenv("WEKBGO_TEST_COLD_INDEX") != "1" {
		t.Skip("未启用 Windows 冷启动测量")
	}
	t.Setenv("WEKBGO_EMBEDDING_PROVIDER", "local")
	t.Setenv("WEKBGO_EMBEDDING_PACKAGE", "")
	t.Setenv("WEKBGO_RERANK_URL", "")
	const name = "index.sqlite"
	if os.Getenv("WEKBGO_COLD_CHILD") == "1" {
		if _, err := os.Stat(name); err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		x := openTest(t, name)
		hits, err := x.Search(t.Context(), Query{Query: "离心泵"})
		elapsed := time.Since(start)
		must(t, err)
		if len(hits.Results) == 0 || hits.Results[0].Path != "d00.md" || !slices.Contains(hits.Results[0].Channels, "vector") {
			t.Fatal("首查未命中当前代向量")
		}
		t.Logf("首次打开至命中 %v", elapsed)
		return
	}
	dir := t.TempDir()
	x := openTest(t, filepath.Join(dir, name))
	docs := evaluationCorpus()
	must(t, x.Rebuild(t.Context(), docs))
	docs[0].Revision = "2"
	docs[0].Pages[0].Text += " 已完成检查。"
	must(t, x.Upsert(t.Context(), docs[0]))
	must(t, x.Rebuild(t.Context(), docs))
	must(t, x.Close())
	if _, err := os.Stat(filepath.Join(dir, name+"-wal")); !os.IsNotExist(err) {
		t.Fatal("索引日志尚未合并", err)
	}
	exe, err := os.Executable()
	must(t, err)
	for range 2 {
		target := t.TempDir()
		cp := exec.CommandContext(t.Context(), "robocopy.exe", dir, target, name, "/J", "/R:0", "/W:0")
		// Robocopy 的退出码 1 表示成功复制了新文件。
		if out, err := cp.CombinedOutput(); err == nil || cp.ProcessState == nil || cp.ProcessState.ExitCode() != 1 {
			t.Fatal(err, string(out))
		}
		cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestColdIndexOpen$", "-test.v")
		cmd.Dir = target
		cmd.Env = append(os.Environ(), "WEKBGO_COLD_CHILD=1")
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		must(t, err)
	}
}
