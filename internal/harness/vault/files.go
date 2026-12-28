package vault

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

const trash = ".wekbgo/trash"

func (s *Store) Revision(p string) (string, error) {
	if s.Check(p) != nil {
		return "", ErrPath
	}
	return s.digest(p)
}
func (s *Store) digest(p string) (string, error) {
	f, e := s.Open(p)
	if e != nil {
		return "", e
	}
	defer f.Close()
	i, e := f.Stat()
	if e != nil || !i.Mode().IsRegular() {
		return "", ErrPath
	}
	h := sha256.New()
	if _, e = io.Copy(h, f); e != nil {
		return "", e
	}
	return fmt.Sprintf("%x", h.Sum(nil)), nil
}

// 隐藏回收区只由本模块构造。保留完整相对路径，重启后可以由磁盘重建清单。
func (s *Store) Trash() ([]Move, error) {
	var rows []Move
	err := fs.WalkDir(s.FS(), trash, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.Type().IsRegular() {
			return nil
		}
		key, orig, ok := strings.Cut(strings.TrimPrefix(p, trash+"/"), "/")
		if ok && validKey(key) && s.Check(orig) == nil {
			rows = append(rows, Move{From: orig, To: key})
		}
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	return rows, err
}
func validKey(k string) bool {
	return len(k) >= 26 && len(k) <= 64 && strings.Trim(k, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == ""
}
func (s *Store) Transfer(mode, p, to, key, rev string, confirm bool) (string, error) {
	if s.Check(p) != nil {
		return "", ErrPath
	}
	from := p
	switch mode {
	case "move":
		if UploadPath(to) != nil || s.Check(to) != nil || !strings.EqualFold(path.Ext(p), path.Ext(to)) {
			return "", ErrPath
		}
	case "trash":
		var stamp [8]byte
		binary.BigEndian.PutUint64(stamp[:], uint64(time.Now().UnixMilli()))
		to = trash + "/" + base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(stamp[:]) + rand.Text() + "/" + p
	case "restore":
		if !validKey(key) {
			return "", ErrPath
		}
		from = trash + "/" + key + "/" + p
		if to == "" {
			to = p
		} else if UploadPath(to) != nil || s.Check(to) != nil || !strings.EqualFold(path.Ext(p), path.Ext(to)) {
			return "", ErrPath
		}
	default:
		return "", ErrPath
	}
	for _, name := range []string{from, to, history(from), history(to), cachePath(from), cachePath(to)} {
		for d := name; d != "."; d = path.Dir(d) {
			if info, e := s.Lstat(d); e == nil && info.Mode()&os.ModeSymlink != 0 {
				return "", ErrPath
			}
		}
	}
	got, err := s.digest(from)
	if err != nil || rev != "" && rev != got {
		return "", ErrConflict
	}
	if _, e := s.Lstat(to); !errors.Is(e, os.ErrNotExist) {
		return "", ErrConflict
	}
	if _, e := s.Lstat(history(to)); !errors.Is(e, os.ErrNotExist) {
		return "", ErrConflict
	}
	if !confirm {
		return got, nil
	}
	if rev == "" {
		return "", ErrConflict
	}
	if err = s.relocate(from, to, rev); err != nil {
		return "", err
	}
	// 解析缓存可重建。只迁移存在的缓存，读取时仍需原件哈希一致。
	if _, e := s.Lstat(cachePath(to)); errors.Is(e, os.ErrNotExist) {
		_ = s.Rename(cachePath(from), cachePath(to))
	}
	return got, nil
}

func (s *Store) TrashInfo(p, key string, preview bool) (int64, int64, []byte, error) {
	if !validKey(key) || s.Check(p) != nil {
		return 0, 0, nil, ErrPath
	}
	name := trash + "/" + key + "/" + p
	for d := name; d != "."; d = path.Dir(d) {
		if i, e := s.Lstat(d); e != nil || i.Mode()&os.ModeSymlink != 0 {
			return 0, 0, nil, ErrPath
		}
	}
	st, e := s.Stat(name)
	if e != nil || !st.Mode().IsRegular() {
		return 0, 0, nil, ErrPath
	}
	var stamp int64
	if len(key) == 39 {
		if b, e := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(key[:13]); e == nil && len(b) == 8 {
			stamp = int64(binary.BigEndian.Uint64(b))
		}
	}
	if !preview {
		return st.Size(), stamp, nil, nil
	}
	f, e := s.Open(name)
	if e != nil {
		return 0, 0, nil, e
	}
	defer f.Close()
	data, e := io.ReadAll(io.LimitReader(f, 128<<20))
	return st.Size(), stamp, data, e
}
