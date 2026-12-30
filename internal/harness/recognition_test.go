package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/search"
	"github.com/somnifex/wekbgo/internal/harness/vault"
)

func TestRecognitionRetryAndRollback(t *testing.T) {
	root := t.TempDir()
	c, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	data := []byte("synthetic PDF source")
	rev := vault.Hash(data)
	name := "manual.pdf"
	if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
		t.Fatal(err)
	}
	c.previewNative = true
	c.previewDoc = parser.Artifact{Version: 1, Hash: rev, Engine: "local", Pages: []parser.Page{{Number: 1, Review: true}, {Number: 2, Review: true}}}
	a := args{Path: name, Revision: rev, NativeOnly: true, Pages: []visualPage{{Page: 1, Text: "保留第一页"}, {Page: 2, Review: true}}}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.Page = 2
	a.Pages = []visualPage{{Page: 2, Text: "补录第二页"}}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	d, err := c.document(ctx, name)
	if err != nil || len(d.Pages) != 2 || d.Pages[0].Text != "保留第一页" || d.Pages[1].Text != "补录第二页" || len(d.Review) > 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if !c.previewDoc.Pages[0].Review {
		t.Fatal("预检被改写")
	}
	a.Page = 1
	if _, err = c.ingest(ctx, a); !errors.Is(err, parser.ErrFormat) {
		t.Fatalf("页号错配 %v", err)
	}
	a.Page = 2
	previous, err := c.store.Cache(name)
	if err != nil {
		t.Fatal(err)
	}
	c.index.Close()
	a.Pages[0].Text = "不应保留的改动"
	if _, err = c.ingest(ctx, a); err == nil {
		t.Fatal("关闭索引后仍可写入")
	}
	after, err := c.store.Cache(name)
	if err != nil || !bytes.Equal(previous, after) {
		t.Fatalf("缓存恢复失败 %v", err)
	}
	if err = os.WriteFile(filepath.Join(root, name), []byte("new revision"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ingest(ctx, a); !errors.Is(err, vault.ErrConflict) {
		t.Fatalf("原件已变更 %v", err)
	}
}

func TestGalleryKeepsDetectedFiguresReadOnly(t *testing.T) {
	core := newCore(t)
	source := []byte("sample PDF")
	name := "gallery.pdf"
	if err := core.store.WriteFile(name, source, 0600); err != nil {
		t.Fatal(err)
	}
	asset, err := core.store.PutMedia([]byte("image"))
	if err != nil {
		t.Fatal(err)
	}
	doc := parser.Artifact{Hash: vault.Hash(source), Version: 1, Pages: []parser.Page{
		{Number: 1, Figures: []parser.Figure{{Box: []float64{0.1151, 0.0444, 0.2412, 0.1436}}, {Caption: "示例"}}},
		{Number: 2, Figures: []parser.Figure{{ID: "p2-f1", Asset: asset, Page: 2, Status: "ready"}, {ID: "p2-f2", Status: "failed", Issue: "图片提取失败"}}},
	}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err = core.store.PutCache(name, raw); err != nil {
		t.Fatal(err)
	}
	request := args{Path: name, Revision: doc.Hash, Mode: "list"}
	data, err := core.figures(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	rows := data.(result)["figures"].([]parser.Figure)
	if len(rows) != 4 || rows[0].ID == "" || rows[0].ID == rows[1].ID || rows[0].Page != 1 || rows[0].Status != "detected" || rows[0].Asset != "" || rows[1].Caption != "示例" || rows[2].ID != "p2-f1" || rows[3].Status != "failed" {
		t.Fatalf("图库记录不符 %+v", rows)
	}
	request.Mode = "image"
	for _, id := range []string{"", rows[0].ID, rows[1].ID} {
		request.Figure = id
		if _, err := core.figures(t.Context(), request); err == nil {
			t.Fatal("只读记录不能读取裁图", id)
		}
	}
	request.Figure = rows[2].ID
	image, err := core.figures(t.Context(), request)
	if err != nil || string(image.(result)["image"].([]byte)) != "image" {
		t.Fatal("已有裁图读取失败", err)
	}
	if after, err := core.store.Cache(name); err != nil || !bytes.Equal(raw, after) {
		t.Fatal("读取图库改写了缓存", err)
	}
}

func TestFigureFailureKeepsNativeText(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	data := []byte("synthetic PDF source")
	name, rev := "figure-review.pdf", vault.Hash(data)
	if err := c.store.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	c.figurePath = name
	c.previewDoc = parser.Artifact{Version: 1, Hash: rev, Engine: "local", Pages: []parser.Page{{Number: 1, Text: "原页可检索正文"}}}
	a := args{Path: name, Revision: rev, NativeOnly: true, Pages: []visualPage{{Page: 1, Text: "模型正文", FigureIssue: "图片坐标无效"}}}
	if _, err := c.prepareFigures(ctx, a); err != nil {
		t.Fatal(err)
	}
	if c.previewDoc.Pages[0].Review || c.previewDoc.Pages[0].Text != "原页可检索正文" || c.previewDoc.Pages[0].FigureScan {
		t.Fatal("图片问题影响原页正文", c.previewDoc.Pages[0])
	}
	got, err := c.ingest(ctx, args{Path: name, Revision: rev, Images: true})
	if err != nil {
		t.Fatal(err)
	}
	r := got.(result)
	if r["figureReview"].(map[int]string)[1] != "图片坐标无效" || r["indexedPages"] != 1 {
		t.Fatal(r)
	}
	doc, err := c.document(ctx, name)
	if err != nil || doc.Pages[0].FigureIssue != "图片坐标无效" {
		t.Fatal("图片诊断未持久化", err, doc)
	}
}

func TestManualReviewUpdatesOnlySelectedContent(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	b := []byte("original")
	name := "review.pdf"
	if err := c.store.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
	asset, err := c.store.PutMedia([]byte("crop"))
	if err != nil {
		t.Fatal(err)
	}
	a := args{Path: name, Revision: vault.Hash(b), Images: true}
	c.figurePath, c.figuresPrepared = name, true
	c.previewDoc = parser.Artifact{Version: 1, Engine: "local", Hash: a.Revision, Pages: []parser.Page{
		{Number: 1, Text: "retainedcontent"},
		{Number: 2, Review: true, Text: "wrong", Figures: []parser.Figure{{ID: "p2-f1", Page: 2, Asset: asset, Box: []float64{0, 0, 1, 1}, Status: "review", Description: "draft"}}},
	}}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	a.Correction = &reviewEdit{Page: 2, Previous: "wrong", Content: "correctedtext"}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ingest(ctx, a); !errors.Is(err, vault.ErrConflict) {
		t.Fatal("重复覆盖正文", err)
	}
	a.Correction = &reviewEdit{Page: 2, Figure: "p2-f1", Asset: asset, Previous: "draft", Content: "correctedfigure", Status: "review"}
	if _, err = c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, err = c.ingest(ctx, a); !errors.Is(err, vault.ErrConflict) {
		t.Fatal("重复覆盖校对结果", err)
	}
	for _, term := range []string{"retainedcontent", "correctedtext", "correctedfigure"} {
		hits, err := c.index.Search(ctx, search.Query{Query: term, KeywordsOnly: true, Limit: 5})
		if err != nil || len(hits.Results) == 0 {
			t.Fatal(term, err)
		}
		h := hits.Results[0]
		if term == "correctedfigure" && (!h.Manual || h.Generated || h.Attachment != "p2-f1" || h.Page != 2) {
			t.Fatal(h)
		}
	}
	doc, err := c.document(ctx, name)
	if err != nil || doc.Pages[1].Source != "manual" || len(doc.Review) != 0 || doc.Pages[1].Figures[0].Asset != asset {
		t.Fatal(doc, err)
	}
	if original, err := c.source(name); err != nil || !bytes.Equal(b, original) {
		t.Fatal("原件发生变化")
	}
}

func TestEmptyFigureRetryPreservesIndex(t *testing.T) {
	c := newCore(t)
	ctx := t.Context()
	data := []byte("synthetic source")
	name, rev := "stable.pdf", vault.Hash(data)
	if err := c.store.WriteFile(name, data, 0600); err != nil {
		t.Fatal(err)
	}
	a := args{Path: name, Revision: rev, Images: true}
	setPage := func(p parser.Page) {
		c.previewDoc = parser.Artifact{Version: 1, Hash: rev, Engine: "local", Pages: []parser.Page{p}}
		c.figurePath, c.figuresPrepared = name, true
	}
	setPage(parser.Page{Number: 1, Text: "retainedreport"})
	if _, err := c.ingest(ctx, a); err != nil {
		t.Fatal(err)
	}
	before, err := c.store.Cache(name)
	if err != nil {
		t.Fatal(err)
	}
	setPage(parser.Page{Number: 1, Review: true, FigureIssue: "图片识别失败"})
	if _, err := c.ingest(ctx, a); err == nil {
		t.Fatal("不能用空结果替换旧索引")
	}
	after, err := c.store.Cache(name)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("原缓存已被覆盖", err)
	}
	hits, err := c.index.Search(ctx, search.Query{Query: "retainedreport", KeywordsOnly: true, Limit: 5})
	if err != nil || len(hits.Results) == 0 {
		t.Fatal("原索引丢失", err)
	}
}
