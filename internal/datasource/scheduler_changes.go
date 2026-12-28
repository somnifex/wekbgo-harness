package datasource

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"os"
	"strings"
	"time"
)

func (s *Scheduler) BindRedis(client *redis.Client) { s.client = client }
func scheduleChannel() string {
	const base = "wekbgo:datasource:changed"
	if ns := strings.TrimSpace(os.Getenv("WEKBGO_REDIS_NAMESPACE")); ns != "" {
		return base + ":" + ns
	}
	return base
}

type scheduleChange struct {
	ID     string `json:"id"`
	Action string `json:"action"`
}

func (s *Scheduler) publish(id, action string) {
	if s.client == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	msg, _ := json.Marshal(scheduleChange{ID: id, Action: action})
	if err := s.client.Publish(ctx, scheduleChannel(), msg).Err(); err != nil {
		logger.Warnf(ctx, "[Scheduler] change notification failed: %v", err)
	}
}

// A message only invalidates a local schedule. The committed row is authoritative,
// including for a late removal message that follows a resume operation.
func (s *Scheduler) refresh(ctx context.Context, id string) {
	s.mu.Lock()
	s.revision[id]++
	seq := s.revision[id]
	s.mu.Unlock()
	ds, err := s.dsRepo.FindByID(ctx, id)
	if errors.Is(err, ErrDataSourceNotFound) {
		ds = &types.DataSource{ID: id}
	} else if err != nil || ds == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if ctx.Err() != nil || s.revision[id] != seq {
		return
	}
	if err := s.replaceLocked(ds); err != nil {
		logger.Warnf(ctx, "[Scheduler] invalid schedule for %s: %v", id, err)
	}
}
func (s *Scheduler) reconcile(ctx context.Context) {
	active, err := s.dsRepo.FindActive(ctx)
	if err != nil {
		return
	}
	ids := map[string]bool{}
	for _, ds := range active {
		ids[ds.ID] = true
	}
	s.mu.Lock()
	for id := range s.entries {
		ids[id] = true
	}
	s.mu.Unlock()
	for id := range ids {
		if ctx.Err() != nil {
			return
		}
		s.refresh(ctx, id)
	}
}
func (s *Scheduler) watchChanges(ctx context.Context) {
	sub := s.client.Subscribe(ctx, scheduleChannel())
	defer sub.Close()
	changes := sub.ChannelWithSubscriptions()
	ticker := time.NewTicker(5 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.reconcile(ctx)
		case raw, ok := <-changes:
			if !ok {
				return
			}
			switch msg := raw.(type) {
			case *redis.Subscription:
				s.reconcile(ctx)
			case *redis.Message:
				var event scheduleChange
				if json.Unmarshal([]byte(msg.Payload), &event) == nil && event.ID != "" && (event.Action == "update" || event.Action == "remove") {
					s.refresh(ctx, event.ID)
				}
			}
		}
	}
}
