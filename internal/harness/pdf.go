package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"os"
	"strings"
)

// 原件版本、组件指纹、解析脚本及保留选项共同决定断点能否复用。
func (c *Core) parsePDF(ctx context.Context, a args, b []byte, o parser.Options, rev string) (parser.Artifact, error) {
	count, engine, err := parser.PDFInfo(ctx, b)
	if err != nil {
		return parser.Artifact{}, err
	}
	if a.Page > count || a.Page > 0 && a.Revision != rev {
		return parser.Artifact{}, vault.ErrConflict
	}
	key := vault.Hash([]byte(strings.Join([]string{"pdf-v1", rev, engine, os.Getenv("WEKBGO_KEEP_IMAGES"), os.Getenv("WEKBGO_KEEP_TABLES")}, "/")))
	name := func(i int) string { return fmt.Sprintf(".wekbgo/jobs/pdf-%s-%04d", key, i) }
	pages := map[int][]byte{}
	// 断点仅包含逐页原始输出，合并后仍执行完整的跨页检查。
	total := 0
	for i := 1; i <= count; i++ {
		if ctx.Err() != nil {
			return parser.Artifact{}, ctx.Err()
		}
		if a.Refresh || a.Page == i {
			continue
		}
		path := name(i)
		st, e := c.store.Lstat(path)
		if e != nil || !st.Mode().IsRegular() || st.Size() <= 64 || st.Size() > 32<<20 {
			continue
		}
		data, e := c.store.ReadFile(path)
		if e != nil || len(data) <= 64 || vault.Hash(append([]byte(path), data[64:]...)) != string(data[:64]) {
			continue
		}
		var pg struct {
			Number int
			Review bool
			Issue  string
		}
		if json.Unmarshal(data[64:], &pg) != nil || pg.Number != i || a.Page == 0 && (pg.Review || pg.Issue != "") {
			continue
		}
		total += len(data)
		if total > 64<<20 {
			return parser.Artifact{}, parser.ErrLimit
		}
		pages[i] = data[64:]
	}
	if a.Page > 0 && len(pages) != count-1 {
		return parser.Artifact{}, parser.ErrCheckpoint
	}
	ctx = parser.WithPDFStream(ctx, count, pages, func(i int, raw []byte) error {
		path := name(i)
		sum := vault.Hash(append([]byte(path), raw...))
		if e := c.store.PutRecord(path, append([]byte(sum), raw...)); e != nil {
			return parser.ErrCheckpoint
		}
		return nil
	})
	doc, err := parser.Parse(ctx, a.Path, b, o)
	if err == nil && len(doc.Pages) != count {
		return parser.Artifact{}, parser.ErrFormat
	}
	return doc, err
}

func pageSummary(art parser.Artifact, rev string, indexed int) result {
	issues := map[int]string{}
	sources := map[int]string{}
	for _, pg := range art.Pages {
		if art.Engine == "local" && pg.Geometry != nil {
			switch {
			case pg.Blank:
				sources[pg.Number] = "空白页"
			case len(pg.Geometry.Pixels) > 0:
				sources[pg.Number] = "扫描页"
			default:
				sources[pg.Number] = "文字层"
			}
		}
		if pg.Source != "" {
			sources[pg.Number] = map[string]string{"native": "文字层", "mixed": "图文混排", "table": "表格", "scan": "扫描页", "vision": "AI 识别", "transcript": "VLM 纯文字转录", "manual": "人工校正"}[pg.Source]
		}
		switch {
		case pg.Issue != "":
			issues[pg.Number] = pg.Issue
		case len(pg.Suspects) > 0:
			issues[pg.Number] = "本地表格检测存在疑点，请核对原页"
		case pg.Blank:
			issues[pg.Number] = "空白页，未建立索引"
		case strings.TrimSpace(pg.Text) == "" && len(pg.Figures) == 0:
			issues[pg.Number] = "此页尚无可搜索文字，请配置 AI 或离线文字识别"
			if len(pg.Regions) > 0 {
				onlyMargins := true
				for _, region := range pg.Regions {
					onlyMargins = onlyMargins && region.Margin
				}
				if onlyMargins {
					issues[pg.Number] = "仅有页眉或页脚，未建立正文索引"
				}
			}
		case pg.Review:
			issues[pg.Number] = "文字或表格识别不确定，请对照原页"
		}
	}
	return result{"revision": rev, "pages": len(art.Pages), "review": art.Review, "issues": issues, "sources": sources, "indexedPages": indexed, "engine": art.Engine, "indexed": indexed > 0}
}
