package harness

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var imageReference = regexp.MustCompile(`!\[[^\]]*\]\((?:attachment:|wekbgo://)[^)]*\)`)

var ErrSearchInit = errors.New("检索初始化失败")

type Core struct {
	store      *vault.Store
	index      *search.Index
	previewDoc parser.Artifact
	probes     map[string]any
	upload     *vault.Upload
	uploadID   string
}

func Open(root string) (*Core, error) {
	s, e := vault.Open(root)
	if e != nil {
		return nil, e
	}
	ok := false
	defer func() {
		if !ok {
			s.Close()
		}
	}()
	if e = s.MkdirAll(".wekbgo", 0700); e != nil {
		return nil, e
	}
	for _, p := range []string{".wekbgo", ".wekbgo/index.sqlite", ".wekbgo/index.sqlite-wal", ".wekbgo/index.sqlite-shm"} {
		info, err := s.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, vault.ErrPath
		}
	}
	idx, e := search.Open(filepath.Join(root, ".wekbgo", "index.sqlite"))
	if e != nil {
		return nil, errors.Join(ErrSearchInit, e)
	}
	ok = true
	return &Core{store: s, index: idx}, nil
}
func (c *Core) Close() {
	c.previewDoc = parser.Artifact{}
	c.upload.Close()
	parser.CloseReader()
	c.index.Close()
	c.store.Close()
}
func (c *Core) status(ctx context.Context) any {
	v, e := c.index.Inspect(ctx)
	if e != nil {
		return result{"error": "索引检查失败"}
	}
	return v
}
func (c *Core) source(p string) ([]byte, error) {
	if !supported(p) {
		return nil, parser.ErrFormat
	}
	return c.store.Load(p, parser.MaxFileSize)
}
func (c *Core) document(ctx context.Context, p string) (parser.Artifact, error) {
	b, e := c.source(p)
	if e != nil {
		return parser.Artifact{}, e
	}
	return c.parse(ctx, args{Path: p}, b, false)
}
func (c *Core) parse(ctx context.Context, a args, b []byte, explicit bool) (parser.Artifact, error) {
	doc, e := c.parseOriginal(ctx, a, b, explicit)
	if e != nil || doc.OmitImages || doc.OmitTables {
		return doc, e
	}
	if !markdown(a.Path) {
		doc.OmitImages = os.Getenv("WEKBGO_KEEP_IMAGES") == "false"
		doc.OmitTables = os.Getenv("WEKBGO_KEEP_TABLES") == "false"
		if doc.OmitImages || doc.OmitTables {
			for i := range doc.Pages {
				p := &doc.Pages[i]
				if doc.OmitImages {
					p.Images = nil
					p.Attachments = nil
					p.Text = imageReference.ReplaceAllString(p.Text, "[图片]")
					for _, table := range p.Tables {
						for _, row := range table {
							for col, cell := range row {
								row[col] = imageReference.ReplaceAllString(cell, "[图片]")
							}
						}
					}
					p.Blocks = nil
				}
				if doc.OmitTables {
					p.Tables = nil
					p.Headers = nil
					p.HeaderRows = 0
					p.Inherited = nil
					p.Merged = nil
					p.Cells = nil
					p.RowLines = nil
				}
			}
			doc, e = doc.Finalize(ctx)
			if e != nil {
				return doc, e
			}
		}
	}

	return doc, nil
}
func (c *Core) parseOriginal(ctx context.Context, a args, b []byte, explicit bool) (parser.Artifact, error) {
	rev := vault.Hash(b)
	var doc parser.Artifact
	if a.Revision != "" && a.Revision != rev {
		return doc, vault.ErrConflict
	}
	if !explicit && !markdown(a.Path) {
		if data, e := c.store.Cache(a.Path); e == nil && json.Unmarshal(data, &doc) == nil && doc.Hash == rev && doc.Version == 1 && doc.Text != "" && doc.OmitImages == (os.Getenv("WEKBGO_KEEP_IMAGES") == "false") && doc.OmitTables == (os.Getenv("WEKBGO_KEEP_TABLES") == "false") {
			return doc, nil
		}
	}
	o := parser.Options{Mode: "local"}
	if explicit && len(a.Pages) == 0 {
		o = parser.FromEnv()
	}
	if o.Mode == "mineru" && o.MinerUMode == "compatible" {
		if e := c.resolveLayout(&o); e != nil {
			return doc, e
		}
		ctx = parser.WithLayout(ctx, a.Layouts)
		if o.LayoutMode == "vision" {
			if a.LayoutCalls < 0 {
				return doc, parser.ErrFormat
			}
			if a.LayoutCalls >= o.MaxRequests {
				return doc, parser.BudgetError{}
			}
			o.MaxRequests -= a.LayoutCalls
		}
	}
	doc, e := parser.Parse(ctx, a.Path, b, o)
	if len(a.Pages) == 0 {
		return doc, e
	}
	if e != nil && !errors.Is(e, parser.ErrReview) {
		return doc, e
	}
	if a.Revision != rev || len(a.Pages) > len(doc.Pages) {
		return doc, vault.ErrConflict
	}
	seen := map[int]bool{}
	for _, incoming := range a.Pages {
		n := incoming.Page
		if n < 1 || n > len(doc.Pages) || seen[n] || doc.Pages[n-1].Number != n {
			return doc, parser.ErrFormat
		}
		seen[n] = true
		p := &doc.Pages[n-1]
		original := *p
		if len(incoming.Tiles) > 0 {
			data, err := parser.Render(ctx, a.Path, b, n)
			if err != nil {
				return doc, err
			}
			merged, err := parser.MergeTiles(ctx, data, original, incoming.Edge, incoming.Tiles)
			if err != nil {
				return doc, err
			}
			merged.Geometry = original.Geometry
			*p = merged
		} else {
			*p = parser.Page{Number: n, Geometry: original.Geometry, Text: incoming.Text, Review: incoming.Review || strings.TrimSpace(incoming.Text) == ""}
		}
		parser.ReconcileVision(original, p)
		if p.Review {
			// 冲突转录不进入解析缓存，原件仍可按修订和页号复核。
			p.Text, p.Regions = "", nil
		}
	}
	doc.Engine = "dsh-vlm"
	doc.Review = nil
	return doc.Finalize(ctx)
}
func (c *Core) preview(ctx context.Context, a args) (any, error) {
	b, e := c.source(a.Path)
	if e != nil {
		return nil, e
	}
	rev := vault.Hash(b)
	if a.Revision != "" && a.Revision != rev {
		return nil, vault.ErrConflict
	}
	if c.previewDoc.Hash != rev {
		doc, err := parser.Parse(ctx, a.Path, b, parser.Options{Mode: "local"})
		if err != nil && !errors.Is(err, parser.ErrReview) {
			return nil, err
		}
		c.previewDoc = doc
	}
	doc := c.previewDoc
	page := max(a.Page, 1)
	if page > len(doc.Pages) {
		return nil, parser.ErrFormat
	}
	pg := doc.Pages[page-1]
	r := result{"page": page, "pages": len(doc.Pages), "revision": rev, "complex": pg.Complex || pg.Review, "blank": pg.Blank}
	if a.Mode != "original" && (pg.Blank || !pg.Complex && !pg.Review && !parser.FromEnv().AllPages) {
		return r, nil
	}
	img, e := parser.Render(ctx, a.Path, b, page)
	if e != nil {
		return nil, e
	}
	if a.Mode == "tiles" {
		r["table"] = len(pg.Tables) == 1 && len(pg.Regions) == 0
		r["chart"] = parser.ChartCandidate(pg)
		img, e = parser.MarkTableImages(img, pg)
		if errors.Is(e, parser.ErrReview) {
			r["review"] = true
			return r, nil
		}
		if e != nil {
			return nil, e
		}
		tiles, err := parser.PreviewTiles(ctx, img, pg, a.Edge)
		if err != nil {
			return nil, err
		}
		if len(tiles) > 1 {
			r["tiles"] = tiles
			return r, nil
		}
	}
	if a.Mode == "original" && pg.Review && len(pg.Suspects) > 0 {
		r["suspects"] = pg.Suspects
	}
	r["image"] = img
	return r, nil
}
func (c *Core) prepare(ctx context.Context, a args, b []byte, explicit bool) (search.Document, parser.Artifact, error) {
	doc, e := c.parse(ctx, a, b, explicit)
	if e != nil {
		return search.Document{}, doc, e
	}
	d := search.Document{Path: a.Path, Revision: vault.Hash(b), Title: strings.TrimSuffix(path.Base(a.Path), path.Ext(a.Path))}
	if markdown(a.Path) {
		m := vault.Metadata(a.Path, b)
		d.Title = m.Title
		d.Tags = m.Tags
	}
	for _, p := range doc.Pages {
		if p.Review || strings.TrimSpace(p.Text) == "" {
			continue
		}
		page := search.Page{Page: p.Number, Text: p.Text, Sheet: p.Sheet, OmitTables: doc.OmitTables, Tables: p.Tables, Headers: p.Headers, HeaderRows: p.HeaderRows, Inherited: p.Inherited}
		if !doc.OmitTables && len(p.Layouts) == len(p.Tables) {
			for _, layout := range p.Layouts {
				page.Geometry = append(page.Geometry, search.TableGeometry{Box: layout.Box, Cells: layout.Cells})
			}
		}
		if p.Continuation != nil && !doc.OmitTables {
			for _, part := range p.Continuation.Parts {
				page.Continuation = append(page.Continuation, search.CellPart(part))
			}
		}
		for _, region := range p.Regions {
			if region.Margin {
				continue
			}
			page.Regions = append(page.Regions, search.Region{Kind: "ocr", Text: region.Text, Box: region.Box})
		}
		d.Pages = append(d.Pages, page)
	}
	if len(d.Pages) == 0 {
		return d, doc, parser.ErrReview
	}
	if !markdown(a.Path) {
		latest, e := c.source(a.Path)
		if e != nil || vault.Hash(latest) != d.Revision {
			return d, doc, vault.ErrConflict
		}
		raw, e := json.Marshal(doc)
		if e != nil {
			return d, doc, e
		}
		if e = c.store.PutCache(a.Path, raw); e != nil {
			return d, doc, e
		}
	}
	return d, doc, ctx.Err()
}
func (c *Core) ingest(ctx context.Context, a args) (any, error) {
	b, e := c.source(a.Path)
	if e != nil {
		return nil, e
	}
	d, art, e := c.prepare(ctx, a, b, true)
	if errors.Is(e, parser.ErrReview) && len(art.Review) > 0 {
		return result{"path": a.Path, "revision": vault.Hash(b), "pages": len(art.Pages), "review": art.Review, "engine": art.Engine, "indexed": false}, nil
	}
	if e != nil {
		return nil, e
	}
	if e = c.index.Upsert(ctx, d); e != nil {
		return nil, e
	}
	return result{"path": a.Path, "revision": d.Revision, "pages": len(art.Pages), "review": art.Review, "engine": art.Engine, "indexed": true}, nil
}

type syncReport struct {
	Indexed int              `json:"indexed"`
	Removed int              `json:"removed"`
	Skipped []string         `json:"skipped,omitempty"`
	Review  map[string][]int `json:"review,omitempty"`
}

func (c *Core) rebuild(ctx context.Context, rollback bool) (syncReport, error) {
	var report syncReport
	snapshot := func(ctx context.Context) ([]search.Document, error) {
		var batch []search.Document
		var err error
		report, err = c.scan(ctx, &batch)
		return batch, err
	}
	if rollback {
		docs, err := snapshot(ctx)
		if err != nil {
			return report, err
		}
		return report, c.index.Rollback(ctx, docs)
	}
	err := c.index.RebuildFrom(ctx, snapshot)
	return report, err
}
func (c *Core) scan(ctx context.Context, batch *[]search.Document) (syncReport, error) {
	var r syncReport
	var versions map[string]string
	if batch == nil {
		var err error
		versions, err = c.index.Versions(ctx)
		if err != nil {
			return r, err
		}
	}
	e := c.store.Walk(func(p string, info fs.FileInfo) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !supported(p) {
			return nil
		}
		b, e := c.source(p)
		if e == nil && batch == nil && versions[p] == vault.Hash(b) {
			delete(versions, p)
			return nil
		}
		var d search.Document
		var art parser.Artifact
		if e == nil {
			d, art, e = c.prepare(ctx, args{Path: p}, b, false)
		}
		if len(art.Review) > 0 {
			if r.Review == nil {
				r.Review = map[string][]int{}
			}
			r.Review[p] = art.Review
		}
		if e != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.Skipped = append(r.Skipped, p)
			return nil
		}
		delete(versions, p)
		if batch != nil {
			*batch = append(*batch, d)
		} else if e = c.index.Upsert(ctx, d); e != nil {
			return e
		}
		r.Indexed++
		return nil
	})
	if e != nil {
		return r, e
	}
	if batch != nil {
		if len(r.Skipped) > 0 {
			return r, errors.New("存在无法解析的文档，已保留旧索引。请先检查原件或解析组件")
		}
		return r, nil
	}
	for p := range versions {
		if e = c.index.Remove(ctx, p); e != nil {
			return r, e
		}
		r.Removed++
	}
	return r, nil
}
func (c *Core) query(ctx context.Context, a args) (any, error) {
	if strings.TrimSpace(a.Query) == "" {
		return nil, errors.New("请输入检索内容")
	}
	if a.Mode != "" && a.Mode != "keyword" && a.Mode != "hybrid" {
		return nil, errors.New("未知检索方式")
	}
	keyword := a.Mode == "keyword"
	var r syncReport
	var e error
	if !keyword {
		r, e = c.scan(ctx, nil)
		if e != nil {
			return nil, e
		}
	}
	res, e := c.index.Search(ctx, search.Query{Query: a.Query, KeywordsOnly: keyword, Extensions: a.Extensions, Limit: a.Limit, Folder: a.Folder, Tag: a.Tag})
	if e != nil {
		return nil, e
	}
	out := result{"mode": res.Mode, "warning": res.Warning}
	if keyword {
		// 关键词模式不刷新索引，逐一剔除已删除或被修改的资料。
		valid := res.Results[:0]
		for _, h := range res.Results {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if b, err := c.source(h.Path); err == nil && vault.Hash(b) == h.Revision {
				valid = append(valid, h)
			}
		}
		res.Results = valid
		state, err := c.index.Inspect(ctx)
		if err != nil {
			return nil, err
		}
		for _, key := range []string{"missing", "pending", "rebuild"} {
			out[key] = state[key]
		}
	} else {
		out["sync"] = r
	}
	out["results"] = res.Results
	return out, nil
}
