package qdrant

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/qdrant/go-client/qdrant"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
)

// Set WEKBGO_RETRIEVER_TEST_QDRANT_PORT to the local gRPC port of a disposable Qdrant.
func TestQdrantCollectionIsolation(t *testing.T) {
	raw := os.Getenv("WEKBGO_RETRIEVER_TEST_QDRANT_PORT")
	if raw == "" {
		t.Skip("set WEKBGO_RETRIEVER_TEST_QDRANT_PORT to run against local Qdrant")
	}
	port, err := strconv.Atoi(raw)
	require.NoError(t, err)
	require.Positive(t, port)
	client, err := qdrant.NewClient(&qdrant.Config{Host: "127.0.0.1", Port: port})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()

	vector := []float32{1, 0, 0, 0}
	write := func(prefix, kb string) interfaces.RetrieveEngineRepository {
		t.Helper()
		name := prefix + "_" + strconv.Itoa(len(vector))
		t.Cleanup(func() {
			cleanup, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			require.NoError(t, client.DeleteCollection(cleanup, name))
		})
		repo := NewQdrantRetrieveEngineRepository(client, &types.IndexConfig{CollectionPrefix: prefix})
		require.NoError(t, repo.Save(ctx, &types.IndexInfo{
			KnowledgeBaseID: kb, KnowledgeID: "doc", ChunkID: "chunk", SourceID: "chunk",
			Content: "知识库 检索 " + kb, TagID: "blue", IsEnabled: true,
		}, map[string]any{fieldEmbedding: map[string][]float32{"chunk": vector}}))
		info, err := client.GetCollectionInfo(ctx, name)
		require.NoError(t, err)
		text := info.GetPayloadSchema()[fieldContent].GetParams().GetTextIndexParams()
		require.Equal(t, qdrant.TokenizerType_Multilingual, text.GetTokenizer())
		return repo
	}

	// Reuse IDs so an update or delete that leaks into the sibling collection is observable.
	prefix := "wekbgo_test_" + uuid.NewString()
	a := write(prefix, "kb-a")
	b := write(prefix+"_team", "kb-b")
	check := func(repo interfaces.RetrieveEngineRepository, params types.RetrieveParams, wantKB string) {
		t.Helper()
		for _, kind := range []types.RetrieverType{types.KeywordsRetrieverType, types.VectorRetrieverType} {
			params.RetrieverType = kind
			sets, err := repo.Retrieve(ctx, params)
			require.NoError(t, err, kind)
			require.Len(t, sets, 1, kind)
			require.Equal(t, kind, sets[0].RetrieverType)
			require.NoError(t, sets[0].Error, kind)
			hits := sets[0].Results
			if wantKB == "" {
				require.Empty(t, hits, kind)
				continue
			}
			require.Len(t, hits, 1, kind)
			require.Equal(t, wantKB, hits[0].KnowledgeBaseID, kind)
			require.Equal(t, "doc", hits[0].KnowledgeID, kind)
			require.Equal(t, "chunk", hits[0].ChunkID, kind)
		}
	}

	all := types.RetrieveParams{TopK: 10, Query: "检索", Embedding: vector, Threshold: 0.9}
	check(a, all, "kb-a")
	check(b, all, "kb-b")
	check(a, types.RetrieveParams{TopK: 10, Query: "苹果", Embedding: []float32{0, 1, 0, 0}, Threshold: 0.9}, "")
	scoped := all
	scoped.KnowledgeBaseIDs = []string{"kb-b"}
	check(a, scoped, "")
	scoped.KnowledgeBaseIDs = []string{"kb-a"}
	scoped.TagIDs = []string{"red"}
	check(a, scoped, "")
	scoped.TagIDs = []string{"blue"}
	check(a, scoped, "kb-a")
	require.NoError(t, a.BatchUpdateChunkEnabledStatus(ctx, map[string]bool{"chunk": false}))
	check(a, all, "")
	check(b, all, "kb-b")
	require.NoError(t, a.BatchUpdateChunkEnabledStatus(ctx, map[string]bool{"chunk": true}))
	check(a, all, "kb-a")
	require.NoError(t, a.DeleteByKnowledgeIDList(ctx, []string{"doc"}, len(vector), types.KnowledgeBaseTypeDocument))
	check(a, all, "")
	check(b, all, "kb-b")
}
