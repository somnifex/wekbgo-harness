package router

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/hibiken/asynq"
)

// WorkerLifecycle is populated only during container construction. Stop closes
// intake before HTTP drain. WaitWithin gives all running workers one deadline.
type WorkerLifecycle struct {
	stopOnce, waitOnce sync.Once
	stops              []func()
	waits              []func()
	done               chan struct{}
}

func (l *WorkerLifecycle) Register(stop, wait func()) {
	if stop != nil {
		l.stops = append(l.stops, stop)
	}
	if wait != nil {
		l.waits = append(l.waits, wait)
	}
}

func (l *WorkerLifecycle) RegisterScheduler(stop func() <-chan struct{}) {
	var done <-chan struct{}
	l.Register(func() { done = stop() }, func() {
		if done != nil {
			<-done
		}
	})
}

func (l *WorkerLifecycle) Stop() {
	l.stopOnce.Do(func() {
		for i := len(l.stops) - 1; i >= 0; i-- {
			l.stops[i]()
		}
	})
}

func (l *WorkerLifecycle) WaitWithin(ctx context.Context) error {
	l.Stop()
	l.waitOnce.Do(func() {
		l.done = make(chan struct{})
		var wg sync.WaitGroup
		for _, wait := range l.waits {
			wg.Go(wait)
		}
		go func() { wg.Wait(); close(l.done) }()
	})
	select {
	case <-l.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type taskPool interface {
	Start(asynq.Handler) error
	Stop()
	Shutdown()
}

// Each pool owns its Redis connections. Only a successfully started pool
// accepts Shutdown. Roll back earlier pools on a partial startup failure.
func startTaskPools(lifecycle *WorkerLifecycle, mux asynq.Handler, pools ...taskPool) error {
	var started []taskPool
	for i, pool := range pools {
		if err := pool.Start(mux); err != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = lifecycle.WaitWithin(ctx)
			return fmt.Errorf("start asynq pool %d: %w", i+1, err)
		}
		started = append(started, pool)
		if len(started) == 1 {
			lifecycle.Register(func() {
				var stops sync.WaitGroup
				for _, srv := range started {
					stops.Go(srv.Stop)
				}
				stops.Wait()
			}, nil)
		}
		lifecycle.Register(nil, pool.Shutdown)
	}
	return nil
}
