package repository

import (
	"context"
	"errors"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
)

// DataSourceRepository provides data access for data sources
type DataSourceRepository struct {
	db *gorm.DB
}

// NewDataSourceRepository creates a new data source repository
func NewDataSourceRepository(db *gorm.DB) interfaces.DataSourceRepository {
	return &DataSourceRepository{db: db}
}

// Create inserts a new data source record
func (r *DataSourceRepository) Create(ctx context.Context, ds *types.DataSource) error {
	if ds == nil {
		return errors.New("data source is nil")
	}
	// GORM treats false as the zero value of bool. For a field tagged
	// default:true it replaces both the INSERT value and the in-memory field
	// with true, so a caller-selected false would be lost. Capture it, force
	// the column write, then restore the struct so Create's return value (and
	// the HTTP 201 body) match the database.
	syncDeletions := ds.SyncDeletions
	// Match PostgreSQL precision so the creation response can be used for the next edit.
	ds.UpdatedAt = r.db.NowFunc().UTC().Truncate(time.Microsecond)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(ds).Error; err != nil {
			return err
		}
		return tx.Model(&types.DataSource{}).
			Where("id = ?", ds.ID).
			UpdateColumn("sync_deletions", syncDeletions).Error
	})
	ds.SyncDeletions = syncDeletions
	return err
}

// FindByID retrieves a data source by ID
func (r *DataSourceRepository) FindByID(ctx context.Context, id string) (*types.DataSource, error) {
	if id == "" {
		return nil, errors.New("id is empty")
	}
	var ds types.DataSource
	if err := r.db.WithContext(ctx).
		Where("id = ?", id).
		Where("deleted_at IS NULL").
		First(&ds).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, datasource.ErrDataSourceNotFound
		}
		return nil, err
	}
	return &ds, nil
}

// FindByKnowledgeBase lists all data sources for a knowledge base
func (r *DataSourceRepository) FindByKnowledgeBase(ctx context.Context, kbID string) ([]*types.DataSource, error) {
	if kbID == "" {
		return nil, errors.New("knowledge base id is empty")
	}
	var dataSources []*types.DataSource
	if err := r.db.WithContext(ctx).
		Where("knowledge_base_id = ?", kbID).
		Where("deleted_at IS NULL").
		Order("created_at DESC").
		Find(&dataSources).Error; err != nil {
		return nil, err
	}
	return dataSources, nil
}

func withConfig(query *gorm.DB, config types.JSON) *gorm.DB {
	if len(config) == 0 {
		return query.Where("config IS NULL")
	}
	return query.Where("config = ?", config)
}
func dataSourceWrite(result *gorm.DB) error {
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return types.ErrDataSourceSettingsConflict
	}
	return nil
}

// Workers use updated_at as a revision, even when two writes share a clock tick.
func nextSyncRevision(now, previous time.Time) time.Time {
	now = now.UTC().Truncate(time.Microsecond)
	if !now.After(previous) {
		return previous.UTC().Truncate(time.Microsecond).Add(time.Microsecond)
	}
	return now
}

// Update cannot overwrite credentials, progress or source identity. Use dedicated
// conditional writes for those fields. A changed config invalidates stale validation.
func (r *DataSourceRepository) Update(ctx context.Context, ds *types.DataSource) error {
	if ds == nil || ds.ID == "" {
		return datasource.ErrDataSourceInvalid
	}
	stored, err := r.FindByID(ctx, ds.ID)
	if err != nil {
		return err
	}
	if !ds.UpdatedAt.IsZero() && !ds.UpdatedAt.Equal(stored.UpdatedAt) {
		return types.ErrDataSourceSettingsConflict
	}
	cfg, err := types.PreserveDataSourceCredentials(stored.Config, ds.Config)
	if err != nil {
		return err
	}
	ds.Config = cfg
	values := map[string]any{"sync_deletions": ds.SyncDeletions, "sync_schedule": ds.SyncSchedule, "config": cfg}
	values["updated_at"] = nextSyncRevision(r.db.NowFunc(), stored.UpdatedAt)
	if ds.Name != "" {
		values["name"] = ds.Name
	}
	if ds.SyncMode != "" {
		values["sync_mode"] = ds.SyncMode
	}
	if ds.ConflictStrategy != "" {
		values["conflict_strategy"] = ds.ConflictStrategy
	}
	if ds.SyncLogRetentionDays > 0 {
		values["sync_log_retention_days"] = ds.SyncLogRetentionDays
	}
	if ds.Status != "" {
		values["status"] = ds.Status
		values["error_message"] = ds.ErrorMessage
	}
	query := r.db.WithContext(ctx).Model(&types.DataSource{}).Where("id = ? AND updated_at = ?", ds.ID, stored.UpdatedAt)
	return dataSourceWrite(withConfig(query, stored.Config).Updates(values))
}

func (r *DataSourceRepository) ReplaceConfig(ctx context.Context, before, after *types.DataSource, reset bool) error {
	if before == nil || after == nil || before.ID == "" || before.ID != after.ID {
		return datasource.ErrDataSourceInvalid
	}
	revision := nextSyncRevision(r.db.NowFunc(), before.UpdatedAt)
	values := map[string]any{"config": after.Config, "updated_at": revision}
	if reset {
		values["status"] = types.DataSourceStatusPaused
		values["last_sync_cursor"] = nil
		values["last_sync_result"] = nil
		values["error_message"] = ""
	}
	query := r.db.WithContext(ctx).Model(&types.DataSource{}).Where("id = ? AND status = ? AND updated_at = ?", before.ID, before.Status, before.UpdatedAt)
	if err := dataSourceWrite(withConfig(query, before.Config).Updates(values)); err != nil {
		return err
	}
	after.UpdatedAt = revision
	return nil
}

func (r *DataSourceRepository) UpdateStatus(ctx context.Context, id, status string) error {
	if id == "" {
		return errors.New("data source id is empty")
	}
	return r.db.WithContext(ctx).
		Model(&types.DataSource{}).
		Where("id = ?", id).
		UpdateColumns(map[string]interface{}{
			"status":     status,
			"updated_at": time.Now().UTC(),
		}).Error
}

// UpdateSyncState updates only fields managed by sync execution. GORM's
// Updates(struct) skips zero values, so use a map here to persist cleared error
// messages without broadening the generic Update method.
func (r *DataSourceRepository) UpdateSyncState(ctx context.Context, ds *types.DataSource) error {
	if ds == nil {
		return errors.New("data source is nil")
	}
	if ds.ID == "" {
		return errors.New("data source id is empty")
	}
	// Only an explicit pause or resume may cross the paused boundary.
	// Evaluate against the stored status in the update itself, so a worker's
	// snapshot cannot undo a pause or resume that happened during fetching.
	status := gorm.Expr("CASE WHEN status = ? OR ? = ? THEN status ELSE ? END",
		types.DataSourceStatusPaused, ds.Status, types.DataSourceStatusPaused, ds.Status)
	if err := r.db.WithContext(ctx).
		Model(&types.DataSource{}).
		Where("id = ?", ds.ID).
		Updates(map[string]interface{}{
			"status":           status,
			"last_sync_at":     syncTimeUTC(ds.LastSyncAt),
			"last_sync_cursor": ds.LastSyncCursor,
			"last_sync_result": ds.LastSyncResult,
			"error_message":    ds.ErrorMessage,
			"updated_at":       time.Now().UTC(),
		}).Error; err != nil {
		return err
	}
	return nil
}

// Delete performs a soft delete
func (r *DataSourceRepository) Delete(ctx context.Context, id string) error {
	if id == "" {
		return errors.New("id is empty")
	}
	if err := r.db.WithContext(ctx).
		Where("id = ?", id).
		Delete(&types.DataSource{}).Error; err != nil {
		return err
	}
	return nil
}

// FindActive retrieves all active data sources (used for scheduling)
func (r *DataSourceRepository) FindActive(ctx context.Context) ([]*types.DataSource, error) {
	var dataSources []*types.DataSource
	if err := r.db.WithContext(ctx).
		Where("status = ?", types.DataSourceStatusActive).
		Where("deleted_at IS NULL").
		Where("sync_schedule != ''").
		Order("created_at DESC").
		Find(&dataSources).Error; err != nil {
		return nil, err
	}
	return dataSources, nil
}

// SyncLogRepository provides data access for sync logs
type SyncLogRepository struct {
	db *gorm.DB
}

// NewSyncLogRepository creates a new sync log repository
func NewSyncLogRepository(db *gorm.DB) interfaces.SyncLogRepository {
	return &SyncLogRepository{db: db}
}

// Create inserts a new sync log entry
func (r *SyncLogRepository) Create(ctx context.Context, log *types.SyncLog) error {
	if log == nil {
		return errors.New("sync log is nil")
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if log.CreatedAt.IsZero() {
		log.CreatedAt = now
	}
	log.CreatedAt = log.CreatedAt.UTC()
	log.StartedAt = log.StartedAt.UTC()
	log.FinishedAt = syncTimeUTC(log.FinishedAt)
	log.UpdatedAt = log.CreatedAt
	if err := r.db.WithContext(ctx).Create(log).Error; err != nil {
		return err
	}
	return nil
}

// A precision-safe timestamp separates an unclaimed log from one that has been
// observed by the worker. Retries may touch an already-running log again.
func (r *SyncLogRepository) TouchRunningSync(ctx context.Context, log *types.SyncLog) (bool, error) {
	if log == nil || log.ID == "" || log.DataSourceID == "" {
		return false, datasource.ErrSyncLogNotFound
	}
	now := nextSyncRevision(r.db.NowFunc(), log.UpdatedAt)
	result := r.db.WithContext(ctx).Model(&types.SyncLog{}).Where("id = ? AND data_source_id = ? AND status = ? AND finished_at IS NULL AND updated_at = ?", log.ID, log.DataSourceID, types.SyncLogStatusRunning, log.UpdatedAt).UpdateColumn("updated_at", now)
	if result.Error != nil || result.RowsAffected != 1 {
		return false, result.Error
	}
	log.UpdatedAt = now
	return true, nil
}

func (r *SyncLogRepository) FinishUnqueuedSync(ctx context.Context, log *types.SyncLog, ds *types.DataSource) (bool, error) {
	if log == nil || ds == nil || log.ID == "" || log.DataSourceID != ds.ID || (log.Status != types.SyncLogStatusFailed && log.Status != types.SyncLogStatusCanceled) {
		return false, datasource.ErrDataSourceInvalid
	}
	closed := false
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		result := tx.Model(&types.SyncLog{}).Where("id = ? AND data_source_id = ? AND status = ? AND finished_at IS NULL AND updated_at = created_at", log.ID, ds.ID, types.SyncLogStatusRunning).
			Where("items_total = 0 AND items_created = 0 AND items_updated = 0 AND items_deleted = 0 AND items_skipped = 0 AND items_failed = 0").
			UpdateColumns(map[string]any{"status": log.Status, "error_message": datasource.UnqueuedPrefix + log.ErrorMessage, "finished_at": now, "updated_at": now})
		if result.Error != nil || result.RowsAffected != 1 {
			return result.Error
		}
		closed = true
		if log.Status == types.SyncLogStatusCanceled || ds.Status == types.DataSourceStatusPaused {
			return nil
		}
		q := tx.Model(&types.DataSource{}).Where("id = ? AND status = ? AND updated_at = ?", ds.ID, ds.Status, ds.UpdatedAt)
		return withConfig(q, ds.Config).Updates(map[string]any{"status": types.DataSourceStatusError, "error_message": log.ErrorMessage}).Error
	})
	return closed && err == nil, err
}

func (r *SyncLogRepository) FindByID(ctx context.Context, id string) (*types.SyncLog, error) {
	if id == "" {
		return nil, errors.New("id is empty")
	}
	var log types.SyncLog
	if err := r.db.WithContext(ctx).
		Where("id = ?", id).
		First(&log).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, datasource.ErrSyncLogNotFound
		}
		return nil, err
	}
	return &log, nil
}

// FindByDataSource lists sync logs for a data source with pagination
func (r *SyncLogRepository) FindByDataSource(ctx context.Context, dsID string, limit int, offset int) ([]*types.SyncLog, error) {
	if dsID == "" {
		return nil, errors.New("data source id is empty")
	}
	if limit <= 0 {
		limit = 10
	}
	if offset < 0 {
		offset = 0
	}
	var logs []*types.SyncLog
	if err := r.db.WithContext(ctx).
		Where("data_source_id = ?", dsID).
		Order("started_at DESC").
		Limit(limit).
		Offset(offset).
		Find(&logs).Error; err != nil {
		return nil, err
	}
	return logs, nil
}

// FindLatest retrieves the most recent sync log for a data source
func (r *SyncLogRepository) FindLatest(ctx context.Context, dsID string) (*types.SyncLog, error) {
	if dsID == "" {
		return nil, errors.New("data source id is empty")
	}
	var log types.SyncLog
	if err := r.db.WithContext(ctx).
		Where("data_source_id = ?", dsID).
		Order("started_at DESC").
		Limit(1).
		First(&log).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &log, nil
}

// HasRunningSync checks if a data source has any sync currently in "running" status.
func (r *SyncLogRepository) HasRunningSync(ctx context.Context, dsID string) (bool, error) {
	if dsID == "" {
		return false, errors.New("data source id is empty")
	}
	var count int64
	if err := r.db.WithContext(ctx).
		Model(&types.SyncLog{}).
		Where("data_source_id = ?", dsID).
		Where("status = ?", types.SyncLogStatusRunning).
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

// Update updates an existing sync log entry
func (r *SyncLogRepository) Update(ctx context.Context, log *types.SyncLog) error {
	if log == nil {
		return errors.New("sync log is nil")
	}
	if log.ID == "" {
		return errors.New("sync log id is empty")
	}
	query := r.db.WithContext(ctx).Model(log)
	if log.Status == types.SyncLogStatusCanceled {
		// The worker may have advanced its counters past the last committed cursor.
		return query.Where("data_source_id = ? AND updated_at = ? AND status = ?", log.DataSourceID, log.UpdatedAt, types.SyncLogStatusRunning).
			UpdateColumns(map[string]any{
				"status": log.Status, "finished_at": syncTimeUTC(log.FinishedAt),
				"error_message": log.ErrorMessage, "updated_at": nextSyncRevision(r.db.NowFunc(), log.UpdatedAt),
			}).Error
	}
	return query.Updates(log).Error
}

// SaveDriveProgress commits the file cursor and counters together. Both rows
// must still belong to the running attempt observed by the worker.
func (r *SyncLogRepository) SaveDriveProgress(ctx context.Context, ds *types.DataSource, l *types.SyncLog, expectedStatus string, finish bool) error {
	if ds == nil || l == nil || l.DataSourceID != ds.ID || ds.Type != types.ConnectorTypeWeComDrive {
		return datasource.ErrDataSourceInvalid
	}
	now := nextSyncRevision(r.db.NowFunc(), l.UpdatedAt)
	if finish {
		now = nextSyncRevision(now, ds.UpdatedAt)
	}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Model(&types.SyncLog{}).Where("id = ? AND data_source_id = ? AND status = ? AND updated_at = ? AND finished_at IS NULL", l.ID, ds.ID, types.SyncLogStatusRunning, l.UpdatedAt)
		if err := dataSourceWrite(q.UpdateColumns(map[string]any{
			"status": l.Status, "finished_at": syncTimeUTC(l.FinishedAt),
			"items_total": l.ItemsTotal, "items_created": l.ItemsCreated, "items_updated": l.ItemsUpdated,
			"items_deleted": l.ItemsDeleted, "items_skipped": l.ItemsSkipped, "items_failed": l.ItemsFailed,
			"error_message": l.ErrorMessage, "result": l.Result, "updated_at": now,
		})); err != nil {
			return err
		}
		source := tx.Model(&types.DataSource{}).Where("id = ? AND status = ? AND updated_at = ?", ds.ID, expectedStatus, ds.UpdatedAt)
		values := map[string]any{"last_sync_cursor": ds.LastSyncCursor}
		if finish {
			values["status"] = ds.Status
			values["last_sync_at"] = syncTimeUTC(ds.LastSyncAt)
			values["last_sync_result"] = ds.LastSyncResult
			values["error_message"] = ds.ErrorMessage
			values["updated_at"] = now
		}
		return dataSourceWrite(withConfig(source, ds.Config).UpdateColumns(values))
	})
	if err == nil {
		l.UpdatedAt = now
		if finish {
			ds.UpdatedAt = now
		}
	}
	return err
}

// UpdateResult updates only fields produced by sync execution. Use an explicit
// map so empty error messages are written when a later sync succeeds.
func (r *SyncLogRepository) UpdateResult(ctx context.Context, log *types.SyncLog) error {
	if log == nil {
		return errors.New("sync log is nil")
	}
	if log.ID == "" {
		return errors.New("sync log id is empty")
	}
	if err := r.db.WithContext(ctx).
		Model(&types.SyncLog{}).
		Where("id = ?", log.ID).
		Updates(map[string]interface{}{
			"status":        log.Status,
			"finished_at":   syncTimeUTC(log.FinishedAt),
			"items_total":   log.ItemsTotal,
			"items_created": log.ItemsCreated,
			"items_updated": log.ItemsUpdated,
			"items_deleted": log.ItemsDeleted,
			"items_skipped": log.ItemsSkipped,
			"items_failed":  log.ItemsFailed,
			"error_message": log.ErrorMessage,
			"result":        log.Result,
			"updated_at":    time.Now().UTC(),
		}).Error; err != nil {
		return err
	}
	return nil
}

// CancelPendingByDataSource marks all non-terminal sync logs for a data source as canceled.
func (r *SyncLogRepository) CancelPendingByDataSource(ctx context.Context, dsID string) error {
	if dsID == "" {
		return errors.New("data source id is empty")
	}
	now := time.Now().UTC()
	return r.db.WithContext(ctx).
		Model(&types.SyncLog{}).
		Where("data_source_id = ?", dsID).
		Where("status IN ?", []string{types.SyncLogStatusRunning, "pending"}).
		Updates(map[string]interface{}{
			"status":        types.SyncLogStatusCanceled,
			"finished_at":   &now,
			"error_message": "data source deleted",
		}).Error
}

// CleanupOldLogs applies each source's retention policy, including soft-deleted
// sources. Missing sources and non-positive policies use the default (normally
// 30 days). Failed logs of live sources may still be retried by Asynq.
func (r *SyncLogRepository) CleanupOldLogs(ctx context.Context, defaultRetentionDays int) error {
	if defaultRetentionDays <= 0 {
		defaultRetentionDays = 30
	}
	var periods []int
	if err := r.db.WithContext(ctx).Unscoped().Model(&types.DataSource{}).
		Where("sync_log_retention_days > 0 AND sync_log_retention_days <> ?", defaultRetentionDays).
		Distinct().Pluck("sync_log_retention_days", &periods).Error; err != nil {
		return err
	}
	periods = append(periods, defaultRetentionDays)
	now := time.Now().UTC()
	sourceByID := "data_sources.id = sync_logs.data_source_id"
	sourceMatch := sourceByID + ""
	liveSource := r.db.WithContext(ctx).Model(&types.DataSource{}).Select("1").Where(sourceByID)
	terminal := r.db.WithContext(ctx).
		Where("status IN ?", []string{
			types.SyncLogStatusSuccess, types.SyncLogStatusPartial, types.SyncLogStatusCanceled,
		}).
		Or("status = ? AND NOT EXISTS (?)", types.SyncLogStatusFailed, liveSource)
	for _, days := range periods {
		// A very large user policy must not overflow a time.Duration and turn
		// into a recent cutoff. No valid log can predate year 1.
		if days > now.Year()*366 {
			continue
		}
		cutoff := now.AddDate(0, 0, -days)
		if cutoff.Year() < 1 {
			continue
		}
		sources := r.db.WithContext(ctx).Unscoped().Model(&types.DataSource{}).
			Select("1")
		policy := "EXISTS (?)"
		if days == defaultRetentionDays {
			// Also retire orphan logs after the default horizon instead of
			// keeping them forever once their source has been removed.
			policy = "NOT EXISTS (?)"
			sources = sources.Where(sourceByID).
				Where("sync_log_retention_days > 0 AND sync_log_retention_days <> ?", days)
		} else {
			sources = sources.Where(sourceMatch).
				Where("sync_log_retention_days = ?", days)
		}
		if err := r.db.WithContext(ctx).
			Where(terminal).
			Where("COALESCE(finished_at, started_at) < ?", cutoff).
			Where(policy, sources).
			Delete(&types.SyncLog{}).Error; err != nil {
			return err
		}
	}
	return nil
}

// PatchSyncSettings never writes runtime state or fields omitted by the request.
func (r *DataSourceRepository) PatchSyncSettings(
	ctx context.Context, ds *types.DataSource, expectedConfig types.JSON, fields []string,
) error {
	if ds == nil || ds.ID == "" || len(fields) == 0 {
		return errors.New("data source identity and settings are required")
	}
	values := map[string]any{}
	query := r.db.WithContext(ctx).Model(&types.DataSource{}).
		Where("id = ?", ds.ID)
	if ds.Type == types.ConnectorTypeWeComDrive {
		query = query.Where("updated_at = ?", ds.UpdatedAt)
		values["updated_at"] = nextSyncRevision(r.db.NowFunc(), ds.UpdatedAt)
	}
	for _, field := range fields {
		switch field {
		case "sync_schedule":
			values[field] = ds.SyncSchedule
		case "sync_mode":
			values[field] = ds.SyncMode
		case "conflict_strategy":
			values[field] = ds.ConflictStrategy
		case "sync_deletions":
			values[field] = ds.SyncDeletions
		case "config":
			merged, err := types.PreserveDataSourceCredentials(expectedConfig, ds.Config)
			if err != nil {
				return err
			}
			values[field] = merged
			// Config includes credentials and connector settings. Refuse to replace
			// them if another request changed them while selection was being edited.
			query = withConfig(query, expectedConfig)
		default:
			return errors.New("unsupported sync setting")
		}
	}
	result := query.Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return types.ErrDataSourceSettingsConflict
	}
	return nil
}

func syncTimeUTC(value *time.Time) *time.Time {
	if value == nil {
		return nil
	}
	t := value.UTC()
	return &t
}
