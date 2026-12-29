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

// RollbackCache restores the last readable result if the index transaction failed.
func (s *Store) RollbackCache(p string, previous []byte) error {
	if previous == nil {
		return s.Remove(cachePath(p))
	}
	return s.PutCache(p, previous)
}
