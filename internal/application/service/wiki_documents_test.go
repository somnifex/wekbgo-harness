package service

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
)

func TestWikiDurableDocumentLifecycle(t *testing.T) {
	db, closeDB, err := database.OpenSQLite(filepath.Join(t.TempDir(), "wiki.db"), false, true, &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer closeDB()
	ctx := context.Background()
	if err := db.Exec(`INSERT INTO knowledge_bases(id,name,embedding_model_id,summary_model_id,indexing_strategy) VALUES('k','test','e','s','{"wiki_enabled":true}');
 INSERT INTO knowledges(id,knowledge_base_id,type,title,source,parse_status,pending_subtasks_count) VALUES('d','k','file','title','file','finalizing',1);
 INSERT INTO chunks(id,knowledge_base_id,knowledge_id,chunk_type,content,chunk_index,start_at,end_at,seq_id,is_enabled) VALUES('c','k','d','text','hello',0,0,5,1,true);`).Error; err != nil {
		t.Fatal(err)
	}
	pending := repository.NewTaskPendingOpsRepository(db)
	if err := pending.Enqueue(ctx, &types.TaskPendingOp{TaskType: wikiTaskType, Scope: wikiTaskScope, ScopeID: "k", DedupKey: "d", Op: WikiOpIngest, Payload: []byte(`{"op":"ingest","knowledge_id":"d"}`)}); err != nil {
		t.Fatal(err)
	}
	svc := &wikiIngestService{pendingRepo: pending}
	progress := NewDocumentProgressService(db, nil)
	list := func(status string) {
		t.Helper()
		docs, err := progress.WikiDocuments(ctx, "k", status, 1, 20)
		if err != nil || docs.Total != 1 || len(docs.Documents) != 1 || docs.Documents[0].WikiStatus != status {
			t.Fatalf("want %s: %+v %v", status, docs, err)
		}
	}
	claim := func() (*wikiRun, *wikiWork) {
		t.Helper()
		rows, err := pending.ClaimBatch(ctx, wikiTaskType, wikiTaskScope, "k", 1, time.Now().UTC().Add(-time.Hour))
		if err != nil || len(rows) != 1 {
			t.Fatalf("claim: %v %v", rows, err)
		}
		ops, _ := svc.decodePendingRows(ctx, rows)
		run := newWikiRun(svc, ops)
		w := run.docs["d"]
		if err := w.prepare(ctx, "k", "zh"); err != nil {
			t.Fatal(err)
		}
		return run, w
	}
	list("pending")
	run, w := claim()
	list("running")
	updates := []SlugUpdate{{Slug: "entity/test", KnowledgeID: "d", Type: "entity"}}
	if err := w.save(ctx, wikiMapped{Doc: &docIngestResult{KnowledgeID: "d", DocTitle: "doc"}, Updates: updates}); err != nil {
		t.Fatal(err)
	}
	pageCtx, active, err := run.page(ctx, "entity/test", updates)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	page := &types.WikiPage{ID: "p", KnowledgeBaseID: "k", Slug: "entity/test", Version: 1, Status: types.WikiPageStatusDraft, Title: "HELLO", Content: "中文", SourceRefs: types.StringArray{"d|doc"}, Aliases: types.StringArray{"A_B"}}
	pages := repository.NewWikiPageRepository(db)
	if err := pages.Create(pageCtx, page); err != nil {
		t.Fatal(err)
	}
	if err := run.release(ctx); err != nil {
		t.Fatal(err)
	}
	run, w = claim()
	_, active, err = run.page(ctx, "entity/test", updates)
	if err != nil || len(active) != 0 {
		t.Fatal("repeated page", active, err)
	}
	if err := w.settle(ctx, "k", false); err != nil {
		t.Fatal(err)
	}
	list("completed")
	result, total, err := pages.List(ctx, &types.WikiPageListRequest{KnowledgeBaseID: "k", Query: "ell 中文 a_b", SourceRef: "d", Page: 1, PageSize: 10})
	if err != nil || total != 1 || result[0].Status != types.WikiPageStatusPublished {
		t.Fatal(result, total, err)
	}
	for _, q := range []string{"a%b", "[", ","} {
		_, total, err = pages.List(ctx, &types.WikiPageListRequest{KnowledgeBaseID: "k", Query: q, Page: 1, PageSize: 10})
		if err != nil || total != 0 {
			t.Fatal(q, total, err)
		}
	}

	// A paused plan is recoverable, but replaying an old revision is refused.
	if err := pending.Enqueue(ctx, &types.TaskPendingOp{TaskType: wikiTaskType, Scope: wikiTaskScope, ScopeID: "k", DedupKey: "d", Op: WikiOpIngest, Payload: []byte(`{"op":"ingest","knowledge_id":"d"}`)}); err != nil {
		t.Fatal(err)
	}
	run, w = claim()
	if err := w.save(ctx, wikiMapped{Doc: &docIngestResult{KnowledgeID: "d"}, Updates: updates}); err != nil {
		t.Fatal(err)
	}
	if err := run.release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pending.(interfaces.TaskPendingOpsDrainer).DrainUnclaimedAndRelease(ctx, wikiTaskType, wikiTaskScope, "k", WikiOpIngest, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	list("failed")
	if err := db.Transaction(func(tx *gorm.DB) error { return restoreWikiDocument(tx, "k", "d") }); err != nil {
		t.Fatal(err)
	}
	list("pending")
	run, w = claim()
	if !w.op.ManualRetry || w.mapped.Doc == nil || w.plan.Payload == "" {
		t.Fatal("missing restored plan")
	}
	if err := run.release(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pending.(interfaces.TaskPendingOpsDrainer).DrainUnclaimedAndRelease(ctx, wikiTaskType, wikiTaskScope, "k", WikiOpIngest, time.Now().UTC().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("UPDATE chunks SET content_revision=1 WHERE id='c'").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error { return restoreWikiDocument(tx, "k", "d") }); err == nil {
		t.Fatal("stale revision restored")
	}
	page, err = pages.GetByID(ctx, "p")
	if err != nil {
		t.Fatal(err)
	}
	writeCtx := repository.WithWikiContributions(types.WithWikiPageWriteSnapshot(ctx, page), []types.WikiPageContribution{{KnowledgeID: "d", Content: "fact"}})
	if err := pages.UpdateMeta(writeCtx, page); err != nil {
		t.Fatal(err)
	}
	wikiService := &wikiPageService{repo: pages}
	read, err := wikiService.GetPageBySlug(ctx, "k", page.Slug)
	if err != nil || len(read.Contributions) != 1 || read.Content != "中文" {
		t.Fatalf("contribution: %+v %v", read, err)
	}
	if err := pages.UpdateMeta(writeCtx, page); err == nil {
		t.Fatal("stale contribution write")
	}
	if err := pages.DeleteByID(ctx, page.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&types.WikiPageContribution{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("leaked contributions: %d %v", count, err)
	}
}
