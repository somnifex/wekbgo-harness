// Package harness implements the local knowledge tools used by DeepSeek Harness.
package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"gopkg.in/yaml.v3"
	"path"
	"strconv"
	"strings"
	"time"
)

type visualPage struct {
	FigureIssue string
	Figures     []parser.Figure
	Edge        int
	Tiles       []parser.Tile
	Page        int
	Text        string
	Review      bool
}
type pageRef struct {
	Key, Digest string
	Page        int
	Layout      bool
}
type args struct {
	Correction                                                          *reviewEdit
	Images, Supplement                                                  bool
	Figure                                                              string
	Descriptions                                                        []parser.FigureDescription
	State, To                                                           string
	Refresh                                                             bool
	Jobs                                                                map[string]fileJob
	Files                                                               []uploadCandidate
	Offset, Size                                                        int64
	Data                                                                []byte
	Key                                                                 string
	Record                                                              json.RawMessage
	Path, Content, Title, ExpectedHash, Version, Mode, Question, Answer string
	Query, Folder, Tag, Heading, Revision, Sort                         string
	Probe, Scope                                                        string
	NativeOnly, Transcript                                              bool
	Layouts                                                             []parser.Layout
	LayoutCalls                                                         int
	Details                                                             bool
	Selections                                                          []string
	Tags, Alternatives, Extensions                                      []string
	Types                                                               []string
	Page, Limit, Edge                                                   int
	Cursor                                                              json.RawMessage
	Confirm                                                             bool
	Moves                                                               []vault.Move
	Pages                                                               []visualPage
	PageRefs                                                            []pageRef
}
type result = map[string]any

func (a args) offset() (int, error) {
	if len(a.Cursor) == 0 || string(a.Cursor) == "null" {
		return 0, nil
	}
	v := strings.Trim(string(a.Cursor), "\"")
	if v == "" {
		return 0, nil
	}
	return strconv.Atoi(v)
}
func (c *Core) Run(ctx context.Context, method string, raw json.RawMessage) (any, error) {
	var a args
	if len(raw) > 0 {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		if e := dec.Decode(&a); e != nil {
			return nil, errors.New("工具参数格式错误")
		}
	}
	if a.Limit < 0 || a.Limit > 100 || a.Page < 0 {
		return nil, errors.New("页码或数量超出范围")
	}
	if a.Folder != "" && c.store.Check(strings.TrimSuffix(a.Folder, "/")) != nil {
		return nil, vault.ErrPath
	}
	switch method {
	case "kb_ready":
		return true, nil
	case "kb_save", "kb_update":
		return c.change(ctx, a, method == "kb_save")
	case "kb_list":
		return c.list(ctx, a)
	case "kb_original":
		return c.original(a)
	case "kb_render":
		// 独立预览不污染对话模型已确认的 PDF。
		view := Core{store: c.store}
		a.Mode = "original"
		return view.preview(ctx, a)
	case "kb_file":
		return c.file(ctx, a)
	case "kb_read":
		return c.read(ctx, a)
	case "kb_suggest":
		notes, err := c.store.Catalog()
		if err != nil {
			return nil, err
		}
		items := vault.Suggestions(notes)
		if !a.Confirm {
			return result{"items": items}, nil
		}
		var updates []result
		for _, id := range a.Selections {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			applied := false
			for _, item := range items {
				if item.ID == id {
					applied = c.store.ApplySuggestion(ctx, item) == nil
					break
				}
			}
			updates = append(updates, result{"id": id, "applied": applied})
		}
		return result{"updates": updates}, nil
	case "kb_inspect":
		if a.Probe == "embedding" {
			return c.index.Probe(ctx)
		}
		if a.Probe != "" {
			return c.probe(ctx, a.Probe)
		}
		notes, e := c.store.Catalog()
		if e != nil {
			return nil, e
		}
		r := vault.Inspect(notes)
		r["index"] = c.status(ctx)
		return r, nil
	case "kb_preflight":
		return c.preflight(ctx, a)
	case "kb_upload":
		return c.receive(ctx, a)
	case "kb_record":
		return c.record(ctx, a)
	case "kb_import":
		// 预检与逐页预览共享的解析结果到此已用完。
		defer func() { c.previewDoc = parser.Artifact{} }()
		if err := c.resolvePages(ctx, &a); err != nil {
			return nil, err
		}
		return c.ingest(ctx, a)
	case "kb_figures":
		return c.figures(ctx, a)
	case "kb_preview":
		return c.preview(ctx, a)
	case "kb_reindex":
		if a.Mode != "" && a.Mode != "rebuild" && a.Mode != "rollback" {
			return nil, errors.New("索引操作无效")
		}
		return c.rebuild(ctx, a.Mode == "rollback")
	case "kb_components":
		return parser.Components(ctx), nil
	case "kb_sync":
		if !localIndex() {
			return nil, errors.New("请确认向量服务后重建索引")
		}
		return c.scan(ctx, nil)
	case "kb_search":
		return c.query(ctx, a)
	default:
		return nil, errors.New("不支持的知识库操作")
	}
}
func (c *Core) change(ctx context.Context, a args, create bool) (any, error) {
	s := c.store
	if !create && a.Mode == "move" {
		if len(a.Moves) == 0 {
			return nil, errors.New("请选择要移动的笔记")
		}
		if e := s.Organize(a.Moves, a.Confirm); e != nil {
			return nil, e
		}
		out := result{"moves": a.Moves, "applied": a.Confirm}
		if a.Confirm {
			for _, m := range a.Moves {
				if c.index.Remove(ctx, m.From) != nil || c.refreshOne(ctx, m.To) != nil {
					out["warning"] = "文件已移动，请刷新索引"
				}
			}
		}
		return out, nil
	}
	if create {
		if a.ExpectedHash != "" || a.Mode != "" {
			return nil, errors.New("新建笔记不能覆盖原文")
		}
		if a.Question != "" || a.Answer != "" {
			if strings.TrimSpace(a.Answer) == "" || strings.TrimSpace(a.Question) == "" {
				return nil, errors.New("请填写问题和答案")
			}
			a.Content = "# " + a.Question + "\n\n" + a.Answer + "\n"
			if len(a.Alternatives) > 0 {
				a.Content += "\n## 相似问法\n\n- " + strings.Join(a.Alternatives, "\n- ")
			}
			if a.Path == "" {
				a.Path = "FAQ/" + vault.Hash([]byte(a.Question))[:16] + ".md"
			}
		}
		if a.Path == "" {
			a.Path = "Inbox/" + time.Now().Format("20060102-150405.000000") + ".md"
		}
		if strings.TrimSpace(a.Content) == "" {
			return nil, errors.New("请填写笔记正文")
		}
		if len(a.Tags) > 0 || a.Title != "" {
			head, e := yaml.Marshal(struct {
				Title string   `yaml:"title,omitempty"`
				Tags  []string `yaml:"tags,omitempty"`
			}{a.Title, a.Tags})
			if e != nil {
				return nil, e
			}
			a.Content = "---\n" + string(head) + "---\n" + a.Content
		}
	} else {
		if a.ExpectedHash == "" {
			return nil, vault.ErrConflict
		}
		switch a.Mode {
		case "append":
			old, e := s.Note(a.Path)
			if e != nil {
				return nil, e
			}
			a.Content = string(old) + "\n" + a.Content
		case "restore":
			b, e := s.Version(a.Path, a.Version)
			if e != nil {
				return nil, e
			}
			a.Content = string(b)
		case "replace", "":
			if strings.TrimSpace(a.Content) == "" {
				return nil, errors.New("替换正文不能为空")
			}
		default:
			return nil, errors.New("更新方式无效")
		}
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	rev, e := s.Save(a.Path, []byte(a.Content), a.ExpectedHash)
	if e != nil {
		return nil, e
	}
	// Report a committed file separately from an interrupted embedding request.
	r := result{"path": a.Path, "revision": rev, "hash": rev, "saved": true}
	_, e = c.ingest(ctx, args{Path: a.Path})
	r["indexed"] = e == nil
	if e != nil {
		r["warning"] = "已保存，索引待重试"
	}
	return r, nil
}
func markdown(p string) bool  { return strings.EqualFold(path.Ext(p), ".md") }
func supported(p string) bool { return markdown(p) || parser.Supported(p) }
func (c *Core) read(ctx context.Context, a args) (any, error) {
	if a.Figure != "" {
		a.Mode = "detail"
		return c.figures(ctx, a)
	}
	var text string
	var e error
	var b []byte
	var rev string
	r := result{"path": a.Path}
	if markdown(a.Path) {
		if a.Page > 1 {
			return nil, errors.New("笔记页码无效")
		}
		if a.Version != "" {
			b, e = c.store.Version(a.Path, a.Version)
		} else {
			b, e = c.store.Note(a.Path)
		}
		if e != nil {
			return nil, e
		}
		text = string(b)
		rev = vault.Hash(b)
		v, e := c.store.Versions(a.Path)
		if e != nil {
			return nil, e
		}
		r["versions"] = v
		if a.Version == "" {
			if doc, err := c.cachedFigures(a); err == nil && len(doc.Pages) > 0 {
				r["figures"] = doc.Pages[0].Figures
			}
		}
	} else {
		if a.Version != "" {
			return nil, errors.New("仅笔记支持历史版本")
		}
		doc, e := c.document(ctx, a.Path)
		if e != nil {
			return nil, e
		}
		rev = doc.Hash
		text = doc.Text
		r["review"] = doc.Review
		r["pages"] = len(doc.Pages)
		if a.Page > 0 {
			text = ""
			for _, pg := range doc.Pages {
				if pg.Number == a.Page {
					if !pg.Review {
						text += pg.Text
					}
					if len(pg.Figures) > 0 {
						r["figures"] = pg.Figures
					}
					if pg.Review {
						continue
					}
					r["sheet"] = pg.Sheet
					if pg.ContinuationReview != "" {
						r["continuationReview"] = pg.ContinuationReview
					}
					if a.Details {
						detail, _ := json.Marshal(result{"figures": pg.Figures, "geometry": pg.Geometry, "regions": pg.Regions, "tables": pg.Tables, "merged": pg.Merged, "cells": pg.Cells, "headers": pg.Headers, "headerRows": pg.HeaderRows, "inherited": pg.Inherited, "images": pg.Images, "continuation": pg.Continuation, "layouts": pg.Layouts, "rowLines": pg.RowLines, "attachments": pg.Attachments, "topics": pg.Topics, "blocks": pg.Blocks, "reviewBlocks": pg.ReviewBlocks, "tableSpans": pg.TableSpans, "mergedRanges": pg.MergedRanges, "reviewCells": pg.ReviewCells})
						if len(detail) <= 256<<10 {
							r["details"] = json.RawMessage(detail)
						} else {
							r["warning"] = "页面结构过大，仅返回正文"
						}
					}
				}
			}
			if text == "" && r["figures"] == nil {
				return nil, errors.New("指定页不存在或待复核")
			}
			r["page"] = a.Page
		}
	}
	if a.Revision != "" && a.Revision != rev {
		return nil, vault.ErrConflict
	}
	line := 1
	if a.Heading != "" {
		lines := strings.Split(text, "\n")
		found := false
		level := 0
		for i, v := range lines {
			t := strings.TrimLeft(v, "#")
			n := len(v) - len(t)
			if n == 0 || n > 6 || !strings.HasPrefix(t, " ") {
				continue
			}
			if found && n <= level {
				lines = lines[:i]
				break
			}
			if !found && strings.TrimSpace(t) == a.Heading {
				level = n
				found = true
				line = i + 1
			}
		}
		if !found {
			return nil, fmt.Errorf("找不到指定章节")
		}
		text = strings.Join(lines[line-1:], "\n")
	}
	off, e := a.offset()
	chars := []rune(text)
	if e != nil || off < 0 || off > len(chars) {
		return nil, errors.New("游标超出原文")
	}
	end := min(off+12000, len(chars))
	if end < len(chars) {
		r["cursor"] = strconv.Itoa(end)
	}
	r["content"] = string(chars[off:end])
	r["line"] = line + strings.Count(string(chars[:off]), "\n")
	r["revision"] = rev
	r["hash"] = rev
	return r, nil
}
