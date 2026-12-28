package container

import (
	"os"
	"strings"
	"testing"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestRuntimeStoreIsolation(t *testing.T) {
	env := map[string]string{"MILVUS_DB_NAME": "first", "MILVUS_METRIC_TYPE": "cosine", "MILVUS_ANALYZER_MODE": "multi", "MILVUS_COLLECTION": "same", "MILVUS_ADDRESS": "host:19530", "TENCENT_VECTORDB_COLLECTION": "docs", "TENCENT_VECTORDB_REPLICA_NUMBER": "3", "TENCENT_VECTORDB_ADDR": "host", "TENCENT_VECTORDB_USERNAME": "u", "TENCENT_VECTORDB_API_KEY": "fixture"}
	stores := types.BuildEnvVectorStores("milvus,tencent_vectordb", func(k string) string { return env[k] })
	require.Len(t, stores, 2)
	require.Equal(t, "first", buildMilvusClientConfig(stores[0].ConnectionConfig).DBName)
	require.Equal(t, "COSINE", stores[0].IndexConfig.MetricType)
	require.Equal(t, "multi", stores[0].IndexConfig.AnalyzerMode)
	other := stores[0]
	other.ConnectionConfig.Database = "second"
	require.NotEqual(t, stores[0].ConnectionConfig.GetEndpoint(), other.ConnectionConfig.GetEndpoint())
	require.NoError(t, prepareStore(&stores[1]))
	require.Equal(t, 3, stores[1].IndexConfig.ReplicaNumber)
	require.Equal(t, "docs", stores[1].IndexConfig.CollectionPrefix)
	require.Empty(t, stores[1].IndexConfig.CollectionName)
	t.Setenv("ELASTICSEARCH_INDEX", "env-only")
	store := types.VectorStore{EngineType: types.ElasticsearchRetrieverEngineType}
	require.NoError(t, prepareStore(&store))
	require.Equal(t, "xwrag_default", store.IndexConfig.IndexName)
}

func TestExampleRetrievalNamesMatchRuntime(t *testing.T) {
	data, err := os.ReadFile("../../.env.example")
	require.NoError(t, err)
	example := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(line), "# "), "=")
		if ok {
			example[key] = value
		}
	}
	for driver, field := range map[string]string{
		"elasticsearch_v7": "ELASTICSEARCH_INDEX", "elasticsearch_v8": "ELASTICSEARCH_INDEX",
		"opensearch": "OPENSEARCH_INDEX", "qdrant": "QDRANT_COLLECTION",
		"milvus": "MILVUS_COLLECTION", "weaviate": "WEAVIATE_COLLECTION",
		"doris": "DORIS_TABLE_PREFIX", "tencent_vectordb": "TENCENT_VECTORDB_COLLECTION",
	} {
		t.Run(driver, func(t *testing.T) {
			stores := types.BuildEnvVectorStores(driver, func(key string) string {
				switch key {
				case field:
					return ""
				case "TENCENT_VECTORDB_ADDR", "TENCENT_VECTORDB_USERNAME", "TENCENT_VECTORDB_API_KEY":
					return "fixture"
				default:
					return example[key]
				}
			})
			require.Len(t, stores, 1)
			require.NoError(t, prepareStore(&stores[0]))
			ic := stores[0].IndexConfig
			require.NotEmpty(t, example[field])
			require.Contains(t, []string{ic.IndexName, ic.CollectionName, ic.CollectionPrefix}, example[field])
		})
	}
}
