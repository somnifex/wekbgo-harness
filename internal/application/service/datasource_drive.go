package service

import (
	"context"
	"errors"
	"maps"
	"strings"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
)

func (s *DataSourceService) notifyDataSource(ds *types.DataSource) {
	if s.scheduler != nil {
		if err := s.scheduler.AddOrUpdate(ds); err != nil {
			logger.Warnf(context.Background(), "refresh schedule %s: %v", ds.ID, err)
		}
	}
}

func invalidDriveSettings(cfg *types.DataSourceConfig) bool {
	if cfg == nil {
		return true
	}
	for k := range cfg.Settings {
		switch strings.ToLower(k) {
		case "bot_id", "bot_secret", "credentials":
			return true
		}
	}
	return false
}

func (s *DataSourceService) ListResourcePage(ctx context.Context, id, parent, cursor, query string, size int) (*types.ResourcePage, error) {
	ds, err := s.GetDataSource(ctx, id)
	if err != nil {
		return nil, err
	}
	connector, err := s.connectorRegistry.Get(ds.Type)
	if err != nil {
		return nil, err
	}
	pager, ok := connector.(datasource.PaginatedConnector)
	if !ok {
		return nil, datasource.ErrInvalidConfig
	}
	cfg, err := ds.ConnectorConfig()
	if err != nil {
		return nil, datasource.ErrInvalidCredentials
	}
	page, err := pager.ListResourcesPage(ctx, cfg, parent, cursor, query, size)
	if err != nil {
		return nil, err
	}
	latest, err := s.GetDataSource(ctx, id)
	if err != nil {
		return nil, err
	}
	if string(latest.Config) != string(ds.Config) {
		return nil, types.ErrDataSourceSettingsConflict
	}
	return page, nil
}

func (h *streamSyncHandler) checkDrive(ctx context.Context) error {
	current, err := h.svc.dsRepo.FindByID(ctx, h.ds.ID)
	if err != nil {
		return err
	}
	if current.Status != h.ds.Status || !current.UpdatedAt.Equal(h.ds.UpdatedAt) || string(current.Config) != string(h.ds.Config) {
		return types.ErrDataSourceSettingsConflict
	}
	log, err := h.svc.syncLogRepo.FindByID(ctx, h.syncLog.ID)
	if err != nil {
		return err
	}
	if log.Status != types.SyncLogStatusRunning || log.DataSourceID != h.ds.ID || !log.UpdatedAt.Equal(h.syncLog.UpdatedAt) {
		return datasource.ErrSyncCanceled
	}
	return nil
}

func (h *streamSyncHandler) saveDriveCheckpoint(ctx context.Context, cursor *types.SyncCursor) error {
	// The connector reuses its cursor for the final fingerprint set. Only
	// the persisted checkpoint belongs to this particular sync attempt.
	checkpoint := *cursor
	checkpoint.ConnectorCursor = map[string]any{}
	maps.Copy(checkpoint.ConnectorCursor, cursor.ConnectorCursor)
	checkpoint.ConnectorCursor["sync_log_id"] = h.syncLog.ID
	data, err := checkpoint.ToJSON()
	if err != nil {
		return err
	}
	h.ds.LastSyncCursor = data
	return h.driveProgress(ctx, "", false)
}

func (h *streamSyncHandler) driveProgress(ctx context.Context, message string, exhausted bool) error {
	l, r := h.syncLog, h.result
	l.ItemsTotal, l.ItemsCreated, l.ItemsUpdated, l.ItemsDeleted, l.ItemsSkipped, l.ItemsFailed = r.Total, r.Created, r.Updated, r.Deleted, r.Skipped, r.Failed
	l.Result, _ = r.ToJSON()
	l.ErrorMessage = message
	if exhausted {
		l.Status = types.SyncLogStatusFailed
		l.FinishedAt = timePtr(time.Now().UTC())
	}
	return h.svc.syncLogRepo.SaveDriveProgress(ctx, h.ds, l, h.ds.Status, false)
}

func (h *streamSyncHandler) resumeDrive(cursor *types.SyncCursor, force bool) (*types.SyncCursor, error) {
	if cursor != nil && cursor.ConnectorCursor["sync_log_id"] == h.syncLog.ID {
		r, err := h.syncLog.ParseResult()
		if err != nil {
			return nil, err
		}
		if r != nil {
			*h.result = *r
		}
		return cursor, nil
	}
	if force || cursor != nil && cursor.ConnectorCursor["sync_log_id"] != nil {
		return nil, nil
	}
	return cursor, nil
}

func (h *streamSyncHandler) driveFailure(ctx context.Context, err error, exhausted bool) error {
	if errors.Is(err, datasource.ErrSyncCanceled) {
		return nil
	}
	if errors.Is(err, types.ErrDataSourceSettingsConflict) {
		return h.svc.cancelSyncLog(ctx, h.syncLog, "data source changed")
	}
	if persistErr := h.driveProgress(ctx, err.Error(), exhausted); persistErr != nil {
		if errors.Is(persistErr, types.ErrDataSourceSettingsConflict) {
			return h.svc.cancelSyncLog(ctx, h.syncLog, "data source changed")
		}
		return persistErr
	}
	return err
}
