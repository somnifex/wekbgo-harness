package postgres

import (
	"context"
	"math"
	"os"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	gormpostgres "gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// A real BM25 index is needed to catch ParadeDB rejecting the scored query.
func newParadeDBTestRepository(t *testing.T) *pgRepository {
	t.Helper()
	dsn := os.Getenv("WEKBGO_RETRIEVER_TEST_PARADEDB_DSN")
	if dsn == "" {
		t.Skip("set WEKBGO_RETRIEVER_TEST_PARADEDB_DSN to a disposable database with pg_search installed")
	}
	db, err := gorm.Open(gormpostgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { require.NoError(t, tx.Rollback().Error) })
	require.NoError(t, tx.Exec(`CREATE SCHEMA keyword_recall_test`).Error)
	require.NoError(t, tx.Exec(`SET LOCAL search_path = keyword_recall_test, public`).Error)
	require.NoError(t, tx.Exec(`CREATE TABLE embeddings (
		id SERIAL PRIMARY KEY,
		source_id VARCHAR(64) NOT NULL,
		source_type INTEGER NOT NULL,
		chunk_id VARCHAR(64),
		knowledge_id VARCHAR(64),
		knowledge_base_id VARCHAR(64),
		tag_id VARCHAR(64),
		content TEXT,
		is_enabled BOOLEAN,
		created_at TIMESTAMPTZ, updated_at TIMESTAMPTZ,
		dimension INTEGER, embedding halfvec,
		UNIQUE (source_id, source_type)
	)`).Error)
	require.NoError(t, tx.Exec(`CREATE INDEX embeddings_search_idx ON embeddings USING bm25
		(id, knowledge_base_id, content, knowledge_id, chunk_id)
		WITH (key_field = 'id', text_fields = '{"content":{"tokenizer":{"type":"chinese_lindera"}}}')`).Error)
	return &pgRepository{db: tx}
}

func publishTestEmbeddings(t *testing.T, tx *gorm.DB) {
	t.Helper()
	require.NoError(t, tx.Exec(`CREATE TABLE knowledge_bases AS SELECT DISTINCT knowledge_base_id AS id,NULL::timestamp AS deleted_at FROM embeddings`).Error)
	require.NoError(t, tx.Exec(`CREATE TABLE knowledges AS SELECT DISTINCT knowledge_id AS id,knowledge_base_id,NULL::timestamp AS deleted_at,false AS version_stage,'enabled' AS enable_status,'completed' AS parse_status FROM embeddings`).Error)
	require.NoError(t, tx.Exec(`CREATE TABLE chunks AS SELECT DISTINCT chunk_id AS id,knowledge_id,knowledge_base_id,NULL::timestamp AS deleted_at,true AS is_enabled FROM embeddings`).Error)
}

func TestKeywordsRetrieveWithQuestionGenerationOff(t *testing.T) {
	repo := newParadeDBTestRepository(t)
	tx := repo.db
	require.NoError(t, tx.Exec(`INSERT INTO embeddings
		(source_id, source_type, chunk_id, knowledge_base_id, content, is_enabled) VALUES
		('off-body', 0, 'off-body', 'kb-off', 'ubuntu installation guide', true),
		('off-body-q1', 0, 'off-body', 'kb-off', 'ubuntu ubuntu ubuntu', true),
		('on-body', 0, 'on-body', 'kb-on', 'ubuntu quick notes', true),
		('on-body-q1', 0, 'on-body', 'kb-on', 'ubuntu ubuntu', true)`).Error)

	require.NoError(t, tx.Exec(`UPDATE embeddings SET knowledge_id=chunk_id`).Error)
	publishTestEmbeddings(t, tx)
	params := types.RetrieveParams{
		Query: "ubuntu", TopK: 1, KnowledgeBaseIDs: []string{"kb-off"},
	}
	results, err := repo.KeywordsRetrieve(context.Background(), params)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Len(t, results[0].Results, 1)
	require.Equal(t, "off-body-q1", results[0].Results[0].SourceID, "fixture question should outrank the body")

	params.ExcludeGeneratedQuestionKBIDs = []string{"kb-off"}
	results, err = repo.KeywordsRetrieve(context.Background(), params)
	require.NoError(t, err)
	require.Len(t, results, 1)
	require.Len(t, results[0].Results, 1)
	hit := results[0].Results[0]
	require.Equal(t, "off-body", hit.SourceID)
	require.Equal(t, "ubuntu installation guide", hit.Content)
	require.Positive(t, hit.Score)

	params.KnowledgeBaseIDs = []string{"kb-off", "kb-on"}
	params.TopK = 5
	results, err = repo.KeywordsRetrieve(context.Background(), params)
	require.NoError(t, err)
	require.Len(t, results, 1)
	var sourceIDs []string
	for _, hit := range results[0].Results {
		sourceIDs = append(sourceIDs, hit.SourceID)
	}
	require.ElementsMatch(t, []string{"off-body", "on-body", "on-body-q1"}, sourceIDs)
}

func TestPostgresPublishedTopK(t *testing.T) {
	repo := newParadeDBTestRepository(t)
	tx := repo.db
	ctx := context.Background()
	require.NoError(t, tx.Exec(`CREATE INDEX dim2 ON embeddings USING hnsw ((embedding::halfvec(2)) halfvec_cosine_ops) WHERE dimension=2`).Error)
	require.NoError(t, tx.Exec(`CREATE INDEX dim3 ON embeddings USING hnsw ((embedding::halfvec(3)) halfvec_cosine_ops) WHERE dimension=3`).Error)
	for _, id := range []string{"stage", "disabled", "deleted", "moved", "cancelled", "body", "third"} {
		info := &types.IndexInfo{SourceID: id, ChunkID: id, KnowledgeID: id, KnowledgeBaseID: "kb", IsEnabled: true, Content: "ubuntu ubuntu ubuntu"}
		v := []float32{1, 0}
		switch id {
		case "body":
			info.Content = "ubuntu reference manual"
			v = []float32{0.8, 0.6}
		case "third":
			info.Content = "other dimension"
			v = []float32{1, 0, 0}
		}
		require.NoError(t, repo.Save(ctx, info, map[string]any{"embedding": map[string][]float32{id: v}}))
	}
	publishTestEmbeddings(t, tx)
	for _, stmt := range []string{
		"UPDATE knowledges SET version_stage=true WHERE id='stage'",
		"UPDATE chunks SET is_enabled=false WHERE id='disabled'",
		"UPDATE chunks SET deleted_at=now() WHERE id='deleted'",
		"UPDATE chunks SET knowledge_base_id='other' WHERE id='moved'",
		"UPDATE knowledges SET parse_status='cancelled' WHERE id='cancelled'",
		"UPDATE knowledges SET parse_status='processing' WHERE id='body'",
	} {
		require.NoError(t, tx.Exec(stmt).Error)
	}
	p := types.RetrieveParams{TopK: 1, Query: "ubuntu", KnowledgeBaseIDs: []string{"kb"}, Embedding: []float32{1, 0}}
	for _, search := range []func(context.Context, types.RetrieveParams) ([]*types.RetrieveResult, error){repo.KeywordsRetrieve, repo.VectorRetrieve} {
		results, err := search(ctx, p)
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Len(t, results[0].Results, 1)
		require.Equal(t, "body", results[0].Results[0].SourceID)
	}
	p.Embedding = []float32{1, 0, 0}
	results, err := repo.VectorRetrieve(ctx, p)
	require.NoError(t, err)
	require.Len(t, results[0].Results, 1)
	require.Equal(t, "third", results[0].Results[0].SourceID)
}

func TestPostgresHalfvecRejectsInvalidQueryBeforeSQL(t *testing.T) {
	for _, v := range [][]float32{nil, make([]float32, 16001), {float32(math.NaN())}, {float32(math.Inf(-1))}, {65520}} {
		_, err := (&pgRepository{}).VectorRetrieve(context.Background(), types.RetrieveParams{TopK: 1, Embedding: v})
		require.ErrorContains(t, err, "halfvec")
	}
}
