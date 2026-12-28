package sqlite

import (
	"context"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestSQLitePublishedTopK(t *testing.T) {
	r := newSQLiteRetrieverTestRepository(t)
	for _, id := range []string{"stage", "disabled", "deleted", "moved", "cancelled", "body"} {
		info := sqliteTestIndex(id, "kb", id, "", true)
		info.Content = "知识库 知识库 知识库"
		v := []float32{1, 0}
		if id == "body" {
			info.Content = "知识库使用手册"
			v = []float32{0.8, 0.6}
		}
		saveSQLiteTestVector(t, r, info, v)
	}
	require.NoError(t, r.db.Exec(`UPDATE knowledges SET version_stage=true WHERE id='stage';
		UPDATE chunks SET is_enabled=false WHERE id='disabled';
		UPDATE chunks SET deleted_at=CURRENT_TIMESTAMP WHERE id='deleted';
		UPDATE chunks SET knowledge_base_id='other' WHERE id='moved';
		UPDATE knowledges SET parse_status='cancelled' WHERE id='cancelled';
		UPDATE knowledges SET parse_status='processing' WHERE id='body';`).Error)
	p := types.RetrieveParams{Query: "知识库", TopK: 1, KnowledgeBaseIDs: []string{"kb"}, Embedding: []float32{1, 0}}
	for _, search := range []func(context.Context, types.RetrieveParams) ([]*types.RetrieveResult, error){r.keywordsRetrieve, r.vectorRetrieve} {
		results, err := search(context.Background(), p)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Len(t, results[0].Results, 1)
		require.Equal(t, "body", results[0].Results[0].ChunkID)
	}
}

func TestSQLiteReplaceDimensionSingleConnection(t *testing.T) {
	r := newSQLiteRetrieverTestRepository(t)
	db, err := r.db.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	ctx := context.Background()
	info := sqliteTestIndex("chunk", "kb", "doc", "", true)
	info.Content = "旧版本"
	v2, v3 := []float32{1, 0}, []float32{0, 1, 0}
	saveSQLiteTestVector(t, r, info, v2)
	info.Content = "新内容"
	// Simulate losing a previously prepared table during replacement.
	require.NoError(t, r.ensureVecTable(3))
	require.NoError(t, r.db.Exec("DROP TABLE vec_embeddings_3").Error)
	err = r.Save(ctx, info, map[string]any{"embedding": map[string][]float32{info.SourceID: v3}})
	require.ErrorContains(t, err, "vec_embeddings_3")
	require.Len(t, keywordSearch(t, r, "旧版本"), 1)
	require.Empty(t, keywordSearch(t, r, "新内容"))
	old := vectorSearch(t, r, v2)
	require.Len(t, old, 1)
	require.Equal(t, "旧版本", old[0].Content)
	saveSQLiteTestVector(t, r, info, v3)
	require.Empty(t, vectorSearch(t, r, v2))
	require.Empty(t, keywordSearch(t, r, "旧版本"))
	require.NoError(t, r.CopyIndices(ctx, "kb", map[string]string{"doc": "copy-doc"}, map[string]string{"chunk": "copy"}, "copy-kb", 3, ""))
	require.Len(t, vectorSearch(t, r, v3), 2)
	require.Len(t, keywordSearch(t, r, "新内容"), 2)
	require.NoError(t, r.BatchUpdateChunkEnabledStatus(ctx, map[string]bool{"chunk": false}))
	require.NoError(t, r.DeleteByChunkIDList(ctx, []string{"copy"}, 3, ""))
	require.Empty(t, vectorSearch(t, r, v3))
	require.Empty(t, keywordSearch(t, r, "新内容"))
	require.NoError(t, r.DeleteByChunkIDList(ctx, []string{"chunk"}, 3, ""))
	for _, table := range []string{"lite_embeddings", "lite_embeddings_fts", "vec_embeddings_2", "vec_embeddings_3"} {
		require.Zero(t, countSQLiteRows(t, r, "SELECT COUNT(*) FROM "+table), table)
	}
}
