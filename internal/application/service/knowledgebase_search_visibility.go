package service

import (
	"context"
	"errors"
	"slices"

	"github.com/somnifex/wekbgo/internal/searchutil"
	"github.com/somnifex/wekbgo/internal/types"
)

// External indexes may lag a publication, move or delete. Validate all three
// identifiers against the primary database before admitting any candidates.
func (s *knowledgeBaseService) currentHits(ctx context.Context, kbs []string, hits []*types.IndexWithScore) ([]*types.IndexWithScore, error) {
	if s.db == nil {
		return nil, errors.New("missing search database")
	}
	type identity struct{ ID, KnowledgeID, KnowledgeBaseID string }
	ids := make([]string, 0, len(hits))
	for _, h := range hits {
		if h != nil && h.ChunkID != "" && slices.Contains(kbs, h.KnowledgeBaseID) {
			ids = append(ids, h.ChunkID)
		}
	}
	live := make(map[identity]bool, len(ids))
	for batch := range slices.Chunk(ids, 500) {
		var rows []identity
		err := s.db.WithContext(ctx).Table(searchutil.CurrentChunkTables).Select("c.id,c.knowledge_id,c.knowledge_base_id").Where(searchutil.CurrentChunk).Where("c.id IN ?", batch).Scan(&rows).Error
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if slices.Contains(kbs, row.KnowledgeBaseID) {
				live[row] = true
			}
		}
	}
	out := make([]*types.IndexWithScore, 0, len(hits))
	type source struct {
		identity
		source string
		kind   types.SourceType
	}
	seen := make(map[source]bool, len(hits))
	for _, h := range hits {
		if h == nil || !live[identity{h.ChunkID, h.KnowledgeID, h.KnowledgeBaseID}] {
			continue
		}
		key := source{identity{h.ChunkID, h.KnowledgeID, h.KnowledgeBaseID}, h.SourceID, h.SourceType}
		if !seen[key] {
			out = append(out, h)
			seen[key] = true
		}
	}
	return out, nil
}
