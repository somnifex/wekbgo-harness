package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"os"
	"path"
	"slices"
	"strings"
)

type reviewEdit struct {
	Page                                     int
	Figure, Asset, Status, Previous, Content string
}

// 同一原件可以被多次解析，除原件版本外还要核对当前校对对象。
func (c *Core) applyReview(ctx context.Context, a args, rev string) (parser.Artifact, error) {
	doc, err := c.cachedFigures(a)
	if err != nil {
		return doc, err
	}
	edit := a.Correction
	text := strings.TrimSpace(edit.Content)
	if !a.Images || rev != a.Revision || doc.Version != 1 || !retained(doc) || text == "" || len(text) > 80000 || strings.ContainsRune(text, 0) {
		return doc, vault.ErrConflict
	}
	for i := range doc.Pages {
		p := &doc.Pages[i]
		if p.Number != edit.Page {
			continue
		}
		if edit.Figure == "" {
			if !strings.EqualFold(path.Ext(a.Path), ".pdf") || !p.Review || p.Text != edit.Previous || p.Blank {
				return doc, vault.ErrConflict
			}
			// 人工录入的正文没有可复用的表格或字符坐标，保留插图和原页几何。
			*p = parser.Page{Number: p.Number, Text: text, Source: "manual", Geometry: p.Geometry, Figures: p.Figures, FigureScan: p.FigureScan, FigureIssue: p.FigureIssue, Detect: p.Detect, Sheet: p.Sheet}
			return doc.Finalize(ctx)
		}
		for j := range p.Figures {
			f := &p.Figures[j]
			if f.ID != edit.Figure {
				continue
			}
			if len(text) > 8192 || f.Asset != edit.Asset || f.Status != edit.Status || f.Description != edit.Previous || !c.hasMedia(f.Asset) {
				return doc, vault.ErrConflict
			}
			f.Description, f.Status, f.Manual, f.Model, f.Issue = text, "ready", true, "", ""
			return doc, nil
		}
	}
	return doc, vault.ErrConflict
}

func (c *Core) cachedFigures(a args) (parser.Artifact, error) {
	var doc parser.Artifact
	rev, e := c.store.Revision(a.Path)
	if e != nil || rev == "" || a.Revision != "" && a.Revision != rev {
		return doc, vault.ErrConflict
	}
	raw, e := c.store.Cache(a.Path)
	if errors.Is(e, os.ErrNotExist) {
		return parser.Artifact{Hash: rev}, nil
	}
	if e != nil || json.Unmarshal(raw, &doc) != nil || doc.Hash != rev {
		return parser.Artifact{}, parser.ErrCheckpoint
	}
	return doc, nil
}

func (c *Core) figurePlan(ctx context.Context, a args, data []byte, out result) (any, error) {
	// 单图重试只读取同版缓存，不重排图片或重新定位其他页面。
	if a.Figure != "" {
		doc, err := c.cachedFigures(a)
		if err != nil {
			return nil, err
		}
		for _, p := range doc.Pages {
			for _, f := range p.Figures {
				if f.ID == a.Figure && f.Asset != "" && c.hasMedia(f.Asset) {
					c.figurePath, c.figuresPrepared, c.previewDoc = a.Path, false, doc
					c.previewNative, c.previewTranscript = true, false
					out["pages"], out["selected"], out["pageNumbers"] = len(doc.Pages), 0, []int{}
					out["figures"], out["target"] = 1, f
					return out, nil
				}
			}
		}
		return nil, vault.ErrConflict
	}
	doc, err := parser.Parse(ctx, a.Path, data, parser.Options{Mode: "local", NativeOnly: true})
	if err != nil && !errors.Is(err, parser.ErrReview) {
		return nil, err
	}
	var old parser.Artifact
	if a.Supplement {
		old, err = c.cachedFigures(a)
		if err != nil {
			return nil, err
		}
	}
	selected := []int{}
	reasons := map[int]string{}
	count := 0
	for i := range doc.Pages {
		p := &doc.Pages[i]
		if p.Blank {
			continue
		}
		parser.DetectFigures(a.Path, data, p)
		if len(old.Pages) == len(doc.Pages) && old.Pages[i].Number == p.Number {
			last := old.Pages[i]
			p.FigureIssue = last.FigureIssue
			if !last.Review && last.Text != "" {
				p.Text, p.Review, p.Source = last.Text, false, last.Source
			}
			if last.FigureScan && !last.Review {
				p.FigureScan, p.Detect = true, false
			}
			if len(last.Figures) > 0 && !externalFigures(a.Path) {
				p.Figures = last.Figures
				p.Detect = false
			}
			if last.FigureIssue != "" {
				p.FigureScan, p.Detect = false, true
			}
		}
		count += len(p.Figures)
		if strings.EqualFold(path.Ext(a.Path), ".pdf") && !p.FigureScan && (p.Detect || p.Review || a.Confirm && !a.Supplement || p.Complex && len(p.Figures) == 0 && a.Scope != "scan") {
			selected = append(selected, p.Number)
			reasons[p.Number] = p.Source
		}
	}
	c.figurePath, c.figuresPrepared = a.Path, false
	c.previewNative = true
	c.previewTranscript = false
	c.previewDoc = doc
	out["pages"], out["selected"], out["pageNumbers"], out["reasons"], out["figures"] = len(doc.Pages), len(selected), selected, reasons, count
	return out, nil
}

func externalFigures(name string) bool {
	switch strings.ToLower(path.Ext(name)) {
	case ".md", ".markdown", ".htm", ".html":
		return true
	}
	return false
}
func (c *Core) extractFigure(ctx context.Context, name string, data []byte, f parser.Figure) ([]byte, error) {
	if externalFigures(name) {
		if f.Resource == "" || strings.HasPrefix(f.Resource, "/") || strings.HasPrefix(path.Clean(f.Resource), "../") {
			return nil, vault.ErrPath
		}
		target := path.Join(path.Dir(name), f.Resource)
		switch strings.ToLower(path.Ext(target)) {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".tif", ".tiff":
		default:
			return nil, vault.ErrPath
		}
		src, err := c.source(target)
		if err != nil {
			return nil, err
		}
		return parser.FigureImage(ctx, target, src, parser.Figure{Page: 1})
	}
	return parser.FigureImage(ctx, name, data, f)
}

// 候选图只接受本机解析得到的资源名。模型提供的坐标始终作用于当前原页。
func (c *Core) prepareFigures(ctx context.Context, a args) (any, error) {
	if c.figurePath != a.Path || c.figuresPrepared || c.previewDoc.Hash != a.Revision || a.Revision == "" {
		return nil, vault.ErrConflict
	}
	data, err := c.source(a.Path)
	if err != nil || vault.Hash(data) != a.Revision {
		return nil, vault.ErrConflict
	}
	if a.Figure != "" {
		if len(a.Pages)+len(a.PageRefs) != 0 {
			return nil, parser.ErrFormat
		}
		for _, p := range c.previewDoc.Pages {
			for _, f := range p.Figures {
				if f.ID == a.Figure && f.Asset != "" {
					c.figuresPrepared = true
					return result{"figures": []parser.Figure{f}, "revision": a.Revision}, nil
				}
			}
		}
		return nil, vault.ErrConflict
	}
	if err = c.resolvePages(ctx, &a); err != nil {
		return nil, err
	}
	doc := c.previewDoc
	doc.Pages = append([]parser.Page(nil), doc.Pages...)
	if !a.NativeOnly && len(a.Pages) == 0 {
		local, e := parser.Parse(ctx, a.Path, data, parser.Options{Mode: "local"})
		if (e == nil || errors.Is(e, parser.ErrReview)) && len(local.Pages) == len(doc.Pages) {
			for i, p := range local.Pages {
				if doc.Pages[i].Review && !p.Review && p.Number == doc.Pages[i].Number {
					p.Figures = doc.Pages[i].Figures
					doc.Pages[i] = p
				}
			}
		}
	}
	seenPages := map[int]bool{}
	for _, v := range a.Pages {
		if v.Page < 1 || v.Page > len(doc.Pages) || seenPages[v.Page] || doc.Pages[v.Page-1].Number != v.Page {
			return nil, parser.ErrFormat
		}
		seenPages[v.Page] = true
		p := &doc.Pages[v.Page-1]
		if p.Review || p.Text == "" {
			next := parser.Page{Number: p.Number, Geometry: p.Geometry, Text: v.Text, Review: v.Review, Source: "vision", Figures: p.Figures}
			if !p.Review {
				parser.ReconcileVision(*p, &next)
			}
			*p = next
			if p.Review {
				p.Text = ""
			}
		}
		p.FigureIssue = v.FigureIssue
		p.FigureScan = !v.Review && v.FigureIssue == ""
		if len(v.Figures) > 0 {
			candidates := []parser.Figure{}
			for _, f := range v.Figures {
				if f.Kind == "original" {
					f.Kind = "other"
				}
				if f.Status != "review" {
					f.Status = "pending"
				}
				if !parser.ValidFigureBox(f.Box) || len(f.Caption) > 2048 {
					continue
				}
				candidates = append(candidates, parser.Figure{Box: f.Box, Crop: parser.ExpandFigureBox(f.Box), Caption: f.Caption, Kind: f.Kind, Offset: f.Offset, Status: f.Status})
			}
			if a.Supplement && len(p.Figures) > 0 && p.Figures[0].ID != "" {
				// 旧图的编号也用于已生成的聊天引用，仅追加新发现的独立插图。
				for _, f := range candidates {
					if !slices.ContainsFunc(p.Figures, func(old parser.Figure) bool { return parser.SameArea(old.Box, f.Box) }) {
						p.Figures = append(p.Figures, f)
					}
				}
			} else {
				p.Figures = parser.MergeFigureParts(candidates, p.Figures)
			}
		}
	}
	rows := []parser.Figure{}
	prev := ""
	seen := map[string]int{}
	for i := range doc.Pages {
		p := &doc.Pages[i]
		list := []parser.Figure{}
		for _, f := range p.Figures {
			if err = ctx.Err(); err != nil {
				return nil, err
			}
			f.Page = p.Number
			f.ID = fmt.Sprintf("p%d-f%d", p.Number, len(list)+1)
			f.Context = parser.FigureContext(*p, prev, &f)
			if f.Asset == "" || !c.hasMedia(f.Asset) {
				img, e := c.extractFigure(ctx, a.Path, data, f)
				if e != nil {
					f.Status = "failed"
					f.Asset = ""
					f.Issue = "图片提取失败，请核对原件和原页"
				} else {
					f.Asset, err = c.store.PutMedia(img)
					if err != nil {
						return nil, err
					}
				}
			}
			if f.Asset != "" && len(f.Box) == 4 && f.Caption == "" && (f.Box[3] < .12 || f.Box[1] > .88) {
				if seen[f.Asset] > 0 {
					continue
				}
				seen[f.Asset]++
			}
			if f.Status == "" {
				f.Status = "pending"
			}
			list = append(list, f)
			rows = append(rows, f)
		}
		p.Figures = list
		prev = ""
		if !p.Review {
			prev = p.Text
		}
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	c.previewDoc = doc
	c.figuresPrepared = true
	return result{"figures": rows, "revision": doc.Hash}, nil
}
func (c *Core) hasMedia(id string) bool { _, err := c.store.Media(id); return err == nil }
func (c *Core) figures(ctx context.Context, a args) (any, error) {
	if a.Mode == "prepare" {
		return c.prepareFigures(ctx, a)
	}
	if (a.Mode == "image" || a.Mode == "pending") && a.Figure == "" {
		return nil, parser.ErrFormat
	}
	var doc parser.Artifact
	if a.Mode == "pending" {
		doc = c.previewDoc
		if !c.figuresPrepared || a.Path != c.figurePath || doc.Hash == "" || doc.Hash != a.Revision {
			return nil, vault.ErrConflict
		}
	} else {
		var err error
		doc, err = c.cachedFigures(a)
		if err != nil {
			return nil, err
		}
	}
	list := []parser.Figure{}
	for _, p := range doc.Pages {
		for index, f := range p.Figures {
			if a.Page > 0 && p.Number != a.Page {
				continue
			}
			if a.Figure != "" && f.ID == a.Figure {
				r := result{"figure": f, "revision": doc.Hash, "path": a.Path}
				if a.Mode == "image" || a.Mode == "pending" {
					img, e := c.store.Media(f.Asset)
					if e != nil {
						return nil, e
					}
					r["image"] = img
				}
				return r, nil
			}
			if a.Figure == "" {
				f.Page = p.Number
				if f.ID == "" {
					f.ID = fmt.Sprintf("detected-p%d-f%d", p.Number, index+1)
					f.Asset = ""
				}
				if f.Asset == "" && f.Status != "failed" && f.Status != "review" {
					f.Status = "detected"
				} else if f.Status == "" {
					f.Status = "pending"
				}
				list = append(list, f)
			}
		}
	}
	if a.Figure != "" {
		return nil, parser.ErrFormat
	}
	return result{"figures": list, "revision": doc.Hash}, nil
}
func (c *Core) finishFigures(ctx context.Context, a args, rev string) (parser.Artifact, error) {
	doc := c.previewDoc
	if !c.figuresPrepared || a.Path != c.figurePath || doc.Hash != rev || a.Revision != rev {
		return parser.Artifact{}, vault.ErrConflict
	}
	updates := map[string]parser.FigureDescription{}
	for _, d := range a.Descriptions {
		if _, ok := updates[d.ID]; ok || len(d.Description) > 8192 || len(d.Issue) > 2048 {
			return doc, parser.ErrFormat
		}
		updates[d.ID] = d
	}
	for i := range doc.Pages {
		p := &doc.Pages[i]
		for j := range p.Figures {
			f := &p.Figures[j]
			d, ok := updates[f.ID]
			if !ok {
				continue
			}
			if f.Asset == "" || f.Asset != d.Asset {
				return doc, vault.ErrConflict
			}
			switch d.Status {
			case "ready", "review", "failed":
			default:
				return doc, parser.ErrFormat
			}
			if d.Status == "ready" && strings.TrimSpace(d.Description) == "" {
				return doc, parser.ErrFormat
			}
			delete(updates, f.ID)
			if d.Status != "ready" && f.Status == "ready" {
				continue
			}
			f.Status, f.Description, f.Model, f.Manual = d.Status, d.Description, d.Model, false
			f.Issue = d.Issue
			if f.Kind == "original" && d.Status == "ready" {
				p.Review = false
				p.Text = d.Text
				p.Source = "vision"
			}
		}
	}
	if len(updates) > 0 {
		return doc, parser.ErrFormat
	}
	c.figuresPrepared = false
	return doc.Finalize(ctx)
}
