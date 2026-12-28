package service

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReplacementRetirementAtomic(t *testing.T) {
	ctx := context.Background()
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "files.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	s := knowledgeService{db: db}
	kb := &types.KnowledgeBase{ID: uuid.NewString()}
	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES (?, 'test','','')", kb.ID).Error)
	old, next := "local://kb/first.txt", "local://kb/second.txt"
	k := &types.Knowledge{ID: uuid.NewString(), KnowledgeBaseID: kb.ID, Type: "file", FilePath: old, ParseStatus: types.ParseStatusCompleted}
	require.NoError(t, db.Create(k).Error)
	replace := func(from, to string) (*retiredFile, error) {
		return s.replaceSource(ctx, kb, k.ID, from, map[string]any{"file_path": to})
	}
	require.NoError(t, db.Exec("CREATE TRIGGER block_retire BEFORE INSERT ON knowledge_retired_files BEGIN SELECT RAISE(ABORT,'retirement failure'); END").Error)
	_, err = replace(old, next)
	require.ErrorContains(t, err, "retirement failure")
	require.NoError(t, db.Exec("DROP TRIGGER block_retire").Error)
	job, err := replace(old, next)
	require.NoError(t, err)
	require.NotNil(t, job)
	require.Equal(t, old, job.Ref)
	_, err = replace(old, "local://kb/late.txt")
	require.Error(t, err)
	_, err = replace(next, old)
	require.NoError(t, err)
	require.NoError(t, s.releaseRetiredFile(ctx, *job))
	var count int64
	require.NoError(t, db.Model(&retiredFile{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
}
