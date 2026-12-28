package repository

import (
	"context"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"testing"
)

func TestDocumentSource(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, e)
	require.NoError(t, db.AutoMigrate(&types.Knowledge{}))
	repo := NewKnowledgeRepository(db)
	for _, r := range [][]string{{"page", "url", "html", "web", "kb", "completed"}, {"remote", "file_url", "pdf", "web", "kb", "completed"}, {"upload", "file", "pdf", "web", "kb", "completed"}, {"other", "file_url", "pdf", "web", "other", "completed"}, {"gone", "file_url", "pdf", "web", "kb", "deleting"}} {
		require.NoError(t, db.Create(&types.Knowledge{ID: r[0], Type: r[1], FileType: r[2], Channel: r[3], KnowledgeBaseID: r[4], ParseStatus: r[5]}).Error)
	}
	for _, tc := range []struct {
		s, f string
		want []string
	}{{"url", "", []string{"page", "remote"}}, {"url", "pdf", []string{"remote"}}, {"", "url", []string{"page"}}, {"web", "", []string{"page", "remote", "upload"}}} {
		rows, total, e := repo.ListPagedKnowledgeByKnowledgeBaseID(context.Background(), "kb", &types.Pagination{Page: 1, PageSize: 10}, types.KnowledgeListFilter{Source: tc.s, FileType: tc.f})
		require.NoError(t, e)
		var ids []string
		for _, v := range rows {
			ids = append(ids, v.ID)
		}
		require.ElementsMatch(t, tc.want, ids)
		require.Equal(t, int64(len(tc.want)), total)
	}
}
