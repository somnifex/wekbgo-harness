package router

import (
	"encoding/json"
	"testing"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestDocumentCancelBoundary(t *testing.T) {
	limits := map[string]types.DocumentTaskLimit{"d": {KnowledgeBaseID: "k", Before: 3}}
	for _, tc := range []struct {
		kb             string
		attempt        int
		refresh, match bool
	}{{"k", 2, false, true}, {"k", 0, false, false}, {"k", 3, false, false}, {"other", 1, false, false}, {"k", 2, true, false}} {
		data, err := json.Marshal(types.KnowledgePostProcessPayload{KnowledgeID: "d", KnowledgeBaseID: tc.kb, Attempt: tc.attempt, RefreshReferencesOnly: tc.refresh})
		require.NoError(t, err)
		require.Equal(t, tc.match, matchesAttemptLimit(types.TypeKnowledgePostProcess, data, limits))
		require.False(t, matchesAttemptLimit(types.TypeFAQImport, data, limits))
		summary, err := json.Marshal(types.SummaryGenerationPayload{KnowledgeID: "d", KnowledgeBaseID: tc.kb, Attempt: tc.attempt, Refresh: tc.refresh})
		require.NoError(t, err)
		require.Equal(t, tc.match, matchesAttemptLimit(types.TypeSummaryGeneration, summary, limits))
		info := &asynq.TaskInfo{Queue: "q", ID: "t", Type: types.TypeKnowledgePostProcess, Payload: data}
		ref := newQueueTask(info.Queue, info)
		require.True(t, ref.matches(info))
		info.Payload = nil
		require.False(t, ref.matches(info))
	}
}
