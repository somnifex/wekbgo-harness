package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const documentScope = types.TaskScopeDocument
const documentLease = 5 * time.Minute

func imagePayloads(knowledge *types.Knowledge, kb *types.KnowledgeBase, images []docparser.StoredImage, chunks []types.ParsedChunk, metadata map[string]string, lang string, attempt int, counterBatch string) []types.ImageMultimodalPayload {
	overrides, _ := knowledge.ProcessOverrides()
	eff := ResolveProcessConfig(kb, overrides)

	// Mixed PDFs contain both page renders and native figures. Older parsers
	// provide only the document-wide source, which remains the fallback.
	var imageSourceTypes map[string]string
	if raw := metadata["image_source_types"]; raw != "" {
		if err := json.Unmarshal([]byte(raw), &imageSourceTypes); err != nil {
			logger.Warnf(context.Background(), "Invalid image source metadata for knowledge %s: %v", knowledge.ID, err)
			imageSourceTypes = nil
		}
	}

	result := make([]types.ImageMultimodalPayload, 0, len(images))
	for idx, img := range images {
		// Match image to the ParsedChunk whose content contains the image URL.
		// ChunkID was populated by processChunks with the real DB UUID.
		chunkID := imageChunkOwner(img.ServingURL, chunks)
		if chunkID == "" {
			logger.Warnf(context.Background(), "Image has no owning text chunk: knowledge=%s image=%s", knowledge.ID, img.ServingURL)
		}
		imageSourceType := metadata["image_source_type"]
		if source := imageSourceTypes[img.OriginalRef]; source != "" {
			imageSourceType = source
		}

		payload := types.ImageMultimodalPayload{

			KnowledgeID:         knowledge.ID,
			KnowledgeBaseID:     kb.ID,
			ChunkID:             chunkID,
			ImageURL:            img.ServingURL,
			ImagePipelineID:     eff.ImagePipelineID,
			ImagePipelineParams: eff.ImagePipelineParams,
			ImageAttrsEnabled:   eff.ImageAttrsEnabled,
			ImageActions:        eff.ImageActions,
			Language:            lang,
			ImageSourceType:     imageSourceType,
			Attempt:             attempt,
			ImageIndex:          idx,
			CounterBatch:        counterBatch,
			SourceLocators:      img.SourceLocators,
			ImageVectorEnabled:  &eff.ImageVectorEnabled,
		}

		if metadata["engine"] == docparser.MinerUCompatibleEngineName && eff.ImageVectorEnabled {
			payload.ParserCaption = img.ParserCaption
		}
		result = append(result, payload)
	}
	return result
}

// registerDocumentWork runs inside the same transaction as the chunk swap.
func registerDocumentWork(ctx context.Context, tx *gorm.DB, kb *types.KnowledgeBase, k *types.Knowledge, chunks []types.ParsedChunk, opts ProcessChunksOptions, referencesOnly bool) error {
	attempt := attemptFromCtx(ctx)
	lang := types.LanguageFromContextOrDefault(ctx)
	key := fmt.Sprintf("%s/%d", kb.ID, attempt)
	post := types.KnowledgePostProcessPayload{KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, Attempt: attempt, Language: lang, RefreshReferencesOnly: referencesOnly}
	langfuse.InjectTracing(ctx, &post)
	data, err := json.Marshal(post)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	rows := []types.TaskPendingOp{{Scope: documentScope, ScopeID: k.ID, TaskType: types.TypeKnowledgePostProcess, Op: "ready", DedupKey: key, Payload: data, EnqueuedAt: now}}
	if opts.EnableMultimodel && len(opts.StoredImages) > 0 {
		rows[0].Op = "waiting"
		for _, image := range imagePayloads(k, kb, opts.StoredImages, chunks, opts.Metadata, lang, attempt, "") {
			langfuse.InjectTracing(ctx, &image)
			data, err := json.Marshal(image)
			if err != nil {
				return err
			}
			rows = append(rows, types.TaskPendingOp{Scope: documentScope, ScopeID: k.ID, TaskType: types.TypeImageMultimodal, Op: "ready", DedupKey: key, Payload: data, EnqueuedAt: now})
		}
	}
	return tx.CreateInBatches(rows, 100).Error
}

func (s *knowledgeService) dispatchDocumentWork(ctx context.Context, docID string) {
	if s.db == nil || s.task == nil {
		return
	}
	db := s.db.WithContext(ctx)
	now := time.Now().UTC()
	var pending []types.TaskPendingOp
	due := db.Where("scope=? AND ((op='ready' AND claimed_at IS NULL) OR (op IN ('sent','running') AND claimed_at < ?))", documentScope, now.Add(-documentLease))
	if docID != "" {
		due = due.Where("scope_id=?", docID)
	}
	if err := due.Order("id").Limit(100).Find(&pending).Error; err != nil {
		logger.Warnf(ctx, "read document work: %v", err)
		return
	}
	for _, row := range pending {
		if ctx.Err() != nil {
			return
		}
		if err := s.dispatchOne(ctx, db, row); err != nil {
			logger.Warnf(ctx, "dispatch document work %d: %v", row.ID, err)
		}
	}
}

func (s *knowledgeService) dispatchOne(ctx context.Context, db *gorm.DB, row types.TaskPendingOp) error {
	var info types.KnowledgePostProcessPayload
	if err := json.Unmarshal(row.Payload, &info); err != nil {
		return err
	}
	if info.KnowledgeID != row.ScopeID || row.DedupKey != fmt.Sprintf("%s/%d", info.KnowledgeBaseID, info.Attempt) {
		return errors.New("invalid document work identity")
	}
	var count int64
	if err := currentAttemptQuery(db, info.KnowledgeID, info.KnowledgeBaseID, info.Attempt).
		Where("parse_status IN ?", []string{types.ParseStatusProcessing, types.ParseStatusCompleted, types.ParseStatusFinalizing}).
		Where("knowledge_base_id IN (?)", db.Model(&types.KnowledgeBase{}).Select("id")).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return db.Where("id=? AND claim_epoch=? AND op=?", row.ID, row.ClaimEpoch, row.Op).Delete(&types.TaskPendingOp{}).Error
	}
	claim := types.DocumentClaim{PendingOpID: row.ID, ClaimEpoch: row.ClaimEpoch + 1}
	var task *asynq.Task
	switch row.TaskType {
	case types.TypeSummaryGeneration, types.TypeQuestionGeneration, types.TypeChunkExtract, types.TypeDataTableSummary:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row.Payload, &fields); err != nil {
			return err
		}
		fields["pending_op_id"], _ = json.Marshal(claim.PendingOpID)
		fields["claim_epoch"], _ = json.Marshal(claim.ClaimEpoch)
		data, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		task = enrichmentTask(row.TaskType, data)
	case types.TypeImageMultimodal:
		var img types.ImageMultimodalPayload
		if err := json.Unmarshal(row.Payload, &img); err != nil {
			return err
		}
		img.DocumentClaim = claim
		data, err := json.Marshal(img)
		if err != nil {
			return err
		}
		task = asynq.NewTask(row.TaskType, data, asynq.Queue(types.QueueMultimodal), asynq.MaxRetry(3), asynq.Timeout(30*time.Minute))
	case types.TypeKnowledgePostProcess:
		info.DocumentClaim = claim
		data, err := json.Marshal(info)
		if err != nil {
			return err
		}
		task = asynq.NewTask(row.TaskType, data, knowledgePostProcessTaskOptions()...)
	default:
		return errors.New("invalid document task type")
	}
	now := time.Now().UTC()
	res := db.Model(&types.TaskPendingOp{}).Where("id=? AND claim_epoch=? AND op=? AND (claimed_at IS NULL OR claimed_at<?)", row.ID, row.ClaimEpoch, row.Op, now.Add(-documentLease)).Updates(map[string]any{"op": "sent", "claimed_at": now, "claim_epoch": claim.ClaimEpoch})
	if res.Error != nil || res.RowsAffected == 0 {
		return res.Error
	}
	if _, err := s.task.Enqueue(task); err != nil {
		// An ambiguous enqueue must not overwrite a worker that already started.
		db.Model(&types.TaskPendingOp{}).Where("id=? AND claim_epoch=? AND op='sent'", row.ID, claim.ClaimEpoch).Updates(map[string]any{"op": "ready", "claimed_at": nil})
		return err
	}
	return nil
}

func currentAttemptQuery(db *gorm.DB, id, kb string, attempt int) *gorm.DB {
	q := db.Model(&types.Knowledge{}).Where("id=? AND knowledge_base_id=?", id, kb)
	latest := db.Model(&types.KnowledgeProcessingSpan{}).Select("COALESCE(MAX(attempt),0)").Where("knowledge_id=?", id)
	return q.Where("(?)=?", latest, attempt)
}

func documentMissing(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, repository.ErrKnowledgeNotFound) || errors.Is(err, repository.ErrKnowledgeBaseNotFound) || errors.Is(err, repository.ErrChunkNotFound)
}

func currentDocument(ctx context.Context, db *gorm.DB, k *types.Knowledge, attempt int) (bool, error) {
	if k == nil || k.ParseStatus == types.ParseStatusCancelled || k.ParseStatus == types.ParseStatusDeleting || k.ParseStatus == types.ParseStatusFailed || k.ParseStatus == types.ParseStatusPending {
		return false, nil
	}
	if db == nil {
		return true, nil
	}
	var n int64
	err := currentAttemptQuery(db.WithContext(ctx), k.ID, k.KnowledgeBaseID, attempt).Where("parse_status IN ?", []string{types.ParseStatusProcessing, types.ParseStatusFinalizing, types.ParseStatusCompleted}).Where("COALESCE(file_path,'')=? AND COALESCE(file_hash,'')=? AND COALESCE(source,'')=?", k.FilePath, k.FileHash, k.Source).Where("knowledge_base_id IN (?)", db.Model(&types.KnowledgeBase{}).Select("id")).Count(&n).Error
	return n == 1, err
}

// Queue messages identify the lease. Use the persisted inputs so even a late
// delivery cannot substitute another chunk, batch or independent refresh.
func beginDocumentTask[T any](ctx context.Context, db *gorm.DB, claim types.DocumentClaim, kind, id, kb string, attempt int, payload *T) (func(*error), error) {
	row, stop, err := claimDocumentWork(ctx, db, claim, kind, id, kb, attempt, nil)
	if err != nil || row == nil {
		return nil, err
	}
	var saved T
	if err := json.Unmarshal(row.Payload, &saved); err != nil {
		stop()
		return nil, errors.Join(err, finishDocumentWork(ctx, db, row, err))
	}
	*payload = saved
	return func(result *error) {
		stop()
		if failure := recover(); failure != nil {
			// Leave the lease recoverable. The queue will record the panic.
			panic(failure)
		}
		if err := finishDocumentWork(ctx, db, row, *result); err != nil {
			*result = errors.Join(*result, err)
		}
	}, nil
}

// claimDocumentWork prevents a stale queue delivery from invoking the model.
func claimDocumentWork(ctx context.Context, db *gorm.DB, claim types.DocumentClaim, kind, id, kb string, attempt int, image *types.ImageMultimodalPayload) (*types.TaskPendingOp, func(), error) {
	noop := func() {}
	if claim.PendingOpID == 0 {
		return nil, noop, nil
	}
	var row types.TaskPendingOp
	key := fmt.Sprintf("%s/%d", kb, attempt)
	err := db.WithContext(ctx).Where("id=? AND claim_epoch=? AND scope=? AND scope_id=? AND task_type=? AND dedup_key=? AND op='sent'", claim.PendingOpID, claim.ClaimEpoch, documentScope, id, kind, key).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, noop, nil
	}
	if err != nil {
		return nil, noop, err
	}
	if image != nil {
		var expected types.ImageMultimodalPayload
		if err = json.Unmarshal(row.Payload, &expected); err != nil {
			return nil, noop, err
		}
		if expected.ImageIndex != image.ImageIndex || expected.ImageURL != image.ImageURL || expected.ChunkID != image.ChunkID {
			return nil, noop, nil
		}
	}
	res := repository.ClaimedPendingOp(db.WithContext(ctx), &row).Updates(map[string]any{"op": "running", "claimed_at": time.Now().UTC()})
	if res.Error != nil || res.RowsAffected == 0 {
		return nil, noop, res.Error
	}
	row.Op = "running"
	heartbeat, stop := context.WithCancel(ctx)
	go func() {
		tick := time.NewTicker(time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-heartbeat.Done():
				return
			case <-tick.C:
				if repository.ClaimedPendingOp(db.WithContext(heartbeat), &row).Update("claimed_at", time.Now().UTC()).RowsAffected == 0 {
					return
				}
			}
		}
	}()
	return &row, stop, nil
}

func finishDocumentWork(ctx context.Context, db *gorm.DB, row *types.TaskPendingOp, runErr error) error {
	if row == nil {
		return nil
	}
	terminal := runErr == nil || errors.Is(runErr, asynq.SkipRetry) || isFinalAsynqAttempt(ctx)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if !terminal {
		return repository.CheckClaimUpdate(repository.ClaimedPendingOp(db.WithContext(ctx), row).Updates(map[string]any{"op": "sent", "claimed_at": time.Now().UTC()}))
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var info types.KnowledgePostProcessPayload
		if err := json.Unmarshal(row.Payload, &info); err != nil {
			return err
		}
		var doc types.Knowledge
		err := currentAttemptQuery(tx, info.KnowledgeID, info.KnowledgeBaseID, info.Attempt).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&doc).Error
		if documentMissing(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ok, err := currentDocument(ctx, tx, &doc, info.Attempt); err != nil || !ok {
			return err
		}
		status := "done"
		if runErr != nil {
			status = "failed"
		}
		if row.TaskType != types.TypeImageMultimodal {
			if err := repository.CheckClaimUpdate(repository.ClaimedPendingOp(tx, row).Updates(map[string]any{"op": status, "claimed_at": nil})); err != nil {
				return err
			}
			if row.TaskType == types.TypeKnowledgePostProcess {
				return nil
			}
			if row.TaskType == types.TypeSummaryGeneration && runErr != nil {
				if err := tx.Model(&doc).Where("summary_status IN ?", []string{types.SummaryStatusPending, types.SummaryStatusProcessing}).UpdateColumn("summary_status", types.SummaryStatusFailed).Error; err != nil {
					return err
				}
			}
			_, _, err := repository.NewKnowledgeRepository(tx).FinalizeSubtask(ctx, doc.ID, info.Attempt)
			return err
		}
		var parent types.TaskPendingOp
		group := func() *gorm.DB {
			return tx.Model(&types.TaskPendingOp{}).Where("scope=? AND scope_id=? AND dedup_key=?", documentScope, row.ScopeID, row.DedupKey)
		}
		if err := group().Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_type=? AND op='waiting'", types.TypeKnowledgePostProcess).Take(&parent).Error; err != nil {
			return err
		}
		if err := repository.CheckClaimUpdate(repository.ClaimedPendingOp(tx, row).Updates(map[string]any{"op": status, "claimed_at": nil})); err != nil {
			return err
		}
		var remaining int64
		if err := group().Where("task_type=? AND op NOT IN ('done','failed')", types.TypeImageMultimodal).Count(&remaining).Error; err != nil {
			return err
		}
		if remaining == 0 {
			return repository.CheckClaimUpdate(group().Where("id=? AND op='waiting'", parent.ID).Update("op", "ready"))
		}
		return nil
	})
}
