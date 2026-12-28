package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	filesvc "github.com/somnifex/wekbgo/internal/application/service/file"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func recoverySQLite(t *testing.T) *gorm.DB {
	t.Helper()
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "recovery.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, closeDB()) })
	require.NoError(t, db.Exec(`INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id)
 VALUES('kb','test','e','s'),('elsewhere','other','e','s');
 INSERT INTO knowledges(id,knowledge_base_id,type,title,source,parse_status,enable_status,pending_subtasks_count)
 VALUES('doc','kb','file','title','file','finalizing','enabled',1);
 INSERT INTO chunks(id,knowledge_base_id,knowledge_id,chunk_type,content,chunk_index,start_at,end_at,seq_id,is_enabled)
 VALUES('old','kb','doc','text','潮汐',0,0,2,1,true);`).Error)
	require.NoError(t, db.Model(&types.KnowledgeBase{}).Where("id IN ?", []string{"kb", "elsewhere"}).Updates(map[string]any{
		"extract_config":    types.ExtractConfig{Enabled: true},
		"indexing_strategy": types.IndexingStrategy{GraphEnabled: true, WikiEnabled: true},
	}).Error)
	return db
}

type deleteAttemptInspector struct {
	interfaces.TaskInspector
	limits map[string]types.DocumentTaskLimit
}

func (i *deleteAttemptInspector) CancelTasksBeforeAttempts(_ context.Context, limits map[string]types.DocumentTaskLimit) (int, int, error) {
	i.limits = limits
	return 0, 0, nil
}

func TestDeleteStopsAtChangedDocument(t *testing.T) {
	db := recoverySQLite(t)
	ctx := t.Context()
	require.NoError(t, db.Exec(`INSERT INTO knowledges(id,knowledge_base_id,type,title,source,parse_status,enable_status)
 VALUES('b','kb','file','B','file','processing','enabled'),('c','kb','file','C','file','pending','enabled')`).Error)
	inspector := &deleteAttemptInspector{}
	svc := knowledgeService{db: db, taskInspector: inspector}
	plan := &knowledgeDeletePlan{ctx: ctx, ids: []string{"doc", "b", "c"}}
	tracker := NewSpanTracker(repository.NewKnowledgeSpanRepository(db))
	for _, id := range plan.ids {
		_, _, err := tracker.OpenAttempt(ctx, id, "")
		require.NoError(t, err)
		var k types.Knowledge
		require.NoError(t, db.Where("id=?", id).Take(&k).Error)
		plan.knowledge = append(plan.knowledge, &k)
	}
	require.NoError(t, db.Exec("UPDATE knowledges SET parse_status='completed' WHERE id='b'").Error)
	require.Error(t, svc.executeKnowledgeDelete(plan, false))
	require.Equal(t, map[string]types.DocumentTaskLimit{"doc": {KnowledgeBaseID: "kb", Before: 2}}, inspector.limits)
	for id, status := range map[string]string{"doc": "deleting", "b": "completed", "c": "pending"} {
		var k types.Knowledge
		require.NoError(t, db.Where("id=?", id).Take(&k).Error)
		require.Equal(t, status, k.ParseStatus)
	}
}

type recoveryChat interface{ chat.Chat }
type graphResponse struct {
	recoveryChat
	onExtract func()
	calls     int
}

func (m *graphResponse) Chat(context.Context, []chat.Message, *chat.ChatOptions) (*types.ChatResponse, error) {
	m.calls++
	if m.onExtract != nil {
		m.onExtract()
	}
	return &types.ChatResponse{Content: `[{"entity":"潮汐"}]`}, nil
}

type graphModels struct {
	interfaces.ModelService
	model chat.Chat
}

func (m graphModels) GetChatModel(context.Context, string) (chat.Chat, error) { return m.model, nil }

type graphReceipt struct {
	interfaces.RetrieveGraphRepository
	sources []string
}

func (r *graphReceipt) AddGraph(_ context.Context, _ types.NameSpace, data []*types.GraphData) error {
	for _, g := range data {
		for _, n := range g.Node {
			r.sources = append(r.sources, n.Chunks...)
		}
	}
	return nil
}

type graphReads struct {
	interfaces.ChunkRepository
	reads           int
	secondReadError error
}

func (r *graphReads) GetChunkByID(ctx context.Context, id string) (*types.Chunk, error) {
	r.reads++
	if r.reads == 2 && r.secondReadError != nil {
		return nil, r.secondReadError
	}
	return r.ChunkRepository.GetChunkByID(ctx, id)
}

func TestGraphRecoverySQLite(t *testing.T) {
	for _, scenario := range []string{"deleted", "legacy", "missing", "replace", "new attempt", "retry"} {
		t.Run(scenario, func(t *testing.T) {
			db := recoverySQLite(t)
			ctx := t.Context()
			chunks := &graphReads{ChunkRepository: repository.NewChunkRepository(db)}
			model := &graphResponse{}
			graph := &graphReceipt{}
			svc := ChunkExtractService{
				db: db, modelService: graphModels{model: model}, graphEngine: graph,
				template: &types.PromptTemplateStructured{}, chunkRepo: chunks,
				knowledgeRepo:     repository.NewKnowledgeRepository(db),
				knowledgeBaseRepo: repository.NewKnowledgeBaseRepository(db),
			}
			msg := types.ExtractChunkPayload{KnowledgeID: "doc", KnowledgeBaseID: "kb", ChunkID: "old", ModelID: "s"}
			checkPending := func(n int) {
				t.Helper()
				doc, err := svc.knowledgeRepo.GetKnowledgeByIDOnly(ctx, "doc")
				require.NoError(t, err)
				require.Equal(t, n, doc.PendingSubtasksCount)
				if n == 0 {
					require.Equal(t, types.ParseStatusCompleted, doc.ParseStatus)
				} else {
					require.Equal(t, types.ParseStatusFinalizing, doc.ParseStatus)
				}
			}
			switch scenario {
			case "deleted":
				require.NoError(t, db.Where("id=?", "doc").Delete(&types.Knowledge{}).Error)
			case "legacy":
				msg.KnowledgeID = ""
			case "missing":
				require.NoError(t, chunks.DeleteChunk(ctx, "old"))
			case "replace":
				model.onExtract = func() {
					snapshot := versionSnapshot{Chunks: []types.Chunk{{
						ID: "new", KnowledgeID: "doc", KnowledgeBaseID: "kb",
						ChunkType: "text", Content: "新潮汐", IsEnabled: true,
					}}}
					require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return swapDocumentChunks(tx, "kb", []string{"doc"}, snapshot) }))
				}
			case "new attempt":
				model.onExtract = func() {
					_, attempt, err := NewSpanTracker(repository.NewKnowledgeSpanRepository(db)).OpenAttempt(ctx, "doc", "")
					require.NoError(t, err)
					require.Positive(t, attempt)
					require.NoError(t, db.Model(&types.Knowledge{}).Where("id=?", "doc").Update("pending_subtasks_count", 2).Error)
				}
			case "retry":
				chunks.secondReadError = errors.New("temporary read failure")
			}
			raw, err := json.Marshal(msg)
			require.NoError(t, err)
			task := asynq.NewTask(types.TypeChunkExtract, raw)
			if scenario == "retry" {
				require.ErrorIs(t, svc.Handle(ctx, task), chunks.secondReadError)
				require.Empty(t, graph.sources)
				checkPending(1)
			}
			require.NoError(t, svc.Handle(ctx, task))
			switch scenario {
			case "deleted":
				require.Zero(t, chunks.reads)
			case "legacy":
				require.Equal(t, []string{"old"}, graph.sources)
				checkPending(1)
			case "missing":
				require.Zero(t, model.calls)
				checkPending(0)
			case "replace":
				require.Equal(t, 1, model.calls)
				require.Empty(t, graph.sources)
				checkPending(0)
			case "new attempt":
				require.Equal(t, 1, model.calls)
				require.Empty(t, graph.sources)
				checkPending(2)
			case "retry":
				require.Equal(t, 2, model.calls)
				require.Equal(t, []string{"old"}, graph.sources)
				checkPending(0)
			}
		})
	}
}

// Read the old file via the actual local storage implementation, then switch
// the backing document before the worker gets a chance to persist its hash.
type replacementFile struct {
	interfaces.FileService
	replace func()
}

func (f *replacementFile) GetFile(ctx context.Context, path string) (io.ReadCloser, error) {
	r, err := f.FileService.GetFile(ctx, path)
	if err == nil && f.replace != nil {
		f.replace()
		f.replace = nil
	}
	return r, err
}

func TestMaintenanceRecoverySQLite(t *testing.T) {
	db := recoverySQLite(t)
	ctx := t.Context()
	fs := &replacementFile{FileService: filesvc.NewLocalFileService(t.TempDir(), "")}
	old, err := fs.SaveBytes(ctx, []byte("old"), "old.txt", false)
	require.NoError(t, err)
	next, err := fs.SaveBytes(ctx, []byte("new"), "new.txt", false)
	require.NoError(t, err)
	kb := &types.KnowledgeBase{ID: "kb", StorageBackendID: ptrStorageBackendID("store")}
	svc := knowledgeService{
		db: db, kbService: updateKBStub{kb: kb},
		storageResolver: &knowledgeStorageResolver{services: map[string]interfaces.FileService{"store": fs}},
	}
	require.NoError(t, db.Exec("UPDATE knowledges SET parse_status='completed', file_size=3, file_path=? WHERE id='doc'", old).Error)
	fs.replace = func() { require.NoError(t, db.Exec("UPDATE knowledges SET file_path=? WHERE id='doc'", next).Error) }
	due := time.Now().UTC().Add(-time.Minute)
	expire := func() {
		require.NoError(t, db.Exec("UPDATE knowledge_document_features SET hash_retry_at=? WHERE knowledge_id='doc'", due).Error)
	}
	expire()
	svc.backfillOriginalHashes(ctx)
	doc, err := repository.NewKnowledgeRepository(db).GetKnowledgeByIDOnly(ctx, "doc")
	require.NoError(t, err)
	require.Equal(t, next, doc.FilePath)
	require.Nil(t, doc.SourceFileHash)
	expire()
	svc.backfillOriginalHashes(ctx)
	doc, err = repository.NewKnowledgeRepository(db).GetKnowledgeByIDOnly(ctx, "doc")
	require.NoError(t, err)
	require.NotNil(t, doc.SourceFileHash)
	require.Equal(t, "22af645d1859cb5ca6da0c484f1f37ea", *doc.SourceFileHash)

	// An interrupted maintenance worker leaves a lease. An active chunk blocks
	// cleanup, and the job may only be retried after the next deadline.
	require.NoError(t, db.Exec(`INSERT INTO knowledge_version_maintenance(id,knowledge_base_id,knowledge_id,dimension,kb_type,chunk_ids,next_run_at)
 VALUES('job','kb','doc',0,'document','["old"]',?)`, due).Error)
	svc.recoverVersionMaintenance(ctx)
	var lease struct{ NextRunAt time.Time }
	require.NoError(t, db.Table("knowledge_version_maintenance").Where("id='job'").Take(&lease).Error)
	require.True(t, lease.NextRunAt.After(time.Now().UTC()))
	require.NoError(t, db.Exec("UPDATE knowledge_version_maintenance SET chunk_ids='[]' WHERE id='job'").Error)
	count := func(n int64) {
		t.Helper()
		var rows int64
		require.NoError(t, db.Table("knowledge_version_maintenance").Where("id='job'").Count(&rows).Error)
		require.Equal(t, n, rows)
	}
	svc.recoverVersionMaintenance(ctx)
	count(1)
	require.NoError(t, db.Exec("UPDATE knowledge_version_maintenance SET next_run_at=? WHERE id='job'", due).Error)
	svc.recoverVersionMaintenance(ctx)
	count(0)
	chunks := repository.NewChunkRepository(db)
	require.NoError(t, chunks.DeleteChunks(ctx, nil))
	_, err = chunks.GetChunkByID(ctx, "old")
	require.NoError(t, err)
}

func TestWikiClaimsRecoverySQLite(t *testing.T) {
	db := recoverySQLite(t)
	ctx := t.Context()
	pending := repository.NewTaskPendingOpsRepository(db)
	require.NoError(t, pending.Enqueue(ctx, &types.TaskPendingOp{
		TaskType: wikiTaskType, Scope: wikiTaskScope, ScopeID: "kb", DedupKey: "doc",
		Op: WikiOpIngest, Payload: []byte(`{"op":"ingest","knowledge_id":"doc"}`), FailCount: wikiMaxFailRetries,
	}))
	cutoff := time.Now().UTC().Add(-time.Minute)
	type claimResult struct {
		rows []*types.TaskPendingOp
		err  error
	}
	results := make(chan claimResult, 2)
	start := make(chan struct{})
	for range 2 {
		go func() {
			<-start
			rows, err := pending.ClaimBatch(ctx, wikiTaskType, wikiTaskScope, "kb", 1, cutoff)
			results <- claimResult{rows, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	claimed := append(first.rows, second.rows...)
	require.Len(t, claimed, 1)
	svc := &wikiIngestService{pendingRepo: pending}
	work := func(rows []*types.TaskPendingOp) *wikiWork {
		t.Helper()
		ops, _ := svc.decodePendingRows(ctx, rows)
		w := newWikiRun(svc, ops).docs["doc"]
		require.NotNil(t, w)
		require.NoError(t, w.prepare(ctx, "kb", "zh"))
		return w
	}
	stale := work(claimed)
	require.NoError(t, db.Model(claimed[0]).Update("claimed_at", cutoff.Add(-time.Second)).Error)
	manual := pending.(interfaces.TaskPendingOpsKnowledgeClaimer)
	active, err := manual.ClaimKnowledge(ctx, wikiTaskType, wikiTaskScope, "kb", "doc", cutoff)
	require.NoError(t, err)
	require.Len(t, active, 1)
	require.Greater(t, active[0].ClaimEpoch, claimed[0].ClaimEpoch)
	require.ErrorIs(t, stale.settle(ctx, "kb", true), repository.ErrClaimLost)
	require.NoError(t, work(active).settle(ctx, "kb", true))
	var letters []types.TaskDeadLetter
	require.NoError(t, db.Find(&letters).Error)
	require.Len(t, letters, 1)
	require.Equal(t, "kb", letters[0].ScopeID)
	require.Equal(t, "doc", letters[0].RelatedID)
	q := &wikiRepairQueue{}
	progress := NewDocumentProgressService(db, q)
	for _, ids := range [][2]string{{"elsewhere", "doc"}, {"kb", "wrong"}} {
		n, err := progress.RetryWikiDocuments(ctx, ids[0], []string{ids[1]}, nil, nil)
		require.Error(t, err)
		require.Zero(t, n)
	}
	require.Zero(t, q.calls)
	n, err := progress.RetryWikiDocuments(ctx, "kb", []string{"doc", "doc"}, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Equal(t, 1, q.calls)
	retry, err := pending.ClaimBatch(ctx, wikiTaskType, wikiTaskScope, "kb", 1, cutoff)
	require.NoError(t, err)
	require.Len(t, retry, 1)
	require.Equal(t, "doc", retry[0].DedupKey)
	require.NotEqual(t, active[0].ID, retry[0].ID)
	require.True(t, work(retry).op.ManualRetry)
}

func TestQuestionModelFailureRecorded(t *testing.T) {
	for _, tc := range []struct {
		span   string
		chunks []string
	}{
		{"postprocess.question", nil},
		{"postprocess.question.batch[0]", []string{"old"}},
	} {
		t.Run(tc.span, func(t *testing.T) {
			db := recoverySQLite(t)
			ctx := t.Context()
			tracker := NewSpanTracker(repository.NewKnowledgeSpanRepository(db))
			_, attempt, err := tracker.OpenAttempt(ctx, "doc", "")
			require.NoError(t, err)
			require.NotNil(t, tracker.BeginStage(ctx, "doc", attempt, types.StagePostProcess, nil))
			kb := &types.KnowledgeBase{ID: "kb", QuestionGenerationConfig: &types.QuestionGenerationConfig{
				Enabled: true, ModelID: "embedding",
			}}
			svc := &knowledgeService{
				db: db, repo: repository.NewKnowledgeRepository(db), spanTracker: tracker,
				config:       &config.Config{Conversation: &config.ConversationConfig{GenerateQuestionsPrompt: "test"}},
				kbService:    updateKBStub{kb: kb},
				chunkService: &chunkService{chunkRepository: repository.NewChunkRepository(db)},
				modelService: settingsModels{},
			}
			data, err := json.Marshal(types.QuestionGenerationPayload{
				KnowledgeID: "doc", KnowledgeBaseID: "kb", Attempt: attempt, ChunkIDs: tc.chunks,
			})
			require.NoError(t, err)
			err = svc.ProcessQuestionGeneration(ctx, asynq.NewTask(types.TypeQuestionGeneration, data))
			require.ErrorContains(t, err, "active chat model")
			var span types.KnowledgeProcessingSpan
			require.NoError(t, db.Where("knowledge_id=? AND attempt=? AND name=?", "doc", attempt, tc.span).Take(&span).Error)
			require.Equal(t, types.SpanStatusFailed, span.Status)
			require.Equal(t, "QUESTION_FAILED", span.ErrorCode)
			require.Contains(t, span.ErrorMessage, "active chat model")
		})
	}
}
