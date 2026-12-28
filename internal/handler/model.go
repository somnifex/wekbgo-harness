package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"
	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/handler/dto"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/models/imageprep"
	"github.com/somnifex/wekbgo/internal/models/rerank"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	secutils "github.com/somnifex/wekbgo/internal/utils"
)

// ModelHandler handles HTTP requests for model-related operations
// It implements the necessary methods to create, retrieve, update, and delete models
type ModelHandler struct {
	service interfaces.ModelService
}

// NewModelHandler creates a handler for model operations.
func NewModelHandler(service interfaces.ModelService) *ModelHandler {
	return &ModelHandler{service: service}
}

// Use dto.NewModelResponse or dto.NewModelResponses to keep credentials out of model responses.

type ModelInput struct {
	Name        string          `json:"name"`
	DisplayName string          `json:"display_name"`
	Type        types.ModelType `json:"type"`
	Description string          `json:"description"`
	Parameters  ModelOptions    `json:"parameters"`
}
type ModelOptions struct {
	EmbeddingParameters types.EmbeddingParameters `json:"embedding_parameters"`
	ParameterSize       string                    `json:"parameter_size"`
	SupportsVision      bool                      `json:"supports_vision"`
	ContextWindow       int                       `json:"context_window"`
	MaxOutputTokens     int                       `json:"max_output_tokens"`
	MaxConcurrency      int                       `json:"max_concurrency"`
	ExtraConfig         map[string]string         `json:"extra_config"`
	Spec                *types.ModelSpecOverride  `json:"spec"`
}

func (p ModelOptions) params() types.ModelParameters {
	return types.ModelParameters{EmbeddingParameters: p.EmbeddingParameters, ParameterSize: p.ParameterSize, SupportsVision: p.SupportsVision, ContextWindow: p.ContextWindow, MaxOutputTokens: p.MaxOutputTokens, MaxConcurrency: p.MaxConcurrency, ExtraConfig: p.ExtraConfig, Spec: p.Spec}.ModelOnly()
}
func (r ModelInput) model(id string) *types.Model {
	return &types.Model{ChannelID: id, Name: r.Name, DisplayName: r.DisplayName, Type: r.Type, Description: r.Description, Parameters: r.Parameters.params()}
}

// CreateModelRequest defines the structure for model creation requests.
type CreateModelRequest struct {
	ChannelID string `json:"channel_id" binding:"required"`
	ModelInput
}

// CreateModel godoc
// @Summary      创建模型
// @Tags 模型管理
// @Description  创建新的模型配置
// @Accept       json
// @Produce      json
// @Param        request  body      CreateModelRequest  true  "模型信息"
// @Success      201      {object}  handler.DataResponse{data=dto.ModelResponse}  "创建的模型"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models [post]
func (h *ModelHandler) CreateModel(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start creating model")

	var req CreateModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	logger.Infof(ctx, "Creating model, Model name: %s, Model type: %s",
		secutils.SanitizeForLog(req.Name), secutils.SanitizeForLog(string(req.Type)))

	model := req.model(req.ChannelID)
	if err := h.service.CreateModel(ctx, model); err != nil {
		channelError(c, err)
		return
	}
	logger.Infof(
		ctx,
		"Model created successfully, ID: %s, Name: %s",
		secutils.SanitizeForLog(model.ID),
		secutils.SanitizeForLog(model.Name),
	)

	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"data":    dto.NewModelResponse(ctx, model),
	})
}

// CopyModelRequest selects the destination without accepting channel credentials.
type CopyModelRequest struct {
	DisplayName string `json:"display_name" binding:"required" extensions:"x-agent"`
	ChannelID   string `json:"channel_id,omitempty" extensions:"x-agent"`
	Name        string `json:"name,omitempty" extensions:"x-agent"`
}

// CopyModel godoc
// @Summary      复制模型
// @Tags 模型管理
// @Description  复制模型配置。指定不同的渠道或模型名，未指定字段沿用源模型，凭据由目标渠道提供。
// @Accept       json
// @Produce      json
// @Param        id       path      string           true  "源模型ID" extensions(x-agent=model_id)
// @Param        request  body      CopyModelRequest true  "副本展示名及目标渠道或模型名"
// @Success      201      {object}  handler.DataResponse{data=dto.ModelResponse}  "复制的模型"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Failure      404      {object}  handler.ErrorResponse         "模型不存在"
// @Failure      409      {object}  handler.ErrorResponse         "目标模型已存在或渠道已停用"
// @x-agent {"id":"model.copy","risk":"write","role":"admin","target":"model.get","label":"name"}
// @x-agent-hint "Copies a system model configuration under a required new display_name. Choose model_id from model.list; builtin models cannot be copied. Specify a different channel_id or name; never request or resend credentials. The copy is not the default and does not change agent or knowledge base bindings."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models/{id}/copy [post]
func (h *ModelHandler) CopyModel(c *gin.Context) {
	ctx := c.Request.Context()

	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		logger.Error(ctx, "Model ID is empty")
		_ = c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}

	var req CopyModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	model, err := h.service.CopyModel(ctx, id, req.DisplayName, req.ChannelID, req.Name)
	if err != nil {
		if err == service.ErrModelNotFound {
			logger.Warnf(ctx, "Model not found, ID: %s", id)
			_ = c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		if appErr, ok := errors.IsAppError(err); ok {
			_ = c.Error(appErr)
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		_ = c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Model copied successfully, ID: %s, Name: %s",
		secutils.SanitizeForLog(model.ID),
		secutils.SanitizeForLog(model.Name),
	)
	c.JSON(http.StatusCreated, gin.H{
		"success": true,
		"data":    dto.NewModelResponse(ctx, model),
	})
}

// GetModel godoc
// @Summary      获取模型详情
// @Tags 模型管理
// @Description  根据ID获取模型详情
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "模型ID"  extensions(x-agent=model_id)
// @Success      200  {object}  handler.DataResponse{data=dto.ModelResponse}  "模型详情"
// @Failure      404  {object}  handler.ErrorResponse         "模型不存在"
// @x-agent      {"id":"model.get","risk":"read"}
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models/{id} [get]
func (h *ModelHandler) GetModel(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start retrieving model")

	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		logger.Error(ctx, "Model ID is empty")
		c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}

	logger.Infof(ctx, "Retrieving model, ID: %s", id)
	model, err := h.service.GetModelForEdit(ctx, id)
	if err != nil {
		if err == service.ErrModelNotFound {
			logger.Warnf(ctx, "Model not found, ID: %s", id)
			c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Retrieved model successfully, ID: %s, Name: %s", model.ID, model.Name)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewModelResponse(ctx, model),
	})
}

// ListModels godoc
// @Summary      获取模型列表
// @Tags 模型管理
// @Description  获取可用模型
// @Accept       json
// @Produce      json
// @Success      200  {object}  handler.DataResponse{data=[]dto.ModelResponse}  "模型列表"
// @Failure      400  {object}  handler.ErrorResponse         "请求参数错误"
// @x-agent      {"id":"model.list","risk":"read","max_items":200}
// @x-agent-hint "Lists configured models by name, type and provider. An agent's chat model must be of type KnowledgeQA. base_url is shown only to users who may manage integrations and is empty for builtin models; keys are never shown. The provider is an id for model.get_provider."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models [get]
func (h *ModelHandler) ListModels(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start retrieving model list")

	models, err := h.service.ListModels(ctx)
	if err != nil {
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Retrieved model list successfully, Total: %d models", len(models))

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewModelResponses(ctx, models),
	})
}

const modelDebugMaxInputBytes = 64 * 1024

// ModelDebugOptions contains the cross-provider parameters exposed by the
// model debugger. Pointer fields preserve explicit zero/false values.
type ModelDebugOptions struct {
	SystemPrompt string   `json:"system_prompt,omitempty"`
	Temperature  *float64 `json:"temperature,omitempty"`
	TopP         *float64 `json:"top_p,omitempty"`
	MaxTokens    *int     `json:"max_tokens,omitempty"`
	Thinking     *bool    `json:"thinking,omitempty"`
	// ReasoningEffort is the graded level; when set it overrides Thinking.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	// Similarity makes an embedding test score the documents (and an
	// optional image) against the input as a search query.
	Similarity bool `json:"similarity,omitempty"`
}

func parseModelDebugOptions(raw string) (ModelDebugOptions, error) {
	var opts ModelDebugOptions
	if strings.TrimSpace(raw) == "" {
		return opts, nil
	}
	if err := json.Unmarshal([]byte(raw), &opts); err != nil {
		return opts, fmt.Errorf("invalid options: %w", err)
	}
	if opts.MaxTokens != nil && (*opts.MaxTokens < 1 || *opts.MaxTokens > 8192) {
		return opts, fmt.Errorf("max_tokens must be between 1 and 8192")
	}
	if opts.Temperature != nil && (*opts.Temperature < 0 || *opts.Temperature > 2) {
		return opts, fmt.Errorf("temperature must be between 0 and 2")
	}
	if opts.TopP != nil && (*opts.TopP <= 0 || *opts.TopP > 1) {
		return opts, fmt.Errorf("top_p must be greater than 0 and at most 1")
	}
	if _, ok := api.ParseReasoningEffort(opts.ReasoningEffort); !ok {
		return opts, fmt.Errorf("reasoning_effort must be one of %v", api.AllReasoningEfforts)
	}
	return opts, nil
}

// redactedDebugConfig masks the credentials inside an extra_config before it
// is echoed in the debug preview. The catalog's own Secret declaration is the
// source of truth — the same one the read path uses — so a new vendor field
// is covered by declaring it, whatever it is called. The name heuristic stays
// as a net under it, for keys no vendor declares (deployment overlays,
// hand-written rows).
func redactedDebugConfig(config map[string]string) map[string]string {
	if len(config) == 0 {
		return nil
	}
	declared := dto.AllSecretExtraConfigKeys()
	out := make(map[string]string, len(config))
	for key, value := range config {
		if declared[key] {
			out[key] = "[REDACTED]"
			continue
		}
		lower := strings.ToLower(key)
		if strings.Contains(lower, "secret") ||
			strings.Contains(lower, "token") ||
			strings.Contains(lower, "password") ||
			strings.Contains(lower, "api_key") ||
			strings.Contains(lower, "apikey") ||
			strings.Contains(lower, "authorization") {
			out[key] = "[REDACTED]"
			continue
		}
		out[key] = value
	}
	return out
}

func modelDebugRequestPreview(model *types.Model, input string, documents []string, opts ModelDebugOptions, fileName string, fileSize int64) gin.H {
	preview := gin.H{
		"model_id":   model.ID,
		"model_name": model.Name,
		"model_type": model.Type,
		"source":     model.Source,
		"provider":   model.Parameters.Provider,
		"input":      input,
		"options":    opts,
	}
	if len(documents) > 0 {
		preview["documents"] = documents
	}
	if fileName != "" {
		preview["file"] = gin.H{"name": fileName, "size": fileSize}
	}
	if model.Parameters.ExtraConfig != nil {
		preview["model_extra_config"] = redactedDebugConfig(model.Parameters.ExtraConfig)
	}
	if len(model.Parameters.CustomHeaders) > 0 {
		headerNames := make([]string, 0, len(model.Parameters.CustomHeaders))
		for name := range model.Parameters.CustomHeaders {
			headerNames = append(headerNames, name)
		}
		preview["custom_header_names"] = headerNames
	}
	return preview
}

func writeModelDebugResult(c *gin.Context, started time.Time, request gin.H, response any, callErr error, observations gin.H) {
	data := gin.H{
		"ok":           callErr == nil,
		"elapsed_ms":   time.Since(started).Milliseconds(),
		"request":      request,
		"raw_response": response,
		"observations": observations,
	}
	if callErr != nil {
		data["error"] = callErr.Error()
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

type modelDebugChatStreamResponse struct {
	Content          string                 `json:"content"`
	ReasoningContent string                 `json:"reasoning_content,omitempty"`
	ToolCalls        []types.LLMToolCall    `json:"tool_calls,omitempty"`
	FinishReason     string                 `json:"finish_reason,omitempty"`
	Usage            *types.TokenUsage      `json:"usage,omitempty"`
	StreamEvents     []types.StreamResponse `json:"stream_events"`
}

func consumeModelDebugChatStream(stream <-chan types.StreamResponse) (*modelDebugChatStreamResponse, error) {
	result := &modelDebugChatStreamResponse{
		StreamEvents: make([]types.StreamResponse, 0),
	}
	for event := range stream {
		result.StreamEvents = append(result.StreamEvents, event)
		switch event.ResponseType {
		case types.ResponseTypeThinking:
			result.ReasoningContent += event.Content
		case types.ResponseTypeAnswer:
			result.Content += event.Content
			if len(event.ToolCalls) > 0 {
				result.ToolCalls = event.ToolCalls
			}
			if event.FinishReason != "" {
				result.FinishReason = event.FinishReason
			}
			if event.Usage != nil {
				result.Usage = event.Usage
			}
		case types.ResponseTypeToolCall:
			if len(event.ToolCalls) > 0 {
				result.ToolCalls = event.ToolCalls
			}
		case types.ResponseTypeError:
			return result, fmt.Errorf("%s", event.Content)
		}
	}
	return result, nil
}

// Model metadata and the legacy vision switch both allow image chat tests.
func modelDebugChatAcceptsImages(model *types.Model) bool {
	if model.Parameters.SupportsVision {
		return true
	}
	resolved, err := chat.Resolve(chat.ConfigFromModel(model))
	return err == nil && resolved.Spec.AcceptsImages()
}

// DebugModel executes a saved model through the same service constructors used
// by production calls and returns the complete normalized response. Credentials
// stay server-side; the request preview contains only non-secret fields.
//
// @Summary 调试已配置的模型
// @Tags 模型管理
// @Description 按模型类型提供文本、候选文档、图片或音频。会调用实际模型，检查 data.ok 和 data.error 判断调用结果。
// @Accept multipart/form-data
// @Produce json
// @Param id path string true "模型 ID"
// @Param input formData string false "输入文本，最多 64 KiB"
// @Param documents formData string false "候选文档，JSON 字符串数组，最多 100 项"
// @Param options formData string false "模型参数 JSON 对象，可按模型能力设置 temperature、top_p、max_tokens、thinking、reasoning_effort、system_prompt、similarity"
// @Param file formData file false "模型支持的图片或音频文件"
// @Success 200 {object} DataResponse{data=modelDebugResult}
// @Failure 400 {object} handler.ErrorResponse
// @Failure 404 {object} handler.ErrorResponse
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router /models/{id}/debug [post]
func (h *ModelHandler) DebugModel(c *gin.Context) {
	ctx := api.WithScope(c.Request.Context(), api.ModelScope{Source: "debug"})
	started := time.Now()
	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}

	model, err := h.service.GetModelByID(ctx, id)
	if err != nil {
		if err == service.ErrModelNotFound {
			c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	// The optional file makes this a multipart body, so the cap has to be in
	// place before the first PostForm below — that call is what parses it, and
	// parsing is what buffers the upload to disk. Answer an oversized body here
	// too: the file is read with a `fileErr == nil` guard further down, which
	// would otherwise report a rejected upload as one that was never sent.
	limitUploadBody(c, secutils.GetMaxFileSize())
	if _, formErr := c.MultipartForm(); formErr != nil && isRequestBodyTooLarge(formErr) {
		c.Error(errors.NewBadRequestError(
			fmt.Sprintf("file cannot exceed %d MB", secutils.GetMaxFileSizeMB())))
		return
	}

	input := c.PostForm("input")
	if len(input) > modelDebugMaxInputBytes {
		c.Error(errors.NewBadRequestError("input is too long"))
		return
	}
	opts, err := parseModelDebugOptions(c.PostForm("options"))
	if err != nil {
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	var documents []string
	if rawDocuments := c.PostForm("documents"); strings.TrimSpace(rawDocuments) != "" {
		if err := json.Unmarshal([]byte(rawDocuments), &documents); err != nil {
			c.Error(errors.NewBadRequestError("documents must be a JSON string array"))
			return
		}
		if len(documents) > 100 {
			c.Error(errors.NewBadRequestError("documents cannot exceed 100 items"))
			return
		}
	}

	var (
		fileBytes []byte
		fileName  string
		fileSize  int64
	)
	if file, header, fileErr := c.Request.FormFile("file"); fileErr == nil {
		defer file.Close()
		fileName = header.Filename
		fileSize = header.Size
		maxFileBytes := secutils.GetMaxFileSize()
		maxFileSizeMB := secutils.GetMaxFileSizeMB()
		if fileSize > maxFileBytes {
			c.Error(errors.NewBadRequestError(fmt.Sprintf("file cannot exceed %d MB", maxFileSizeMB)))
			return
		}
		fileBytes, err = io.ReadAll(io.LimitReader(file, maxFileBytes+1))
		if err != nil {
			c.Error(errors.NewBadRequestError("failed to read uploaded file"))
			return
		}
		if int64(len(fileBytes)) > maxFileBytes {
			c.Error(errors.NewBadRequestError(fmt.Sprintf("file cannot exceed %d MB", maxFileSizeMB)))
			return
		}
		fileSize = int64(len(fileBytes))
	}

	var image api.EmbedImage
	if fileName != "" && model.Type != types.ModelTypeASR {
		image, err = imageprep.Prepare(fileBytes, imageprep.Limits{})
		if err != nil {
			_ = c.Error(errors.NewBadRequestError(err.Error()))
			return
		}
	}

	requestPreview := modelDebugRequestPreview(model, input, documents, opts, fileName, fileSize)
	observations := gin.H{}

	switch model.Type {
	case types.ModelTypeKnowledgeQA:
		if len(fileBytes) > 0 && !modelDebugChatAcceptsImages(model) {
			_ = c.Error(errors.NewBadRequestError("chat model does not accept images"))
			return
		}
		if strings.TrimSpace(input) == "" && len(fileBytes) == 0 {
			_ = c.Error(errors.NewBadRequestError("query cannot be empty"))
			return
		}
		instance, callErr := h.service.GetChatModel(ctx, id)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		messages := make([]chat.Message, 0, 2)
		if strings.TrimSpace(opts.SystemPrompt) != "" {
			messages = append(messages, chat.Message{Role: "system", Content: opts.SystemPrompt})
		}
		message := chat.Message{Role: "user", Content: input}
		if len(fileBytes) > 0 {
			message.Content = ""
			if strings.TrimSpace(input) != "" {
				message.MultiContent = append(message.MultiContent, chat.MessageContentPart{Type: "text", Text: input})
			}
			message.MultiContent = append(message.MultiContent, chat.MessageContentPart{
				Type: "image_url", ImageURL: &chat.ImageURL{URL: image.DataURI()},
			})
		}
		messages = append(messages, message)
		chatOpts := &chat.ChatOptions{}
		if opts.Temperature != nil {
			chatOpts.Temperature = *opts.Temperature
			chatOpts.TemperatureSet = true
		}
		if opts.TopP != nil {
			chatOpts.TopP = *opts.TopP
		}
		if opts.MaxTokens != nil {
			chatOpts.MaxTokens = *opts.MaxTokens
		}
		chatOpts.Thinking = opts.Thinking
		if level, _ := api.ParseReasoningEffort(opts.ReasoningEffort); level != "" {
			chatOpts.ReasoningEffort = level
		}
		chatConfig := chat.ConfigFromModel(model)
		thinkingControl := chat.EffectiveThinkingControl(chatConfig)
		requestedLevel, requested := chatOpts.Reasoning()
		observations["stream"] = true
		observations["requested_thinking"] = requested && requestedLevel.Enabled()
		observations["requested_reasoning_effort"] = string(requestedLevel)
		observations["thinking_control"] = thinkingControl
		observations["thinking_parameter_sent"] = requested && thinkingControl != "none"
		if resolved, err := chat.Resolve(chatConfig); err == nil {
			observations["api"] = string(resolved.API)
			observations["capabilities"] = resolved.Capabilities()
		}

		stream, callErr := instance.ChatStream(ctx, messages, chatOpts)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		resp, callErr := consumeModelDebugChatStream(stream)
		if resp != nil {
			observations["reasoning_returned"] = strings.TrimSpace(resp.ReasoningContent) != ""
			observations["reasoning_characters"] = len([]rune(resp.ReasoningContent))
			observations["answer_characters"] = len([]rune(resp.Content))
		}
		writeModelDebugResult(c, started, requestPreview, resp, callErr, observations)
	case types.ModelTypeEmbedding:
		if opts.Similarity {
			h.debugEmbeddingSimilarity(c, id, input, documents, fileBytes, started, requestPreview, observations)
			return
		}
		if strings.TrimSpace(input) == "" && len(fileBytes) == 0 {
			_ = c.Error(errors.NewBadRequestError("input cannot be empty"))
			return
		}
		instance, callErr := h.service.GetEmbeddingModel(ctx, id)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		if len(fileBytes) > 0 {
			if strings.TrimSpace(input) != "" {
				_ = c.Error(errors.NewBadRequestError("test either text or an image for embedding"))
				return
			}
			imageModel, ok := embedding.AsImageEmbedder(instance)
			if !ok {
				_ = c.Error(errors.NewBadRequestError(embedding.ErrImagesUnsupported.Error()))
				return
			}
			prepared, prepErr := imageprep.Prepare(fileBytes, imageModel.ImageLimits())
			if prepErr != nil {
				_ = c.Error(errors.NewBadRequestError(prepErr.Error()))
				return
			}
			vectors, callErr := imageModel.BatchEmbedImages(ctx, []embedding.Image{prepared})
			observations["result_count"] = len(vectors)
			if len(vectors) > 0 {
				observations["dimension"] = len(vectors[0])
			}
			writeModelDebugResult(c, started, requestPreview, vectors, callErr, observations)
			return
		}
		vector, callErr := instance.Embed(ctx, input)
		observations["dimension"] = len(vector)
		writeModelDebugResult(c, started, requestPreview, vector, callErr, observations)
	case types.ModelTypeRerank:
		if strings.TrimSpace(input) == "" || (len(documents) == 0 && len(fileBytes) == 0) {
			_ = c.Error(errors.NewBadRequestError("query and documents cannot be empty"))
			return
		}
		instance, callErr := h.service.GetRerankModel(ctx, id)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		if len(fileBytes) > 0 {
			if len(documents) > 0 {
				_ = c.Error(errors.NewBadRequestError("test either text documents or an image for reranking"))
				return
			}
			imageModel, ok := rerank.AsImageReranker(instance)
			if !ok {
				_ = c.Error(errors.NewBadRequestError(rerank.ErrImagesUnsupported.Error()))
				return
			}
			prepared, prepErr := imageprep.Prepare(fileBytes, imageModel.ImageLimits())
			if prepErr != nil {
				_ = c.Error(errors.NewBadRequestError(prepErr.Error()))
				return
			}
			results, callErr := imageModel.RerankImages(ctx, input, []rerank.Image{prepared})
			observations["result_count"] = len(results)
			writeModelDebugResult(c, started, requestPreview, results, callErr, observations)
			return
		}
		results, callErr := instance.Rerank(ctx, input, documents)
		observations["result_count"] = len(results)
		writeModelDebugResult(c, started, requestPreview, results, callErr, observations)
	case types.ModelTypeVLLM:
		if len(fileBytes) == 0 {
			c.Error(errors.NewBadRequestError("image file is required"))
			return
		}
		instance, callErr := h.service.GetVLMModel(ctx, id)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		result, callErr := instance.Predict(ctx, [][]byte{fileBytes}, input)
		observations["answer_characters"] = len([]rune(result))
		writeModelDebugResult(c, started, requestPreview, result, callErr, observations)
	case types.ModelTypeASR:
		if len(fileBytes) == 0 {
			c.Error(errors.NewBadRequestError("audio file is required"))
			return
		}
		instance, callErr := h.service.GetASRModel(ctx, id)
		if callErr != nil {
			writeModelDebugResult(c, started, requestPreview, nil, callErr, observations)
			return
		}
		result, callErr := instance.Transcribe(ctx, fileBytes, fileName)
		if result != nil {
			observations["text_characters"] = len([]rune(result.Text))
			observations["segment_count"] = len(result.Segments)
		}
		writeModelDebugResult(c, started, requestPreview, result, callErr, observations)
	default:
		c.Error(errors.NewBadRequestError("unsupported model type"))
	}
}

// UpdateModelRequest defines the structure for model update requests
// Contains fields that can be updated for an existing model
type UpdateModelRequest struct {
	Name        string       `json:"name"`
	DisplayName *string      `json:"display_name"`
	Description *string      `json:"description"`
	Parameters  ModelOptions `json:"parameters"`
	ChannelID   string       `json:"channel_id"`
}

// UpdateModel godoc
// @Summary      更新模型
// @Tags 模型管理
// @Description  更新模型配置信息
// @Accept       json
// @Produce      json
// @Param        id       path      string              true  "模型ID"
// @Param        request  body      UpdateModelRequest  true  "更新信息"
// @Success      200      {object}  handler.DataResponse{data=dto.ModelResponse}  "更新后的模型"
// @Failure      404      {object}  handler.ErrorResponse         "模型不存在"
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models/{id} [put]
func (h *ModelHandler) UpdateModel(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start updating model")

	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		logger.Error(ctx, "Model ID is empty")
		c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}

	var req UpdateModelRequest
	var raw map[string]json.RawMessage
	if err := c.ShouldBindBodyWith(&req, binding.JSON); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	if err := c.ShouldBindBodyWith(&raw, binding.JSON); err != nil {
		logger.Error(ctx, "Failed to parse request parameters", err)
		c.Error(errors.NewBadRequestError(err.Error()))
		return
	}

	logger.Infof(ctx, "Retrieving model information, ID: %s", id)
	model, err := h.service.GetModelForEdit(ctx, id)
	if err != nil {
		if err == service.ErrModelNotFound {
			logger.Warnf(ctx, "Model not found, ID: %s", id)
			c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	if req.Name != "" {
		model.Name = req.Name
	}
	if req.DisplayName != nil {
		model.DisplayName = secutils.SanitizeForLog(*req.DisplayName)
	}
	if req.Description != nil {
		model.Description = secutils.SanitizeForLog(*req.Description)
	}

	if req.ChannelID != "" {
		model.ChannelID = req.ChannelID
	}
	// PUT is used by the editor for all model types, but each type only sends
	// the fields it exposes. Merge the explicitly supplied parameter fields
	// so editing a display name or moving a channel cannot erase capabilities
	// that were omitted from this request.
	p := model.Parameters.ModelOnly()
	if rawParams, ok := raw["parameters"]; ok && string(rawParams) != "null" {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rawParams, &fields); err != nil {
			c.Error(errors.NewBadRequestError("invalid parameters"))
			return
		}
		if embedding, ok := fields["embedding_parameters"]; ok {
			if err := json.Unmarshal(embedding, &p.EmbeddingParameters); err != nil {
				c.Error(errors.NewBadRequestError("invalid embedding parameters"))
				return
			}
		}
		if _, ok := fields["parameter_size"]; ok {
			p.ParameterSize = req.Parameters.ParameterSize
		}
		if _, ok := fields["supports_vision"]; ok {
			p.SupportsVision = req.Parameters.SupportsVision
		}
		if _, ok := fields["context_window"]; ok {
			p.ContextWindow = req.Parameters.ContextWindow
		}
		if _, ok := fields["max_output_tokens"]; ok {
			p.MaxOutputTokens = req.Parameters.MaxOutputTokens
		}
		if _, ok := fields["max_concurrency"]; ok {
			p.MaxConcurrency = req.Parameters.MaxConcurrency
		}
		if _, ok := fields["extra_config"]; ok {
			p.ExtraConfig = req.Parameters.ExtraConfig
		}
		if _, ok := fields["spec"]; ok {
			p.Spec = req.Parameters.Spec
		}
	}
	model.Parameters = p
	logger.Infof(ctx, "Updating model, ID: %s, Name: %s", id, model.Name)
	if err := h.service.UpdateModel(ctx, model); err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Model updated successfully, ID: %s", id)

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewModelResponse(ctx, model),
	})
}

// PatchModelRequest is the body of PATCH /models/{id}.
type PatchModelRequest struct {
	// 新的显示名称，空字符串表示改回使用模型名
	DisplayName *string `json:"display_name" extensions:"x-agent"`
	// 新的描述
	Description *string `json:"description" extensions:"x-agent"`
}

// PatchModel godoc
// @Summary      修改模型显示信息
// @Tags 模型管理
// @Description  只修改显示名称和描述；接入配置与凭据保持不变。
// @Accept       json
// @Produce      json
// @Param        id       path      string             true  "模型ID"  extensions(x-agent=model_id)
// @Param        request  body      PatchModelRequest  true  "要修改的字段"
// @Success      200      {object}  handler.DataResponse{data=dto.ModelResponse}  "更新后的模型"
// @Failure      400      {object}  handler.ErrorResponse         "请求参数错误"
// @Failure      403      {object}  handler.ErrorResponse         "内置模型只能由系统管理员修改"
// @Failure      404      {object}  handler.ErrorResponse         "模型不存在"
// @x-agent      {"id":"model.update","risk":"write","role":"admin","target":"model.get","label":"name"}
// @x-agent-hint "Renames a model for display or changes its description; its endpoint, key and settings stay as they are. To change those, give the user open_page with model_id."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models/{id} [patch]
func (h *ModelHandler) PatchModel(c *gin.Context) {
	ctx := c.Request.Context()
	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		_ = c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}
	var req PatchModelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		_ = c.Error(errors.NewBadRequestError(err.Error()))
		return
	}
	if req.DisplayName == nil && req.Description == nil {
		_ = c.Error(errors.NewBadRequestError("display_name or description is required"))
		return
	}

	model, err := h.service.GetModelForEdit(ctx, id)
	if err != nil {
		if err == service.ErrModelNotFound {
			_ = c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		_ = c.Error(errors.NewInternalServerError(err.Error()))
		return
	}
	if req.DisplayName != nil {
		model.DisplayName = secutils.SanitizeForLog(strings.TrimSpace(*req.DisplayName))
	}
	if req.Description != nil {
		model.Description = *req.Description
	}
	if err := h.service.UpdateModel(ctx, model); err != nil {
		if appErr, ok := errors.IsAppError(err); ok {
			_ = c.Error(appErr)
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		_ = c.Error(errors.NewInternalServerError(err.Error()))
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    dto.NewModelResponse(ctx, model),
	})
}

// DeleteModel godoc
// @Summary      删除模型
// @Tags 模型管理
// @Description  删除指定的模型
// @Accept       json
// @Produce      json
// @Param        id   path      string  true  "模型ID"  extensions(x-agent=model_id)
// @Success      200  {object}  handler.MessageResponse  "删除成功"
// @Failure      400  {object}  handler.ErrorResponse         "模型仍被知识库、智能体或长期记忆引用"
// @Failure      404  {object}  handler.ErrorResponse         "模型不存在"
// @x-agent      {"id":"model.delete","risk":"destructive","role":"admin","target":"model.get","label":"name"}
// @x-agent-hint "Deletes one model while preserving its channel. Refused while a knowledge base, agent or long-term memory still uses it; the error names them, so tell the user what to switch first. Cannot be undone."
// @Security Bearer
// @Security ApiKeyAuth
// @x-api-key {"scope":"platform","anyOf":["manage_models"]}
// @Router       /models/{id} [delete]
func (h *ModelHandler) DeleteModel(c *gin.Context) {
	ctx := c.Request.Context()

	logger.Info(ctx, "Start deleting model")

	id := secutils.SanitizeForLog(c.Param("id"))
	if id == "" {
		logger.Error(ctx, "Model ID is empty")
		c.Error(errors.NewBadRequestError("Model ID cannot be empty"))
		return
	}

	logger.Infof(ctx, "Deleting model, ID: %s", id)
	if err := h.service.DeleteModel(ctx, id); err != nil {
		if err == service.ErrModelNotFound {
			logger.Warnf(ctx, "Model not found, ID: %s", id)
			c.Error(errors.NewNotFoundError("Model not found"))
			return
		}
		if appErr, ok := errors.IsAppError(err); ok {
			c.Error(appErr)
			return
		}
		logger.ErrorWithFields(ctx, err, nil)
		c.Error(errors.NewInternalServerError(err.Error()))
		return
	}

	logger.Infof(ctx, "Model deleted successfully, ID: %s", id)
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "Model deleted",
	})
}
