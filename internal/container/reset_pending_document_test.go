package container

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRestartDocumentOwnership(t *testing.T) {
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "tasks.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES ('kb','test','','')").Error)
	now := time.Now().UTC()
	for id, key := range map[string]string{"current": "kb/0", "other": "other/0", "old": "kb/1"} {
		doc := types.Knowledge{ID: id, KnowledgeBaseID: "kb", Title: id, Type: "file", ParseStatus: types.ParseStatusFinalizing, SummaryStatus: types.SummaryStatusProcessing, PendingSubtasksCount: 1}
		require.NoError(t, db.Create(&doc).Error)
		require.NoError(t, db.Create(&types.TaskPendingOp{Scope: types.TaskScopeDocument, ScopeID: id, TaskType: types.TypeSummaryGeneration, DedupKey: key, Op: "running", ClaimEpoch: 3, ClaimedAt: &now, EnqueuedAt: now, Payload: []byte("{}")}).Error)
	}
	t.Setenv("REDIS_ADDR", "redis:6379")
	resetPendingTasks(db)
	var active int64
	require.NoError(t, db.Model(&types.TaskPendingOp{}).Where("op='running' AND claimed_at IS NOT NULL").Count(&active).Error)
	require.EqualValues(t, 3, active)
	t.Setenv("REDIS_ADDR", "")
	resetPendingTasks(db)
	resetPendingTasks(db)
	var current types.Knowledge
	require.NoError(t, db.Take(&current, "id='current'").Error)
	require.Equal(t, types.ParseStatusFinalizing, current.ParseStatus)
	require.Equal(t, types.SummaryStatusProcessing, current.SummaryStatus)
	require.Equal(t, 1, current.PendingSubtasksCount)
	var job types.TaskPendingOp
	require.NoError(t, db.Take(&job, "scope_id='current'").Error)
	require.Equal(t, "ready", job.Op)
	require.Nil(t, job.ClaimedAt)
	require.EqualValues(t, 3, job.ClaimEpoch)
	require.NoError(t, db.Model(&types.Knowledge{}).Where("parse_status='failed' AND summary_status='failed'").Count(&active).Error)
	require.EqualValues(t, 2, active)
}
