package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// KnowledgePostProcessService acts as an orchestrator for all post-processing tasks
// after a document has been parsed and split into chunks (including multimodal OCR/Caption).
type KnowledgePostProcessService struct {
	db            *gorm.DB
	knowledgeRepo interfaces.KnowledgeRepository
	kbService     interfaces.KnowledgeBaseService
	chunkService  interfaces.ChunkService
	chunkRepo     interfaces.ChunkRepository
	taskEnqueuer  interfaces.TaskEnqueuer
	pendingRepo   interfaces.TaskPendingOpsRepository
	redisClient   *redis.Client
	spanTracker   SpanTracker
}

func NewKnowledgePostProcessService(
	db *gorm.DB,
	knowledgeRepo interfaces.KnowledgeRepository,
	kbService interfaces.KnowledgeBaseService,
	chunkService interfaces.ChunkService,
	chunkRepo interfaces.ChunkRepository,
	taskEnqueuer interfaces.TaskEnqueuer,
	pendingRepo interfaces.TaskPendingOpsRepository,
	redisClient *redis.Client,
	spanTracker SpanTracker,
) interfaces.TaskHandler {
	return &KnowledgePostProcessService{
		db:            db,
		knowledgeRepo: knowledgeRepo,
		kbService:     kbService,
		chunkService:  chunkService,
		chunkRepo:     chunkRepo,
		taskEnqueuer:  taskEnqueuer,
		pendingRepo:   pendingRepo,
		redisClient:   redisClient,
		spanTracker:   spanTracker,
	}
}

func (s *KnowledgePostProcessService) tracker() SpanTracker {
	if s.spanTracker == nil {
		return noopSpanTracker{}
	}
	return s.spanTracker
}

// A delivery may seed the counter only once. Keep the summary state and the
// Wiki operation in that same transaction, including the zero-work path.
func (s *KnowledgePostProcessService) startEnrichment(ctx context.Context, p types.KnowledgePostProcessPayload, count int, wiki, summary bool, work ...types.TaskPendingOp) (bool, error) {
	var pending *types.TaskPendingOp
	if wiki {
		var err error
		pending, err = newWikiIngestPendingOp(withAttempt(ctx, p.Attempt), p.KnowledgeBaseID, p.KnowledgeID)
		if err != nil {
			return false, err
		}
		pending.EnqueuedAt = time.Now().UTC()
	}
	if s.db == nil {
		if count == 0 {
			return s.knowledgeRepo.CompleteProcessingWithoutSubtasks(ctx, p.KnowledgeID)
		}
		if pending != nil {
			seeder, ok := s.pendingRepo.(interfaces.TaskPendingOpsFinalizingSeeder)
			if !ok {
				return false, errors.New("wiki post-process requires atomic finalizing handoff")
			}
			return seeder.SeedKnowledgeFinalizingWithPendingOp(ctx, p.KnowledgeID, count, pending)
		}
		return s.knowledgeRepo.SetFinalizing(ctx, p.KnowledgeID, count)
	}
	var changed bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Select("id").Where("id=?", p.KnowledgeBaseID).Take(&kb).Error; err != nil {
			return err
		}
		var doc types.Knowledge
		lock := clause.Locking{Strength: "UPDATE"}
		if err := currentAttemptQuery(tx, p.KnowledgeID, p.KnowledgeBaseID, p.Attempt).Clauses(lock).Where("parse_status=?", types.ParseStatusProcessing).Take(&doc).Error; err != nil {
			return err
		}
		if p.PendingOpID != 0 {
			var row types.TaskPendingOp
			if err := tx.Clauses(lock).Where("id=? AND claim_epoch=? AND scope=? AND scope_id=? AND task_type=? AND op='running'", p.PendingOpID, p.ClaimEpoch, documentScope, doc.ID, types.TypeKnowledgePostProcess).Take(&row).Error; err != nil {
				return err
			}
			var stored types.KnowledgePostProcessPayload
			if err := json.Unmarshal(row.Payload, &stored); err != nil {
				return err
			}
			if stored.Attempt != p.Attempt || stored.RefreshReferencesOnly != p.RefreshReferencesOnly {
				return nil
			}
		}
		updates := map[string]any{"parse_status": types.ParseStatusFinalizing, "pending_subtasks_count": count, "error_message": ""}
		if count == 0 {
			updates["parse_status"] = types.ParseStatusCompleted
			updates["processed_at"] = time.Now().UTC()
		}
		if !p.RefreshReferencesOnly {
			updates["summary_status"] = types.SummaryStatusNone
			if summary {
				updates["summary_status"] = types.SummaryStatusPending
			}
		}
		res := currentAttemptQuery(tx, doc.ID, kb.ID, p.Attempt).Where("parse_status=?", types.ParseStatusProcessing).Updates(updates)
		if res.Error != nil || res.RowsAffected == 0 {
			return res.Error
		}
		if len(work) > 0 {
			if err := tx.CreateInBatches(&work, 100).Error; err != nil {
				return err
			}
		}
		changed = true
		if pending != nil {
			return tx.Create(pending).Error
		}
		return nil
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return changed && err == nil, err
}

// finishRunningMultimodalStage closes the multimodal stage only when image
// work really ran and is still open. The canonical stage also exists when
// multimodal processing is disabled, but that row is already "skipped" and
// must not be rewritten to "done" with the postprocess queueing delay as its
// duration.
func (s *KnowledgePostProcessService) finishRunningMultimodalStage(
	ctx context.Context,
	knowledgeID string,
	attempt int,
) {
	mm := s.tracker().LookupStage(ctx, knowledgeID, attempt, types.StageMultimodal)
	if mm == nil ||
		mm.Kind != types.SpanKindStage ||
		mm.Status != types.SpanStatusRunning {
		return
	}
	s.tracker().EndSpan(ctx, mm, nil)
}

// Handle implements asynq handler for TypeKnowledgePostProcess.
func (s *KnowledgePostProcessService) Handle(ctx context.Context, task *asynq.Task) (retErr error) {
	var payload types.KnowledgePostProcessPayload
	if err := json.Unmarshal(task.Payload(), &payload); err != nil {
		return fmt.Errorf("unmarshal knowledge post process payload: %w", err)
	}
	if payload.PendingOpID != 0 {
		claim := payload.DocumentClaim
		finish, err := beginDocumentTask(ctx, s.db, claim, types.TypeKnowledgePostProcess, payload.KnowledgeID, payload.KnowledgeBaseID, payload.Attempt, &payload)
		if err != nil || finish == nil {
			return err
		}
		payload.DocumentClaim = claim
		defer finish(&retErr)
	}

	logger.Infof(ctx, "[KnowledgePostProcess] Orchestrating post processing for knowledge: %s", payload.KnowledgeID)

	if payload.Language != "" {
		ctx = context.WithValue(ctx, types.LanguageContextKey, payload.Language)
	}

	knowledge, err := s.knowledgeRepo.GetKnowledgeByIDOnly(ctx, payload.KnowledgeID)
	if documentMissing(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("get knowledge %s: %w", payload.KnowledgeID, err)
	}
	if knowledge == nil {
		logger.Warnf(ctx, "[KnowledgePostProcess] Knowledge %s not found, aborting.", payload.KnowledgeID)
		return nil
	}

	if err := validateProcessingKnowledge(knowledge,

		payload.KnowledgeBaseID,
		payload.KnowledgeID); err != nil {
		return err
	}
	kb, err := s.kbService.GetKnowledgeBaseByIDOnly(ctx, payload.KnowledgeBaseID)
	if documentMissing(err) || err == nil && kb == nil {
		return nil
	}
	if err != nil || kb == nil {
		return fmt.Errorf("get knowledge base %s: %w", payload.KnowledgeBaseID, err)
	}

	if kb.ID != payload.KnowledgeBaseID {
		return fmt.Errorf("postprocess task KB owner changed: %w", asynq.SkipRetry)
	}
	ctx, err = access.WithKBTaskWrite(ctx, kb)
	if err != nil {
		return fmt.Errorf("invalid postprocess scope: %v: %w", err, asynq.SkipRetry)
	}
	attempt := payload.Attempt
	if ok, err := currentDocument(ctx, s.db, knowledge, attempt); err != nil || !ok {
		return err
	}
	if s.db == nil && (attemptSuperseded(ctx, s.tracker(), payload.KnowledgeID, attempt) || attempt == 0 && s.tracker().LatestAttempt(ctx, payload.KnowledgeID) > 0) {
		// A reparse started after this run. Entering finalizing here would
		// seed the counter for subtasks that all drop themselves as
		// superseded, and the new run's own post-process would then find
		// the row already finalizing and skip its fan-out.
		logger.Infof(ctx, "[KnowledgePostProcess] Attempt %d of %s superseded, skipping.",
			attempt, payload.KnowledgeID)
		return nil
	}

	// Close the multimodal stage span (parent enqueued it as "running"
	// and we never see the per-image fan-in here other than by reaching
	// post-process). If the parent skipped multimodal entirely, the
	// stage row will already be in "skipped" state and must remain so.
	// Per-image success/failure counts are NOT
	// aggregated here — the frontend already walks the children when
	// rendering the multimodal stage detail and counts them itself,
	// avoiding an extra query path.
	if knowledge.ParseStatus == types.ParseStatusCancelled || knowledge.ParseStatus == types.ParseStatusDeleting || knowledge.ParseStatus == types.ParseStatusFailed {
		return nil
	}
	eff, err := resolveStoredProcessConfig(kb, knowledge)
	if err != nil {
		return err
	}
	s.finishRunningMultimodalStage(ctx, payload.KnowledgeID, attempt)
	postSpan := s.tracker().BeginStage(ctx, payload.KnowledgeID, attempt, types.StagePostProcess, nil)

	// Include OCR and captions explicitly. Text-only queries leave graph extraction
	// with just image placeholders for scanned PDFs.
	chunks, err := s.chunkRepo.ListChunksByKnowledgeIDAndTypes(ctx, payload.KnowledgeID,
		[]types.ChunkType{types.ChunkTypeText, types.ChunkTypeImageOCR, types.ChunkTypeImageCaption})
	if err != nil {
		return fmt.Errorf("list chunks for knowledge %s: %w", payload.KnowledgeID, err)
	}

	for _, chunk := range chunks {
		if chunk == nil || chunk.KnowledgeID != payload.KnowledgeID ||
			chunk.KnowledgeBaseID != payload.KnowledgeBaseID {
			return fmt.Errorf("postprocess chunk binding changed: %w", asynq.SkipRetry)
		}
	}

	// Gather all text-like chunks (including newly added OCR and Caption from multimodal tasks)
	var textChunks []*types.Chunk
	for _, c := range chunks {
		if c.ChunkType == types.ChunkTypeText || c.ChunkType == types.ChunkTypeImageOCR || c.ChunkType == types.ChunkTypeImageCaption {
			textChunks = append(textChunks, c)
		}
	}

	graphChunks := selectGraphChunks(textChunks)

	// Set the finalizing count before dispatch. FinalizeSubtask decrements it
	// atomically on terminal exit and promotes the document at zero.
	// Count one Wiki operation per document even when batching by knowledge base.
	// This keeps the document cancellable until mapping succeeds or exhausts retries.
	// The finalizing sweep handles operations that never drain.
	if knowledge.VersionStage {
		textChunks = nil
		graphChunks = nil
	}
	willSpawnSummary := eff.SummaryEnabled && len(textChunks) > 0
	willSpawnQuestion := len(textChunks) > 0 && kb.NeedsEmbeddingModel() &&
		eff.QuestionGenerationConfig.Enabled
	willSpawnWiki := kb.IsWikiAutoGenerateEnabled() && len(textChunks) > 0
	willSpawnAutoTag := kb.Type == types.KnowledgeBaseTypeDocument &&
		kb.AutoTagConfig != nil && kb.AutoTagConfig.Enabled && len(textChunks) > 0
	if payload.RefreshReferencesOnly {
		willSpawnSummary, willSpawnQuestion, willSpawnAutoTag = false, false, false
	}
	enqueuedAutoTag := false

	// Stable document order makes each batch's boundary context repeatable.
	var questionChunks []*types.Chunk
	if willSpawnQuestion {
		for _, c := range textChunks {
			if c.ChunkType == types.ChunkTypeText && chunkHasExtractableText(c.Content) {
				questionChunks = append(questionChunks, c)
			}
		}
		sort.Slice(questionChunks, func(i, j int) bool {
			if questionChunks[i].StartAt == questionChunks[j].StartAt {
				return questionChunks[i].ID < questionChunks[j].ID
			}
			return questionChunks[i].StartAt < questionChunks[j].StartAt
		})
	}

	// Question generation is batched: one subtask per window of
	// questionGenChunkBatchSize text chunks (not one per chunk), so a
	// huge document doesn't spawn thousands of tiny tasks. The counter
	// must match exactly how many batch tasks we enqueue below.
	questionBatchCount := (len(questionChunks) + questionGenChunkBatchSize - 1) / questionGenChunkBatchSize

	if !eff.GraphEnabled || !strings.EqualFold(os.Getenv("NEO4J_ENABLE"), "true") {
		graphChunks = nil
	}
	work, err := prepareEnrichment(ctx, payload, willSpawnSummary, eff.QuestionGenerationConfig.QuestionCount, questionChunks, graphChunks, kb, knowledge)
	if err != nil {
		return err
	}
	expectedSubtasks := len(work)
	if willSpawnWiki {
		expectedSubtasks++
	}

	// enteredFinalizing is set only when the processing-to-finalizing handoff
	// actually seeded the counter. For Wiki-enabled knowledge, that handoff
	// also persists the pending Wiki op in the same transaction.
	enteredFinalizing := false
	wikiSlotOwned := false

	switch {
	case knowledge.ParseStatus == types.ParseStatusFinalizing && kb.IndexingStrategy.WikiEnabled:
		// A previous delivery may have persisted the Wiki op but failed to
		// enqueue its KB-scoped trigger. Retry only the trigger: appending a
		// second pending op would duplicate durable work and its finalizer.
		if err := enqueueWikiIngestTrigger(ctx, s.taskEnqueuer, payload.KnowledgeBaseID); err != nil {
			s.tracker().FailSpanRetryable(ctx, postSpan, "WIKI_TRIGGER_ENQUEUE_FAILED", err.Error(), err)
			return fmt.Errorf("retry wiki ingest trigger: %w", err)
		}
		logger.Infof(ctx, "[KnowledgePostProcess] Re-enqueued wiki ingest trigger for %s", payload.KnowledgeID)
		retryOutput := types.JSONMap{"retried_wiki_trigger": true}
		s.tracker().EndSpan(ctx, postSpan, retryOutput)
		s.tracker().FinalizeAttempt(ctx, payload.KnowledgeID, attempt,
			types.SpanStatusDone, retryOutput, "", "")
		return nil
	case knowledge.ParseStatus != types.ParseStatusProcessing:
		// The row was already in some other state (deleting / cancelled /
		// failed / completed) when we arrived. Don't touch parse_status
		// and don't spawn enrichment — the upstream that put the row in
		// that state has already decided this attempt is over.
		logger.Infof(ctx, "[KnowledgePostProcess] Knowledge %s is in %s, skipping enrichment fan-out.",
			payload.KnowledgeID, knowledge.ParseStatus)
		s.tracker().EndSpan(ctx, postSpan, types.JSONMap{
			"skipped":         "non_processing_status",
			"observed_status": knowledge.ParseStatus,
		})
		s.tracker().FinalizeAttempt(ctx, payload.KnowledgeID, attempt,
			types.SpanStatusDone, types.JSONMap{
				"skipped":         "non_processing_status",
				"observed_status": knowledge.ParseStatus,
			}, "", "")
		return nil
	case expectedSubtasks == 0:
		completed, err := s.startEnrichment(ctx, payload, 0, false, false)
		if err != nil {
			s.tracker().FailSpanRetryable(ctx, postSpan, "COMPLETION_FAILED", err.Error(), err)
			return fmt.Errorf("complete knowledge without enrichment: %w", err)
		}
		if !completed {
			output := types.JSONMap{"skipped": "knowledge_no_longer_processing"}
			s.tracker().EndSpan(ctx, postSpan, output)
			s.tracker().FinalizeAttempt(ctx, payload.KnowledgeID, attempt, types.SpanStatusDone, output, "", "")
			return nil
		}
	default:
		// Flip processing to finalizing before fan-out so a parallel
		// cancel/delete cannot race us into completed.
		promoted, err := s.startEnrichment(ctx, payload, expectedSubtasks, willSpawnWiki, willSpawnSummary, work...)
		wikiSlotOwned = willSpawnWiki && promoted
		if err != nil {
			// Acking here would read as "no longer processing" below and
			// strand the row; retry so the handoff (or dead-letter) happens.
			logger.Warnf(ctx, "[KnowledgePostProcess] SetFinalizing failed for %s: %v",
				payload.KnowledgeID, err)
			s.tracker().FailSpanRetryable(ctx, postSpan, "FINALIZING_HANDOFF_FAILED", err.Error(), err)
			return fmt.Errorf("enter finalizing: %w", err)
		}
		if promoted {
			enteredFinalizing = true
			logger.Infof(ctx,
				"[KnowledgePostProcess] Knowledge %s entered finalizing (pending_subtasks=%d).",
				payload.KnowledgeID, expectedSubtasks)
		} else {
			// Row was no longer 'processing' (cancel / delete won the race).
			// Skip enrichment entirely so we don't waste LLM quota on a row
			// the user already abandoned.
			logger.Infof(ctx,
				"[KnowledgePostProcess] Knowledge %s no longer in processing, skipping enrichment fan-out.",
				payload.KnowledgeID)
			s.tracker().EndSpan(ctx, postSpan, types.JSONMap{
				"skipped": "knowledge_no_longer_processing",
			})
			s.tracker().FinalizeAttempt(ctx, payload.KnowledgeID, attempt,
				types.SpanStatusDone, types.JSONMap{
					"skipped": "knowledge_no_longer_processing",
				}, "", "")
			return nil
		}
	}

	// Queue best-effort automatic tagging only after the processing row has
	// successfully handed off to finalizing or completed. This avoids model calls from a
	// duplicate post-process delivery that observes an already terminal row.
	if willSpawnAutoTag {
		enqueuedAutoTag = s.enqueueAutoTagTask(ctx, payload, attempt)
	}

	enqueuedSummary, enqueuedTable := false, false
	enqueuedQuestionCount, enqueuedGraphCount := 0, 0
	if willSpawnQuestion {
		// Create the postprocess.question grouping span up front so the
		// per-batch subspans (enqueued just below, run later in their own
		// workers) have a parent to nest under. It's begun and ended right
		// here as a structural container — the batches extend past it,
		// which the timeline renders with the wrapping outline bar.
		if grp := s.tracker().BeginSubSpan(ctx, postSpan, postprocessQuestionGroupSpanName,
			types.SpanKindSubSpan, types.JSONMap{
				"batch_count": questionBatchCount,
				"chunk_count": len(questionChunks),
				"batch_size":  questionGenChunkBatchSize,
			}); grp != nil {
			s.tracker().EndSpan(ctx, grp, types.JSONMap{
				"batch_count": questionBatchCount,
				"chunk_count": len(questionChunks),
			})
		}
	}
	// A committed pending row already owns its counter slot. An unavailable
	// queue leaves the work recoverable, including after a process restart.
	for _, row := range work {
		if s.db == nil {
			if s.taskEnqueuer == nil {
				continue
			}
			if _, err := s.taskEnqueuer.Enqueue(enrichmentTask(row.TaskType, row.Payload)); err != nil {
				continue
			}
		}
		switch row.TaskType {
		case types.TypeQuestionGeneration:
			enqueuedQuestionCount++
		case types.TypeDataTableSummary:
			enqueuedTable = true
		case types.TypeSummaryGeneration:
			enqueuedSummary = true
		case types.TypeChunkExtract:
			enqueuedGraphCount++
		}
	}
	if len(work) > 0 && s.db != nil {
		dispatcher := knowledgeService{db: s.db, task: s.taskEnqueuer}
		dispatcher.dispatchDocumentWork(ctx, payload.KnowledgeID)
	}

	// The Wiki operation already owns its finalizing slot. Retry only the trigger
	// on failure to avoid counting the same operation twice.
	var wikiEnqueueErr error
	if willSpawnWiki {
		wikiEnqueueErr = enqueueWikiIngestTrigger(
			ctx, s.taskEnqueuer, payload.KnowledgeBaseID,
		)
		if wikiEnqueueErr != nil {
			logger.Warnf(ctx, "[KnowledgePostProcess] Failed to enqueue wiki ingest for %s: %v",
				payload.KnowledgeID, wikiEnqueueErr)
		} else if wikiSlotOwned {
			logger.Infof(ctx, "[KnowledgePostProcess] Enqueued wiki ingest task for %s", payload.KnowledgeID)
		}
	}

	if enteredFinalizing && s.db == nil {
		unowned := len(work) - enqueuedQuestionCount - enqueuedGraphCount
		if enqueuedTable {
			unowned--
		}
		if enqueuedSummary {
			unowned--
		}
		for range unowned {
			if err := releaseSubtaskSlot(ctx, s.knowledgeRepo, payload.KnowledgeID, attempt); err != nil {
				return err
			}
		}
	}

	postOutput := types.JSONMap{
		"chunks_total":            len(textChunks),
		"enqueued_summary":        enqueuedSummary,
		"enqueued_table":          enqueuedTable,
		"enqueued_question":       enqueuedQuestionCount > 0,
		"enqueued_question_count": enqueuedQuestionCount,
		"enqueued_wiki":           wikiSlotOwned && wikiEnqueueErr == nil,
		"wiki_slot_owned":         wikiSlotOwned,
		"enqueued_graph":          enqueuedGraphCount > 0,
		"enqueued_graph_count":    enqueuedGraphCount,
		"enqueued_auto_tag":       enqueuedAutoTag,
	}
	s.tracker().EndSpan(ctx, postSpan, postOutput)
	if wikiSlotOwned && wikiEnqueueErr != nil {
		return fmt.Errorf("enqueue wiki ingest trigger: %w", wikiEnqueueErr)
	}
	// Close the root span — the parse pipeline is done. Async
	// downstream stages (summary/question/wiki/graph) record their
	// own spans independently; their finishing extends the trace's
	// end-time but does not reopen the root. A late failure in one
	// of those stages does not poison the parse result.
	s.tracker().FinalizeAttempt(ctx, payload.KnowledgeID, attempt,
		types.SpanStatusDone, postOutput, "", "")
	// The document now counts (title, type, folder, tags) in the knowledge-base
	// description aggregation even before its summary lands; the summary task
	// requests another refresh once the profile exists. No-op unless the KB
	// opted in, and debounced so a batch upload costs one aggregation.
	_ = requestKnowledgeBaseProfileRefresh(ctx, s.taskEnqueuer, kb, false)
	return nil
}

// enqueueAutoTagTask schedules best-effort classification against the KB's
// existing tags. It intentionally owns no pending-subtask slot: a model or
// configuration failure must never keep document parsing in finalizing.
func (s *KnowledgePostProcessService) enqueueAutoTagTask(
	ctx context.Context,
	payload types.KnowledgePostProcessPayload,
	attempt int,
) bool {
	if s.taskEnqueuer == nil {
		return false
	}
	taskPayload := types.KnowledgeAutoTagPayload{

		KnowledgeBaseID: payload.KnowledgeBaseID,
		KnowledgeID:     payload.KnowledgeID,
		Language:        payload.Language,
		Attempt:         attempt,
	}
	langfuse.InjectTracing(ctx, &taskPayload)
	payloadBytes, err := json.Marshal(taskPayload)
	if err != nil {
		logger.Warnf(ctx, "[KnowledgePostProcess] Failed to marshal auto tag payload: %v", err)
		return false
	}
	task := asynq.NewTask(types.TypeKnowledgeAutoTag, payloadBytes,
		asynq.Queue(types.QueueSummary), asynq.MaxRetry(2), asynq.Timeout(2*time.Minute))
	if _, err := s.taskEnqueuer.Enqueue(task); err != nil {
		logger.Warnf(ctx, "[KnowledgePostProcess] Failed to enqueue automatic tagging for %s: %v", payload.KnowledgeID, err)
		return false
	}
	logger.Infof(ctx, "[KnowledgePostProcess] Enqueued automatic tagging for %s", payload.KnowledgeID)
	return true
}

// questionGenChunkBatchSize is the number of text chunks handled by a single
// question-generation task. Batching keeps the task count bounded for very
// large documents (a 5k-chunk doc becomes ~250 tasks instead of 5k) while
// preserving per-batch retry / cancellation granularity and letting each task
// do one embedding BatchIndex over the whole batch.
const questionGenChunkBatchSize = 20

// postprocessQuestionGroupSpanName is the grouping span the per-batch
// question subspans (postprocess.question.batch[i]) nest under, so the trace
// viewer shows one "postprocess.question" node instead of dozens of siblings
// directly beneath the postprocess stage.
const postprocessQuestionGroupSpanName = "postprocess.question"

func enrichmentTask(kind string, data []byte) *asynq.Task {
	queue, _ := types.QueueForTaskType(kind)
	return asynq.NewTask(kind, data, asynq.Queue(queue), asynq.MaxRetry(3), asynq.Timeout(30*time.Minute))
}

func prepareEnrichment(ctx context.Context, p types.KnowledgePostProcessPayload, summary bool, count int, questions, graph []*types.Chunk, kb *types.KnowledgeBase, doc *types.Knowledge) ([]types.TaskPendingOp, error) {
	var rows []types.TaskPendingOp
	now := time.Now().UTC()
	key := fmt.Sprintf("%s/%d", p.KnowledgeBaseID, p.Attempt)
	add := func(kind string, payload any) error {
		data, err := json.Marshal(payload)
		if err != nil {
			return err
		}
		rows = append(rows, types.TaskPendingOp{TaskType: kind, Scope: documentScope, ScopeID: p.KnowledgeID, Op: "ready", DedupKey: key, Payload: data, EnqueuedAt: now})
		return nil
	}
	// Publish the source chunks first. A concurrent table task would change the
	// document revision or lose its results when publishParse swaps the chunks.
	if !p.RefreshReferencesOnly && !doc.VersionStage && isDataTableFileType(tableFileType(doc)) &&
		kb.NeedsEmbeddingModel() && kb.EmbeddingModelID != "" && kb.SummaryModelID != "" {
		table := DataTableSummaryPayload{KnowledgeID: p.KnowledgeID, KnowledgeBaseID: p.KnowledgeBaseID,
			Attempt: p.Attempt, SummaryModel: kb.SummaryModelID, EmbeddingModel: kb.EmbeddingModelID}
		langfuse.InjectTracing(ctx, &table)
		if err := add(types.TypeDataTableSummary, &table); err != nil {
			return nil, err
		}
	}
	if summary {
		payload := types.SummaryGenerationPayload{KnowledgeBaseID: p.KnowledgeBaseID, KnowledgeID: p.KnowledgeID, Language: p.Language, Attempt: p.Attempt}
		langfuse.InjectTracing(ctx, &payload)
		if err := add(types.TypeSummaryGeneration, &payload); err != nil {
			return nil, err
		}
	}
	for start := 0; start < len(questions); start += questionGenChunkBatchSize {
		end := min(len(questions), start+questionGenChunkBatchSize)
		payload := types.QuestionGenerationPayload{KnowledgeBaseID: p.KnowledgeBaseID, KnowledgeID: p.KnowledgeID, Language: p.Language, Attempt: p.Attempt, QuestionCount: effectiveQuestionCount(count), BatchIndex: start / questionGenChunkBatchSize}
		for _, c := range questions[start:end] {
			payload.ChunkIDs = append(payload.ChunkIDs, c.ID)
		}
		if start > 0 {
			payload.PrevChunkID = questions[start-1].ID
		}
		if end < len(questions) {
			payload.NextChunkID = questions[end].ID
		}
		langfuse.InjectTracing(ctx, &payload)
		if err := add(types.TypeQuestionGeneration, &payload); err != nil {
			return nil, err
		}
	}
	for i, c := range graph {
		payload := types.ExtractChunkPayload{KnowledgeBaseID: p.KnowledgeBaseID, KnowledgeID: p.KnowledgeID, Attempt: p.Attempt, ChunkIndex: i, ChunkID: c.ID, ModelID: kb.SummaryModelID}
		langfuse.InjectTracing(ctx, &payload)
		if err := add(types.TypeChunkExtract, &payload); err != nil {
			return nil, err
		}
	}
	return rows, nil
}

// selectGraphChunks picks the chunks that should be sent to graph extraction.
// Captions are dropped (they describe the page visually and duplicate OCR).
// Text chunks that are only image placeholders are skipped so the extractor
// cannot echo the few-shot example. OCR is kept when the parent text chunk
// has no extractable prose (scanned PDF pages); OCR of figures next to real
// text is skipped to avoid doubling LLM cost on illustrated documents.
func selectGraphChunks(chunks []*types.Chunk) []*types.Chunk {
	textByID := make(map[string]*types.Chunk, len(chunks))
	for _, c := range chunks {
		if c != nil && c.ChunkType == types.ChunkTypeText {
			textByID[c.ID] = c
		}
	}
	var out []*types.Chunk
	for _, c := range chunks {
		if c == nil {
			continue
		}
		switch c.ChunkType {
		case types.ChunkTypeImageCaption:
			continue
		case types.ChunkTypeImageOCR:
			if !chunkHasExtractableText(c.Content) {
				continue
			}
			if parent := textByID[c.ParentChunkID]; parent != nil && chunkHasExtractableText(parent.Content) {
				continue
			}
			out = append(out, c)
		case types.ChunkTypeText:
			if chunkHasExtractableText(c.Content) {
				out = append(out, c)
			}
		}
	}
	return out
}

// chunkHasExtractableText reports whether a chunk still contains prose once
// markdown images and <image> wrappers are removed, i.e. whether graph
// extraction (or question generation) can find entities in it.
func chunkHasExtractableText(content string) bool {
	return extractRealText(docparser.StripMarkdownImages(content)) != ""
}
