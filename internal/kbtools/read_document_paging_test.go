package kbtools

import (
	"context"
	"fmt"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"regexp"
	"testing"
)

type planChunkRepo struct {
	interfaces.ChunkRepository
	t    *testing.T
	rows []*types.Chunk
}

func (r *planChunkRepo) ListPagedChunksByKnowledgeID(ctx context.Context, id string, p *types.Pagination, kinds []types.ChunkType, tags []string, a, b, c, d string, enabled *bool) ([]*types.Chunk, int64, error) {
	require.Equal(r.t, "doc", id)
	require.NotNil(r.t, enabled)
	require.True(r.t, *enabled)
	start := min(len(r.rows), (p.Page-1)*p.PageSize)
	return r.rows[start:min(len(r.rows), start+p.PageSize)], int64(len(r.rows)), nil
}

type planChunkSvc struct {
	interfaces.ChunkService
	repo *planChunkRepo
}

func (s *planChunkSvc) GetRepository() interfaces.ChunkRepository { return s.repo }
func TestDocumentFAQPages(t *testing.T) {
	r := &planChunkRepo{t: t}
	for i := 0; i < readDocumentScanPageSize+22; i++ {
		c := &types.Chunk{ID: fmt.Sprint(i), ChunkType: types.ChunkTypeFAQ, KnowledgeID: "doc", Content: "question", ImageInfo: "[]", IsEnabled: true}
		a := "none"
		if i >= readDocumentScanPageSize {
			a = "hidden-answer"
		}
		require.NoError(t, c.SetFAQMetadata(&types.FAQChunkMetadata{StandardQuestion: "question", Answers: []string{a}}))
		r.rows = append(r.rows, c)
	}
	tool := NewReadDocumentTool(nil, &planChunkSvc{repo: r}, nil)
	run := func(offset int) map[string]any {
		res, e := tool.readByQuery(context.Background(), &types.Knowledge{ID: "doc", KnowledgeBaseID: "kb"}, "hidden-answer", []*regexp.Regexp{regexp.MustCompile("hidden-answer")}, offset)
		require.NoError(t, e)
		require.True(t, res.Success)
		require.Contains(t, res.Output, "hidden-answer")
		return res.Data
	}
	first := run(0)
	require.Equal(t, 20, first["match_count"])
	require.Equal(t, true, first["truncated"])
	second := run(first["next_offset"].(int))
	require.Equal(t, 2, second["match_count"])
	require.Equal(t, false, second["truncated"])
}
