package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/models/governance"
	"github.com/somnifex/wekbgo/internal/types"
)

type governedChat struct {
	primary chat.Chat
	service *modelService
}

func (c *governedChat) GetModelID() string   { return c.primary.GetModelID() }
func (c *governedChat) GetModelName() string { return c.primary.GetModelName() }

type modelChoice struct {
	client chat.Chat
	model  *types.Model
	permit *governance.Permit
}

func (c modelChoice) finish(ctx context.Context, failed bool) {
	if err := c.permit.Complete(ctx, failed); err != nil {
		logger.Errorf(ctx, "model circuit update: %v", err)
	}
}
func transientFailure(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, api.ErrBudget) {
		return false
	}
	var h *api.HTTPError
	if errors.As(err, &h) {
		return h.StatusCode == http.StatusRequestTimeout || h.StatusCode == 429 || h.StatusCode >= 500 && h.StatusCode < 600
	}
	var t *api.TransportError
	return errors.As(err, &t) || errors.Is(err, context.DeadlineExceeded)
}
func fixedModel(ctx context.Context, messages []chat.Message, opts *chat.ChatOptions) bool {
	if source := api.Scope(ctx).Source; source == "debug" || source == "probe" || opts != nil && opts.RequireImage {
		return true
	}
	for _, m := range messages {
		if m.ReasoningSignature != "" || len(m.ReasoningMetadata) > 0 {
			return true
		}
		for _, call := range m.ToolCalls {
			if len(call.ProviderMetadata) > 0 {
				return true
			}
		}
	}
	return false
}
func acceptsRequest(cfg *chat.ChatConfig, messages []chat.Message, opts *chat.ChatOptions, stream bool) bool {
	r, err := chat.Resolve(cfg)
	if err != nil {
		return false
	}
	if !r.Spec.AcceptsImages() {
		for _, m := range messages {
			if len(m.Images) > 0 {
				return false
			}
			for _, part := range m.MultiContent {
				if part.ImageURL != nil {
					return false
				}
			}
		}
	}
	raw, err := chat.NewRemoteChat(cfg)
	if err != nil {
		return false
	}
	builder, ok := raw.(interface {
		BuildRequestBody([]api.Message, *api.Options, bool) (map[string]any, error)
	})
	if !ok {
		return false
	}
	body, err := builder.BuildRequestBody(messages, opts, stream)
	if err != nil {
		return false
	}
	data, err := json.Marshal(body)
	if err != nil {
		return false
	}
	out := api.WireOutputLimit(data, r.Spec.MaxOutputTokens)
	return (r.Spec.MaxOutputTokens <= 0 || out <= r.Spec.MaxOutputTokens) && (r.Spec.ContextWindow <= 0 || out+(len(data)+2)/3 <= r.Spec.ContextWindow)
}

// Candidates are opened through the raw factory. Never follow a candidate's
// own fallback chain or carry a permit across physical models.
func (c *governedChat) choices(ctx context.Context, messages []chat.Message, opts *chat.ChatOptions, stream bool) (func() (modelChoice, error), error) {
	primary := c.GetModelID()
	var p governance.Policy
	var err error
	if !fixedModel(ctx, messages, opts) {
		p, err = c.service.governance.Policy(ctx)
		if err != nil {
			return nil, err
		}
	}
	ids := append([]string{primary}, p.Fallbacks[primary]...)
	enabled := len(ids) > 1
	return func() (modelChoice, error) {
		for len(ids) > 0 {
			id := ids[0]
			ids = ids[1:]
			if err := ctx.Err(); err != nil {
				return modelChoice{}, err
			}
			model, err := c.service.GetModelByID(ctx, id)
			if err != nil {
				if id == primary {
					return modelChoice{}, err
				}
				continue
			}
			if model.Type != types.ModelTypeKnowledgeQA {
				continue
			}
			cfg := chat.ConfigFromModel(model)
			cfg.Billing.Meter = c.service.governance
			if id != primary && !acceptsRequest(cfg, messages, opts, stream) {
				continue
			}
			client, err := chat.NewChat(cfg)
			if err != nil {
				if id == primary {
					return modelChoice{}, err
				}
				continue
			}
			var permit *governance.Permit
			if enabled {
				permit, err = c.service.governance.Allow(ctx, p, id, model.ChannelID)
				if err != nil {
					return modelChoice{}, err
				}
				if permit == nil {
					continue
				}
			}
			return modelChoice{client, model, permit}, nil
		}
		return modelChoice{}, nil
	}, nil
}

var errUnavailableModel = errors.New("no available generation model")

func (c *governedChat) Chat(ctx context.Context, messages []chat.Message, opts *chat.ChatOptions) (*types.ChatResponse, error) {
	next, err := c.choices(ctx, messages, opts, false)
	if err != nil {
		return nil, err
	}
	last := errUnavailableModel
	for {
		choice, err := next()
		if err != nil {
			return nil, err
		}
		if choice.client == nil {
			return nil, last
		}
		resp, err := choice.client.Chat(ctx, messages, opts)
		failed := transientFailure(ctx, err)
		choice.finish(ctx, failed)
		if resp != nil {
			resp.EffectiveModelID = choice.model.ID
			resp.EffectiveModelName = choice.model.Name
			resp.EffectiveModelKey = modelCacheIdentity(choice.model)
		}
		if !failed || resp != nil && (resp.Content != "" || len(resp.ToolCalls) > 0) {
			return resp, err
		}
		last = err
	}
}
func (c *governedChat) ChatStream(ctx context.Context, messages []chat.Message, opts *chat.ChatOptions) (<-chan types.StreamResponse, error) {
	next, err := c.choices(ctx, messages, opts, true)
	if err != nil {
		return nil, err
	}
	last := errUnavailableModel
	for {
		choice, err := next()
		if err != nil {
			return nil, err
		}
		if choice.client == nil {
			return nil, last
		}
		attempt, cancel := context.WithCancel(ctx)
		stream, err := choice.client.ChatStream(attempt, messages, opts)
		if err != nil {
			cancel()
			failed := transientFailure(ctx, err)
			choice.finish(ctx, failed)
			if !failed {
				return nil, err
			}
			last = err
			continue
		}
		// Inspect the first answer before handing the stream to its caller. After
		// any visible frame the stream stays pinned even if it is interrupted.
		var first types.StreamResponse
		var ok bool
		select {
		case first, ok = <-stream:
		case <-ctx.Done():
			cancel()
			choice.finish(ctx, false)
			return nil, ctx.Err()
		}
		if !ok || first.FinishReason == types.FinishReasonIncomplete && first.Content == "" || first.ResponseType == types.ResponseTypeError && first.FinishReason == types.FinishReasonIncomplete {
			cancel()
			choice.finish(ctx, true)
			last = fmt.Errorf("model stream ended before first frame")
			continue
		}
		out := make(chan types.StreamResponse)
		go func() {
			defer close(out)
			defer cancel()
			failed := false
			defer func() { choice.finish(ctx, failed) }()
			for frame := first; ; {
				if frame.FinishReason == types.FinishReasonIncomplete {
					failed = true
				}
				select {
				case out <- frame:
				case <-ctx.Done():
					return
				}
				select {
				case <-ctx.Done():
					return
				case frame, ok = <-stream:
					if !ok {
						return
					}
				}
			}
		}()
		return out, nil
	}
}
func modelCacheIdentity(m *types.Model) string {
	key := m.ID + "/" + m.ChannelID + "/" + m.UpdatedAt.UTC().Format(time.RFC3339Nano)
	if m.Channel != nil {
		key += "/" + m.Channel.UpdatedAt.UTC().Format(time.RFC3339Nano)
	}
	return digestText(key)
}
