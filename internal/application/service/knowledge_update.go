package service

import (
	"context"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	app "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *knowledgeService) ListDocumentUpdates(ctx context.Context, kb, tab string, f types.UpdateFilter) (any, error) {
	db := s.db.WithContext(ctx)
	if err := requireDocumentActions(ctx, kb, policy.AssetView); err != nil {
		return nil, err
	}
	if tab != "tasks" {
		if err := requireDocumentActions(ctx, kb, policy.ContentEdit); err != nil {
			return nil, err
		}
	}
	if tab == "summary" {
		var count int64
		err := db.Table("knowledge_update_items").Where("knowledge_base_id=? AND status='pending'", kb).Count(&count).Error
		return map[string]any{"pending": count}, err
	}
	if f.Page == 0 {
		f.Page = 1
	}
	if f.Size == 0 {
		f.Size = 20
	}
	q := db.Table("knowledge_detection_tasks t").Joins("JOIN knowledge_detection_batches b ON b.id=t.batch_id AND b.knowledge_base_id=t.knowledge_base_id").Joins("LEFT JOIN users u ON u.id=b.initiator_id").Where("t.knowledge_base_id=?", kb)
	fields := `t.knowledge_id,CAST(t.batch_id AS TEXT) AS batch_id,t.file_name,t.file_type,t.folder_path,t.threshold,t.mode,t.uploaded_at AS created_at,coalesce(u.username,'') AS actor`
	order := "t.created_at DESC,t.id DESC"
	status := "t.status"
	date := "t.updated_at"
	switch tab {
	case "tasks":
		if e := requireDocumentActions(ctx, kb, policy.TaskView); e != nil {
			return nil, e
		}
		q = q.Where("NOT EXISTS (SELECT 1 FROM knowledge_update_items manual WHERE manual.task_id=t.id AND manual.match_type='manual')")
		fields += ",CAST(t.id AS TEXT) AS id,t.status,t.attempt AS revision,t.updated_at,t.target_id,t.error_message"
	case "pending", "history":
		q = q.Joins("JOIN knowledge_update_items i ON i.task_id=t.id AND i.knowledge_base_id=t.knowledge_base_id").
			Joins("LEFT JOIN users p ON p.id=i.processed_by")
		if tab == "pending" {
			q = q.Joins(`LEFT JOIN knowledge_update_candidates best ON best.item_id=i.id AND best.knowledge_id=(
 SELECT c.knowledge_id FROM knowledge_update_candidates c JOIN knowledges k ON k.id=c.knowledge_id AND k.knowledge_base_id=i.knowledge_base_id
 WHERE c.item_id=i.id AND k.deleted_at IS NULL AND NOT k.version_stage ORDER BY c.similarity DESC,c.knowledge_id LIMIT 1)
 LEFT JOIN knowledges target ON target.id=best.knowledge_id AND target.knowledge_base_id=i.knowledge_base_id
 LEFT JOIN knowledge_document_features sf ON sf.knowledge_id=i.knowledge_id
 LEFT JOIN knowledge_document_features tf ON tf.knowledge_id=best.knowledge_id`)
		}
		fields += `,CAST(i.id AS TEXT) AS id,i.status,i.revision,i.match_type,i.source_revision,i.created_at AS detected_at,i.processed_at,coalesce(p.username,'') AS processor`
		score := "CASE WHEN i.match_type='file' THEN 100 ELSE best.similarity END"
		if tab == "history" {
			fields += ",i.target_id,i.target_name"
			score = "CASE WHEN i.match_type='file' THEN 100 ELSE i.target_score END"
		} else {
			fields += ",coalesce(nullif(i.target_id,''),best.knowledge_id) AS target_id,target.file_name AS target_name, (t.mode='deep' AND coalesce(best.block_pairs IS NOT NULL AND sf.revision=i.source_revision AND tf.revision=best.revision,false)) AS has_blocks"
		}
		fields += "," + score + " AS similarity"
		status = "i.status"
		date = "i.created_at"
		if tab == "pending" {
			q = q.Where("i.status='pending'")
			order = "i.created_at DESC,i.id DESC"
		} else {
			q = q.Where("i.status NOT IN ('pending','submitting')")
			order = "i.processed_at DESC,i.id DESC"
		}
		if f.Kind != "" {
			q = q.Where("i.match_type=?", f.Kind)
		}
		if f.Processor != "" {
			q = q.Where("lower(p.username) LIKE lower(?)", "%"+f.Processor+"%")
		}
		if f.Min != nil {
			q = q.Where(score+">=?", *f.Min)
		}
		if f.Max != nil {
			q = q.Where(score+"<=?", *f.Max)
		}
	default:
		return nil, app.NewBadRequestError("invalid update tab")
	}
	if f.Status != "" {
		q = q.Where(status+"=?", f.Status)
	}
	if f.Mode != "" {
		q = q.Where("t.mode=?", f.Mode)
	}
	if f.Extension != "" {
		q = q.Where("lower(t.file_type)=?", strings.ToLower(strings.TrimPrefix(f.Extension, ".")))
	}
	if f.Query != "" {
		pattern := "%" + f.Query + "%"
		if tab == "tasks" {
			q = q.Where("lower(t.file_name) LIKE lower(?)", pattern)
		} else {
			q = q.Where(`lower(t.file_name) LIKE lower(?) OR lower(i.target_name) LIKE lower(?) OR EXISTS(SELECT 1 FROM knowledge_update_candidates c JOIN knowledges k ON c.knowledge_id=k.id WHERE c.item_id=i.id AND k.knowledge_base_id=i.knowledge_base_id AND lower(k.file_name) LIKE lower(?))`, pattern, pattern, pattern)
		}
	}
	if f.Folder != "" {
		q = q.Where("t.folder_path=? OR substr(t.folder_path,1,length(?))=?", f.Folder, f.Folder+"/", f.Folder+"/")
	}
	if f.Actor != "" {
		q = q.Where("lower(u.username) LIKE lower(?)", "%"+f.Actor+"%")
	}
	if f.BatchID != "" {
		if _, err := uuid.Parse(f.BatchID); err != nil {
			return map[string]any{"items": []any{}, "total": 0}, nil
		}
		q = q.Where("t.batch_id=?", f.BatchID)
	}
	if f.From != nil {
		q = q.Where("t.uploaded_at>=?", *f.From)
	}
	if f.To != nil {
		q = q.Where("t.uploaded_at<?", *f.To)
	}
	if f.DetectedFrom != nil {
		q = q.Where(date+">=?", *f.DetectedFrom)
	}
	if f.DetectedTo != nil {
		q = q.Where(date+"<?", *f.DetectedTo)
	}
	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	err := q.Select(fields).Order(order).Offset((f.Page - 1) * f.Size).Limit(f.Size).Find(&rows).Error
	if db.Dialector.Name() == "sqlite" {
		for _, row := range rows {
			// SQLite expressions have no declared type. GORM may wrap their values.
			for key, v := range row {
				if ptr, ok := v.(*any); ok && ptr != nil {
					row[key] = *ptr
				}
			}
			if v, ok := row["has_blocks"].(int64); ok {
				row["has_blocks"] = v != 0
			}
		}
	}
	return map[string]any{"items": rows, "total": total}, err
}

// 归入确认只需要修订号和编辑状态。命中深度检测结果后再读取正文。
func reviewMetadata(db *gorm.DB, k *types.Knowledge) (documentText, error) {
	rev, err := documentRevision(db, k)
	if err != nil {
		return documentText{}, err
	}
	d := documentText{ID: k.ID, Revision: rev}
	err = db.Raw(`SELECT EXISTS(SELECT 1 FROM chunks WHERE knowledge_base_id=? AND knowledge_id=?
     AND deleted_at IS NULL AND chunk_type IN ('text','image_ocr') AND content_revision>0)`, k.KnowledgeBaseID, k.ID).Scan(&d.Edited).Error
	return d, err
}

func (s *knowledgeService) CompareDocuments(ctx context.Context, kb, id, target string) (any, error) {
	if err := requireDocumentActions(ctx, kb, policy.AssetView, policy.ContentView); err != nil {
		return nil, err
	}
	db := s.db.WithContext(ctx)
	src, err := loadUpdateFile(db, kb, id)
	if err != nil {
		return nil, err
	}
	a, err := reviewMetadata(db, src)
	if err != nil {
		return nil, err
	}
	candidates := []map[string]any{}
	err = db.Raw(`SELECT k.id,k.title,k.file_name,c.revision,c.similarity,
      CASE WHEN t.mode='deep' AND c.block_pairs IS NOT NULL AND tf.revision=c.revision THEN c.source_coverage END AS source_coverage,
      CASE WHEN t.mode='deep' AND c.block_pairs IS NOT NULL AND tf.revision=c.revision THEN c.target_coverage END AS target_coverage
      FROM knowledge_update_items i JOIN knowledge_detection_tasks t ON t.id=i.task_id
      JOIN knowledge_update_candidates c ON c.item_id=i.id
      JOIN knowledges k ON k.id=c.knowledge_id AND k.knowledge_base_id=i.knowledge_base_id AND k.deleted_at IS NULL
      LEFT JOIN knowledge_document_features tf ON tf.knowledge_id=c.knowledge_id
      WHERE i.knowledge_base_id=? AND i.knowledge_id=? AND i.status='pending' AND i.source_revision=?
      ORDER BY c.similarity DESC,k.id`, kb, id, a.Revision).Scan(&candidates).Error
	if err != nil {
		return nil, err
	}
	number, err := activeVersion(db, src)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"has_history": number > 1, "source_revision": a.Revision, "source_edited": a.Edited, "source_name": src.FileName, "candidates": candidates}
	if target != "" {
		dst, e := loadUpdateFile(db, kb, target)
		if e != nil {
			return nil, e
		}
		b, e := reviewMetadata(db, dst)
		if e != nil {
			return nil, e
		}
		var raw string
		e = db.Raw(`SELECT CAST(c.block_pairs AS TEXT) FROM knowledge_update_items i
           JOIN knowledge_detection_tasks t ON t.id=i.task_id AND t.mode='deep'
           JOIN knowledge_update_candidates c ON c.item_id=i.id
           WHERE i.knowledge_base_id=? AND i.knowledge_id=? AND i.source_revision=? AND i.status='pending'
           AND c.knowledge_id=? AND c.revision=? AND c.block_pairs IS NOT NULL`, kb, id, a.Revision, target, b.Revision).Scan(&raw).Error
		if e != nil {
			return nil, e
		}
		if raw != "" {
			sourceDoc, err := readDocument(db, src)
			if err != nil {
				return nil, err
			}
			targetDoc, err := readDocument(db, dst)
			if err != nil {
				return nil, err
			}
			if sourceDoc.Revision != a.Revision || targetDoc.Revision != b.Revision {
				return nil, app.NewConflictError("document changed")
			}
			blocks, err := comparisonBlocks(sourceDoc, targetDoc, raw)
			if err != nil {
				return nil, err
			}
			if len(blocks) > 0 {
				out["blocks"] = blocks
			}
		}
		out["target_revision"] = b.Revision
		out["target_edited"] = b.Edited
		out["target_name"] = dst.FileName
	}
	return out, nil
}

func comparisonBlocks(source, target documentText, raw string) ([]types.DocumentBlock, error) {
	var pairs []blockPair
	if err := json.Unmarshal([]byte(raw), &pairs); err != nil {
		return nil, err
	}
	blocks := make([]types.DocumentBlock, 0, len(pairs))
	for _, p := range pairs {
		if p.Source < 0 || p.Target < 0 || p.Source >= len(source.Segments) || p.Target >= len(target.Segments) {
			return nil, app.NewConflictError("document changed")
		}
		blocks = append(blocks, types.DocumentBlock{SourceNumber: source.ChunkNumbers[p.Source], TargetNumber: target.ChunkNumbers[p.Target], Source: source.Segments[p.Source], Target: target.Segments[p.Target], Similarity: p.Score})
	}
	return blocks, nil
}

func requireChanged(r *gorm.DB) error {
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return app.NewConflictError("item changed")
	}
	return nil
}

func finishItem(tx *gorm.DB, kb string, it types.UpdateSelection, status, actor string) error {
	return requireChanged(tx.Exec(`UPDATE knowledge_update_items SET status=?,processed_at=CURRENT_TIMESTAMP,processed_by=?,target_id=?,revision=revision+1 WHERE id=? AND knowledge_base_id=? AND status='pending' AND revision=?`, status, actor, it.TargetID, it.ID, kb, it.Revision))
}

func (s *knowledgeService) ResolveDocumentUpdates(ctx context.Context, kb string, d types.UpdateDecision) (any, error) {
	if len(d.Items) < 1 || len(d.Items) > 100 || d.Action == "merge" && len(d.Items) != 1 {
		return nil, app.NewBadRequestError("invalid selection")
	}
	actions := []policy.Action{policy.AssetView}
	switch d.Action {
	case "retry":
		actions = append(actions, policy.TaskView, policy.TaskRetry)
	case "cancel":
		actions = append(actions, policy.TaskView, policy.TaskCancel)
	case "merge":
		actions = append(actions, policy.ContentView, policy.ContentEdit, policy.ContentDelete)
	case "keep", "ignore", "redetect":
		actions = append(actions, policy.ContentEdit)
	default:
		return nil, app.NewBadRequestError("invalid action")
	}
	if err := requireDocumentActions(ctx, kb, actions...); err != nil {
		return nil, err
	}
	rows := []map[string]any{}
	for _, it := range d.Items {
		e := s.resolveUpdate(ctx, kb, d.Action, it)
		row := map[string]any{"id": it.ID, "success": e == nil}
		if e != nil {
			logger.Warnf(ctx, "document action %s: %v", d.Action, e)
			row["error"] = "failed"
			if errors.Is(e, errSourceHistory) {
				row["error"] = "has_history"
			} else if errors.Is(e, gorm.ErrRecordNotFound) {
				row["error"] = "unavailable"
			} else if ae, ok := app.IsAppError(e); ok {
				switch ae.HTTPCode {
				case 403:
					row["error"] = "forbidden"
				case 409:
					row["error"] = "conflict"
				case 400:
					row["error"] = "invalid"
				}
			}
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func (s *knowledgeService) retryDetection(ctx context.Context, kb string, it types.UpdateSelection) error {
	db := s.db.WithContext(ctx)
	var j detectionTask
	var doc types.Knowledge
	err := db.Transaction(func(tx *gorm.DB) error {
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND knowledge_base_id=? AND status='failed' AND attempt=?", it.ID, kb, it.Revision).Find(&j).Error; e != nil {
			return e
		}
		if j.ID == "" {
			return app.NewConflictError("task changed")
		}
		if e := tx.Where("id=? AND knowledge_base_id=? AND version_stage=?", j.KnowledgeID, kb, j.TargetID != "").Take(&doc).Error; e != nil {
			return e
		}
		if doc.VersionStage {
			if e := requireDocumentActions(ctx, kb, policy.AssetUpload, policy.ContentEdit); e != nil {
				return e
			}
		}
		if doc.ParseStatus == types.ParseStatusFailed {
			if !doc.VersionStage {
				if e := requireDocumentActions(ctx, kb, policy.AssetConvert); e != nil {
					return e
				}
			}
			if e := requireChanged(tx.Model(&doc).Where("parse_status='failed'").Updates(map[string]any{"parse_status": "pending", "error_message": ""})); e != nil {
				return e
			}
			j.ParseStatus = types.ParseStatusFailed
		}
		return requireChanged(tx.Model(&j).Updates(map[string]any{"status": "waiting", "attempt": j.Attempt + 1, "next_run_at": time.Now().UTC(), "updated_at": time.Now().UTC(), "error_message": ""}))
	})
	if err != nil || j.ParseStatus != types.ParseStatusFailed {
		return err
	}
	base, err := s.kbService.GetKnowledgeBaseByID(ctx, kb)
	if err != nil {
		s.markKnowledgeEnqueueFailed(ctx, &doc)
		return err
	}
	overrides, err := doc.ProcessOverrides()
	if err != nil {
		s.markKnowledgeEnqueueFailed(ctx, &doc)
		return err
	}
	return s.enqueueStoredFile(ctx, base, &doc, ResolveProcessConfig(base, overrides))
}

func (s *knowledgeService) resolveUpdate(ctx context.Context, kb, action string, it types.UpdateSelection) error {
	db := s.db.WithContext(ctx)
	if len(it.Note) > 2000 {
		return app.NewBadRequestError("note too long")
	}
	if action == "cancel" || action == "retry" {
		q := db.Model(&detectionTask{}).Where("knowledge_base_id=? AND id=? AND attempt=?", kb, it.ID, it.Revision)
		if action == "cancel" {
			return requireChanged(q.Where("status IN ('waiting','running')").Updates(map[string]any{"status": "cancelled", "updated_at": time.Now().UTC()}))
		}
		return s.retryDetection(ctx, kb, it)
	}
	var item struct{ KnowledgeID, MatchType, SourceRevision, TaskID, TargetID string }
	if it.ID != "" {
		if err := db.Table("knowledge_update_items").Where("knowledge_base_id=? AND id=? AND status='pending' AND revision=?", kb, it.ID, it.Revision).Take(&item).Error; err != nil {
			return err
		}
	} else if action == "merge" {
		item.KnowledgeID = it.SourceID
		item.SourceRevision = it.SourceRevision
	} else {
		return app.NewBadRequestError("missing item")
	}
	if item.MatchType == "file" && action == "ignore" {
		if item.TargetID != "" {
			return app.NewConflictError("copy already created")
		}
		it.TargetID = ""
		return finishItem(db, kb, it, "ignored", documentActor(ctx))
	}
	src, e := loadUpdateFile(db, kb, item.KnowledgeID)
	if e != nil {
		return e
	}
	if item.MatchType == "file" {
		if action != "keep" {
			return app.NewBadRequestError("duplicate file")
		}
		if e = requireDocumentActions(ctx, kb, policy.AssetUpload); e != nil {
			return e
		}
		var task detectionTask
		if e = db.Where("id=? AND knowledge_base_id=?", item.TaskID, kb).Take(&task).Error; e != nil {
			return e
		}
		it.TargetID = item.TargetID
		return s.keepDuplicate(ctx, src, task, it)
	}
	if action == "redetect" {
		var task detectionTask
		if e = db.Where("id=?", item.TaskID).Take(&task).Error; e != nil {
			return e
		}
		d := types.DocumentDetection{Mode: task.Mode, Threshold: &task.Threshold, KnowledgeIDs: []string{src.ID}}
		base, err := s.kbService.GetKnowledgeBaseByID(ctx, kb)
		if err != nil {
			return err
		}
		batch, threshold, err := s.detectionBatch(ctx, base, d)
		if err != nil {
			return err
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := requireChanged(tx.Exec("UPDATE knowledge_update_items SET revision=revision+1 WHERE id=? AND knowledge_base_id=? AND revision=? AND status='pending'", it.ID, kb, it.Revision)); err != nil {
				return err
			}
			count, err := insertDetections(tx, kb, d, batch, threshold)
			if err == nil && count != 1 {
				return app.NewConflictError("document changed")
			}
			return err
		})
	}
	rev, e := documentRevision(db, src)
	if e != nil {
		return e
	}
	if rev != item.SourceRevision {
		return app.NewConflictError("source changed")
	}
	switch action {
	case "merge":
		if n, err := activeVersion(db, src); err != nil {
			return err
		} else if n > 1 {
			return errSourceHistory
		}
		dst, err := loadUpdateFile(db, kb, it.TargetID)
		if err != nil {
			return err
		}
		v, err := captureDocument(db, src)
		if err != nil {
			return err
		}
		pub := publication{SourceID: src.ID, SourceRevision: rev, Note: it.Note}
		if it.ID != "" {
			pub.Decision = &it
		}
		_, err = s.publishDocument(ctx, dst, it.TargetRevision, v, pub)
		return err
	case "keep":
		it.TargetID = ""
		return db.Transaction(func(tx *gorm.DB) error {
			var candidates []struct{ KnowledgeID, Revision string }
			if err := tx.Table("knowledge_update_candidates").Where("item_id=?", it.ID).Find(&candidates).Error; err != nil {
				return err
			}
			for _, c := range candidates {
				if err := checkCandidateRevision(tx, kb, c.KnowledgeID, c.Revision); err != nil {
					return err
				}
			}
			if err := finishItem(tx, kb, it, "independent", documentActor(ctx)); err != nil {
				return err
			}
			return tx.Exec("UPDATE knowledge_update_candidates SET dismissed=true WHERE item_id=?", it.ID).Error
		})
	}
	return app.NewBadRequestError("invalid action")
}

func (s *knowledgeService) keepDuplicate(ctx context.Context, k *types.Knowledge, j detectionTask, it types.UpdateSelection) error {
	hash := k.FileHash
	if k.SourceFileHash != nil {
		hash = *k.SourceFileHash
	}
	if hash != j.FileHash {
		return app.NewConflictError("source changed")
	}
	kb, e := s.kbService.GetKnowledgeBaseByID(ctx, k.KnowledgeBaseID)
	if e != nil {
		return e
	}
	eff, e := resolveFileImportProcessConfig(ctx, kb, k.FileType, nil, nil)
	if e != nil {
		return e
	}
	if it.TargetID != "" {
		var prior types.Knowledge
		if e := s.db.WithContext(ctx).Where("knowledge_base_id=? AND id=? AND source_file_hash=?", kb.ID, it.TargetID, j.FileHash).Take(&prior).Error; e != nil {
			return e
		}
		return s.submitIndependent(ctx, kb, &prior, eff, it)
	}
	fs, e := s.resolveFileServiceForPath(ctx, kb, k.FilePath)
	if e != nil {
		return e
	}
	id := uuid.NewString()
	file, e := fs.CopyFile(ctx, k.FilePath, id)
	if e != nil {
		return e
	}
	copy := types.Knowledge{ID: id, Type: "file", KnowledgeBaseID: kb.ID, FileName: j.FileName, Title: path.Base(j.FileName), FolderPath: j.FolderPath, FilePath: file, FileSize: k.FileSize, FileType: k.FileType, FileHash: hash, SourceFileHash: &hash, EmbeddingModelID: kb.EmbeddingModelID, Channel: "web", ParseStatus: types.ParseStatusPending, EnableStatus: "disabled"}
	it.TargetID = id
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := requireChanged(tx.Exec("UPDATE knowledge_update_items SET target_id=? WHERE id=? AND knowledge_base_id=? AND status='pending' AND revision=? AND target_id=''", id, it.ID, kb.ID, it.Revision)); e != nil {
			return e
		}
		return tx.Create(&copy).Error
	})
	if e != nil {
		if file != k.FilePath {
			_ = fs.DeleteFile(context.WithoutCancel(ctx), file)
		}
		return e
	}
	return s.submitIndependent(ctx, kb, &copy, eff, it)
}

func (s *knowledgeService) submitIndependent(ctx context.Context, kb *types.KnowledgeBase, copy *types.Knowledge, eff types.EffectiveProcessConfig, it types.UpdateSelection) error {
	db := s.db.WithContext(ctx)
	if err := requireChanged(db.Exec("UPDATE knowledge_update_items SET status='submitting',processed_at=CURRENT_TIMESTAMP,processed_by=? WHERE id=? AND knowledge_base_id=? AND status='pending' AND revision=? AND target_id=?", documentActor(ctx), it.ID, kb.ID, it.Revision, copy.ID)); err != nil {
		return err
	}
	if copy.ParseStatus == types.ParseStatusFailed {
		copy.ParseStatus = types.ParseStatusPending
		if err := db.Model(copy).Update("parse_status", copy.ParseStatus).Error; err != nil {
			return err
		}
	}
	err := s.enqueueStoredFile(ctx, kb, copy, eff)
	cleanup := db.WithContext(context.WithoutCancel(ctx))
	if err != nil {
		return errors.Join(err, cleanup.Exec("UPDATE knowledge_update_items SET status='pending',processed_at=NULL WHERE id=? AND status='submitting'", it.ID).Error)
	}
	return requireChanged(cleanup.Exec("UPDATE knowledge_update_items SET status='independent',processed_at=CURRENT_TIMESTAMP,processed_by=?,revision=revision+1 WHERE id=? AND status='submitting'", documentActor(ctx), it.ID))
}

var errSourceHistory = errors.New("source document has version history")

// 已在事务中锁定来源和目标，历史记录保存用户确认时的名称和分数。
func recordDocumentMerge(tx *gorm.DB, actor string, target, source *types.Knowledge, p publication) error {
	if n, err := activeVersion(tx, source); err != nil {
		return err
	} else if n > 1 {
		return errSourceHistory
	}
	kb := target.KnowledgeBaseID
	if p.Decision != nil {
		if err := finishItem(tx, kb, *p.Decision, "merged", actor); err != nil {
			return err
		}
		return requireChanged(tx.Exec(`UPDATE knowledge_update_items SET target_name=?,target_score=(SELECT similarity FROM knowledge_update_candidates WHERE item_id=? AND knowledge_id=? AND revision=?) WHERE id=? AND knowledge_base_id=?`, target.FileName, p.Decision.ID, target.ID, p.Decision.TargetRevision, p.Decision.ID, kb))
	}
	batch, id := uuid.NewString(), uuid.NewString()
	if err := tx.Exec(`INSERT INTO knowledge_detection_batches(id,knowledge_base_id,initiator_id,client_id,threshold) VALUES(?,?,?,?,?)`, batch, kb, actor, batch, types.DefaultDocumentThreshold).Error; err != nil {
		return err
	}
	if err := tx.Exec(`INSERT INTO knowledge_detection_tasks(id,batch_id,knowledge_base_id,knowledge_id,item_key,mode,threshold,file_name,file_type,folder_path,uploaded_at,status) VALUES(?,?,?,?,?,'off',?,?,?,?,?,'completed')`, id, batch, kb, source.ID, id, types.DefaultDocumentThreshold, source.FileName, source.FileType, source.FolderPath, source.CreatedAt).Error; err != nil {
		return err
	}
	return tx.Exec(`INSERT INTO knowledge_update_items(task_id,knowledge_base_id,knowledge_id,source_revision,match_type,status,processed_by,processed_at,target_id,target_name) VALUES(?,?,?,?,'manual','merged',?,CURRENT_TIMESTAMP,?,?)`, id, kb, source.ID, p.SourceRevision, actor, target.ID, target.FileName).Error
}
