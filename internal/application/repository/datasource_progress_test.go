package repository

import (
	"context"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestDataSourceClaimAndProgress(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	defer conn.Close()
	require.NoError(t, db.AutoMigrate(&types.DataSource{}, &types.SyncLog{}))
	sources, logs := NewDataSourceRepository(db), NewSyncLogRepository(db)
	ctx := context.Background()
	ds := &types.DataSource{ID: "source", KnowledgeBaseID: "kb", Name: "Drive", Type: types.ConnectorTypeWeComDrive, Status: types.DataSourceStatusActive, Config: types.JSON(`{"credentials":{"secret":"enc:v1:historical"}}`)}
	require.NoError(t, sources.Create(ctx, ds))
	ds.Name = "Changed"
	ds.Config = types.JSON(`{"credentials":{"secret":"overwrite"},"settings":{"key":1}}`)
	require.NoError(t, sources.Update(ctx, ds))
	ds, err = sources.FindByID(ctx, ds.ID)
	require.NoError(t, err)
	require.Contains(t, string(ds.Config), "enc:v1:historical")
	require.NotContains(t, string(ds.Config), "overwrite")
	l := &types.SyncLog{ID: "running", DataSourceID: ds.ID, StartedAt: time.Now(), Status: types.SyncLogStatusRunning}
	require.NoError(t, logs.Create(ctx, l))
	require.Equal(t, l.CreatedAt, l.UpdatedAt)
	failed := *l
	failed.Status = types.SyncLogStatusFailed
	claimed, err := logs.TouchRunningSync(ctx, l)
	require.NoError(t, err)
	require.True(t, claimed)
	closed, err := logs.FinishUnqueuedSync(ctx, &failed, ds)
	require.NoError(t, err)
	require.False(t, closed)
	l.ItemsTotal = 1
	ds.LastSyncCursor = types.JSON(`{"page":2}`)
	require.NoError(t, logs.SaveDriveProgress(ctx, ds, l, ds.Status, false))
	closed, err = logs.FinishUnqueuedSync(ctx, &failed, ds)
	require.NoError(t, err)
	require.False(t, closed)
	beforePause := *ds
	require.NoError(t, sources.UpdateStatus(ctx, ds.ID, types.DataSourceStatusPaused))
	l.ItemsTotal = 2
	require.ErrorIs(t, logs.SaveDriveProgress(ctx, ds, l, ds.Status, false), types.ErrDataSourceSettingsConflict)
	got, err := logs.FindByID(ctx, l.ID)
	require.NoError(t, err)
	require.Equal(t, 1, got.ItemsTotal)
	l = &types.SyncLog{ID: "next", DataSourceID: ds.ID, StartedAt: time.Now(), Status: types.SyncLogStatusRunning}
	require.NoError(t, logs.Create(ctx, l))
	l.Status = types.SyncLogStatusFailed
	closed, err = logs.FinishUnqueuedSync(ctx, l, &beforePause)
	require.NoError(t, err)
	require.True(t, closed)
	claimed, err = logs.TouchRunningSync(ctx, l)
	require.NoError(t, err)
	require.False(t, claimed)
	gotSource, err := sources.FindByID(ctx, ds.ID)
	require.NoError(t, err)
	require.Equal(t, types.DataSourceStatusPaused, gotSource.Status)
}
