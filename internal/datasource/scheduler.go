package datasource

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"github.com/robfig/cron/v3"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/runtime"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

var syncScheduleParser = cron.NewParser(
	cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor,
)

// ValidateSyncSchedule accepts the same syntax as the scheduler. An empty
// schedule disables automatic sync and remains valid for manual-only sources.
func ValidateSyncSchedule(schedule string) error {
	if schedule == "" {
		return nil
	}
	if _, err := syncScheduleParser.Parse(schedule); err != nil {
		return fmt.Errorf("invalid cron expression %q: %w", schedule, err)
	}
	return nil
}

// Scheduler manages cron-based periodic sync for data sources.
//
// robfig/cron fires at absolute wall-clock times (e.g. "0 0 * * * *" always fires
// at the top of every hour regardless of when the process started). So multiple
// instances will fire at the same moment. Dedup is handled by two layers:
//
//  1. HasRunningSync — if a previous sync is still running, skip (prevent overlap).
//  2. asynq.TaskID  — deterministic ID per (dataSourceID, minute). Redis ensures
//     only one task with a given ID is enqueued. Losers get ErrTaskIDConflict.
type Scheduler struct {
	cron         *cron.Cron
	dsRepo       interfaces.DataSourceRepository
	syncLogRepo  interfaces.SyncLogRepository
	taskEnqueuer interfaces.TaskEnqueuer

	client   *redis.Client
	cancel   context.CancelFunc
	stopped  bool
	revision map[string]uint64
	mu       sync.Mutex
	entries  map[string]cron.EntryID // dataSourceID → cron entry ID
}

// NewScheduler creates a new Scheduler.
func NewScheduler(
	dsRepo interfaces.DataSourceRepository,
	syncLogRepo interfaces.SyncLogRepository,
	taskEnqueuer interfaces.TaskEnqueuer,
) *Scheduler {
	return &Scheduler{
		cron: cron.New(cron.WithParser(syncScheduleParser), cron.WithChain(
			cron.Recover(cron.DefaultLogger),
		)),
		dsRepo:       dsRepo,
		syncLogRepo:  syncLogRepo,
		taskEnqueuer: taskEnqueuer,
		entries:      make(map[string]cron.EntryID), revision: make(map[string]uint64),
	}
}

// Start loads all active data sources from the database and registers their
// cron schedules. Then starts the cron runner in the background.
func (s *Scheduler) Start(ctx context.Context) error {
	dataSources, err := s.dsRepo.FindActive(ctx)
	if err != nil {
		return fmt.Errorf("load active data sources: %w", err)
	}

	for _, ds := range dataSources {
		if ds.SyncSchedule == "" {
			continue
		}
		if err := s.addEntry(ds); err != nil {
			logger.Warnf(ctx, "[Scheduler] failed to register cron for ds=%s schedule=%q: %v",
				ds.ID, ds.SyncSchedule, err)
		}
	}
	// Retention also runs for paused and manual-only sources. Reuse this
	// runner so StopWithin waits for cleanup along with in-flight sync jobs.
	if _, err := s.cron.AddJob("@daily", cron.NewChain(
		cron.SkipIfStillRunning(cron.DefaultLogger),
	).Then(cron.FuncJob(s.cleanupSyncLogs))); err != nil {
		return fmt.Errorf("register sync log retention: %w", err)
	}

	s.cron.Start()
	if s.client != nil {
		var subCtx context.Context
		subCtx, s.cancel = context.WithCancel(ctx)
		go s.watchChanges(subCtx)
	}
	logger.Infof(ctx, "[Scheduler] started with %d cron entries", s.EntryCount())
	return nil
}

func (s *Scheduler) cleanupSyncLogs() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.syncLogRepo.CleanupOldLogs(ctx, 30); err != nil {
		logger.Warnf(ctx, "[Scheduler] sync log retention failed: %v", err)
	}
}

// Stop gracefully stops the cron runner and waits for running jobs to finish.
func (s *Scheduler) Stop() {
	s.StopWithin(0)
}

// StopWithin is Stop with a bound. timeout <= 0 waits until in-flight jobs
// finish. A positive timeout lets shutdown continue so one long sync cannot
// hold every later cleanup hook, including child-process reaping.
func (s *Scheduler) StopWithin(timeout time.Duration) {
	if done := s.BeginStop(); done == nil || runtime.WaitFor(done, timeout) {
		return
	}
	logger.Warnf(context.Background(), "[Scheduler] in-flight sync still running after %s; continuing shutdown", timeout)
}

func (s *Scheduler) BeginStop() <-chan struct{} {
	if s == nil || s.cron == nil {
		return nil
	}
	s.mu.Lock()
	s.stopped = true
	if s.cancel != nil {
		s.cancel()
	}
	s.mu.Unlock()
	return s.cron.Stop().Done()
}

// AddOrUpdate registers (or re-registers) a cron entry for the given data source.
func (s *Scheduler) AddOrUpdate(ds *types.DataSource) error {
	if err := s.addEntry(ds); err != nil {
		return err
	}
	s.publish(ds.ID, "update")
	return nil
}
func (s *Scheduler) Remove(id string) {
	_ = s.addEntry(&types.DataSource{ID: id})
	s.publish(id, "remove")
}

func (s *Scheduler) addEntry(ds *types.DataSource) error {
	if ds == nil || ds.ID == "" {
		return ErrDataSourceInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.revision[ds.ID]++
	return s.replaceLocked(ds)
}
func scheduled(ds *types.DataSource) bool {
	return ds != nil && ds.Status == types.DataSourceStatusActive && ds.SyncSchedule != "" && ds.SyncMode != "manual"
}
func (s *Scheduler) replaceLocked(ds *types.DataSource) error {
	if s.stopped {
		return nil
	}
	if scheduled(ds) {
		if err := ValidateSyncSchedule(ds.SyncSchedule); err != nil {
			return err
		}
	}
	if id, ok := s.entries[ds.ID]; ok {
		s.cron.Remove(id)
		delete(s.entries, ds.ID)
	}
	if !scheduled(ds) {
		return nil
	}
	return s.addEntryLocked(ds)
}

func (s *Scheduler) addEntryLocked(ds *types.DataSource) error {
	dsID := ds.ID

	entryID, err := s.cron.AddFunc(ds.SyncSchedule, func() {
		s.triggerSync(dsID)
	})
	if err != nil {
		return fmt.Errorf("invalid cron expression %q: %w", ds.SyncSchedule, err)
	}

	s.entries[dsID] = entryID
	return nil
}

// triggerSync is called by the cron runner on each tick.
//
// Layer 1 — DB: if a previous sync is still running, skip. This prevents
// overlap when a sync takes longer than the cron interval.
//
// Layer 2 — Redis: deterministic asynq.TaskID = "dssync:<dsID>:<minute>".
// Since robfig/cron fires at absolute wall-clock times, all instances trigger
// at the same minute. The first Enqueue wins; others get ErrTaskIDConflict.
func (s *Scheduler) triggerSync(dataSourceID string) {
	ctx := context.Background()

	ds, err := s.dsRepo.FindByID(ctx, dataSourceID)
	if err != nil || !scheduled(ds) {
		logger.Infof(ctx, "[Scheduler] skipping sync for ds=%s (not active or not found)", dataSourceID)
		return
	}

	// Layer 1: prevent overlap with a still-running sync
	if running, err := s.syncLogRepo.HasRunningSync(ctx, dataSourceID); err != nil || running {
		logger.Infof(ctx, "[Scheduler] skipping sync for ds=%s (previous sync still running)", dataSourceID)
		return
	}

	syncLog := &types.SyncLog{
		DataSourceID: dataSourceID,

		Status:    types.SyncLogStatusRunning,
		StartedAt: time.Now().UTC(),
	}
	if err := s.syncLogRepo.Create(ctx, syncLog); err != nil {
		logger.Errorf(ctx, "[Scheduler] failed to create sync log for ds=%s: %v", dataSourceID, err)
		return
	}

	payload := &types.DataSourceSyncPayload{
		DataSourceID: dataSourceID,

		SyncLogID: syncLog.ID,
		ForceFull: false,
		Trigger:   "schedule",
	}
	langfuse.InjectTracing(ctx, payload)
	payloadJSON, _ := json.Marshal(payload)
	task := asynq.NewTask(types.TypeDataSourceSync, payloadJSON)

	// Layer 2: deterministic TaskID — all instances in the same minute produce the same ID
	taskID := fmt.Sprintf("dssync:%s:%s", dataSourceID, time.Now().UTC().Truncate(time.Minute).Format("200601021504"))

	_, err = s.taskEnqueuer.Enqueue(task,
		asynq.Queue(types.QueueSync),
		asynq.MaxRetry(5),
		asynq.Timeout(2*time.Hour),
		asynq.TaskID(taskID),
	)
	if err != nil {
		if err == asynq.ErrTaskIDConflict {
			logger.Infof(ctx, "[Scheduler] sync already enqueued by another instance for ds=%s", dataSourceID)
			syncLog.Status = types.SyncLogStatusCanceled
			now := time.Now().UTC()
			syncLog.FinishedAt = &now
			syncLog.ErrorMessage = "deduplicated: another instance enqueued first"
			_, _ = s.syncLogRepo.FinishUnqueuedSync(ctx, syncLog, ds)
			return
		}
		logger.Errorf(ctx, "[Scheduler] failed to enqueue sync task for ds=%s: %v", dataSourceID, err)
		syncLog.Status = types.SyncLogStatusFailed
		now := time.Now().UTC()
		syncLog.FinishedAt = &now
		syncLog.ErrorMessage = fmt.Sprintf("enqueue failed: %v", err)
		_, _ = s.syncLogRepo.FinishUnqueuedSync(ctx, syncLog, ds)
		return
	}

	logger.Infof(ctx, "[Scheduler] sync task enqueued for ds=%s syncLog=%s", dataSourceID, syncLog.ID)
}

// EntryCount returns the number of active cron entries (for testing/monitoring).
func (s *Scheduler) EntryCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.entries)
}
