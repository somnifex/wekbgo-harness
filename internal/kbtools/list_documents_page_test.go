package kbtools

import (
	"context"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"testing"
)

type keywordPageService struct {
	interfaces.KnowledgeService
	t *testing.T
}

func (s keywordPageService) ListPagedKnowledgeByKnowledgeBaseID(_ context.Context, kb string, p *types.Pagination, f types.KnowledgeListFilter) (*types.PageResult, error) {
	require.Equal(s.t, "alpha", f.Keyword)
	require.Equal(s.t, 2, p.Page)
	require.Equal(s.t, 2, p.PageSize)
	require.Equal(s.t, "kb", kb)
	return &types.PageResult{Total: 2, Data: []*types.Knowledge{}}, nil
}
func TestListDocumentsEmptyKeywordPage(t *testing.T) {
	tool := NewListDocumentsTool(keywordPageService{t: t}, types.SearchTargets{{Type: types.SearchTargetTypeKnowledgeBase, KnowledgeBaseID: "kb"}})
	result, err := tool.Execute(context.Background(), []byte(`{"knowledge_base_id":"kb","keyword":"alpha","page":2,"page_size":2}`))
	require.NoError(t, err)
	require.True(t, result.Success)
	require.Contains(t, result.Output, "Last page is 1.")
	require.Equal(t, int64(2), result.Data["total_docs"])
	require.Empty(t, result.Data["documents"])
	require.NotContains(t, result.Data, "next_page")
}
