package vault

import (
	"context"
	"encoding/json"
	"path"
	"slices"
	"strings"
)

// A proposal binds both notes. The client can select identifiers, never supply replacement text.
type Suggestion struct {
	ID             string `json:"id"`
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	Before         string `json:"before"`
	After          string `json:"after"`
	Target         string `json:"target"`
	Revision       string `json:"revision"`
	TargetRevision string `json:"targetRevision"`
}

func Suggestions(notes []Entry) []Suggestion {
	report := Inspect(notes)
	broken := report["broken"].(map[string][]string)
	back := report["backlinks"].(map[string][]string)
	byName, byTag := map[string][]Entry{}, map[string][]Entry{}
	first := map[string]Entry{}
	var out []Suggestion
	stem := func(s string) string { return strings.TrimSuffix(strings.ToLower(path.Base(s)), ".md") }
	for _, n := range notes {
		if strings.HasPrefix(n.Path, "归档/") {
			continue
		}
		byName[stem(n.Path)] = append(byName[stem(n.Path)], n)
		for _, tag := range n.Tags {
			if tag != "" {
				byTag[tag] = append(byTag[tag], n)
			}
		}
		if _, ok := first[n.Revision]; !ok || len(back[n.Path]) > 0 {
			first[n.Revision] = n
		}
	}
	for _, n := range notes {
		if strings.HasPrefix(n.Path, "归档/") || len(out) >= 100 {
			continue
		}
		add := func(kind, before, after string, target Entry) {
			s := Suggestion{Path: n.Path, Revision: n.Revision, Kind: kind, Before: before, After: after, Target: target.Path, TargetRevision: target.Revision}
			raw, _ := json.Marshal(s)
			s.ID = Hash(raw)
			out = append(out, s)
		}
		if original := first[n.Revision]; original.Path != n.Path {
			if len(back[n.Path]) == 0 {
				add("重复笔记", n.Path, "归档/重复/"+n.Path, original)
			}
			continue
		}
		linked := func(target Entry) bool {
			return target.Path == n.Path || target.Revision == n.Revision || strings.ContainsAny(target.Path, "#|[]\r\n") || slices.Contains(back[target.Path], n.Path)
		}
		count := len(out)
		for _, missing := range broken[n.Path] {
			candidates := byName[stem(missing)]
			if len(candidates) == 1 && !linked(candidates[0]) && first[candidates[0].Revision].Path == candidates[0].Path {
				add("修复链接", "[["+missing+"]]", "[["+candidates[0].Path+"]]", candidates[0])
				break
			}
		}
		if len(out) != count || len(broken[n.Path]) > 0 {
			continue
		}
		for _, tag := range n.Tags {
			group := byTag[tag]
			if len(group) == 2 && group[0].Path == n.Path && !linked(group[1]) && !slices.Contains(back[n.Path], group[1].Path) && first[group[1].Revision].Path == group[1].Path {
				add("关联主题", "", "[["+group[1].Path+"]]", group[1])
				break
			}
		}
	}
	return out
}

func (s *Store) ApplySuggestion(ctx context.Context, item Suggestion) error {
	target, err := s.Note(item.Target)
	if err != nil || Hash(target) != item.TargetRevision {
		return ErrConflict
	}
	data, err := s.Note(item.Path)
	if err != nil || Hash(data) != item.Revision {
		return ErrConflict
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	switch item.Kind {
	case "重复笔记":
		return s.Organize([]Move{{From: item.Path, To: item.After, Revision: item.Revision}}, true)
	case "修复链接":
		if strings.Count(string(data), item.Before) != 1 {
			return ErrConflict
		}
		updated := strings.Replace(string(data), item.Before, item.After, 1)
		if !slices.Contains(Metadata(item.Path, []byte(updated)).Links, item.Target) {
			return ErrConflict
		}
		data = []byte(updated)
	case "关联主题":
		data = append(data, []byte("\n\n"+item.After+"\n")...)
		if !slices.Contains(Metadata(item.Path, data).Links, item.Target) {
			return ErrConflict
		}
	default:
		return ErrPath
	}
	_, err = s.Save(item.Path, data, item.Revision)
	return err
}
