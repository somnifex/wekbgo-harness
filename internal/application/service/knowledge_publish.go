package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/application/repository"
	werrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func swapDocumentChunks(tx *gorm.DB, kb string, ids []string, v versionSnapshot) error {
	if err := tx.Where("knowledge_id IN ? AND knowledge_base_id=?", ids, kb).Delete(&types.Chunk{}).Error; err != nil {
		return err
	}
	if len(v.Chunks) == 0 {
		return nil
	}
	return v.storeChunks(tx)
}

// The maintenance row initially points at the unpublished IDs. The publish
// transaction switches it to the retired IDs and their original dimension.
type stagedParse struct {
	retireFiles   []string
	doc           types.Knowledge
	revision      string
	snapshot      versionSnapshot
	maintenanceID string
	oldDimension  int
}

func (s *knowledgeService) stageParse(ctx context.Context, kb *types.KnowledgeBase, k *types.Knowledge, rows []*types.Chunk, parsed []types.ParsedChunk, model embedding.Embedder) (*stagedParse, error) {
	staged := &stagedParse{doc: *k}
	if s.db == nil {
		return staged, nil
	}
	db := s.db.WithContext(ctx)
	revision, err := documentRevision(db, k)
	if err != nil {
		return nil, err
	}
	staged.revision = revision
	for _, row := range rows {
		staged.snapshot.Chunks = append(staged.snapshot.Chunks, *row)
	}
	fresh := staged.snapshot.rekey(k.ID)
	mapped := make(map[string]string, len(rows))
	for i, row := range rows {
		mapped[row.ID] = fresh[i]
		*row = staged.snapshot.Chunks[i]
	}
	for i := range parsed {
		parsed[i].ChunkID = mapped[parsed[i].ChunkID]
	}
	if k.VersionStage {
		return staged, nil
	}
	dimension := 0
	if model != nil {
		dimension = model.GetDimensions()
	}
	staged.oldDimension = dimension
	if hasPreviousIndexedContent(k) && k.EmbeddingModelID != "" && k.EmbeddingModelID != kb.EmbeddingModelID {
		old, err := s.modelService.GetEmbeddingModel(ctx, k.EmbeddingModelID)
		if err != nil {
			return nil, err
		}
		staged.oldDimension = old.GetDimensions()
	}
	if model == nil && staged.oldDimension == 0 {
		return staged, nil
	}
	staged.maintenanceID, err = stageChunkIndexes(db, kb, k.ID, dimension, fresh)
	return staged, err
}

func stageChunkIndexes(db *gorm.DB, kb *types.KnowledgeBase, docID string, dimension int, ids []string) (string, error) {
	id := uuid.NewString()
	err := db.Exec("INSERT INTO knowledge_version_maintenance(id,knowledge_base_id,knowledge_id,vector_store_id,dimension,kb_type,chunk_ids,next_run_at) VALUES (?,?,?,?,?,?,?,?)", id, kb.ID, docID, kb.VectorStoreID, dimension, kb.Type, documentArray(db, ids), time.Now().UTC().Add(2*time.Hour)).Error
	return id, err
}

func (s *knowledgeService) publishParse(ctx context.Context, kb *types.KnowledgeBase, k *types.Knowledge, stage *stagedParse, parsed []types.ParsedChunk, opts ProcessChunksOptions) error {
	attempt := attemptFromCtx(ctx)
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockDocument(tx, kb.ID); err != nil {
			return err
		}
		conflict := werrors.NewConflictError("文档或存储配置已更新")
		lock := clause.Locking{Strength: "UPDATE"}
		var currentKB types.KnowledgeBase
		if err := tx.Clauses(lock).Where("id=?", kb.ID).Take(&currentKB).Error; err != nil {
			return err
		}
		if currentKB.EmbeddingModelID != kb.EmbeddingModelID || !sameBinding(currentKB.VectorStoreID, kb.VectorStoreID) || currentKB.Type != kb.Type {
			return conflict
		}
		var current types.Knowledge
		if err := tx.Clauses(lock).Where("id=? AND knowledge_base_id=?", k.ID, kb.ID).Take(&current).Error; err != nil {
			return err
		}
		if current.ParseStatus != types.ParseStatusProcessing && current.ParseStatus != types.ParseStatusPending {
			return conflict
		}
		before := stage.doc
		if current.FilePath != before.FilePath || current.FileHash != before.FileHash || current.Source != before.Source || current.Title != before.Title || current.StorageSize != before.StorageSize || current.EmbeddingModelID != before.EmbeddingModelID || current.VersionStage != before.VersionStage {
			return conflict
		}
		if current.IsManual() {
			old, err := before.ManualMetadata()
			if err != nil {
				return err
			}
			now, err := current.ManualMetadata()
			if err != nil {
				return err
			}
			if old == nil || now == nil || old.Version != now.Version || old.Content != now.Content {
				return conflict
			}
		}
		latest, err := repository.NewKnowledgeSpanRepository(tx).LatestAttempt(ctx, k.ID)
		if err != nil {
			return err
		}
		if latest != attempt {
			return conflict
		}
		var retired []string
		if err = tx.Model(&types.Chunk{}).Clauses(lock).Where("knowledge_id=? AND knowledge_base_id=?", k.ID, kb.ID).Order("id").Pluck("id", &retired).Error; err != nil {
			return err
		}
		rev, err := documentRevision(tx, &current)
		if err != nil {
			return err
		}
		if rev != stage.revision {
			return conflict
		}
		if err = swapDocumentChunks(tx, kb.ID, []string{k.ID}, stage.snapshot); err != nil {
			return err
		}
		updates := map[string]any{"parse_status": k.ParseStatus, "enable_status": k.EnableStatus, "storage_size": k.StorageSize, "description": k.Description, "summary_status": k.SummaryStatus, "embedding_model_id": k.EmbeddingModelID, "processed_at": k.ProcessedAt, "error_message": k.ErrorMessage, "updated_at": k.UpdatedAt}
		if err = requireChanged(tx.Model(&current).Updates(updates)); err != nil {
			var state interface{ SQLState() string }
			if errors.As(err, &state) && state.SQLState() == "P5070" {
				return types.NewStorageQuotaExceededError()
			}
			return err
		}
		if stage.maintenanceID != "" {
			if err = requireChanged(tx.Exec("UPDATE knowledge_version_maintenance SET chunk_ids=?,dimension=?,next_run_at=? WHERE id=? AND version_number=0", documentArray(tx, retired), stage.oldDimension, time.Now().UTC(), stage.maintenanceID)); err != nil {
				return err
			}
		}
		if err = tx.Where("scope=? AND scope_id=?", documentScope, k.ID).Delete(&types.TaskPendingOp{}).Error; err != nil {
			return err
		}
		if err = registerRetiredFiles(tx, kb, k.ID, stage.retireFiles); err != nil {
			return err
		}
		return registerDocumentWork(ctx, tx, kb, k, parsed, opts, false)
	})
}

func sameBinding(a, b *string) bool { return a == nil && b == nil || a != nil && b != nil && *a == *b }

func (s *knowledgeService) indexStaged(ctx context.Context, k *types.Knowledge, chunks []*types.Chunk, index func([]*types.IndexInfo) error) error {
	for batch := range slices.Chunk(chunks, 200) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if s.currentAttemptSuperseded(ctx, k.ID) {
			return fmt.Errorf("document attempt superseded")
		}
		infos := make([]*types.IndexInfo, 0, len(batch))
		for _, chunk := range batch {
			infos = append(infos, &types.IndexInfo{Content: buildKnowledgeIndexContent(k, chunk.EmbeddingContent()), SourceID: chunk.ID, SourceType: types.ChunkSourceType, ChunkID: chunk.ID, KnowledgeID: k.ID, KnowledgeBaseID: k.KnowledgeBaseID, IsEnabled: true})
		}
		if err := index(infos); err != nil {
			return err
		}
	}
	return nil
}
