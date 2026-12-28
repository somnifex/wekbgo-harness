package service

import (
	"context"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"path/filepath"
	"testing"
	"time"
)

func TestWikiFinalizeLeaseBudget(t *testing.T) {
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "final.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	queue := repository.NewTaskPendingOpsRepository(db)
	ctx := context.Background()
	require.NoError(t, queue.Enqueue(ctx, &types.TaskPendingOp{TaskType: wikiFinalizeTaskType, Scope: wikiTaskScope, ScopeID: "kb", Op: wikiFinalizeOpChange, Payload: []byte("{}")}))
	claim := func() *wikiFinalizeClaim {
		rows, err := queue.ClaimBatch(ctx, wikiFinalizeTaskType, wikiTaskScope, "kb", 10, time.Now().UTC().Add(-time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return &wikiFinalizeClaim{rows: rows, changes: rows, store: queue.(wikiStore)}
	}
	first := claim()
	require.NoError(t, first.reserve(ctx))
	require.NoError(t, first.release(ctx))
	second := claim()
	require.ErrorIs(t, first.reserve(ctx), repository.ErrClaimLost)
	require.NoError(t, second.reserve(ctx))
	require.NoError(t, second.reserve(ctx))
	require.ErrorIs(t, second.reserve(ctx), errWikiBudget)
	require.NoError(t, second.finish(ctx, nil))
}
