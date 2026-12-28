package database

import (
	"database/sql"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/lib/pq"
	_ "github.com/mattn/go-sqlite3"
	"github.com/stretchr/testify/require"
)

func TestWikiMigration(t *testing.T) {
	db, err := sql.Open("sqlite3", ":memory:?_foreign_keys=on")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE task_pending_ops(id INTEGER PRIMARY KEY,dedup_key TEXT NOT NULL DEFAULT '');CREATE TABLE wiki_pages(id TEXT PRIMARY KEY,knowledge_base_id TEXT,folder_id TEXT);INSERT INTO task_pending_ops(id) VALUES(1);`); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := prepareWiki(tx, "sqlite", false); err == nil {
		t.Fatal("check-only accepted missing columns")
	}
	for _, init := range []bool{true, true, false} {
		if err := prepareWiki(tx, "sqlite", init); err != nil {
			t.Fatal(err)
		}
	}
	_, err = tx.Exec(`DROP INDEX idx_wiki_pages_folder;
 CREATE INDEX idx_wiki_pages_folder ON wiki_pages(folder_id, knowledge_base_id)`)
	require.NoError(t, err)
	require.ErrorContains(t, prepareWiki(tx, "sqlite", true), "idx_wiki_pages_folder")
	_, err = tx.Exec("DROP INDEX idx_wiki_pages_folder")
	require.NoError(t, err)
	require.ErrorContains(t, prepareWiki(tx, "sqlite", false), "idx_wiki_pages_folder")
	require.NoError(t, prepareWiki(tx, "sqlite", true))
	if _, err := tx.Exec(`INSERT INTO wiki_ingest_plans(pending_op_id,knowledge_base_id,knowledge_id,source_attempt,source_revision,updated_at) VALUES(1,'k','d',0,'v',CURRENT_TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO wiki_ingest_page_progress(pending_op_id,slug,handed_off) VALUES(1,'a',1)`); err == nil {
		t.Fatal("missing effects accepted")
	}
	if _, err := tx.Exec("DELETE FROM task_pending_ops"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow("SELECT COUNT(*) FROM wiki_ingest_plans").Scan(&n); err != nil || n != 0 {
		t.Fatalf("cascade %d: %v", n, err)
	}
}

func TestWikiPostgresUpgrade(t *testing.T) {
	raw := os.Getenv("WEKBGO_SCHEMA_TEST_POSTGRES_DSN")
	if raw == "" {
		t.Skip("requires a disposable PostgreSQL URL")
	}
	u, err := url.Parse(raw)
	require.NoError(t, err)
	schema := "wiki_" + uuid.NewString()[:8]
	q := u.Query()
	q.Set("search_path", schema+",public")
	u.RawQuery = q.Encode()
	db, err := sql.Open("postgres", u.String())
	require.NoError(t, err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := db.Exec(query, args...)
		require.NoError(t, err)
	}
	exec("CREATE SCHEMA " + schema)
	defer exec("DROP SCHEMA " + schema + " CASCADE")
	require.NoError(t, PrepareSchema(u.String(), true))
	var version int
	require.NoError(t, db.QueryRow("SELECT document_updates FROM wekbgo_schema").Scan(&version))
	require.Equal(t, 2, version)
	exec(`INSERT INTO wiki_pages(id,knowledge_base_id,slug,folder_id,source_refs)
 VALUES('page','kb','slug','folder','["doc"]')`)
	exec("DROP INDEX idx_wiki_pages_folder")
	require.ErrorContains(t, PrepareSchema(u.String(), false), "idx_wiki_pages_folder")
	require.NoError(t, PrepareSchema(u.String(), true))
	exec("DROP INDEX idx_wiki_pages_source_refs_trgm")
	for range 2 {
		require.ErrorContains(t, PrepareSchema(u.String(), false), "idx_wiki_pages_source_refs_trgm")
	}
	require.NoError(t, PrepareSchema(u.String(), true))
	rollback, err := os.ReadFile("wiki_dedup_downgrade.sql")
	require.NoError(t, err)
	key := strings.Repeat("字", 128)
	exec(`INSERT INTO task_pending_ops(task_type,scope,scope_id,op,dedup_key)
 VALUES('wiki:ingest','knowledge_base','kb','ingest',$1),('wiki:ingest','knowledge_base','kb','ingest',$2)`, key, key+" ")
	_, err = db.Exec(string(rollback))
	var pgErr *pq.Error
	require.ErrorAs(t, err, &pgErr)
	exec("ROLLBACK")
	require.Equal(t, "22001", string(pgErr.Code))
	var stored string
	require.NoError(t, db.QueryRow("SELECT dedup_key FROM task_pending_ops ORDER BY id DESC LIMIT 1").Scan(&stored))
	require.Equal(t, key+" ", stored)
	exec("DELETE FROM task_pending_ops WHERE dedup_key=$1", key+" ")
	exec(string(rollback))
	var width int
	require.NoError(t, db.QueryRow(`SELECT character_maximum_length FROM information_schema.columns
 WHERE table_schema=current_schema() AND table_name='task_pending_ops' AND column_name='dedup_key'`).Scan(&width))
	require.Equal(t, 128, width)
	require.ErrorContains(t, PrepareSchema(u.String(), false), "dedup_key")
	for _, init := range []bool{true, true, false} {
		require.NoError(t, PrepareSchema(u.String(), init))
	}
	require.NoError(t, db.QueryRow("SELECT dedup_key FROM task_pending_ops").Scan(&stored))
	require.Equal(t, key, stored)
	require.NoError(t, db.QueryRow(`SELECT id FROM wiki_pages WHERE knowledge_base_id='kb'
 AND folder_id='folder' AND source_refs @> '["doc"]'`).Scan(&stored))
	require.Equal(t, "page", stored)
	exec(`INSERT INTO wiki_pages(id, knowledge_base_id, folder_id, slug)
 SELECT n::text, 'kb' || (n % 50), 'folder' || (n % 37), n::text FROM generate_series(1,5000) n`)
	exec("ANALYZE wiki_pages")
	var plan string
	require.NoError(t, db.QueryRow(`EXPLAIN (FORMAT JSON) SELECT id FROM wiki_pages
 WHERE knowledge_base_id='kb1' AND folder_id='folder1' AND deleted_at IS NULL`).Scan(&plan))
	require.Contains(t, plan, "idx_wiki_pages_folder")
	exec(`INSERT INTO wiki_pages(id, knowledge_base_id, slug, source_refs)
 SELECT 'src'||n, 'large', 'src'||n, jsonb_build_array('doc-'||n||'|记录') FROM generate_series(1,20000) n`)
	exec(`INSERT INTO wiki_pages(id, knowledge_base_id, slug, source_refs)
 VALUES('bare','large','bare','["doc-1234"]')`)
	exec("VACUUM ANALYZE wiki_pages")
	const bySource = `SELECT id FROM wiki_pages WHERE knowledge_base_id='large' AND deleted_at IS NULL
 AND (source_refs @> '["doc-1234"]'::jsonb OR source_refs::text LIKE '%"doc-1234|%')`
	require.NoError(t, db.QueryRow("EXPLAIN (FORMAT JSON) "+bySource).Scan(&plan))
	require.Contains(t, plan, "idx_wiki_pages_source_refs_trgm")
	require.NoError(t, db.QueryRow("SELECT string_agg(id, ',' ORDER BY id) FROM ("+bySource+") matches").Scan(&stored))
	require.Equal(t, "bare,src1234", stored)
	_, err = db.Exec("INSERT INTO wiki_pages(id,knowledge_base_id,slug) VALUES('dup','kb','slug')")
	require.ErrorAs(t, err, &pgErr)
	require.Equal(t, "23505", string(pgErr.Code))
}
