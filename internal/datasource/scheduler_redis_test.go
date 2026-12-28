package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

type scheduleRepo struct {
	*fakeDataSourceRepo
	unavailable atomic.Bool
}

func (r *scheduleRepo) FindByID(ctx context.Context, id string) (*types.DataSource, error) {
	if r.unavailable.Load() {
		return nil, errors.New("temporary database failure")
	}
	return r.fakeDataSourceRepo.FindByID(ctx, id)
}

func TestSchedulerRedisReplicas(t *testing.T) {
	addr := os.Getenv("WEKBGO_SCHEDULER_TEST_REDIS")
	if addr == "" {
		t.Skip("requires disposable Redis without workers")
	}
	ctx := t.Context()
	id := uuid.NewString()
	t.Setenv("WEKBGO_REDIS_NAMESPACE", id)
	repo := &scheduleRepo{fakeDataSourceRepo: newFakeDataSourceRepo()}
	client := redis.NewClient(&redis.Options{Addr: addr})
	defer client.Close()
	queue := asynq.NewClient(asynq.RedisClientOpt{Addr: addr})
	defer queue.Close()
	inspector := asynq.NewInspector(asynq.RedisClientOpt{Addr: addr})
	defer inspector.Close()
	// Separate log stores force both replicas past the running-task guard.
	logsA, logsB := newFakeSyncLogRepo(), newFakeSyncLogRepo()
	a := NewScheduler(repo, logsA, queue)
	b := NewScheduler(repo, logsB, queue)
	for _, s := range []*Scheduler{a, b} {
		s.BindRedis(client)
		require.NoError(t, s.Start(ctx))
		defer s.Stop()
	}
	require.Eventually(t, func() bool {
		counts, err := client.PubSubNumSub(ctx, scheduleChannel()).Result()
		return err == nil && counts[scheduleChannel()] == 2
	}, 5*time.Second, 20*time.Millisecond)
	active := &types.DataSource{ID: id, Status: types.DataSourceStatusActive, SyncSchedule: "0 0 0 1 1 *"}
	require.NoError(t, repo.Create(ctx, active))
	a.publish(id, "remove") // late notification after resume
	require.Eventually(t, func() bool { return a.EntryCount() == 1 && b.EntryCount() == 1 }, 5*time.Second, 20*time.Millisecond)
	repo.unavailable.Store(true)
	a.reconcile(ctx)
	b.reconcile(ctx)
	require.Equal(t, 1, a.EntryCount())
	require.Equal(t, 1, b.EntryCount())
	repo.unavailable.Store(false)
	manual := *active
	manual.SyncMode = "manual"
	require.NoError(t, repo.Update(ctx, &manual))
	a.triggerSync(id)
	b.triggerSync(id)
	require.Empty(t, logsA.logs)
	require.Empty(t, logsB.logs)
	// Simulate a missed publication and run the periodic reconciliation directly.
	a.reconcile(ctx)
	b.reconcile(ctx)
	require.Zero(t, a.EntryCount())
	require.Zero(t, b.EntryCount())
	require.NoError(t, repo.Update(ctx, active))
	require.NoError(t, a.AddOrUpdate(active))
	require.Eventually(t, func() bool { return b.EntryCount() == 1 }, 5*time.Second, 20*time.Millisecond)
	if time.Now().Second() == 59 {
		time.Sleep(time.Second)
	}
	a.triggerSync(id)
	b.triggerSync(id)
	tasks, err := inspector.ListPendingTasks(types.QueueSync)
	require.NoError(t, err)
	var matches int
	for _, task := range tasks {
		var payload types.DataSourceSyncPayload
		if task.Type == types.TypeDataSourceSync && json.Unmarshal(task.Payload, &payload) == nil && payload.DataSourceID == id {
			matches++
		}
	}
	require.Equal(t, 1, matches)
}
