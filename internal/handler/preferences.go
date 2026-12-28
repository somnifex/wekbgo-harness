package handler

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	secutils "github.com/somnifex/wekbgo/internal/utils"
)

// UpdateParserConfig godoc
// @Summary 设置解析配置
// @Tags 系统设置
// @Produce json
// @Accept json
// @Param request body types.ParserEngineConfig true "配置"
// @Success 200 {object} handler.DataResponse{data=types.ParserEngineConfig}
// @Security Bearer
// @Router /system/admin/parser-config [put]
func (h *SystemHandler) UpdateParserConfig(c *gin.Context) {
	ctx := c.Request.Context()
	var cfg types.ParserEngineConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	var previous types.ParserEngineConfig
	if !h.loadPreference(c, service.ParserConfigKey, &previous) {
		return
	}
	merged := types.MergeParserEngineConfigForUpdate(&cfg, &previous)
	if err := validateParserEngineOutboundURLs(merged); err != nil {
		c.Error(errors.NewValidationError(err.Error()))
		return
	}
	h.savePreference(c, service.ParserConfigKey, merged, types.ParserEngineConfigForResponse(merged, true), true)
}

// GetPromptTemplates godoc
// @Summary 查询提示词模板
// @Tags 系统信息
// @Produce json
// @Success 200 {object} handler.DataResponse{data=config.PromptTemplatesConfig}
// @Security Bearer
// @Router /system/prompt-templates [get]
func (h *SystemHandler) GetPromptTemplates(c *gin.Context) {
	// Return prompt templates from config.yaml
	templates := h.cfg.PromptTemplates
	if templates == nil {
		templates = &config.PromptTemplatesConfig{}
	}

	// Determine user language from context (set by Language middleware)
	lang := types.LanguageFromContextOrDefault(c.Request.Context())

	// Build a localized copy so the original config is never mutated
	localized := &config.PromptTemplatesConfig{
		SystemPrompt:          config.LocalizeTemplates(templates.SystemPrompt, lang),
		ContextTemplate:       config.LocalizeTemplates(templates.ContextTemplate, lang),
		Rewrite:               config.LocalizeTemplates(templates.Rewrite, lang),
		Fallback:              config.LocalizeTemplates(templates.Fallback, lang),
		GenerateSessionTitle:  templates.GenerateSessionTitle,
		GenerateSummary:       templates.GenerateSummary,
		GenerateKBDescription: templates.GenerateKBDescription,
		KeywordsExtraction:    templates.KeywordsExtraction,
		AgentSystemPrompt:     config.LocalizeTemplates(templates.AgentSystemPrompt, lang),
		IntentPrompts:         config.LocalizeTemplates(templates.IntentPrompts, lang),
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    localized,
	})
}

// UpdateRetrievalConfig godoc
// @Summary 设置检索配置
// @Tags 系统设置
// @Produce json
// @Accept json
// @Param request body types.RetrievalConfig true "配置"
// @Success 200 {object} handler.DataResponse{data=types.RetrievalConfig}
// @Security Bearer
// @Router /system/admin/retrieval-config [put]
func (h *SystemHandler) UpdateRetrievalConfig(c *gin.Context) {
	ctx := c.Request.Context()

	var cfg types.RetrievalConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}

	// Validate thresholds
	if cfg.VectorThreshold < 0 || cfg.VectorThreshold > 1 {
		c.Error(errors.NewBadRequestError("vector_threshold must be between 0 and 1"))
		return
	}
	if cfg.KeywordThreshold < 0 || cfg.KeywordThreshold > 1 {
		c.Error(errors.NewBadRequestError("keyword_threshold must be between 0 and 1"))
		return
	}
	if cfg.RerankThreshold < -10 || cfg.RerankThreshold > 10 {
		c.Error(errors.NewBadRequestError("rerank_threshold must be between -10 and 10"))
		return
	}
	if cfg.EmbeddingTopK < 0 || cfg.EmbeddingTopK > 200 {
		c.Error(errors.NewBadRequestError("embedding_top_k must be between 0 and 200"))
		return
	}
	if cfg.RerankTopK < 0 || cfg.RerankTopK > 200 {
		c.Error(errors.NewBadRequestError("rerank_top_k must be between 0 and 200"))
		return
	}
	h.savePreference(c, service.RetrievalConfigKey, &cfg, &cfg, false)
}
func validateParserEngineOutboundURLs(cfg *types.ParserEngineConfig) error {
	if cfg == nil {
		return nil
	}
	if endpoint := strings.TrimSpace(cfg.MinerUCompatibleBaseURL); endpoint != "" {
		if _, err := docparser.MinerUCompatibleEndpoint(endpoint); err != nil {
			return err
		}
		if strings.TrimSpace(cfg.MinerUCompatibleAPIKey) == "" || strings.TrimSpace(cfg.MinerUCompatibleModel) == "" {
			return fmt.Errorf("MinerU Compatible 需要模型名及密钥，变更地址后须重新填写密钥")
		}
		if err := secutils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("MinerU Compatible 地址无效")
		}
	}
	if endpoint := strings.TrimSpace(cfg.MinerUEndpoint); endpoint != "" {
		if err := secutils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("mineru_endpoint failed SSRF validation: %v", err)
		}
	}
	if vlmURL := strings.TrimSpace(cfg.MinerUVLMServerURL); vlmURL != "" {
		if err := secutils.ValidateURLForSSRF(vlmURL); err != nil {
			return fmt.Errorf("mineru_vlm_server_url failed SSRF validation: %v", err)
		}
	}
	if odlURL := strings.TrimSpace(cfg.ODLHybridURL); odlURL != "" {
		if err := secutils.ValidateURLForSSRF(odlURL); err != nil {
			return fmt.Errorf("odl_hybrid_url failed SSRF validation: %v", err)
		}
	}
	if endpoint := strings.TrimSpace(cfg.PaddleOCRVLEndpoint); endpoint != "" {
		if err := secutils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("paddleocr_vl_endpoint failed SSRF validation: %v", err)
		}
	}
	return nil
}

// UpdateModelDefaults godoc
// @Summary 设置模型默认值
// @Tags 系统设置
// @Produce json
// @Accept json
// @Param request body types.DefaultSettings true "配置"
// @Success 200 {object} handler.DataResponse{data=types.DefaultSettings}
// @Security Bearer
// @Router /system/admin/model-defaults [put]
func (h *SystemHandler) UpdateModelDefaults(c *gin.Context) {
	ctx := c.Request.Context()

	var cfg types.DefaultSettings
	if err := c.ShouldBindJSON(&cfg); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		_ = c.Error(errors.NewValidationError("Invalid request data").WithDetails(err.Error()))
		return
	}
	cfg.Normalize()
	if h.modelService == nil {
		_ = c.Error(errors.NewServiceUnavailableError("Model service is unavailable"))
		return
	}
	models, err := h.modelService.ListModels(ctx)
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		_ = c.Error(errors.NewInternalServerError("Failed to read models"))
		return
	}
	modelsByID := make(map[string]*types.Model, len(models))
	for _, m := range models {
		if m != nil {
			modelsByID[m.ID] = m
		}
	}
	previous := types.DefaultSettings{}
	if !h.loadPreference(c, service.ModelDefaultsKey, &previous) {
		return
	}
	slots := []struct {
		field    string
		id       string
		previous string
		want     types.ModelType
	}{
		{"chat_model_id", cfg.ChatModelID, previous.ChatModelID, types.ModelTypeKnowledgeQA},
		{"utility_model_id", cfg.UtilityModelID, previous.UtilityModelID, types.ModelTypeKnowledgeQA},
		{"embedding_model_id", cfg.EmbeddingModelID, previous.EmbeddingModelID, types.ModelTypeEmbedding},
		{"rerank_model_id", cfg.RerankModelID, previous.RerankModelID, types.ModelTypeRerank},
		{"vlm_model_id", cfg.VLMModelID, previous.VLMModelID, types.ModelTypeVLLM},
		{"asr_model_id", cfg.ASRModelID, previous.ASRModelID, types.ModelTypeASR},
	}
	for _, slot := range slots {
		if slot.id == "" || slot.id == slot.previous {
			continue
		}
		model, ok := modelsByID[slot.id]
		if !ok {
			_ = c.Error(errors.NewBadRequestError(fmt.Sprintf("%s: model not found", slot.field)))
			return
		}
		if !model.SupportsType(slot.want) {
			_ = c.Error(errors.NewBadRequestError(fmt.Sprintf("%s must be a %s model", slot.field, slot.want)))
			return
		}
		if model.Status != types.ModelStatusActive {
			_ = c.Error(errors.NewBadRequestError(fmt.Sprintf("%s: model is not active", slot.field)))
			return
		}
	}

	h.savePreference(c, service.ModelDefaultsKey, &cfg, &cfg, false)
}

func (h *SystemHandler) loadPreference(c *gin.Context, key string, value any) bool {
	row, err := h.settings.Get(c.Request.Context(), key)
	if err != nil || (row != nil && json.Unmarshal(row.Value, value) != nil) {
		c.AbortWithStatusJSON(500, gin.H{"error": "cannot read settings"})
		return false
	}
	return true
}
func (h *SystemHandler) savePreference(c *gin.Context, key string, value, response any, secret bool) {
	ctx := c.Request.Context()
	uid, _ := types.UserIDFromContext(ctx)
	data, err := json.Marshal(value)
	if err == nil {
		err = h.settings.Upsert(ctx, &types.SystemSetting{Key: key, Value: data, ValueType: "object", Category: "configuration", IsSecret: secret, LastModifiedBy: uid})
	}
	if err != nil {
		c.AbortWithStatusJSON(500, gin.H{"error": "cannot save settings"})
		return
	}
	if h.auditSvc != nil {
		_ = h.auditSvc.Log(ctx, &types.AuditLog{ActorUserID: uid, ActorRole: systemAuditActorRole(ctx), ScopeType: "system", Action: "system.configuration_updated", TargetType: "setting", TargetID: key, Outcome: types.AuditOutcomeSuccess})
	}
	c.JSON(200, gin.H{"success": true, "data": response})
}

// GetModelDefaults godoc
// @Summary 查询模型默认值
// @Tags 系统信息
// @Produce json
// @Success 200 {object} handler.DataResponse{data=types.DefaultSettings}
// @Security Bearer
// @Router /system/model-defaults [get]
func (h *SystemHandler) GetModelDefaults(c *gin.Context) {
	var cfg types.DefaultSettings
	if h.loadPreference(c, service.ModelDefaultsKey, &cfg) {
		cfg.Normalize()
		c.JSON(200, gin.H{"success": true, "data": cfg})
	}
}

// GetParserConfig godoc
// @Summary 查询解析配置
// @Tags 系统设置
// @Produce json
// @Success 200 {object} handler.DataResponse{data=types.ParserEngineConfig}
// @Security Bearer
// @Router /system/admin/parser-config [get]
func (h *SystemHandler) GetParserConfig(c *gin.Context) {
	var cfg types.ParserEngineConfig
	if h.loadPreference(c, service.ParserConfigKey, &cfg) {
		c.JSON(200, gin.H{"success": true, "data": types.ParserEngineConfigForResponse(&cfg, true)})
	}
}

// GetRetrievalConfig godoc
// @Summary 查询检索配置
// @Tags 系统设置
// @Produce json
// @Success 200 {object} handler.DataResponse{data=types.RetrievalConfig}
// @Security Bearer
// @Router /system/admin/retrieval-config [get]
func (h *SystemHandler) GetRetrievalConfig(c *gin.Context) {
	var cfg types.RetrievalConfig
	if h.loadPreference(c, service.RetrievalConfigKey, &cfg) {
		c.JSON(200, gin.H{"success": true, "data": cfg})
	}
}

// IdentityMapping godoc
// @Summary 查询应用外部用户映射
// @Tags API 密钥
// @Produce json
// @Param key_id path integer true "密钥 ID"
// @Success 200 {object} handler.DataResponse{data=identityMappingView}
// @Security Bearer
// @Router /api-keys/{key_id}/identity [get]

// @Summary 更新应用外部用户映射
// @Tags API 密钥
// @Description users 是外部标识到本地用户 ID 的完整映射。非空映射需至少 32 字节的签名密钥，省略 secret 沿用原密钥。清空 users 同时移除密钥。
// @Accept json
// @Produce json
// @Param key_id path integer true "密钥 ID"
// @Param request body types.IdentityMapping true "外部用户映射与签名密钥"
// @Success 200 {object} handler.DataResponse{data=identityMappingView} "返回 users 和 configured，隐藏签名密钥"
// @Failure 400 {object} map[string]string "密钥或用户映射无效"
// @Security Bearer
// @Router /api-keys/{key_id}/identity [put]
func (h *SystemHandler) IdentityMapping(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("key_id"), 10, 64)
	if err != nil || id == 0 {
		c.AbortWithStatus(400)
		return
	}
	ctx := c.Request.Context()
	if !h.requireKeyAccess(c, id, true) {
		return
	}
	key := types.IdentityMappingKey(id)
	var current types.IdentityMapping
	if !h.loadPreference(c, key, &current) {
		return
	}
	if c.Request.Method == http.MethodGet {
		c.JSON(200, gin.H{"success": true, "data": gin.H{"users": current.Users, "configured": current.Secret != ""}})
		return
	}
	var req types.IdentityMapping
	if c.ShouldBindJSON(&req) != nil {
		c.AbortWithStatus(400)
		return
	}
	if req.Secret == "" {
		req.Secret = current.Secret
	}
	req.Secret = strings.TrimSpace(req.Secret)
	if len(req.Users) == 0 {
		req.Secret = ""
	} else if len(req.Secret) < 32 {
		c.AbortWithStatusJSON(400, gin.H{"error": "signing secret must be at least 32 bytes"})
		return
	}
	for external, local := range req.Users {
		user, err := h.userSvc.GetUserByID(ctx, local)
		if external == "" || strings.TrimSpace(external) != external || len(external) > 128 || err != nil || user == nil || !user.IsActive {
			c.AbortWithStatus(400)
			return
		}
	}
	h.savePreference(c, key, &req, gin.H{"users": req.Users, "configured": req.Secret != ""}, true)
}
