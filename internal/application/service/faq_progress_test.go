package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/hibiken/asynq"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
)

func TestFAQImportSummary(t *testing.T) {
	p := &types.FAQImportProgress{ValidEntryIndices: []int{0, 1, 2, 3}, SuccessEntries: make([]types.FAQSuccessEntry, 3), FailedCount: 1, PartialFailedCount: 1, MergedCount: 1}
	summarizeFAQImport(p, 5)
	require.Equal(t, 2, p.SuccessCount)
	require.Equal(t, 1, p.AddedCount)
	require.Equal(t, 1, p.SkippedCount)
	p.DryRun = true
	summarizeFAQImport(p, 5)
	require.Equal(t, 3, p.SuccessCount)
	require.Zero(t, p.SkippedCount)
}

type faqProgressRepository struct {
	interfaces.KnowledgeRepository
	doc *types.Knowledge
}

func (r *faqProgressRepository) GetKnowledgeByID(context.Context, string) (*types.Knowledge, error) {
	return r.doc, nil
}

func TestFAQImportPublishedResult(t *testing.T) {
	ctx := context.Background()
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			doc := &types.Knowledge{ID: "doc", KnowledgeBaseID: "kb", Type: types.KnowledgeTypeFAQ}
			s := &knowledgeService{repo: &faqProgressRepository{doc: doc}}
			if backend == "redis" {
				server := miniredis.RunT(t)
				s.redisClient = redis.NewClient(&redis.Options{Addr: server.Addr()})
				t.Cleanup(func() { s.redisClient.Close() })
			}
			owner := &runningFAQImportInfo{TaskID: "task", EnqueuedAt: 100, InstanceID: "new"}
			require.NoError(t, s.setRunningFAQImportInfo(ctx, "kb", owner))
			progress := &types.FAQImportProgress{TaskID: "task", KBID: "kb", KnowledgeID: "doc", InstanceID: "new", EnqueuedAt: 100, Status: types.FAQImportStatusCompleted}
			require.NoError(t, s.saveFAQImportProgress(ctx, progress))
			result := &types.FAQImportResult{TaskID: "task", InstanceID: "new", EnqueuedAt: 100, ImportMode: "replace", ImportedAt: time.Now().UTC(), DisplayStatus: "close"}
			result.SuccessCount, result.FailedEntriesURL = 12, "failed.csv"
			require.NoError(t, doc.SetLastFAQImportResult(result))
			got, err := s.GetFAQImportProgress(ctx, "task")
			require.NoError(t, err)
			require.Equal(t, result.ImportMode, got.ImportMode)
			require.Equal(t, result.ImportedAt, got.ImportedAt)
			require.Equal(t, result.DisplayStatus, got.DisplayStatus)
			require.Equal(t, 12, got.SuccessCount)
			require.Equal(t, result.FailedEntriesURL, got.FailedEntriesURL)
			preview := *progress
			preview.DryRun = true
			preview.SuccessCount = 2
			require.NoError(t, s.saveFAQImportProgress(ctx, &preview))
			got, err = s.GetFAQImportProgress(ctx, "task")
			require.NoError(t, err)
			require.True(t, got.DryRun)
			require.Equal(t, 2, got.SuccessCount)
			require.Empty(t, got.FailedEntriesURL)
			require.Empty(t, got.DisplayStatus)
			require.NoError(t, s.saveFAQImportProgress(ctx, progress))
			result.InstanceID = "another"
			require.NoError(t, doc.SetLastFAQImportResult(result))
			got, err = s.GetFAQImportProgress(ctx, "task")
			require.NoError(t, err)
			require.Empty(t, got.ImportMode)
			require.Zero(t, got.ImportedAt)
			require.Empty(t, got.DisplayStatus)
		})
	}
}

func TestFAQImportOwnerAndLostProgress(t *testing.T) {
	for _, backend := range []string{"memory", "redis"} {
		t.Run(backend, func(t *testing.T) {
			ctx := context.Background()
			s := &knowledgeService{}
			if backend == "redis" {
				server := miniredis.RunT(t)
				s.redisClient = redis.NewClient(&redis.Options{Addr: server.Addr()})
				t.Cleanup(func() { s.redisClient.Close() })
			}
			owner := &runningFAQImportInfo{TaskID: "task", EnqueuedAt: 100, InstanceID: "new"}
			require.NoError(t, s.setRunningFAQImportInfo(ctx, "kb", owner))
			p := &types.FAQImportPayload{TaskID: "task", KBID: "kb", KnowledgeID: "doc", EnqueuedAt: 100, InstanceID: "old", DryRun: true, EntryCount: 20}
			failure := errors.New("load failed")
			require.ErrorIs(t, s.failFAQProgress(ctx, p, failure, "读取失败"), asynq.SkipRetry)
			require.NoError(t, s.clearRunningFAQImportInfoIfMatches(ctx, "kb", "task", "old", 100))
			got, err := s.getRunningFAQImportInfo(ctx, "kb")
			require.NoError(t, err)
			require.Equal(t, owner, got)
			p.InstanceID = "new"
			require.NoError(t, s.failFAQProgress(ctx, p, failure, "读取失败"))
			progress, err := s.GetFAQImportProgress(ctx, "task")
			require.NoError(t, err)
			require.True(t, faqProgressMatches(progress, p))
			require.Equal(t, types.FAQImportStatusFailed, progress.Status)
			require.Equal(t, 20, progress.Total)
			got, err = s.getRunningFAQImportInfo(ctx, "kb")
			require.NoError(t, err)
			require.Nil(t, got)

			legacy := &runningFAQImportInfo{TaskID: "legacy"}
			require.NoError(t, s.setRunningFAQImportInfo(ctx, "legacy-kb", legacy))
			legacyProgress := &types.FAQImportProgress{TaskID: legacy.TaskID, KBID: "legacy-kb"}
			require.ErrorIs(t, s.saveFAQImportProgress(ctx, legacyProgress), asynq.SkipRetry)
			require.NoError(t, s.clearRunningFAQImportInfoIfMatches(ctx, "legacy-kb", legacy.TaskID, "", 0))
			got, err = s.getRunningFAQImportInfo(ctx, "legacy-kb")
			require.NoError(t, err)
			require.Equal(t, legacy, got)

			legacyProgress.KBID = "dated-kb"
			require.NoError(t, s.setRunningFAQImportInfo(ctx, "dated-kb", &runningFAQImportInfo{TaskID: legacy.TaskID, EnqueuedAt: 101}))
			legacyProgress.EnqueuedAt = 100
			require.ErrorIs(t, s.saveFAQImportProgress(ctx, legacyProgress), asynq.SkipRetry)
			legacyProgress.EnqueuedAt = 101
			require.NoError(t, s.saveFAQImportProgress(ctx, legacyProgress))
			require.NoError(t, s.clearRunningFAQImportInfoIfMatches(ctx, "dated-kb", legacy.TaskID, "", 101))
			got, err = s.getRunningFAQImportInfo(ctx, "dated-kb")
			require.NoError(t, err)
			require.Nil(t, got)
		})
	}
}
