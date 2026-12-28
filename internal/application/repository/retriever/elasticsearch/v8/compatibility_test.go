package v8

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestIndexRejectsWrongDimensionsBeforeBulk(t *testing.T) {
	repo, fake := newBulkTestRepository(t, "{}")
	err := repo.BatchSave(context.Background(), bulkTestIndexInfos(), map[string]any{"embedding": map[string][]float32{"src-1": {1, 2, 3}}})
	require.ErrorContains(t, err, "dimension mismatch")
	require.Zero(t, fake.calls)
	r := &elasticsearchRepository{}
	require.ErrorContains(t, r.checkMapping([]byte(`{"embedding":{"type":"dense_vector","index":false}}`)), "kNN")
}
