package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type retiredFile struct {
	ID, KnowledgeID, KnowledgeBaseID, BackendID, Ref string
	NextRunAt                                        time.Time
}

func (retiredFile) TableName() string { return "knowledge_retired_files" }

func (s *knowledgeService) removeManualChunks(ctx context.Context, kb *types.KnowledgeBase, id string, images []string) error {
	if s.db == nil || len(images) == 0 {
		return s.chunkRepo.DeleteChunksByKnowledgeID(ctx, id)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := repository.NewChunkRepository(tx).DeleteChunksByKnowledgeID(ctx, id); err != nil {
			return err
		}
		return registerRetiredFiles(tx, kb, id, images)
	})
}

// Delay recovery until the caller has either queued the parse or restored the old source.
func (s *knowledgeService) replaceSource(ctx context.Context, kb *types.KnowledgeBase, id, previous string, values map[string]any) (*retiredFile, error) {
	if s.db == nil {
		return nil, s.repo.UpdateKnowledgeColumns(ctx, id, values)
	}
	var job *retiredFile
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireChanged(tx.Model(&types.Knowledge{}).Where("id=? AND knowledge_base_id=? AND file_path=? AND parse_status<>?", id, kb.ID, previous, types.ParseStatusDeleting).Updates(values)); err != nil {
			return err
		}
		if previous == values["file_path"] || !isStoredImageURL(previous) {
			return nil
		}
		job = &retiredFile{ID: uuid.NewString(), KnowledgeID: id, KnowledgeBaseID: kb.ID, BackendID: storageBackendID(kb.StorageBackendID), Ref: previous, NextRunAt: time.Now().UTC().Add(5 * time.Minute)}
		return tx.Create(job).Error
	})
	return job, err
}

func registerRetiredFiles(tx *gorm.DB, kb *types.KnowledgeBase, id string, refs []string) error {
	seen := map[string]bool{}
	for _, ref := range refs {
		if seen[ref] || !isStoredImageURL(ref) {
			continue
		}
		seen[ref] = true
		job := retiredFile{ID: uuid.NewString(), KnowledgeID: id, KnowledgeBaseID: kb.ID, BackendID: storageBackendID(kb.StorageBackendID), Ref: ref, NextRunAt: time.Now().UTC()}
		if err := tx.Create(&job).Error; err != nil {
			return err
		}
	}
	return nil
}

// Retain a resource when it is still part of this document, including snapshots.
// Catalog references owned by other documents are checked by DeleteForOwners.
func (s *knowledgeService) releaseRetiredFile(ctx context.Context, job retiredFile) error {
	db := s.db.WithContext(ctx)
	var current types.Knowledge
	err := db.Select("id,knowledge_base_id,file_path,type,metadata").Where("id=?", job.KnowledgeID).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if current.FilePath == job.Ref {
		return nil
	}
	if current.IsManual() {
		meta, err := current.ManualMetadata()
		if err != nil {
			return err
		}
		if meta != nil && strings.Contains(meta.Content, job.Ref) {
			return nil
		}
	}
	refs, err := s.unarchivedImages(ctx, job.KnowledgeID, []string{job.Ref})
	if err != nil || len(refs) == 0 {
		return err
	}
	var count int64
	query := "strpos(content,?)>0 OR strpos(image_info,?)>0"
	if db.Dialector.Name() == "sqlite" {
		query = "instr(content,?)>0 OR instr(image_info,?)>0"
	}
	if err = db.Model(&types.Chunk{}).Where("knowledge_id=?", job.KnowledgeID).Where(query, job.Ref, job.Ref).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	if _, handle := types.ParseResourcePath(job.Ref); !handle {
		// Legacy provider paths do not have catalog ownership records.
		if err = db.Model(&types.Knowledge{}).Where("file_path=?", job.Ref).Count(&count).Error; err != nil || count != 0 {
			return err
		}
		if err = db.Model(&types.Chunk{}).Where(query, job.Ref, job.Ref).Count(&count).Error; err != nil || count != 0 {
			return err
		}
	}
	storage := s.storage()
	files, err := storage.resolveKBDeleteFiles(ctx, types.KBDeletePayload{KnowledgeBaseID: job.KnowledgeBaseID, StorageBackendID: job.BackendID}, nil, []string{job.Ref})
	if err != nil {
		return err
	}
	return storage.deleteKBDeleteFiles(ctx, []string{job.KnowledgeID}, files)
}

func (s *knowledgeService) retryRetiredFiles(ctx context.Context, id string) {
	if s.db == nil {
		return
	}
	db := s.db.WithContext(ctx)
	var jobs []retiredFile
	err := db.Transaction(func(tx *gorm.DB) error {
		now := time.Now().UTC()
		q := tx.Where("next_run_at<=?", now).Order("next_run_at,id").Limit(16)
		if id != "" {
			q = q.Where("knowledge_id=?", id)
		}
		if err := q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Find(&jobs).Error; err != nil {
			return err
		}
		if len(jobs) == 0 {
			return nil
		}
		return tx.Model(&jobs).Update("next_run_at", now.Add(5*time.Minute)).Error
	})
	if err != nil {
		logger.Warnf(ctx, "lease retired files: %v", err)
		return
	}
	for _, job := range jobs {
		if err = s.releaseRetiredFile(ctx, job); err == nil {
			err = db.Delete(&job).Error
		}
		if err != nil {
			logger.Warnf(ctx, "retired file cleanup %s: %v", job.ID, err)
		}
	}
}
