package service

import (
	"context"
	"errors"

	repo "github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

type wikiFinalizeKey struct{}
type wikiFinalizeClaim struct {
	store   wikiStore
	rows    []*types.TaskPendingOp
	changes []*types.TaskPendingOp
	done    bool
}

func (b *wikiFinalizeClaim) reserve(ctx context.Context) error {
	if len(b.changes) == 0 {
		return errWikiBudget
	}
	err := b.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		for _, r := range b.changes {
			if r.FailCount >= 3 {
				return errWikiBudget
			}
			result := repo.ClaimedPendingOp(tx, r).Where("fail_count=?", r.FailCount).Update("fail_count", gorm.Expr("fail_count+1"))
			if err := repo.CheckClaimUpdate(result); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, r := range b.changes {
		r.FailCount++
	}
	return nil
}
func (b *wikiFinalizeClaim) finish(ctx context.Context, release func(*types.TaskPendingOp) bool) error {
	if b.done {
		return nil
	}
	err := b.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		for _, r := range b.rows {
			q := repo.ClaimedPendingOp(tx, r)
			var result *gorm.DB
			if release != nil && release(r) {
				result = q.Update("claimed_at", nil)
			} else {
				result = q.Delete(&types.TaskPendingOp{})
			}
			if err := repo.CheckClaimUpdate(result); err != nil {
				return err
			}
		}
		return nil
	})
	b.done = err == nil
	return err
}
func (b *wikiFinalizeClaim) release(ctx context.Context) error {
	if b.done {
		return nil
	}
	cleanup, cancel := wikiIngestCleanupContext(ctx)
	defer cancel()
	err := b.finish(cleanup, func(*types.TaskPendingOp) bool { return true })
	if errors.Is(err, repo.ErrClaimLost) {
		return nil
	}
	return err
}
