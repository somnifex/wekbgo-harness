package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

type summaryKnowledgeBaseReader interface {
	GetKnowledgeBaseByID(ctx context.Context, id string) (*types.KnowledgeBase, error)
}

// ErrSummaryRefreshStale means the source chunks or metadata changed while a
// summary refresh was running. The caller should discard the result and leave
// the current summary_status untouched so a newer refresh can finish.
var ErrSummaryRefreshStale = errors.New("summary refresh superseded")

// summarySourceChanged reports whether chunk bodies or document metadata changed
// after a summary job captured its inputs. Database lookup failures are
// returned separately so callers do not treat transient read errors as stale
// work that can be silently discarded.
func summarySourceChanged(
	ctx context.Context,
	repo interfaces.KnowledgeRepository,
	chunkRepo interfaces.ChunkRepository,

	knowledgeID string,
	metadataVersion string,
	sourceChunks []*types.Chunk,
) (bool, error) {
	latestKnowledge, err := repo.GetKnowledgeByID(ctx, knowledgeID)
	if err != nil {
		return false, err
	}
	if string(latestKnowledge.CustomMetadata) != metadataVersion {
		return true, nil
	}
	for _, sourceChunk := range sourceChunks {
		latestChunk, getErr := chunkRepo.GetChunkByID(ctx, sourceChunk.ID)
		if errors.Is(getErr, repository.ErrChunkNotFound) {
			// A reparse can replace the source chunks while the model is running.
			return true, nil
		}
		if getErr != nil {
			return false, getErr
		}
		if latestChunk.ContentRevision != sourceChunk.ContentRevision ||
			latestChunk.IsEnabled != sourceChunk.IsEnabled {
			return true, nil
		}
	}
	return false, nil
}

// enqueueSummaryRefresh marks an existing summary as queued and enqueues an
// independent refresh task. The pending status is written before Enqueue
// because the Lite executor may run the task synchronously inside Enqueue.
func enqueueSummaryRefresh(
	ctx context.Context,
	repo interfaces.KnowledgeRepository,
	taskEnqueuer interfaces.TaskEnqueuer,
	kbReader summaryKnowledgeBaseReader,
	tracker SpanTracker,
	knowledge *types.Knowledge,
) error {
	if knowledge == nil || knowledge.SummaryStatus == "" || knowledge.SummaryStatus == types.SummaryStatusNone {
		return nil
	}
	markFailed := func() {
		if repo != nil {
			_ = repo.UpdateKnowledgeColumn(ctx, knowledge.ID, "summary_status", types.SummaryStatusFailed)
		}
	}
	if repo == nil || taskEnqueuer == nil || kbReader == nil {
		markFailed()
		return fmt.Errorf("summary refresh dependencies are unavailable")
	}
	kb, err := kbReader.GetKnowledgeBaseByID(ctx, knowledge.KnowledgeBaseID)
	if err != nil {
		markFailed()
		return err
	}
	if kb.SummaryModelID == "" {
		markFailed()
		return fmt.Errorf("summary model is not configured")
	}
	if tracker == nil {
		tracker = noopSpanTracker{}
	}
	language := types.LanguageFromContextOrDefault(ctx)
	payload := types.SummaryGenerationPayload{

		KnowledgeBaseID: knowledge.KnowledgeBaseID,
		KnowledgeID:     knowledge.ID,
		Language:        language,
		Attempt:         tracker.LatestAttempt(ctx, knowledge.ID),
		Refresh:         true,
	}
	langfuse.InjectTracing(ctx, &payload)
	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		markFailed()
		return err
	}
	task := asynq.NewTask(types.TypeSummaryGeneration, payloadBytes,
		asynq.Queue(types.QueueSummary), asynq.MaxRetry(3), asynq.Timeout(30*time.Minute))
	_ = repo.UpdateKnowledgeColumn(ctx, knowledge.ID, "summary_status", types.SummaryStatusPending)
	if _, err = taskEnqueuer.Enqueue(task); err != nil {
		markFailed()
		return err
	}
	return nil
}

// RequestKnowledgeSummaryRefresh enqueues an async summary refresh for
// documents that already have summary enrichment enabled.
func (s *knowledgeService) RequestKnowledgeSummaryRefresh(
	ctx context.Context, knowledgeID string,
) error {

	knowledge, err := s.repo.GetKnowledgeByID(ctx, knowledgeID)
	if err != nil {
		return err
	}
	return enqueueSummaryRefresh(ctx, s.repo, s.task, s.kbService, s.tracker(), knowledge)
}
