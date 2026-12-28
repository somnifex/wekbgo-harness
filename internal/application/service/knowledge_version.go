package service

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/gob"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	app "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/models/imageprep"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// 使用 Go 字段名保存快照，包含禁止通过 HTTP 导出的原始正文与标题路径。
type versionSnapshot struct {
	Format    int
	File      types.Knowledge
	Chunks    []types.Chunk
	Revisions []types.ChunkRevision
}

func captureDocument(db *gorm.DB, k *types.Knowledge) (versionSnapshot, error) {
	v := versionSnapshot{File: *k}
	query := func() *gorm.DB { return db.Where("knowledge_id=? AND knowledge_base_id=?", k.ID, k.KnowledgeBaseID) }
	if e := query().Order("chunk_index,start_at,id").Find(&v.Chunks).Error; e != nil {
		return v, e
	}
	return v, query().Where("chunk_id IN (SELECT id FROM chunks WHERE knowledge_id=? AND deleted_at IS NULL)", k.ID).Find(&v.Revisions).Error
}

func (v versionSnapshot) compress() ([]byte, error) {
	v.Format = 1
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if e := gob.NewEncoder(w).Encode(v); e != nil {
		return nil, e
	}
	if e := w.Close(); e != nil {
		return nil, e
	}
	return buf.Bytes(), nil
}

func expandSnapshot(data []byte) (versionSnapshot, error) {
	var v versionSnapshot
	r, e := gzip.NewReader(bytes.NewReader(data))
	if e != nil {
		return v, e
	}
	defer r.Close()
	e = gob.NewDecoder(r).Decode(&v)
	if e == nil && (v.Format < 0 || v.Format > 1) {
		return v, fmt.Errorf("unsupported document snapshot format %d", v.Format)
	}
	return v, e
}

func activeVersion(db *gorm.DB, k *types.Knowledge) (int, error) {
	var n int
	err := db.Model(&types.DocumentVersion{}).Where("knowledge_id=? AND knowledge_base_id=?", k.ID, k.KnowledgeBaseID).Select("coalesce(max(version_number),1)").Scan(&n).Error
	return n, err
}

func versionInfo(k *types.Knowledge, n int) types.DocumentVersion {
	return types.DocumentVersion{KnowledgeID: k.ID, KnowledgeBaseID: k.KnowledgeBaseID, VersionNumber: n, FileName: k.FileName, FilePath: k.FilePath, FileSize: k.FileSize, CreatedAt: k.CreatedAt}
}

func historicalVersion(db *gorm.DB, k *types.Knowledge, n int, body bool) (types.DocumentVersion, error) {
	var v types.DocumentVersion
	if !body {
		db = db.Omit("snapshot")
	}
	e := db.Where("knowledge_id=? AND knowledge_base_id=? AND version_number=?", k.ID, k.KnowledgeBaseID, n).Take(&v).Error
	return v, e
}

// Published versions remain readable while background enrichment is running.
// Mutations still require a completed document through loadUpdateFile.
func loadVersionFile(db *gorm.DB, kb, id string) (*types.Knowledge, error) {
	var k types.Knowledge
	err := db.Where("knowledge_base_id=? AND id=?", kb, id).Where(localFile).
		Where(`parse_status=? OR (parse_status=? AND EXISTS (
			SELECT 1 FROM knowledge_versions v WHERE v.knowledge_id=knowledges.id AND v.knowledge_base_id=knowledges.knowledge_base_id))`,
			types.ParseStatusCompleted, types.ParseStatusProcessing).Take(&k).Error
	return &k, err
}

func (s *knowledgeService) ListDocumentVersions(ctx context.Context, kb, id string, n, page int) (any, error) {
	var result any
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = listDocumentVersions(ctx, tx, kb, id, n, page)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	return result, err
}

func listDocumentVersions(ctx context.Context, db *gorm.DB, kb, id string, n, page int) (any, error) {
	k, e := loadVersionFile(db, kb, id)
	if e != nil {
		return nil, e
	}
	rev, e := documentRevision(db, k)
	if e != nil {
		return nil, e
	}
	currentNumber, err := activeVersion(db, k)
	if err != nil {
		return nil, err
	}
	if page < 1 || page > 1000000 {
		return nil, app.NewBadRequestError("invalid page")
	}
	list := []types.DocumentVersion{}
	if e = db.Omit("snapshot").Offset((page-1)*20).Limit(20).Where("knowledge_id=? AND knowledge_base_id=?", id, kb).Order("version_number DESC").Find(&list).Error; e != nil {
		return nil, e
	}
	if page == 1 && len(list) == 0 {
		list = append(list, versionInfo(k, 1))
	}
	result := map[string]any{"versions": list, "current_name": k.FileName, "revision": rev, "total": currentNumber}
	if n > 0 {
		if e = requireDocumentActions(ctx, kb, policy.ContentView); e != nil {
			return nil, e
		}
		current, e := readDocument(db, k)
		if e != nil {
			return nil, e
		}
		result["current"] = current.Text
		if n == currentNumber {
			result["text"] = current.Text
		} else {
			row, e := historicalVersion(db, k, n, true)
			if e != nil {
				return nil, e
			}
			snap, e := expandSnapshot(row.Snapshot)
			if e != nil {
				return nil, e
			}
			var text []types.Chunk
			for _, c := range snap.Chunks {
				if c.ChunkType == types.ChunkTypeText || c.ChunkType == types.ChunkTypeImageOCR {
					text = append(text, c)
				}
			}
			result["text"] = documentBody(text).Text
		}
	}
	return result, nil
}

func (s *knowledgeService) DownloadDocumentVersion(ctx context.Context, kb, id string, n int) (io.ReadCloser, string, error) {
	var v types.DocumentVersion
	e := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		k, e := loadVersionFile(tx, kb, id)
		if e != nil {
			return e
		}
		current, e := activeVersion(tx, k)
		if e != nil {
			return e
		}
		v = versionInfo(k, current)
		if n != current {
			v, e = historicalVersion(tx, k, n, false)
		}
		return e
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if e != nil {
		return nil, "", e
	}
	base, e := s.kbService.GetKnowledgeBaseByID(ctx, kb)
	if e != nil {
		return nil, "", e
	}
	fs, e := s.resolveFileServiceForPath(ctx, base, v.FilePath)
	if e != nil {
		return nil, "", e
	}
	r, e := fs.GetFile(ctx, v.FilePath)
	return r, v.FileName, e
}

func (s *knowledgeService) RestoreDocumentVersion(ctx context.Context, kb, id string, n int, rev string) (any, error) {
	if err := requireDocumentActions(ctx, kb, policy.AssetView, policy.ContentView, policy.ContentEdit); err != nil {
		return nil, err
	}
	db := s.db.WithContext(ctx)
	k, e := loadUpdateFile(db, kb, id)
	if e != nil {
		return nil, e
	}
	row, e := historicalVersion(db, k, n, true)
	if e != nil {
		return nil, e
	}
	if len(row.Snapshot) == 0 {
		return nil, app.NewConflictError("current version")
	}
	snap, e := expandSnapshot(row.Snapshot)
	if e != nil {
		return nil, e
	}
	// 移库后历史快照仍记载原库，恢复时以当前文档归属为准。
	snap.File.KnowledgeBaseID = kb
	for i := range snap.Chunks {
		snap.Chunks[i].KnowledgeBaseID = kb
		snap.Chunks[i].TagID = ""
	}
	for i := range snap.Revisions {
		snap.Revisions[i].KnowledgeBaseID = kb
	}
	return s.publishDocument(ctx, k, rev, snap, publication{Note: fmt.Sprintf("V%d", n)})
}

func (s *knowledgeService) publishStaged(ctx context.Context, j detectionTask) error {
	db := s.db.WithContext(ctx)
	var u types.User
	if e := db.Joins("JOIN knowledge_detection_batches b ON b.initiator_id=users.id").Where("b.id=? AND b.knowledge_base_id=? AND users.is_active", j.BatchID, j.KnowledgeBaseID).Take(&u).Error; e != nil {
		return e
	}
	ctx = context.WithValue(ctx, types.UserIDContextKey, u.ID)
	ctx = context.WithValue(ctx, types.SystemAdminContextKey, u.IsSystemAdmin)
	ctx = types.WithPrincipalAuthSource(types.WithPrincipal(ctx, types.Principal{Type: types.PrincipalWebUser, ID: u.ID}), types.AuthSourceWeb)
	ctx = access.WithPolicy(ctx, access.PermissionStore{DB: s.db}, policy.ContentEdit)
	if e := requireDocumentActions(ctx, j.KnowledgeBaseID, policy.AssetUpload, policy.ContentEdit, policy.AssetView); e != nil {
		return e
	}
	k, e := loadUpdateFile(db, j.KnowledgeBaseID, j.TargetID)
	if e != nil {
		return e
	}
	var stage types.Knowledge
	if e = db.Where("id=? AND knowledge_base_id=? AND version_stage AND parse_status='completed'", j.KnowledgeID, j.KnowledgeBaseID).Take(&stage).Error; e != nil {
		return e
	}
	snap, e := captureDocument(db, &stage)
	if e != nil {
		return e
	}
	_, e = s.publishDocument(ctx, k, j.TargetRevision, snap, publication{Job: &j, SourceID: stage.ID, Note: j.Note})
	return e
}

type publication struct {
	Job                            *detectionTask
	SourceID, SourceRevision, Note string
	Decision                       *types.UpdateSelection
}

func (v *versionSnapshot) rekey(target string) []string {
	ids := map[string]string{}
	var fresh []string
	for _, c := range v.Chunks {
		ids[c.ID] = uuid.NewString()
		fresh = append(fresh, ids[c.ID])
	}
	var replacements []string
	for old, id := range ids {
		replacements = append(replacements, old, id)
	}
	remap := strings.NewReplacer(replacements...)
	for i := range v.Chunks {
		c := &v.Chunks[i]
		c.ID = ids[c.ID]
		c.SeqID = 0
		c.KnowledgeID = target
		c.PreChunkID = ids[c.PreChunkID]
		c.NextChunkID = ids[c.NextChunkID]
		c.ParentChunkID = ids[c.ParentChunkID]
		for _, ref := range []*types.JSON{&c.RelationChunks, &c.IndirectRelationChunks} {
			if len(*ref) > 0 {
				*ref = types.JSON(remap.Replace(string(*ref)))
			}
		}
	}
	for i := range v.Revisions {
		r := &v.Revisions[i]
		r.ID = uuid.NewString()
		r.KnowledgeID = target
		r.ChunkID = ids[r.ChunkID]
	}
	return fresh
}

func (v versionSnapshot) storeChunks(tx *gorm.DB) error {
	var disabled, unflagged []string
	for _, c := range v.Chunks {
		if !c.IsEnabled {
			disabled = append(disabled, c.ID)
		}
		if c.Flags == 0 {
			unflagged = append(unflagged, c.ID)
		}
	}
	if tx.Dialector.Name() == "sqlite" {
		chunks := make([]*types.Chunk, len(v.Chunks))
		for i := range v.Chunks {
			chunks[i] = &v.Chunks[i]
		}
		if err := types.AssignChunkSeqIDs(tx, chunks); err != nil {
			return err
		}
	}
	if err := tx.CreateInBatches(v.Chunks, 200).Error; err != nil {
		return err
	}
	if len(disabled) > 0 {
		if e := tx.Model(&types.Chunk{}).Where("id IN ?", disabled).UpdateColumn("is_enabled", false).Error; e != nil {
			return e
		}
	}
	if len(unflagged) > 0 {
		if e := tx.Model(&types.Chunk{}).Where("id IN ?", unflagged).UpdateColumn("flags", 0).Error; e != nil {
			return e
		}
	}
	if len(v.Revisions) > 0 {
		return tx.CreateInBatches(v.Revisions, 200).Error
	}
	return nil
}

func versionIndices(v versionSnapshot, k *types.Knowledge, kb *types.KnowledgeBase) ([]*types.IndexInfo, map[string]bool) {
	var infos []*types.IndexInfo
	enabled := map[string]bool{}
	for _, c := range v.Chunks {
		if c.ChunkType == types.ChunkTypeParentText || c.ChunkType == types.ChunkTypeImageVector || strings.TrimSpace(c.Content) == "" {
			continue
		}
		add := func(source, text string) {
			infos = append(infos, &types.IndexInfo{Content: buildKnowledgeIndexContent(k, text), SourceID: source, SourceType: types.ChunkSourceType, ChunkID: c.ID, KnowledgeID: k.ID, KnowledgeBaseID: kb.ID, KnowledgeType: kb.Type, IsEnabled: false})
		}
		add(c.ID, c.EmbeddingContent())
		enabled[c.ID] = c.IsEnabled && k.EnableStatus == "enabled"
		if meta, e := c.DocumentMetadata(); e == nil && meta != nil {
			for _, q := range meta.GeneratedQuestions {
				if strings.TrimSpace(q.Question) != "" {
					add(types.GeneratedQuestionSourceID(c.ID, q.ID), q.Question)
				}
			}
		}
	}
	return infos, enabled
}

func embedDocumentImage(ctx context.Context, model embedding.Embedder, images embedding.ImageEmbedder, img []byte) ([][]float32, error) {
	prepared, err := imageprep.Prepare(img, images.ImageLimits())
	if err != nil {
		return nil, err
	}
	vectors, err := images.BatchEmbedImages(ctx, []embedding.Image{prepared})
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 || len(vectors[0]) == 0 || (model.GetDimensions() > 0 && len(vectors[0]) != model.GetDimensions()) {
		return nil, fmt.Errorf("invalid image embedding dimensions")
	}
	return vectors, nil
}

func (s *knowledgeService) indexVersionImages(ctx context.Context, engine *retriever.CompositeRetrieveEngine, model embedding.Embedder, v versionSnapshot, enabled map[string]bool, active bool) error {
	images, ok := embedding.AsImageEmbedder(model)
	if !ok {
		return nil
	}
	for i := range v.Chunks {
		c := &v.Chunks[i]
		if c.ChunkType != types.ChunkTypeImageVector {
			continue
		}
		img, err := s.kbService.ReadChunkImage(ctx, &types.SearchResult{ID: c.ID, KnowledgeBaseID: c.KnowledgeBaseID, ImageInfo: c.ImageInfo})
		if err != nil {
			return err
		}
		vectors, err := embedDocumentImage(ctx, model, images, img)
		if err != nil {
			return err
		}
		info := &types.IndexInfo{Content: c.Content, SourceID: c.ID, SourceType: types.ImageSourceType,
			ChunkID: c.ID, KnowledgeID: c.KnowledgeID, KnowledgeBaseID: c.KnowledgeBaseID, IsEnabled: false}
		if err = engine.BatchIndexVectors(ctx, model, []*types.IndexInfo{info}, vectors); err != nil {
			return err
		}
		c.Status = int(types.ChunkStatusIndexed)
		enabled[c.ID] = c.IsEnabled && active
	}
	return nil
}

func (s *knowledgeService) publishDocument(ctx context.Context, k *types.Knowledge, rev string, v versionSnapshot, p publication) (int, error) {
	db := s.db.WithContext(ctx)
	kb, e := s.kbService.GetKnowledgeBaseByID(ctx, k.KnowledgeBaseID)
	if e != nil {
		return 0, e
	}
	if rev == "" || v.File.KnowledgeBaseID != kb.ID || p.SourceID == k.ID || len(v.Chunks) == 0 {
		return 0, app.NewConflictError("invalid document version")
	}
	old, e := captureDocument(db, k)
	if e != nil {
		return 0, e
	}
	data, e := old.compress()
	if e != nil {
		return 0, e
	}
	stale := make([]string, 0, len(old.Chunks)+len(v.Chunks))
	for _, c := range old.Chunks {
		stale = append(stale, c.ID)
	}
	if p.SourceID != "" {
		for _, c := range v.Chunks {
			stale = append(stale, c.ID)
		}
	}
	fresh := v.rekey(k.ID)
	var engine *retriever.CompositeRetrieveEngine
	var enabled map[string]bool
	dim := 0
	maintenanceID := uuid.NewString()
	// 发布准备时间有上限，避免失效任务与恢复任务同时修改索引。
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	db = db.WithContext(ctx)
	if kb.NeedsEmbeddingModel() {
		engine, e = retriever.CreateRetrieveEngineForKB(ctx, s.retrieveEngine, s.ownership, kb.VectorStoreID)
		if e != nil {
			return 0, e
		}
		var model embedding.Embedder
		if engine.SupportRetriever(types.VectorRetrieverType) {
			model, e = s.modelService.GetEmbeddingModel(ctx, kb.EmbeddingModelID)
			if e != nil {
				return 0, e
			}
			dim = model.GetDimensions()
			if dim <= 0 {
				return 0, fmt.Errorf("invalid embedding dimension")
			}
		}
		var infos []*types.IndexInfo
		infos, enabled = versionIndices(v, k, kb)
		if err := db.Exec(`INSERT INTO knowledge_version_maintenance(id,knowledge_base_id,knowledge_id,vector_store_id,dimension,kb_type,chunk_ids,next_run_at)
 VALUES (?,?,?,?,?,?,?,?)`, maintenanceID, kb.ID, k.ID, kb.VectorStoreID, dim, kb.Type, documentArray(db, fresh), time.Now().UTC().Add(20*time.Minute)).Error; err != nil {
			return 0, err
		}
		defer s.finishVersionMaintenance(context.WithoutCancel(ctx), maintenanceID)
		for len(infos) > 0 {
			n := min(len(infos), 128)
			if e = engine.BatchIndex(ctx, model, infos[:n]); e != nil {
				return 0, e
			}
			infos = infos[n:]
		}
		if model != nil && kb.IsImageVectorEnabled() {
			if e = s.indexVersionImages(ctx, engine, model, v, enabled, k.EnableStatus == "enabled"); e != nil {
				return 0, e
			}
		}
	}
	// 检索结果还须从当前分块表加载；尚未提交的新 ID 不可见。
	if len(enabled) > 0 {
		if e = engine.BatchUpdateChunkEnabledStatus(ctx, enabled); e != nil {
			return 0, e
		}
	}
	actor := documentActor(ctx)
	n := 0
	e = db.Transaction(func(tx *gorm.DB) error {
		if p.Job != nil {
			if e := lockDetection(tx, *p.Job); e != nil {
				return e
			}
		}
		// 外部索引准备可能耗时数分钟。切换前重新读取权限，避免沿用请求开始时的快照。
		actions := []policy.Action{policy.AssetView, policy.ContentEdit}
		if p.Job != nil {
			var active bool
			if err := tx.Raw("SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND is_active AND deleted_at IS NULL)", actor).Scan(&active).Error; err != nil {
				return err
			}
			if !active {
				return app.NewForbiddenError("inactive user")
			}
			actions = append(actions, policy.AssetUpload)
		} else {
			actions = append(actions, policy.ContentView)
			if p.SourceID != "" {
				actions = append(actions, policy.ContentDelete)
			}
		}
		freshCtx := access.WithPolicy(ctx, access.PermissionStore{DB: tx}, policy.ContentEdit)
		if err := requireDocumentActions(freshCtx, kb.ID, actions...); err != nil {
			return err
		}
		if e := lockDocument(tx, kb.ID); e != nil {
			return e
		}
		ids := []string{k.ID}
		if p.SourceID != "" {
			ids = append(ids, p.SourceID)
		}
		var locked []types.Knowledge
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id IN ? AND knowledge_base_id=? AND parse_status='completed'", ids, kb.ID).Order("id").Find(&locked).Error; e != nil {
			return e
		}
		if len(locked) != len(ids) {
			return app.NewConflictError("document unavailable")
		}
		if tx.Dialector.Name() == "postgres" {
			if e := tx.Exec("SELECT id FROM chunks WHERE knowledge_id IN ? AND deleted_at IS NULL ORDER BY id FOR UPDATE", ids).Error; e != nil {
				return e
			}
		}
		for i := range locked {
			doc := &locked[i]
			expected := rev
			if doc.ID != k.ID {
				if p.Job != nil && doc.VersionStage && doc.FilePath == v.File.FilePath {
					continue
				}
				expected = p.SourceRevision
			} else {
				if doc.Title != k.Title || doc.EnableStatus != k.EnableStatus {
					return app.NewConflictError("document changed")
				}
				k = doc
			}
			actual, e := documentRevision(tx, doc)
			if e != nil {
				return e
			}
			if expected != actual || doc.VersionStage || doc.Type != "file" {
				return app.NewConflictError("document changed")
			}
		}
		if p.SourceID != "" && p.Job == nil {
			if err := recordDocumentMerge(tx, actor, k, &v.File, p); err != nil {
				return err
			}
		}
		current, e := activeVersion(tx, k)
		if e != nil {
			return e
		}
		n = current + 1
		archive := versionInfo(k, current)
		archive.Snapshot = data
		if e = tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "knowledge_id"}, {Name: "version_number"}}, DoUpdates: clause.AssignmentColumns([]string{"snapshot", "file_name", "file_path", "file_size"})}).Create(&archive).Error; e != nil {
			return e
		}
		next := versionInfo(&v.File, n)
		next.KnowledgeID = k.ID
		next.Note = p.Note
		next.CreatedBy = actor
		next.CreatedAt = time.Now().UTC()
		next.SourceID = p.SourceID
		if e = tx.Create(&next).Error; e != nil {
			return e
		}
		if e = swapDocumentChunks(tx, kb.ID, ids, v); e != nil {
			return e
		}
		if err := retainVersionResources(ctx, tx, k.ID, current, old.Chunks); err != nil {
			return err
		}
		if p.SourceID != "" {
			var bindings []types.ResourceBinding
			if e = tx.Where("owner_type='knowledge' AND owner_id=?", p.SourceID).Find(&bindings).Error; e != nil {
				return e
			}
			for i := range bindings {
				bindings[i].ID = uuid.NewString()
				bindings[i].OwnerID = k.ID
			}
			if len(bindings) > 0 {
				if e = tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(bindings, 200).Error; e != nil {
					return e
				}
			}
			if e = tx.Exec("DELETE FROM resource_bindings WHERE owner_type='knowledge' AND owner_id=?", p.SourceID).Error; e != nil {
				return e
			}
			if e = tx.Where("id=? AND knowledge_base_id=?", p.SourceID, kb.ID).Delete(&types.Knowledge{}).Error; e != nil {
				return e
			}
		}
		cfg, e := v.File.ProcessOverrides()
		if e != nil {
			return e
		}
		if e = k.SetProcessOverrides(cfg); e != nil {
			return e
		}
		if e = tx.Model(k).Updates(map[string]any{"file_name": v.File.FileName, "file_path": v.File.FilePath, "file_size": v.File.FileSize, "file_hash": v.File.FileHash, "source_file_hash": v.File.SourceFileHash, "file_type": v.File.FileType, "processed_at": time.Now().UTC(), "storage_size": v.File.StorageSize, "embedding_model_id": kb.EmbeddingModelID, "metadata": k.Metadata, "description": v.File.Description, "profile": v.File.Profile, "summary_status": v.File.SummaryStatus}).Error; e != nil {
			return e
		}
		if e = tx.Exec("UPDATE knowledge_document_features SET revision='',content_hash='',signature=? WHERE knowledge_id=?", documentArray(tx, []int32{}), k.ID).Error; e != nil {
			return e
		}
		if e = tx.Exec(`UPDATE knowledge_update_items SET status='superseded',revision=revision+1,processed_at=CURRENT_TIMESTAMP WHERE knowledge_base_id=? AND status='pending' AND (knowledge_id IN ? OR id IN (SELECT item_id FROM knowledge_update_candidates WHERE knowledge_id IN ?))`, kb.ID, ids, ids).Error; e != nil {
			return e
		}
		if p.Job != nil {
			if e = tx.Model(&detectionTask{}).Where("id=?", p.Job.ID).Updates(map[string]any{"status": "completed", "updated_at": time.Now().UTC()}).Error; e != nil {
				return e
			}
		}
		if engine != nil {
			return requireChanged(tx.Exec(`UPDATE knowledge_version_maintenance SET chunk_ids=?,version_number=?,source_id=?,enrich=?,next_run_at=? WHERE id=? AND version_number=0`, documentArray(tx, stale), n, p.SourceID, p.Job != nil, time.Now().UTC().Add(2*time.Minute), maintenanceID))
		}
		return tx.Exec(`INSERT INTO knowledge_version_maintenance(id,knowledge_base_id,knowledge_id,dimension,kb_type,chunk_ids,version_number,source_id,enrich,next_run_at) VALUES(?,?,?,0,?,?,?,?,?,?)`, maintenanceID, kb.ID, k.ID, kb.Type, documentArray(tx, []string{}), n, p.SourceID, p.Job != nil, time.Now().UTC().Add(2*time.Minute)).Error
	})
	if e != nil {
		return 0, e
	}
	if engine == nil {
		s.finishVersionMaintenance(context.WithoutCancel(ctx), maintenanceID)
	}
	return n, nil
}
