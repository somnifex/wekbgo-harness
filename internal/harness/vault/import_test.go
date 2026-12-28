package vault

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestFolderUploadDoesNotReplaceAndCancelCleansTemp(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.MkdirAll(".wekbgo", 0700); err != nil {
		t.Fatal(err)
	}
	first, err := s.BeginUpload("手册/内容.txt", 3)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := s.BeginUpload("手册/内容.txt", 3)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	for _, item := range []*Upload{first, second} {
		if err := item.Append(0, []byte("abc")); err != nil {
			t.Fatal(err)
		}
	}
	check := func(string, []byte) error { return nil }
	if _, err := first.Publish(t.Context(), Hash([]byte("abc")), check); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Publish(t.Context(), Hash([]byte("abc")), check); !errors.Is(err, os.ErrExist) {
		t.Fatal("应保留已存在的原件", err)
	}
	if _, err := s.BeginUpload("手册/内容.txt", 3); !errors.Is(err, ErrUploadExists) {
		t.Fatal(err)
	}
	up, err := s.BeginUpload("另一个目录/未完成.txt", 1)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	if err := up.Append(0, []byte("x")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := up.Publish(ctx, Hash([]byte("x")), check); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, item := range []*Upload{first, second, up} {
		if _, err := s.Stat(item.name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("残留上传临时文件", err)
		}
	}
	if _, err := s.Stat("资料/另一个目录/未完成.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestUploadLifetime(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.MkdirAll(".wekbgo", 0700); err != nil {
		t.Fatal(err)
	}
	u, err := s.beginUpload("到期.txt", 1, 15*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err = s.Stat(u.name); errors.Is(err, os.ErrNotExist) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("过期上传残留", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err = u.Append(0, []byte("a")); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for range 25 {
		up, err := s.BeginUpload("未完成.txt", 2)
		if err != nil {
			t.Fatal(err)
		}
		if err = up.Append(0, []byte("a")); err != nil {
			t.Fatal(err)
		}
		if _, err = up.Publish(t.Context(), "", nil); !errors.Is(err, ErrConflict) {
			t.Fatal(err)
		}
		if _, err = s.Stat(up.name); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("发布失败后仍占用临时文件", err)
		}
		up.Close()
	}
	active, err := s.BeginUpload("续传.txt", 2)
	if err != nil {
		t.Fatal(err)
	}
	defer active.Close()
	active.mu.Lock()
	active.expires = time.Now().Add(time.Minute)
	active.mu.Unlock()
	// 模拟旧定时回调在分段续期后才取得锁。
	active.expire()
	if err := active.Append(0, []byte("x")); err != nil {
		t.Fatal("活跃上传被旧定时回调关闭", err)
	}
}
