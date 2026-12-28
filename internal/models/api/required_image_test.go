package api_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/api/anthropicmessages"
	"github.com/somnifex/wekbgo/internal/models/api/googlegenai"
	"github.com/somnifex/wekbgo/internal/models/api/openaicompletions"
	"github.com/somnifex/wekbgo/internal/models/api/openairesponses"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
)

func TestRequiredImageRejectsTextRetry(t *testing.T) {
	t.Setenv("SSRF_WHITELIST_EXTRA", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		b, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Contains(b, []byte("YWJj")) {
			t.Error("request omitted image", err)
		}
		http.Error(w, "unsupported image", http.StatusBadRequest)
	}))
	defer server.Close()
	ep := api.Endpoint{BaseURL: server.URL, Model: "vision"}
	clients := map[string]interface {
		Chat(context.Context, []api.Message, *api.Options) (*types.ChatResponse, error)
		ChatStream(context.Context, []api.Message, *api.Options) (<-chan types.StreamResponse, error)
	}{
		"completions": openaicompletions.New(openaicompletions.Config{Endpoint: ep, Settings: api.DefaultOpenAICompletions()}),
		"responses":   openairesponses.New(openairesponses.Config{Endpoint: ep, Settings: api.DefaultOpenAIResponses()}),
		"anthropic":   anthropicmessages.New(anthropicmessages.Config{Endpoint: ep, Settings: api.DefaultAnthropicMessages()}),
		"google":      googlegenai.New(googlegenai.Config{Endpoint: ep, Settings: api.DefaultGoogleGenerativeAI()}),
	}
	messages := []api.Message{{Role: "user", MultiContent: []api.MessageContentPart{
		{Type: "text", Text: "describe"},
		{Type: "image_url", ImageURL: &api.ImageURL{URL: "data:image/png;base64,YWJj"}},
	}}}
	opts := &api.Options{RequireImage: true}
	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			requests.Store(0)
			if _, err := client.Chat(t.Context(), messages, opts); err == nil || requests.Load() != 1 {
				t.Errorf("chat requests=%d error=%v", requests.Load(), err)
			}
			requests.Store(0)
			if _, err := client.ChatStream(t.Context(), messages, opts); err == nil || requests.Load() != 1 {
				t.Errorf("stream requests=%d error=%v", requests.Load(), err)
			}
		})
	}
}
