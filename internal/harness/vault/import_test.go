package vault

import (
	"errors"
	"os"
	"testing"
	"time"
)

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
}
