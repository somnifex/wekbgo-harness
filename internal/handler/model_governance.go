package handler

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/governance"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

func modelLedger(s interfaces.ModelService) *governance.Service {
	if g, ok := s.(interface{ Governance() *governance.Service }); ok {
		return g.Governance()
	}
	return nil
}
func probeContext(ctx context.Context, s interfaces.ModelService) context.Context {
	if ledger := modelLedger(s); ledger != nil {
		ctx = api.WithMeter(ctx, ledger)
	}
	return api.WithScope(ctx, api.ModelScope{Source: "probe"})
}
func (h *ModelHandler) adminLedger(c *gin.Context) *governance.Service {
	ctx := c.Request.Context()
	p, ok := types.PrincipalFromContext(ctx)
	_, key := types.APIKeyScopeFromContext(ctx)
	if !ok || p.Type != types.PrincipalWebUser || key || types.TaskInitiatorFromContext(ctx).APIKeyID != 0 {
		c.AbortWithStatus(http.StatusForbidden)
		return nil
	}
	g := modelLedger(h.service)
	if g == nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
	}
	return g
}
func governanceReply(c *gin.Context, data any, err error) {
	switch {
	case err == nil:
		c.JSON(200, gin.H{"success": true, "data": data})
	case errors.Is(err, governance.ErrRevision):
		c.JSON(409, gin.H{"success": false, "message": err.Error()})
	case errors.Is(err, governance.ErrInvalid):
		c.JSON(400, gin.H{"success": false, "message": err.Error()})
	default:
		c.JSON(500, gin.H{"success": false, "message": "model governance unavailable"})
	}
}

// ModelPolicy godoc
// @Summary 查询模型预算和备选模型
// @Tags 模型管理
// @Produce json
// @Success 200 {object} handler.DataResponse{data=governance.Policy}
// @Failure 403 {object} handler.ErrorResponse
// @Security Bearer
// @Router /model-governance/policy [get]
func (h *ModelHandler) ModelPolicy(c *gin.Context) {
	g := h.adminLedger(c)
	if g == nil {
		return
	}
	p, err := g.Policy(c.Request.Context())
	governanceReply(c, p, err)
}

// UpdateModelPolicy godoc
// @Summary 更新模型预算和备选模型
// @Tags 模型管理
// @Accept json
// @Produce json
// @Param request body governance.Policy true "模型策略"
// @Success 200 {object} handler.DataResponse{data=governance.Policy}
// @Failure 409 {object} handler.ErrorResponse
// @Failure 403 {object} handler.ErrorResponse
// @Security Bearer
// @Router /model-governance/policy [put]
func (h *ModelHandler) UpdateModelPolicy(c *gin.Context) {
	g := h.adminLedger(c)
	if g == nil {
		return
	}
	var p governance.Policy
	if c.ShouldBindJSON(&p) != nil {
		governanceReply(c, nil, governance.ErrInvalid)
		return
	}
	p, err := g.Update(c.Request.Context(), p)
	governanceReply(c, p, err)
}

// ModelReport godoc
// @Summary 按 UTC 日期统计模型用量
// @Tags 模型管理
// @Produce json
// @Param start query string false "起始日期 YYYY-MM-DD"
// @Param end query string false "结束日期 YYYY-MM-DD"
// @Param limit query int false "最近调用条数" minimum(1) maximum(100)
// @Success 200 {object} handler.DataResponse{data=governance.Report}
// @Failure 403 {object} handler.ErrorResponse
// @Security Bearer
// @Router /model-governance/usage [get]
func (h *ModelHandler) ModelReport(c *gin.Context) {
	g := h.adminLedger(c)
	if g == nil {
		return
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil {
		governanceReply(c, nil, governance.ErrInvalid)
		return
	}
	report, err := g.Report(c.Request.Context(), c.Query("start"), c.Query("end"), limit)
	governanceReply(c, report, err)
}
