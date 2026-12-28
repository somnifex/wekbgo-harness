package service

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/models/api"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestModelStructuredOutput(t *testing.T) {
	const escaped = `{"summary":"他说\"潮汐\"，路径 C:\\资料"}`
	require.Equal(t, escaped, repairObjectQuotes(escaped))
	quoted, err := parseDocumentSummaryOutput(`{"summary":"他说"潮汐"，随后离开。"}`)
	require.NoError(t, err)
	require.Equal(t, `他说"潮汐"，随后离开。`, quoted.Summary)
	for _, bad := range []string{`{"summary":"truncated`, `["x""y"]`, `{"x":"abc" "y":"def"}`} {
		require.Equal(t, bad, repairObjectQuotes(bad))
	}
	result, err := parseDocumentSummaryOutput(`{"summary":"a "quote" here"}`)
	require.NoError(t, err)
	require.Equal(t, `a "quote" here`, result.Summary)
	for _, reason := range []string{"incomplete", "network_error", "sensitive", "content_filter"} {
		_, err = validateSummaryOutput(&types.ChatResponse{Content: "fragment", FinishReason: reason})
		require.Error(t, err)
	}
	require.True(t, responseFormatUnsupported(&api.HTTPError{StatusCode: 400, Body: "response_format not supported"}))
	require.False(t, responseFormatUnsupported(&api.HTTPError{StatusCode: 400, Body: "schema invalid"}))
	require.False(t, responseFormatUnsupported(errors.New("unsupported response_format")))
	require.False(t, transientFailure(context.Background(), api.ErrBudget))
	require.False(t, transientFailure(context.Background(), &api.HTTPError{StatusCode: 401}))
	require.True(t, transientFailure(context.Background(), &api.HTTPError{StatusCode: 429}))
}
