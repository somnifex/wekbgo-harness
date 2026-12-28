package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
)

var ErrBudget = errors.New("model budget exceeded")

// Meter accounts for a physical vendor attempt. It never receives the prompt,
// HTTP headers, remote URL, vendor error body or generated text.
type Meter interface {
	Reserve(context.Context, Reservation) error
	Settle(context.Context, string, Settlement) error
}

type Price struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cache_read"`
	CacheWrite float64 `json:"cache_write"`
	Currency   string  `json:"currency"`
}
type Billing struct {
	Meter           Meter `json:"-"`
	ChannelID       string
	Kind            types.ModelType
	MaxOutputTokens int
	Price           *Price
}
type Reservation struct {
	ID, ModelID, ModelName, ChannelID string
	Kind                              types.ModelType
	Price                             *Price
	Input, Output                     int64
}
type Settlement struct {
	Status       string
	Usage        types.TokenUsage
	AudioSeconds float64
}

const (
	Pending   = "pending"
	Unknown   = "unknown"
	Settled   = "settled"
	Estimated = "estimated"
	Cancelled = "cancelled"
)

type scopeKey struct{}
type ModelScope struct {
	Source, KB, Document, Task string
	Documents                  []string
}

func Scope(ctx context.Context) ModelScope {
	s, _ := ctx.Value(scopeKey{}).(ModelScope)
	s.Documents = append([]string(nil), s.Documents...)
	return s
}
func WithScope(ctx context.Context, s ModelScope) context.Context {
	prev := Scope(ctx)
	if s.Source == "" {
		s.Source = prev.Source
	}
	if s.Task == "" {
		s.Task = prev.Task
	}
	if s.KB == "" {
		s.KB = prev.KB
	}
	s.Documents = append([]string(nil), s.Documents...)
	return context.WithValue(ctx, scopeKey{}, s)
}

type meterKey struct{}

func WithMeter(ctx context.Context, m Meter) context.Context {
	if m == nil {
		return ctx
	}
	return context.WithValue(ctx, meterKey{}, m)
}

type beforeKey struct{}

func WithSendCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, beforeKey{}, check)
}

func WireOutputLimit(raw []byte, modelLimit int) int {
	var body struct {
		MaxTokens  int `json:"max_tokens"`
		Completion int `json:"max_completion_tokens"`
		Output     int `json:"max_output_tokens"`
		Gemini     struct {
			MaxTokens int `json:"maxOutputTokens"`
		} `json:"generationConfig"`
	}
	_ = json.Unmarshal(raw, &body)
	if n := max(body.MaxTokens, body.Completion, body.Output, body.Gemini.MaxTokens); n > 0 {
		return n
	}
	if modelLimit > 0 {
		return modelLimit
	}
	return 4096
}

// A successful protocol decoder finalizes a response. An interrupted read,
// premature Close or transport failure keeps the original reservation.
type meteredBody struct {
	io.ReadCloser
	once    sync.Once
	ctx     context.Context
	meter   Meter
	request Reservation
}

func (b *meteredBody) Close() error {
	err := b.ReadCloser.Close()
	b.finish(Settlement{Status: Unknown})
	return err
}
func (b *meteredBody) finish(s Settlement) {
	if b == nil {
		return
	}
	b.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(b.ctx), 5*time.Second)
		defer cancel()
		if err := b.meter.Settle(ctx, b.request.ID, s); err != nil {
			logger.Errorf(ctx, "model attempt %s settlement: %v", b.request.ID, err)
		}
	})
}
func (e Endpoint) reserve(req *http.Request) (*meteredBody, error) {
	ctx := req.Context()
	m := e.Billing.Meter
	if m == nil {
		m, _ = ctx.Value(meterKey{}).(Meter)
	}
	if m == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r := Reservation{ID: uuid.NewString(), ModelID: e.ModelID, ModelName: e.Model, ChannelID: e.Billing.ChannelID, Kind: e.Billing.Kind, Price: e.Billing.Price}
	if r.Kind != types.ModelTypeASR {
		r.Input = max(1, (req.ContentLength+2)/3)
	}
	if r.Kind == types.ModelTypeKnowledgeQA || r.Kind == types.ModelTypeVLLM {
		var raw []byte
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			raw, err = io.ReadAll(body)
			body.Close()
			if err != nil {
				return nil, err
			}
		}
		r.Output = int64(WireOutputLimit(raw, e.Billing.MaxOutputTokens))
	}
	if err := m.Reserve(ctx, r); err != nil {
		return nil, err
	}
	b := &meteredBody{ctx: ctx, meter: m, request: r}
	if err := ctx.Err(); err != nil {
		b.finish(Settlement{Status: Cancelled})
		return nil, err
	}
	if check, ok := ctx.Value(beforeKey{}).(func() error); ok {
		if err := check(); err != nil {
			b.finish(Settlement{Status: Cancelled})
			return nil, err
		}
	}
	return b, nil
}

func FinishResponse(body io.Reader, usage *types.TokenUsage, finish string, seconds float64) {
	b, ok := body.(*meteredBody)
	if !ok {
		return
	}
	s := Settlement{Status: Settled, AudioSeconds: seconds}
	if usage != nil {
		s.Usage = *usage
	}
	if s.Usage.TotalTokens <= 0 && s.Usage.PromptTokens+s.Usage.CompletionTokens <= 0 && seconds <= 0 {
		if finish == "network_error" || finish == "incomplete" || b.ctx.Err() != nil {
			b.finish(Settlement{Status: Unknown})
			return
		}
		s.Status = Estimated
		s.Usage = types.TokenUsage{PromptTokens: int(b.request.Input), CompletionTokens: int(b.request.Output), TotalTokens: int(b.request.Input + b.request.Output)}
	}
	b.finish(s)
}
func finishJSON(body io.Reader, raw []byte) {
	if _, ok := body.(*meteredBody); !ok {
		return
	}
	var v struct {
		Usage struct {
			types.TokenUsage
			Input   int     `json:"input_tokens"`
			Seconds float64 `json:"seconds"`
		} `json:"usage"`
		Duration float64 `json:"duration"`
		Metadata struct {
			Tokens int `json:"totalTokenCount"`
		} `json:"usageMetadata"`
	}
	_ = json.Unmarshal(raw, &v)
	u := v.Usage.TokenUsage
	u.PromptTokens = max(u.PromptTokens, v.Usage.Input)
	u.TotalTokens = max(u.TotalTokens, v.Metadata.Tokens)
	FinishResponse(body, &u, "", max(v.Duration, v.Usage.Seconds))
}

type streamMeterKey struct{}

func WithStreamMeter(ctx context.Context, body io.Reader) context.Context {
	if b, ok := body.(*meteredBody); ok {
		return context.WithValue(ctx, streamMeterKey{}, b)
	}
	return ctx
}
