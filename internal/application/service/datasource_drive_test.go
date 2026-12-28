package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

type driveProbe struct{ datasource.Connector }

func (driveProbe) Type() string { return types.ConnectorTypeWeComDrive }
func (driveProbe) ValidateCredentials(ctx context.Context, cfg *types.DataSourceConfig) error {
	if cfg.Credentials["bot_secret"] == "invalid" {
		return datasource.ErrInvalidCredentials
	}
	return nil
}
func (driveProbe) Validate(ctx context.Context, cfg *types.DataSourceConfig) error {
	if len(cfg.ResourceIDs) == 0 {
		return datasource.ErrInvalidConfig
	}
	return datasource.ErrRateLimited
}
func (driveProbe) FetchStream(ctx context.Context, cfg *types.DataSourceConfig, cur *types.SyncCursor, h datasource.StreamHandler) (*types.SyncCursor, error) {
	if cur == nil {
		datasource.RecordUnchangedItem(h)
		if err := h.Checkpoint(ctx, &types.SyncCursor{ConnectorCursor: map[string]any{"page": "2"}}); err != nil {
			return nil, err
		}
	}
	return nil, datasource.ErrRateLimited
}

type driveTags struct{ interfaces.KnowledgeTagService }

func (driveTags) FindOrCreateTagByName(context.Context, string, string) (*types.KnowledgeTag, error) {
	return nil, nil
}

func driveSetup(t *testing.T) (*DataSourceService, *types.DataSource, *types.SyncLog) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Microsecond)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{NowFunc: func() time.Time { return now }})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&types.DataSource{}, &types.SyncLog{}))
	s := &DataSourceService{dsRepo: repository.NewDataSourceRepository(db), syncLogRepo: repository.NewSyncLogRepository(db), connectorRegistry: datasource.NewConnectorRegistry(), tagService: driveTags{}}
	require.NoError(t, s.connectorRegistry.Register(driveProbe{}))
	ctx := context.Background()
	ds := &types.DataSource{ID: "drive", Name: "Source", KnowledgeBaseID: "kb", Type: types.ConnectorTypeWeComDrive, Status: types.DataSourceStatusActive, SyncMode: types.SyncModeFull, Config: types.JSON(`{"credentials":{"bot_id":"old","bot_secret":"key"},"resource_ids":["space:a"],"settings":{"wecom_names":{"space:a":{"name":"A"}}}}`), LastSyncCursor: types.JSON(`{"connector_cursor":{"sync_log_id":"earlier"}}`)}
	require.NoError(t, s.dsRepo.Create(ctx, ds))
	log := &types.SyncLog{ID: "log", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning, StartedAt: time.Now()}
	require.NoError(t, s.syncLogRepo.Create(ctx, log))
	return s, ds, log
}

func TestDriveFirstCredentialRetry(t *testing.T) {
	s, _, _ := driveSetup(t)
	ctx := t.Context()
	draft := &types.DataSource{
		ID: "empty", KnowledgeBaseID: "kb", Name: "Draft", Type: types.ConnectorTypeWeComDrive,
		Status: types.DataSourceStatusPaused, Config: types.JSON(`{"settings":{},"resource_ids":[]}`),
	}
	require.NoError(t, s.dsRepo.Create(ctx, draft))
	credentials := map[string]any{"bot_id": "new", "bot_secret": "invalid"}
	_, err := s.UpdateDataSourceCredentials(ctx, draft.ID, credentials, draft.UpdatedAt)
	require.ErrorIs(t, err, datasource.ErrInvalidCredentials)
	credentials["bot_secret"] = "valid"
	saved, err := s.UpdateDataSourceCredentials(ctx, draft.ID, credentials, draft.UpdatedAt)
	require.NoError(t, err)
	require.True(t, saved.UpdatedAt.After(draft.UpdatedAt))
	current, err := s.GetDataSource(ctx, draft.ID)
	require.NoError(t, err)
	require.True(t, saved.UpdatedAt.Equal(current.UpdatedAt))
	require.Equal(t, types.DataSourceStatusPaused, current.Status)
	require.NoError(t, s.ClearDataSourceCredentials(ctx, draft.ID, saved.UpdatedAt))
}

func TestDriveResetBeforeCredentialFailure(t *testing.T) {
	s, ds, log := driveSetup(t)
	ctx := context.Background()
	_, err := s.UpdateDataSourceCredentials(ctx, ds.ID, map[string]any{"bot_id": "new", "bot_secret": "invalid"}, ds.UpdatedAt)
	require.ErrorIs(t, err, datasource.ErrInvalidCredentials)
	next, err := s.dsRepo.FindByID(ctx, ds.ID)
	require.NoError(t, err)
	require.Equal(t, types.DataSourceStatusPaused, next.Status)
	require.Empty(t, next.LastSyncCursor)
	cfg, err := next.StoredConfig()
	require.NoError(t, err)
	require.Empty(t, cfg.ResourceIDs)
	require.Empty(t, cfg.Settings["wecom_names"])
	old, err := s.syncLogRepo.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.Equal(t, types.SyncLogStatusCanceled, old.Status)
	require.ErrorIs(t, s.ResumeDataSource(ctx, ds.ID), datasource.ErrInvalidConfig)
}
func TestDriveRateLimitRetryPreservesStatsAndStatus(t *testing.T) {
	s, ds, log := driveSetup(t)
	ctx := context.Background()
	require.ErrorIs(t, s.ValidateConnection(ctx, ds.ID), datasource.ErrRateLimited)
	for attempt := 0; attempt <= 1; attempt++ {
		config, err := ds.ConnectorConfig()
		require.NoError(t, err)
		err = s.processSyncStreaming(types.WithTaskRetryMetadata(ctx, attempt, 1), driveProbe{}, ds, log, config, types.DataSourceSyncPayload{}, false)
		require.ErrorIs(t, err, datasource.ErrRateLimited)
		ds, err = s.dsRepo.FindByID(ctx, ds.ID)
		require.NoError(t, err)
		require.Equal(t, types.DataSourceStatusActive, ds.Status)
		log, err = s.syncLogRepo.FindByID(ctx, log.ID)
		require.NoError(t, err)
		require.Equal(t, 1, log.ItemsSkipped)
		if attempt == 0 {
			require.Equal(t, types.SyncLogStatusRunning, log.Status)
		} else {
			require.Equal(t, types.SyncLogStatusFailed, log.Status)
		}
	}
}
func TestDriveRejectedItemStopsOnPause(t *testing.T) {
	s, ds, log := driveSetup(t)
	ctx := context.Background()
	h := streamSyncHandler{svc: s, ds: ds, syncLog: log, result: &types.SyncResult{}}
	item := types.FetchedItem{Title: "empty", Metadata: map[string]string{"error": "missing content"}}
	require.ErrorIs(t, h.Emit(ctx, item), datasource.ErrItemIngestFailed)
	require.NoError(t, s.dsRepo.UpdateStatus(ctx, ds.ID, types.DataSourceStatusPaused))
	require.ErrorIs(t, h.Emit(ctx, item), types.ErrDataSourceSettingsConflict)
	require.Equal(t, 1, h.result.Failed)
}

type availableDrive struct{ driveProbe }

func (availableDrive) Validate(context.Context, *types.DataSourceConfig) error { return nil }

type readOnlySourceRepo struct {
	interfaces.DataSourceRepository
}

func (readOnlySourceRepo) Update(context.Context, *types.DataSource) error {
	return errors.New("read-only database")
}

func TestScheduleRestoredOnlyAfterValidationSaved(t *testing.T) {
	s, ds, _ := driveSetup(t)
	ctx := t.Context()
	ds.SyncSchedule = "0 0 0 1 1 *"
	ds.Status = types.DataSourceStatusError
	require.NoError(t, s.dsRepo.Update(ctx, ds))
	require.NoError(t, s.connectorRegistry.Register(availableDrive{}))
	s.scheduler = datasource.NewScheduler(s.dsRepo, s.syncLogRepo, nil)
	defer s.scheduler.Stop()
	original := s.dsRepo
	s.dsRepo = readOnlySourceRepo{original}
	require.ErrorContains(t, s.ValidateConnection(ctx, ds.ID), "read-only database")
	require.Zero(t, s.scheduler.EntryCount())
	s.dsRepo = original
	require.NoError(t, s.ValidateConnection(ctx, ds.ID))
	require.Equal(t, 1, s.scheduler.EntryCount())
	got, err := s.GetDataSource(ctx, ds.ID)
	require.NoError(t, err)
	require.Equal(t, types.DataSourceStatusActive, got.Status)
}

func TestUnqueuedSyncDeliverySkipsSource(t *testing.T) {
	s, ds, log := driveSetup(t)
	ctx := t.Context()
	log.Status = types.SyncLogStatusFailed
	closed, err := s.syncLogRepo.FinishUnqueuedSync(ctx, log, ds)
	require.NoError(t, err)
	require.True(t, closed)
	payload, err := json.Marshal(types.DataSourceSyncPayload{DataSourceID: ds.ID, SyncLogID: log.ID})
	require.NoError(t, err)
	// A terminal delivery must return before looking up the source or fetching a page.
	s.dsRepo = nil
	require.NoError(t, s.ProcessSync(ctx, asynq.NewTask(types.TypeDataSourceSync, payload)))
}

type earlyDriveFailure struct {
	driveProbe
	starts []*types.SyncCursor
}

func (p *earlyDriveFailure) FetchStream(_ context.Context, _ *types.DataSourceConfig, cur *types.SyncCursor, _ datasource.StreamHandler) (*types.SyncCursor, error) {
	p.starts = append(p.starts, cur)
	return nil, datasource.ErrRateLimited
}

func TestDriveFullRetryWithoutCheckpoint(t *testing.T) {
	s, ds, log := driveSetup(t)
	probe := &earlyDriveFailure{}
	for attempt := 0; attempt <= 1; attempt++ {
		ctx := types.WithTaskRetryMetadata(t.Context(), attempt, 1)
		cfg, err := ds.ConnectorConfig()
		require.NoError(t, err)
		err = s.processSyncStreaming(ctx, probe, ds, log, cfg, types.DataSourceSyncPayload{ForceFull: true}, false)
		require.ErrorIs(t, err, datasource.ErrRateLimited)
		ds, err = s.GetDataSource(ctx, ds.ID)
		require.NoError(t, err)
		log, err = s.syncLogRepo.FindByID(ctx, log.ID)
		require.NoError(t, err)
	}
	require.Equal(t, []*types.SyncCursor{nil, nil}, probe.starts)
}

func TestDriveCheckpointDoesNotMarkCompletedCursor(t *testing.T) {
	s, ds, log := driveSetup(t)
	h := streamSyncHandler{svc: s, ds: ds, syncLog: log, result: &types.SyncResult{Total: 1}}
	cursor := &types.SyncCursor{LastSchemaHash: "scope", ConnectorCursor: map[string]any{"drive": "page1"}}
	require.NoError(t, h.Checkpoint(t.Context(), cursor))
	current, err := s.GetDataSource(t.Context(), ds.ID)
	require.NoError(t, err)
	saved, err := current.ParseSyncCursor()
	require.NoError(t, err)
	require.Equal(t, log.ID, saved.ConnectorCursor["sync_log_id"])
	require.Equal(t, "page1", saved.ConnectorCursor["drive"])
	cursor.ConnectorCursor["drive"] = "fingerprints"
	next := streamSyncHandler{syncLog: &types.SyncLog{ID: "next"}}
	start, err := next.resumeDrive(cursor, false)
	require.NoError(t, err)
	require.Same(t, cursor, start)
	start, err = next.resumeDrive(saved, false)
	require.NoError(t, err)
	require.Nil(t, start)
}

func TestDriveConflictKeepsCommittedProgress(t *testing.T) {
	for _, phase := range []string{"finish", "cooldown"} {
		t.Run(phase, func(t *testing.T) {
			s, ds, log := driveSetup(t)
			ctx := t.Context()
			result := &types.SyncResult{Total: 1, Skipped: 1}
			h := streamSyncHandler{svc: s, ds: ds, syncLog: log, result: result}
			require.NoError(t, h.Checkpoint(ctx, &types.SyncCursor{ConnectorCursor: map[string]any{"page": "2"}}))
			checkpoint := ds.LastSyncCursor
			result.Total, result.Skipped = 2, 2
			ds.LastSyncCursor = types.JSON(`{"page":3}`)
			if phase == "finish" {
				edited := *ds
				edited.SyncSchedule = "0 0 12 * * *"
				require.NoError(t, s.dsRepo.Update(ctx, &edited))
				raw, err := result.ToJSON()
				require.NoError(t, err)
				require.NoError(t, s.updateSyncRunResult(ctx, ds, log, result, raw, types.SyncLogStatusSuccess, "", false))
			} else {
				require.NoError(t, s.dsRepo.UpdateStatus(ctx, ds.ID, types.DataSourceStatusPaused))
				require.NoError(t, h.driveFailure(ctx, datasource.ErrRateLimited, false))
			}
			stored, err := s.syncLogRepo.FindByID(ctx, log.ID)
			require.NoError(t, err)
			require.Equal(t, types.SyncLogStatusCanceled, stored.Status)
			require.NotNil(t, stored.FinishedAt)
			require.Equal(t, 1, stored.ItemsTotal)
			require.Equal(t, 1, stored.ItemsSkipped)
			progress, err := stored.ParseResult()
			require.NoError(t, err)
			require.Equal(t, 1, progress.Total)
			current, err := s.GetDataSource(ctx, ds.ID)
			require.NoError(t, err)
			require.JSONEq(t, string(checkpoint), string(current.LastSyncCursor))
		})
	}
}

func TestDriveEditDuringSync(t *testing.T) {
	for _, mode := range []string{"update", "patch"} {
		t.Run(mode, func(t *testing.T) { testDriveEditDuringSync(t, mode) })
	}
}

func testDriveEditDuringSync(t *testing.T, mode string) {
	s, ds, log := driveSetup(t)
	ctx := t.Context()
	edited := *ds
	edited.SyncSchedule = "0 0 12 * * *"
	var saved *types.DataSource
	var err error
	if mode == "patch" {
		saved, err = s.PatchDataSourceSyncSettings(ctx, ds, &edited, []string{"sync_schedule"})
	} else {
		saved, err = s.UpdateDataSource(ctx, &edited)
	}
	require.NoError(t, err)
	require.Equal(t, edited.SyncSchedule, saved.SyncSchedule)
	require.True(t, saved.UpdatedAt.After(ds.UpdatedAt))
	_, err = s.UpdateDataSourceCredentials(ctx, ds.ID, map[string]any{"bot_id": "new", "bot_secret": "invalid"}, ds.UpdatedAt)
	require.ErrorIs(t, err, types.ErrDataSourceSettingsConflict)
	require.ErrorIs(t, s.ClearDataSourceCredentials(ctx, ds.ID, ds.UpdatedAt), types.ErrDataSourceSettingsConflict)
	h := streamSyncHandler{svc: s, ds: ds, syncLog: log, result: &types.SyncResult{Total: 1}}
	err = h.Checkpoint(ctx, &types.SyncCursor{ConnectorCursor: map[string]any{"page": "2"}})
	require.ErrorIs(t, err, types.ErrDataSourceSettingsConflict)
	current, err := s.GetDataSource(ctx, ds.ID)
	require.NoError(t, err)
	require.Equal(t, edited.SyncSchedule, current.SyncSchedule)
	require.JSONEq(t, string(edited.LastSyncCursor), string(current.LastSyncCursor))
	stored, err := s.syncLogRepo.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.Zero(t, stored.ItemsTotal)
}
