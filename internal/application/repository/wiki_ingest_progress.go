package repository

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

// WikiTransaction uses the queue connection for the complete operation.
func (r *taskPendingOpsRepository) WikiTransaction(ctx context.Context, fn func(*gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(fn)
}

// WikiPageCommit allows the ingest worker to check its claims and acknowledge
// every participating document inside the existing revision transaction.
type WikiPageCommit struct {
	Before func(*gorm.DB) error
	After  func(*gorm.DB, *types.WikiPage) error
}
type wikiCommitKey struct{}

func WithWikiPageCommit(ctx context.Context, hooks WikiPageCommit) context.Context {
	return context.WithValue(ctx, wikiCommitKey{}, hooks)
}
func wikiPageTransaction(tx *gorm.DB, page *types.WikiPage, write func(*gorm.DB) error) error {
	ctx := tx.Statement.Context
	hooks, _ := ctx.Value(wikiCommitKey{}).(WikiPageCommit)
	return tx.Transaction(func(db *gorm.DB) error {
		if hooks.Before != nil {
			if err := hooks.Before(db); err != nil {
				return err
			}
		}
		if err := write(db); err != nil {
			return err
		}
		if changes, ok := ctx.Value(wikiContributionKey{}).([]types.WikiPageContribution); ok {
			if err := applyWikiContributions(db, page, changes); err != nil {
				return err
			}
		}
		if hooks.After != nil {
			if err := hooks.After(db, page); err != nil {
				return err
			}
		}
		return ctx.Err()
	})
}

// ReleaseWikiSlot only decrements the counter of the corresponding parse run.
func ReleaseWikiSlot(tx *gorm.DB, kb, id string, attempt int) error {
	var doc types.Knowledge
	err := tx.Model(&doc).Select("id").Where("id=? AND knowledge_base_id=?", id, kb).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if attempt > 0 {
		var latest int
		if err := tx.Model(&types.KnowledgeProcessingSpan{}).Where("knowledge_id=?", id).Select("coalesce(max(attempt),0)").Scan(&latest).Error; err != nil {
			return err
		}
		if latest > attempt {
			return nil
		}
	}
	_, err = finalizeSubtask(tx, id)
	return err
}

// PersistWikiResult retains retryable state independently of the queue's FKs.
func PersistWikiResult(tx *gorm.DB, plan types.WikiIngestPlan, status, reason string, failures int) error {
	snap := types.WikiRecoverySnapshot{Plan: plan}
	if err := tx.Where("pending_op_id=?", plan.PendingOpID).Order("slug").Find(&snap.Pages).Error; err != nil {
		return err
	}
	result := types.WikiIngestResult{KnowledgeBaseID: plan.KnowledgeBaseID, KnowledgeID: plan.KnowledgeID, SourceAttempt: plan.SourceAttempt, SourceRevision: plan.SourceRevision, WikiStatus: status, Attempts: plan.Attempts, ModelCalls: plan.ModelCalls, ReportedCalls: plan.ReportedCalls, Tokens: plan.Tokens, FailCount: failures, LastError: reason, UpdatedAt: time.Now().UTC(), PagesTotal: len(snap.Pages)}
	for _, p := range snap.Pages {
		result.PageRetries += max(0, p.Attempts-1)
		if p.HandedOff {
			result.PagesDone++
		}
		if p.Applied && status == "failed" {
			result.WikiStatus = "partial"
		}
	}
	if status == "completed" && result.PagesDone != result.PagesTotal {
		return errors.New("wiki: incomplete page receipts")
	}
	if status == "failed" {
		if err := tx.Where("pending_op_id=?", plan.PendingOpID).Find(&snap.Steps).Error; err != nil {
			return err
		}
		body, err := json.Marshal(snap)
		if err != nil {
			return err
		}
		result.Snapshot = string(body)
	}
	return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&result).Error
}

type wikiContributionKey struct{}

func WithWikiContributions(ctx context.Context, rows []types.WikiPageContribution) context.Context {
	return context.WithValue(ctx, wikiContributionKey{}, rows)
}
func applyWikiContributions(tx *gorm.DB, page *types.WikiPage, changes []types.WikiPageContribution) error {
	for _, c := range changes {
		c.PageID = page.ID
		c.KnowledgeBaseID = page.KnowledgeBaseID
		c.UpdatedAt = time.Now().UTC()
		if c.KnowledgeID == "" {
			return errors.New("wiki: missing contribution source")
		}
		if c.Content == "" {
			if err := tx.Where("knowledge_base_id=? AND page_id=? AND knowledge_id=?", page.KnowledgeBaseID, page.ID, c.KnowledgeID).Delete(&types.WikiPageContribution{}).Error; err != nil {
				return err
			}
		} else if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&c).Error; err != nil {
			return err
		}
	}
	res := tx.Model(&types.WikiPage{}).Where("knowledge_base_id=? AND id=? AND version=? AND contribution_version=?", page.KnowledgeBaseID, page.ID, page.Version, page.ContributionVersion).UpdateColumn("contribution_version", gorm.Expr("contribution_version+1"))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrWikiPageConflict
	}
	page.ContributionVersion++
	return nil
}
func (r *wikiPageRepository) LoadContributions(ctx context.Context, page *types.WikiPage) error {
	if page.ContributionVersion == 0 {
		return nil
	}
	var ids []string
	for _, ref := range page.SourceRefs {
		if id, _ := types.ParseWikiSourceRef(ref); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return r.db.WithContext(ctx).Table("wiki_page_contributions c").Select("c.*").Joins("JOIN knowledges k ON k.id=c.knowledge_id AND k.knowledge_base_id=c.knowledge_base_id AND k.deleted_at IS NULL AND NOT k.version_stage AND k.enable_status='enabled'").Where("c.knowledge_base_id=? AND c.page_id=? AND c.knowledge_id IN ?", page.KnowledgeBaseID, page.ID, ids).Order("c.knowledge_id").Scan(&page.Contributions).Error
}
func (r *wikiPageRepository) DeleteWikiSnapshot(ctx context.Context, page *types.WikiPage) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkWikiPageWriteSnapshot(tx.WithContext(types.WithWikiPageWriteSnapshot(ctx, page)), page); err != nil {
			return err
		}
		res := tx.Where("knowledge_base_id=? AND id=? AND version=? AND contribution_version=?", page.KnowledgeBaseID, page.ID, page.Version, page.ContributionVersion).Delete(&types.WikiPage{})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return ErrWikiPageConflict
		}
		if page.ContributionVersion > 0 {
			if err := tx.Where("page_id=?", page.ID).Delete(&types.WikiPageContribution{}).Error; err != nil {
				return err
			}
		}
		links := NewWikiPageRepository(tx)
		for _, target := range page.OutLinks {
			if err := links.RemoveInLink(ctx, page.KnowledgeBaseID, target, page.Slug); err != nil {
				return err
			}
		}
		return nil
	})
}
