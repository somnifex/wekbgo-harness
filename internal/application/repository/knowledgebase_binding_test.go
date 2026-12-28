package repository

import (
	"context"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"testing"
)

func TestKnowledgeBaseUpdatePreservesVectorStoreBinding(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.AutoMigrate(&types.KnowledgeBase{}))
	first, second := "0c10e11a-54af-42e6-a0f6-9024184a2530", "f5ae6acc-4118-404e-b491-2cf37e80544d"
	kb := &types.KnowledgeBase{ID: "a", Name: "original", VectorStoreID: &first}
	kb.EnsureDefaults()
	require.NoError(t, db.Create(kb).Error)
	kb.VectorStoreID = &second
	kb.Name = "updated"
	require.NoError(t, NewKnowledgeBaseRepository(db).UpdateKnowledgeBase(context.Background(), kb))
	var saved types.KnowledgeBase
	require.NoError(t, db.First(&saved, "id = ?", kb.ID).Error)
	require.Equal(t, first, *saved.VectorStoreID)
	require.Equal(t, kb.Name, saved.Name)
}
