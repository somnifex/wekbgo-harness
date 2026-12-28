package vault

import "strings"

func (s *Store) PutRecord(name string, b []byte) error {
	if !strings.HasPrefix(name, ".wekbgo/jobs/") || strings.ContainsAny(strings.TrimPrefix(name, ".wekbgo/jobs/"), "/\\") {
		return ErrPath
	}
	return s.write(name, b, false)
}

func cachePath(p string) string                    { return ".wekbgo/parsed/" + Hash([]byte(p)) + ".json" }
func (s *Store) Cache(p string) ([]byte, error)    { return s.ReadFile(cachePath(p)) }
func (s *Store) PutCache(p string, b []byte) error { return s.write(cachePath(p), b, false) }
