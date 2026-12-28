package router

import (
	"context"
	"errors"
	"github.com/hibiken/asynq"
	"github.com/stretchr/testify/require"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeTaskPool struct {
	err              error
	stops, shutdowns atomic.Int32
	barrier          *sync.WaitGroup
}

func (p *fakeTaskPool) Start(asynq.Handler) error { return p.err }
func (p *fakeTaskPool) Stop()                     { p.stops.Add(1) }
func (p *fakeTaskPool) Shutdown() {
	p.shutdowns.Add(1)
	if p.barrier != nil {
		p.barrier.Done()
		p.barrier.Wait()
	}
}
func TestAsynqStartupRollback(t *testing.T) {
	a, b, c := &fakeTaskPool{}, &fakeTaskPool{}, &fakeTaskPool{err: errors.New("pool unavailable")}
	lifecycle := &WorkerLifecycle{}
	require.ErrorIs(t, startTaskPools(lifecycle, asynq.NewServeMux(), a, b, c), c.err)
	require.NoError(t, lifecycle.WaitWithin(context.Background()))
	for _, p := range []*fakeTaskPool{a, b} {
		require.EqualValues(t, 1, p.stops.Load())
		require.EqualValues(t, 1, p.shutdowns.Load())
	}
	require.Zero(t, c.shutdowns.Load())
}
func TestAsynqShutdownConcurrent(t *testing.T) {
	var barrier sync.WaitGroup
	barrier.Add(6)
	pools := make([]taskPool, 6)
	for i := range pools {
		pools[i] = &fakeTaskPool{barrier: &barrier}
	}
	lifecycle := &WorkerLifecycle{}
	require.NoError(t, startTaskPools(lifecycle, asynq.NewServeMux(), pools...))
	lifecycle.Stop()
	for _, p := range pools {
		require.EqualValues(t, 1, p.(*fakeTaskPool).stops.Load())
		require.Zero(t, p.(*fakeTaskPool).shutdowns.Load())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	require.NoError(t, lifecycle.WaitWithin(ctx))
}
func TestSyncTaskShutdown(t *testing.T) {
	exec := NewSyncTaskExecutor()
	started, release := make(chan struct{}), make(chan struct{})
	exec.RegisterHandler("hold", func(context.Context, *asynq.Task) error { close(started); <-release; return nil })
	exec.RegisterHandler("delay", func(context.Context, *asynq.Task) error { t.Error("delayed task ran"); return nil })
	_, err := exec.Enqueue(asynq.NewTask("hold", nil), asynq.TaskID("hold"))
	require.NoError(t, err)
	<-started
	_, err = exec.Enqueue(asynq.NewTask("delay", nil), asynq.TaskID("later"), asynq.ProcessIn(time.Minute))
	require.NoError(t, err)
	var concurrent sync.WaitGroup
	for i := 0; i < 30; i++ {
		concurrent.Go(func() { _, _ = exec.Enqueue(asynq.NewTask("delay", nil), asynq.ProcessIn(time.Minute)) })
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.ErrorIs(t, exec.StopWithin(ctx), context.Canceled)
	concurrent.Wait()
	_, err = exec.Enqueue(asynq.NewTask("delay", nil))
	require.Error(t, err)
	close(release)
	ctx, stop := context.WithTimeout(context.Background(), time.Second)
	defer stop()
	require.NoError(t, exec.StopWithin(ctx))
	require.Empty(t, exec.pendingIDs)
}
