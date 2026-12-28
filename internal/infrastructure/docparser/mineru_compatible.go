package docparser

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"html"
	"image"
	"image/png"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/somnifex/wekbgo/internal/types"
)

type captionKey struct{}

// WithDocumentCaptions 每次导入单独创建，只复用该文档内完全相同且已通过校验的图注。
func WithDocumentCaptions(ctx context.Context) context.Context {
	return context.WithValue(ctx, captionKey{}, new(sync.Map))
}

var externalFormula = regexp.MustCompile(`(?i)\\(?:input|include|includegraphics|openout|read|write|usepackage|href|url|require|htmlClass|htmlStyle|def|newcommand|catcode|special)\b`)
var captionNumber = regexp.MustCompile(`[0-9]`)

func mcFormula(v string) string {
	v = strings.TrimSpace(v)
	for range 4 {
		before := v
		for _, p := range [][2]string{{`\[`, `\]`}, {`\(`, `\)`}, {"$$", "$$"}, {"$", "$"}} {
			if strings.HasPrefix(v, p[0]) && strings.HasSuffix(v, p[1]) && len(v) >= len(p[0])+len(p[1]) {
				v = strings.TrimSpace(v[len(p[0]) : len(v)-len(p[1])])
				break
			}
		}
		if before == v {
			break
		}
	}
	if v == "" || strings.Contains(v, "$") || strings.Contains(v, `\[`) || strings.Contains(v, `\]`) || externalFormula.MatchString(v) {
		return ""
	}
	return "$$\n" + v + "\n$$"
}

func mcDescription(s string) string {
	if !strings.Contains(s, "<|") {
		return html.EscapeString(s)
	}
	fields := map[string]string{}
	for _, k := range []string{"class", "sub_class", "caption", "content"} {
		_, rest, ok := strings.Cut(s, "<|"+k+"_start|>")
		if ok {
			v, _, end := strings.Cut(rest, "<|"+k+"_end|>")
			if end && v != "" {
				fields[k] = strings.Trim(v, " \r\n")
			}
		}
	}
	content := fields["content"]
	text := html.EscapeString(content)
	switch fields["class"] {
	case "chemical":
		return ""
	case "flowchart":
		if content != "" && !strings.Contains(content, "```") {
			text = "```mermaid\n" + content + "\n```"
		}
	case "pure_table":
		text = mcTable(content)
	case "pure_formula":
		text = mcFormula(content)
		if text == "" {
			return ""
		}
	}
	return strings.TrimSpace(html.EscapeString(fields["caption"]) + "\n" + text)
}
func (c *mcReader) caption(ctx context.Context, crop image.Image, data []byte) (string, error) {
	captions, _ := ctx.Value(captionKey{}).(*sync.Map)
	var key [32]byte
	if captions != nil {
		key = sha256.Sum256(data)
		if found, ok := captions.Load(key); ok {
			return found.(string), nil
		}
	}
	value, err := c.predict(ctx, crop, "\nImage Analysis:")
	if err != nil {
		return "", err
	}
	text := mcDescription(value)
	if captions == nil {
		return text, nil
	}
	// 图片单独识别的数值没有文字层可供核对，保留原件待复核。
	if text == "" || captionNumber.MatchString(html.UnescapeString(text)) {
		return "", nil
	}
	text = strings.ReplaceAll(text, "```mermaid", "```text")
	captions.Store(key, text)
	return text, nil
}

func mcWhite(im image.Image) bool {
	r := im.Bounds()
	for j := r.Min.Y; j < r.Max.Y; j++ {
		for i := r.Min.X; i < r.Max.X; i++ {
			red, g, b, _ := im.At(i, j).RGBA()
			if red != 65535 || g != 65535 || b != 65535 {
				return false
			}
		}
	}
	return true
}
func (c *mcReader) Read(ctx context.Context, req *types.ReadRequest) (*types.ReadResult, error) {
	result := &types.ReadResult{Metadata: map[string]string{"engine": MinerUCompatibleEngineName}}
	var md strings.Builder
	pos := 0
	var total, bodyBytes int64
	var units []mcUnit
	err := mcPages(ctx, req, func(page int, im image.Image) error {
		// Keep page authorization request-local even when a reader is shared.
		copy := *c
		copy.page = page
		c := &copy
		result.Metadata["pages"] = fmt.Sprint(page)
		result.Metadata["page_count"] = fmt.Sprint(page)
		if mcWhite(im) {
			result.Metadata[fmt.Sprintf("p%d", page)] = "blank"
			return nil
		}
		blocks, e := c.detectLayout(ctx, im)
		if e != nil {
			return fmt.Errorf("第 %d 页: %w", page, e)
		}
		var pageUnits []mcUnit
		for i, b := range mcGroups(blocks) {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			prompt := mcText
			visual := false
			switch b.kind {
			case "list", "image_block", "equation_block":
				continue
			case "table":
				prompt = "\nTable Recognition:"
			case "equation":
				prompt = "\nFormula Recognition:"
			case "chart", "image":
				visual = true
			}
			crop := mcCrop(im, b)
			if crop == nil {
				return errInvalidMinerULayout
			}
			id := fmt.Sprintf("p%d-b%d", page, i+1)
			loc := types.SourceLocator{Type: types.SourceLocatorPDF, Page: page, SourceID: id, BBox: []float64{float64(b.box.Min.X) / 1000, float64(b.box.Min.Y) / 1000, float64(b.box.Max.X) / 1000, float64(b.box.Max.Y) / 1000}}
			var value string
			if !visual {
				value, e = c.predict(ctx, crop, prompt)
				if e != nil {
					return fmt.Errorf("%s: %w", id, e)
				}
			}
			var series *mcSeries
			rendered := html.EscapeString(strings.TrimSpace(value))
			switch b.kind {
			case "title", "doc_title":
				rendered = "# " + rendered
			case "paragraph_title":
				rendered = "## " + rendered
			case "list_item":
				rendered = "- " + rendered
			case "code", "algorithm":
				rendered = "    " + strings.ReplaceAll(strings.Trim(value, "\r\n"), "\n", "\n    ")
			case "equation":
				rendered = mcFormula(value)
				if rendered == "" {
					result.Metadata[id] = "formula_review"
					rendered = "**公式待复核**"
				}
			case "table":
				rendered = mcTable(value)
				if rendered == "" {
					v, err := c.predict(ctx, crop, mcText)
					if err != nil {
						return err
					}
					value = v
					rendered = mcTable(value)
					if rendered == "" && mcPaddedRetry(value) {
						value, err = c.predict(ctx, mcCropPad(im, b, 4), mcText)
						if err != nil {
							return err
						}
						rendered = mcTable(value)
					}
					result.Metadata[id] = "table_text_retry"
					if rendered == "" {
						result.Metadata[id] = "table_review"
					}
				}
				if rendered != "" {
					series = mcStructured(value, loc)
					break
				}
				fallthrough
			case "chart", "image":
				var data bytes.Buffer
				if err := png.Encode(&data, crop); err != nil {
					return err
				}
				total += int64(data.Len())
				if total > minerUMaxImageBytes() {
					return errors.New("插图超限")
				}
				name := id + ".png"
				ref := types.ImageRef{Filename: name, MimeType: "image/png", OriginalRef: name, ImageData: data.Bytes()}
				if visual && mcArea(b.box) > 10000 {
					ref.ParserCaption, e = c.caption(ctx, crop, data.Bytes())
					if e != nil {
						return fmt.Errorf("%s: %w", id, e)
					}
					if ref.ParserCaption == "" {
						result.Metadata[id] = "image_review"
					}
				}
				ref.SkipMultimodal = b.kind == "table" || ref.ParserCaption != ""
				ref.SourceLocators = types.SourceLocators{loc}
				result.ImageRefs = append(result.ImageRefs, ref)
				rendered = "![](" + name + ")"
				if b.kind == "table" {
					rendered = "**表格待复核**\n\n" + rendered
				} else if desc := ref.ParserCaption; desc != "" {
					rendered += "\n\n" + desc
				}
			}
			bodyBytes += int64(len(rendered))
			if bodyBytes > 16<<20 {
				return errors.New("解析内容超限")
			}
			pageUnits = append(pageUnits, mcUnit{b, loc, rendered, series})
		}
		if len(pageUnits) == 0 {
			return errInvalidMinerULayout
		}
		mcOrder(pageUnits)
		for _, u := range pageUnits {
			n := len(units)
			if n > 0 && units[n-1].series != nil && u.series != nil && units[n-1].series.join(u.series) {
				continue
			}
			units = append(units, u)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	prev := ""
	lastPage := 0
	for _, u := range units {
		b, loc, rendered := u.b, u.loc, u.rendered
		if lastPage != loc.Page {
			prev = ""
		}
		lastPage = loc.Page
		var spans []types.SourceBlock
		if u.series != nil && u.series.first.Page != u.series.last.Page {
			rendered, spans = u.series.render()
			result.Metadata[loc.SourceID] = fmt.Sprintf("continued_table rows=%d joins=%d", len(u.series.rows), u.series.joins)
		}
		if b.continued && prev == "text" {
			last, _ := utf8.DecodeLastRuneInString(md.String())
			first, _ := utf8.DecodeRuneInString(rendered)
			if last < 128 && first < 128 {
				md.WriteByte(' ')
				pos++
			}
		} else if md.Len() > 0 {
			md.WriteString("\n\n")
			pos += 2
		}
		from := pos
		md.WriteString(rendered)
		pos += utf8.RuneCountInString(rendered)
		if md.Len() > 16<<20 {
			return nil, errors.New("解析内容超限")
		}
		prev = b.kind
		if len(spans) == 0 {
			result.SourceBlocks = append(result.SourceBlocks, types.SourceBlock{Start: from, End: pos, Locator: loc})
		} else {
			for _, span := range spans {
				span.Start += from
				span.End += from
				result.SourceBlocks = append(result.SourceBlocks, span)
			}
		}
	}
	if md.Len() == 0 {
		return nil, errors.New("文档仅含空白页")
	}
	result.MarkdownContent = md.String()
	return result, nil
}
