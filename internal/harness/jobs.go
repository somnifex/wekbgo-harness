package harness

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/somnifex/wekbgo/internal/harness/parser"
	"github.com/somnifex/wekbgo/internal/harness/vault"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// 以下操作只在插件与原生进程之间使用，不注册为模型工具。
// 仅读取已预检并明确授权的 PDF 版本。Base64 编码后仍须小于 24 MiB 帧上限。
func (c *Core) pdfSource(a args) (any, error) {
	if !a.Confirm || !parser.FromEnv().AllPages || !strings.EqualFold(filepath.Ext(a.Path), ".pdf") ||
		a.Revision == "" || c.previewDoc.Hash != a.Revision || len(c.previewDoc.Pages) == 0 {
		return nil, vault.ErrConflict
	}
	if a.Size <= 0 || a.Size > 16<<20 {
		return nil, parser.ErrLimit
	}
	data, err := c.store.Load(a.Path, a.Size)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != a.Size || vault.Hash(data) != a.Revision {
		return nil, vault.ErrConflict
	}
	if err := parser.Validate(a.Path, data); err != nil {
		return nil, err
	}
	return result{"data": data, "pages": len(c.previewDoc.Pages)}, nil
}

func (c *Core) receive(ctx context.Context, a args) (any, error) {
	if a.Mode == "plan" {
		return c.planUpload(a.Files)
	}
	if a.Mode == "start" {
		if !supported(a.Path) {
			return nil, parser.ErrFormat
		}
		c.upload.Close()
		c.upload, c.uploadID = nil, ""
		up, err := c.store.BeginUpload(a.Path, a.Size)
		if errors.Is(err, vault.ErrUploadExists) {
			return result{"exists": true, "path": "资料/" + a.Path}, nil
		}
		if err != nil {
			return nil, err
		}
		c.upload = up
		c.uploadID = rand.Text()
		return result{"id": c.uploadID}, nil
	}
	if a.Key == "" || a.Key != c.uploadID || c.upload == nil {
		return nil, vault.ErrConflict
	}
	if a.Mode == "append" {
		return true, c.upload.Append(a.Offset, a.Data)
	}
	defer func() { c.upload.Close(); c.upload = nil; c.uploadID = "" }()
	if a.Mode == "cancel" {
		return true, nil
	}
	if a.Mode != "finish" {
		return nil, vault.ErrPath
	}
	p, err := c.upload.Publish(ctx, a.Revision, parser.Validate)
	if errors.Is(err, os.ErrExist) {
		return result{"exists": true}, nil
	}
	if err != nil {
		return nil, err
	}
	return result{"path": p, "revision": a.Revision}, nil
}

func (c *Core) record(ctx context.Context, a args) (any, error) {
	if len(a.Key) != 64 || strings.Trim(a.Key, "0123456789abcdef") != "" {
		return nil, vault.ErrPath
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name := ".wekbgo/jobs/" + a.Key + ".json"
	switch a.Mode {
	case "get":
		info, e := c.store.Lstat(name)
		if errors.Is(e, os.ErrNotExist) {
			return nil, nil
		}
		if e != nil || !info.Mode().IsRegular() || info.Size() > 4<<20 {
			return nil, nil
		}
		b, e := c.store.ReadFile(name)
		if e != nil {
			return nil, e
		}
		if !json.Valid(b) {
			return nil, nil
		}
		return json.RawMessage(b), nil
	case "put":
		if len(a.Record) > 4<<20 || !json.Valid(a.Record) {
			return nil, parser.ErrLimit
		}
		return true, c.store.PutRecord(name, a.Record)
	case "remove":
		err := c.store.Remove(name)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return true, nil
	}
	return nil, vault.ErrPath
}

// 逐页读取宿主已核对的断点。导入时再次检查原件、页码与正文摘要，
// 避免把整份识别结果塞入一条标准输入消息。
func (c *Core) resolvePages(ctx context.Context, a *args) error {
	if len(a.PageRefs) == 0 {
		return nil
	}
	if len(a.PageRefs) > 2000 || len(a.Revision) != 64 {
		return parser.ErrLimit
	}
	total, last := 0, 0
	for _, ref := range a.PageRefs {
		if ref.Page <= last || ref.Page > 2000 || ref.Layout != a.PageRefs[0].Layout || (ref.Layout && len(a.Pages) > 0) || (!ref.Layout && len(a.Layouts) > 0) {
			return parser.ErrFormat
		}
		last = ref.Page
		entry, err := c.record(ctx, args{Mode: "get", Key: ref.Key})
		if err != nil {
			return err
		}
		raw, ok := entry.(json.RawMessage)
		var record struct{ Payload string }
		if !ok || json.Unmarshal(raw, &record) != nil || record.Payload == "" {
			return vault.ErrConflict
		}
		signed, _ := json.Marshal([]string{a.Revision, ref.Key, record.Payload})
		if vault.Hash(signed) != ref.Digest {
			return vault.ErrConflict
		}
		data, err := base64.StdEncoding.DecodeString(record.Payload)
		if err != nil || !json.Valid(data) {
			return parser.ErrFormat
		}
		total += len(data)
		if total > 64<<20 {
			return parser.ErrLimit
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if ref.Layout {
			var layout parser.Layout
			if dec.Decode(&layout) != nil || layout.Page != ref.Page {
				return parser.ErrFormat
			}
			a.Layouts = append(a.Layouts, layout)
		} else {
			var item visualPage
			if dec.Decode(&item) != nil || item.Page != ref.Page {
				return parser.ErrFormat
			}
			a.Pages = append(a.Pages, item)
		}
	}
	return nil
}

func (c *Core) preflight(ctx context.Context, a args) (any, error) {
	if a.Mode == "reindex" {
		var count int
		var size int64
		err := c.store.Walk(func(p string, info fs.FileInfo) error {
			if supported(p) {
				count++
				size += info.Size()
			}
			return ctx.Err()
		})
		if err != nil {
			return nil, err
		}
		var disk int64
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if st, e := c.store.Stat(".wekbgo/index.sqlite" + suffix); e == nil {
				disk += st.Size()
			}
		}
		return result{"documents": count, "size": size, "disk": disk}, nil
	}
	data, err := c.source(a.Path)
	if err != nil {
		return nil, err
	}
	rev := vault.Hash(data)
	if a.Revision != "" && a.Revision != rev {
		return nil, vault.ErrConflict
	}
	out := result{"revision": rev, "size": len(data)}
	if strings.EqualFold(filepath.Ext(a.Path), ".pdf") && a.Mode != "vision" {
		if count, _, err := parser.PDFInfo(ctx, data); err == nil {
			out["pages"] = count
		}
		return out, ctx.Err()
	}
	switch strings.ToLower(filepath.Ext(a.Path)) {
	case ".pdf", ".png", ".jpg", ".jpeg", ".bmp", ".tif", ".tiff", ".webp", ".gif":
		doc, err := parser.Parse(ctx, a.Path, data, parser.Options{Mode: "local", NativeOnly: a.NativeOnly, Transcript: a.Transcript})
		if err != nil && !errors.Is(err, parser.ErrReview) {
			return nil, err
		}
		c.previewNative = a.NativeOnly
		c.previewTranscript = a.Transcript
		c.previewDoc = doc
		selected := []int{}
		reasons := map[int]string{}
		if a.Page > 0 {
			var last parser.Artifact
			raw, err := c.store.Cache(a.Path)
			if err != nil || json.Unmarshal(raw, &last) != nil || last.Hash != rev || last.Version != 1 || !retained(last) || len(last.Pages) != len(doc.Pages) {
				return nil, parser.ErrCheckpoint
			}
		}
		if a.Page < 0 || a.Page > len(doc.Pages) {
			return nil, parser.ErrFormat
		}
		for _, p := range doc.Pages {
			if p.Blank || (a.Page > 0 && a.Page != p.Number) {
				continue
			}
			reason := p.Source
			if reason == "" {
				reason = "unreliable"
			}
			if a.Page > 0 || a.Confirm || p.Review || (p.Complex && a.Scope != "scan") {
				selected = append(selected, p.Number)
				reasons[p.Number] = reason
			}
		}
		out["pages"], out["selected"], out["pageNumbers"], out["reasons"] = len(doc.Pages), len(selected), selected, reasons
	}
	return out, nil
}
