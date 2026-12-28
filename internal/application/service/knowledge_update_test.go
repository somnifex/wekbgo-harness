package service

import (
	"context"
	"errors"
	"github.com/somnifex/wekbgo/internal/database"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	filesvc "github.com/somnifex/wekbgo/internal/application/service/file"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestDocumentDetectionThresholds(t *testing.T) {
	for _, n := range []int{0, 1, 80, 100, 101} {
		d := types.DocumentDetection{Mode: "quick", Threshold: &n}
		require.Equal(t, n > 0 && n <= 100, validateDetection(d) == nil)
		require.Equal(t, n > 0 && n <= 100, validateRegistryEntry(types.DocumentThresholdKey, float64(n)) == nil)
		require.Error(t, validateUpdateThreshold("faq", &n))
	}
	require.Error(t, validateRegistryEntry(types.DocumentThresholdKey, 80.5))
	require.Error(t, validateDetection(types.DocumentDetection{Mode: "invalid"}))
	require.NoError(t, validateDetection(types.DocumentDetection{Mode: "off"}))
}

func TestDocumentBodyAndCoverage(t *testing.T) {
	d := documentBody([]types.Chunk{{Content: "中文 A", ChunkType: "text", EndAt: 4}, {Content: "A+1", StartAt: 3, ChunkType: "text", ContentRevision: 1}, {Content: " \nOCR", ChunkType: "image_ocr"}})
	require.True(t, d.Edited)
	require.Equal(t, digestText("中文A+1OCR"), d.Hash)
	require.Empty(t, documentBody(nil).Hash)
	require.NotEqual(t, digestText("中文A-1OCR"), d.Hash)
	a := shingles("abcdefg hijk")
	require.Equal(t, 100.0, textSimilarity(a, a))
	require.Zero(t, textSimilarity(a, nil))
	vectors := [][]float32{{1, 0}, {0, 1}}
	src := documentText{Segments: []string{"甲", "乙"}, ChunkNumbers: []int{1, 2}}
	dst := documentText{Segments: []string{"甲"}, ChunkNumbers: []int{4}}
	m := matchBlocks(src, dst, vectors, vectors[:1])
	require.Equal(t, 50.0, m.Source)
	require.Equal(t, 100.0, m.Target)
	require.Equal(t, []blockPair{{Source: 0, Target: 0, Score: 100}}, m.Pairs)
	require.Empty(t, matchBlocks(dst, dst, vectors[:1], vectors[1:]).Pairs)
	require.Equal(t, 99, sampleIndex(23, 100))
	_, err := comparisonBlocks(src, dst, `[{"source":2,"target":0}]`)
	require.Error(t, err)
	require.Zero(t, cosine(nil, nil))
}

type updateKBStub struct {
	interfaces.KnowledgeBaseService
	kb *types.KnowledgeBase
}

func (s updateKBStub) GetKnowledgeBaseByID(context.Context, string) (*types.KnowledgeBase, error) {
	return s.kb, nil
}

// 在独立测试库事务中验证真实 SQL、快照和恢复。事务结束后不保留测试数据。
func TestPostgresDocumentUpdates(t *testing.T) {
	dsn := os.Getenv("WEKBGO_DOCUMENT_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("requires initialized disposable PostgreSQL")
	}
	database, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	conn, err := database.DB()
	require.NoError(t, err)
	defer conn.Close()
	checkDocumentUpdates(t, database)
}
func TestSQLiteDocumentUpdates(t *testing.T) {
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "versions.db"), false, true, &gorm.Config{})
	require.NoError(t, err)
	defer closeDB()
	checkDocumentUpdates(t, db)
}
func checkDocumentUpdates(t *testing.T, database *gorm.DB) {
	db := database.Begin()
	defer db.Rollback()
	kb := &types.KnowledgeBase{ID: uuid.NewString(), Type: "document"}
	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES (?, 'test','','')", kb.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO users(id,username,email,password_hash,is_system_admin) VALUES ('u','u','document-test@example.invalid','',true) ON CONFLICT DO NOTHING").Error)
	require.NoError(t, db.Exec("INSERT INTO kb_permissions(kb_id,revision) VALUES (?,1)", kb.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO kb_owners(kb_id,user_id) VALUES (?,'u')", kb.ID).Error)
	s := knowledgeService{db: db, kbService: updateKBStub{kb: kb}}
	ctx := access.WithPolicy(adminRepairContext(), access.PermissionStore{DB: db}, policy.ContentEdit)
	create := func(name, text string) *types.Knowledge {
		k := &types.Knowledge{ID: uuid.NewString(), KnowledgeBaseID: kb.ID, Title: name, FileName: name, Type: "file", FilePath: name, FileType: "txt", FileHash: name, ParseStatus: "completed", EnableStatus: "enabled"}
		require.NoError(t, db.Create(k).Error)
		chunk := types.Chunk{ID: uuid.NewString(), KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, Content: text, SourceContent: "original", ChunkType: "text", ContentRevision: 1, ContextHeader: "header"}
		if db.Dialector.Name() == "sqlite" {
			require.NoError(t, types.AssignChunkSeqIDs(db, []*types.Chunk{&chunk}))
		}
		require.NoError(t, db.Create(&chunk).Error)
		require.NoError(t, db.Create(&types.ChunkRevision{ID: uuid.NewString(), ChunkID: chunk.ID, KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, Revision: 1, Content: "previous"}).Error)
		return k
	}
	a := create("a.txt", "some document content here")
	b := create("b.txt", "some document content here")
	d := types.DocumentDetection{Mode: "quick", BatchID: "batch", KnowledgeIDs: []string{b.ID}}
	count, e := s.DetectDocuments(ctx, kb.ID, d)
	require.NoError(t, e)
	require.EqualValues(t, 1, count)
	n := 90
	kb.UpdateThreshold = &n
	_, threshold, e := s.detectionBatch(ctx, kb, d)
	require.NoError(t, e)
	require.Equal(t, 80, threshold)
	// 重放相同上传项不会二次入库，不同上传项即使并发进入持久化也会复核原件。
	job := &detectionTask{ID: uuid.NewString(), KnowledgeBaseID: kb.ID, ItemKey: "dup", FileName: a.FileName, FileType: a.FileType, FileHash: a.FileHash, Threshold: 80, Mode: "off"}
	job.BatchID, _, e = s.detectionBatch(ctx, kb, d)
	require.NoError(t, e)
	for range 2 {
		duplicate, e := s.createWithDetection(ctx, nil, job)
		require.Error(t, e)
		require.NotNil(t, duplicate)
		require.Equal(t, a.ID, duplicate.ID)
	}
	var duplicates int64
	require.NoError(t, db.Table("knowledge_update_items").Where("task_id=?", job.ID).Count(&duplicates).Error)
	require.EqualValues(t, 1, duplicates)
	var j detectionTask
	require.NoError(t, db.Where("knowledge_id=?", b.ID).Take(&j).Error)
	j.Status = "running"
	require.NoError(t, db.Model(&j).Update("status", j.Status).Error)
	require.NoError(t, s.detectFile(ctx, j))
	require.Error(t, lockDetection(db, j))
	list, e := s.ListDocumentUpdates(ctx, kb.ID, "pending", types.UpdateFilter{Query: "a.txt", Kind: "text"})
	require.NoError(t, e)
	require.EqualValues(t, 1, list.(map[string]any)["total"])
	data, e := s.CompareDocuments(ctx, kb.ID, b.ID, a.ID)
	require.NoError(t, e)
	rev := data.(map[string]any)["target_revision"].(string)
	require.NotContains(t, data, "blocks")
	require.NotContains(t, data, "source")
	require.NotContains(t, data, "target")
	require.Equal(t, false, list.(map[string]any)["items"].([]map[string]any)[0]["has_blocks"])
	var item struct {
		ID       string
		Revision int
	}
	require.NoError(t, db.Table("knowledge_update_items").Where("task_id=?", j.ID).Take(&item).Error)
	// 上传时的精确查重晚于手动检测完成，不能撤销同一修订的待审核结果。
	require.NoError(t, db.SavePoint("late_upload").Error)
	upload := j
	upload.ID, upload.ItemKey, upload.Mode = uuid.NewString(), "late-upload", "off"
	require.NoError(t, db.Create(&upload).Error)
	body, err := readDocument(db, b)
	require.NoError(t, err)
	require.NoError(t, saveMatches(db, upload, body, nil))
	var pendingCount int64
	require.NoError(t, db.Table("knowledge_update_items").Where("id=? AND status='pending' AND revision=?", item.ID, item.Revision).Count(&pendingCount).Error)
	require.EqualValues(t, 1, pendingCount)
	require.NoError(t, db.RollbackTo("late_upload").Error)
	// 即使旧记录带有匹配数据，普通模式和过期修订也不能展示分块。
	require.NoError(t, db.SavePoint("blocks").Error)
	require.NoError(t, db.Exec(`UPDATE knowledge_update_candidates SET block_pairs='[{"source":0,"target":0,"score":94}]',source_coverage=83,target_coverage=90 WHERE item_id=?`, item.ID).Error)
	for _, mode := range []string{"quick", "off", "deep"} {
		require.NoError(t, db.Model(&j).Update("mode", mode).Error)
		result, err := s.CompareDocuments(ctx, kb.ID, b.ID, a.ID)
		require.NoError(t, err)
		if mode != "deep" {
			require.NotContains(t, result, "blocks")
			continue
		}
		blocks := result.(map[string]any)["blocks"].([]types.DocumentBlock)
		require.Len(t, blocks, 1)
		require.Equal(t, 94.0, blocks[0].Similarity)
		require.Equal(t, "some document content here", blocks[0].Source)
	}
	require.NoError(t, db.Exec("UPDATE knowledge_update_candidates SET revision='stale' WHERE item_id=?", item.ID).Error)
	stale, e := s.CompareDocuments(ctx, kb.ID, b.ID, a.ID)
	require.NoError(t, e)
	require.NotContains(t, stale, "blocks")
	require.NoError(t, db.RollbackTo("blocks").Error)
	// 最高分为另一候选，记录必须与实际选择一致。
	alternative := create("other.txt", "unrelated document")
	require.NoError(t, db.Exec("UPDATE knowledge_update_candidates SET similarity=85 WHERE item_id=? AND knowledge_id=?", item.ID, a.ID).Error)
	require.NoError(t, db.Exec("INSERT INTO knowledge_update_candidates(item_id,knowledge_id,revision,similarity,pair_key) VALUES(?,?,?,99,'other')", item.ID, alternative.ID, mustDocumentRevision(t, db, alternative.ID, kb.ID)).Error)
	decision := types.UpdateSelection{ID: item.ID, Revision: item.Revision, TargetID: a.ID, TargetRevision: rev}
	require.NoError(t, s.resolveUpdate(ctx, kb.ID, "merge", decision))
	require.Error(t, s.resolveUpdate(ctx, kb.ID, "merge", decision))
	history, err := s.ListDocumentUpdates(ctx, kb.ID, "history", types.UpdateFilter{Status: "merged"})
	require.NoError(t, err)
	require.Equal(t, "a.txt", history.(map[string]any)["items"].([]map[string]any)[0]["target_name"])
	require.EqualValues(t, 85, history.(map[string]any)["items"].([]map[string]any)[0]["similarity"])
	require.ErrorIs(t, s.resolveUpdate(ctx, kb.ID, "merge", types.UpdateSelection{SourceID: a.ID, SourceRevision: mustDocumentRevision(t, db, a.ID, kb.ID)}), errSourceHistory)
	_, e = loadUpdateFile(db, kb.ID, b.ID)
	require.ErrorIs(t, e, gorm.ErrRecordNotFound)
	current, e := loadUpdateFile(db, kb.ID, a.ID)
	require.NoError(t, e)
	require.Equal(t, "a.txt", current.Title)
	require.Equal(t, "b.txt", current.FileName)
	revision, e := documentRevision(db, current)
	require.NoError(t, e)
	require.NotEqual(t, rev, revision)
	_, e = s.RestoreDocumentVersion(ctx, kb.ID, a.ID, 1, rev)
	require.Error(t, e)
	version, e := s.RestoreDocumentVersion(ctx, kb.ID, a.ID, 1, revision)
	require.NoError(t, e)
	require.Equal(t, 3, version)
	v, e := captureDocument(db, current)
	require.NoError(t, e)
	require.Len(t, v.Chunks, 1)
	require.Equal(t, "original", v.Chunks[0].SourceContent)
	require.Equal(t, "header", v.Chunks[0].ContextHeader)
	require.NotEmpty(t, v.Revisions)
	require.Equal(t, "previous", v.Revisions[0].Content)
	require.Len(t, v.Revisions, 1)
	for _, n := range []int{2, 3} {
		k, err := loadUpdateFile(db, kb.ID, a.ID)
		require.NoError(t, err)
		rev, err := documentRevision(db, k)
		require.NoError(t, err)
		_, err = s.RestoreDocumentVersion(ctx, kb.ID, a.ID, n, rev)
		require.NoError(t, err)
		snapshot, err := captureDocument(db, k)
		require.NoError(t, err)
		require.Len(t, snapshot.Revisions, 1)
		require.Equal(t, snapshot.Chunks[0].ID, snapshot.Revisions[0].ChunkID)
	}
	// 本地纯文本库可降级，已撤销的任务和旧的重试令牌不能发布结果。
	d = types.DocumentDetection{Mode: "deep", KnowledgeIDs: []string{a.ID}}
	count, e = s.DetectDocuments(ctx, kb.ID, d)
	require.NoError(t, e)
	require.EqualValues(t, 1, count)
	var deep detectionTask
	require.NoError(t, db.Where("knowledge_id=? AND mode='deep'", a.ID).Take(&deep).Error)
	require.NoError(t, db.Model(&deep).Update("status", "failed").Error)
	choice := types.UpdateSelection{ID: deep.ID, Revision: deep.Attempt}
	require.NoError(t, s.resolveUpdate(ctx, kb.ID, "retry", choice))
	require.Error(t, s.resolveUpdate(ctx, kb.ID, "retry", choice))
	choice.Revision++
	require.NoError(t, s.resolveUpdate(ctx, kb.ID, "cancel", choice))
	require.Error(t, s.detectFile(ctx, deep))
	require.NoError(t, db.Model(&deep).Update("status", "running").Error)
	deep.Attempt = choice.Revision
	require.NoError(t, s.detectFile(ctx, deep))
	var warning string
	require.NoError(t, db.Model(&deep).Select("error_message").Scan(&warning).Error)
	require.Equal(t, "text_only", warning)
	queue := &kbDeleteQueue{}
	s.task = queue
	stage := create("next.txt", "new staged content")
	require.NoError(t, db.Model(stage).Update("version_stage", true).Error)
	live, err := loadUpdateFile(db, kb.ID, a.ID)
	require.NoError(t, err)
	stageRevision, err := documentRevision(db, live)
	require.NoError(t, err)
	pending := detectionTask{ID: uuid.NewString(), BatchID: deep.BatchID, KnowledgeBaseID: kb.ID, KnowledgeID: stage.ID, ItemKey: "new", FileName: stage.FileName, FileType: stage.FileType, Mode: "off", Threshold: 80, Status: "waiting", TargetID: a.ID, TargetRevision: stageRevision}
	require.NoError(t, db.Create(&pending).Error)
	require.NoError(t, db.Exec("UPDATE knowledge_detection_batches SET initiator_id='revoked' WHERE id=?", pending.BatchID).Error)
	require.Error(t, s.publishStaged(ctx, pending))
	require.NoError(t, db.Exec("UPDATE knowledge_detection_batches SET initiator_id='u' WHERE id=?", pending.BatchID).Error)
	s.DispatchDocumentDetections(ctx)
	require.NotNil(t, queue.task)
	work := queue.task
	require.Equal(t, types.TypeDocumentDetection, work.Type())
	require.NoError(t, s.ProcessDocumentDetection(context.Background(), work))
	require.NoError(t, s.ProcessDocumentDetection(context.Background(), work))
	var state string
	require.NoError(t, db.Model(&pending).Select("status").Scan(&state).Error)
	require.Equal(t, "completed", state)
	require.NoError(t, db.Model(a).Update("parse_status", "completed").Error)
	published, err := loadUpdateFile(db, kb.ID, a.ID)
	require.NoError(t, err)
	require.Equal(t, "next.txt", published.FileName)
	s.task = nil
	s.recoverDocumentTasks(ctx)
	other := uuid.NewString()
	require.NoError(t, db.Exec("INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id) VALUES (?, 'other','','')", other).Error)
	require.NoError(t, db.Exec("UPDATE knowledges SET knowledge_base_id=? WHERE id=?", other, a.ID).Error)
	require.NoError(t, db.Exec("UPDATE chunks SET knowledge_base_id=? WHERE knowledge_id=?", other, a.ID).Error)
	_, e = loadUpdateFile(db, kb.ID, a.ID)
	require.ErrorIs(t, e, gorm.ErrRecordNotFound)
	k, e := loadUpdateFile(db, other, a.ID)
	require.NoError(t, e)
	number, e := activeVersion(db, k)
	require.NoError(t, e)
	require.Equal(t, 6, number)
	kb.ID = other
	rev, e = documentRevision(db, k)
	require.NoError(t, e)
	_, e = s.RestoreDocumentVersion(ctx, other, a.ID, 1, rev)
	require.ErrorContains(t, e, "document action denied")
	require.NoError(t, db.Exec("INSERT INTO kb_permissions(kb_id,revision) VALUES (?,1)", other).Error)
	require.NoError(t, db.Exec("INSERT INTO kb_owners(kb_id,user_id) VALUES (?,'u')", other).Error)
	ctx = access.WithPolicy(adminRepairContext(), access.PermissionStore{DB: db}, policy.ContentEdit)
	restored, e := s.RestoreDocumentVersion(ctx, other, a.ID, 1, rev)
	require.NoError(t, e)
	require.Equal(t, 7, restored)
	// 历史原件与图片须跨重解析保留，同一路径只释放一次。
	require.NoError(t, db.Exec("UPDATE knowledge_versions SET image_paths=? WHERE knowledge_id=? AND version_number=1", documentArray(db, []string{"local://7/kb/old.png"}), a.ID).Error)
	images, err := s.unarchivedImages(ctx, a.ID, []string{"local://7/kb/old.png", "local://7/kb/temp.png"})
	require.NoError(t, err)
	require.Equal(t, []string{"local://7/kb/temp.png"}, images)
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "7", "kb"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(root, "7", "kb", "source.txt"), []byte("abc"), 0600))
	backend := "local-test"
	kb.StorageBackendID = &backend
	s.storageResolver = &knowledgeStorageResolver{services: map[string]interfaces.FileService{backend: filesvc.NewLocalFileService(root, "")}}
	require.NoError(t, db.Exec("UPDATE knowledges SET file_size=3,file_path='local://7/kb/source.txt',file_hash='edited' WHERE id=?", a.ID).Error)
	s.backfillOriginalHashes(ctx)
	var hash string
	require.NoError(t, db.Raw("SELECT source_file_hash FROM knowledges WHERE id=?", a.ID).Scan(&hash).Error)
	require.Equal(t, "900150983cd24fb0d6963f7d28e17f72", hash)

	// 外部索引部分写入失败、事务冲突及提交后的旧索引清理失败。
	kb.IndexingStrategy.VectorEnabled = true
	kb.VectorStoreID = &backend
	engine := &versionTestEngine{writeErr: errors.New("write"), deleteErr: errors.New("delete")}
	s.retrieveEngine = &versionTestRegistry{engine: engine}
	s.ownership = kbDeleteStoreOwnership{}
	s.modelService = &kbDeleteModelService{}
	rev = mustDocumentRevision(t, db, a.ID, other)
	_, err = s.RestoreDocumentVersion(ctx, other, a.ID, 1, rev)
	require.Error(t, err)
	require.Equal(t, rev, mustDocumentRevision(t, db, a.ID, other))
	require.NotEmpty(t, engine.written)
	require.Equal(t, engine.written, engine.deleted)
	require.Equal(t, "document", engine.kind)
	engine.writeErr, engine.deleteErr = nil, nil
	require.NoError(t, db.Exec("UPDATE knowledge_version_maintenance SET next_run_at=CURRENT_TIMESTAMP WHERE knowledge_id=?", a.ID).Error)
	s.recoverVersionMaintenance(ctx)
	_, err = s.RestoreDocumentVersion(ctx, other, a.ID, 1, "stale")
	require.Error(t, err)
	require.Equal(t, engine.written, engine.deleted)
	engine.deleteErr = errors.New("unavailable")
	next, err := s.RestoreDocumentVersion(ctx, other, a.ID, 1, rev)
	require.NoError(t, err)
	require.Equal(t, 8, next)
	require.NotEqual(t, engine.written, engine.deleted)
	engine.deleteErr = nil
	require.NoError(t, db.Exec("UPDATE knowledge_version_maintenance SET next_run_at=CURRENT_TIMESTAMP WHERE knowledge_id=?", a.ID).Error)
	s.recoverVersionMaintenance(ctx)
	var remaining int64
	require.NoError(t, db.Table("knowledge_version_maintenance").Where("knowledge_id=?", a.ID).Count(&remaining).Error)
	require.Zero(t, remaining)
	kb.IndexingStrategy.VectorEnabled = false
	manual := create("manual.txt", "next version")
	require.NoError(t, s.resolveUpdate(ctx, other, "merge", types.UpdateSelection{SourceID: manual.ID, SourceRevision: mustDocumentRevision(t, db, manual.ID, other), TargetID: a.ID, TargetRevision: mustDocumentRevision(t, db, a.ID, other)}))
	history, err = s.ListDocumentUpdates(ctx, other, "history", types.UpdateFilter{Kind: "manual"})
	require.NoError(t, err)
	require.EqualValues(t, 1, history.(map[string]any)["total"])
	require.Nil(t, history.(map[string]any)["items"].([]map[string]any)[0]["similarity"])
	for n := 10; n <= 21; n++ {
		_, err = s.RestoreDocumentVersion(ctx, other, a.ID, 1, mustDocumentRevision(t, db, a.ID, other))
		require.NoError(t, err)
	}
	page, err := s.ListDocumentVersions(ctx, other, a.ID, 1, 2)
	require.NoError(t, err)
	require.Len(t, page.(map[string]any)["versions"], 1)
	require.Equal(t, 21, page.(map[string]any)["total"])
	require.NoError(t, db.Model(&types.Knowledge{}).Where("id=?", a.ID).Update("parse_status", types.ParseStatusProcessing).Error)
	_, err = s.ListDocumentVersions(ctx, other, a.ID, 0, 1)
	require.NoError(t, err)
	_, err = loadUpdateFile(db, other, a.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)

}

func mustDocumentRevision(t *testing.T, db *gorm.DB, id, kb string) string {
	t.Helper()
	k, e := loadUpdateFile(db, kb, id)
	require.NoError(t, e)
	r, e := documentRevision(db, k)
	require.NoError(t, e)
	return r
}

func TestVersionVisibilityAndReplay(t *testing.T) {
	a, b := &types.Knowledge{ID: "a"}, &types.Knowledge{ID: "b", VersionStage: true}
	require.Equal(t, []*types.Knowledge{a}, publishedDocuments([]*types.Knowledge{a, b}))
	task := detectionTask{KnowledgeID: b.ID, TargetID: a.ID, Status: "running"}
	require.Equal(t, b.ID, task.resultID())
	task.Status = "completed"
	require.Equal(t, a.ID, task.resultID())
}

type versionTestEngine struct {
	kbDeleteRetrieveEngine
	writeErr, deleteErr error
	written, deleted    []string
	kind                string
}

func (e *versionTestEngine) BatchIndex(_ context.Context, _ embedding.Embedder, rows []*types.IndexInfo, _ []types.RetrieverType) error {
	e.written = nil
	for _, row := range rows {
		e.written = append(e.written, row.ChunkID)
	}
	return e.writeErr
}
func (e *versionTestEngine) BatchUpdateChunkEnabledStatus(context.Context, map[string]bool) error {
	return nil
}
func (e *versionTestEngine) DeleteByChunkIDList(_ context.Context, ids []string, _ int, kind string) error {
	e.deleted = ids
	e.kind = kind
	return e.deleteErr
}

type versionTestRegistry struct {
	interfaces.RetrieveEngineRegistry
	engine *versionTestEngine
}

func (r *versionTestRegistry) GetOrLoadByStoreID(context.Context, string) (interfaces.RetrieveEngineService, error) {
	return r.engine, nil
}
