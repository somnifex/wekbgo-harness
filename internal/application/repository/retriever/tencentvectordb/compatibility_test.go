package tencentvectordb

import (
	"github.com/stretchr/testify/require"
	"github.com/tencent/vectordatabase-sdk-go/tcvectordb"
	"testing"
)

func TestTencentVectorDBCollectionIsolation(t *testing.T) {
	repo := &repository{collectionBaseName: "docs", useDimensionSuffix: true}
	require.True(t, repo.matchesCollection("docs_512"))
	require.False(t, repo.matchesCollection("docs_private_512"))
	indexes := tcvectordb.Indexes{VectorIndex: []tcvectordb.VectorIndex{{FilterIndex: tcvectordb.FilterIndex{FieldName: fieldVector}, Dimension: 512, MetricType: tcvectordb.COSINE}}, SparseVectorIndex: []tcvectordb.SparseVectorIndex{{FieldName: fieldSparseVector, MetricType: tcvectordb.IP}}}
	require.ErrorContains(t, validateIndexes(indexes, 384), "384-dimensional")
	require.ErrorContains(t, validateIndexes(indexes, 512), fieldKnowledgeBaseID)
}
