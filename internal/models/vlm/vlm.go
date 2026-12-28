package vlm

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/models/api"

	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
)

// ErrTruncatedCompletion means the model exhausted its output budget
// (finish_reason=length). Callers can errors.Is it to tell a truncated answer
// apart from a genuinely empty one.
var ErrTruncatedCompletion = errors.New("VLM completion truncated")

// VLM defines the interface for Vision Language Model operations.
type VLM interface {
	// Predict sends one or more images with a text prompt to the VLM and returns the generated text.
	Predict(ctx context.Context, imgBytes [][]byte, prompt string) (string, error)
	// PredictWithOptions sends the same request with per-call tunings that the
	// client-level config cannot express. Implementations must honour it; the
	// decorators below pass it through untouched.
	PredictWithOptions(ctx context.Context, imgBytes [][]byte, prompt string, opts *PredictOptions) (string, error)

	GetModelName() string
	GetModelID() string
}

// PredictOptions tunes a single image request. Every field is optional and nil
// means "whatever this client was built with", which is what keeps the model
// row, the knowledge base and the per-action switch from overriding each other
// by accident: an unset field never writes anything.
type PredictOptions struct {
	// Thinking pins the thinking switch for this call. Leaving a reasoning model
	// on costs a vision call more than it returns it: the completion budget goes
	// to reasoning, and at the vision default temperature the answer can come
	// back empty after the model has already listed the answer in its reasoning.
	// An OCR caller cannot tell that apart from an image with no text, so the
	// switch is per-action rather than per-model.
	Thinking *bool
}

// Config holds the configuration needed to create a VLM instance.
type Config struct {
	Billing       api.Billing `json:"-"`
	Source        types.ModelSource
	BaseURL       string
	ModelName     string
	APIKey        string
	ModelID       string
	InterfaceType string
	Provider      string
	// MaxConcurrency caps concurrent background calls to this model; 0 falls
	// back to the process-wide default (see limiter.GateN).
	MaxConcurrency int
	// Spec carries per-row catalog overrides (protocol, compat, levels). VLM
	// calls now go through the chat factory, so the override has to travel
	// with them — otherwise /models reports capabilities computed WITH the
	// override while the actual request is built without it.
	Spec  *types.ModelSpecOverride
	Extra map[string]any
	// CustomHeaders 允许在调用远程 API 时附加自定义 HTTP 请求头（类似 OpenAI Python SDK 的 extra_headers）。
	CustomHeaders map[string]string
}

// ConfigFromModel 为模型调用和连接测试构造相同的视觉模型配置。
// 未指定 InterfaceType 时使用 openai。
func ConfigFromModel(m *types.Model) *Config {
	if m == nil {
		return nil
	}
	ifType := m.Parameters.InterfaceType
	if ifType == "" {
		ifType = "openai"
	}
	return &Config{
		ModelID:        m.ID,
		Billing:        api.Billing{ChannelID: m.ChannelID},
		APIKey:         m.Parameters.APIKey,
		BaseURL:        m.Parameters.BaseURL,
		ModelName:      m.Name,
		Source:         m.Source,
		InterfaceType:  ifType,
		Provider:       m.Parameters.Provider,
		MaxConcurrency: m.Parameters.MaxConcurrency,
		Spec:           m.Parameters.GenerationSpec(),
		Extra:          stringMapToAnyMap(m.Parameters.ExtraConfig),
		CustomHeaders:  m.Parameters.CustomHeaders,
	}
}

func stringMapToAnyMap(in map[string]string) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// NewVLM creates a VLM instance based on the provided configuration.
func NewVLM(config *Config) (VLM, error) {
	var v VLM
	v, err := NewRemoteAPIVLM(config)
	if err != nil {
		return v, err
	}
	if logger.LLMDebugEnabled() {
		v = &debugVLM{inner: v}
	}
	v, err = wrapVLMLangfuse(v, nil)
	// Outermost: hold the per-model concurrency slot only around the real
	// provider round-trip, so the wait is excluded from debug/langfuse timing.
	return wrapVLMConcurrency(v, config.MaxConcurrency, err)
}
