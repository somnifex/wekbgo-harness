package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDocumentPublicationAndClaims(t *testing.T) {
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "publish.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	kb := &types.KnowledgeBase{ID: uuid.NewString(), Type: "document"}
	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES (?, 'test','','')", kb.ID).Error)
	require.NoError(t, db.Where("id=?", kb.ID).Take(kb).Error)
	k := &types.Knowledge{ID: uuid.NewString(), KnowledgeBaseID: kb.ID, Title: "doc", Type: "file", FilePath: "doc.txt", FileType: "txt", ParseStatus: types.ParseStatusProcessing, EnableStatus: "enabled"}
	require.NoError(t, db.Create(k).Error)
	s := &knowledgeService{db: db}
	ctx := context.Background()
	tracker := NewSpanTracker(repository.NewKnowledgeSpanRepository(db))
	_, attempt, err := tracker.OpenAttempt(ctx, k.ID, "")
	require.NoError(t, err)
	require.Positive(t, attempt)
	// Stage transitions must be visible to cleanup without changing the
	// document revision that a concurrent summary writer captured.
	var before, after types.Knowledge
	require.NoError(t, db.First(&before, "id = ?", k.ID).Error)
	span := tracker.BeginStage(ctx, k.ID, attempt, types.StagePostProcess, nil)
	require.NotNil(t, span)
	tracker.EndSpan(ctx, span, nil)
	require.NoError(t, db.First(&after, "id = ?", k.ID).Error)
	require.True(t, before.UpdatedAt.Equal(after.UpdatedAt))
	housekeeping := HousekeepingService{db: db}
	stuck, beats := housekeeping.filterByLastSpanActivity(ctx, []types.Knowledge{after}, time.Now().Add(-time.Minute))
	require.Empty(t, stuck)
	require.Contains(t, beats, k.ID)
	ctx = withAttempt(ctx, attempt)
	original := &types.Chunk{ID: uuid.NewString(), KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, Content: "original", ChunkType: "text"}
	require.NoError(t, types.AssignChunkSeqIDs(db, []*types.Chunk{original}))
	require.NoError(t, db.Create(original).Error)
	fresh := *original
	fresh.Content = "updated"
	stage, err := s.stageParse(ctx, kb, k, []*types.Chunk{&fresh}, nil, nil)
	require.NoError(t, err)
	require.NotEqual(t, original.ID, fresh.ID)
	require.NoError(t, db.Model(original).Update("content_revision", 2).Error)
	require.Error(t, s.publishParse(ctx, kb, k, stage, nil, ProcessChunksOptions{}))
	var live types.Chunk
	require.NoError(t, db.Where("knowledge_id=?", k.ID).Take(&live).Error)
	require.Equal(t, original.ID, live.ID)
	stage, err = s.stageParse(ctx, kb, k, []*types.Chunk{&fresh}, nil, nil)
	require.NoError(t, err)
	opts := ProcessChunksOptions{EnableMultimodel: true, StoredImages: []docparser.StoredImage{{ServingURL: "a"}, {ServingURL: "b"}}}
	require.NoError(t, s.publishParse(ctx, kb, k, stage, nil, opts))
	var rows []types.TaskPendingOp
	require.NoError(t, db.Where("scope_id=?", k.ID).Order("id").Find(&rows).Error)
	require.Len(t, rows, 3)
	require.Equal(t, "waiting", rows[0].Op)
	for i := 1; i <= 2; i++ {
		item := rows[i]
		var p types.ImageMultimodalPayload
		require.NoError(t, json.Unmarshal(item.Payload, &p))
		require.NoError(t, db.Model(&item).Updates(map[string]any{"op": "sent", "claim_epoch": 2, "claimed_at": time.Now().UTC()}).Error)
		claim := types.DocumentClaim{PendingOpID: item.ID, ClaimEpoch: 1}
		stale, _, err := claimDocumentWork(ctx, db, claim, item.TaskType, k.ID, kb.ID, attempt, &p)
		require.NoError(t, err)
		require.Nil(t, stale)
		claim.ClaimEpoch = 2
		row, stop, err := claimDocumentWork(ctx, db, claim, item.TaskType, k.ID, kb.ID, attempt, &p)
		require.NoError(t, err)
		require.NotNil(t, row)
		stop()
		var result error
		if i == 2 {
			images := ImageMultimodalService{db: db}
			ocr := &types.Chunk{ID: uuid.NewString(), KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, ChunkType: types.ChunkTypeImageOCR, Content: "OCR"}
			p.DocumentClaim = claim
			p.ClaimEpoch--
			require.ErrorIs(t, images.saveImageChunks(ctx, p, []*types.Chunk{ocr}), asynq.SkipRetry)
			p.ClaimEpoch++
			require.NoError(t, images.saveImageChunks(ctx, p, []*types.Chunk{ocr}))
			require.ErrorIs(t, images.saveImageChunks(ctx, p, []*types.Chunk{ocr}), repository.ErrClaimLost)
			var receipt types.TaskPendingOp
			require.NoError(t, db.First(&receipt, row.ID).Error)
			require.NoError(t, json.Unmarshal(receipt.Payload, &p))
			require.Equal(t, []string{ocr.ID}, p.ResultChunkIDs)
			result = asynq.SkipRetry
		}
		require.NoError(t, finishDocumentWork(ctx, db, row, result))
		require.Error(t, finishDocumentWork(ctx, db, row, result))
		var parent types.TaskPendingOp
		require.NoError(t, db.First(&parent, rows[0].ID).Error)
		require.Equal(t, []string{"", "waiting", "ready"}[i], parent.Op)
	}
	var doc types.Knowledge
	require.NoError(t, db.Where("id=?", k.ID).Take(&doc).Error)
	require.NoError(t, fresh.SetDocumentMetadata(&types.DocumentChunkMetadata{GeneratedQuestions: []types.GeneratedQuestion{{ID: "q", Question: "query"}}}))
	pending, err := s.saveQuestions(ctx, &doc, &fresh, attempt)
	require.NoError(t, err)
	require.Positive(t, pending)
	require.NoError(t, db.Model(&types.TaskPendingOp{}).Where("id=?", pending).Updates(map[string]any{"claim_epoch": 2, "claimed_at": time.Now().UTC().Add(-2 * documentLease)}).Error)
	s.completeQuestionIndex(ctx, []int64{pending})
	var repair types.TaskPendingOp
	require.NoError(t, db.First(&repair, pending).Error)
	require.NoError(t, db.Model(&fresh).Update("content_revision", fresh.ContentRevision+1).Error)
	fresh.ContentRevision--
	_, err = s.saveQuestions(ctx, &doc, &fresh, attempt)
	require.ErrorIs(t, err, ErrChunkRevisionConflict)
	s.recoverQuestionIndexes(ctx)
	var repairs int64
	require.NoError(t, db.Model(&types.TaskPendingOp{}).Where("op=?", questionIndexOp).Count(&repairs).Error)
	require.Zero(t, repairs)
	save := s.summaryWriter(ctx, &doc, attempt)
	doc.Description = "old"
	require.NoError(t, db.Model(k).Updates(map[string]any{"description": "new", "pending_subtasks_count": 2}).Error)
	require.ErrorIs(t, save(), ErrSummaryRefreshStale)
	require.NoError(t, db.Where("id=?", k.ID).Take(&doc).Error)
	require.Equal(t, "new", doc.Description)
	require.EqualValues(t, 2, doc.PendingSubtasksCount)
	require.NoError(t, db.Model(k).Update("parse_status", types.ParseStatusFinalizing).Error)
	require.NoError(t, db.Where("id=?", k.ID).Take(&doc).Error)
	save = s.summaryWriter(ctx, &doc, attempt)
	doc.Description = "preserved"
	require.NoError(t, db.Model(k).Update("pending_subtasks_count", 1).Error)
	require.NoError(t, save())
	require.NoError(t, db.Model(k).Updates(map[string]any{"parse_status": types.ParseStatusProcessing, "description": "new"}).Error)
	post := KnowledgePostProcessService{db: db}
	p := types.KnowledgePostProcessPayload{KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, RefreshReferencesOnly: true, Attempt: attempt}
	require.NoError(t, db.Model(k).Update("summary_status", types.SummaryStatusCompleted).Error)
	ok, err := post.startEnrichment(ctx, p, 0, false, false)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = post.startEnrichment(ctx, p, 1, true, false)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, db.Where("id=?", k.ID).Take(&doc).Error)
	require.Equal(t, types.SummaryStatusCompleted, doc.SummaryStatus)
	require.Equal(t, "new", doc.Description)
	next := doc
	next.ParseStatus = types.ParseStatusPending
	n, err := s.beginReparse(ctx, kb, &doc, &next)
	require.NoError(t, err)
	require.Greater(t, n, attempt)
	s.markKnowledgeEnqueueFailed(ctx, &next)
	require.Equal(t, types.ParseStatusPending, next.ParseStatus)
	for _, old := range []int{0, attempt} {
		claimed, err := s.claimParse(ctx, &next, old)
		require.NoError(t, err)
		require.False(t, claimed)
	}
	claimed, err := s.claimParse(ctx, &next, n)
	require.NoError(t, err)
	require.True(t, claimed)
	p.Attempt, p.RefreshReferencesOnly = n, false
	kb.SummaryModelID, kb.EmbeddingModelID = "model", "embedding"
	kb.IndexingStrategy.VectorEnabled = true
	k.FileType = "csv"
	work, err := prepareEnrichment(ctx, p, true, 3, []*types.Chunk{&fresh}, []*types.Chunk{&fresh}, kb, k)
	require.NoError(t, err)
	require.Len(t, work, 4)
	require.Equal(t, types.TypeDataTableSummary, work[0].TaskType)
	ok, err = post.startEnrichment(ctx, p, len(work), false, true, work...)
	require.NoError(t, err)
	require.True(t, ok)
	for i, item := range work {
		require.Positive(t, item.ID)
		require.NoError(t, db.Model(&item).Updates(map[string]any{"claim_epoch": 1, "op": "sent", "claimed_at": time.Now().UTC()}).Error)
		row, stop, err := claimDocumentWork(ctx, db, types.DocumentClaim{PendingOpID: item.ID, ClaimEpoch: 1}, item.TaskType, k.ID, kb.ID, n, nil)
		require.NoError(t, err)
		require.NotNil(t, row)
		stop()
		if item.TaskType == types.TypeDataTableSummary {
			var current types.Knowledge
			require.NoError(t, db.Take(&current, "id=?", k.ID).Error)
			var base types.KnowledgeBase
			require.NoError(t, db.Take(&base, "id=?", kb.ID).Error)
			resources := &extractionResources{knowledge: &current, knowledgeBase: &base}
			tables := &DataTableSummaryService{db: db}
			pair := tables.buildChunks(resources, "table", "column")
			stage, err := stageChunkIndexes(db, &base, k.ID, 768, []string{pair[0].ID, pair[1].ID})
			require.NoError(t, err)
			old := *row
			old.ClaimEpoch--
			require.ErrorIs(t, tables.publishTable(ctx, resources, n, &old, stage, pair), repository.ErrClaimLost)
			require.NoError(t, tables.publishTable(ctx, resources, n, row, stage, pair))
			require.Error(t, tables.publishTable(ctx, resources, n, row, stage, pair))
			var count int64
			require.NoError(t, db.Model(&types.Chunk{}).Where("knowledge_id=? AND chunk_type IN ?", k.ID, []types.ChunkType{types.ChunkTypeTableSummary, types.ChunkTypeTableColumn}).Count(&count).Error)
			require.EqualValues(t, 2, count)
		} else {
			require.NoError(t, finishDocumentWork(ctx, db, row, nil))
		}
		require.Error(t, finishDocumentWork(ctx, db, row, nil))
		require.NoError(t, db.Where("id=?", k.ID).Take(&next).Error)
		require.Equal(t, len(work)-i-1, next.PendingSubtasksCount)
	}
	require.Equal(t, types.ParseStatusCompleted, next.ParseStatus)
	_, err = s.stopDocument(ctx, &next, map[string]any{"parse_status": types.ParseStatusCancelled})
	require.NoError(t, err)
	claimed, err = s.claimParse(ctx, &next, n)
	require.NoError(t, err)
	require.False(t, claimed)
}

func TestQuestionCountAndFAQOwnership(t *testing.T) {
	for in, want := range map[int]int{0: 3, 1: 1, 2: 2, 11: 10} {
		require.Equal(t, want, effectiveQuestionCount(in))
	}
	owner := &runningFAQImportInfo{TaskID: "task", EnqueuedAt: 10}
	require.False(t, runningFAQImportInfoMatches(owner, "task", "", 0))
	require.True(t, runningFAQImportInfoMatches(owner, "task", "", 10))
	owner.InstanceID = "old"
	require.False(t, runningFAQImportInfoMatches(owner, "task", "new", 10))
}

func TestTableEnrichmentEligibility(t *testing.T) {
	for _, tc := range []struct {
		name, ext                                     string
		stage, refresh, disabled, noChat, noEmbedding bool
		want                                          int
	}{
		{name: "csv", ext: "CSV", want: 1}, {name: "xlsx", ext: "xlsx", want: 1},
		{name: "xls", ext: "xls", want: 1}, {name: "filename", want: 1},
		{name: "stage", stage: true}, {name: "references", refresh: true},
		{name: "no index", disabled: true}, {name: "no chat", noChat: true},
		{name: "no embedding", noEmbedding: true}, {name: "text", ext: "txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kb := &types.KnowledgeBase{SummaryModelID: "chat", EmbeddingModelID: "embed"}
			kb.IndexingStrategy.VectorEnabled = !tc.disabled
			if tc.noChat {
				kb.SummaryModelID = ""
			}
			if tc.noEmbedding {
				kb.EmbeddingModelID = ""
			}
			p := types.KnowledgePostProcessPayload{RefreshReferencesOnly: tc.refresh, KnowledgeID: "doc", KnowledgeBaseID: "kb", Attempt: 2}
			doc := &types.Knowledge{FileType: tc.ext, FileName: "table.CSV", VersionStage: tc.stage}
			work, err := prepareEnrichment(t.Context(), p, false, 0, nil, nil, kb, doc)
			require.NoError(t, err)
			require.Len(t, work, tc.want)
			if tc.want == 1 {
				require.Equal(t, types.TypeDataTableSummary, work[0].TaskType)
				var data DataTableSummaryPayload
				require.NoError(t, json.Unmarshal(work[0].Payload, &data))
				require.Equal(t, p.Attempt, data.Attempt)
				require.Equal(t, p.KnowledgeID, data.KnowledgeID)
				require.Equal(t, p.KnowledgeBaseID, data.KnowledgeBaseID)
			}
		})
	}
}
