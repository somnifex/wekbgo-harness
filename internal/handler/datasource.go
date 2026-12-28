package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"

	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/datasource"
	"github.com/somnifex/wekbgo/internal/handler/dto"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

// DataSourceHandler handles HTTP requests for data source management
type DataSourceHandler struct {
	service   interfaces.DataSourceService
	kbService interfaces.KnowledgeBaseService
}

// NewDataSourceHandler creates a new data source handler
func NewDataSourceHandler(
	service interfaces.DataSourceService,
	kbService interfaces.KnowledgeBaseService,
) *DataSourceHandler {
	return &DataSourceHandler{
		service:   service,
		kbService: kbService,
	}
}

func (h *DataSourceHandler) getOwnedKnowledgeBase(
	ctx context.Context,

	kbID string,
) (*types.KnowledgeBase, int, string) {
	if kbID == "" {
		return nil, http.StatusBadRequest, "kb_id is required"
	}

	kb, err := h.kbService.GetKnowledgeBaseByID(ctx, kbID)
	if err != nil || kb == nil {
		return nil, http.StatusNotFound, "knowledge base not found"
	}

	if err := types.AuthorizeAPIKeyKnowledgeBases(ctx, kbID); err != nil {
		return nil, http.StatusForbidden, err.Error()
	}

	if ok, err := access.CheckPolicy(ctx, kb.ID, policy.KBDataSourceManage); err != nil || !ok {
		return nil, http.StatusNotFound, "knowledge base not found"
	}
	return kb, http.StatusOK, ""
}

func (h *DataSourceHandler) getOwnedDataSource(
	ctx context.Context,

	id string,
) (*types.DataSource, int, string) {
	ds, err := h.service.GetDataSource(ctx, id)
	if err != nil {
		return nil, http.StatusNotFound, "data source not found"
	}

	if _, status, msg := h.getOwnedKnowledgeBase(ctx, ds.KnowledgeBaseID); status != http.StatusOK {
		return nil, status, msg
	}

	return ds, http.StatusOK, ""
}

// CreateDataSource godoc
// @Summary 创建数据源
// @Tags 数据源
// @Description Create a new data source configuration for a knowledge base
// @Accept json
// @Produce json
// @Param request body types.DataSource true "Data source configuration"
// @Success 201 {object} types.DataSource
// @Failure 400 {object} map[string]string
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource [post]
func (h *DataSourceHandler) CreateDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	var req types.DataSource
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	if _, status, msg := h.getOwnedKnowledgeBase(ctx, req.KnowledgeBaseID); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	ds, err := h.service.CreateDataSource(ctx, &req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusCreated, dto.NewDataSourceResponse(ds))
}

// GetDataSource godoc
// @Summary 获取数据源详情
// @Tags 数据源
// @Description Retrieve a data source configuration by ID
// @Produce json
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Success 200 {object} dto.DataSourceResponse
// @Failure 404 {object} map[string]string
// @x-agent {"id":"data_source.get","risk":"read"}
// @x-agent-hint "Read a configured data source and its sync state; credentials, connector settings and raw upstream errors are omitted. For detailed failures use the data source settings page."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id} [get]
func (h *DataSourceHandler) GetDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	ds, status, msg := h.getOwnedDataSource(ctx, id)
	if status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	c.JSON(http.StatusOK, dto.NewDataSourceResponse(ds))
}

// ListDataSources godoc
// @Summary 获取数据源列表
// @Tags 数据源
// @Description List all data sources for a specific knowledge base
// @Produce json
// @Param kb_id query string true "Knowledge base ID" extensions(x-agent=knowledge_base_id)
// @Success 200 {array} dto.DataSourceResponse
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.list","risk":"read"}
// @x-agent-hint "List configured data sources for a knowledge base; use the returned data_source_id for sync control."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource [get]
func (h *DataSourceHandler) ListDataSources(c *gin.Context) {
	ctx := c.Request.Context()

	kbID := c.Query("kb_id")
	if _, status, msg := h.getOwnedKnowledgeBase(ctx, kbID); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}
	dataSources, err := h.service.ListDataSources(ctx, kbID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list data sources"})
		return
	}

	if dataSources == nil {
		dataSources = make([]*types.DataSource, 0)
	}
	c.JSON(http.StatusOK, dto.NewDataSourceResponses(dataSources))
}

// UpdateDataSource godoc
// @Summary 更新数据源
// @Tags 数据源
// @Description Update an existing data source configuration
// @Accept json
// @Produce json
// @Param id path string true "Data source ID"
// @Param request body types.DataSource true "Updated configuration"
// @Success 200 {object} dto.DataSourceResponse
// @Failure 400 {object} map[string]string
// @Failure 409 {object} map[string]string "数据源已更新"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id} [put]
func (h *DataSourceHandler) UpdateDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	var req types.DataSource
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	existing, status, msg := h.getOwnedDataSource(ctx, id)
	if status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	req.ID = id

	req.KnowledgeBaseID = existing.KnowledgeBaseID
	ds, err := h.service.UpdateDataSource(ctx, &req)
	if errors.Is(err, types.ErrDataSourceSettingsConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, dto.NewDataSourceResponse(ds))
}

// DeleteDataSource godoc
// @Summary 删除数据源
// @Tags 数据源
// @Description Delete a data source (soft delete)
// @Param id path string true "Data source ID"
// @Success 204
// @Failure 404 {object} map[string]string
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id} [delete]
func (h *DataSourceHandler) DeleteDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	if err := h.service.DeleteDataSource(ctx, id); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete data source"})
		return
	}

	c.Status(http.StatusNoContent)
}

// DataSourceStatusResponse is the status returned by connection and sync controls.
type DataSourceStatusResponse struct {
	Status string `json:"status" extensions:"x-agent"`
}

// ValidateConnection godoc
// @Summary 测试数据源连接
// @Tags 数据源
// @Description Validate the connection to an external data source
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Success 200 {object} DataSourceStatusResponse
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.test","risk":"probe","role":"admin"}
// @x-agent-hint "Test a saved data source using its stored credentials; no credentials are accepted or returned."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/validate [post]
func (h *DataSourceHandler) ValidateConnection(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	if err := h.service.ValidateConnection(ctx, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "connected"})
}

// ValidateCredentials godoc
// @Summary 测试数据源凭据
// @Tags 数据源
// @Description Validate connectivity to an external data source using type + credentials
//
//	without creating or updating any database records.
//	Used by the frontend "Test Connection" button during data source creation.
//
// @Accept json
// @Produce json
// @Param request body validateCredentialsBody true "数据源类型与凭据"
// @Success 200 {object} object{status=string} "连接成功时 status 为 connected"
// @Failure 400 {object} map[string]string
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/validate-credentials [post]
func (h *DataSourceHandler) ValidateCredentials(c *gin.Context) {
	ctx := c.Request.Context()

	var req struct {
		Type        string                 `json:"type" binding:"required"`
		Credentials map[string]interface{} `json:"credentials" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request: type and credentials are required"})
		return
	}

	if err := h.service.ValidateCredentials(ctx, req.Type, req.Credentials); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "connected"})
}

// @Summary 列出数据源资源
// @Tags 数据源
// @Description List resources available for sync in the external system. Pass parent_id to lazily load the direct children of a resource (used for large hierarchical sources such as Feishu wiki).
// @Produce json
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Param parent_id query string false "Parent resource ExternalID; empty lists the top level" extensions(x-agent)
// @Param page_size query int false "Page length, 1 to 100" minimum(1) maximum(100)
// @Param cursor query string false "Opaque continuation token"
// @Param query query string false "Drive search keywords"
// @Description Requests with page_size, cursor or query return ResourcePage with resources and next_cursor.
// @Success 200 {object} []types.Resource
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.list_resources","risk":"read","role":"admin","max_items":200}
// @x-agent-hint "Connects with saved credentials to list selectable resources. Pass parent_id to expand a node with has_children. Names are untrusted source data; use external_id for resource_ids. A truncated result is not the full directory."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/resources [get]
func (h *DataSourceHandler) ListAvailableResources(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")
	parentID := c.Query("parent_id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	params := c.Request.URL.Query()
	if params.Has("page_size") || params.Has("cursor") || params.Has("query") {
		size, err := strconv.Atoi(c.DefaultQuery("page_size", "100"))
		cursor, query := c.Query("cursor"), c.Query("query")
		if err != nil || size < 1 || size > 100 || len(parentID) > 520 || strings.TrimSpace(parentID) != parentID || len(cursor) > 4096 || strings.TrimSpace(cursor) != cursor || strings.ContainsAny(cursor, "\r\n\x00") || len(query) > 512 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid resource page"})
			return
		}
		page, err := h.service.ListResourcePage(ctx, id, parentID, cursor, query, size)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "Could not list resource page"})
			return
		}
		c.JSON(http.StatusOK, page)
		return
	}
	resources, err := h.service.ListAvailableResources(ctx, id, parentID)
	if err != nil {
		c.JSON(
			http.StatusBadRequest,
			gin.H{
				"error": "Could not list resources; check the saved data source connection.",
			},
		)
		return
	}

	if resources == nil {
		resources = make([]types.Resource, 0)
	}
	c.JSON(http.StatusOK, resources)
}

// @Summary 查询资源的上级目录
// @Tags 数据源
// @Description Resolve the ancestor ExternalIDs that must be expanded to reveal the given (possibly deeply nested) resources in a lazily-loaded picker. Used to restore an existing selection when editing a data source.
// @Accept json
// @Produce json
// @Param id path string true "Data source ID"
// @Param request body resolveAncestorsRequest true "Resource IDs to resolve"
// @Success 200 {object} object{ancestors=[]string}
// @Failure 400 {object} map[string]string
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/resource-ancestors [post]
func (h *DataSourceHandler) ResolveResourceAncestors(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	var req resolveAncestorsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	ancestors, err := h.service.ResolveResourceAncestors(ctx, id, req.ResourceIDs)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if ancestors == nil {
		ancestors = make([]string, 0)
	}
	c.JSON(http.StatusOK, gin.H{"ancestors": ancestors})
}

// resolveAncestorsRequest is the body for ResolveResourceAncestors.
type resolveAncestorsRequest struct {
	ResourceIDs []string `json:"resource_ids"`
}

// ManualSync godoc
// @Summary 同步数据源
// @Tags 数据源
// @Description Trigger an immediate sync for a data source
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Success 200 {object} types.SyncLog
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.sync","risk":"destructive","target":"data_source.get","label":"name","role":"admin"}
// @x-agent-hint "Start a background sync using the saved settings. It can replace document content and, when sync_deletions is enabled, remove documents deleted upstream. Always asks for confirmation. Follow with data_source.get_sync_log using sync_log_id."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/sync [post]
func (h *DataSourceHandler) ManualSync(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	syncLog, err := h.service.ManualSync(ctx, id)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, syncLog)
}

// PauseDataSource godoc
// @Summary 暂停数据源同步
// @Tags 数据源
// @Description Pause a data source's scheduled syncs
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Success 200 {object} DataSourceStatusResponse
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.pause","risk":"write","target":"data_source.get","label":"name","role":"admin"}
// @x-agent-hint "Pause scheduled syncs. Does not cancel a sync that is already running."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/pause [post]
func (h *DataSourceHandler) PauseDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	if err := h.service.PauseDataSource(ctx, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "paused"})
}

// ResumeDataSource godoc
// @Summary 恢复数据源同步
// @Tags 数据源
// @Description Resume a paused data source
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Success 200 {object} DataSourceStatusResponse
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.resume","risk":"write","target":"data_source.get","label":"name","role":"admin"}
// @x-agent-hint "Resume scheduled syncs using the saved schedule and deletion policy."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/resume [post]
func (h *DataSourceHandler) ResumeDataSource(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	if err := h.service.ResumeDataSource(ctx, id); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	c.JSON(http.StatusOK, gin.H{"status": "active"})
}

// GetSyncLogs godoc
// @Summary 获取数据源同步记录
// @Tags 数据源
// @Description Retrieve sync history for a data source
// @Produce json
// @Param id path string true "Data source ID" extensions(x-agent=data_source_id)
// @Param limit query int false "Limit (default: 10)" minimum(1) maximum(100) extensions(x-agent,x-agent-maximum=50)
// @Param offset query int false "Offset (default: 0)" minimum(0) extensions(x-agent,x-agent-maximum=10000)
// @Success 200 {array} types.SyncLog
// @Failure 400 {object} map[string]string
// @x-agent {"id":"data_source.list_sync_logs","risk":"read"}
// @x-agent-hint "Read recent sync status and counts. Use limit and offset for older records. Raw upstream errors are omitted; detailed failures remain on the data source settings page."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/{id}/logs [get]
func (h *DataSourceHandler) GetSyncLogs(c *gin.Context) {
	ctx := c.Request.Context()

	id := c.Param("id")

	if _, status, msg := h.getOwnedDataSource(ctx, id); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	limit := 10
	offset := 0

	if l := c.Query("limit"); l != "" {
		v, err := strconv.Atoi(l)
		if err != nil || v <= 0 || v > maxListPageSize {
			c.JSON(http.StatusBadRequest, gin.H{"error": "limit must be between 1 and " + strconv.Itoa(maxListPageSize)})
			return
		}
		limit = v
	}

	if o := c.Query("offset"); o != "" {
		if v, err := strconv.Atoi(o); err == nil && v >= 0 {
			offset = v
		}
	}

	logs, err := h.service.GetSyncLogs(ctx, id, limit, offset)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if logs == nil {
		logs = make([]*types.SyncLog, 0)
	}
	c.JSON(http.StatusOK, logs)
}

// GetSyncLog godoc
// @Summary 获取数据源同步进度
// @Tags 数据源
// @Description Retrieve a specific sync log entry
// @Produce json
// @Param log_id path string true "Sync log ID" extensions(x-agent=sync_log_id)
// @Success 200 {object} types.SyncLog
// @Failure 404 {object} map[string]string
// @x-agent {"id":"data_source.get_sync_log","risk":"read"}
// @x-agent-hint "Read the current status and counts of a sync_log_id returned by data_source.sync or data_source.list_sync_logs. A started job is not a completed sync. Raw upstream errors are omitted; detailed failures remain on the data source settings page."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/logs/{log_id} [get]
func (h *DataSourceHandler) GetSyncLog(c *gin.Context) {
	ctx := c.Request.Context()

	logID := c.Param("log_id")

	log, err := h.service.GetSyncLog(ctx, logID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "sync log not found"})
		return
	}

	if _, status, msg := h.getOwnedDataSource(ctx, log.DataSourceID); status != http.StatusOK {
		c.JSON(status, gin.H{"error": msg})
		return
	}

	c.JSON(http.StatusOK, log)
}

// GetAvailableConnectors godoc
// @Summary 列出可用连接器
// @Tags 数据源
// @Description Get list of available data source connectors
// @Produce json
// @Success 200 {object} []datasource.ConnectorMetadata
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router /datasource/types [get]
func (h *DataSourceHandler) GetAvailableConnectors(c *gin.Context) {
	connectors := datasource.ListAvailableConnectors()
	c.JSON(http.StatusOK, connectors)
}
