package service

import (
	"context"
	"encoding/json"
	"errors"
	modelapi "github.com/somnifex/wekbgo/internal/models/api"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	repo "github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type wikiStore interface {
	WikiTransaction(context.Context, func(*gorm.DB) error) error
}
type wikiWork struct {
	remaining                        atomic.Int64
	op                               WikiPendingOp
	plan                             types.WikiIngestPlan
	mapped                           wikiMapped
	store                            wikiStore
	reserved                         sync.Once
	reserveErr                       error
	called, waiting, failed, settled atomic.Bool
}
type wikiMapped struct {
	Doc     *docIngestResult
	Updates []SlugUpdate
}
type wikiRun struct {
	store  wikiStore
	docs   map[string]*wikiWork
	halted atomic.Bool
}
type wikiRequest struct {
	run  *wikiRun
	docs []*wikiWork
	slug string
}
type wikiRequestKey struct{}
type wikiSegmentKey struct{}

func wikiReq(ctx context.Context) *wikiRequest {
	v, _ := ctx.Value(wikiRequestKey{}).(*wikiRequest)
	return v
}
func (r *wikiRun) context(ctx context.Context, slug string, docs ...*wikiWork) context.Context {
	sort.Slice(docs, func(i, j int) bool { return docs[i].op.KnowledgeID < docs[j].op.KnowledgeID })
	scope := modelapi.ModelScope{Source: "wiki"}
	for _, doc := range docs {
		scope.Documents = append(scope.Documents, doc.op.KnowledgeID)
		if scope.KB == "" {
			scope.KB = doc.plan.KnowledgeBaseID
		}
	}
	if len(docs) == 1 {
		scope.Document = docs[0].op.KnowledgeID
	}
	ctx = modelapi.WithScope(ctx, scope)
	return context.WithValue(ctx, wikiRequestKey{}, &wikiRequest{r, docs, slug})
}
func newWikiRun(s *wikiIngestService, ops []WikiPendingOp) *wikiRun {
	store, _ := s.pendingRepo.(wikiStore)
	r := &wikiRun{store: store, docs: map[string]*wikiWork{}}
	for _, op := range ops {
		if store != nil && len(op.claims) > 0 {
			r.docs[op.KnowledgeID] = &wikiWork{op: op, store: store}
		}
	}
	return r
}

func wikiSourceIdentity(tx *gorm.DB, kb, id string) (int, string, error) {
	var doc types.Knowledge
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("knowledge_base_id=? AND id=? AND NOT version_stage AND enable_status=? AND parse_status IN ?", kb, id, "enabled", []string{types.ParseStatusCompleted, types.ParseStatusFinalizing}).Take(&doc).Error; err != nil {
		return 0, "", err
	}
	var latest int
	if err := tx.Model(&types.KnowledgeProcessingSpan{}).Where("knowledge_id=?", id).Select("coalesce(max(attempt),0)").Scan(&latest).Error; err != nil {
		return 0, "", err
	}
	rev, err := documentRevision(tx, &doc)
	return latest, rev, err
}
func (w *wikiWork) lock(tx *gorm.DB, checkSource bool) error {
	if checkSource && w.op.Op == WikiOpIngest {
		attempt, rev, err := wikiSourceIdentity(tx, w.plan.KnowledgeBaseID, w.op.KnowledgeID)
		if err != nil {
			return err
		}
		var newer int64
		if err := tx.Model(&types.TaskPendingOp{}).Where("scope_id=? AND task_type=? AND scope=? AND dedup_key=? AND op=? AND id>?", w.plan.KnowledgeBaseID, wikiTaskType, wikiTaskScope, w.op.KnowledgeID, WikiOpRetract, w.op.dbID).Count(&newer).Error; err != nil {
			return err
		}
		if newer > 0 || w.plan.SourceRevision != rev || attempt != w.plan.SourceAttempt {
			return errWikiPageSourceChanged
		}
	}
	for _, row := range w.op.claims {
		var locked types.TaskPendingOp
		res := repo.ClaimedPendingOp(tx, row).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Limit(1).Find(&locked)
		if err := repo.CheckClaimUpdate(res); err != nil {
			return err
		}
	}
	return nil
}
func (w *wikiWork) prepare(ctx context.Context, kb, lang string) error {
	return w.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		op := w.op
		attempt, rev, err := wikiSourceIdentity(tx, kb, op.KnowledgeID)
		if err != nil {
			return err
		}
		if op.Attempt > 0 && op.Attempt != attempt {
			return errWikiPageSourceChanged
		}
		if err := w.lock(tx, false); err != nil {
			return err
		}
		plan := types.WikiIngestPlan{PendingOpID: op.dbID, KnowledgeBaseID: kb, KnowledgeID: op.KnowledgeID, SourceAttempt: attempt, SourceRevision: rev, FormatVersion: 1, Language: lang, UpdatedAt: time.Now().UTC()}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&plan).Error; err != nil {
			return err
		}
		if err := tx.Where("pending_op_id=?", op.dbID).Take(&w.plan).Error; err != nil {
			return err
		}
		if w.plan.FormatVersion != 1 || w.plan.KnowledgeID != op.KnowledgeID || w.plan.KnowledgeBaseID != kb || w.plan.SourceRevision != rev || w.plan.SourceAttempt != attempt {
			return errWikiPageSourceChanged
		}
		if w.plan.Payload != "" {
			return json.Unmarshal([]byte(w.plan.Payload), &w.mapped)
		}
		return nil
	})
}
func (w *wikiWork) save(ctx context.Context, m wikiMapped) error {
	if m.Doc != nil {
		doc := *m.Doc
		doc.WikiSpan = nil
		m.Doc = &doc
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	w.mapped = m
	return w.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		if err := w.lock(tx, true); err != nil {
			return err
		}
		return repo.CheckClaimUpdate(tx.Model(&types.WikiIngestPlan{}).Where("pending_op_id=?", w.op.dbID).Update("payload", string(b)))
	})
}
func (q *wikiRequest) transaction(ctx context.Context, fn func(*gorm.DB) error) error {
	if q == nil || len(q.docs) == 0 {
		return nil
	}
	return q.run.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		for _, w := range q.docs {
			if err := w.lock(tx, true); err != nil {
				return err
			}
		}
		return fn(tx)
	})
}

var errWikiBudget = errors.New("wiki generation attempt limit reached")
var errRewriteBudget = errors.New("wiki rewrite exceeds input budget")
var errWikiProviderAuth = errors.New("wiki model authorization failed")

func (q *wikiRequest) before(ctx context.Context, purpose string, msgs []chat.Message) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if batch, ok := ctx.Value(wikiFinalizeKey{}).(*wikiFinalizeClaim); ok {
		return batch.reserve(ctx)
	}
	if purpose == "wiki_page_modify" {
		if limit := wikiPositiveSetting("WEKBGO_WIKI_REWRITE_MAX_INPUT_BYTES", 0); limit > 0 {
			for _, m := range msgs {
				limit -= len(m.Content)
				if limit < 0 {
					return errRewriteBudget
				}
			}
		}
	}
	if q == nil {
		return nil
	}
	if q.run.halted.Load() {
		return errWikiProviderAuth
	}
	if len(q.docs) == 0 {
		return nil
	}
	if q.slug == "" {
		w := q.docs[0]
		w.reserved.Do(func() {
			w.reserveErr = q.transaction(ctx, func(tx *gorm.DB) error {
				res := tx.Model(&types.WikiIngestPlan{}).Where("pending_op_id=? AND attempts<3", w.op.dbID).Update("attempts", gorm.Expr("attempts+1"))
				if res.Error == nil && res.RowsAffected == 0 {
					return errWikiBudget
				}
				return res.Error
			})
		})
		if w.reserveErr != nil {
			return w.reserveErr
		}
	}
	return q.transaction(ctx, func(tx *gorm.DB) error {
		for _, w := range q.docs {
			if w.op.Op != WikiOpIngest {
				continue
			}
			if q.slug != "" {
				res := tx.Model(&types.WikiPageProgress{}).Where("pending_op_id=? AND slug=? AND attempts<3 AND NOT applied", w.op.dbID, q.slug).Update("attempts", gorm.Expr("attempts+1"))
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return errWikiBudget
				}
			}
			if w == q.usageOwner() {
				if err := tx.Model(&types.WikiIngestPlan{}).Where("pending_op_id=?", w.op.dbID).Update("model_calls", gorm.Expr("model_calls+1")).Error; err != nil {
					return err
				}
			}
			w.called.Store(true)
		}
		if q.run.halted.Load() {
			return errWikiProviderAuth
		}
		return ctx.Err()
	})
}
func (q *wikiRequest) called(ctx context.Context, response *types.ChatResponse, err error) error {
	if q == nil {
		return nil
	}
	if err != nil && !isLikelyRateLimitError(err) {
		s := strings.ToLower(err.Error())
		if strings.Contains(s, "401") || strings.Contains(s, "403") || strings.Contains(s, "unauthorized") || strings.Contains(s, "forbidden") {
			q.run.halted.Store(true)
		}
	}
	if response == nil || len(q.docs) == 0 {
		return nil
	}
	tokens := max(response.Usage.TotalTokens, response.Usage.PromptTokens+response.Usage.CompletionTokens)
	if tokens <= 0 {
		return nil
	}
	cleanup, cancel := wikiIngestCleanupContext(ctx)
	defer cancel()
	return q.run.store.WikiTransaction(cleanup, func(tx *gorm.DB) error {
		w := q.usageOwner()
		if w == nil {
			return nil
		}
		if err := w.lock(tx, false); err != nil {
			return err
		}
		return tx.Model(&types.WikiIngestPlan{}).Where("pending_op_id=?", w.op.dbID).Updates(map[string]any{"reported_calls": gorm.Expr("reported_calls+1"), "tokens": gorm.Expr("tokens+?", tokens)}).Error
	})
}
func (q *wikiRequest) mapStep(ctx context.Context, model, purpose, request string, images any, res *wikiTemplateResult, save bool) (bool, error) {
	if q == nil || len(q.docs) != 1 || q.slug != "" || q.docs[0].plan.SourceRevision == "" {
		return false, nil
	}
	w := q.docs[0]
	segment, _ := ctx.Value(wikiSegmentKey{}).(int)
	im, _ := json.Marshal(images)
	step := types.WikiIngestMapStep{PendingOpID: w.op.dbID, SourceAttempt: w.plan.SourceAttempt, SourceRevision: w.plan.SourceRevision, Stage: purpose, Segment: segment, ModelID: model, RequestDigest: digestText(request + string(im))}
	var hit bool
	err := q.transaction(ctx, func(tx *gorm.DB) error {
		if save {
			if res.Content == "" || isLengthStopFinishReason(res.FinishReason) {
				return nil
			}
			if purpose == "wiki_knowledge_extract" || purpose == "wiki_chunk_citation" || purpose == "wiki_candidate_slug" || purpose == "wiki_deduplication" || purpose == "wiki_taxonomy_plan" {
				if !json.Valid([]byte(res.Content)) {
					return nil
				}
			}
			b, err := json.Marshal(res)
			if err != nil {
				return err
			}
			step.Payload = string(b)
			return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&step).Error
		}
		db := tx.Where("pending_op_id=? AND source_attempt=? AND source_revision=? AND stage=? AND segment=? AND model_id=? AND request_digest=?", step.PendingOpID, step.SourceAttempt, step.SourceRevision, step.Stage, step.Segment, step.ModelID, step.RequestDigest).Limit(1).Find(&step)
		if db.Error != nil {
			return db.Error
		}
		hit = db.RowsAffected == 1 && json.Unmarshal([]byte(step.Payload), res) == nil
		return nil
	})
	return hit, err
}

func (r *wikiRun) page(ctx context.Context, slug string, updates []SlugUpdate) (context.Context, []SlugUpdate, error) {
	if r.store == nil {
		return ctx, updates, nil
	}
	seen := map[string]bool{}
	var docs []*wikiWork
	for _, u := range updates {
		if w := r.docs[u.KnowledgeID]; w != nil && !seen[u.KnowledgeID] {
			seen[u.KnowledgeID] = true
			docs = append(docs, w)
		}
	}
	ctx = r.context(ctx, slug, docs...)
	q := wikiReq(ctx)
	applied := map[string]bool{}
	err := q.transaction(ctx, func(tx *gorm.DB) error {
		for _, w := range docs {
			if w.op.Op == WikiOpRetract {
				continue
			}
			p := types.WikiPageProgress{PendingOpID: w.op.dbID, Slug: slug}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&p).Error; err != nil {
				return err
			}
			if err := tx.Take(&p).Error; err != nil {
				return err
			}
			if p.Applied {
				applied[w.op.KnowledgeID] = true
			}
		}
		return nil
	})
	if err != nil {
		return ctx, nil, err
	}
	active := make([]SlugUpdate, 0, len(updates))
	for _, u := range updates {
		if !applied[u.KnowledgeID] {
			active = append(active, u)
		}
	}
	q.docs = nil
	for _, w := range docs {
		if !applied[w.op.KnowledgeID] {
			q.docs = append(q.docs, w)
		}
	}
	hooks := repo.WikiPageCommit{Before: func(tx *gorm.DB) error {
		for _, w := range q.docs {
			if err := w.lock(tx, true); err != nil {
				return err
			}
		}
		return ctx.Err()
	}, After: func(tx *gorm.DB, page *types.WikiPage) error {
		if page.Slug != slug {
			return repo.ErrWikiPageConflict
		}
		if err := syncWikiCommitLinks(tx, page); err != nil {
			return err
		}
		for _, w := range q.docs {
			if w.op.Op == WikiOpRetract {
				continue
			}
			res := tx.Model(&types.WikiPageProgress{}).Where("pending_op_id=? AND slug=? AND NOT applied", w.op.dbID, slug).Updates(map[string]any{"page_id": page.ID, "version": page.Version, "contribution_version": page.ContributionVersion, "applied": true, "effects_done": true})
			if err := repo.CheckClaimUpdate(res); err != nil {
				return err
			}
		}
		return ctx.Err()
	}}
	return repo.WithWikiPageCommit(ctx, hooks), active, nil
}
func syncWikiCommitLinks(tx *gorm.DB, page *types.WikiPage) error {
	ctx := tx.Statement.Context
	service := repo.NewWikiPageRepository(tx)
	links := map[string]bool{}
	for _, target := range page.OutLinks {
		links[target] = true
		if err := service.AddInLink(ctx, page.KnowledgeBaseID, target, page.Slug); err != nil {
			return err
		}
	}
	if prior, ok := types.WikiPageWriteSnapshotFromContext(ctx); ok {
		for _, target := range prior.OutLinks {
			if !links[target] {
				if err := service.RemoveInLink(ctx, page.KnowledgeBaseID, target, page.Slug); err != nil {
					return err
				}
			}
		}
	}
	return nil
}
func wikiHandoff(tx *gorm.DB, kb, key, kind string, row wikiFinalizeRow) error {
	body, err := json.Marshal(row)
	if err != nil {
		return err
	}
	return tx.Create(&types.TaskPendingOp{TaskType: wikiFinalizeTaskType, Scope: wikiTaskScope, ScopeID: kb, Op: kind, DedupKey: key, Payload: body, EnqueuedAt: time.Now().UTC()}).Error
}
func (w *wikiWork) publish(tx *gorm.DB, kb string) error {
	var pages []types.WikiPageProgress
	if err := tx.Where("pending_op_id=?", w.op.dbID).Order("slug").Find(&pages).Error; err != nil {
		return err
	}
	for _, p := range pages {
		if p.HandedOff {
			continue
		}
		if !p.EffectsDone {
			return errors.New("wiki: page effects incomplete")
		}
		if p.PageID != "" {
			var row types.WikiPage
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND slug=? AND knowledge_base_id=? AND version=? AND contribution_version=?", p.PageID, p.Slug, kb, p.Version, p.ContributionVersion).Take(&row).Error; err != nil {
				return err
			}
			if row.Status == types.WikiPageStatusDraft {
				if err := repo.CheckClaimUpdate(tx.Model(&row).Where("version=? AND contribution_version=? AND status=?", p.Version, p.ContributionVersion, types.WikiPageStatusDraft).Update("status", types.WikiPageStatusPublished)); err != nil {
					return err
				}
			}
			if err := wikiHandoff(tx, kb, p.Slug, wikiFinalizeOpSlug, wikiFinalizeRow{Slug: p.Slug, Title: row.Title}); err != nil {
				return err
			}
		}
		if err := repo.CheckClaimUpdate(tx.Model(&p).Where("effects_done AND NOT handed_off").Update("handed_off", true)); err != nil {
			return err
		}
	}
	if d := w.mapped.Doc; d != nil {
		return wikiHandoff(tx, kb, "", wikiFinalizeOpChange, wikiFinalizeRow{Change: &wikiFinalizeChange{Action: wikiFinalizeAdded, DocTitle: d.DocTitle, DocSummary: d.Summary}})
	}
	return nil
}
func (w *wikiWork) settle(ctx context.Context, kb string, failed bool) error {
	if w.settled.Load() {
		return nil
	}
	err := w.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		if err := w.lock(tx, !failed); err != nil {
			return err
		}
		op := w.op
		canonical := op.claims[len(op.claims)-1]
		failures := canonical.FailCount
		var plan types.WikiIngestPlan
		res := tx.Where("pending_op_id=?", op.dbID).Limit(1).Find(&plan)
		if res.Error != nil {
			return res.Error
		}
		if !failed && op.Op == WikiOpIngest {
			if plan.PendingOpID == 0 {
				return errors.New("wiki: missing ingest plan")
			}
			if err := w.publish(tx, kb); err != nil {
				return err
			}
		}
		wait := failed && w.waiting.Load() && !w.failed.Load() && !w.called.Load() && plan.PendingOpID > 0 && plan.LockWaits < 18
		if wait {
			if err := tx.Model(&plan).Update("lock_waits", gorm.Expr("lock_waits+1")).Error; err != nil {
				return err
			}
		}
		if failed && !wait {
			failures++
		}
		retry := failed && (wait || failures <= wikiMaxFailRetries)
		if !retry && !failed && op.Op == WikiOpRetract {
			if err := wikiHandoff(tx, kb, "", wikiFinalizeOpChange, wikiFinalizeRow{Change: &wikiFinalizeChange{Action: wikiFinalizeRemoved, DocTitle: op.DocTitle, DocSummary: op.DocSummary}}); err != nil {
				return err
			}
			if len(op.FolderIDs) > 0 {
				if err := wikiHandoff(tx, kb, "", wikiFinalizeOpFolderPrune, wikiFinalizeRow{FolderIDs: op.FolderIDs}); err != nil {
					return err
				}
			}
		}
		if !retry && plan.PendingOpID > 0 {
			status, reason := "completed", ""
			if w.mapped.Doc == nil {
				status = "skipped"
			}
			if failed {
				status = "failed"
				reason = "wiki_generation_failed"
			}
			if err := repo.PersistWikiResult(tx, plan, status, reason, failures); err != nil {
				return err
			}
		}
		if !retry && failed {
			dl := types.TaskDeadLetter{TaskType: wikiTaskType, Scope: wikiTaskScope, ScopeID: kb, RelatedID: op.KnowledgeID, Payload: canonical.Payload, LastError: "wiki_generation_failed", FailCount: failures, FailedAt: time.Now().UTC()}
			if err := tx.Create(&dl).Error; err != nil {
				return err
			}
		}
		for _, row := range op.claims {
			db := repo.ClaimedPendingOp(tx, row)
			if row.ID == op.dbID && retry {
				if err := repo.CheckClaimUpdate(db.Updates(map[string]any{"claimed_at": nil, "fail_count": failures})); err != nil {
					return err
				}
			} else if err := repo.CheckClaimUpdate(db.Delete(&types.TaskPendingOp{})); err != nil {
				return err
			}
		}
		if !retry && op.Op == WikiOpIngest && !op.ManualRetry {
			return repo.ReleaseWikiSlot(tx, kb, op.KnowledgeID, op.Attempt)
		}
		return nil
	})
	if err == nil {
		w.settled.Store(true)
	}
	return err
}
func (r *wikiRun) release(ctx context.Context) error {
	var errs []error
	for _, w := range r.docs {
		if w.settled.Load() {
			continue
		}
		err := r.store.WikiTransaction(ctx, func(tx *gorm.DB) error {
			for _, row := range w.op.claims {
				if err := repo.ClaimedPendingOp(tx, row).Update("claimed_at", nil).Error; err != nil {
					return err
				}
			}
			return nil
		})
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

func (q *wikiRequest) markAbsent(ctx context.Context, kb string) error {
	return q.transaction(ctx, func(tx *gorm.DB) error {
		var n int64
		if err := tx.Model(&types.WikiPage{}).Where("knowledge_base_id=? AND slug=?", kb, q.slug).Count(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return repo.ErrWikiPageConflict
		}
		for _, w := range q.docs {
			if w.op.Op == WikiOpIngest {
				if err := tx.Model(&types.WikiPageProgress{}).Where("pending_op_id=? AND slug=?", w.op.dbID, q.slug).Updates(map[string]any{"applied": true, "effects_done": true}).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func wikiFilterExcessLinks(ctx context.Context, store wikiStore, kb string, extra []string, content string) (string, error) {
	missing := make(map[string]bool, len(extra))
	for _, slug := range extra {
		missing[slug] = true
	}
	err := store.WikiTransaction(ctx, func(tx *gorm.DB) error {
		for len(extra) > 0 {
			n := min(400, len(extra))
			var slugs []string
			if err := tx.Model(&types.WikiPage{}).Where("knowledge_base_id=? AND slug IN ?", kb, extra[:n]).Pluck("slug", &slugs).Error; err != nil {
				return err
			}
			for _, slug := range slugs {
				delete(missing, slug)
			}
			extra = extra[n:]
		}
		return nil
	})
	if err != nil {
		return content, err
	}
	v, _ := rewriteMarkdownWikiLinks(content, func(link markdownWikiLink) string {
		if !missing[link.slug] {
			return content[link.start:link.end]
		}
		if link.display != "" {
			return link.display
		}
		return link.slug
	})
	return v, nil
}

func hasWikiIngestUpdate(updates []SlugUpdate) bool {
	for _, u := range updates {
		if u.Type != "retract" {
			return true
		}
	}
	return false
}
func (q *wikiRequest) claimCorrection(ctx context.Context) (bool, error) {
	err := q.transaction(ctx, func(tx *gorm.DB) error {
		for _, w := range q.docs {
			if w.op.Op != WikiOpIngest {
				continue
			}
			res := tx.Model(&types.WikiPageProgress{}).Where("pending_op_id=? AND slug=? AND NOT correction AND attempts<3 AND NOT applied", w.op.dbID, q.slug).Update("correction", true)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return errWikiBudget
			}
		}
		return nil
	})
	if errors.Is(err, errWikiBudget) {
		return false, nil
	}
	return err == nil, err
}

func (q *wikiRequest) usageOwner() *wikiWork {
	for _, w := range q.docs {
		if w.op.Op == WikiOpIngest {
			return w
		}
	}
	return nil
}

func (r *wikiRun) expectPages(groups map[string][]SlugUpdate) {
	for _, updates := range groups {
		for _, u := range updates {
			if w := r.docs[u.KnowledgeID]; w != nil {
				w.remaining.Add(1)
			}
		}
	}
}

// Finish each document as soon as its last shared page is durable. Retracts
// wait for the batch tail to hand over directory cleanup exactly once.
func (r *wikiRun) finishPage(ctx context.Context, kb string, updates []SlugUpdate) {
	for _, u := range updates {
		w := r.docs[u.KnowledgeID]
		if w == nil || w.op.Op != WikiOpIngest || w.remaining.Add(-1) != 0 {
			continue
		}
		// A failed handoff rolls back publication. The batch tail retries it once
		// under the bounded cleanup context, then persists a recoverable failure.
		if err := w.settle(ctx, kb, false); err != nil {
			w.failed.Store(true)
		}
	}
}
