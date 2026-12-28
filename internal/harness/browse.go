package harness

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/harness/vault"
)

// 浏览队列串行访问。目录始终来自文件系统，索引仅用来判定是否已收录。
type fileMetadata struct {
	entry    vault.Entry
	modified int64
	checked  time.Time
}
type fileJob struct{ Revision, State, ID string }

func (c *Core) list(ctx context.Context, a args) (any, error) {
	if a.Limit == 0 {
		a.Limit = 30
	}
	if a.Mode == "recent" {
		a.Sort = "recent"
	} else if a.Mode != "" {
		return nil, errors.New("目录排序方式无效")
	}
	if !slices.Contains([]string{"", "recent", "oldest", "name", "reverse"}, a.Sort) {
		return nil, vault.ErrPath
	}
	start, token := 0, ""
	if len(a.Cursor) > 0 {
		var raw string
		if json.Unmarshal(a.Cursor, &raw) != nil {
			return nil, vault.ErrConflict
		}
		prefix, key, ok := strings.Cut(raw, ".")
		n, err := strconv.Atoi(prefix)
		if !ok || key == "" || err != nil || n <= 0 {
			return nil, vault.ErrConflict
		}
		start, token = n, key
	}
	var versions map[string]string
	if a.Details {
		var err error
		versions, err = c.index.Versions(ctx)
		if err != nil {
			return nil, err
		}
	}
	digest := sha256.New()
	_ = json.NewEncoder(digest).Encode([]any{a.Folder, a.Tag, a.Tags, a.Types, a.Sort, a.State, a.Details})
	items := []vault.Entry{}
	folders, tags, types := map[string]int{}, map[string]int{}, map[string]int{}
	now := time.Now()
	cache := map[string]fileMetadata{}
	var latest int64
	var unavailable int
	err := c.store.Walk(func(p string, info fs.FileInfo) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !supported(p) {
			return nil
		}
		inScope := a.Folder == "" || strings.HasPrefix(p, strings.TrimSuffix(a.Folder, "/")+"/")
		old, hit := c.catalog[p]
		if !inScope && !a.Details {
			if hit {
				cache[p] = old
			}
			return nil
		}
		job := a.Jobs[p]
		needHash := markdown(p) || job.Revision != "" || versions[p] != ""
		modified := info.ModTime().UnixNano()
		if !hit || old.modified != modified || old.entry.Size != info.Size() || now.Sub(old.checked) > 5*time.Minute || a.Refresh || needHash && old.entry.Revision == "" {
			m := vault.Entry{Path: p, Title: path.Base(p), Size: info.Size(), Updated: info.ModTime().UnixMilli(), Type: strings.TrimPrefix(strings.ToLower(path.Ext(p)), ".")}
			if markdown(p) {
				b, e := c.store.Note(p)
				if e != nil {
					m.State = "不可读"
				} else {
					meta := vault.Metadata(p, b)
					// 标题和链接可能引用整篇笔记的底层字符串，缓存仅保留元数据。
					m.Title, m.Tags, m.Revision = strings.Clone(meta.Title), meta.Tags, meta.Revision
					for i, link := range meta.Links {
						meta.Links[i] = strings.Clone(link)
					}
					m.Links = meta.Links
				}
			} else if needHash {
				rev, e := c.store.Revision(p)
				if e != nil {
					m.State = "不可读"
				} else {
					m.Revision = rev
				}
			}
			old = fileMetadata{m, modified, now}
		}
		m := old.entry
		if m.State == "不可读" {
			unavailable++
		} else {
			cache[p] = old
		}
		if a.Details {
			m.Links = nil
			if m.State == "" {
				m.State = "未索引"
				if m.Revision != "" && versions[p] == m.Revision {
					m.State = "已索引"
				}
				if job.Revision != "" && job.Revision == m.Revision && (job.State != "已完成" || m.State == "已索引") {
					m.State, m.JobID = job.State, job.ID
				}
			}
			latest = max(latest, m.Updated)
			folders[""]++
			for d := path.Dir(p); d != "."; d = path.Dir(d) {
				folders[d]++
			}
			types[m.Type]++
			seen := make(map[string]bool, len(m.Tags))
			for _, tag := range m.Tags {
				if tag != "" && !seen[tag] {
					tags[tag]++
					seen[tag] = true
				}
			}
		}
		if !inScope || a.Tag != "" && !slices.Contains(m.Tags, a.Tag) || len(a.Types) > 0 && !slices.Contains(a.Types, m.Type) || a.State != "" && a.State != m.State {
			return nil
		}
		for _, t := range a.Tags {
			if !slices.Contains(m.Tags, t) {
				return nil
			}
		}
		fmt.Fprintf(digest, "%q %d %d %s %s %s\n", p, m.Size, modified, m.Revision, m.State, m.JobID)
		items = append(items, m)
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.catalog = cache
	stamp := fmt.Sprintf("%x", digest.Sum(nil)[:12])
	if token != "" && (token != stamp || start >= len(items)) {
		return nil, vault.ErrConflict
	}
	if a.Sort != "" {
		slices.SortStableFunc(items, func(x, y vault.Entry) int {
			switch a.Sort {
			case "recent":
				return cmp.Compare(y.Updated, x.Updated)
			case "oldest":
				return cmp.Compare(x.Updated, y.Updated)
			case "reverse":
				return strings.Compare(strings.ToLower(y.Title), strings.ToLower(x.Title))
			}
			return strings.Compare(strings.ToLower(x.Title), strings.ToLower(y.Title))
		})
	}
	end := min(len(items), start+a.Limit)
	r := result{"items": items[start:end], "total": len(items)}
	if a.Details && start == 0 {
		r["facets"] = result{"folders": folders, "tags": tags, "types": types, "updated": latest}
	}
	if unavailable > 0 {
		r["warning"] = fmt.Sprintf("%d 份文件不可读，请检查权限和笔记大小", unavailable)
	}
	if end < len(items) {
		r["cursor"] = strconv.Itoa(end) + "." + stamp
	}
	return r, nil
}
