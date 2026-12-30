package vault

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var ErrUploadExists = errors.New("目标文件已存在，未覆盖")

// 校验而不重写路径，避免不同目录被截短或清理后合并。
func UploadPath(name string) error {
	if !utf8.ValidString(name) || name == "" || strings.ContainsAny(name, "\\:\x00\r\n\t") || len("资料/"+name) > 1024 {
		return ErrPath
	}
	parts := strings.Split(name, "/")
	if len(parts) > 17 {
		return ErrPath
	}
	for _, part := range parts {
		if part == "" || strings.HasPrefix(part, ".") || strings.TrimSpace(part) != part || strings.HasSuffix(part, ".") || len(part) > 128 || strings.EqualFold(part, "node_modules") {
			return ErrPath
		}
	}
	return nil
}

// 上传期间只写隐藏目录，完整校验后用硬链接发布，目标已存在时保留原件。
type Upload struct {
	mu            sync.Mutex
	timer         *time.Timer
	store         *Store
	file          *os.File
	name, target  string
	size, written int64
	expires       time.Time
	ttl           time.Duration
}

func (s *Store) BeginUpload(name string, size int64) (*Upload, error) {
	return s.beginUpload(name, size, 5*time.Minute)
}

func (s *Store) beginUpload(name string, size int64, ttl time.Duration) (*Upload, error) {
	if UploadPath(name) != nil || size <= 0 || size > 128<<20 || strings.EqualFold(path.Ext(name), ".md") && size > MaxNote {
		return nil, ErrPath
	}
	p := "资料/" + name
	if err := s.Check(p); err != nil {
		return nil, err
	}
	if _, err := s.Lstat(p); err == nil {
		return nil, ErrUploadExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	temp := ".wekbgo/upload-" + rand.Text()
	f, err := s.OpenFile(temp, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return nil, err
	}
	u := &Upload{store: s, file: f, name: temp, target: p, size: size, expires: time.Now().Add(ttl), ttl: ttl}
	// 窗口关闭时可能收不到取消消息。过期回调不能与发布或写入并发关闭文件。
	u.mu.Lock()
	u.timer = time.AfterFunc(ttl, u.expire)
	u.mu.Unlock()
	return u, nil
}
func (u *Upload) expire() {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.file == nil {
		return
	}
	if remaining := time.Until(u.expires); remaining > 0 {
		u.timer.Reset(remaining)
		return
	}
	u.closeLocked()
}
func (u *Upload) Close() {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.closeLocked()
}
func (u *Upload) closeLocked() {
	if u.file != nil {
		u.timer.Stop()
		u.file.Close()
		u.file = nil
		u.store.Remove(u.name)
	}
}
func (u *Upload) Append(offset int64, b []byte) error {
	if u == nil {
		return ErrConflict
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.file == nil || time.Now().After(u.expires) || offset != u.written || len(b) == 0 || len(b) > 256<<10 || u.written+int64(len(b)) > u.size {
		return ErrConflict
	}
	n, err := u.file.Write(b)
	u.written += int64(n)
	if err == nil {
		u.expires = time.Now().Add(u.ttl)
		u.timer.Reset(u.ttl)
	}
	if err != nil {
		u.closeLocked()
	}
	return err
}
func (u *Upload) Publish(ctx context.Context, digest string, check func(string, []byte) error) (string, error) {
	if u == nil {
		return "", ErrConflict
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	defer u.closeLocked()
	if u.file == nil || time.Now().After(u.expires) || u.written != u.size {
		return "", ErrConflict
	}
	if err := u.file.Sync(); err != nil {
		return "", err
	}
	if _, err := u.file.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	b := make([]byte, u.size)
	_, err := io.ReadFull(u.file, b)
	if err != nil {
		return "", err
	}
	var extra [1]byte
	if n, end := u.file.Read(extra[:]); n != 0 || end != io.EOF || Hash(b) != digest {
		return "", ErrConflict
	}
	if err = check(u.target, b); err != nil {
		return "", err
	}
	if err = u.store.Check(u.target); err != nil {
		return "", err
	}
	if err = u.store.MkdirAll(path.Dir(u.target), 0700); err != nil {
		return "", err
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	if err = u.store.Link(u.name, u.target); err != nil {
		return "", err
	}
	return u.target, nil
}
