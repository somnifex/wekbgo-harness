package service

import (
	"context"
	"sort"
	"strings"

	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/types"
)

func wikiUseContributions(page *types.WikiPage) bool {
	if page.ContributionVersion > 0 || len(page.Content) >= wikiPositiveSetting("WEKBGO_WIKI_HUB_MAX_BYTES", 65536) {
		return true
	}
	unique := map[string]bool{}
	for _, ref := range page.SourceRefs {
		if id, _ := types.ParseWikiSourceRef(ref); id != "" {
			unique[id] = true
		}
	}
	return len(unique) >= wikiPositiveSetting("WEKBGO_WIKI_HUB_MAX_SOURCES", 32)
}
func wikiRemoveContribution(ctx context.Context, id string) context.Context {
	return repository.WithWikiContributions(ctx, []types.WikiPageContribution{{KnowledgeID: id}})
}
func (s *wikiIngestService) wikiWriteContributions(ctx context.Context, page *types.WikiPage, remove, add []SlugUpdate, kind string) (bool, string, bool, bool, error) {
	bySource := map[string]types.WikiPageContribution{}
	for _, u := range remove {
		if u.KnowledgeID != "" {
			bySource[u.KnowledgeID] = types.WikiPageContribution{KnowledgeID: u.KnowledgeID}
		}
	}
	for _, u := range add {
		content := strings.TrimSpace(u.Item.Description + "\n\n" + u.Item.Details)
		if content == "" {
			content = strings.TrimSpace(u.DocSummary)
		}
		if content == "" && len(u.SourceChunks) > 0 {
			content = collectCitedChunkContent(u.SourceChunks, s.resolveCitedChunks(ctx, []SlugUpdate{u}))
		}
		if u.KnowledgeID == "" || content == "" {
			return false, kind, true, false, errRewriteBudget
		}
		c := types.WikiPageContribution{KnowledgeID: u.KnowledgeID, Title: u.DocTitle, Content: content, ChunkRefs: u.SourceChunks}
		if q := wikiReq(ctx); q != nil {
			if w := q.run.docs[u.KnowledgeID]; w != nil {
				c.SourceRevision = w.plan.SourceRevision
			}
		}
		bySource[c.KnowledgeID] = c
	}
	if len(bySource) == 0 {
		return false, kind, true, false, errRewriteBudget
	}
	rows := make([]types.WikiPageContribution, 0, len(bySource))
	for _, c := range bySource {
		rows = append(rows, c)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].KnowledgeID < rows[j].KnowledgeID })
	if err := s.checkWikiPageRetrySources(ctx, page.KnowledgeBaseID, add); err != nil {
		return false, kind, true, false, err
	}
	page.ChunkRefs = mergeChunkRefs(page.ChunkRefs, add)
	err := s.wikiService.UpdatePageMeta(repository.WithWikiContributions(ctx, rows), page)
	return err == nil, kind, err != nil, false, err
}
