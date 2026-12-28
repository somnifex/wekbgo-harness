package repository

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// Exercise the installation schema and the repository queries together. PostgreSQL
// uses an isolated schema on a disposable database supplied via a URL.
func TestUTCWorkflow(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			cfg := func() *gorm.Config { return &gorm.Config{NowFunc: func() time.Time { return time.Now().UTC() }} }
			var open func(bool) *gorm.DB
			if dialect == "sqlite" {
				path := filepath.Join(t.TempDir(), "time.db")
				open = func(init bool) *gorm.DB {
					db, closeDB, err := database.OpenSQLite(path, false, init, cfg())
					require.NoError(t, err)
					t.Cleanup(func() { require.NoError(t, closeDB()) })
					return db
				}
			} else {
				raw := os.Getenv("WEKBGO_SCHEMA_TEST_POSTGRES_DSN")
				if raw == "" {
					t.Skip("requires a disposable PostgreSQL URL")
				}
				uri, err := url.Parse(raw)
				require.NoError(t, err)
				schema := "utc_" + uuid.NewString()[:8]
				q := uri.Query()
				q.Set("search_path", schema+",public")
				q.Set("timezone", "UTC")
				uri.RawQuery = q.Encode()
				db, err := gorm.Open(postgres.Open(uri.String()), cfg())
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { require.NoError(t, pool.Close()) })
				require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
				t.Cleanup(func() { require.NoError(t, db.Exec("DROP SCHEMA "+schema+" CASCADE").Error) })
				open = func(init bool) *gorm.DB {
					require.NoError(t, database.PrepareSchema(uri.String(), init))
					return db
				}
			}
			db := open(true)
			if dialect == "sqlite" {
				require.NoError(t, db.Exec("ALTER TABLE wekbgo_schema DROP COLUMN utc_times").Error)
			}
			leases := map[string]string{"east": "2026-01-02T01:00:00+08:00", "west": "2026-01-01T23:00:00-05:00"}
			for key, at := range leases {
				op := &types.TaskPendingOp{TaskType: "wiki:ingest", Scope: "knowledge_base", ScopeID: "kb", Op: "ingest", DedupKey: key}
				require.NoError(t, NewTaskPendingOpsRepository(db).Enqueue(t.Context(), op))
				require.NoError(t, db.Exec("UPDATE task_pending_ops SET claimed_at=? WHERE id=?", at, op.ID).Error)
			}
			require.NoError(t, db.Exec(`INSERT INTO data_sources(id,knowledge_base_id,name,type,last_sync_at) VALUES ('drive','kb','Drive','drive','2026-01-02 09:30:00')`).Error)
			read := func() []string {
				var times []string
				require.NoError(t, db.Raw("SELECT CAST(claimed_at AS TEXT) FROM task_pending_ops ORDER BY dedup_key").Scan(&times).Error)
				return times
			}
			before := read()
			db = open(false)
			require.Equal(t, before, read())
			db = open(true)
			migrated := read()
			if dialect == "sqlite" {
				require.Equal(t, []string{"2026-01-01 17:00:00+00:00", "2026-01-02 04:00:00+00:00"}, migrated)
			}
			db = open(true)
			require.Equal(t, migrated, read())
			var legacy string
			require.NoError(t, db.Raw("SELECT CAST(last_sync_at AS TEXT) FROM data_sources WHERE id='drive'").Row().Scan(&legacy))
			require.Equal(t, "2026-01-02 09:30:00", legacy)
			ctx := t.Context()
			queue := &taskPendingOpsRepository{db}
			for key, at := range leases {
				cutoff, err := time.Parse(time.RFC3339, at)
				require.NoError(t, err)
				for _, delta := range []time.Duration{-time.Microsecond, 0, time.Microsecond} {
					rows, err := queue.ClaimKnowledge(ctx, "wiki:ingest", "knowledge_base", "kb", key, cutoff.Add(delta))
					require.NoError(t, err)
					if delta <= 0 {
						require.Empty(t, rows, key)
					} else {
						require.Len(t, rows, 1, key)
					}
				}
			}
			checkUTCRoundTrip(t, db)
			checkDriveRevision(t, db)
		})
	}
}

func checkDriveRevision(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx := t.Context()
	fixed := time.Date(2026, 1, 1, 8, 0, 0, 123456789, time.FixedZone("east", 8*3600))
	db = db.Session(&gorm.Session{NowFunc: func() time.Time { return fixed }})
	sources, logs := NewDataSourceRepository(db), NewSyncLogRepository(db)
	ds := &types.DataSource{
		ID: "revision", KnowledgeBaseID: "kb", Name: "Drive", Type: types.ConnectorTypeWeComDrive,
		Status: types.DataSourceStatusActive, Config: types.JSON(`{"resource_ids":["space:a"]}`),
	}
	require.NoError(t, sources.Create(ctx, ds))
	original, err := sources.FindByID(ctx, ds.ID)
	require.NoError(t, err)
	require.True(t, ds.UpdatedAt.Equal(original.UpdatedAt))
	log := &types.SyncLog{ID: "revision-log", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning, StartedAt: fixed.UTC()}
	require.NoError(t, logs.Create(ctx, log))
	original.LastSyncCursor = types.JSON(`{"page":1}`)
	log.ItemsTotal = 1
	require.NoError(t, logs.SaveDriveProgress(ctx, original, log, original.Status, false))
	ds.SyncSchedule = "0 0 12 * * *"
	require.NoError(t, sources.PatchSyncSettings(ctx, ds, ds.Config, []string{"sync_schedule"}))
	require.ErrorIs(t, sources.Update(ctx, original), types.ErrDataSourceSettingsConflict)
	require.ErrorIs(t, sources.PatchSyncSettings(ctx, original, original.Config, []string{"sync_schedule"}), types.ErrDataSourceSettingsConflict)
	original.LastSyncCursor = types.JSON(`{"page":2}`)
	log.ItemsTotal = 2
	require.ErrorIs(t, logs.SaveDriveProgress(ctx, original, log, original.Status, false), types.ErrDataSourceSettingsConflict)
	stored, err := logs.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.Equal(t, 1, stored.ItemsTotal)
	current, err := sources.FindByID(ctx, ds.ID)
	require.NoError(t, err)
	require.Equal(t, ds.SyncSchedule, current.SyncSchedule)
	require.JSONEq(t, `{"page":1}`, string(current.LastSyncCursor))
}

func checkUTCRoundTrip(t *testing.T, db *gorm.DB) {
	ctx := t.Context()
	local := time.Date(2025, 1, 1, 2, 0, 0, 123456000, time.FixedZone("east", 8*3600))
	sources, logs := NewDataSourceRepository(db), NewSyncLogRepository(db)
	ds, err := sources.FindByID(ctx, "drive")
	require.NoError(t, err)
	ds.LastSyncAt = &local
	require.NoError(t, sources.UpdateSyncState(ctx, ds))
	ds, err = sources.FindByID(ctx, "drive")
	require.NoError(t, err)
	require.NotNil(t, ds.LastSyncAt)
	require.Equal(t, local.UTC(), ds.LastSyncAt.UTC())
	log := &types.SyncLog{ID: "sync", DataSourceID: ds.ID, Status: types.SyncLogStatusRunning, StartedAt: local}
	require.NoError(t, logs.Create(ctx, log))
	log, err = logs.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.Nil(t, log.FinishedAt)
	require.Equal(t, local.UTC(), log.StartedAt.UTC())
	late := *log
	late.Status = types.SyncLogStatusFailed
	claimed, err := logs.TouchRunningSync(ctx, log)
	require.NoError(t, err)
	require.True(t, claimed)
	reloaded, err := logs.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.True(t, reloaded.UpdatedAt.Equal(log.UpdatedAt))
	closed, err := logs.FinishUnqueuedSync(ctx, &late, ds)
	require.NoError(t, err)
	require.False(t, closed)
	end := local.Add(time.Minute)
	log.FinishedAt = &end
	require.NoError(t, logs.UpdateResult(ctx, log))
	log, err = logs.FindByID(ctx, log.ID)
	require.NoError(t, err)
	require.NotNil(t, log.FinishedAt)
	require.Equal(t, end.UTC(), log.FinishedAt.UTC())
	for _, stamp := range []time.Time{*ds.LastSyncAt, log.StartedAt, *log.FinishedAt} {
		_, offset := stamp.Zone()
		require.Zero(t, offset)
	}

	start := time.Now().UTC().Truncate(time.Microsecond)
	backends, resources := NewStorageBackendRepository(db), NewResourceRepository(db)
	b := &types.StorageBackend{Name: "Test", Provider: "local"}
	require.NoError(t, backends.Create(ctx, b))
	r := &types.StoredResource{StorageBackendID: b.ID, Provider: "local", Handle: "test", LocationHash: "test", PhysicalPath: "test", ContentHash: "same"}
	require.NoError(t, resources.Create(ctx, r))
	older := &types.StoredResource{StorageBackendID: b.ID, Provider: "local", Handle: "older", LocationHash: "older", PhysicalPath: "older", ContentHash: "same", CreatedAt: local.UTC()}
	require.NoError(t, resources.Create(ctx, older))
	for _, item := range []*types.StoredResource{older, r} {
		first, err := resources.GetActiveByContentHash(ctx, b.ID, "same")
		require.NoError(t, err)
		require.NotNil(t, first)
		require.Equal(t, item.ID, first.ID)
		require.NoError(t, resources.MarkDeleted(ctx, first.ID))
	}
	require.NoError(t, backends.Delete(ctx, b.ID))
	require.NoError(t, db.Unscoped().First(b).Error)
	require.NoError(t, db.Unscoped().First(r).Error)
	for _, stamp := range []time.Time{b.CreatedAt, b.DeletedAt.Time, r.CreatedAt, r.DeletedAt.Time} {
		require.False(t, stamp.Before(start))
		require.False(t, stamp.After(time.Now().UTC()))
	}

	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES('kb','UTC','','')").Error)
	pages := NewWikiPageRepository(db)
	page := &types.WikiPage{ID: "page", KnowledgeBaseID: "kb", Slug: "sample", Version: 1}
	require.NoError(t, pages.Create(ctx, page))
	stale := *page
	dead := NewTaskDeadLetterRepository(db)
	for _, stamp := range []time.Time{local, {}} {
		page.UpdatedAt = stamp
		require.NoError(t, pages.Update(ctx, page))
		got, err := pages.GetBySlug(ctx, "kb", "sample")
		require.NoError(t, err)
		letter := &types.TaskDeadLetter{TaskType: "wiki:ingest", FailedAt: stamp}
		require.NoError(t, dead.Insert(ctx, letter))
		var stored types.TaskDeadLetter
		require.NoError(t, db.First(&stored, letter.ID).Error)
		for _, actual := range []time.Time{got.UpdatedAt, stored.FailedAt} {
			if stamp.IsZero() {
				require.False(t, actual.Before(start))
				require.False(t, actual.After(time.Now()))
			} else {
				require.Equal(t, stamp.UTC(), actual.UTC())
			}
		}
	}
	require.ErrorIs(t, pages.Update(ctx, &stale), ErrWikiPageConflict)
}
