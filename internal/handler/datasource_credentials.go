package handler

import (
	stderrors "errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/handler/dto"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	secutils "github.com/somnifex/wekbgo/internal/utils"
)

// DataSourceCredentialsHandler handles credentials for data source
// connectors via the dedicated /credentials subresource.
//
// Unlike the other three resources (MCP / Model / WebSearch), DataSource
// credentials are a per-connector atomic map — there's no individual-field
// PUT or DELETE because half-configured connector auth doesn't work. So we
// expose a single logical field "credentials": GET returns whether anything
// is stored, PUT replaces the whole map, DELETE wipes it.
type DataSourceCredentialsHandler struct {
	service   interfaces.DataSourceService
	kbService interfaces.KnowledgeBaseService
}

func NewDataSourceCredentialsHandler(
	service interfaces.DataSourceService,
	kbService interfaces.KnowledgeBaseService,
) *DataSourceCredentialsHandler {
	return &DataSourceCredentialsHandler{service: service, kbService: kbService}
}

func (h *DataSourceCredentialsHandler) ownDataSource(c *gin.Context) (*types.DataSource, bool) {
	ctx := c.Request.Context()

	id := c.Param("id")
	ds, err := h.service.GetDataSource(ctx, id)
	if err != nil || ds == nil {
		c.Error(errors.NewNotFoundError("data source not found"))
		return nil, false
	}
	if _, status, _ := (&DataSourceHandler{kbService: h.kbService}).getOwnedKnowledgeBase(ctx, ds.KnowledgeBaseID); status != http.StatusOK {
		c.Error(errors.NewNotFoundError("data source not found"))
		return nil, false
	}
	return ds, true
}

type dataSourceCredentialsPutRequest struct {
	Credentials map[string]interface{} `json:"credentials" binding:"required"`
	UpdatedAt   *time.Time             `json:"updated_at"`
}

type dataSourceCredentialsResponse struct {
	dto.CredentialsResponse
	UpdatedAt time.Time `json:"updated_at"`
}

// Put godoc
// @Summary      设置数据源凭据
// @Tags 数据源
// @Description  整体写入 credentials 映射，必须非空
// @Accept       json
// @Produce      json
// @Param        id       path      string                  true  "数据源 ID"
// @Param        request  body      dataSourceCredentialsPutRequest  true  "{credentials: {字段: 值}}（必须非空）"
// @Success      200      {object}  handler.DataResponse{data=dataSourceCredentialsResponse}  "写入后的凭据状态"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Failure      404      {object}  handler.ErrorResponse         "数据源不存在"
// @Failure      409      {object}  map[string]string            "数据源已更新"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router       /datasource/{id}/credentials [put]
func (h *DataSourceCredentialsHandler) Put(c *gin.Context) {
	ds, ok := h.ownDataSource(c)
	if !ok {
		return
	}
	var req dataSourceCredentialsPutRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	if len(req.Credentials) == 0 {
		c.Error(errors.NewBadRequestError(
			"credentials map must be non-empty; to remove credentials use DELETE /credentials/credentials"))
		return
	}
	if req.UpdatedAt != nil && !req.UpdatedAt.Equal(ds.UpdatedAt) {
		c.JSON(http.StatusConflict, gin.H{"error": types.ErrDataSourceSettingsConflict.Error()})
		return
	}
	updated, err := h.service.UpdateDataSourceCredentials(c.Request.Context(), ds.ID, req.Credentials, ds.UpdatedAt)
	if stderrors.Is(err, types.ErrDataSourceSettingsConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
		return
	}
	if err != nil {
		logger.ErrorWithFields(c.Request.Context(), err, map[string]interface{}{
			"data_source_id": secutils.SanitizeForLog(ds.ID),
		})
		c.Error(errors.NewBadRequestError("failed to update credentials: " + err.Error()))
		return
	}
	configured := false
	if parsed, err := updated.ParseConfig(); err == nil && parsed != nil {
		configured = parsed.HasConfiguredCredentials(updated.Type)
	}
	resp := dto.CredentialsResponse{
		Fields: map[string]dto.CredentialFieldMetadata{
			"credentials": {Configured: configured},
		},
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": dataSourceCredentialsResponse{resp, updated.UpdatedAt}})
}

// DeleteField godoc
// @Summary      清除数据源凭据
// @Tags 数据源
// @Description  清除整个凭据映射；当前仅支持 field=credentials
// @Produce      json
// @Param        id     path      string  true  "数据源 ID"
// @Param        updated_at query string false "编辑时的数据源更新时间"
// @Param        field  path      string  true  "字段名（credentials）"
// @Success      204
// @Failure      400  {object}  handler.ErrorResponse  "字段名非法"
// @Failure      404  {object}  handler.ErrorResponse  "数据源不存在"
// @Failure      409  {object}  map[string]string     "数据源已更新"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_datasources"]}
// @Router       /datasource/{id}/credentials/{field} [delete]
func (h *DataSourceCredentialsHandler) DeleteField(c *gin.Context) {
	ds, ok := h.ownDataSource(c)
	if !ok {
		return
	}
	field := c.Param("field")
	if field != "credentials" {
		c.Error(errors.NewBadRequestError("unknown credential field: " + secutils.SanitizeForLog(field)))
		return
	}
	if raw, present := c.GetQuery("updated_at"); present {
		revision, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			c.Error(errors.NewBadRequestError("invalid updated_at"))
			return
		}
		if !revision.Equal(ds.UpdatedAt) {
			c.JSON(http.StatusConflict, gin.H{"error": types.ErrDataSourceSettingsConflict.Error()})
			return
		}
	}
	if err := h.service.ClearDataSourceCredentials(c.Request.Context(), ds.ID, ds.UpdatedAt); err != nil {
		if stderrors.Is(err, types.ErrDataSourceSettingsConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": err.Error()})
			return
		}
		logger.ErrorWithFields(c.Request.Context(), err, map[string]interface{}{
			"data_source_id": secutils.SanitizeForLog(ds.ID),
		})
		c.Error(errors.NewInternalServerError("failed to clear credentials: " + err.Error()))
		return
	}
	c.Status(http.StatusNoContent)
}
