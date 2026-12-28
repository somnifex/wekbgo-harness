package milvus

import (
	"github.com/milvus-io/milvus/client/v2/entity"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestMilvusSchemaRequiresDimensionAndFilterFields(t *testing.T) {
	schema := &entity.Schema{Fields: []*entity.Field{entity.NewField().WithName(fieldEmbedding).WithDataType(entity.FieldTypeFloatVector).WithDim(512)}}
	require.ErrorContains(t, validateMilvusSchema(schema, 384), "dimension mismatch")
	require.ErrorContains(t, validateMilvusSchema(schema, 512), fieldKnowledgeBaseID)
}
