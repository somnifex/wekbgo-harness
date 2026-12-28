package harness

import (
	"errors"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"os"
	"path"
	"strings"
)

type uploadCandidate struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// 预检只读取目标目录；文件格式还会在原件完整到达后再次验证。
func (c *Core) planUpload(files []uploadCandidate) (any, error) {
	if len(files) == 0 || len(files) > 10000 {
		return nil, errors.New("每批请选择 1 至 10000 个文件")
	}
	entries := make([]result, 0, len(files))
	seen, dirs := map[string]bool{}, map[string]bool{}
	for _, file := range files {
		state, reason := "waiting", ""
		key := strings.ToLower(file.Path)
		switch {
		case len(file.Path) > 2048:
			reason = "路径超过长度限制"
		case hiddenUpload(file.Path):
			reason = "隐藏文件、隐藏目录或 node_modules"
		case vault.UploadPath(file.Path) != nil:
			reason = "路径无法原样保存（最多 16 层子目录、名称 128 字节、完整路径 1024 字节）"
		case !supported(file.Path):
			reason = "不支持此文件类型"
		case file.Size <= 0:
			reason = "空文件"
		case markdown(file.Path) && file.Size > vault.MaxNote:
			reason = "Markdown 笔记超过 16 MiB"
		case file.Size > parser.MaxFileSize:
			reason = "超过单文件 128 MiB 限制"
		case seen[key]:
			reason = "本批次目标路径重复"
		default:
			target := "资料/" + file.Path
			if c.store.Check(target) != nil {
				reason = "目标路径不可用"
			} else if info, err := c.store.Lstat(target); err == nil {
				if info.Mode().IsRegular() {
					state, reason = "existing", "目标文件已存在，未覆盖"
				} else {
					reason = "目标位置已被占用"
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				reason = "无法读取目标位置"
			}
		}
		if reason == "" {
			conflict := dirs[key]
			for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
				if seen[dir] {
					conflict = true
					break
				}
			}
			if conflict {
				reason = "本批次文件和目录重名"
			}
		}
		if reason == "" || state == "existing" {
			seen[key] = true
			for dir := path.Dir(key); dir != "."; dir = path.Dir(dir) {
				dirs[dir] = true
			}
		}
		if reason != "" && state == "waiting" {
			state = "skipped"
		}
		entries = append(entries, result{"path": file.Path, "size": file.Size, "state": state, "reason": reason})
	}
	return result{"entries": entries}, nil
}

func hiddenUpload(p string) bool {
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") || strings.EqualFold(part, "node_modules") {
			return true
		}
	}
	return false
}
