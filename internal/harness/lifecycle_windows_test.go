package harness

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// 只在单独启动的测试进程里测量，避免其他测试的连接和计时器干扰采样。
func TestVaultResourceLifetime(t *testing.T) {
	if os.Getenv("WEKBGO_TEST_RESOURCES") != "1" {
		t.Skip("未启用知识库资源压力测试")
	}
	for _, key := range []string{"WEKBGO_EMBEDDING_PROVIDER", "WEKBGO_EMBEDDING_PACKAGE", "WEKBGO_RERANK_URL", "WEKBGO_PARSER", "WEKBGO_ALLOW_REMOTE_PARSE"} {
		t.Setenv(key, "")
	}
	count := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessHandleCount")
	sample := func(n int) {
		runtime.GC()
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		var handles uint32
		if ok, _, err := count.Call(uintptr(windows.CurrentProcess()), uintptr(unsafe.Pointer(&handles))); ok == 0 {
			t.Fatal(err)
		}
		threads, _ := runtime.ThreadCreateProfile(nil)
		t.Logf("关闭 %d 次，句柄 %d，运行时线程记录 %d，协程 %d，存活堆 %d 字节", n, handles, threads, runtime.NumGoroutine(), m.HeapAlloc)
	}
	root := t.TempDir()
	vault := filepath.Join(root, "vault")
	reopen := filepath.Join(root, "closed")
	for i := 1; i <= 100; i++ {
		func() {
			c, err := Open(vault)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if i == 1 {
				call(t, c, "save", result{"path": "设备.md", "content": "离心泵检查记录"})
			}
			call(t, c, "reindex", result{})
			for range 10 {
				call(t, c, "search", result{"query": "离心泵"})
				call(t, c, "inspect", result{})
			}
			key := call(t, c, "upload", result{"mode": "start", "path": "部分.txt", "size": 10})["id"]
			if _, err := c.receive(t.Context(), args{Mode: "append", Key: key.(string), Data: []byte("测试")}); err != nil {
				t.Fatal(err)
			}
		}()
		entries, err := filepath.Glob(filepath.Join(vault, ".wekbgo", "upload-*"))
		if err != nil || len(entries) > 0 {
			t.Fatal(entries, err)
		}
		if err = os.Rename(vault, reopen); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(reopen, vault); err != nil {
			t.Fatal(err)
		}
		if i%10 == 0 {
			sample(i)
		}
	}
}
