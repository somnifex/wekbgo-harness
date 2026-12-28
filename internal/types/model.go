package types

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"maps"
	"time"

	"github.com/google/uuid"

	"gorm.io/gorm"
)

// ModelType represents the type of AI model
type ModelType string

const (
	ModelTypeEmbedding   ModelType = "Embedding"   // Embedding model
	ModelTypeRerank      ModelType = "Rerank"      // Rerank model
	ModelTypeKnowledgeQA ModelType = "KnowledgeQA" // KnowledgeQA model
	ModelTypeVLLM        ModelType = "VLLM"        // VLLM model
	ModelTypeASR         ModelType = "ASR"         // ASR (Automatic Speech Recognition) model
)

// ModelStatus represents the status of the model
type ModelStatus string

const (
	ModelStatusActive ModelStatus = "active" // Model is active
)

// ModelUsageBinding is a stable API identifier for one configuration field
// that references a model. Clients localize these values; repository column
// names and JSON paths must not leak into the response contract.
type ModelUsageBinding string

// Model usage binding constants identify supported model-reference roles.
const (
	ModelUsageBindingEmbeddingModel       ModelUsageBinding = "embedding_model"
	ModelUsageBindingSummaryModel         ModelUsageBinding = "summary_model"
	ModelUsageBindingQuestionModel        ModelUsageBinding = "question_model"
	ModelUsageBindingImageProcessingModel ModelUsageBinding = "image_processing_model"
	ModelUsageBindingVLMModel             ModelUsageBinding = "vlm_model"
	ModelUsageBindingASRModel             ModelUsageBinding = "asr_model"
	ModelUsageBindingWikiSynthesisModel   ModelUsageBinding = "wiki_synthesis_model"
	ModelUsageBindingAutoTagModel         ModelUsageBinding = "auto_tag_model"
	ModelUsageBindingChatModel            ModelUsageBinding = "chat_model"
	ModelUsageBindingRerankModel          ModelUsageBinding = "rerank_model"
	ModelUsageBindingQueryUnderstandModel ModelUsageBinding = "query_understand_model"
	ModelUsageBindingFollowUpModel        ModelUsageBinding = "follow_up_model"
	ModelUsageBindingExtractModel         ModelUsageBinding = "extract_model"
)

// ModelUsageResource is the minimal, non-sensitive projection returned when a
// knowledge base or agent prevents model deletion.
type ModelUsageResource struct {
	ID       string              `json:"id"`
	Name     string              `json:"name"`
	Bindings []ModelUsageBinding `json:"bindings"`
}

type ModelUsageMemory struct {
	Bindings []ModelUsageBinding `json:"bindings"`
}

// ModelUsageListLimit caps how many knowledge bases or agents are listed in a
// model-in-use error. Totals are returned separately so the cap cannot
// under-count the references that actually block deletion.
const ModelUsageListLimit = 50

type ModelUsageDetails struct {
	KnowledgeBases     []ModelUsageResource `json:"knowledge_bases"`
	Agents             []ModelUsageResource `json:"agents"`
	LongTermMemory     ModelUsageMemory     `json:"long_term_memory"`
	KnowledgeBaseTotal int64                `json:"knowledge_base_total"`
	AgentTotal         int64                `json:"agent_total"`
}

// InUse reports whether at least one active object references the model.
func (d ModelUsageDetails) InUse() bool {
	return d.KnowledgeBaseTotal > 0 || d.AgentTotal > 0 ||
		len(d.KnowledgeBases) > 0 || len(d.Agents) > 0 ||
		len(d.LongTermMemory.Bindings) > 0
}

// ModelSource represents the source of the model
type ModelSource string

const (
	ModelSourceRemote      ModelSource = "remote"       // Remote model
	ModelSourceAliyun      ModelSource = "aliyun"       // Aliyun DashScope model
	ModelSourceZhipu       ModelSource = "zhipu"        // Zhipu model
	ModelSourceVolcengine  ModelSource = "volcengine"   // Volcengine model
	ModelSourceDeepseek    ModelSource = "deepseek"     // Deepseek model
	ModelSourceHunyuan     ModelSource = "hunyuan"      // Hunyuan model
	ModelSourceMinimax     ModelSource = "minimax"      // Minimax mode
	ModelSourceOpenAI      ModelSource = "openai"       // OpenAI model
	ModelSourceGemini      ModelSource = "gemini"       // Gemini model
	ModelSourceMimo        ModelSource = "mimo"         // Mimo model
	ModelSourceSiliconFlow ModelSource = "siliconflow"  // SiliconFlow model
	ModelSourceJina        ModelSource = "jina"         // Jina AI model
	ModelSourceOpenRouter  ModelSource = "openrouter"   // OpenRouter model
	ModelSourceLiteLLM     ModelSource = "litellm"      // LiteLLM proxy model
	ModelSourceRequesty    ModelSource = "requesty"     // Requesty model
	ModelSourceNvidia      ModelSource = "nvidia"       // NVIDIA model
	ModelSourceNovita      ModelSource = "novita"       // Novita AI model
	ModelSourceAzureOpenAI ModelSource = "azure_openai" // Azure OpenAI model
)

// EmbeddingParameters represents the embedding parameters for a model
type EmbeddingParameters struct {
	Dimension                 int  `yaml:"dimension"                   json:"dimension"`
	TruncatePromptTokens      int  `yaml:"truncate_prompt_tokens"      json:"truncate_prompt_tokens"`
	SupportsDimensionOverride bool `yaml:"supports_dimension_override" json:"supports_dimension_override"`
}

type ModelParameters struct {
	BaseURL             string              `yaml:"base_url"             json:"base_url,omitempty"`
	APIKey              string              `yaml:"api_key"              json:"api_key,omitempty"`
	InterfaceType       string              `yaml:"interface_type"       json:"interface_type,omitempty"`
	EmbeddingParameters EmbeddingParameters `yaml:"embedding_parameters" json:"embedding_parameters"`
	ParameterSize       string              `yaml:"parameter_size"       json:"parameter_size"`         // Model parameter size (e.g., "7B", "13B", "70B")
	Provider            string              `yaml:"provider"             json:"provider,omitempty"`     // Provider identifier: openai, aliyun, zhipu, generic
	ExtraConfig         map[string]string   `yaml:"extra_config"         json:"extra_config,omitempty"` // Provider-specific configuration
	// CustomHeaders 允许在调用远程模型 API 时附加自定义 HTTP 请求头，
	// 用途类似 Python OpenAI SDK 的 extra_headers 参数，
	// 常见场景包括透传企业网关鉴权信息、追踪 ID、路由标识等。
	// 保留字段（Authorization、api-key、Content-Type、Accept 等）会在运行期被忽略以避免破坏签名/鉴权流程。
	CustomHeaders  map[string]string `yaml:"custom_headers,omitempty" json:"custom_headers,omitempty"`
	SupportsVision bool              `yaml:"supports_vision"      json:"supports_vision"` // Whether the model accepts image/multimodal input
	// ContextWindow is the model's total context window in tokens and
	// MaxOutputTokens the most it emits in one response. Both are provider
	// facts the agent cannot discover but has to act on: the context window is
	// what decides when conversation history gets compacted, and assuming a
	// window larger than the real one means compaction never fires and the
	// provider rejects the request mid-conversation instead. 0 means unknown,
	// which falls back to DefaultMaxContextTokens.
	ContextWindow   int `yaml:"context_window,omitempty"    json:"context_window,omitempty"`
	MaxOutputTokens int `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	// MaxConcurrency caps concurrent in-flight BACKGROUND (ingestion /
	// enrichment) calls to THIS specific model, keyed by model ID and shared
	// across all replicas. 0 (the default) means "fall back to the
	// process-wide model.max_concurrency". Interactive user-facing calls are
	// never gated. Only chat / vlm / embedding honour this (see limiter.Gate).
	MaxConcurrency int    `yaml:"max_concurrency,omitempty" json:"max_concurrency,omitempty"`
	AppSecret      string `yaml:"app_secret,omitempty" json:"app_secret,omitempty"` // AES-256 加密存储，实际承载上游 API Key
	// Spec overrides the catalog entry for this row: protocol, capability
	// flags and the flat protocol compat object. Everything omitted is
	// inherited from the vendor catalog (see internal/models/catalog).
	Spec *ModelSpecOverride `yaml:"spec,omitempty" json:"spec,omitempty"`
}

// ModelSpecOverride is the per-row slice of a catalog model entry that an
// operator may pin from the UI or YAML. Compat is the flat protocol-specific
// object decoded by internal/models/runtime/compat.go using the API settings.
type ModelSpecOverride struct {
	API             string             `yaml:"api,omitempty"               json:"api,omitempty"`
	Reasoning       *bool              `yaml:"reasoning,omitempty"         json:"reasoning,omitempty"`
	Input           []string           `yaml:"input,omitempty"             json:"input,omitempty"`
	ContextWindow   int                `yaml:"context_window,omitempty"    json:"context_window,omitempty"`
	MaxOutputTokens int                `yaml:"max_output_tokens,omitempty" json:"max_output_tokens,omitempty"`
	ThinkingLevels  map[string]*string `yaml:"thinking_levels,omitempty"   json:"thinking_levels,omitempty"`
	// Compat is a plain object so it round-trips through both JSON (API,
	// database column) and YAML (builtin_models.yaml).
	Compat map[string]any `yaml:"compat,omitempty" json:"compat,omitempty"`
}

// GenerationSpec keeps older row-level limits when no equivalent spec
// override was supplied. The returned value never mutates the stored row.
func (p ModelParameters) GenerationSpec() *ModelSpecOverride {
	if p.ContextWindow <= 0 && p.MaxOutputTokens <= 0 && !p.SupportsVision {
		return p.Spec
	}
	var spec ModelSpecOverride
	if p.Spec != nil {
		spec = *p.Spec
	}
	if spec.ContextWindow == 0 {
		spec.ContextWindow = p.ContextWindow
	}
	if spec.MaxOutputTokens == 0 {
		spec.MaxOutputTokens = p.MaxOutputTokens
	}
	if p.SupportsVision && len(spec.Input) == 0 {
		spec.Input = []string{"text", "image"}
	}
	return &spec
}

// CompatJSON renders Compat for the catalog decoder; nil when unset.
func (o *ModelSpecOverride) CompatJSON() json.RawMessage {
	if o == nil || len(o.Compat) == 0 {
		return nil
	}
	data, err := json.Marshal(o.Compat)
	if err != nil {
		return nil
	}
	return data
}

// Serialize models through dto.NewModelResponse instead of clearing credentials on shared entities.

// ModelIDMaxLen is the upper bound on `models.id`. Matches the actual
// varchar(64) column in schema.sql. Loaders that accept user-provided ids (e.g. the
// built-in models YAML loader) must reject anything longer to avoid a
// "value too long for type" failure at INSERT time.
const ModelIDMaxLen = 64

// ModelDisplayNameMaxLen matches models.display_name VARCHAR(255).
const ModelDisplayNameMaxLen = 255

// Model represents the AI model
type Model struct {
	ChannelID string        `json:"channel_id" yaml:"channel_id" gorm:"not null;index"`
	Channel   *ModelChannel `json:"-" yaml:"-" gorm:"foreignKey:ChannelID"`
	// Unique identifier of the model. The actual DB schema width is
	// varchar(64) on both PostgreSQL and SQLite (see ModelIDMaxLen);
	// GORM's struct tag is documented to match so AutoMigrate paths
	// produce the same shape.
	ID string `yaml:"id"          json:"id"          gorm:"type:varchar(64);primaryKey"`

	// Name of the model
	Name string `yaml:"name"        json:"name"`
	// Optional user-facing display name. Runtime calls still use Name.
	DisplayName string `yaml:"display_name" json:"display_name" gorm:"type:varchar(255);default:''"`
	// Type of the model
	Type ModelType `yaml:"type"        json:"type"`
	// Source of the model
	Source ModelSource `yaml:"source"      json:"source"`
	// Description of the model
	Description string `yaml:"description" json:"description"`
	// Model parameters in JSON format
	Parameters ModelParameters `yaml:"parameters"  json:"parameters"  gorm:"type:json"`
	// Whether the model is the default model
	IsDefault  bool     `yaml:"is_default"  json:"is_default"`
	DefaultFor []string `yaml:"-" json:"default_for,omitempty" gorm:"-"`
	IsBuiltin  bool     `yaml:"is_builtin"  json:"is_builtin"  gorm:"default:false"`
	// ManagedBy identifies which subsystem owns this row's lifecycle.
	// Empty / "" = manually created (UI / API / hand-written SQL); the YAML
	// builtin-models loader leaves these untouched.
	// "yaml" = declared in config/builtin_models.yaml; on every startup the
	// loader UPSERTs the YAML set and soft-deletes YAML-managed rows whose
	// id is no longer present in the file. Future origins (e.g. "helm",
	// "operator") can claim their own slice without interfering.
	ManagedBy string `yaml:"managed_by"  json:"managed_by,omitempty"  gorm:"type:varchar(32);default:''"`
	// Model status, default: active
	Status ModelStatus `yaml:"status"      json:"status"`
	// Creation time of the model
	CreatedAt time.Time `yaml:"created_at"  json:"created_at"`
	// Last updated time of the model
	UpdatedAt time.Time `yaml:"updated_at"  json:"updated_at"`
	// Deletion time of the model
	DeletedAt gorm.DeletedAt `yaml:"deleted_at"  json:"deleted_at"  gorm:"index"`
}

// ModelOnly strips the resolved connection before any database write.
func (c ModelParameters) ModelOnly() ModelParameters {
	c.APIKey, c.AppSecret, c.BaseURL, c.Provider, c.InterfaceType = "", "", "", "", ""
	c.CustomHeaders = nil
	c.ExtraConfig = maps.Clone(c.ExtraConfig)
	for k := range c.ExtraConfig {
		if !IsModelExtraField(k) {
			delete(c.ExtraConfig, k)
		}
	}
	return c
}

// IsModelExtraField identifies request settings that belong to one model.
func IsModelExtraField(key string) bool {
	switch key {
	case "api", "remote_model_name", "thinking_control", "keep_alive", "score_scale", "truncate_prompt_tokens", "instruction":
		return true
	}
	return false
}
func (c ModelParameters) Value() (driver.Value, error) { return json.Marshal(c.ModelOnly()) }
func (c *ModelParameters) Scan(value any) error {
	var b []byte
	switch v := value.(type) {
	case nil:
		return nil
	case []byte:
		b = v
	case string:
		b = []byte(v)
	default:
		return fmt.Errorf("invalid model parameters %T", value)
	}
	return json.Unmarshal(b, c)
}

// BeforeCreate is a GORM hook that runs before creating a new model record.
// Generates a UUID only when the caller has not supplied an ID — preserves
// stable IDs declared in built-in model YAML config while keeping the
// existing UUID behaviour for API-driven model creation.
func (m *Model) BeforeCreate(tx *gorm.DB) (err error) {
	if m.ID == "" {
		m.ID = uuid.New().String()
	}
	return nil
}
