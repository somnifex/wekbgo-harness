package api_test

import (
	"testing"

	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/models/api/anthropicmessages"
	"github.com/somnifex/wekbgo/internal/models/api/googlegenai"
	"github.com/somnifex/wekbgo/internal/models/api/openaicompletions"
	"github.com/somnifex/wekbgo/internal/models/api/openairesponses"
	"github.com/stretchr/testify/require"
)

func TestTemperatureOnWire(t *testing.T) {
	type builder interface {
		BuildRequestBody([]api.Message, *api.Options, bool) (map[string]any, error)
	}
	completions := api.DefaultOpenAICompletions()
	responses := api.DefaultOpenAIResponses()
	claude := api.DefaultAnthropicMessages()
	clients := map[string]builder{
		"completions": openaicompletions.New(openaicompletions.Config{Settings: completions}),
		"responses":   openairesponses.New(openairesponses.Config{Settings: responses}),
		"anthropic":   anthropicmessages.New(anthropicmessages.Config{Settings: claude}),
		"google":      googlegenai.New(googlegenai.Config{Settings: api.DefaultGoogleGenerativeAI()}),
	}
	messages := []api.Message{{Role: "user", Content: "Hello"}}
	for name, client := range clients {
		t.Run(name, func(t *testing.T) {
			for _, stream := range []bool{false, true} {
				for _, opts := range []api.Options{{}, {TemperatureSet: true}, {Temperature: 0.5}} {
					opts.MaxTokens = 16
					body, err := client.BuildRequestBody(messages, &opts, stream)
					require.NoError(t, err)
					if name == "google" {
						require.NotContains(t, body, "temperature")
						body = body["generationConfig"].(map[string]any)
					}
					if opts.TemperatureSet || opts.Temperature > 0 {
						require.Equal(t, opts.Temperature, body["temperature"])
					} else {
						require.NotContains(t, body, "temperature")
					}
				}
			}
		})
	}
	completions.SupportsTemperature = false
	responses.SupportsTemperature = false
	claude.SupportsTemperature = false
	for _, client := range []builder{
		openaicompletions.New(openaicompletions.Config{Settings: completions}),
		openairesponses.New(openairesponses.Config{Settings: responses}),
		anthropicmessages.New(anthropicmessages.Config{Settings: claude}),
	} {
		body, err := client.BuildRequestBody(messages, &api.Options{TemperatureSet: true}, false)
		require.NoError(t, err)
		require.NotContains(t, body, "temperature")
	}
}
