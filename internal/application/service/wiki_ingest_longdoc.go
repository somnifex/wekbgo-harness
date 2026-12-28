package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"golang.org/x/sync/errgroup"
)

func wikiSegmentBudget(model chat.Chat) int {
	if m, ok := model.(interface{ TokenLimits() (int, int) }); ok {
		if window, _ := m.TokenLimits(); window > 0 {
			return min(maxContentForWiki, max(512, window/3))
		}
	}
	return maxContentForWiki
}

var wikiAtomicImage = regexp.MustCompile(`(?is)<image\b[^>]*>.*?</image>|!\[[^\]]*\]\([^)]*\)|wkimg\s*[:：/_\-]?\s*[0-9]{1,6}`)
var wikiTableDivider = regexp.MustCompile(`^\s*\|?\s*:?-{2,}:?\s*(\|\s*:?-{2,}:?\s*)+\|?\s*$`)
var errWikiSegment = errors.New("wiki: indivisible image or table header exceeds model window")

// Offsets are bytes for Markdown matches and runes for the model budget. Each
// pass must consume source text, including on a table that fills the window.
func splitWikiContentSegments(text string, budget int) []string {
	if budget <= 0 {
		return nil
	}
	if utf8.RuneCountInString(text) <= budget {
		return []string{text}
	}
	spans := wikiAtomicImage.FindAllStringIndex(text, -1)
	var out []string
	prefix := ""
	for offset := 0; offset < len(text); {
		room := budget - utf8.RuneCountInString(prefix)
		if room <= 0 {
			return nil
		}
		end := offset
		line, sentence, paragraph := 0, 0, 0
		for i := 0; i < room && end < len(text); i++ {
			r, size := utf8.DecodeRuneInString(text[end:])
			end += size
			if r == '\n' {
				line = end
				if end >= 2 && text[end-2] == '\n' {
					paragraph = end
				}
			}
			if strings.ContainsRune("。！？，；.!?;", r) {
				sentence = end
			}
		}
		if end < len(text) {
			for _, cut := range []int{paragraph, line, sentence} {
				if cut > offset+(end-offset)/3 {
					end = cut
					break
				}
			}
		}
		for len(spans) > 0 && spans[0][1] <= end {
			spans = spans[1:]
		}
		if len(spans) > 0 && spans[0][0] < end {
			if spans[0][0] == offset {
				if utf8.RuneCountInString(text[offset:spans[0][1]]) > room {
					return nil
				}
				end = spans[0][1]
			} else {
				end = spans[0][0]
			}
		}
		if end <= offset {
			return nil
		}
		part := prefix + text[offset:end]
		prefix = ""
		if end < len(text) && strings.HasSuffix(part, "\n") && strings.Contains(strings.SplitN(text[end:], "\n", 2)[0], "|") {
			lines := strings.Split(strings.TrimSuffix(part, "\n"), "\n")
			for i := len(lines) - 1; i > 0 && strings.Contains(lines[i], "|"); i-- {
				if wikiTableDivider.MatchString(lines[i]) {
					prefix = lines[i-1] + "\n" + lines[i] + "\n"
					break
				}
			}
		}
		out = append(out, part)
		offset = end
	}
	return out
}
func wikiEachSegment(ctx context.Context, segments []string, fn func(context.Context, int, string) error) error {
	g, work := errgroup.WithContext(ctx)
	g.SetLimit(4)
	for i, part := range segments {
		if work.Err() != nil {
			break
		}
		g.Go(func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					err = fmt.Errorf("wiki segment %d failed: %v", i, p)
				}
			}()
			if err := work.Err(); err != nil {
				return err
			}
			return fn(context.WithValue(work, wikiSegmentKey{}, i), i, part)
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}
	return ctx.Err()
}
func (s *wikiIngestService) wikiSegmentCandidates(ctx context.Context, model chat.Chat, kb string, parts []string, lang string, prior map[string]bool, batch *WikiBatchContext) ([]extractedItem, []extractedItem, map[string]extractedItem, error) {
	if len(parts) == 1 {
		return s.extractCandidateSlugs(ctx, model, kb, parts[0], lang, prior, batch)
	}
	results := make([]combinedExtraction, len(parts))
	err := wikiEachSegment(ctx, parts, func(ctx context.Context, i int, part string) error {
		e, c, _, err := s.extractCandidateSlugs(ctx, model, kb, part, lang, prior, batch)
		if err != nil && ctx.Err() == nil {
			e, c, _, err = s.extractEntitiesAndConceptsNoUpsert(ctx, model, kb, part, lang, prior, batch)
		}
		results[i] = combinedExtraction{Entities: e, Concepts: c}
		return err
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var entities, concepts []extractedItem
	for _, res := range results {
		entities = append(entities, res.Entities...)
		concepts = append(concepts, res.Concepts...)
	}
	entities, concepts = s.reclaimExtractedIdentities(ctx, kb, entities, concepts, batch)
	entities, concepts, _, _ = wikiLimitPages(entities, concepts, 0)
	items := map[string]extractedItem{}
	for _, v := range append(entities, concepts...) {
		items[v.Slug] = v
	}
	return entities, concepts, items, nil
}
func wikiLimitPages(entities, concepts []extractedItem, limit int) ([]extractedItem, []extractedItem, []string, bool) {
	seen := map[string]bool{}
	var extra []string
	take := func(items []extractedItem) []extractedItem {
		sort.SliceStable(items, func(i, j int) bool { return items[i].Slug < items[j].Slug })
		var selected []extractedItem
		for _, item := range items {
			if item.Slug == "" || item.Name == "" || seen[item.Slug] {
				continue
			}
			seen[item.Slug] = true
			if limit > 0 && len(seen) >= limit {
				extra = append(extra, item.Slug)
				continue
			}
			selected = append(selected, item)
		}
		return selected
	}
	e := take(entities)
	c := take(concepts)
	return e, c, extra, len(extra) > 0
}
func (s *wikiIngestService) wikiSummary(ctx context.Context, model chat.Chat, parts []string, data map[string]string) (string, error) {
	budget := wikiSegmentBudget(model)
	for round := 0; len(parts) > 1 && round < 4; round++ {
		summaries := make([]string, len(parts))
		prompt := types.WikiSummarySegmentPrompt
		if round > 0 {
			prompt = types.WikiSummaryReducePrompt
		}
		err := wikiEachSegment(ctx, parts, func(ctx context.Context, i int, part string) error {
			res, err := s.generateWithTemplateResult(ctx, model, prompt, map[string]string{"Content": part, "Language": data["Language"], "CustomInstructions": data["CustomInstructions"], "InstructionScope": "wiki_content"})
			if err != nil {
				return err
			}
			if strings.TrimSpace(res.Content) == "" || isLengthStopFinishReason(res.FinishReason) {
				return errors.New("wiki: incomplete segment summary")
			}
			summaries[i] = res.Content
			return nil
		})
		if err != nil {
			return "", err
		}
		parts = nil
		for _, part := range summaries {
			n := len(parts)
			if n > 0 && utf8.RuneCountInString(parts[n-1])+2+utf8.RuneCountInString(part) <= budget {
				parts[n-1] += "\n\n" + part
			} else {
				parts = append(parts, part)
			}
		}
	}
	var text strings.Builder
	remaining := budget
	for i, part := range parts {
		if i > 0 && remaining > 2 {
			text.WriteString("\n\n")
			remaining -= 2
		}
		allowance := max(0, (remaining-2*(len(parts)-i-1))/(len(parts)-i))
		r := []rune(part)
		n := min(allowance, len(r))
		text.WriteString(string(r[:n]))
		remaining -= n
	}
	data["Content"] = text.String()
	res, err := s.generateWithTemplateResult(ctx, model, types.WikiSummaryPrompt, data)
	if err != nil {
		return "", err
	}
	if isLengthStopFinishReason(res.FinishReason) || strings.TrimSpace(res.Content) == "" {
		return "", errors.New("wiki: incomplete final summary")
	}
	return res.Content, nil
}
