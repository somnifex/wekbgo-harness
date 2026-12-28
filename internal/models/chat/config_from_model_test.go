package chat

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	modelruntime "github.com/somnifex/wekbgo/internal/models/runtime"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
)

// TestConfigFromModel 验证 ConfigFromModel 能把 types.Model 完整映射到 ChatConfig，
// 避免后续新加字段时只在生产路径或测试路径其中一侧更新导致功能漏配。
func TestConfigFromModel(t *testing.T) {
	m := &types.Model{
		ID:     "model-123",
		Name:   "gpt-4o-mini",
		Source: types.ModelSourceRemote,
		Parameters: types.ModelParameters{
			BaseURL:  "https://api.example.com/v1",
			APIKey:   "sk-xxx",
			Provider: "openai",
			ExtraConfig: map[string]string{
				"deployment": "prod",
			},
			CustomHeaders: map[string]string{
				"X-Gateway-Token": "abc",
				"X-Trace-ID":      "t-1",
			},
		},
	}

	cfg := ConfigFromModel(m)
	if cfg == nil {
		t.Fatal("ConfigFromModel returned nil")
	}
	if cfg.ModelID != "model-123" || cfg.ModelName != "gpt-4o-mini" {
		t.Errorf("model identity not propagated: %+v", cfg)
	}
	if cfg.BaseURL != "https://api.example.com/v1" || cfg.APIKey != "sk-xxx" {
		t.Errorf("connection fields not propagated: %+v", cfg)
	}
	if cfg.Provider != "openai" {
		t.Errorf("provider not propagated: %q", cfg.Provider)
	}
	if cfg.ExtraConfig["deployment"] != "prod" {
		t.Errorf("ExtraConfig not propagated: %+v", cfg.ExtraConfig)
	}
	if cfg.CustomHeaders["X-Gateway-Token"] != "abc" ||
		cfg.CustomHeaders["X-Trace-ID"] != "t-1" {
		t.Errorf("CustomHeaders not propagated: %+v", cfg.CustomHeaders)
	}
}

func TestConfigFromModel_Nil(t *testing.T) {
	if got := ConfigFromModel(nil); got != nil {
		t.Fatalf("expected nil for nil model, got %+v", got)
	}
}

func TestConfigFromModelRoutesByType(t *testing.T) {
	t.Setenv("SSRF_WHITELIST_EXTRA", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	before := modelruntime.SnapshotCurrent()
	t.Cleanup(func() { modelruntime.RestoreSnapshot(before) })
	serve := func(name string) string {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("X-Lab") != "deployment" {
				t.Errorf("%s missing deployment header", name)
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":%q},"finish_reason":"stop"}]}`, name)
		}))
		t.Cleanup(server.Close)
		return server.URL
	}
	data := fmt.Sprintf(`{"providers":{"lab":{"base_urls":{"KnowledgeQA":%q,"VLLM":%q},"headers":{"X-Lab":"deployment"}}}}`,
		serve("text"), serve("vision"))
	require.NoError(t, modelruntime.Reload([]byte(data), ""))
	for _, tc := range []struct {
		kind types.ModelType
		want string
	}{{types.ModelTypeVLLM, "vision"}, {types.ModelTypeKnowledgeQA, "text"}, {"", "text"}} {
		cfg := ConfigFromModel(&types.Model{Type: tc.kind, Name: "sample", Source: types.ModelSourceRemote,
			Parameters: types.ModelParameters{Provider: "lab"}})
		client, err := NewChat(cfg)
		require.NoError(t, err)
		result, err := client.Chat(t.Context(), []Message{{Role: "user", Content: "hi"}}, &ChatOptions{})
		require.NoError(t, err)
		require.Equal(t, tc.want, result.Content, "model type %q", tc.kind)
	}
}
