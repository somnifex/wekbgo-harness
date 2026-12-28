package repository

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestWikiClaimConcurrency(t *testing.T) {
	for _, driver := range []string{"sqlite", "postgres"} {
		t.Run(driver, func(t *testing.T) {
			var dialect gorm.Dialector
			schema := "wiki_" + uuid.NewString()[:8]
			if driver == "postgres" {
				raw := os.Getenv("WEKBGO_SCHEMA_TEST_POSTGRES_DSN")
				if raw == "" {
					t.Skip("requires a disposable PostgreSQL URL")
				}
				u, err := url.Parse(raw)
				require.NoError(t, err)
				q := u.Query()
				q.Set("search_path", schema)
				u.RawQuery = q.Encode()
				dialect = postgres.Open(u.String())
			} else {
				dialect = sqlite.Open(filepath.Join(t.TempDir(), "queue.db") + "?_txlock=immediate&_busy_timeout=5000")
			}
			db, err := gorm.Open(dialect)
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			defer pool.Close()
			if driver == "postgres" {
				require.NoError(t, db.Exec("CREATE SCHEMA "+schema).Error)
				defer db.Exec("DROP SCHEMA " + schema + " CASCADE")
			}
			require.NoError(t, db.AutoMigrate(&types.TaskPendingOp{}, &types.WikiPage{}))
			t.Run("search", func(t *testing.T) { checkWikiSearch(t, db) })
			ctx := t.Context()
			r := &taskPendingOpsRepository{db}
			prefix := strings.Repeat("文", 128) + strings.Repeat("x", 126)
			for _, suffix := range []string{"a", "b", "a"} {
				require.NoError(t, r.Enqueue(ctx, &types.TaskPendingOp{TaskType: "wiki:ingest", Scope: "knowledge_base", ScopeID: "kb", Op: "ingest", DedupKey: prefix + suffix}))
			}
			stale := time.Now().Add(-time.Hour)
			start := make(chan struct{})
			type result struct {
				rows []*types.TaskPendingOp
				err  error
			}
			results := make(chan result, 2)
			for range 2 {
				go func() {
					<-start
					rows, err := r.ClaimKnowledge(ctx, "wiki:ingest", "knowledge_base", "kb", prefix+"a", stale)
					results <- result{rows, err}
				}()
			}
			close(start)
			a, b := <-results, <-results
			require.NoError(t, a.err)
			require.NoError(t, b.err)
			require.ElementsMatch(t, []int{0, 2}, []int{len(a.rows), len(b.rows)})
			for _, row := range append(a.rows, b.rows...) {
				require.Equal(t, prefix+"a", row.DedupKey)
			}
			rows, err := r.ClaimBatch(ctx, "wiki:ingest", "knowledge_base", "kb", 1, stale)
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.Equal(t, prefix+"b", rows[0].DedupKey)
			if driver == "postgres" {
				checkWikiClaimSnapshot(t, db)
			}
		})
	}
}

func checkWikiSearch(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO wiki_pages(id,knowledge_base_id,slug,title,summary,content,aliases,status) VALUES
 ('a','kb','a','A Tide 验潮站','','图册','["观测_%"]','published'),
 ('b','kb','tide-b','B 验潮站','','观测','[]','published'),
 ('c','kb','c','手册','tide','正文',NULL,'published'),
 ('d','kb','d','手册','','TIDE',NULL,'published'),
 ('e','other','e','Tide 验潮站','','观测','[]','published'),
 ('f','kb','f','Tide 验潮站','','观测','[]','published')`).Error)
	require.NoError(t, db.Exec("UPDATE wiki_pages SET deleted_at=CURRENT_TIMESTAMP WHERE id='f'").Error)
	r := &wikiPageRepository{db}
	pages, err := r.SearchAcross(t.Context(), []string{"kb"}, "tide", 10)
	require.NoError(t, err)
	var order []string
	for _, p := range pages {
		order = append(order, p.ID)
	}
	require.Equal(t, []string{"a", "b", "c", "d"}, order)
	for _, tc := range []struct {
		query string
		page  int
		total int64
		id    string
	}{
		{"验潮  观测", 1, 2, "a"}, {"验潮  观测", 2, 2, "b"},
		{"验潮 观测 海拔", 1, 0, ""}, {"tIdE 观测", 1, 1, "a"},
		{"%", 1, 1, "a"}, {"_", 1, 1, "a"},
	} {
		rows, total, err := r.List(t.Context(), &types.WikiPageListRequest{KnowledgeBaseID: "kb", Query: tc.query, Page: tc.page, PageSize: 1, SortBy: "title", SortOrder: "asc"})
		require.NoError(t, err)
		require.Equal(t, tc.total, total, tc.query)
		if tc.id == "" {
			require.Empty(t, rows)
		} else {
			require.Len(t, rows, 1)
			require.Equal(t, tc.id, rows[0].ID, tc.query)
		}
	}
}

func checkWikiClaimSnapshot(t *testing.T, db *gorm.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	// The view pauses the real claim query after snapshot acquisition, before locking rows.
	require.NoError(t, db.Exec("ALTER TABLE task_pending_ops RENAME TO queued").Error)
	require.NoError(t, db.Exec(`CREATE FUNCTION wait_for_writer() RETURNS boolean LANGUAGE plpgsql VOLATILE AS $$
 BEGIN PERFORM pg_advisory_xact_lock(hashtext(current_schema())); RETURN true; END $$`).Error)
	require.NoError(t, db.Exec(`CREATE VIEW task_pending_ops AS SELECT * FROM queued WHERE wait_for_writer()`).Error)
	for _, key := range []string{"", "first"} {
		require.NoError(t, db.Exec("TRUNCATE queued").Error)
		require.NoError(t, db.Exec(`INSERT INTO queued(task_type,scope,scope_id,op,dedup_key) VALUES
 ('wiki:ingest','knowledge_base','kb','ingest','first'),('wiki:ingest','knowledge_base','kb','ingest','second')`).Error)
		writer := db.Begin()
		require.NoError(t, writer.Error)
		defer writer.Rollback()
		require.NoError(t, writer.Exec("SELECT pg_advisory_xact_lock(hashtext(current_schema()))").Error)
		var pid int
		require.NoError(t, writer.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
		var rows []*types.TaskPendingOp
		done := make(chan error, 1)
		go func() {
			r := &taskPendingOpsRepository{db}
			var err error
			rows, err = r.claimBatch(ctx, "wiki:ingest", "knowledge_base", "kb", 1, time.Now().Add(-time.Hour), key)
			done <- err
		}()
		require.Eventually(t, func() bool {
			var waiting bool
			err := db.Raw(`SELECT EXISTS(SELECT FROM pg_locks WHERE locktype='advisory' AND NOT granted AND ? = ANY(pg_blocking_pids(pid)))`, pid).Scan(&waiting).Error
			return err == nil && waiting
		}, 3*time.Second, 10*time.Millisecond)
		require.NoError(t, writer.Exec("UPDATE queued SET claimed_at=now() WHERE dedup_key='first'").Error)
		require.NoError(t, writer.Commit().Error)
		require.NoError(t, <-done)
		if key == "" {
			require.Len(t, rows, 1)
			require.Equal(t, "second", rows[0].DedupKey)
		} else {
			require.Empty(t, rows)
		}
	}
}
