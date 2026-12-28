// Package vault stores editable notes separately from rebuildable indexes.
package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const MaxNote = 16 << 20

var ErrConflict = errors.New("文件已变化，请重新读取后确认")
var ErrPath = errors.New("请使用知识库内的相对路径")

type Store struct{ *os.Root }

func Open(dir string) (*Store, error) {
	if !filepath.IsAbs(dir) {
		return nil, ErrPath
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return nil, e
	}
	return &Store{r}, nil
}
func Hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }
func (s *Store) Check(p string) error {
	if !fs.ValidPath(p) || !filepath.IsLocal(p) || strings.ContainsAny(p, "\\:\x00") {
		return ErrPath
	}
	part := ""
	for _, v := range strings.Split(p, "/") {
		if strings.HasPrefix(v, ".") || strings.HasSuffix(v, " ") || strings.HasSuffix(v, ".") || strings.EqualFold(v, "node_modules") {
			return ErrPath
		}
		part = path.Join(part, v)
		info, e := s.Lstat(part)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil || info.Mode()&os.ModeSymlink != 0 {
			return ErrPath
		}
	}
	return nil
}
func (s *Store) Load(p string, limit int64) ([]byte, error) {
	if e := s.Check(p); e != nil {
		return nil, e
	}
	info, e := s.Stat(p)
	if e != nil {
		return nil, e
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("文件过大或类型无效")
	}
	f, e := s.Open(p)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("文件超出限制")
	}
	return b, e
}
func (s *Store) Note(p string) ([]byte, error) { return s.Load(p, MaxNote) }
func (s *Store) Walk(fn func(string, fs.FileInfo) error) error {
	return fs.WalkDir(s.FS(), ".", func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if p == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || strings.EqualFold(d.Name(), "node_modules") || d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		info, e := d.Info()
		if e != nil {
			return e
		}
		return fn(p, info)
	})
}
func (s *Store) write(p string, b []byte, create bool) error {
	if e := s.MkdirAll(path.Dir(p), 0700); e != nil {
		return e
	}
	tmp := path.Join(path.Dir(p), ".wekbgo-"+rand.Text())
	f, e := s.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if e != nil {
		return e
	}
	defer s.Remove(tmp)
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	if create {
		return s.Link(tmp, p)
	}
	return s.Rename(tmp, p)
}
func (s *Store) Save(p string, b []byte, revision string) (string, error) {
	if s.Check(p) != nil || !strings.EqualFold(path.Ext(p), ".md") {
		return "", ErrPath
	}
	if len(b) > MaxNote || len(strings.TrimSpace(string(b))) == 0 || !utf8.Valid(b) {
		return "", errors.New("笔记为空、过大或编码无效")
	}
	if revision != "" {
		old, e := s.Note(p)
		if e != nil || Hash(old) != revision {
			return "", ErrConflict
		}
		if Hash(b) == revision {
			return revision, nil
		}
		hist := history(p) + "/" + revision
		if e = s.write(hist, old, true); e != nil && !errors.Is(e, os.ErrExist) {
			return "", e
		}
		latest, e := s.Note(p)
		if e != nil || Hash(latest) != revision {
			return "", ErrConflict
		}
	}
	if e := s.write(p, b, revision == ""); e != nil {
		return "", e
	}
	return Hash(b), nil
}
func history(p string) string { return ".wekbgo/versions/" + Hash([]byte(p)) }
func (s *Store) Versions(p string) ([]string, error) {
	if e := s.Check(p); e != nil {
		return nil, e
	}
	list, e := fs.ReadDir(s.FS(), history(p))
	out := []string{}
	if errors.Is(e, fs.ErrNotExist) {
		return out, nil
	}
	if e != nil {
		return nil, e
	}
	for _, d := range list {
		if len(d.Name()) == 64 {
			out = append(out, d.Name())
		}
	}
	return out, nil
}
func (s *Store) Version(p, id string) ([]byte, error) {
	if s.Check(p) != nil || len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" {
		return nil, ErrPath
	}
	b, e := s.ReadFile(history(p) + "/" + id)
	if e != nil || Hash(b) != id {
		return nil, errors.New("历史版本校验失败")
	}
	return b, nil
}
