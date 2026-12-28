package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/access/policy"
	app "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type detectionPayload struct {
	ID      string `json:"id"`
	Attempt int    `json:"attempt"`
}
type detectionTask struct {
	ID, BatchID, KnowledgeBaseID, KnowledgeID, ItemKey     string
	Mode, FileName, FileType, FolderPath, FileHash, Status string
	Threshold, Attempt                                     int
	TargetID, TargetRevision, Note                         string
	OriginalHash                                           string `gorm:"-"`
	ParseStatus                                            string `gorm:"->;-:migration"`
	Warning                                                string `gorm:"-"`
}

func (detectionTask) TableName() string { return "knowledge_detection_tasks" }
func (j detectionTask) resultID() string {
	if j.TargetID != "" && j.Status == "completed" {
		return j.TargetID
	}
	return j.KnowledgeID
}
func documentActor(ctx context.Context) string {
	c := types.CallerFromContext(ctx)
	if c.KeyID != 0 {
		return fmt.Sprintf("key-%d-%s", c.KeyID, c.UserID)
	}
	return c.UserID
}

func requireDocumentActions(ctx context.Context, kb string, actions ...policy.Action) error {
	for _, a := range actions {
		if ok, err := access.CheckPolicy(ctx, kb, a); err != nil || !ok {
			return app.NewForbiddenError("document action denied")
		}
	}
	return nil
}

func validateDetection(d types.DocumentDetection) error {
	if d.Mode != "off" && d.Mode != "quick" && d.Mode != "deep" {
		return app.NewBadRequestError("invalid detection mode")
	}
	if len(d.Note) > 2000 || len(d.BatchID) > 64 || len(d.ItemID) > 64 || len(d.KnowledgeIDs) > 1000 {
		return app.NewBadRequestError("invalid detection parameters")
	}
	return validateUpdateThreshold(types.KnowledgeBaseTypeDocument, d.Threshold)
}

func (s *knowledgeService) CreateDetectedFile(ctx context.Context, kbID string, file *multipart.FileHeader, meta map[string]string, multi *bool, name string, tags []string, channel string, overrides *types.KnowledgeProcessOverrides, d types.DocumentDetection) (*types.Knowledge, error) {
	if meta["datasource_id"] != "" {
		return nil, app.NewBadRequestError("同步文档不支持版本上传")
	}
	if d.Mode == "" {
		d.Mode = "off"
	}
	if err := validateDetection(d); err != nil {
		return nil, err
	}
	return s.createKnowledgeFromFile(ctx, kbID, file, meta, multi, name, tags, channel, overrides, nil, &d)
}

// 所有请求使用同一批次的继承值。第一个文件的单独覆盖不改变批次默认值。
func (s *knowledgeService) detectionBatch(ctx context.Context, kb *types.KnowledgeBase, d types.DocumentDetection) (string, int, error) {
	if d.BatchID == "" {
		d.BatchID = uuid.NewString()
	}
	actor := documentActor(ctx)
	db := s.db.WithContext(ctx)
	var b struct {
		ID        string
		Threshold int
	}
	find := func() error {
		return db.Table("knowledge_detection_batches").Select("id,threshold").Where("knowledge_base_id=? AND initiator_id=? AND client_id=?", kb.ID, actor, d.BatchID).Take(&b).Error
	}
	e := find()
	if errors.Is(e, gorm.ErrRecordNotFound) {
		threshold := types.DefaultDocumentThreshold
		if kb.UpdateThreshold != nil {
			threshold = *kb.UpdateThreshold
		} else if s.settings != nil {
			row, err := s.settings.Get(ctx, types.DocumentThresholdKey)
			if err != nil {
				return "", 0, err
			}
			if row != nil {
				n, err := row.AsInt()
				if err != nil {
					return "", 0, err
				}
				threshold = int(n)
			}
		}
		if err := db.Exec("INSERT INTO knowledge_detection_batches(knowledge_base_id,initiator_id,client_id,threshold) VALUES (?,?,?,?) ON CONFLICT DO NOTHING", kb.ID, actor, d.BatchID, threshold).Error; err != nil {
			return "", 0, err
		}
		e = find()
	}
	if d.Threshold != nil && d.Mode != "off" {
		b.Threshold = *d.Threshold
	}
	return b.ID, b.Threshold, e
}

func (s *knowledgeService) prepareDetection(ctx context.Context, kb *types.KnowledgeBase, d types.DocumentDetection, name, folder, hash string) (*detectionTask, *types.Knowledge, error) {
	if d.TargetID != "" {
		if err := requireDocumentActions(ctx, kb.ID, policy.ContentEdit, policy.AssetView); err != nil {
			return nil, nil, err
		}
	}
	batch, threshold, err := s.detectionBatch(ctx, kb, d)
	if err != nil {
		return nil, nil, err
	}
	if d.ItemID == "" {
		d.ItemID = uuid.NewString()
	}
	j := &detectionTask{ID: uuid.NewString(), BatchID: batch, KnowledgeBaseID: kb.ID, ItemKey: d.ItemID, Mode: d.Mode, Threshold: threshold, FileName: name, FileType: getFileType(name), FileHash: hash, FolderPath: folder, Status: "waiting", TargetID: d.TargetID, TargetRevision: d.TargetRevision, Note: d.Note}
	var prior detectionTask
	res := s.db.WithContext(ctx).Where("batch_id=? AND item_key=?", batch, d.ItemID).Limit(1).Find(&prior)
	if res.Error != nil {
		return nil, nil, res.Error
	}
	if res.RowsAffected > 0 {
		if prior.FileHash != hash || prior.TargetID != d.TargetID || prior.TargetRevision != d.TargetRevision || prior.FileName != name || prior.FolderPath != folder {
			return nil, nil, app.NewConflictError("upload item changed")
		}
		k, err := s.repo.GetKnowledgeByID(ctx, prior.resultID())
		if err != nil || k == nil || k.KnowledgeBaseID != kb.ID {
			return nil, nil, app.NewConflictError("upload no longer available")
		}
		if prior.Status == "duplicate" {
			return nil, k, types.NewDuplicateFileError(k)
		}
		return nil, k, nil
	}
	if d.TargetID != "" {
		target, err := loadUpdateFile(s.db.WithContext(ctx), kb.ID, d.TargetID)
		if err != nil {
			return nil, nil, err
		}
		rev, err := documentRevision(s.db.WithContext(ctx), target)
		if err != nil {
			return nil, nil, err
		}
		if d.TargetRevision == "" || rev != d.TargetRevision {
			return nil, nil, app.NewConflictError("document changed")
		}
		j.OriginalHash = target.FileHash
		if target.SourceFileHash != nil {
			j.OriginalHash = *target.SourceFileHash
		}
	}
	return j, nil, nil
}

// 文件上传可能并行完成，持久化前按库、类型、原件指纹串行复核。
// 相同上传项重放返回第一次的结果，同内容的其他项各自生成可处理的重复记录。
func (s *knowledgeService) createWithDetection(ctx context.Context, k *types.Knowledge, j *detectionTask) (*types.Knowledge, error) {
	var existing *types.Knowledge
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDocument(tx, j.KnowledgeBaseID+"/"+j.FileType+"/"+j.FileHash); err != nil {
			return err
		}
		var prior detectionTask
		res := tx.Where("batch_id=? AND item_key=?", j.BatchID, j.ItemKey).Limit(1).Find(&prior)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 0 {
			if prior.FileHash != j.FileHash || prior.FileName != j.FileName || prior.TargetID != j.TargetID || prior.TargetRevision != j.TargetRevision || prior.FolderPath != j.FolderPath {
				return app.NewConflictError("upload item changed")
			}
			*j = prior
			existing = &types.Knowledge{}
			return tx.Where("knowledge_base_id=? AND id=?", j.KnowledgeBaseID, j.resultID()).Take(existing).Error
		}
		if j.TargetID == "" {
			var found types.Knowledge
			res = tx.Where("knowledge_base_id=? AND type='file' AND NOT version_stage AND coalesce(source_file_hash,file_hash)=? AND lower(file_type)=lower(?) AND parse_status NOT IN ('deleting','failed')", j.KnowledgeBaseID, j.FileHash, j.FileType).Limit(1).Find(&found)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected > 0 {
				existing = &found
				j.KnowledgeID = found.ID
				j.Status = "duplicate"
				if err := tx.Create(j).Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO knowledge_update_items(task_id,knowledge_base_id,knowledge_id,source_revision,match_type) VALUES(?,?,?,?,'file')", j.ID, j.KnowledgeBaseID, found.ID, j.FileHash).Error
			}
		}
		if k == nil {
			return app.NewConflictError("document changed")
		}
		j.KnowledgeID = k.ID
		if err := tx.Create(k).Error; err != nil {
			return err
		}
		return tx.Create(j).Error
	})
	if err != nil {
		return nil, err
	}
	if existing != nil && j.Status == "duplicate" {
		return existing, types.NewDuplicateFileError(existing)
	}
	return existing, nil
}

func (s *knowledgeService) DetectDocuments(ctx context.Context, id string, d types.DocumentDetection) (int64, error) {
	if err := requireDocumentActions(ctx, id, policy.AssetView, policy.ContentEdit); err != nil {
		return 0, err
	}
	if err := validateDetection(d); err != nil {
		return 0, err
	}
	kb, err := s.kbService.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		return 0, err
	}
	if kb.Type != types.KnowledgeBaseTypeDocument {
		return 0, app.NewBadRequestError("document library required")
	}
	batch, threshold, err := s.detectionBatch(ctx, kb, d)
	if err != nil {
		return 0, err
	}
	return insertDetections(s.db.WithContext(ctx), id, d, batch, threshold)
}

func insertDetections(db *gorm.DB, id string, d types.DocumentDetection, batch string, threshold int) (int64, error) {
	q := db.Model(&types.Knowledge{}).Select("id").Where("knowledge_base_id=? AND "+localDocument, id)
	if len(d.KnowledgeIDs) > 0 {
		q = q.Where("id IN ?", d.KnowledgeIDs)
	}
	if d.Folder != nil && *d.Folder != "" {
		q = q.Where("folder_path=? OR substr(folder_path,1,length(?))=?", *d.Folder, *d.Folder+"/", *d.Folder+"/")
	}
	if d.From != nil {
		q = q.Where("created_at>=?", d.From)
	}
	if d.To != nil {
		q = q.Where("created_at<?", d.To)
	}
	res := db.Exec(`INSERT INTO knowledge_detection_tasks(batch_id,knowledge_base_id,knowledge_id,item_key,mode,threshold,file_name,file_type,folder_path,file_hash,uploaded_at)
 SELECT ?,knowledge_base_id,id,id,?,?,file_name,file_type,folder_path,coalesce(source_file_hash,file_hash,''),created_at FROM knowledges WHERE id IN (?) ON CONFLICT DO NOTHING`, batch, d.Mode, threshold, q)
	return res.RowsAffected, res.Error
}

// 等待解析的文件不占用 worker。短租约覆盖入队与崩溃恢复，attempt 区分过期投递。
func (s *knowledgeService) DispatchDocumentDetections(ctx context.Context) {
	db := s.db.WithContext(ctx)
	var jobs []detectionTask
	var err error
	if db.Dialector.Name() == "sqlite" {
		err = db.Transaction(func(tx *gorm.DB) error {
			now := time.Now().UTC()
			if err := tx.Raw(`SELECT l.*,CASE WHEN l.target_id<>'' AND NOT EXISTS (SELECT 1 FROM knowledges t WHERE t.id=l.target_id AND t.knowledge_base_id=l.knowledge_base_id AND t.deleted_at IS NULL AND t.parse_status<>'deleting') THEN 'cancelled' ELSE k.parse_status END AS parse_status
 FROM knowledge_detection_tasks l LEFT JOIN knowledges k ON k.id=l.knowledge_id AND k.knowledge_base_id=l.knowledge_base_id AND k.deleted_at IS NULL
 WHERE l.status IN ('waiting','running') AND l.next_run_at<=? ORDER BY l.next_run_at,l.id LIMIT 32`, now).Scan(&jobs).Error; err != nil {
				return err
			}
			if len(jobs) == 0 {
				return nil
			}
			ids := make([]string, len(jobs))
			for i := range jobs {
				ids[i] = jobs[i].ID
			}
			return tx.Exec("UPDATE knowledge_detection_tasks SET next_run_at=? WHERE id IN ? AND status IN ('waiting','running') AND next_run_at<=?", now.Add(time.Minute), ids, now).Error
		})
	} else {
		err = db.Raw(`WITH due AS (SELECT id FROM knowledge_detection_tasks WHERE status IN ('waiting','running') AND next_run_at<=now() ORDER BY next_run_at,id LIMIT 32 FOR UPDATE SKIP LOCKED)
 , leased AS (UPDATE knowledge_detection_tasks t SET next_run_at=now()+interval '1 minute' FROM due WHERE t.id=due.id RETURNING t.*)
 SELECT l.*,CASE WHEN l.target_id<>'' AND NOT EXISTS (SELECT 1 FROM knowledges t WHERE t.id=l.target_id AND t.knowledge_base_id=l.knowledge_base_id AND t.deleted_at IS NULL AND t.parse_status<>'deleting') THEN 'cancelled' ELSE k.parse_status END AS parse_status FROM leased l LEFT JOIN knowledges k ON k.id=l.knowledge_id AND k.knowledge_base_id=l.knowledge_base_id AND k.deleted_at IS NULL`).Scan(&jobs).Error
	}
	if err != nil {
		logger.Errorf(ctx, "document detection dispatch: %v", err)
		return
	}
	for _, j := range jobs {
		base := db.Model(&detectionTask{}).Where("id=? AND attempt=? AND status IN ('waiting','running')", j.ID, j.Attempt)
		switch j.ParseStatus {
		case types.ParseStatusCompleted:
			res := base.Updates(map[string]any{"status": "running", "next_run_at": time.Now().UTC().Add(20 * time.Minute), "attempt": j.Attempt + 1})
			if res.RowsAffected != 1 {
				continue
			}
			data, _ := json.Marshal(detectionPayload{j.ID, j.Attempt + 1})
			if _, err := s.task.Enqueue(asynq.NewTask(types.TypeDocumentDetection, data, asynq.Queue(types.QueueMaintenance), asynq.Timeout(15*time.Minute), asynq.MaxRetry(0))); err != nil {
				db.Model(&detectionTask{}).Where("id=? AND attempt=? AND status='running'", j.ID, j.Attempt+1).Updates(map[string]any{"status": "waiting", "next_run_at": time.Now().UTC().Add(10 * time.Second)})
			}
		case types.ParseStatusProcessing, types.ParseStatusPending, types.ParseStatusFinalizing:
			base.Update("next_run_at", time.Now().UTC().Add(10*time.Second))
		case types.ParseStatusFailed:
			base.Updates(map[string]any{"status": "failed", "error_message": "parse_failed", "updated_at": time.Now().UTC()})
		default:
			base.Updates(map[string]any{"status": "cancelled", "updated_at": time.Now().UTC()})
		}
	}
}

func (s *knowledgeService) recoverDocumentTasks(ctx context.Context) {
	db := s.db.WithContext(ctx)
	if err := db.Exec(`UPDATE knowledge_update_items AS i SET status=CASE WHEN k.parse_status IN ('pending','failed') THEN 'pending' ELSE 'independent' END,
	 revision=revision+1 FROM knowledges k WHERE i.status='submitting' AND i.processed_at<?
	 AND k.id=i.target_id AND k.knowledge_base_id=i.knowledge_base_id`, time.Now().UTC().Add(-20*time.Minute)).Error; err != nil {
		logger.Warnf(ctx, "recover document copies: %v", err)
	}
	var rows []detectionTask
	var err error
	if db.Dialector.Name() == "sqlite" {
		now := time.Now().UTC()
		err = db.Raw(`UPDATE knowledge_detection_tasks SET status='cancelled',next_run_at=? WHERE id IN (
 SELECT t.id FROM knowledge_detection_tasks t JOIN knowledges k ON k.id=t.knowledge_id AND k.knowledge_base_id=t.knowledge_base_id
 AND k.version_stage AND k.deleted_at IS NULL WHERE t.target_id<>'' AND t.status IN ('cancelled','failed') AND t.next_run_at<=?
 AND (t.status='cancelled' OR t.updated_at<?) AND k.parse_status NOT IN ('processing','finalizing') ORDER BY t.updated_at,t.id LIMIT 8) RETURNING *`, now.Add(20*time.Minute), now, now.Add(-7*24*time.Hour)).Scan(&rows).Error
	} else {
		err = db.Raw(`WITH due AS (SELECT t.id FROM knowledge_detection_tasks t JOIN knowledges k
	 ON k.id=t.knowledge_id AND k.knowledge_base_id=t.knowledge_base_id AND k.version_stage AND k.deleted_at IS NULL
	 WHERE t.target_id<>'' AND t.status IN ('cancelled','failed') AND t.next_run_at<=now()
	 AND (t.status='cancelled' OR t.updated_at<now()-interval '7 days') AND k.parse_status NOT IN ('processing','finalizing')
	 ORDER BY t.updated_at LIMIT 8 FOR UPDATE OF t SKIP LOCKED)
	 UPDATE knowledge_detection_tasks t SET status='cancelled',next_run_at=now()+interval '20 minutes'
	 FROM due WHERE t.id=due.id RETURNING t.*`).Scan(&rows).Error
	}
	if err != nil {
		logger.Warnf(ctx, "find expired versions: %v", err)
		return
	}
	for _, j := range rows {
		if err := deleteReferencedKnowledge(ctx, s, j.KnowledgeBaseID, []string{j.KnowledgeID}); err != nil {
			logger.Warnf(ctx, "clean expired version %s: %v", j.ID, err)
		}
	}
}

func (s *knowledgeService) ProcessDocumentDetection(ctx context.Context, t *asynq.Task) error {
	var p detectionPayload
	if json.Unmarshal(t.Payload(), &p) != nil {
		return asynq.SkipRetry
	}
	id, attempt := p.ID, p.Attempt
	db := s.db.WithContext(ctx)
	var j detectionTask
	if err := db.Where("id=? AND attempt=? AND status='running'", id, attempt).Take(&j).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	var err error
	if j.TargetID != "" {
		err = s.publishStaged(ctx, j)
	} else {
		err = s.detectFile(ctx, j)
	}
	status := "completed"
	if err != nil {
		status = "failed"
		j.Warning = "detection_failed"
		if j.TargetID != "" {
			j.Warning = "publish_failed"
		}
		logger.Errorf(ctx, "detection %s: %v", j.ID, err)
	}
	return db.Model(&detectionTask{}).Where("id=? AND attempt=? AND status='running'", id, j.Attempt).Updates(map[string]any{"status": status, "error_message": j.Warning, "updated_at": time.Now().UTC()}).Error
}

func lockDetection(tx *gorm.DB, j detectionTask) error {
	var current detectionTask
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND status='running' AND attempt=?", j.ID, j.Attempt).Take(&current).Error
}
