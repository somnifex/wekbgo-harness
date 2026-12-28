package database

import (
	"database/sql"
	_ "embed"
	"fmt"
	"strings"
)

//go:embed wiki_postgres.sql
var wikiPostgres string

//go:embed wiki_sqlite.sql
var wikiSQLite string

func prepareWiki(tx *sql.Tx, dialect string, initialize bool) error {
	if dialect != "postgres" && dialect != "sqlite" {
		return fmt.Errorf("unknown wiki dialect %s", dialect)
	}
	if initialize {
		script := wikiPostgres
		if dialect == "sqlite" {
			script = wikiSQLite
			for table, col := range map[string]string{"task_pending_ops": "claim_epoch", "wiki_pages": "contribution_version"} {
				var n int
				if err := tx.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name=?", table, col).Scan(&n); err != nil {
					return err
				}
				if n == 0 {
					if _, err := tx.Exec("ALTER TABLE " + table + " ADD COLUMN " + col + " INTEGER NOT NULL DEFAULT 0"); err != nil {
						return err
					}
				}
			}
		}
		if _, err := tx.Exec(script); err != nil {
			return fmt.Errorf("wiki schema: %w", err)
		}
	}
	for _, c := range []struct{ table, name, kind string }{{"task_pending_ops", "dedup_key", "text"}, {"task_pending_ops", "claim_epoch", "bigint"}, {"wiki_pages", "contribution_version", "bigint"}} {
		q := `SELECT data_type,is_nullable='NO' FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2`
		if dialect == "sqlite" {
			q = `SELECT type,"notnull" FROM pragma_table_info(?) WHERE name=?`
			if c.kind == "bigint" {
				c.kind = "integer"
			}
		}
		var kind string
		var required bool
		if err := tx.QueryRow(q, c.table, c.name).Scan(&kind, &required); err != nil {
			return fmt.Errorf("wiki %s.%s: %w", c.table, c.name, err)
		}
		if !required || !strings.EqualFold(kind, c.kind) {
			return fmt.Errorf("wiki %s.%s must be %s NOT NULL", c.table, c.name, c.kind)
		}
	}
	// A same-named but unusable index also makes CREATE INDEX IF NOT EXISTS a no-op.
	indexCheck := `SELECT EXISTS(SELECT FROM pg_index i
 WHERE i.indrelid='wiki_pages'::regclass AND i.indexrelid=to_regclass('idx_wiki_pages_folder')
 AND i.indisvalid AND i.indisready AND i.indpred IS NULL AND i.indnkeyatts=2
 AND pg_get_indexdef(i.indexrelid,1,true)='knowledge_base_id'
 AND pg_get_indexdef(i.indexrelid,2,true)='folder_id')`
	if dialect == "sqlite" {
		indexCheck = `SELECT EXISTS(SELECT 1 FROM pragma_index_list('wiki_pages')
 WHERE name='idx_wiki_pages_folder' AND NOT partial AND
 (SELECT group_concat(name, ',') FROM (SELECT name FROM pragma_index_info('idx_wiki_pages_folder') ORDER BY seqno))='knowledge_base_id,folder_id')`
	}
	var indexed bool
	if err := tx.QueryRow(indexCheck).Scan(&indexed); err != nil {
		return fmt.Errorf("check wiki folder index: %w", err)
	}
	if !indexed {
		return fmt.Errorf("wiki schema requires idx_wiki_pages_folder on wiki_pages(knowledge_base_id,folder_id)")
	}
	if dialect == "postgres" {
		if err := tx.QueryRow(`SELECT EXISTS(SELECT FROM pg_index i JOIN pg_opclass c ON c.oid=i.indclass[0]
 WHERE i.indrelid='wiki_pages'::regclass AND i.indexrelid=to_regclass('idx_wiki_pages_source_refs_trgm')
 AND i.indisvalid AND i.indisready AND i.indpred IS NULL AND i.indnkeyatts=1
 AND c.opcname='gin_trgm_ops' AND pg_get_expr(i.indexprs,i.indrelid)='(source_refs)::text')`).Scan(&indexed); err != nil {
			return fmt.Errorf("check wiki source index: %w", err)
		}
		if !indexed {
			return fmt.Errorf("wiki schema requires idx_wiki_pages_source_refs_trgm")
		}
	}
	for _, q := range []string{
		"SELECT page_id,knowledge_base_id,knowledge_id,source_revision,title,content,chunk_refs,updated_at FROM wiki_page_contributions LIMIT 0",
		"SELECT pending_op_id,knowledge_base_id,knowledge_id,source_attempt,source_revision,format_version,attempts,lock_waits,language,payload,model_calls,reported_calls,tokens,updated_at FROM wiki_ingest_plans LIMIT 0",
		"SELECT pending_op_id,slug,page_id,version,contribution_version,attempts,correction,applied,effects_done,handed_off FROM wiki_ingest_page_progress LIMIT 0",
		"SELECT pending_op_id,source_attempt,source_revision,stage,segment,model_id,request_digest,payload FROM wiki_ingest_map_steps LIMIT 0",
		"SELECT knowledge_base_id,knowledge_id,source_attempt,source_revision,wiki_status,attempts,fail_count,model_calls,reported_calls,tokens,page_retries,pages_done,pages_total,last_error,snapshot,updated_at FROM wiki_ingest_results LIMIT 0",
	} {
		rows, err := tx.Query(q)
		if err != nil {
			return fmt.Errorf("wiki schema verification: %w", err)
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	return nil
}
