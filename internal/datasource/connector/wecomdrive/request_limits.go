package wecomdrive

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/somnifex/wekbgo/internal/datasource"
)

// Authentication, browsing, exports and polling share a bot's request window.
var driveWindow = requestWindow{interval: 1500 * time.Millisecond, cooldown: 30 * time.Second}

type requestWindow struct {
	mu                 sync.Mutex
	due                map[string]time.Time
	interval, cooldown time.Duration
}

func wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return ctx.Err()
	}
}

func (w *requestWindow) acquire(ctx context.Context, id string) error {
	for ctx.Err() == nil {
		w.mu.Lock()
		if w.due == nil {
			w.due = make(map[string]time.Time)
		}
		now := time.Now()
		delay := w.due[id].Sub(now)
		if delay <= 0 {
			for k, t := range w.due {
				if !t.After(now) {
					delete(w.due, k)
				}
			}
			w.due[id] = now.Add(w.interval)
		}
		w.mu.Unlock()
		if delay <= 0 {
			return ctx.Err()
		}
		if err := wait(ctx, delay); err != nil {
			return err
		}
	}
	return ctx.Err()
}

func (w *requestWindow) do(ctx context.Context, id string, request func() error) error {
	for retry := 0; ; retry++ {
		if err := w.acquire(ctx, id); err != nil {
			return err
		}
		err := request()
		if !errors.Is(err, datasource.ErrRateLimited) {
			return err
		}
		w.mu.Lock()
		w.due[id] = time.Now().Add(w.cooldown)
		w.mu.Unlock()
		if retry >= 2 {
			return err
		}
	}
}
