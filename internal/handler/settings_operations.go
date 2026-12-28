package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/handler/dto"
	"github.com/somnifex/wekbgo/internal/types"
)

// PatchDataSourceSyncRequest updates only the named synchronization settings.
type PatchDataSourceSyncRequest struct {
	UpdatedAt *time.Time `json:"updated_at"`
	// Six-field cron including seconds, optionally prefixed with CRON_TZ=Area/City. Empty disables scheduled sync.
	SyncSchedule *string `json:"sync_schedule"`
	// Incremental sync or a full scan.
	SyncMode *string `json:"sync_mode"         enums:"incremental,full"`
	// Overwrite existing content or skip conflicts.
	ConflictStrategy *string `json:"conflict_strategy" enums:"overwrite,skip"`
	// Whether future syncs delete documents that were removed upstream.
	SyncDeletions *bool `json:"sync_deletions"`
	// Replaces the complete selection.
	ResourceIDs *[]string `json:"resource_ids"`
}

func (p PatchDataSourceSyncRequest) apply(existing *types.DataSource) (*types.DataSource, error) {
	if p.SyncSchedule == nil && p.SyncMode == nil && p.ConflictStrategy == nil && p.SyncDeletions == nil &&
		p.ResourceIDs == nil {
		return nil, fmt.Errorf("at least one sync setting is required")
	}
	updated := *existing
	if p.SyncSchedule != nil {
		updated.SyncSchedule = strings.TrimSpace(*p.SyncSchedule)
		if err := datasource.ValidateSyncSchedule(updated.SyncSchedule); err != nil {
			return nil, err
		}
	}
	if p.SyncMode != nil {
		if *p.SyncMode != "incremental" && *p.SyncMode != "full" {
			return nil, fmt.Errorf("sync_mode must be incremental or full")
		}
		updated.SyncMode = *p.SyncMode
	}
	if p.ConflictStrategy != nil {
		if *p.ConflictStrategy != "overwrite" && *p.ConflictStrategy != "skip" {
			return nil, fmt.Errorf("conflict_strategy must be overwrite or skip")
		}
		updated.ConflictStrategy = *p.ConflictStrategy
	}
	if p.SyncDeletions != nil {
		updated.SyncDeletions = *p.SyncDeletions
	}
	if p.ResourceIDs != nil {
		if len(*p.ResourceIDs) == 0 || len(*p.ResourceIDs) > 50 {
			return nil, fmt.Errorf("resource_ids must contain 1 to 50 explicit resource IDs")
		}
		seen := map[string]bool{}
		for _, id := range *p.ResourceIDs {
			if strings.TrimSpace(id) == "" || id != strings.TrimSpace(id) || seen[id] {
				return nil, fmt.Errorf("resource_ids must be nonempty, unique IDs")
			}
			seen[id] = true
		}
		var cfg map[string]json.RawMessage
		if err := json.Unmarshal(existing.Config, &cfg); err != nil || cfg == nil {
			return nil, fmt.Errorf("saved connector configuration is invalid")
		}
		delete(cfg, "credentials")
		cfg["resource_ids"], _ = json.Marshal(*p.ResourceIDs)
		blob, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		updated.Config = types.JSON(blob)
	}
	return &updated, nil
}

// PatchSyncSettings godoc
// @Summary 修改数据源同步配置
// @Tags 数据源
// @Accept json
// @Produce json
// @Param id path string true "数据源 ID"
// @Param request body PatchDataSourceSyncRequest true "需要修改的同步配置"
// @Success 200 {object} dto.DataSourceResponse
// @Failure 409 {object} map[string]string "数据源已更新"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/sync-settings [patch]
func (h *DataSourceHandler) PatchSyncSettings(c *gin.Context) {
	var patch PatchDataSourceSyncRequest
	if err := c.ShouldBindJSON(&patch); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid sync settings"})
		return
	}
	existing, status, msg := h.getOwnedDataSource(c.Request.Context(), c.Param("id"))
	if status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}
	if patch.UpdatedAt != nil && !patch.UpdatedAt.Equal(existing.UpdatedAt) {
		c.JSON(http.StatusConflict, gin.H{"error": types.ErrDataSourceSettingsConflict.Error()})
		return
	}
	updated, err := patch.apply(existing)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	fields := []string{}
	for name, present := range map[string]bool{
		"sync_schedule":     patch.SyncSchedule != nil,
		"sync_mode":         patch.SyncMode != nil,
		"conflict_strategy": patch.ConflictStrategy != nil,
		"sync_deletions":    patch.SyncDeletions != nil,
		"config":            patch.ResourceIDs != nil,
	} {
		if present {
			fields = append(fields, name)
		}
	}
	if patch.ResourceIDs == nil {
		updated.Config = nil
	}
	saved, err := h.service.PatchDataSourceSyncSettings(c.Request.Context(), existing, updated, fields)
	if errors.Is(err, types.ErrDataSourceSettingsConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(
			http.StatusBadRequest,
			gin.H{"error": "Could not update sync settings; check the saved connector configuration."},
		)
		return
	}
	c.JSON(http.StatusOK, dto.NewDataSourceResponse(saved))
}
