package vlm

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// TestRemoteAPIVLMDefaultTemperatureIsExactLiteral is the regression test for
// the float32 default: float64(float32(0.1)) serialises as
// 0.10000000149011612, which providers that validate the decimal places of
// temperature (e.g. Zhipu GLM, error 1210) reject. The default must reach the
// wire as exactly 0.1.
func TestRemoteAPIVLMDefaultTemperatureIsExactLiteral(t *testing.T) {
	withVLMSSRFWhitelist(t, "127.0.0.1")

	var lastRequest map[string]interface{}
	server := newVLMChatTestServer(t, &lastRequest)
	defer server.Close()

	for _, tc := range []struct {
		value string
		want  float64
	}{{"", 0.1}, {"0", 0}, {"0.5", 0.5}, {"invalid", 0.1}, {"-1", 0.1}, {"NaN", 0.1}} {
		cfg := &Config{BaseURL: server.URL, ModelName: "glm-4.6v-flash", APIKey: "sk-test"}
		if tc.value != "" {
			cfg.Extra = map[string]any{"temperature": tc.value}
		}
		v, err := NewRemoteAPIVLM(cfg)
		require.NoError(t, err)
		lastRequest = nil
		_, err = v.Predict(t.Context(), [][]byte{testPNG}, "extract the text")
		require.NoError(t, err)
		require.Equal(t, tc.want, lastRequest["temperature"], "configured %q", tc.value)
	}
}
