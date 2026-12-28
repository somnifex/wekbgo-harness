package vault

import (
	"errors"
	"gopkg.in/yaml.v3"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

type Entry struct {
	Size  int64  `json:"size,omitempty"`
	State string `json:"state,omitempty"`
	JobID string `json:"jobId,omitempty"`

	Type     string   `json:"type,omitempty"`
	Path     string   `json:"path"`
	Title    string   `json:"title"`
	Tags     []string `json:"tags,omitempty"`
	Links    []string `json:"links,omitempty"`
	Revision string   `json:"revision"`
	Updated  int64    `json:"updated"`
}

var wiki = regexp.MustCompile(`\[\[([^#|\]]+)(?:[^\]]*)\]\]`)

func Metadata(p string, b []byte) Entry {
	m := Entry{Path: p, Revision: Hash(b)}
	body := strings.ReplaceAll(string(b), "\r\n", "\n")
	if strings.HasPrefix(body, "---\n") {
		if front, rest, ok := strings.Cut(body[4:], "\n---"); ok && len(front) < 32768 {
			var meta struct {
				Title string
				Tags  []string
			}
			if yaml.Unmarshal([]byte(front), &meta) == nil {
				m.Title = meta.Title
				m.Tags = meta.Tags
				body = rest
			}
		}
	}
	fence := ""
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "~~~") || strings.HasPrefix(line, "\x60\x60\x60") {
			if fence == "" {
				fence = line[:3]
			} else if fence == line[:3] {
				fence = ""
			}
			continue
		}
		if fence != "" {
			continue
		}
		if m.Title == "" && strings.HasPrefix(line, "# ") {
			m.Title = strings.TrimSpace(line[2:])
		}
		for _, a := range wiki.FindAllStringSubmatch(line, -1) {
			m.Links = append(m.Links, strings.TrimSpace(a[1]))
		}
	}
	if m.Title == "" {
		m.Title = strings.TrimSuffix(path.Base(p), path.Ext(p))
	}
	return m
}
func (s *Store) Catalog() ([]Entry, error) {
	entries := []Entry{}
	e := s.Walk(func(p string, i fs.FileInfo) error {
		if !strings.EqualFold(path.Ext(p), ".md") {
			return nil
		}
		b, e := s.Note(p)
		if e != nil {
			return e
		}
		m := Metadata(p, b)
		m.Updated = i.ModTime().UnixMilli()
		entries = append(entries, m)
		return nil
	})
	return entries, e
}
func Inspect(notes []Entry) map[string]any {
	aliases := map[string][]string{}
	hashes := map[string][]string{}
	back := map[string][]string{}
	broken := map[string][]string{}
	ambiguous := map[string][]string{}
	var inbox, isolated []string
	key := func(a string) string { return strings.TrimSuffix(strings.ToLower(a), ".md") }
	for _, n := range notes {
		if strings.HasPrefix(n.Path, "Inbox/") {
			inbox = append(inbox, n.Path)
		}
		hashes[n.Revision] = append(hashes[n.Revision], n.Path)
		for _, a := range []string{n.Path, path.Base(n.Path), n.Title} {
			k := key(a)
			if !slices.Contains(aliases[k], n.Path) {
				aliases[k] = append(aliases[k], n.Path)
			}
		}
	}
	for _, n := range notes {
		for _, to := range n.Links {
			a := aliases[key(to)]
			switch len(a) {
			case 0:
				broken[n.Path] = append(broken[n.Path], to)
			case 1:
				back[a[0]] = append(back[a[0]], n.Path)
			default:
				ambiguous[n.Path] = append(ambiguous[n.Path], to)
			}
		}
	}
	for _, n := range notes {
		if len(back[n.Path])+len(n.Links) == 0 {
			isolated = append(isolated, n.Path)
		}
	}
	var dups [][]string
	for _, v := range hashes {
		if len(v) > 1 {
			dups = append(dups, v)
		}
	}
	return map[string]any{"notes": len(notes), "inbox": inbox, "duplicates": dups, "broken": broken, "ambiguous": ambiguous, "isolated": isolated, "backlinks": back}
}

type Move struct{ From, To, Revision string }

func (s *Store) Organize(moves []Move, confirm bool) error {
	if len(moves) > 100 {
		return errors.New("一次最多整理 100 篇笔记")
	}
	seen := map[string]bool{}
	for _, m := range moves {
		for _, p := range []string{m.From, m.To} {
			k := strings.ToLower(p)
			if seen[k] || s.Check(p) != nil || !strings.EqualFold(path.Ext(p), ".md") {
				return ErrPath
			}
			seen[k] = true
		}
		if _, e := s.Lstat(m.To); !errors.Is(e, os.ErrNotExist) {
			return ErrConflict
		}
		if _, e := s.Lstat(history(m.To)); !errors.Is(e, fs.ErrNotExist) {
			return ErrConflict
		}
		b, e := s.Note(m.From)
		if e != nil || Hash(b) != m.Revision {
			return ErrConflict
		}
	}
	if !confirm {
		return nil
	}
	var done []Move
	for _, m := range moves {
		e := s.relocate(m.From, m.To, m.Revision)
		if e != nil {
			for _, prev := range slices.Backward(done) {
				e = errors.Join(e, s.relocate(prev.To, prev.From, prev.Revision))
			}
			return e
		}
		done = append(done, m)
	}
	return nil
}
func (s *Store) relocate(from, to, rev string) error {
	if e := s.MkdirAll(path.Dir(to), 0700); e != nil {
		return e
	}
	if e := s.Link(from, to); e != nil {
		return e
	}
	digest, e := s.digest(from)
	if e != nil || digest != rev {
		_ = s.Remove(to)
		return ErrConflict
	}
	// Keep snapshots at the destination and roll back the directory on failure.
	_, versionErr := s.Lstat(history(from))
	if versionErr == nil {
		if _, err := s.Lstat(history(to)); !errors.Is(err, fs.ErrNotExist) {
			_ = s.Remove(to)
			return ErrConflict
		}
		if e = s.Rename(history(from), history(to)); e != nil {
			_ = s.Remove(to)
			return e
		}
	} else if !errors.Is(versionErr, fs.ErrNotExist) {
		_ = s.Remove(to)
		return versionErr
	}
	if e = s.Remove(from); e != nil {
		if versionErr == nil {
			e = errors.Join(e, s.Rename(history(to), history(from)))
		}
		_ = s.Remove(to)
		return e
	}
	return nil
}
