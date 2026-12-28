package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/somnifex/wekbgo/internal/application/repository"
	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// beginReparse commits the chosen settings and the new attempt together. No
// queue cleanup or dispatch is allowed until the revision check has succeeded.
func (s *knowledgeService) beginReparse(ctx context.Context, kb *types.KnowledgeBase, original, next *types.Knowledge) (int, error) {
	if s.db == nil {
		if err := s.repo.UpdateKnowledge(ctx, next); err != nil {
			return 0, err
		}
		if err := s.repo.UpdateKnowledgeColumn(ctx, next.ID, "pending_subtasks_count", 0); err != nil {
			return 0, err
		}
		_, n, err := s.tracker().OpenAttempt(ctx, next.ID, "")
		return n, err
	}
	var attempt int
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		conflict := werrors.NewConflictError("文档或知识库已更新，请刷新后重试")
		var base types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "updated_at").Where("id=?", kb.ID).Take(&base).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return conflict
			}
			return err
		}
		if !base.UpdatedAt.Equal(kb.UpdatedAt) {
			return conflict
		}
		if len(next.Metadata) == 0 {
			next.Metadata = types.JSON("{}")
		}
		next.UpdatedAt = time.Now().UTC().Truncate(time.Microsecond)
		result := tx.Model(&types.Knowledge{}).Where("id=? AND knowledge_base_id=? AND updated_at=? AND parse_status=?", original.ID, kb.ID, original.UpdatedAt, original.ParseStatus).
			Where("COALESCE(file_path,'')=? AND COALESCE(file_hash,'')=? AND COALESCE(source,'')=?", original.FilePath, original.FileHash, original.Source).
			Updates(map[string]any{"parse_status": next.ParseStatus, "error_message": "", "pending_subtasks_count": 0, "description": next.Description, "enable_status": next.EnableStatus, "embedding_model_id": next.EmbeddingModelID, "processed_at": next.ProcessedAt, "metadata": next.Metadata, "updated_at": next.UpdatedAt})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return conflict
		}
		_, n, err := NewSpanTracker(repository.NewKnowledgeSpanRepository(tx)).OpenAttempt(ctx, next.ID, "")
		if err != nil {
			return err
		}
		attempt = n
		return clearDocumentWork(tx, next.ID)
	})
	return attempt, err
}

func (s *knowledgeService) rejectStoredConfig(ctx context.Context, k *types.Knowledge, attempt int, cause error) error {
	cols := map[string]any{"parse_status": types.ParseStatusFailed, "error_message": cause.Error(), "updated_at": time.Now().UTC()}
	if s.db == nil {
		if attemptSuperseded(ctx, s.tracker(), k.ID, attempt) || s.isKnowledgeSourceReplaced(ctx, k) {
			return nil
		}
		return s.repo.UpdateKnowledgeColumns(ctx, k.ID, cols)
	}
	db := s.db.WithContext(ctx)
	latest := db.Model(&types.KnowledgeProcessingSpan{}).Where("knowledge_id=?", k.ID).Select("COALESCE(MAX(attempt),0)")
	return db.Model(&types.Knowledge{}).Where("id=? AND knowledge_base_id=? AND updated_at=? AND parse_status=?", k.ID, k.KnowledgeBaseID, k.UpdatedAt, k.ParseStatus).
		Where("COALESCE(file_path,'')=? AND (?)=?", k.FilePath, latest, attempt).Updates(cols).Error
}

func clearDocumentWork(tx *gorm.DB, id string) error {
	return tx.Where("scope=? AND scope_id=?", documentScope, id).Delete(&types.TaskPendingOp{}).Error
}

// Change the state and read the generation under the same row lock. Queue
// operations happen only after commit and only below the captured boundary.
func (s *knowledgeService) stopDocument(ctx context.Context, k *types.Knowledge, changes map[string]any) (int, error) {
	if s.db == nil {
		n := s.tracker().LatestAttempt(ctx, k.ID)
		if changes["parse_status"] == types.ParseStatusDeleting {
			next := *k
			next.ParseStatus = types.ParseStatusDeleting
			return n, s.repo.UpdateKnowledgeForTransfer(ctx, k, &next)
		}
		return n, s.repo.UpdateKnowledgeColumns(ctx, k.ID, changes)
	}
	var attempt int
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var stored types.Knowledge
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND knowledge_base_id=?", k.ID, k.KnowledgeBaseID).Take(&stored).Error; err != nil {
			return err
		}
		conflict := werrors.NewConflictError("文档已更新，请刷新后重试")
		if stored.ParseStatus != k.ParseStatus {
			return conflict
		}
		if !stored.UpdatedAt.Equal(k.UpdatedAt) {
			// A finalizing worker may have released a slot between the inspector
			// read and this lock. Accept only that change for the selected run.
			if _, ok := types.SelectedRuntimeTask(ctx); !ok || !repository.OnlySubtaskReleased(k, &stored) {
				return conflict
			}
		}
		n, err := repository.NewKnowledgeSpanRepository(tx).LatestAttempt(ctx, k.ID)
		if err != nil {
			return err
		}
		attempt = n
		if selected, ok := types.SelectedRuntimeTask(ctx); ok && (selected.KnowledgeID != k.ID || selected.KnowledgeBaseID != k.KnowledgeBaseID || selected.Attempt <= 0 || selected.Attempt != n) {
			return conflict
		}
		if err := requireChanged(tx.Model(&stored).Where("parse_status=?", k.ParseStatus).Updates(changes)); err != nil {
			return err
		}
		return clearDocumentWork(tx, k.ID)
	})
	return attempt, err
}

func (s *knowledgeService) dequeueBefore(ctx context.Context, limits map[string]types.DocumentTaskLimit) {
	if s.taskInspector == nil || len(limits) == 0 {
		return
	}
	if batch, ok := s.taskInspector.(interface {
		CancelTasksBeforeAttempts(context.Context, map[string]types.DocumentTaskLimit) (int, int, error)
	}); ok {
		if _, _, err := batch.CancelTasksBeforeAttempts(ctx, limits); err != nil {
			logger.Warnf(ctx, "cancel document tasks: %v", err)
		}
		return
	}
	for id, limit := range limits {
		if one, ok := s.taskInspector.(interface {
			CancelTasksBeforeAttempt(context.Context, string, types.DocumentTaskLimit) (int, int, error)
		}); ok {
			_, _, _ = one.CancelTasksBeforeAttempt(ctx, id, limit)
		} else if s.db == nil {
			_, _, _ = s.taskInspector.CancelTasksForKnowledge(ctx, id)
		}
	}
}

func (s *knowledgeService) captureAttempt(ctx context.Context, id string) (int, error) {
	if s.db == nil {
		return s.tracker().LatestAttempt(ctx, id), nil
	}
	return repository.NewKnowledgeSpanRepository(s.db).LatestAttempt(ctx, id)
}
func (s *knowledgeService) summaryWriter(ctx context.Context, k *types.Knowledge, attempt int) func() error {
	prior := *k
	return func() error {
		if s.db == nil {
			return s.saveSummaryState(ctx, k)
		}
		changed, err := repository.SaveDocumentSummary(ctx, s.db, &prior, k, attempt)
		if err != nil {
			return err
		}
		if !changed {
			return ErrSummaryRefreshStale
		}
		prior = *k
		return nil
	}
}
func effectiveQuestionCount(count int) int {
	if count <= 0 {
		return 3
	}
	return min(count, 10)
}

// Prepare an immutable generation before the queue can observe a task. A
// legacy envelope may only run against a row which still has no generation.
func (s *knowledgeService) prepareDocumentAttempt(ctx context.Context, k *types.Knowledge, trace string) (int, error) {
	if s.db == nil {
		_, n, e := s.tracker().OpenAttempt(ctx, k.ID, trace)
		return n, e
	}
	var attempt int
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var stored types.Knowledge
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND knowledge_base_id=?", k.ID, k.KnowledgeBaseID).Take(&stored).Error; err != nil {
			return err
		}
		if stored.ParseStatus != types.ParseStatusPending && stored.ParseStatus != types.ParseStatusProcessing || stored.FilePath != k.FilePath || stored.FileHash != k.FileHash || stored.Source != k.Source {
			return werrors.NewConflictError("文档已更新")
		}
		if stored.IsManual() {
			a, e := k.ManualMetadata()
			if e != nil {
				return e
			}
			b, e := stored.ManualMetadata()
			if e != nil {
				return e
			}
			if a == nil || b == nil || a.Content != b.Content || a.Version != b.Version {
				return werrors.NewConflictError("文档已更新")
			}
		}
		_, n, e := NewSpanTracker(repository.NewKnowledgeSpanRepository(tx)).OpenAttempt(ctx, k.ID, trace)
		if e != nil {
			return e
		}
		attempt = n
		return clearDocumentWork(tx, k.ID)
	})
	return attempt, err
}
func (s *knowledgeService) marshalDocumentTask(ctx context.Context, k *types.Knowledge, p *types.DocumentProcessPayload) ([]byte, error) {
	n, err := s.prepareDocumentAttempt(ctx, k, p.LangfuseTraceID)
	if err != nil {
		return nil, err
	}
	p.Attempt = n
	return json.Marshal(p)
}
func (s *knowledgeService) claimParse(ctx context.Context, k *types.Knowledge, attempt int) (bool, error) {
	if k.ParseStatus != types.ParseStatusPending && k.ParseStatus != types.ParseStatusProcessing && k.ParseStatus != types.ParseStatusFailed {
		return false, nil
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if s.db == nil {
		markKnowledgeProcessing(k, now)
		return true, s.repo.UpdateKnowledge(ctx, k)
	}
	db := s.db.WithContext(ctx)
	published := db.Model(&types.TaskPendingOp{}).Where("scope=? AND scope_id=? AND task_type=?", documentScope, k.ID, types.TypeKnowledgePostProcess).Select("id")
	result := currentAttemptQuery(db, k.ID, k.KnowledgeBaseID, attempt).Where("parse_status=? AND updated_at=? AND NOT EXISTS (?)", k.ParseStatus, k.UpdatedAt, published).Where("COALESCE(file_path,'')=? AND COALESCE(file_hash,'')=? AND COALESCE(source,'')=?", k.FilePath, k.FileHash, k.Source).Updates(map[string]any{"parse_status": types.ParseStatusProcessing, "error_message": "", "updated_at": now})
	if result.Error != nil || result.RowsAffected == 0 {
		return false, result.Error
	}
	markKnowledgeProcessing(k, now)
	return true, nil
}
