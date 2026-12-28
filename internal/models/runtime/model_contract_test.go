package runtime

import (
	"fmt"
	"net/http"
	"os"
	"testing"

	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/api/anthropicmessages"
	"github.com/somnifex/wekbgo/internal/models/api/openaicompletions"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestEndpointDeploymentOrigin(t *testing.T) {
	rt := New()
	require.NoError(t, rt.ApplyOverlay([]byte(`{"providers":{"lab":{"base_url":"https://lab.example.org/v1","api_key":"deployment","headers":{"X-Lab":"deployment"}}}}`), t.TempDir()))
	for _, address := range []string{"https://LAB.example.org:443/path", "https://lab.example.org:444/v1", "http://lab.example.org/v1", "https://elsewhere.example.org/v1"} {
		r, err := rt.Resolve(Ref{Provider: "lab", Model: "m", BaseURL: address})
		require.NoError(t, err)
		r.Vendor.Headers = map[string]string{"X-Fixed": "ok"}
		ep, err := r.Endpoint(types.ModelTypeKnowledgeQA, Connection{})
		require.NoError(t, err)
		require.Equal(t, "ok", ep.Headers["X-Fixed"])
		req, _ := http.NewRequest(http.MethodGet, address, nil)
		ep.Auth(req, nil)
		if address == "https://LAB.example.org:443/path" {
			require.Equal(t, "Bearer deployment", req.Header.Get("Authorization"))
			require.Equal(t, "deployment", ep.Headers["X-Lab"])
		} else {
			require.Empty(t, req.Header.Get("Authorization"))
			require.Empty(t, ep.Headers["X-Lab"])
		}
		ep, err = r.Endpoint(types.ModelTypeKnowledgeQA, Connection{Headers: map[string]string{"x-lab": "explicit"}})
		require.NoError(t, err)
		require.Equal(t, "explicit", ep.Headers["X-Lab"])
	}
}

func TestModelProtocolPaths(t *testing.T) {
	rt := New()
	for _, kind := range []types.ModelType{types.ModelTypeEmbedding, types.ModelTypeRerank, types.ModelTypeASR} {
		ref := Ref{Provider: "generic", Model: "custom", ModelType: kind}
		for _, path := range []string{"", "/v1/rerank", "bad", "//host", " /foo", "/api foo"} {
			ref.Override = &types.ModelSpecOverride{Compat: map[string]any{"path": path}}
			_, err := rt.Resolve(ref)
			if path == "" || path == "/v1/rerank" {
				require.NoError(t, err, "%s %q", kind, path)
			} else {
				require.ErrorContains(t, err, "compat.path", "%s %q", kind, path)
			}
		}
	}
}

func TestRejectedCatalogKeepsPriorModel(t *testing.T) {
	rt := New()
	require.NoError(t, rt.Reload([]byte(`{"providers":{"lab":{"models":[{"id":"existing","context_window":4096}]}}}`), ""))
	for _, bad := range []string{
		`"alternate_compat":{"unlisted":{}}`,
		`"alternate_compat":{"anthropic-messages":{"dimensions_field":"x"}}`,
		`"type":"Rerank","compat":{"path":"//host"}`,
	} {
		data := fmt.Sprintf(`{"providers":{"lab":{"models":[{"id":"existing","context_window":8192},{"id":"bad",%s}]}}}`, bad)
		_, err := rt.WithOverlay([]byte(data), "")
		require.Error(t, err)
		require.Error(t, rt.Reload([]byte(data), ""))
		old, err := rt.Resolve(Ref{Provider: "lab", Model: "existing"})
		require.NoError(t, err)
		require.Equal(t, 4096, old.Spec.ContextWindow)
	}
}

func TestMiniMaxM4Catalog(t *testing.T) {
	original := New()
	model := Ref{Model: "MiniMax-M4", Provider: "minimax", BaseURL: "https://api.minimax.cn/v1"}
	before, err := original.Resolve(model)
	require.NoError(t, err)
	raw, err := os.ReadFile("../../../config/templates/models.json")
	require.NoError(t, err)
	rt, err := original.WithOverlay(raw, t.TempDir())
	require.NoError(t, err)
	after, err := original.Resolve(model)
	require.NoError(t, err)
	require.Equal(t, before.Spec, after.Spec)
	for _, stream := range []bool{true, false} {
		for _, level := range []api.ReasoningEffort{"low", "medium", "high", "xhigh", "max", "off", ""} {
			ref := model
			r, err := rt.Resolve(ref)
			require.NoError(t, err)
			opts := &api.Options{MaxTokens: 16, ReasoningEffort: level}
			msg := []api.Message{{Role: "user", Content: "hi"}}
			oa := openaicompletions.New(openaicompletions.Config{Settings: r.OpenAICompletions, ThinkingLevels: r.ThinkingLevels, Reasoning: r.Spec.Reasoning})
			body, err := oa.BuildRequestBody(msg, opts, stream)
			require.NoError(t, err)
			require.EqualValues(t, 16, body["max_tokens"])
			if level == "" || level == "off" {
				require.NotContains(t, body, "reasoning_effort")
			} else {
				require.Equal(t, string(level), body["reasoning_effort"])
			}
			ref.BaseURL = "https://api.minimax.cn/anthropic"
			r, err = rt.Resolve(ref)
			require.NoError(t, err)
			require.Equal(t, api.APIAnthropicMessages, r.API)
			a := anthropicmessages.New(anthropicmessages.Config{Settings: r.AnthropicMessages, ThinkingLevels: r.ThinkingLevels, Reasoning: r.Spec.Reasoning})
			body, err = a.BuildRequestBody(msg, opts, stream)
			require.NoError(t, err)
			require.EqualValues(t, 16, body["max_tokens"])
			if level == "" || level == "off" {
				require.NotContains(t, body, "output_config")
			} else {
				require.Equal(t, string(level), body["output_config"].(map[string]any)["effort"])
			}
			ref.Override = &types.ModelSpecOverride{Compat: map[string]any{"supports_effort": false}}
			r, err = rt.Resolve(ref)
			require.NoError(t, err)
			require.False(t, r.AnthropicMessages.SupportsEffort)
		}
	}
}
