package handler

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"math/rand"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/assets"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/handler/dto"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	modelapi "github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/asr"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/models/rerank"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
)

// InitializationHandler 初始化处理器
type InitializationHandler struct {
	config *config.Config

	modelService     interfaces.ModelService
	channels         interfaces.ModelChannelRepository
	kbService        interfaces.KnowledgeBaseService
	kbRepository     interfaces.KnowledgeBaseRepository
	knowledgeService interfaces.KnowledgeService
	documentReader   interfaces.DocumentReader
	pooler           embedding.EmbedderPooler
	storageResolver  interfaces.StorageBackendResolver
}

// NewInitializationHandler 创建初始化处理器
func NewInitializationHandler(
	config *config.Config,

	modelService interfaces.ModelService,
	channels interfaces.ModelChannelRepository,
	kbService interfaces.KnowledgeBaseService,
	kbRepository interfaces.KnowledgeBaseRepository,
	knowledgeService interfaces.KnowledgeService,
	documentReader interfaces.DocumentReader,
	pooler embedding.EmbedderPooler,
	storageResolver interfaces.StorageBackendResolver,
) *InitializationHandler {
	return &InitializationHandler{
		config: config,

		modelService:     modelService,
		channels:         channels,
		kbService:        kbService,
		kbRepository:     kbRepository,
		knowledgeService: knowledgeService,
		documentReader:   documentReader,
		pooler:           pooler,
		storageResolver:  storageResolver,
	}
}

// KBModelConfigRequest 指定知识库使用的模型及可选的处理和存储配置。
type KBModelConfigRequest struct {
	LLMModelID       string `json:"llmModelId"       binding:"required"`
	EmbeddingModelID string `json:"embeddingModelId"` // optional when RAG indexing is disabled
	VLMConfig        *struct {
		Enabled             *bool   `json:"enabled"`
		ModelID             *string `json:"model_id"`
		DescriptionLanguage *string `json:"description_language"`
		CustomInstructions  *string `json:"custom_instructions"`
	} `json:"vlm_config"`
	ASRConfig *struct {
		Enabled  *bool   `json:"enabled"`
		ModelID  *string `json:"model_id"`
		Language *string `json:"language"`
	} `json:"asr_config"`

	// 文档分块配置
	DocumentSplitting struct {
		ChunkSize         *int                      `json:"chunkSize"`
		ChunkOverlap      *int                      `json:"chunkOverlap"`
		Separators        *[]string                 `json:"separators"`
		ParserEngineRules *[]types.ParserEngineRule `json:"parserEngineRules,omitempty"`
		EnableParentChild *bool                     `json:"enableParentChild"`
		ParentChunkSize   *int                      `json:"parentChunkSize,omitempty"`
		ChildChunkSize    *int                      `json:"childChunkSize,omitempty"`
		// Strategy / TokenLimit / Languages use pointer types so the
		// handler can distinguish "field absent in payload" (no change)
		// from "field present with empty/zero value" (clear / disable).
		// Without that distinction, users could set strategy="auto" once
		// but never reset it back to legacy / unset.
		Strategy                  *string   `json:"strategy,omitempty"`
		TokenLimit                *int      `json:"tokenLimit,omitempty"`
		Languages                 *[]string `json:"languages,omitempty"`
		TableMetadataInstructions *string   `json:"tableMetadataInstructions,omitempty"`
	} `json:"documentSplitting"`

	// 多模态开关独立于存储实例绑定。
	Multimodal struct {
		Enabled *bool `json:"enabled"`
	} `json:"multimodal"`

	// 可选的存储类型。填写时须与目标实例匹配。仅传类型时校验已绑定实例，未绑定则返回 400。
	StorageProvider string `json:"storageProvider"`
	// 存储实例 ID。首次绑定或切换时必填，实例须已启用且类型在部署允许范围内。已有文件的知识库须先迁移存储。
	StorageBackendID string `json:"storageBackendId"`

	// 知识图谱配置
	NodeExtract struct {
		Enabled            *bool                  `json:"enabled"`
		Text               *string                `json:"text"`
		Tags               *[]string              `json:"tags"`
		Nodes              *[]types.GraphNode     `json:"nodes"`
		Relations          *[]types.GraphRelation `json:"relations"`
		CustomInstructions *string                `json:"customInstructions"`
	} `json:"nodeExtract"`

	// 问题生成配置
	QuestionGeneration struct {
		ModelID            *string `json:"modelId,omitempty"`
		Enabled            *bool   `json:"enabled"`
		QuestionCount      *int    `json:"questionCount"`
		CustomInstructions *string `json:"customInstructions"`
	} `json:"questionGeneration"`
}

// InitializationRequest 初始化请求结构
type InitializationRequest struct {
	LLMModelID       string `json:"llmModelId" binding:"required"`
	EmbeddingModelID string `json:"embeddingModelId" binding:"required"`
	Multimodal       struct {
		Enabled bool   `json:"enabled"`
		ModelID string `json:"modelId"`
		// 可选的存储类型。填写时须与目标实例匹配。仅传类型时校验已绑定实例，未绑定则返回 400。
		StorageType string `json:"storageType"`
		// 存储实例 ID。首次绑定或切换时必填，实例须已启用且类型在部署允许范围内。已有文件的知识库须先迁移存储。
		StorageBackendID string `json:"storageBackendId"`
	} `json:"multimodal"`

	DocumentSplitting struct {
		ChunkSize    int      `json:"chunkSize" binding:"omitempty,min=100,max=10000"`
		ChunkOverlap int      `json:"chunkOverlap" binding:"min=0"`
		Separators   []string `json:"separators" binding:"required,min=1"`
	} `json:"documentSplitting" binding:"required"`

	NodeExtract struct {
		Enabled bool     `json:"enabled"`
		Text    string   `json:"text"`
		Tags    []string `json:"tags"`
		Nodes   []struct {
			Name       string   `json:"name"`
			Attributes []string `json:"attributes"`
		} `json:"nodes"`
		Relations []struct {
			Node1 string `json:"node1"`
			Node2 string `json:"node2"`
			Type  string `json:"type"`
		} `json:"relations"`
	} `json:"nodeExtract"`

	QuestionGeneration struct {
		Enabled       bool `json:"enabled"`
		QuestionCount int  `json:"questionCount"`
	} `json:"questionGeneration"`
}

// UpdateKBConfig godoc
// @Summary      更新知识库配置
// @Tags 初始化与模型测试
// @Description  更新知识库的模型、分块和存储等配置。storageBackendId 和 storageProvider 均为空时保留原绑定。网页用户可通过 GET /storage-backends/options 查询可选实例。
// @Accept       json
// @Produce      json
// @Param        kbId     path      string               true  "知识库ID"
// @Param        request  body      KBModelConfigRequest true  "配置请求"
// @Success      200      {object}  handler.MessageResponse  "更新成功"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Failure      404      {object}  handler.ErrorResponse         "知识库不存在"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_kbs"]}
// @Router       /initialization/config/{kbId} [put]
func (h *InitializationHandler) UpdateKBConfig(c *gin.Context) {
	ctx := c.Request.Context()
	kbIdStr := utils.SanitizeForLog(c.Param("kbId"))

	var req KBModelConfigRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse KB config request", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	kb, err := h.kbService.GetKnowledgeBaseByID(ctx, kbIdStr)
	if err != nil {
		_ = c.Error(kbSaveError(ctx, err))
		return
	}
	if kb == nil {
		_ = c.Error(errors.NewNotFoundError("知识库不存在"))
		return
	}
	_, err = kbSettingsAccess(c, kb)
	if err != nil {
		_ = c.Error(err)
		return
	}

	if size := req.DocumentSplitting.ChunkSize; size != nil {
		if err := service.ValidateChunkSize(*size); err != nil {
			_ = c.Error(err)
			return
		}
	}
	questionModelID, err := h.resolveQuestionGenerationModel(
		ctx, req.QuestionGeneration.ModelID, kb.QuestionGenerationConfig,
	)
	if err != nil {
		_ = c.Error(err)
		return
	}

	bindings := service.KBModelBindings{Summary: &req.LLMModelID}
	if req.EmbeddingModelID != "" {
		bindings.Embedding = &req.EmbeddingModelID
	}
	vision, speech := kb.VLMConfig, kb.ASRConfig
	if req.Multimodal.Enabled != nil || req.VLMConfig != nil {
		bindings.Vision = &vision
	}
	if req.ASRConfig != nil {
		bindings.Speech = &speech
	}
	// Merge only supplied fields: model-only requests must preserve KB settings.
	if req.Multimodal.Enabled != nil {
		vision.Enabled = *req.Multimodal.Enabled
	}
	if req.VLMConfig != nil {
		if req.VLMConfig.Enabled != nil {
			vision.Enabled = *req.VLMConfig.Enabled
		}
		if req.VLMConfig.ModelID != nil {
			vision.ModelID = *req.VLMConfig.ModelID
		}
		if req.VLMConfig.DescriptionLanguage != nil {
			vision.DescriptionLanguage = *req.VLMConfig.DescriptionLanguage
		}
		if req.VLMConfig.CustomInstructions != nil {
			vision.CustomInstructions = *req.VLMConfig.CustomInstructions
		}
	}
	// 两个开关同时提交且取值冲突时，任一显式关闭都优先于开启。
	if (req.Multimodal.Enabled != nil && !*req.Multimodal.Enabled) ||
		(req.VLMConfig != nil && req.VLMConfig.Enabled != nil && !*req.VLMConfig.Enabled) {
		vision.Enabled = false
	}
	if req.ASRConfig != nil {
		if req.ASRConfig.Enabled != nil {
			speech.Enabled = *req.ASRConfig.Enabled
		}
		if req.ASRConfig.ModelID != nil {
			speech.ModelID = *req.ASRConfig.ModelID
		}
		if req.ASRConfig.Language != nil {
			speech.Language = *req.ASRConfig.Language
		}
	}
	if err := bindings.Validate(ctx, h.modelService); err != nil {
		_ = c.Error(err)
		return
	}
	if bindings.Embedding != nil && kb.EmbeddingModelID != "" && kb.EmbeddingModelID != req.EmbeddingModelID {
		list, err := h.knowledgeService.ListPagedKnowledgeByKnowledgeBaseID(ctx, kbIdStr, &types.Pagination{Page: 1, PageSize: 1}, types.KnowledgeListFilter{})
		if err != nil || list == nil {
			_ = c.Error(errors.NewInternalServerError("无法确认知识库是否已有文件"))
			return
		}
		if list.Total > 0 {
			_ = c.Error(errors.NewBadRequestError("知识库中已有文件，无法修改Embedding模型"))
			return
		}
	}
	kb.SummaryModelID = req.LLMModelID
	if bindings.Embedding != nil {
		kb.EmbeddingModelID = req.EmbeddingModelID
	}
	kb.VLMConfig, kb.ASRConfig = vision, speech
	if req.DocumentSplitting.ChunkSize != nil {
		kb.ChunkingConfig.ChunkSize = *req.DocumentSplitting.ChunkSize
	}
	if req.DocumentSplitting.ChunkOverlap != nil {
		kb.ChunkingConfig.ChunkOverlap = *req.DocumentSplitting.ChunkOverlap
	}
	if req.DocumentSplitting.Separators != nil {
		kb.ChunkingConfig.Separators = *req.DocumentSplitting.Separators
	}
	if req.DocumentSplitting.ParserEngineRules != nil {
		kb.ChunkingConfig.ParserEngineRules = *req.DocumentSplitting.ParserEngineRules
	}
	if req.DocumentSplitting.EnableParentChild != nil {
		kb.ChunkingConfig.EnableParentChild = *req.DocumentSplitting.EnableParentChild
	}
	if req.DocumentSplitting.ParentChunkSize != nil {
		kb.ChunkingConfig.ParentChunkSize = *req.DocumentSplitting.ParentChunkSize
	}
	if req.DocumentSplitting.ChildChunkSize != nil {
		kb.ChunkingConfig.ChildChunkSize = *req.DocumentSplitting.ChildChunkSize
	}
	if req.DocumentSplitting.Strategy != nil {
		kb.ChunkingConfig.Strategy = *req.DocumentSplitting.Strategy
	}
	if req.DocumentSplitting.TokenLimit != nil {
		kb.ChunkingConfig.TokenLimit = *req.DocumentSplitting.TokenLimit
	}
	if req.DocumentSplitting.Languages != nil {
		kb.ChunkingConfig.Languages = *req.DocumentSplitting.Languages
	}
	if req.DocumentSplitting.TableMetadataInstructions != nil {
		kb.ChunkingConfig.TableMetadataInstructions = strings.TrimSpace(*req.DocumentSplitting.TableMetadataInstructions)
	}
	if err := docparser.ValidateParserEngineRules(kb.ChunkingConfig.ParserEngineRules); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	if err := h.applyKBStorageBinding(ctx, kb, kbIdStr, &req); err != nil {
		_ = c.Error(err)
		return
	}

	if req.NodeExtract.Enabled != nil ||
		req.NodeExtract.Text != nil ||
		req.NodeExtract.Tags != nil ||
		req.NodeExtract.Nodes != nil ||
		req.NodeExtract.Relations != nil ||
		req.NodeExtract.CustomInstructions != nil {
		if kb.ExtractConfig == nil {
			kb.ExtractConfig = &types.ExtractConfig{}
		}
		if req.NodeExtract.Enabled != nil {
			kb.ExtractConfig.Enabled = *req.NodeExtract.Enabled
		}
		if req.NodeExtract.Text != nil {
			kb.ExtractConfig.Text = *req.NodeExtract.Text
		}
		if req.NodeExtract.Tags != nil {
			kb.ExtractConfig.Tags = *req.NodeExtract.Tags
		}
		if req.NodeExtract.Nodes != nil {
			kb.ExtractConfig.Nodes = make([]*types.GraphNode, len(*req.NodeExtract.Nodes))
			for i := range *req.NodeExtract.Nodes {
				kb.ExtractConfig.Nodes[i] = &(*req.NodeExtract.Nodes)[i]
			}
		}
		if req.NodeExtract.Relations != nil {
			kb.ExtractConfig.Relations = make([]*types.GraphRelation, len(*req.NodeExtract.Relations))
			for i := range *req.NodeExtract.Relations {
				kb.ExtractConfig.Relations[i] = &(*req.NodeExtract.Relations)[i]
			}
		}
		if req.NodeExtract.CustomInstructions != nil {
			kb.ExtractConfig.CustomInstructions = strings.TrimSpace(*req.NodeExtract.CustomInstructions)
		}
		if err := validateExtractConfig(kb.ExtractConfig); err != nil {
			logger.Error(ctx, "Invalid extract configuration", err)
			_ = c.Error(err)
			return
		}
	}
	if req.QuestionGeneration.Enabled != nil ||
		req.QuestionGeneration.QuestionCount != nil ||
		req.QuestionGeneration.CustomInstructions != nil ||
		req.QuestionGeneration.ModelID != nil {
		firstEnable := kb.QuestionGenerationConfig == nil || !kb.QuestionGenerationConfig.Enabled
		if kb.QuestionGenerationConfig == nil {
			kb.QuestionGenerationConfig = &types.QuestionGenerationConfig{}
		}
		if req.QuestionGeneration.Enabled != nil {
			kb.QuestionGenerationConfig.Enabled = *req.QuestionGeneration.Enabled
		}
		if req.QuestionGeneration.QuestionCount != nil {
			kb.QuestionGenerationConfig.QuestionCount = *req.QuestionGeneration.QuestionCount
		}
		if req.QuestionGeneration.CustomInstructions != nil {
			kb.QuestionGenerationConfig.CustomInstructions = strings.TrimSpace(
				*req.QuestionGeneration.CustomInstructions,
			)
		}
		kb.QuestionGenerationConfig.ModelID = questionModelID
		// Default only a first enable without an explicit count.
		if firstEnable && req.QuestionGeneration.Enabled != nil && *req.QuestionGeneration.Enabled &&
			req.QuestionGeneration.QuestionCount == nil && kb.QuestionGenerationConfig.QuestionCount <= 0 {
			kb.QuestionGenerationConfig.QuestionCount = 3
		}
		if req.QuestionGeneration.QuestionCount != nil && kb.QuestionGenerationConfig.QuestionCount > 10 {
			kb.QuestionGenerationConfig.QuestionCount = 10
		}
	}
	types.NormalizeKnowledgeBasePromptInstructions(kb)
	if err := validateKnowledgeBasePromptInstructions(kb); err != nil {
		c.Error(err)
		return
	}

	if err := h.kbRepository.UpdateKnowledgeBase(ctx, kb); err != nil {
		_ = c.Error(kbSaveError(ctx, err))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "配置更新成功",
	})
}

func kbSettingsAccess(c *gin.Context, kb *types.KnowledgeBase) (bool, error) {
	if _, err := access.ResolveKB(c.Request.Context(), kb, types.KBManage); err != nil {
		return false, kbAccessHTTPError(err)
	}
	return true, nil
}

func (h *InitializationHandler) applyKBStorageBinding(
	ctx context.Context, kb *types.KnowledgeBase, kbID string, req *KBModelConfigRequest,
) error {
	backendID := strings.TrimSpace(req.StorageBackendID)
	provider := strings.ToLower(strings.TrimSpace(req.StorageProvider))
	if backendID == "" && provider == "" {
		return nil
	}
	if h.storageResolver == nil {
		return errors.NewBadRequestError("Storage backend is unavailable")
	}
	oldID := ""
	if kb.StorageBackendID != nil {
		oldID = strings.TrimSpace(*kb.StorageBackendID)
	}
	if backendID == "" {
		backendID = oldID
		if backendID == "" {
			return errors.NewBadRequestError("Storage backend ID is required")
		}
	}
	backend, resolveErr := h.storageResolver.ResolveBackend(ctx, backendID, provider)
	if resolveErr != nil || backend == nil {
		return errors.NewBadRequestError("Storage backend is unavailable")
	}
	if !isStorageProviderAllowed(backend.Provider) {
		return errors.NewBadRequestError("Storage provider is not allowed by STORAGE_ALLOW_LIST")
	}
	if oldID != backend.ID {
		knowledgeList, listErr := h.knowledgeService.ListPagedKnowledgeByKnowledgeBaseID(ctx,
			kbID, &types.Pagination{Page: 1, PageSize: 1}, types.KnowledgeListFilter{})
		if listErr != nil || knowledgeList == nil {
			return errors.NewInternalServerError("Failed to check files before changing storage backend")
		}
		if knowledgeList.Total > 0 {
			return errors.NewBadRequestError(
				"Storage backend cannot be changed while the knowledge base contains files; migrate storage first")
		}
	}
	kb.StorageBackendID = &backend.ID
	kb.SetStorageProvider(backend.Provider)
	return nil
}

// InitializeByKB godoc
// @Summary      初始化知识库配置
// @Tags 初始化与模型测试
// @Description  初始化知识库配置。multimodal.storageBackendId 和 multimodal.storageType 均为空时保留原绑定。关闭多模态不会解除绑定。
// @Accept       json
// @Produce      json
// @Param        kbId     path      string  true  "知识库ID"
// @Param        request  body      handler.InitializationRequest  true  "初始化请求"
// @Success      200      {object}  handler.DataMessageResponse{data=initializationResult}  "初始化成功"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Failure      404      {object}  handler.ErrorResponse         "知识库不存在"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["manage_kbs"]}
// @Router       /initialization/initialize/{kbId} [post]
func (h *InitializationHandler) InitializeByKB(c *gin.Context) {
	ctx := c.Request.Context()
	kbIdStr := utils.SanitizeForLog(c.Param("kbId"))

	req, err := h.bindInitializationRequest(ctx, c)
	if err != nil {
		c.Error(err)
		return
	}

	logger.Infof(
		ctx,
		"Starting knowledge base configuration update, kbId: %s, request: %s",
		utils.SanitizeForLog(kbIdStr),
		utils.SanitizeForLog(utils.ToJSON(req)),
	)

	kb, err := h.getKnowledgeBaseForInitialization(ctx, kbIdStr)
	if err != nil {
		c.Error(err)
		return
	}

	if err := validateNodeExtractConfig(ctx, req); err != nil {
		c.Error(err)
		return
	}

	if err := h.applyKBStorageBinding(ctx, kb, kbIdStr, &KBModelConfigRequest{
		StorageBackendID: req.Multimodal.StorageBackendID,
		StorageProvider:  req.Multimodal.StorageType,
	}); err != nil {
		c.Error(err)
		return
	}

	processedModels, err := h.processInitializationModels(ctx, req)
	if err != nil {
		c.Error(err)
		return
	}

	h.applyKnowledgeBaseInitialization(kb, req, processedModels)
	if err := docparser.ValidateParserEngineRules(kb.ChunkingConfig.ParserEngineRules); err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	if err := h.kbRepository.UpdateKnowledgeBase(ctx, kb); err != nil {
		_ = c.Error(kbSaveError(ctx, err))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "知识库配置更新成功",
		"data": gin.H{
			// Use the response DTO because a resolved model can contain channel credentials.
			"models":         dto.NewModelResponses(ctx, processedModels),
			"knowledge_base": kb,
		},
	})
}

func (h *InitializationHandler) bindInitializationRequest(ctx context.Context, c *gin.Context) (*InitializationRequest, error) {
	var req InitializationRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse initialization request", err)
		return nil, errors.NewBadRequestError(err.Error())
	}
	return &req, nil
}

func (h *InitializationHandler) getKnowledgeBaseForInitialization(ctx context.Context, kbIdStr string) (*types.KnowledgeBase, error) {
	kb, err := h.kbService.GetKnowledgeBaseByID(ctx, kbIdStr)
	if err != nil {
		// The repo's not-found sentinel must surface as 404, not 500.
		// Without this, every probe of a stale kb id from the
		// initialization flow burns ops attention with a fake server
		// error. See knowledgebase.go:validateAndGetKnowledgeBase.
		if stderrors.Is(err, repository.ErrKnowledgeBaseNotFound) {
			return nil, errors.NewNotFoundError("知识库不存在")
		}
		logger.ErrorWithFields(ctx, err, map[string]interface{}{"kbId": utils.SanitizeForLog(kbIdStr)})
		return nil, errors.NewInternalServerError("获取知识库信息失败: " + err.Error())
	}
	if kb == nil {
		logger.Error(ctx, "Knowledge base not found")
		return nil, errors.NewNotFoundError("知识库不存在")
	}
	return kb, nil
}

func validateNodeExtractConfig(ctx context.Context, req *InitializationRequest) error {
	if !req.NodeExtract.Enabled {
		return nil
	}
	if strings.ToLower(os.Getenv("NEO4J_ENABLE")) != "true" {
		logger.Error(ctx, "Node Extractor configuration incomplete")
		return errors.NewBadRequestError("请正确配置环境变量NEO4J_ENABLE")
	}
	if req.NodeExtract.Text == "" || len(req.NodeExtract.Tags) == 0 {
		logger.Error(ctx, "Node Extractor configuration incomplete")
		return errors.NewBadRequestError("Node Extractor配置不完整")
	}
	if len(req.NodeExtract.Nodes) == 0 || len(req.NodeExtract.Relations) == 0 {
		logger.Error(ctx, "Node Extractor configuration incomplete")
		return errors.NewBadRequestError("请先提取实体和关系")
	}
	return nil
}

func (h *InitializationHandler) processInitializationModels(ctx context.Context, req *InitializationRequest) ([]*types.Model, error) {
	var rows []*types.Model
	for _, slot := range []struct {
		id   string
		kind types.ModelType
	}{{req.LLMModelID, types.ModelTypeKnowledgeQA}, {req.EmbeddingModelID, types.ModelTypeEmbedding}, {req.Multimodal.ModelID, types.ModelTypeVLLM}} {
		if slot.kind == types.ModelTypeVLLM && !req.Multimodal.Enabled {
			continue
		}
		m, err := h.modelService.GetModelByID(ctx, slot.id)
		if err != nil || !m.SupportsType(slot.kind) {
			return nil, errors.NewBadRequestError("missing or unavailable model: " + string(slot.kind))
		}
		rows = append(rows, m)
	}
	return rows, nil
}

func (h *InitializationHandler) applyKnowledgeBaseInitialization(
	kb *types.KnowledgeBase,
	req *InitializationRequest,
	processedModels []*types.Model,
) {
	embeddingModelID, llmModelID, vlmModelID := req.EmbeddingModelID, req.LLMModelID, req.Multimodal.ModelID

	kb.SummaryModelID = llmModelID
	kb.EmbeddingModelID = embeddingModelID

	kb.ChunkingConfig = types.ChunkingConfig{
		ChunkSize:    req.DocumentSplitting.ChunkSize,
		ChunkOverlap: req.DocumentSplitting.ChunkOverlap,
		Separators:   req.DocumentSplitting.Separators,
	}

	if req.Multimodal.Enabled {
		kb.VLMConfig = types.VLMConfig{
			Enabled: req.Multimodal.Enabled,
			ModelID: vlmModelID,
		}

	} else {
		kb.VLMConfig = types.VLMConfig{}
	}

	if req.NodeExtract.Enabled {
		kb.ExtractConfig = &types.ExtractConfig{
			Text:      req.NodeExtract.Text,
			Tags:      req.NodeExtract.Tags,
			Nodes:     make([]*types.GraphNode, 0),
			Relations: make([]*types.GraphRelation, 0),
		}
		for _, rnode := range req.NodeExtract.Nodes {
			node := &types.GraphNode{
				Name:       rnode.Name,
				Attributes: rnode.Attributes,
			}
			kb.ExtractConfig.Nodes = append(kb.ExtractConfig.Nodes, node)
		}
		for _, relation := range req.NodeExtract.Relations {
			kb.ExtractConfig.Relations = append(kb.ExtractConfig.Relations, &types.GraphRelation{
				Node1: relation.Node1,
				Node2: relation.Node2,
				Type:  relation.Type,
			})
		}
	}
}

// GetCurrentConfigByKB godoc
// @Summary      获取知识库配置
// @Tags 初始化与模型测试
// @Description  根据知识库ID获取当前配置信息
// @Accept       json
// @Produce      json
// @Param        kbId  path      string  true  "知识库ID"
// @Success      200   {object}  handler.DataResponse{data=initializationConfigView}  "配置信息"
// @Failure      404   {object}  handler.ErrorResponse         "知识库不存在"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"application","anyOf":["retrieve"]}
// @Router       /initialization/config/{kbId} [get]
func (h *InitializationHandler) GetCurrentConfigByKB(c *gin.Context) {
	ctx := c.Request.Context()
	kbIdStr := utils.SanitizeForLog(c.Param("kbId"))

	logger.Info(ctx, "Getting configuration for knowledge base")

	kb, err := h.kbService.GetKnowledgeBaseByID(ctx, kbIdStr)
	if err != nil {
		if stderrors.Is(err, repository.ErrKnowledgeBaseNotFound) {
			c.Error(errors.NewNotFoundError("知识库不存在"))
			return
		}
		logger.Error(ctx, "Failed to get knowledge base", err)
		c.Error(errors.NewInternalServerError("获取知识库信息失败: " + err.Error()))
		return
	}

	if kb == nil {
		logger.Error(ctx, "Knowledge base not found")
		c.Error(errors.NewNotFoundError("知识库不存在"))
		return
	}

	// 根据知识库的模型ID获取特定模型
	var models []*types.Model
	modelIDs := []string{
		kb.EmbeddingModelID,
		kb.SummaryModelID,
		kb.VLMConfig.ModelID,
	}

	for _, modelID := range modelIDs {
		if modelID != "" {
			model, err := h.modelService.GetModelForEdit(ctx, modelID)
			if err != nil {
				logger.Warn(ctx, "Failed to get model", err)
				// 如果模型不存在或获取失败，继续处理其他模型
				continue
			}
			if model != nil {
				models = append(models, model)
			}
		}
	}

	knowledgeList, err := h.knowledgeService.ListPagedKnowledgeByKnowledgeBaseID(ctx,
		kbIdStr, &types.Pagination{
			Page:     1,
			PageSize: 1,
		}, types.KnowledgeListFilter{})
	hasFiles := err == nil && knowledgeList != nil && knowledgeList.Total > 0

	config := h.buildConfigResponse(ctx, models, kb, hasFiles)

	logger.Info(ctx, "Knowledge base configuration retrieved successfully")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    config,
	})
}

// buildConfigResponse 构建配置响应数据
func (h *InitializationHandler) buildConfigResponse(ctx context.Context, models []*types.Model,
	kb *types.KnowledgeBase, hasFiles bool,
) map[string]interface{} {
	config := map[string]interface{}{
		"hasFiles": hasFiles,
	}
	for _, model := range models {
		if model == nil {
			continue
		}
		item := map[string]any{"modelId": model.ID, "modelName": model.Name, "source": model.Source, "channelId": model.ChannelID}
		if model.ID == kb.SummaryModelID {
			config["llm"] = item
		}
		if model.ID == kb.EmbeddingModelID {
			item["dimension"] = model.Parameters.EmbeddingParameters.Dimension
			config["embedding"] = item
		}
		if model.ID == kb.VLMConfig.ModelID {
			config["multimodal"] = map[string]any{"enabled": true, "vlm": item, "modelId": model.ID}
		}
	}
	// 按模型与当前存储配置判断多模态设置。
	storageProvider := kb.GetStorageProvider()
	hasMultimodal := (kb.VLMConfig.IsEnabled() ||
		(storageProvider != "" && storageProvider != "local"))
	if config["multimodal"] == nil {
		config["multimodal"] = map[string]interface{}{
			"enabled": hasMultimodal,
		}
	} else {
		config["multimodal"].(map[string]interface{})["enabled"] = hasMultimodal
	}
	if kb.VLMConfig.DescriptionLanguage != "" || kb.VLMConfig.CustomInstructions != "" {
		if config["multimodal"] == nil {
			config["multimodal"] = map[string]interface{}{
				"enabled": hasMultimodal,
			}
		}
		multimodal := config["multimodal"].(map[string]interface{})
		if kb.VLMConfig.DescriptionLanguage != "" {
			multimodal["descriptionLanguage"] = kb.VLMConfig.DescriptionLanguage
		}
		if kb.VLMConfig.CustomInstructions != "" {
			multimodal["customInstructions"] = kb.VLMConfig.CustomInstructions
		}
	}

	// 添加知识库的文档分割配置
	if kb != nil {
		ds := map[string]interface{}{
			"chunkSize":    kb.ChunkingConfig.ChunkSize,
			"chunkOverlap": kb.ChunkingConfig.ChunkOverlap,
			"separators":   kb.ChunkingConfig.Separators,
		}
		if kb.ChunkingConfig.Strategy != "" {
			ds["strategy"] = kb.ChunkingConfig.Strategy
		}
		if kb.ChunkingConfig.TokenLimit > 0 {
			ds["tokenLimit"] = kb.ChunkingConfig.TokenLimit
		}
		if len(kb.ChunkingConfig.Languages) > 0 {
			ds["languages"] = kb.ChunkingConfig.Languages
		}
		if kb.ChunkingConfig.TableMetadataInstructions != "" {
			ds["tableMetadataInstructions"] = kb.ChunkingConfig.TableMetadataInstructions
		}
		config["documentSplitting"] = ds

		effectiveProvider := kb.GetStorageProvider()
		if effectiveProvider != "" && effectiveProvider != "local" {
			if config["multimodal"] == nil {
				config["multimodal"] = map[string]interface{}{
					"enabled": true,
				}
			}
			multimodal := config["multimodal"].(map[string]interface{})
			multimodal["storageType"] = effectiveProvider

		}
	}

	if kb.ExtractConfig != nil {
		nodeExtract := map[string]interface{}{
			"enabled":   kb.ExtractConfig.Enabled,
			"text":      kb.ExtractConfig.Text,
			"tags":      kb.ExtractConfig.Tags,
			"nodes":     kb.ExtractConfig.Nodes,
			"relations": kb.ExtractConfig.Relations,
		}
		if kb.ExtractConfig.CustomInstructions != "" {
			nodeExtract["customInstructions"] = kb.ExtractConfig.CustomInstructions
		}
		config["nodeExtract"] = nodeExtract
	} else {
		config["nodeExtract"] = map[string]interface{}{
			"enabled": false,
		}
	}

	if kb.QuestionGenerationConfig != nil {
		config["questionGeneration"] = map[string]interface{}{
			"enabled":            kb.QuestionGenerationConfig.Enabled,
			"questionCount":      kb.QuestionGenerationConfig.QuestionCount,
			"modelId":            kb.QuestionGenerationConfig.ModelID,
			"customInstructions": kb.QuestionGenerationConfig.CustomInstructions,
		}
	} else {
		config["questionGeneration"] = map[string]interface{}{
			"enabled": false,
		}
	}

	return config
}

// ModelTestRequest describes a draft against a saved channel, or a saved model.
type ModelTestRequest struct {
	ChannelID                 string                   `json:"channelId,omitempty"`
	ModelID                   string                   `json:"modelId,omitempty"`
	ModelName                 string                   `json:"modelName,omitempty"`
	Vision                    bool                     `json:"vision,omitempty"`
	Dimension                 int                      `json:"dimension,omitempty"`
	SupportsDimensionOverride bool                     `json:"supportsDimensionOverride,omitempty"`
	ExtraConfig               map[string]string        `json:"extraConfig,omitempty"`
	Spec                      *types.ModelSpecOverride `json:"spec,omitempty"`
}

func (h *InitializationHandler) loadTestModel(c *gin.Context, req ModelTestRequest, kind types.ModelType) *types.Model {
	ctx := c.Request.Context()
	if (req.ChannelID == "") == (req.ModelID == "") {
		_ = c.Error(errors.NewBadRequestError("provide either channelId or modelId"))
		return nil
	}
	var model *types.Model
	if req.ModelID != "" {
		m, err := h.modelService.GetModelByID(ctx, req.ModelID)
		if err != nil || !m.SupportsType(kind) {
			_ = c.Error(errors.NewBadRequestError("model unavailable"))
			return nil
		}
		copyModel := *m
		copyModel.Parameters = m.Parameters.ModelOnly()
		if strings.TrimSpace(req.ModelName) != "" {
			copyModel.Name = strings.TrimSpace(req.ModelName)
		}
		if req.ExtraConfig != nil {
			copyModel.Parameters.ExtraConfig = req.ExtraConfig
		}
		if req.Spec != nil {
			copyModel.Parameters.Spec = req.Spec
		}
		if req.Dimension != 0 {
			copyModel.Parameters.EmbeddingParameters.Dimension = req.Dimension
		}
		if req.SupportsDimensionOverride {
			copyModel.Parameters.EmbeddingParameters.SupportsDimensionOverride = true
		}
		if m.Channel != nil {
			if err := service.BindChannelForProbe(m.Channel, &copyModel); err != nil {
				_ = c.Error(errors.NewBadRequestError(err.Error()))
				return nil
			}
		}
		model = &copyModel
	} else {
		ch, err := h.channels.Get(ctx, req.ChannelID)
		if err != nil || ch.Status != "active" {
			_ = c.Error(errors.NewBadRequestError("channel unavailable"))
			return nil
		}
		model = &types.Model{Name: req.ModelName, Type: kind, Parameters: types.ModelParameters{
			ExtraConfig: req.ExtraConfig, Spec: req.Spec, EmbeddingParameters: types.EmbeddingParameters{
				Dimension: req.Dimension, SupportsDimensionOverride: req.SupportsDimensionOverride,
			},
		}}
		if err := service.BindChannelForProbe(ch, model); err != nil {
			_ = c.Error(errors.NewBadRequestError(err.Error()))
			return nil
		}
	}
	if model.Parameters.BaseURL != "" && utils.ValidateURLForSSRF(model.Parameters.BaseURL) != nil {
		_ = c.Error(errors.NewBadRequestError("invalid or blocked channel URL"))
		return nil
	}
	return model
}

// CheckRemoteModel godoc
// @Summary      检查远程模型
// @Tags 初始化与模型测试
// @Description  检查远程API模型连接是否正常
// @Accept       json
// @Produce      json
// @Param        request  body      handler.ModelTestRequest  true  "模型检查请求"
// @Success      200      {object}  handler.DataResponse{data=modelCheckResult}   "检查结果"
// @Failure      400      {object}  handler.ErrorResponse          "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/remote/check [post]
func (h *InitializationHandler) CheckRemoteModel(c *gin.Context) {
	ctx := probeContext(c.Request.Context(), h.modelService)

	logger.Info(ctx, "Checking remote model connection")

	var req ModelTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse remote model check request", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	kind := types.ModelTypeKnowledgeQA
	if req.Vision {
		kind = types.ModelTypeVLLM
	}
	model := h.loadTestModel(c, req, kind)
	if model == nil {
		return
	}
	var available bool
	var message string
	if req.Vision {
		available, message = checkVisionConnection(ctx, model)
	} else {
		available, message = h.checkChatModelConnection(ctx, model)
	}

	logger.Infof(ctx, "Remote model check completed, available: %v, message: %s", available, message)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"available": available,
			"message":   message,
		},
	})
}

// TestEmbeddingModel godoc
// @Summary      测试Embedding模型
// @Tags 初始化与模型测试
// @Description  测试Embedding接口是否可用并返回向量维度
// @Accept       json
// @Produce      json
// @Param        request  body      handler.ModelTestRequest  true  "Embedding测试请求"
// @Success      200      {object}  handler.DataResponse{data=modelCheckResult}  "测试结果"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/embedding/test [post]
func (h *InitializationHandler) TestEmbeddingModel(c *gin.Context) {
	ctx := probeContext(c.Request.Context(), h.modelService)

	logger.Info(ctx, "Testing embedding model connectivity and functionality")

	var req ModelTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse embedding test request", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	model := h.loadTestModel(c, req, types.ModelTypeEmbedding)
	if model == nil {
		return
	}
	emb, err := embedding.NewEmbedder(embedding.ConfigFromModel(model), h.pooler)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{"model": utils.SanitizeForLog(model.Name)})
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    gin.H{`available`: false, `message`: fmt.Sprintf("创建Embedder失败: %v", err), `dimension`: 0},
		})
		return
	}

	vec, err := emb.Embed(ctx, "hello")
	if err != nil {
		logger.Error(ctx, "Failed to call embedder", err)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data":    gin.H{`available`: false, `message`: fmt.Sprintf("调用Embedding失败: %v", err), `dimension`: 0},
		})
		return
	}

	params := model.Parameters.EmbeddingParameters
	if len(vec) == 0 || (params.SupportsDimensionOverride && params.Dimension > 0 && len(vec) != params.Dimension) {
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"available": false, "message": fmt.Sprintf("Embedding 返回维度异常，实际为 %d", len(vec)), "dimension": 0}})
		return
	}
	logger.Infof(ctx, "Embedding test succeeded, dimension: %d", len(vec))
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    gin.H{`available`: true, `message`: fmt.Sprintf("测试成功，向量维度=%d", len(vec)), `dimension`: len(vec)},
	})
}

// authFailureMarkers are lower-cased fragments that mark an upstream error
// body as a credential problem, whatever status code carried it.
var authFailureMarkers = []string{
	"api_key_invalid", "api key not valid", "invalid api key", "invalid_api_key",
	"unauthorized", "authentication", "invalid token",
}

// isAuthFailureBody reports whether an upstream error body describes a bad
// or missing credential. Gemini's native API answers an invalid key with
// 400 INVALID_ARGUMENT / API_KEY_INVALID, so a 400 alone does not prove the
// key was accepted.
func isAuthFailureBody(body string) bool {
	b := strings.ToLower(body)
	for _, m := range authFailureMarkers {
		if strings.Contains(b, m) {
			return true
		}
	}
	return false
}

// Use the upstream status, not digits embedded in request IDs or model names.
func classifyConnectionError(err error) string {
	var upstream *modelapi.HTTPError
	status := 0
	if stderrors.As(err, &upstream) {
		status = upstream.StatusCode
	}
	errMsg := strings.ToLower(err.Error())
	switch {
	case status == http.StatusTooManyRequests:
		return "请求受限或额度不足"
	case status == http.StatusUnauthorized || isAuthFailureBody(errMsg):
		return "认证失败，请检查API Key"
	case status == http.StatusForbidden || strings.Contains(errMsg, "forbidden"):
		return "权限不足，请检查API Key权限"
	case status >= 500:
		return "模型服务异常"
	case strings.Contains(errMsg, "model_not_found") || strings.Contains(errMsg, "model not found"):
		return "模型不存在，请检查模型名称"
	case status == http.StatusBadRequest:
		return "请求参数不兼容"
	case status == http.StatusNotFound || strings.Contains(errMsg, "not found"):
		return "API端点不存在，请检查Base URL"
	case strings.Contains(errMsg, "timeout") || strings.Contains(errMsg, "context deadline exceeded"):
		return "连接超时，请检查网络连接"
	case strings.Contains(errMsg, "connection refused") || strings.Contains(errMsg, "no such host") || strings.Contains(errMsg, "dial tcp"):
		return "无法连接到服务器，请检查Base URL"
	default:
		return "连接失败"
	}
}

// checkChatModelConnection 使用 chat 模块做一次最小化调用来测试连通性与鉴权。
// 与生产路径走完全相同的 ConfigFromModel → NewChat 流程，因此 CustomHeaders、
// ExtraConfig、Provider 等字段都会被正确透传。
func (h *InitializationHandler) checkChatModelConnection(
	ctx context.Context, model *types.Model,
) (bool, string) {
	chatInstance, err := chat.NewChat(chat.ConfigFromModel(model))
	if err != nil {
		return false, fmt.Sprintf("创建聊天实例失败: %v", err)
	}

	testMessages := []chat.Message{{Role: "user", Content: "Reply with OK."}}
	result, err := chatInstance.Chat(ctx, testMessages, &chat.ChatOptions{MaxTokens: 32, Thinking: &[]bool{false}[0]})
	var httpErr *modelapi.HTTPError
	if stderrors.As(err, &httpErr) && httpErr.StatusCode == http.StatusBadRequest &&
		!isAuthFailureBody(httpErr.Body) && !strings.Contains(httpErr.Body, "model_not_found") &&
		(strings.Contains(httpErr.Body, "max_tokens") || strings.Contains(httpErr.Body, "enable_thinking")) {
		result, err = chatInstance.Chat(ctx, testMessages, &chat.ChatOptions{})
	}
	if err != nil {
		return false, fmt.Sprintf("%s：%v", classifyConnectionError(err), err)
	}
	if result == nil || (strings.TrimSpace(result.Content) == "" && strings.TrimSpace(result.ReasoningContent) == "") {
		return false, "模型未返回有效内容"
	}
	return true, "连接正常，模型可用"
}

// checkRerankModelConnection 使用 rerank 模块做一次最小化调用来测试连通性与鉴权。
// 与生产路径共用 ConfigFromModel，所有字段（CustomHeaders 等）都透传。
func (h *InitializationHandler) checkRerankModelConnection(
	ctx context.Context, model *types.Model, appSecret string,
) (bool, string) {
	reranker, err := rerank.NewReranker(rerank.ConfigFromModel(model, appSecret))
	if err != nil {
		return false, fmt.Sprintf("创建Reranker失败: %v", err)
	}

	results, err := reranker.Rerank(ctx, "ping", []string{"pong"})
	if err != nil {
		return false, fmt.Sprintf("重排测试失败: %v", err)
	}
	if len(results) > 0 {
		return true, fmt.Sprintf("重排功能正常，返回%d个结果", len(results))
	}
	return false, "重排接口连接成功，但未返回重排结果"
}

// CheckRerankModel godoc
// @Summary      检查Rerank模型
// @Tags 初始化与模型测试
// @Description  检查Rerank模型连接和功能是否正常
// @Accept       json
// @Produce      json
// @Param        request  body      handler.ModelTestRequest  true  "Rerank检查请求"
// @Success      200      {object}  handler.DataResponse{data=modelCheckResult}  "检查结果"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/rerank/check [post]
func (h *InitializationHandler) CheckRerankModel(c *gin.Context) {
	ctx := probeContext(c.Request.Context(), h.modelService)

	logger.Info(ctx, "Checking rerank model connection and functionality")

	var req ModelTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse rerank model check request", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	model := h.loadTestModel(c, req, types.ModelTypeRerank)
	if model == nil {
		return
	}
	available, message := h.checkRerankModelConnection(ctx, model, model.Parameters.AppSecret)

	logger.Infof(ctx, "Rerank model check completed, available: %v, message: %s", available, message)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"available": available,
			"message":   message,
		},
	})
}

// CheckASRModel godoc
// @Summary      检查ASR模型
// @Tags 初始化与模型测试
// @Description  检查ASR（语音识别）模型连接是否正常，通过发送一段静默音频测试 /v1/audio/transcriptions 端点
// @Accept       json
// @Produce      json
// @Param        request  body      handler.ModelTestRequest  true  "ASR检查请求"
// @Success      200      {object}  handler.DataResponse{data=modelCheckResult}  "检查结果"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/asr/check [post]
func (h *InitializationHandler) CheckASRModel(c *gin.Context) {
	ctx := probeContext(c.Request.Context(), h.modelService)

	logger.Info(ctx, "Checking ASR model connection")

	var req ModelTestRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse ASR model check request", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	model := h.loadTestModel(c, req, types.ModelTypeASR)
	if model == nil {
		return
	}
	asrInstance, err := asr.NewASR(asr.ConfigFromModel(model))
	if err != nil {
		logger.Errorf(ctx, "Failed to create ASR instance for check: %v", err)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"available": false,
				"message":   fmt.Sprintf("创建ASR实例失败: %v", err),
			},
		})
		return
	}

	res, err := asrInstance.Transcribe(ctx, assets.ASRTestWAV, "asr_test.wav")
	var text string
	if res != nil {
		text = res.Text
	}
	available := true
	message := "ASR连接成功"

	if err != nil {
		errMsg := err.Error()
		switch {
		case strings.Contains(errMsg, "401") || strings.Contains(errMsg, "Unauthorized") || strings.Contains(errMsg, "authentication"):
			available = false
			message = fmt.Sprintf("认证失败，请检查API Key：%s", errMsg)
		case strings.Contains(errMsg, "403") || strings.Contains(errMsg, "Forbidden"):
			// Also what proxies and endpoint-security agents answer when they
			// block the request, so the endpoint was never actually reached.
			available = false
			message = fmt.Sprintf("访问被拒绝，请检查API Key权限或网络代理/安全软件拦截：%s", errMsg)
		case strings.Contains(errMsg, "timeout") || strings.Contains(errMsg, "context deadline exceeded"):
			available = false
			message = fmt.Sprintf("连接超时，请检查网络连接：%s", errMsg)
		case strings.Contains(errMsg, "404") || strings.Contains(errMsg, "Not Found"):
			available = false
			message = fmt.Sprintf("API端点不存在，请检查Base URL：%s", errMsg)
		case strings.Contains(errMsg, "connection refused") || strings.Contains(errMsg, "no such host") || strings.Contains(errMsg, "dial tcp"):
			available = false
			message = fmt.Sprintf("无法连接到服务器，请检查Base URL：%s", errMsg)
		case strings.Contains(errMsg, "model") && strings.Contains(errMsg, "not found"):
			available = false
			message = fmt.Sprintf("模型不存在，请检查模型名称：%s", errMsg)
		default:
			available = false
			message = fmt.Sprintf("%s：%s", classifyConnectionError(err), errMsg)
		}
	} else if text != "" {
		message = fmt.Sprintf("ASR连接成功，转写结果: %s", text)
	}

	logger.Infof(ctx, "ASR model check completed, available: %v, message: %s", available, message)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"available": available,
			"message":   message,
		},
	})
}

type testMultimodalForm struct {
	StorageType string `form:"storage_type"`

	// COS 配置
	COSSecretID   string `form:"cos_secret_id"`
	COSSecretKey  string `form:"cos_secret_key"`
	COSRegion     string `form:"cos_region"`
	COSBucketName string `form:"cos_bucket_name"`
	COSAppID      string `form:"cos_app_id"`
	COSPathPrefix string `form:"cos_path_prefix"`

	// MinIO 配置（当存储为 minio 时）
	MinioBucketName string `form:"minio_bucket_name"`
	MinioPathPrefix string `form:"minio_path_prefix"`

	// 文档切分配置（字符串后续自行解析，以避免类型绑定失败）
	ChunkSize     string `form:"chunk_size"`
	ChunkOverlap  string `form:"chunk_overlap"`
	SeparatorsRaw string `form:"separators"`
}

// TestMultimodalFunction godoc
// @Summary      测试多模态功能
// @Tags 初始化与模型测试
// @Description  上传图片测试多模态处理功能
// @Accept       multipart/form-data
// @Produce      json
// @Param        image             formData  file    true   "测试图片"
// @Param        storage_type      formData  string  true   "存储类型(cos/minio)"
// @Success      200               {object}  handler.DataResponse{data=multimodalTestResult}  "测试结果"
// @Failure      400               {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/multimodal/test [post]
func (h *InitializationHandler) TestMultimodalFunction(c *gin.Context) {
	ctx := probeContext(c.Request.Context(), h.modelService)

	logger.Info(ctx, "Testing multimodal functionality")

	var req testMultimodalForm
	if err := c.ShouldBind(&req); err != nil {
		logger.Error(ctx, "Failed to parse form data", err)
		c.Error(errors.NewBadRequestError("表单参数解析失败"))
		return
	}
	req.StorageType = strings.ToLower(req.StorageType)

	switch req.StorageType {
	case "cos":
		// 必填：SecretID/SecretKey/Region/BucketName/AppID；PathPrefix 可选
		if req.COSSecretID == "" || req.COSSecretKey == "" ||
			req.COSRegion == "" || req.COSBucketName == "" ||
			req.COSAppID == "" {
			logger.Error(ctx, "COS configuration is required")
			c.Error(errors.NewBadRequestError("COS配置信息不能为空"))
			return
		}
	case "minio":
		if req.MinioBucketName == "" {
			logger.Error(ctx, "MinIO configuration is required")
			c.Error(errors.NewBadRequestError("MinIO配置信息不能为空"))
			return
		}
	default:
		logger.Error(ctx, "Invalid storage type")
		c.Error(errors.NewBadRequestError("无效的存储类型"))
		return
	}

	// 验证文件大小 — MAX_FILE_SIZE_MB env (50MB 默认)。
	// 见 utils/filesize.go 注释：故意保留为部署期 env，不做 runtime setting。
	maxSizeMB := utils.GetMaxFileSizeMB()
	maxSize := maxSizeMB * 1024 * 1024
	// 上限必须在 multipart 解析之前生效：FormFile 会先把整个 body 缓冲下来
	// （超出内存部分落临时文件），之后的 header.Size 检查看到的已是收完的上传。
	// nginx 的 location /api/ 仍是 MAX_FILE_SIZE；这里是直连 app 时的同一道上限。
	limitUploadBody(c, maxSize)

	file, header, err := c.Request.FormFile("image")
	if err != nil {
		if isRequestBodyTooLarge(err) {
			logger.Error(ctx, "File size too large")
			c.Error(errors.NewBadRequestError(fmt.Sprintf("图片文件大小不能超过%dMB", maxSizeMB)))
			return
		}
		logger.Error(ctx, "Failed to get uploaded image", err)
		c.Error(errors.NewBadRequestError("获取上传图片失败"))
		return
	}
	defer file.Close()

	if !strings.HasPrefix(header.Header.Get("Content-Type"), "image/") {
		logger.Error(ctx, "Invalid file type, only images are allowed")
		c.Error(errors.NewBadRequestError("只允许上传图片文件"))
		return
	}

	if header.Size > maxSize {
		logger.Error(ctx, "File size too large")
		c.Error(errors.NewBadRequestError(fmt.Sprintf("图片文件大小不能超过%dMB", maxSizeMB)))
		return
	}
	logger.Infof(ctx, "Processing image: %s", utils.SanitizeForLog(header.Filename))

	chunkSizeInt32, err := strconv.ParseInt(req.ChunkSize, 10, 32)
	if err != nil {
		logger.Error(ctx, "Failed to parse chunk size", err)
		c.Error(errors.NewBadRequestError("Failed to parse chunk size"))
		return
	}
	chunkSize := int32(chunkSizeInt32)
	if chunkSize < 100 || chunkSize > 10000 {
		chunkSize = 1000
	}

	chunkOverlapInt32, err := strconv.ParseInt(req.ChunkOverlap, 10, 32)
	if err != nil {
		logger.Error(ctx, "Failed to parse chunk overlap", err)
		c.Error(errors.NewBadRequestError("Failed to parse chunk overlap"))
		return
	}
	chunkOverlap := int32(chunkOverlapInt32)
	if chunkOverlap < 0 || chunkOverlap >= chunkSize {
		chunkOverlap = 200
	}

	var separators []string
	if req.SeparatorsRaw != "" {
		if err := json.Unmarshal([]byte(req.SeparatorsRaw), &separators); err != nil {
			separators = []string{"\n\n", "\n", "。", "！", "？", ";", "；"}
		}
	} else {
		separators = []string{"\n\n", "\n", "。", "！", "？", ";", "；"}
	}

	imageContent, err := io.ReadAll(file)
	if err != nil {
		logger.Error(ctx, "Failed to read image file", err)
		c.Error(errors.NewBadRequestError("读取图片文件失败"))
		return
	}

	startTime := time.Now()
	result, err := h.testMultimodalWithDocReader(
		ctx,
		imageContent, header.Filename,
		chunkSize, chunkOverlap, separators, &req,
	)
	processingTime := time.Since(startTime).Milliseconds()

	if err != nil {
		logger.Error(ctx, "Failed to test multimodal", err)
		c.JSON(http.StatusOK, gin.H{
			"success": true,
			"data": gin.H{
				"success":         false,
				"message":         err.Error(),
				"processing_time": processingTime,
			},
		})
		return
	}

	logger.Infof(ctx, "Multimodal test completed successfully in %dms", processingTime)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data": gin.H{
			"success":         true,
			"caption":         result["caption"],
			"ocr":             result["ocr"],
			"processing_time": processingTime,
		},
	})
}

// testMultimodalWithDocReader uses DocumentReader.Read for document reading,
// then returns basic information about the result.
func (h *InitializationHandler) testMultimodalWithDocReader(
	ctx context.Context,
	imageContent []byte, filename string,
	chunkSize, chunkOverlap int32, separators []string,
	req *testMultimodalForm,
) (map[string]string, error) {
	fileExt := ""
	if idx := strings.LastIndex(filename, "."); idx != -1 {
		fileExt = strings.ToLower(filename[idx+1:])
	}

	if h.documentReader == nil {
		return nil, fmt.Errorf("DocReader service not configured")
	}

	requestID, _ := types.RequestIDFromContext(ctx)

	readResult, err := h.documentReader.Read(ctx, &types.ReadRequest{
		FileContent: imageContent,
		FileName:    filename,
		FileType:    fileExt,
		RequestID:   requestID,
	})
	if err != nil {
		return nil, fmt.Errorf("调用DocReader服务失败: %v", err)
	}
	if readResult.Error != "" {
		return nil, fmt.Errorf("DocReader服务返回错误: %s", readResult.Error)
	}

	result := map[string]string{
		"markdown": readResult.MarkdownContent,
		"caption":  "",
		"ocr":      "",
	}
	return result, nil
}

// TextRelationExtractionRequest 文本关系提取请求结构
type TextRelationExtractionRequest struct {
	Text    string   `json:"text"     binding:"required"`
	Tags    []string `json:"tags"     binding:"required"`
	ModelID string   `json:"model_id" binding:"required"`
}

// TextRelationExtractionResponse 文本关系提取响应结构
type TextRelationExtractionResponse struct {
	Nodes     []*types.GraphNode     `json:"nodes"`
	Relations []*types.GraphRelation `json:"relations"`
}

// ExtractTextRelations godoc
// @Summary      提取文本关系
// @Tags 初始化与模型测试
// @Description  从文本中提取实体和关系
// @Accept       json
// @Produce      json
// @Param        request  body      TextRelationExtractionRequest  true  "提取请求"
// @Success      200      {object}  handler.DataResponse{data=handler.TextRelationExtractionResponse}         "提取结果"
// @Failure      400      {object}  handler.ErrorResponse                "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/extract/text-relation [post]
func (h *InitializationHandler) ExtractTextRelations(c *gin.Context) {
	ctx := c.Request.Context()

	var req TextRelationExtractionRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "文本关系提取请求参数错误")
		c.Error(errors.NewBadRequestError("文本关系提取请求参数错误"))
		return
	}

	if len(req.Text) == 0 {
		c.Error(errors.NewBadRequestError("文本内容不能为空"))
		return
	}

	if len(req.Text) > 5000 {
		c.Error(errors.NewBadRequestError("文本内容长度不能超过5000字符"))
		return
	}

	if len(req.Tags) == 0 {
		c.Error(errors.NewBadRequestError("至少需要选择一个关系标签"))
		return
	}

	chatModel, err := h.modelService.GetChatModel(ctx, req.ModelID)
	if err != nil {
		logger.Error(ctx, "获取模型失败", err)
		c.Error(errors.NewBadRequestError("获取模型失败: " + err.Error()))
		return
	}

	result, err := h.extractRelationsFromText(ctx, req.Text, req.Tags, chatModel)
	if err != nil {
		logger.Error(ctx, "文本关系提取失败", err)
		c.Error(errors.NewInternalServerError("文本关系提取失败: " + err.Error()))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    result,
	})
}

// extractRelationsFromText 从文本中提取关系
func (h *InitializationHandler) extractRelationsFromText(
	ctx context.Context,
	text string,
	tags []string,
	chatModel chat.Chat,
) (*TextRelationExtractionResponse, error) {
	template := &types.PromptTemplateStructured{
		Description: h.config.ExtractManager.ExtractGraph.Description,
		Tags:        tags,
		Examples:    h.config.ExtractManager.ExtractGraph.Examples,
	}

	extractor := service.NewExtractor(chatModel, template)
	graph, err := extractor.Extract(ctx, text)
	if err != nil {
		logger.Error(ctx, "文本关系提取失败", err)
		return nil, err
	}
	extractor.RemoveUnknownRelation(ctx, graph)

	result := &TextRelationExtractionResponse{
		Nodes:     graph.Node,
		Relations: graph.Relation,
	}

	return result, nil
}

// FabriTextRequest is a request for generating example text
type FabriTextRequest struct {
	Tags    []string `json:"tags"`
	ModelID string   `json:"model_id" binding:"required"`
}

// FabriTextResponse is a response for generating example text
type FabriTextResponse struct {
	Text string `json:"text"`
}

// FabriText godoc
// @Summary      生成示例文本
// @Tags 初始化与模型测试
// @Description  根据标签生成示例文本
// @Accept       json
// @Produce      json
// @Param        request  body      FabriTextRequest  true  "生成请求"
// @Success      200      {object}  handler.DataResponse{data=handler.FabriTextResponse}  "生成的文本"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/extract/fabri-text [post]
func (h *InitializationHandler) FabriText(c *gin.Context) {
	ctx := c.Request.Context()

	var req FabriTextRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "failed to parse fabri text request")
		c.Error(errors.NewBadRequestError("invalid fabri text request parameters"))
		return
	}

	chatModel, err := h.modelService.GetChatModel(ctx, req.ModelID)
	if err != nil {
		logger.Error(ctx, "获取模型失败", err)
		c.Error(errors.NewBadRequestError("获取模型失败: " + err.Error()))
		return
	}

	result, err := h.fabriText(ctx, req.Tags, chatModel)
	if err != nil {
		logger.Error(ctx, "failed to generate fabri text", err)
		c.Error(errors.NewInternalServerError("failed to generate fabri text: " + err.Error()))
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    FabriTextResponse{Text: result},
	})
}

// fabriText generates example text
func (h *InitializationHandler) fabriText(ctx context.Context, tags []string, chatModel chat.Chat) (string, error) {
	content := h.config.ExtractManager.FabriText.WithNoTag
	if len(tags) > 0 {
		tagStr, _ := json.Marshal(tags)
		content = fmt.Sprintf(h.config.ExtractManager.FabriText.WithTag, string(tagStr))
	}

	think := false
	result, err := chatModel.Chat(ctx, []chat.Message{
		{Role: "user", Content: content},
	}, &chat.ChatOptions{
		Temperature: 0.3,
		MaxTokens:   4096,
		Thinking:    &think,
	})
	if err != nil {
		logger.Error(ctx, "生成示例文本失败", err)
		return "", err
	}
	return result.Content, nil
}

// FabriTagRequest is a request for generating tags
type FabriTagRequest struct{}

// FabriTagResponse is a response for generating tags
type FabriTagResponse struct {
	Tags []string `json:"tags"`
}

var tagOptions = []string{
	"Content", "Culture", "Person", "Event", "Time", "Location",
	"Work", "Author", "Relation", "Attribute",
}

// FabriTag godoc
// @Summary      生成随机标签
// @Tags 初始化与模型测试
// @Description  随机生成一组标签
// @Accept       json
// @Produce      json
// @Success      200  {object}  handler.DataResponse{data=handler.FabriTagResponse}  "生成的标签"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /initialization/extract/fabri-tag [post]
func (h *InitializationHandler) FabriTag(c *gin.Context) {
	tagRandom := RandomSelect(tagOptions, rand.Intn(len(tagOptions)-1)+1)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    FabriTagResponse{Tags: tagRandom},
	})
}

// RandomSelect selects random strings
func RandomSelect(strs []string, n int) []string {
	if n <= 0 {
		return []string{}
	}
	result := make([]string, len(strs))
	copy(result, strs)
	rand.Shuffle(len(result), func(i, j int) {
		result[i], result[j] = result[j], result[i]
	})

	if n > len(strs) {
		n = len(strs)
	}
	return result[:n]
}

func checkVisionConnection(ctx context.Context, model *types.Model) (bool, string) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cfg := chat.ConfigFromModel(model)
	cfg.ModelType = types.ModelTypeVLLM
	instance, err := chat.NewChat(cfg)
	if err != nil {
		return false, classifyConnectionError(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for i := range img.Rect.Dx() {
		for j := range img.Rect.Dy() {
			img.SetRGBA(i, j, color.RGBA{R: 255, A: 255})
		}
	}
	var buf bytes.Buffer
	if err = png.Encode(&buf, img); err != nil {
		return false, "生成测试图失败"
	}
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
	messages := []chat.Message{{Role: "user", MultiContent: []chat.MessageContentPart{{Type: "text", Text: "What color is this image? Reply with just the color."}, {Type: "image_url", ImageURL: &chat.ImageURL{URL: uri}}}}}
	thinking := false
	result, err := instance.Chat(ctx, messages, &chat.ChatOptions{MaxTokens: 128, Thinking: &thinking, RequireImage: true})
	if err != nil {
		return false, classifyConnectionError(err)
	}
	if ctx.Err() != nil || !validVisionProbe(result) {
		return false, "模型未返回完整内容"
	}
	return true, "连接正常，模型可用"
}
func validVisionProbe(result *types.ChatResponse) bool {
	if result == nil {
		return false
	}
	switch strings.ToLower(result.FinishReason) {
	case "stop", "end_turn", "completed", "end", "finish":
	default:
		return false
	}
	content := strings.TrimSpace(result.Content)
	for strings.HasPrefix(content, "<think>") {
		_, tail, ok := strings.Cut(content, "</think>")
		if !ok {
			return false
		}
		content = strings.TrimSpace(tail)
	}
	return content != ""
}
