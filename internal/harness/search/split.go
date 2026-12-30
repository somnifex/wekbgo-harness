package search

import (
	"errors"
	"io/fs"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Keep unigrams in the index for word-final queries. In a long Chinese query,
// only match adjacent pairs so a frequent single character cannot dominate BM25.
func terms(text string, query bool) []string {
	var out []string
	var word strings.Builder
	var han []rune
	flush := func() {
		if word.Len() > 0 {
			out = append(out, word.String())
			word.Reset()
		}
		for j, r := range han {
			if !query || len(han) == 1 {
				out = append(out, string(r))
			}
			if j > 0 {
				out = append(out, string(han[j-1:j+1]))
			}
		}
		han = han[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
			if word.Len() > 0 {
				flush()
			}
			han = append(han, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if len(han) > 0 {
				flush()
			}
			word.WriteRune(r)
		default:
			flush()
		}
	}
	flush()
	return out
}
func tokens(s string) string { return strings.Join(terms(s, false), " ") }
func match(s string) string {
	seen := map[string]bool{}
	words := []string{}
	tokens := terms(s, true)
	// Common interrogative and auxiliary words alone are weak evidence in longer questions.
	// Preserve them in short and quoted queries where the word itself may be the subject.
	for _, v := range tokens {
		if len(tokens) >= 4 && !strings.ContainsAny(s, "\"“”") {
			switch v {
			case "如何", "可以", "什么", "需要", "哪个", "哪些", "怎样", "是否", "应该", "怎么", "为何", "能否", "多少", "有关", "一个", "这个", "关于":
				continue
			}
		}
		if !seen[v] {
			words = append(words, `"`+v+`"`)
			seen[v] = true
		}
		if len(words) >= 64 {
			break
		}
	}
	return strings.Join(words, " OR ")
}

type chunk struct {
	Hit
	prefix string
	input  string
	vector []byte
}

const chunkRunes = 640

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
func split(d Document) ([]chunk, error) {
	if !fs.ValidPath(d.Path) || d.Path == "." || strings.ContainsAny(d.Path, "\\:\x00") || d.Revision == "" {
		return nil, errors.New("缺少有效的相对路径或文档版本")
	}
	var out []chunk
	for _, p := range d.Pages {
		if p.Review {
			continue
		}
		if p.Page <= 0 || !utf8.ValidString(p.Text) {
			return nil, errors.New("原文页码或文字编码无效")
		}
		var headings [6]string
		var fence, header string
		var b strings.Builder
		pos, start, line, first := 0, 0, 0, 1
		emit := func() {
			text := b.String()
			b.Reset()
			if strings.TrimSpace(text) == "" {
				return
			}
			path := []string{}
			for _, s := range headings {
				if s != "" {
					path = append(path, s)
				}
			}
			heading := clip(strings.Join(path, " / "), 256)
			input := strings.TrimSpace(clip(d.Title, 128) + "\n" + heading + "\n" + header + "\n" + strings.ReplaceAll(text, "\r\n", "\n"))
			out = append(out, chunk{Hit: Hit{Path: d.Path, Revision: d.Revision, Title: d.Title, Heading: heading, Page: p.Page, Sheet: p.Sheet, Snippet: text, StartLine: first, EndLine: first + strings.Count(strings.TrimSuffix(text, "\n"), "\n"), Start: start, End: pos}, input: input, prefix: clip(d.Title, 128) + "\n" + heading + "\n" + header + "\n"})
		}
		var prior string
		for raw := range strings.SplitAfterSeq(p.Text, "\n") {
			line++
			v := strings.TrimSpace(raw)
			if fence == "" {
				n := len(v) - len(strings.TrimLeft(v, "#"))
				if n > 0 && n <= 6 && len(v) > n && v[n] == ' ' {
					emit()
					headings[n-1] = clip(strings.TrimSpace(v[n:]), 128)
					clear(headings[n:])
				}
				if !strings.Contains(v, "|") && header != "" {
					emit()
					header = ""
				}
				if strings.Contains(v, "|") && strings.Trim(v, "| :-\t") == "" && strings.Contains(prior, "|") {
					header = clip(prior, 160)
				}
			}
			if strings.HasPrefix(v, "~~~") || strings.HasPrefix(v, strings.Repeat("\x60", 3)) {
				if fence == "" {
					fence = v[:3]
				} else if strings.HasPrefix(v, fence) {
					fence = ""
				}
			}
			prior = v
			if pos-start+utf8.RuneCountInString(raw) > chunkRunes && b.Len() > 0 {
				emit()
			}
			for i, r := range raw {
				if r == '\r' && i+1 < len(raw) && raw[i+1] == '\n' && pos-start == chunkRunes-1 {
					emit()
				}
				if b.Len() == 0 {
					start = pos
					first = line
				}
				b.WriteRune(r)
				pos++
				if pos-start == chunkRunes {
					emit()
				}
			}
			if strings.TrimSpace(raw) == "" && fence == "" && pos-start > 320 {
				emit()
			}
		}
		emit()
		for k := len(out) - 1; k >= 0 && out[k].Page == p.Page; k-- {
			for _, r := range p.Regions {
				if r.Kind == "caption" && r.Attachment != "" && !r.Review && ((r.Offset >= out[k].Start && r.Offset < out[k].End) || (r.Caption != "" && strings.Contains(out[k].Snippet, r.Caption))) {
					out[k].Source.Related = append(out[k].Source.Related, r.Attachment)
				}
			}
		}
		extra, e := extraChunks(d, p)
		if e != nil {
			return nil, e
		}
		out = append(out, extra...)
	}
	if len(out) == 0 {
		return nil, errors.New("没有可索引的已核实正文")
	}
	return out, nil
}
