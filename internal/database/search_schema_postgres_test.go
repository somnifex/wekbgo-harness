package database

import (
	"database/sql"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPostgresSearchIndexCompatibility(t *testing.T) {
	dsn := os.Getenv("WEKBGO_RETRIEVER_TEST_PARADEDB_DSN")
	if dsn == "" {
		t.Skip("requires a disposable ParadeDB database")
	}
	db, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	defer db.Close()
	tx, err := db.Begin()
	require.NoError(t, err)
	defer tx.Rollback()
	exec := func(stmt string) { t.Helper(); _, err := tx.Exec(stmt); require.NoError(t, err) }
	exec("CREATE SCHEMA test_index_compatibility")
	exec("SET LOCAL search_path=test_index_compatibility,public")
	exec("CREATE TABLE embeddings(id serial PRIMARY KEY, content text, source_id text, source_type integer, embedding halfvec, dimension integer)")
	exec("CREATE INDEX embeddings_search_idx ON embeddings USING bm25 (id, content) WITH (key_field='id')")
	exec("CREATE INDEX embeddings_unique_source ON embeddings (source_id, source_type)")
	require.ErrorContains(t, preparePostgresSearch(tx, false), "unique")
	exec("DROP INDEX embeddings_unique_source")
	exec("CREATE UNIQUE INDEX custom_key ON embeddings(source_id,source_type)")
	exec("ALTER INDEX embeddings_search_idx RENAME TO custom_bm25")
	require.NoError(t, preparePostgresSearch(tx, true))
	require.NoError(t, preparePostgresSearch(tx, false))
	exec("ALTER TABLE embeddings ALTER COLUMN embedding TYPE halfvec(2)")
	require.ErrorContains(t, preparePostgresSearch(tx, false), "halfvec")
	exec("SET LOCAL app.skip_embedding='true'")
	require.NoError(t, preparePostgresSearch(tx, false))
}
