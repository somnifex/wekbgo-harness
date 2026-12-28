package router

import (
	"context"
	"fmt"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestQueueProbeAndSnapshot(t *testing.T) {
	a := &asynqTaskInspector{}
	first := make([]*asynq.TaskInfo, listPageSize)
	for i := range first {
		first[i] = &asynq.TaskInfo{ID: fmt.Sprint(i)}
	}
	page := 0
	list := func(string, ...asynq.ListOption) ([]*asynq.TaskInfo, error) {
		page++
		if page == 1 {
			return first, nil
		}
		if page == 2 {
			return nil, context.DeadlineExceeded
		}
		if page == 3 {
			return first, nil
		}
		return []*asynq.TaskInfo{first[listPageSize-1], {ID: "tail"}}, nil
	}
	found, err := a.queueStateHasMatch(t.Context(), "queue", "pending", list, func(string, []byte) bool { return false })
	require.False(t, found)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	got := a.snapshotQueueStateMatches(t.Context(), "queue", cancellableTaskState{list: list}, func(string, []byte) bool { return true })
	require.Len(t, got, listPageSize+1)
	require.Equal(t, "tail", got[listPageSize].ID)
}

func TestQueueAttemptCleanup(t *testing.T) {
	server := miniredis.RunT(t)
	r := redis.NewClient(&redis.Options{Addr: server.Addr(), MaxRetries: -1})
	t.Cleanup(func() { r.Close() })
	client := asynq.NewClientFromRedisClient(r)
	a := &asynqTaskInspector{inspector: NewAsynqInspector(r), redis: r}
	queue := queuesScanned[0]
	put := func(id, kb string, attempt int) *asynq.TaskInfo {
		payload := fmt.Sprintf(`{"knowledge_id":"doc","knowledge_base_id":%q,"attempt":%d}`, kb, attempt)
		info, err := client.Enqueue(asynq.NewTask(types.TypeDocumentProcess, []byte(payload)), asynq.TaskID(id), asynq.Queue(queue))
		require.NoError(t, err)
		return info
	}
	for i := range listPageSize + 3 {
		put(fmt.Sprint(i), "kb", 1)
	}
	put("history", "kb", 1)
	require.NoError(t, a.inspector.ArchiveTask(queue, "history"))
	put("legacy", "kb", 0)
	put("other", "elsewhere", 1)
	put("second", "kb", 2)
	old := newQueueTask(queue, put("same", "kb", 1))
	require.NoError(t, a.inspector.DeleteTask(queue, "same"))
	newer := put("same", "kb", 3)
	require.False(t, old.matches(newer))
	require.Zero(t, a.deleteCancelledTransitions(t.Context(), []queueTask{old}))
	for before, expected := range []int{listPageSize + 3, 1, 0} {
		deleted, active, err := a.CancelTasksBeforeAttempts(t.Context(), map[string]types.DocumentTaskLimit{
			"doc": {KnowledgeBaseID: "kb", Before: min(3, before+2)},
		})
		require.NoError(t, err)
		require.Zero(t, active)
		require.Equal(t, expected, deleted)
	}
	for _, id := range []string{"history", "legacy", "other", "same"} {
		_, err := a.inspector.GetTaskInfo(queue, id)
		require.NoError(t, err)
	}
	server.SetError("ERR unavailable")
	for _, probe := range []func(context.Context, string) (bool, error){a.HasQueuedTasksForKnowledge, a.HasQueuedDeleteTasksForKnowledge} {
		ok, err := probe(t.Context(), "doc")
		require.False(t, ok)
		require.Error(t, err)
	}
}
