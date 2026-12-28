package service

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"time"

	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWikiRetryUnavailable = errors.New("wiki retry unavailable")

// Resolve active jobs before historical results. Filter before pagination and
// never expose the stored plan or the model input in a list response.
func (s *DocumentProgressService) WikiDocuments(ctx context.Context, kb, status string, page, size int) (*types.WikiDocuments, error) {
	out := &types.WikiDocuments{Documents: []types.WikiDocument{}}
	base := s.query(ctx, DocumentProgressFilter{KnowledgeBaseID: kb, Status: "all"}).Where("NOT k.version_stage").
		Joins("LEFT JOIN task_pending_ops job ON job.id=(SELECT MAX(p.id) FROM task_pending_ops p WHERE "+s.pendingSQL()+")").
		Joins("LEFT JOIN wiki_ingest_plans wp ON wp.pending_op_id=job.id").
		Joins(`LEFT JOIN (SELECT pending_op_id,COUNT(*) AS total,SUM(CASE WHEN handed_off THEN 1 ELSE 0 END) AS done,SUM(CASE WHEN attempts>1 THEN attempts-1 ELSE 0 END) AS retries FROM wiki_ingest_page_progress GROUP BY pending_op_id) pg ON pg.pending_op_id=job.id`).
		Joins(`LEFT JOIN (SELECT *,ROW_NUMBER() OVER (PARTITION BY knowledge_base_id,knowledge_id,source_attempt ORDER BY updated_at DESC,source_revision) AS rn FROM wiki_ingest_results WHERE knowledge_base_id=?) wr ON wr.knowledge_id=k.id AND wr.knowledge_base_id=k.knowledge_base_id AND wr.source_attempt=`+documentAttemptSQL+" AND wr.rn=1", kb).
		Select(`k.id AS knowledge_id,COALESCE(NULLIF(k.title,''),k.file_name,'') AS title,k.parse_status,
 CASE WHEN job.claimed_at>=? THEN 'running' WHEN job.id IS NOT NULL THEN 'pending' ELSE COALESCE(wr.wiki_status,'not_started') END AS wiki_status,
 wr.updated_at AS wiki_updated_at,
 COALESCE(wp.attempts,wr.attempts,0) AS attempts,COALESCE(job.fail_count,wr.fail_count,0) AS fail_count,
 COALESCE(wp.model_calls,wr.model_calls,0) AS model_calls,COALESCE(wp.reported_calls,wr.reported_calls,0) AS reported_calls,COALESCE(wp.tokens,wr.tokens,0) AS tokens,
 COALESCE(pg.total,wr.pages_total,0) AS pages_total,COALESCE(pg.done,wr.pages_done,0) AS pages_done,COALESCE(pg.retries,wr.page_retries,0) AS page_retries,
 CASE WHEN job.id IS NULL THEN COALESCE(wr.last_error,'') ELSE '' END AS last_error,
 CASE WHEN job.id IS NULL AND wr.snapshot<>'' AND wr.wiki_status IN ('partial','failed') AND `+s.wikiAutoGenerateSQL()+` THEN TRUE ELSE FALSE END AS can_retry`, time.Now().UTC().Add(-WikiClaimStaleAfter()))
	query := func() *gorm.DB { return s.db.WithContext(ctx).Table("(?) AS docs", base) }
	if err := query().Where("wiki_status IN ('partial','failed')").Count(&out.FailedTotal).Error; err != nil {
		return nil, err
	}
	q := query()
	if status != "" {
		q = q.Where("wiki_status=?", status)
	}
	if err := q.Count(&out.Total).Error; err != nil {
		return nil, err
	}
	if err := q.Order("knowledge_id").Offset((page - 1) * size).Limit(size).Scan(&out.Documents).Error; err != nil {
		return nil, err
	}
	return out, nil
}

func (s *DocumentProgressService) RetryWikiDocuments(ctx context.Context, kb string, ids []string, registry interfaces.RetrieveEngineRegistry, stores retriever.StoreAvailability) (int, error) {
	unique := map[string]bool{}
	var ordered []string
	for _, id := range ids {
		if id == "" || !validWikiStartKnowledgeID(id) {
			return 0, ErrWikiRetryUnavailable
		}
		if !unique[id] {
			ordered = append(ordered, id)
			unique[id] = true
		}
	}
	if len(ordered) == 0 || len(ordered) > 100 || kb == "" || s.task == nil {
		return 0, ErrWikiRetryUnavailable
	}
	sort.Strings(ordered)
	var binding types.KnowledgeBase
	if err := s.db.WithContext(ctx).Where("id=?", kb).Take(&binding).Error; err != nil {
		return 0, err
	}
	if binding.HasVectorStore() {
		if err := retriever.VerifyBinding(ctx, registry, stores, *binding.VectorStoreID); err != nil {
			return 0, err
		}
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", kb).Take(&current).Error; err != nil {
			return err
		}
		if !current.IsWikiEnabled() || !current.IsWikiAutoGenerateEnabled() || !current.SharesStoreWith(&binding) || current.EmbeddingModelID != binding.EmbeddingModelID {
			return ErrWikiRetryUnavailable
		}
		for _, id := range ordered {
			if err := restoreWikiDocument(tx, kb, id); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return len(ordered), enqueueWikiIngestTrigger(ctx, s.task, kb)
}
func restoreWikiDocument(tx *gorm.DB, kb, id string) error {
	attempt, rev, err := wikiSourceIdentity(tx, kb, id)
	if err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&types.Knowledge{}).Where("knowledge_base_id=? AND id=? AND parse_status=? AND enable_status='enabled' AND NOT version_stage", kb, id, types.ParseStatusCompleted).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return ErrWikiRetryUnavailable
	}
	if err := tx.Model(&types.Chunk{}).Where("knowledge_id=? AND knowledge_base_id=? AND is_enabled AND index_status='ready' AND chunk_type IN ?", id, kb, []string{"text", "image_ocr", ""}).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return ErrWikiRetryUnavailable
	}
	if err := tx.Model(&types.TaskPendingOp{}).Where("task_type=? AND scope=? AND scope_id=? AND dedup_key=?", wikiTaskType, wikiTaskScope, kb, id).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrWikiRetryUnavailable
	}
	var result types.WikiIngestResult
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("knowledge_base_id=? AND knowledge_id=? AND source_attempt=? AND source_revision=? AND wiki_status IN ('partial','failed')", kb, id, attempt, rev).Take(&result).Error; err != nil {
		return err
	}
	var snap types.WikiRecoverySnapshot
	if err := json.Unmarshal([]byte(result.Snapshot), &snap); err != nil {
		return ErrWikiRetryUnavailable
	}
	p := &snap.Plan
	if p.FormatVersion != 1 || p.KnowledgeBaseID != kb || p.KnowledgeID != id || p.SourceAttempt != attempt || p.SourceRevision == "" || p.SourceRevision != rev {
		return ErrWikiRetryUnavailable
	}
	raw, err := json.Marshal(WikiPendingOp{KnowledgeID: id, Op: WikiOpIngest, Attempt: attempt, Language: p.Language, ManualRetry: true})
	if err != nil {
		return err
	}
	row := types.TaskPendingOp{ScopeID: kb, TaskType: wikiTaskType, Scope: wikiTaskScope, DedupKey: id, Op: WikiOpIngest, Payload: raw, EnqueuedAt: time.Now().UTC()}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	p.PendingOpID = row.ID
	p.Attempts = 0
	p.LockWaits = 0
	if err := tx.Create(p).Error; err != nil {
		return err
	}
	for i := range snap.Pages {
		v := &snap.Pages[i]
		v.PendingOpID = row.ID
		if !v.Applied {
			v.Attempts = 0
			v.Correction = false
		}
	}
	if len(snap.Pages) > 0 {
		if err := tx.CreateInBatches(snap.Pages, 75).Error; err != nil {
			return err
		}
	}
	for i := range snap.Steps {
		snap.Steps[i].PendingOpID = row.ID
	}
	if len(snap.Steps) > 0 {
		return tx.CreateInBatches(snap.Steps, 100).Error
	}
	return nil
}
