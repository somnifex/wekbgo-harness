package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const questionIndexOp = "index_questions"

type questionIndexRevision struct {
	KB                string
	Attempt, Revision int
}

// Keep the recovery record in the same transaction as the new questions.
func (s *knowledgeService) saveQuestions(ctx context.Context, k *types.Knowledge, c *types.Chunk, attempt int) (int64, error) {
	if s.db == nil {
		return 0, s.chunkRepo.UpdateChunk(ctx, c)
	}
	var pending types.TaskPendingOp
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var doc types.Knowledge
		err := currentAttemptQuery(tx, k.ID, k.KnowledgeBaseID, attempt).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&doc).Error
		if documentMissing(err) {
			return ErrChunkRevisionConflict
		}
		if err != nil {
			return err
		}
		if ok, e := currentDocument(ctx, tx, k, attempt); e != nil {
			return e
		} else if !ok {
			return ErrChunkRevisionConflict
		}
		r := tx.Model(&types.Chunk{}).Where("id=? AND knowledge_id=? AND knowledge_base_id=? AND content_revision=?", c.ID, k.ID, k.KnowledgeBaseID, c.ContentRevision).Update("metadata", c.Metadata)
		if r.Error != nil {
			return r.Error
		}
		if r.RowsAffected != 1 {
			return ErrChunkRevisionConflict
		}
		payload, err := json.Marshal(questionIndexRevision{KB: k.KnowledgeBaseID, Attempt: attempt, Revision: c.ContentRevision})
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		pending = types.TaskPendingOp{TaskType: types.TypeQuestionGeneration, Scope: documentScope, ScopeID: k.ID, Op: questionIndexOp, DedupKey: c.ID, Payload: payload, EnqueuedAt: now, ClaimedAt: &now, ClaimEpoch: 1}
		return tx.Create(&pending).Error
	})
	return pending.ID, err
}

func (s *knowledgeService) completeQuestionIndex(ctx context.Context, ids []int64) {
	if s.db == nil || len(ids) == 0 {
		return
	}
	if err := s.db.WithContext(ctx).Where("id IN ? AND scope=? AND op=? AND claim_epoch=1", ids, documentScope, questionIndexOp).Delete(&types.TaskPendingOp{}).Error; err != nil {
		logger.Warnf(ctx, "acknowledge question index: %v", err)
	}
}

func (s *knowledgeService) recoverQuestionIndexes(ctx context.Context) {
	if s.db == nil {
		return
	}
	db := s.db.WithContext(ctx)
	cutoff := time.Now().UTC().Add(-documentLease)
	var rows []types.TaskPendingOp
	if err := db.Where("scope=? AND op=? AND claimed_at<?", documentScope, questionIndexOp, cutoff).Order("claimed_at,id").Limit(50).Find(&rows).Error; err != nil {
		logger.Warnf(ctx, "read pending question indexes: %v", err)
		return
	}
	for _, row := range rows {
		if ctx.Err() != nil {
			return
		}
		claim := repository.ClaimedPendingOp(db, &row).Where("claimed_at<?", cutoff).Updates(map[string]any{"claim_epoch": row.ClaimEpoch + 1, "claimed_at": time.Now().UTC()})
		if claim.Error != nil {
			logger.Warnf(ctx, "claim question index: %v", claim.Error)
			return
		}
		if claim.RowsAffected == 0 {
			continue
		}
		row.ClaimEpoch++
		if err := s.retryQuestionIndex(ctx, row); err != nil {
			logger.Warnf(ctx, "retry question index %d: %v", row.ID, err)
			continue
		}
		if err := repository.ClaimedPendingOp(db, &row).Delete(&types.TaskPendingOp{}).Error; err != nil {
			logger.Warnf(ctx, "acknowledge question index: %v", err)
		}
	}
}

func (s *knowledgeService) retryQuestionIndex(ctx context.Context, row types.TaskPendingOp) error {
	var p questionIndexRevision
	if err := json.Unmarshal(row.Payload, &p); err != nil {
		return err
	}
	db := s.db.WithContext(ctx)
	var doc types.Knowledge
	err := currentAttemptQuery(db, row.ScopeID, p.KB, p.Attempt).Take(&doc).Error
	if documentMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if ok, err := currentDocument(ctx, db, &doc, p.Attempt); err != nil || !ok {
		return err
	}
	var chunk types.Chunk
	err = db.Where("id=? AND knowledge_id=? AND knowledge_base_id=? AND content_revision=?", row.DedupKey, row.ScopeID, p.KB, p.Revision).Take(&chunk).Error
	if documentMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.updateChunkVector(ctx, p.KB, []*types.Chunk{&chunk})
}
