package parser

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/somnifex/wekbgo/internal/harness/progress"
	"os"
	"time"
)

// PDFInfo 仅读取 PDF 页树和本机解析组件版本，不渲染页图。
func PDFInfo(ctx context.Context, data []byte) (int, string, error) {
	raw, err := runLocal(ctx, "pdfinfo", data, 0)
	if err != nil {
		return 0, "", err
	}
	var info []struct{ Count int }
	if json.Unmarshal(raw, &info) != nil || len(info) != 1 || info[0].Count < 1 || info[0].Count > maxPages {
		return 0, "", ErrFormat
	}
	return info[0].Count, fmt.Sprintf("%x", sha256.Sum256(append(raw, []byte(script+os.Getenv("TESSDATA_PREFIX"))...))), nil
}

type streamKey struct{}
type pdfStream struct {
	last   time.Time
	ctx    context.Context
	skip   []byte
	cached map[int][]byte
	save   func(int, []byte) error
}

func WithPDFStream(ctx context.Context, count int, cached map[int][]byte, save func(int, []byte) error) context.Context {
	s := &pdfStream{last: time.Now(), ctx: ctx, skip: make([]byte, count), cached: cached, save: save}
	for i := range s.skip {
		s.skip[i] = '0'
		if cached[i+1] != nil {
			s.skip[i] = '1'
		}
	}
	return context.WithValue(ctx, streamKey{}, s)
}
func (s *pdfStream) receive(n int, raw []byte) ([]byte, error) {
	var header struct {
		Number   int
		Cached   bool
		Geometry struct{ Pixels []int }
	}
	if n > len(s.skip) || json.Unmarshal(raw, &header) != nil || header.Number != n || header.Cached != (s.cached[n] != nil) {
		return nil, ErrFormat
	}
	event := progress.Event{Stage: "逐页解析", Done: n, Total: len(s.skip)}
	if header.Cached {
		event.Cached = 1
	} else {
		now := time.Now()
		// 扫描页从开始处理到输出帧的耗时，包含渲染、布局与文字识别。
		if len(header.Geometry.Pixels) > 0 {
			event.ScanMs = now.Sub(s.last).Milliseconds()
		}
		if err := s.save(n, raw); err != nil {
			return nil, err
		}
		event.WriteMs = time.Since(now).Milliseconds()
	}
	s.last = time.Now()
	progress.Report(s.ctx, event)
	return s.cached[n], s.ctx.Err()
}

func Components(ctx context.Context) map[string]bool {
	raw, e := runLocal(ctx, "components", []byte{1}, 0)
	var rows []map[string]bool
	if e != nil || json.Unmarshal(raw, &rows) != nil || len(rows) != 1 {
		return map[string]bool{}
	}
	return rows[0]
}
