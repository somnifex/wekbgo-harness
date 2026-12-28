package harness

import (
	"context"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"io"
	"path"
	"strings"
)

// 仅管理路由可用。回收项不对模型或通用读取工具开放。
func (c *Core) file(ctx context.Context, a args) (any, error) {
	if a.Mode == "bin" {
		rows, err := c.store.Trash()
		if err != nil {
			return nil, err
		}
		files := []result{}
		for _, row := range rows {
			if supported(row.From) {
				size, stamp, _, err := c.store.TrashInfo(row.From, row.To, false)
				if err != nil {
					return nil, err
				}
				files = append(files, result{"path": row.From, "key": row.To, "size": size, "deleted": stamp})
			}
		}
		return result{"items": files}, nil
	}
	if !supported(a.Path) || c.store.Check(a.Path) != nil {
		return nil, vault.ErrPath
	}
	if a.Mode == "peek" {
		_, _, b, e := c.store.TrashInfo(a.Path, a.Key, true)
		if e != nil {
			return nil, e
		}
		out := result{"revision": vault.Hash(b)}
		if markdown(a.Path) || strings.EqualFold(path.Ext(a.Path), ".txt") {
			out["content"] = string(b[:min(len(b), 8192)])
		} else if image, e := parser.Render(ctx, a.Path, b, 1); e == nil {
			out["image"] = image
		} else {
			out["content"] = "此格式暂不支持预览，请改名恢复后查看。"
		}
		return out, nil
	}
	if a.Mode == "revision" {
		rev, err := c.store.Revision(a.Path)
		if err != nil || a.Revision != "" && rev != a.Revision {
			return nil, vault.ErrConflict
		}
		return result{"revision": rev}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rev, err := c.store.Transfer(a.Mode, a.Path, a.To, a.Key, a.Revision, a.Confirm)
	if err != nil {
		return nil, err
	}
	out := result{"revision": rev, "applied": a.Confirm}
	if a.Confirm && a.Mode != "restore" {
		if err := c.index.Remove(ctx, a.Path); err != nil {
			out["warning"] = "文件已移动，请重建索引"
		}
	}
	if a.Confirm && a.Mode != "trash" {
		dest := a.To
		if dest == "" {
			dest = a.Path
		}
		if err := c.refreshOne(ctx, dest); err != nil {
			out["warning"] = "文件已恢复或移动，请重新解析以更新索引"
		}
	}
	return out, nil
}

// 按 1 MiB 返回原件，首段给出版本，浏览器在使用前核对完整摘要。
func (c *Core) original(a args) (any, error) {
	ext := strings.ToLower(path.Ext(a.Path))
	switch ext {
	case ".pdf", ".jpg", ".jpeg", ".png", ".webp", ".gif", ".bmp":
	default:
		return nil, parser.ErrFormat
	}
	if c.store.Check(a.Path) != nil || a.Offset < 0 {
		return nil, vault.ErrPath
	}
	f, e := c.store.Open(a.Path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || info.Size() > parser.MaxFileSize || a.Offset >= info.Size() {
		return nil, parser.ErrLimit
	}
	rev := a.Revision
	if a.Offset == 0 {
		got, e := c.store.Revision(a.Path)
		if e != nil || rev != "" && got != rev {
			return nil, vault.ErrConflict
		}
		rev = got
	} else if rev == "" {
		return nil, vault.ErrConflict
	}
	b := make([]byte, min(1<<20, info.Size()-a.Offset))
	if _, e = io.ReadFull(io.NewSectionReader(f, a.Offset, int64(len(b))), b); e != nil {
		return nil, e
	}
	return result{"data": b, "revision": rev, "size": info.Size()}, nil
}
