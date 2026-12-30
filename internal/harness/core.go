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
	"time"
)

var imageReference = regexp.MustCompile(`!\[[^\]]*\]\((?:attachment:|wekbgo://)[^)]*\)`)

var ErrSearchInit = errors.New("检索初始化失败")

type Core struct {
	figurePath                       string
	figuresPrepared                  bool
	previewNative, previewTranscript bool
	store                            *vault.Store
	catalog                          map[string]fileMetadata
	index                            *search.Index
	previewDoc                       parser.Artifact
	probes                           map[string]any
	upload                           *vault.Upload
	uploadID                         string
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
	if strings.EqualFold(path.Ext(p), ".pdf") {
		var cached parser.Artifact
		if data, err := c.store.Cache(p); err == nil && json.Unmarshal(data, &cached) == nil && cached.Hash == vault.Hash(b) && cached.Version == 1 && retained(cached) {
			return cached, nil
		}
		return parser.Artifact{}, parser.ErrReview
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
					p.Figures = nil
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
func retained(doc parser.Artifact) bool {
	return doc.OmitImages == (os.Getenv("WEKBGO_KEEP_IMAGES") == "false") && doc.OmitTables == (os.Getenv("WEKBGO_KEEP_TABLES") == "false")
}
func (c *Core) parseOriginal(ctx context.Context, a args, b []byte, explicit bool) (parser.Artifact, error) {
	rev := vault.Hash(b)
	var doc parser.Artifact
	if a.Revision != "" && a.Revision != rev {
		return doc, vault.ErrConflict
	}
	if a.Correction != nil {
		return c.applyReview(ctx, a, rev)
	}
	if a.Images {
		return c.finishFigures(ctx, a, rev)
	}
	if !explicit {
		if data, e := c.store.Cache(a.Path); e == nil && json.Unmarshal(data, &doc) == nil && doc.Hash == rev && doc.Version == 1 && (doc.Text != "" || len(doc.Review) > 0 || doc.HasDescriptions()) && retained(doc) {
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
	}
	o.Transcript = a.Transcript
	o.NativeOnly = a.NativeOnly || os.Getenv("WEKBGO_NATIVE_ONLY") == "true"
	if explicit && !o.NativeOnly && strings.EqualFold(path.Ext(a.Path), ".pdf") && len(a.Pages) == 0 && (o.Mode == "local" || o.Mode == "auto" || o.Mode == "") {
		return c.parsePDF(ctx, a, b, o, rev)
	}
	var e error
	if a.NativeOnly && c.previewNative && c.previewTranscript == a.Transcript && c.previewDoc.Hash == rev {
		doc = c.previewDoc
		doc.Pages = append([]parser.Page(nil), doc.Pages...)
		if doc.Text == "" {
			e = parser.ErrReview
		}
	} else {
		doc, e = parser.Parse(ctx, a.Path, b, o)
	}
	if len(a.Pages) == 0 {
		return doc, e
	}
	if e != nil && !errors.Is(e, parser.ErrReview) {
		return doc, e
	}
	if a.Revision != rev || len(a.Pages) > len(doc.Pages) {
		return doc, vault.ErrConflict
	}
	var prior parser.Artifact
	if a.Transcript || a.Page > 0 {
		if raw, err := c.store.Cache(a.Path); err == nil && json.Unmarshal(raw, &prior) == nil && prior.Version == 1 && prior.Hash == rev && retained(prior) && len(prior.Pages) == len(doc.Pages) {
			// 重新转录失败时，同版本已经可用的内容保留。
		} else {
			prior = parser.Artifact{}
		}
	}
	if a.Page > 0 {
		if len(a.Pages) != 1 || a.Pages[0].Page != a.Page || a.Page > len(doc.Pages) {
			return doc, parser.ErrFormat
		}
		var last parser.Artifact
		raw, err := c.store.Cache(a.Path)
		if err != nil || json.Unmarshal(raw, &last) != nil || last.Hash != rev || last.Version != 1 || !retained(last) || len(last.Pages) != len(doc.Pages) {
			return doc, parser.ErrCheckpoint
		}
		for i, p := range last.Pages {
			if p.Number != i+1 {
				return doc, parser.ErrCheckpoint
			}
			if p.Number != a.Page {
				doc.Pages[i] = p
			}
		}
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
		if a.Transcript {
			// 纯文字模式不要求单元格和图片标记，但仍检查可靠文字层的数值。
			if !original.Review && strings.TrimSpace(original.Text) != "" {
				reference := parser.Page{Text: original.Text, Regions: []parser.Region{{Text: original.Text}}}
				p.Review = p.Review || parser.ConflictingNumbers(reference, p.Text)
			}
			p.Source = "transcript"
		} else {
			parser.ReconcileVision(original, p)
			p.Source = "vision"
		}
		if len(prior.Pages) >= n {
			p.Figures = prior.Pages[n-1].Figures
			p.FigureScan, p.FigureIssue = prior.Pages[n-1].FigureScan, prior.Pages[n-1].FigureIssue
		}
		if p.Review {
			// 冲突转录不进入解析缓存，原件仍可按修订和页号复核。
			if a.Transcript && len(prior.Pages) >= n {
				old := prior.Pages[n-1]
				if old.Number == n && !old.Review && strings.TrimSpace(old.Text) != "" {
					*p = old
					p.Issue = "全文转录未通过校验，保留原有索引内容"
					continue
				}
			}
			p.Text, p.Regions = "", nil
			if incoming.Review {
				p.Issue = "AI 转录不确定，此页未索引"
			} else {
				p.Issue = "AI 转录与原页校验不一致，此页未索引"
			}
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
	if a.Mode == "original" && strings.EqualFold(path.Ext(a.Path), ".pdf") {
		page := max(1, a.Page)
		count, _, err := parser.PDFInfo(ctx, b)
		if err != nil {
			return nil, err
		}
		if page > count {
			return nil, parser.ErrFormat
		}
		image, err := parser.Render(ctx, a.Path, b, page)
		if err != nil {
			return nil, err
		}
		r := result{"image": image, "page": page, "pages": count, "revision": rev}
		var cached parser.Artifact
		if raw, e := c.store.Cache(a.Path); e == nil && json.Unmarshal(raw, &cached) == nil && cached.Hash == rev && cached.Version == 1 && retained(cached) && len(cached.Pages) == count {
			pg := cached.Pages[page-1]
			r["suspects"] = pg.Suspects
			r["source"], r["issue"] = pg.Source, pg.Issue
			r["text"] = pg.Text
			r["review"] = pg.Review
			r["blank"] = pg.Blank
		}
		return r, nil
	}
	if c.previewDoc.Hash != rev || c.previewNative != a.NativeOnly || c.previewTranscript != a.Transcript {
		doc, err := parser.Parse(ctx, a.Path, b, parser.Options{Mode: "local", NativeOnly: a.NativeOnly, Transcript: a.Transcript})
		if err != nil && !errors.Is(err, parser.ErrReview) {
			return nil, err
		}
		c.figurePath = ""
		c.previewDoc = doc
		c.previewNative = a.NativeOnly
		c.previewTranscript = a.Transcript
	}
	doc := c.previewDoc
	page := max(a.Page, 1)
	if page > len(doc.Pages) {
		return nil, parser.ErrFormat
	}
	pg := doc.Pages[page-1]
	r := result{"page": page, "pages": len(doc.Pages), "revision": rev, "complex": pg.Complex || pg.Review, "blank": pg.Blank}
	if a.Mode != "original" && (pg.Blank || !pg.Complex && !pg.Review && !parser.FromEnv().AllPages && !a.Confirm) {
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
	if e != nil && !(errors.Is(e, parser.ErrReview) && (a.Images || len(doc.Review) > 0)) {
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
			if len(p.Figures) == 0 {
				continue
			}
			p = parser.Page{Number: p.Number, Figures: p.Figures, Sheet: p.Sheet}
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
			if region.Margin || len(region.Characters) > 0 && strings.Contains(p.Text, strings.TrimSpace(region.Text)) {
				continue
			}
			page.Regions = append(page.Regions, search.Region{Kind: "ocr", Text: region.Text, Box: region.Box})
		}
		for _, f := range p.Figures {
			if f.Status != "ready" || f.Description == "" || f.Asset == "" {
				continue
			}
			page.Regions = append(page.Regions, search.Region{Kind: "caption", Text: strings.TrimSpace(f.Caption + "\n" + f.Description), Attachment: f.ID, Box: f.Box, Offset: f.Offset, Caption: f.Caption, Context: f.Context, Manual: f.Manual})
		}
		if strings.TrimSpace(p.Text) != "" || len(page.Regions) > 0 {
			d.Pages = append(d.Pages, page)
		}
	}
	if !markdown(a.Path) || a.Images || doc.HasDescriptions() {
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
	if len(d.Pages) == 0 {
		return d, doc, parser.ErrReview
	}
	return d, doc, nil
}
func (c *Core) ingest(ctx context.Context, a args) (any, error) {
	started := time.Now()
	b, e := c.source(a.Path)
	if e != nil {
		return nil, e
	}
	read := time.Now()
	var previous []byte
	if !markdown(a.Path) || a.Images {
		previous, e = c.store.Cache(a.Path)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return nil, e
		}
	}
	rollback := func(err error) error {
		if markdown(a.Path) && !a.Images {
			return err
		}
		if restore := c.store.RollbackCache(a.Path, previous); restore != nil && !errors.Is(restore, os.ErrNotExist) {
			return errors.Join(err, errors.New("恢复解析缓存失败，请重新导入"))
		}
		return err
	}
	d, art, e := c.prepare(ctx, a, b, true)
	parsed := time.Now()
	summary := func(indexed int) result {
		r := pageSummary(art, vault.Hash(b), indexed)
		for _, p := range art.Pages {
			if p.FigureIssue != "" {
				if r["figureReview"] == nil {
					r["figureReview"] = map[int]string{}
				}
				r["figureReview"].(map[int]string)[p.Number] = p.FigureIssue
			}
			for _, f := range p.Figures {
				if r["figures"] == nil {
					r["figures"] = 0
					r["figureIssues"] = 0
				}
				r["figures"] = r["figures"].(int) + 1
				if f.Status != "ready" {
					r["figureIssues"] = r["figureIssues"].(int) + 1
				}
			}
		}
		r["timing"] = map[string]int64{"read": read.Sub(started).Milliseconds(), "parse": parsed.Sub(read).Milliseconds(), "index": time.Since(parsed).Milliseconds()}
		r["path"] = a.Path
		return r
	}
	if errors.Is(e, parser.ErrReview) && (len(art.Review) > 0 || a.Images) {
		// 同版原件重新解析全部失败时，缓存与索引必须一起保留。
		var prior parser.Artifact
		if len(previous) > 0 && json.Unmarshal(previous, &prior) == nil && prior.Hash == vault.Hash(b) && prior.Version == 1 && retained(prior) && (strings.TrimSpace(prior.Text) != "" || prior.HasDescriptions()) {
			return nil, rollback(errors.New("本地文档未获得可检索内容，已保留上次解析结果"))
		}
		if err := c.index.Remove(ctx, a.Path); err != nil {
			return nil, rollback(err)
		}
		return summary(0), nil
	}
	if e != nil {
		return nil, e
	}
	if e = c.index.Upsert(ctx, d); e != nil {
		return nil, rollback(e)
	}
	return summary(len(d.Pages)), nil
}

type syncReport struct {
	Indexed   int               `json:"indexed"`
	Removed   int               `json:"removed"`
	Skipped   []string          `json:"skipped,omitempty"`
	Review    map[string][]int  `json:"review,omitempty"`
	Revisions map[string]string `json:"revisions,omitempty"`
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
				r.Revisions = map[string]string{}
			}
			r.Review[p] = art.Review
			r.Revisions[p] = vault.Hash(b)
		}
		if errors.Is(e, parser.ErrReview) && len(art.Review) > 0 {
			if batch != nil {
				return errors.New("存在无法解析的文档，已保留旧索引。请先检查原件或解析组件")
			}
			delete(versions, p)
			r.Skipped = append(r.Skipped, p)
			return nil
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
	res, e := c.index.Search(ctx, search.Query{Query: a.Query, KeywordsOnly: keyword, Extensions: a.Extensions, Limit: a.Limit, Folder: a.Folder, Tag: a.Tag})
	if e != nil {
		return nil, e
	}
	out := result{"mode": res.Mode, "warning": res.Warning}
	// 两种查询均仅读已提交索引，同一路径在一次查询中只校验一次。
	valid := res.Results[:0]
	revisions := map[string]string{}
	for _, hit := range res.Results {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := revisions[hit.Path]; !ok {
			revisions[hit.Path], _ = c.store.Revision(hit.Path)
		}
		if hit.Revision != "" && revisions[hit.Path] == hit.Revision {
			valid = append(valid, hit)
		}
	}
	res.Results = valid
	if keyword {
		state, err := c.index.QueryStatus(ctx)
		if err != nil {
			return nil, err
		}
		for key, value := range state {
			out[key] = value
		}
	}
	out["results"] = res.Results
	return out, nil
}

func localIndex() bool {
	switch os.Getenv("WEKBGO_EMBEDDING_PROVIDER") {
	case "", "local", "bge":
		return true
	}
	return false
}
func (c *Core) refreshOne(ctx context.Context, p string) error {
	if !localIndex() {
		return ErrSearchInit
	}
	b, e := c.source(p)
	if e != nil {
		return e
	}
	d, _, e := c.prepare(ctx, args{Path: p}, b, false)
	if e != nil {
		return e
	}
	return c.index.Upsert(ctx, d)
}
