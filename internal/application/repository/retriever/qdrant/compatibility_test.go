package qdrant

import (
	"github.com/qdrant/go-client/qdrant"
	"github.com/stretchr/testify/require"
	"testing"
)

func testCollectionInfo(dim uint64) *qdrant.CollectionInfo {
	return &qdrant.CollectionInfo{Config: &qdrant.CollectionConfig{Params: &qdrant.CollectionParams{VectorsConfig: qdrant.NewVectorsConfig(&qdrant.VectorParams{Size: dim, Distance: qdrant.Distance_Cosine})}}}
}

func TestCollectionDimensionIsolation(t *testing.T) {
	r := &qdrantRepository{collectionBaseName: "docs"}
	require.True(t, r.matchesCollectionName("docs_512"))
	require.False(t, r.matchesCollectionName("docs_team_512"))
	require.False(t, r.matchesCollectionName("docs_007"))
	params := &qdrant.VectorParams{Size: 512, Distance: qdrant.Distance_Cosine}
	require.NoError(t, validateVectorParams(params, 512))
	require.Error(t, validateVectorParams(params, 768))
	require.Error(t, validateVectorParams(nil, 512))
}
