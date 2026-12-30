package vault

import (
	"encoding/hex"
	"os"
)

func mediaPath(id string) string { return ".wekbgo/media/" + id[:2] + "/" + id + ".png" }
func (s *Store) PutMedia(png []byte) (string, error) {
	id := Hash(png)
	p := mediaPath(id)
	if b, e := s.ReadFile(p); e == nil && Hash(b) == id {
		return id, nil
	}
	return id, s.write(p, png, false)
}
func (s *Store) Media(id string) ([]byte, error) {
	if _, err := hex.DecodeString(id); len(id) != 64 || err != nil {
		return nil, ErrPath
	}
	p := mediaPath(id)
	st, err := s.Lstat(p)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 12<<20 {
		return nil, os.ErrNotExist
	}
	data, err := s.ReadFile(p)
	if err != nil || Hash(data) != id {
		return nil, ErrConflict
	}
	return data, nil
}
