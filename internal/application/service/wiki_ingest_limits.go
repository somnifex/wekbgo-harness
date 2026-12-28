package service

import (
	"context"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"os"
	"strconv"
	"strings"
	"time"
)

func WikiIngestTimeout() time.Duration {
	d, err := time.ParseDuration(strings.TrimSpace(os.Getenv("WEKBGO_WIKI_INGEST_TIMEOUT")))
	if err != nil || d < time.Second || d > 24*time.Hour {
		return time.Hour
	}
	return d
}
func WikiClaimStaleAfter() time.Duration {
	return max(90*time.Minute, WikiIngestTimeout()+30*time.Minute)
}
func wikiPositiveSetting(key string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil || v <= 0 {
		return fallback
	}
	return v
}

// Use resolved catalog limits for ordinary clients and preserve governed
// clients' dynamic limits. Cache identities contain no endpoint credentials.
type wikiChatClient = chat.Chat
type wikiChat struct {
	wikiChatClient
	key            string
	window, output int
}

func (c wikiChat) WikiModelKey() string { return c.key }
func (c wikiChat) TokenLimits() (int, int) {
	if provider, ok := c.wikiChatClient.(interface{ TokenLimits() (int, int) }); ok {
		return provider.TokenLimits()
	}
	return c.window, c.output
}
func (s *wikiIngestService) wikiModel(ctx context.Context, id string) (chat.Chat, error) {
	client, err := s.modelService.GetChatModel(ctx, id)
	if err != nil {
		return nil, err
	}
	model, err := s.modelService.GetModelByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if model == nil {
		return client, nil
	}
	cfg := chat.ConfigFromModel(model)
	bound := wikiChat{wikiChatClient: client, key: modelCacheIdentity(model)}
	if resolved, e := chat.Resolve(cfg); e == nil {
		bound.window = resolved.Spec.ContextWindow
		bound.output = resolved.Spec.MaxOutputTokens
	}
	return bound, nil
}
