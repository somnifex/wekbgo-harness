package service

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"io"
	"slices"
	"time"

	"encoding/json"
	"github.com/lib/pq"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
)

// PostgreSQL stores native arrays. SQLite uses JSON so json_each can query
// paths and signatures without parsing PostgreSQL array literals.
func documentArray[T string | int32](db *gorm.DB, values []T) any {
	if db.Dialector.Name() == "postgres" {
		if values == nil {
			values = []T{}
		}
		return pq.Array(values)
	}
	if len(values) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(values)
	return string(b)
}

type maintenanceIDs []string

func (ids *maintenanceIDs) Scan(value any) error {
	var raw string
	switch v := value.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	}
	if len(raw) > 0 && raw[0] == '[' {
		return json.Unmarshal([]byte(raw), ids)
	}
	return (*pq.StringArray)(ids).Scan(value)
}

func lockDocument(tx *gorm.DB, key string) error {
	if tx.Dialector.Name() == "sqlite" {
		return nil
	} // BEGIN IMMEDIATE has already acquired the write lock.
	return tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?,0))", key).Error
}

// 发布事务只切换待清理的分块集合。清理始终重读数据库，避免提交结果未知时误删当前索引。
type versionMaintenance struct {
	ID, KnowledgeBaseID, KnowledgeID, SourceID string
	KBType                                     string `gorm:"column:kb_type"`
	VectorStoreID                              *string
	Dimension, VersionNumber                   int
	ChunkIDs                                   maintenanceIDs `gorm:"type:text[]"`
	Enrich                                     bool
}

func (s *knowledgeService) finishVersionMaintenance(ctx context.Context, id string) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	db := s.db.WithContext(ctx)
	var job versionMaintenance
	if err := db.Table("knowledge_version_maintenance").Where("id=?", id).Take(&job).Error; err != nil {
		logger.Warnf(ctx, "read version maintenance: %v", err)
		return
	}
	if err := s.cleanVersion(ctx, db, job); err != nil {
		logger.Warnf(ctx, "version maintenance %s: %v", id, err)
		return
	}
	if err := db.Exec("DELETE FROM knowledge_version_maintenance WHERE id=? AND (version_number=? OR version_number=0)", id, job.VersionNumber).Error; err != nil {
		logger.Warnf(ctx, "finish version maintenance: %v", err)
	}
}

func (s *knowledgeService) cleanVersion(ctx context.Context, db *gorm.DB, j versionMaintenance) error {
	// 后处理与过期索引分开重试。索引服务离线时仍可刷新 Wiki 与图谱。
	if j.VersionNumber > 0 {
		if err := s.refreshVersionReferences(ctx, db, j); err != nil {
			return err
		}
		if len(j.ChunkIDs) > 0 {
			if err := db.Exec("UPDATE knowledge_version_maintenance SET version_number=0 WHERE id=? AND version_number=?", j.ID, j.VersionNumber).Error; err != nil {
				return err
			}
		}
	}
	if len(j.ChunkIDs) == 0 {
		return nil
	}
	// A maintenance row can be observed after an ambiguous commit. Never
	// remove a chunk that is currently live, regardless of the row's state.
	for ids := range slices.Chunk([]string(j.ChunkIDs), 400) {
		var active int64
		if err := db.Model(&types.Chunk{}).Where("id IN ?", ids).Count(&active).Error; err != nil {
			return err
		}
		if active > 0 {
			return errors.New("maintenance references active chunks")
		}
	}
	engine, err := retriever.CreateRetrieveEngineForKB(ctx, s.retrieveEngine, s.ownership, j.VectorStoreID)
	if err != nil {
		return err
	}
	return engine.DeleteByChunkIDList(ctx, j.ChunkIDs, j.Dimension, j.KBType)
}

func (s *knowledgeService) refreshVersionReferences(ctx context.Context, db *gorm.DB, j versionMaintenance) error {
	var k types.Knowledge
	err := db.Where("id=? AND knowledge_base_id=?", j.KnowledgeID, j.KnowledgeBaseID).Take(&k).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	n, err := activeVersion(db, &k)
	if err != nil || n != j.VersionNumber {
		return err
	}
	kb, err := s.kbService.GetKnowledgeBaseByID(ctx, k.KnowledgeBaseID)
	if err != nil {
		return err
	}
	if s.wikiRepo != nil && kb.IsWikiEnabled() && j.SourceID != "" {
		source := &types.Knowledge{ID: j.SourceID, KnowledgeBaseID: kb.ID}
		refs := make(map[string]bool, len(j.ChunkIDs))
		for _, id := range j.ChunkIDs {
			refs[id] = true
		}
		if err := s.cleanupWikiReferences(ctx, source, refs); err != nil {
			return err
		}
	}
	if k.ParseStatus != types.ParseStatusCompleted {
		return nil
	}
	s.prepareWikiForReparse(ctx, &k)
	if kb.IsGraphEnabled() && s.graphEngine != nil {
		spaces := []types.NameSpace{{KnowledgeBase: kb.ID, Knowledge: k.ID}}
		if j.SourceID != "" {
			spaces = append(spaces, types.NameSpace{KnowledgeBase: kb.ID, Knowledge: j.SourceID})
		}
		if err := s.graphEngine.DelGraph(ctx, spaces); err != nil {
			return err
		}
	}
	if s.task == nil || !(kb.IsWikiAutoGenerateEnabled() || kb.IsGraphEnabled() || j.Enrich) {
		return nil
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := requireChanged(tx.Model(&k).Where("parse_status='completed' AND file_path=? AND knowledge_base_id=? AND (SELECT max(version_number) FROM knowledge_versions WHERE knowledge_id=?)=?", k.FilePath, kb.ID, k.ID, j.VersionNumber).Update("parse_status", types.ParseStatusProcessing)); err != nil {
			return err
		}

		if err := clearDocumentWork(tx, k.ID); err != nil {
			return err
		}
		_, attempt, err := NewSpanTracker(repository.NewKnowledgeSpanRepository(tx)).OpenAttempt(ctx, k.ID, "")
		if err != nil {
			return err
		}
		if err = registerDocumentWork(withAttempt(ctx, attempt), tx, kb, &k, nil, ProcessChunksOptions{}, !j.Enrich); err != nil {
			return err
		}
		return requireChanged(tx.Exec("UPDATE knowledge_version_maintenance SET version_number=0 WHERE id=? AND version_number=?", j.ID, j.VersionNumber))
	})
	if err == nil {
		s.dispatchDocumentWork(ctx, k.ID)
	}
	return err
}

func (s *knowledgeService) recoverVersionMaintenance(ctx context.Context) {
	var ids []string
	db := s.db.WithContext(ctx)
	var err error
	if db.Dialector.Name() == "sqlite" {
		now := time.Now().UTC()
		err = db.Raw(`UPDATE knowledge_version_maintenance SET next_run_at=? WHERE id=(SELECT id FROM knowledge_version_maintenance WHERE next_run_at<=? ORDER BY next_run_at,id LIMIT 1) RETURNING id`, now.Add(2*time.Minute), now).Scan(&ids).Error
	} else {
		err = db.Raw(`WITH due AS (SELECT id FROM knowledge_version_maintenance WHERE next_run_at<=now() ORDER BY next_run_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE knowledge_version_maintenance m SET next_run_at=now()+interval '2 minutes' FROM due WHERE m.id=due.id RETURNING m.id`).Scan(&ids).Error
	}
	if err != nil {
		logger.Warnf(ctx, "lease version maintenance: %v", err)
		return
	}
	for _, id := range ids {
		s.finishVersionMaintenance(ctx, id)
	}
}

// 旧的 file_hash 可能已随人工修订改变，只从原始文件补齐指纹。
func (s *knowledgeService) backfillOriginalHashes(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	db := s.db.WithContext(ctx)
	var files []types.Knowledge
	var err error
	if db.Dialector.Name() == "sqlite" {
		err = db.Transaction(func(tx *gorm.DB) error {
			now := time.Now().UTC()
			var ids []string
			if err := tx.Raw(`UPDATE knowledge_document_features SET hash_retry_at=? WHERE knowledge_id IN (
 SELECT f.knowledge_id FROM knowledge_document_features f JOIN knowledges k ON k.id=f.knowledge_id AND k.knowledge_base_id=f.knowledge_base_id
 WHERE k.source_file_hash IS NULL AND k.deleted_at IS NULL AND f.hash_retry_at<=? AND k.file_path<>'' ORDER BY f.hash_retry_at,f.knowledge_id LIMIT 8) RETURNING knowledge_id`, now.Add(time.Hour), now).Scan(&ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				return nil
			}
			return tx.Where("id IN ?", ids).Find(&files).Error
		})
	} else {
		err = db.Raw(`WITH due AS (SELECT f.knowledge_id FROM knowledge_document_features f JOIN knowledges k ON k.id=f.knowledge_id
 WHERE k.source_file_hash IS NULL AND k.deleted_at IS NULL AND f.hash_retry_at<=now() AND k.file_path<>'' ORDER BY f.hash_retry_at,f.knowledge_id LIMIT 8 FOR UPDATE OF f SKIP LOCKED),
 leased AS (UPDATE knowledge_document_features f SET hash_retry_at=now()+interval '1 hour' FROM due WHERE f.knowledge_id=due.knowledge_id RETURNING f.knowledge_id)
 SELECT k.* FROM knowledges k JOIN leased l ON k.id=l.knowledge_id`).Scan(&files).Error
	}
	if err != nil {
		logger.Warnf(ctx, "lease original fingerprints: %v", err)
		return
	}
	for _, file := range files {
		kb, err := s.kbService.GetKnowledgeBaseByID(ctx, file.KnowledgeBaseID)
		if err != nil {
			continue
		}
		fs, err := s.resolveFileServiceForPath(ctx, kb, file.FilePath)
		if err != nil {
			continue
		}
		r, err := fs.GetFile(ctx, file.FilePath)
		if err != nil {
			continue
		}
		h := md5.New()
		n, err := io.Copy(h, r)
		r.Close()
		if err != nil || n != file.FileSize {
			continue
		}
		if err = db.Model(&file).Where("source_file_hash IS NULL AND file_path=? AND knowledge_base_id=?", file.FilePath, kb.ID).UpdateColumn("source_file_hash", hex.EncodeToString(h.Sum(nil))).Error; err != nil {
			logger.Warnf(ctx, "save original fingerprint: %v", err)
		}
	}
}

func (s *knowledgeService) MaintainDocumentVersions(ctx context.Context) {
	s.dispatchDocumentWork(ctx, "")
	s.recoverQuestionIndexes(ctx)
	s.recoverDocumentTasks(ctx)
	s.recoverVersionMaintenance(ctx)
	s.retryRetiredFiles(ctx, "")
	s.backfillOriginalHashes(ctx)
}
