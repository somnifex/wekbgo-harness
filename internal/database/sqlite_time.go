package database

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// Older deployments mixed local and UTC offsets in text timestamps. Bind
// time.Time to let the driver use the same format as normal writes. Local
// times without an explicit offset are deliberately left alone.
func migrateSQLiteTimes(tx *sql.Tx) error {
	var done bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info('wekbgo_schema') WHERE name='utc_times')").Scan(&done); err != nil || done {
		return err
	}
	columns := map[string]string{
		"data_sources":                  "last_sync_at created_at updated_at deleted_at",
		"sync_logs":                     "started_at finished_at created_at updated_at",
		"resources":                     "created_at updated_at deleted_at expires_at",
		"resource_access_grants":        "expires_at revoked_at created_at",
		"storage_backends":              "created_at updated_at deleted_at",
		"wiki_pages":                    "created_at updated_at deleted_at",
		"wiki_page_revisions":           "created_at edited_at",
		"task_pending_ops":              "claimed_at enqueued_at",
		"task_dead_letters":             "failed_at",
		"knowledge_detection_tasks":     "next_run_at uploaded_at updated_at created_at",
		"knowledge_version_maintenance": "next_run_at",
		"knowledge_document_features":   "hash_retry_at updated_at",
	}
	for table, fields := range columns {
		for _, field := range strings.Fields(fields) {
			if err := normalizeTimeColumn(tx, table, field); err != nil {
				return fmt.Errorf("normalize %s.%s: %w", table, field, err)
			}
		}
	}
	_, err := tx.Exec("ALTER TABLE wekbgo_schema ADD COLUMN utc_times INTEGER NOT NULL DEFAULT 1")
	return err
}

func normalizeTimeColumn(tx *sql.Tx, table, field string) error {
	// Only fixed schema identifiers from migrateSQLiteTimes reach this query.
	query := fmt.Sprintf(`SELECT rowid,CAST(%[1]s AS TEXT) FROM %[2]s WHERE (%[1]s LIKE '%%Z' OR %[1]s GLOB '*[+-]??:??') AND rowid>? ORDER BY rowid LIMIT 500`, field, table)
	var cursor int64 = -1 << 63
	for {
		rows, err := tx.Query(query, cursor)
		if err != nil {
			return err
		}
		changes := map[int64]time.Time{}
		count := 0
		for rows.Next() {
			var raw string
			if err := rows.Scan(&cursor, &raw); err != nil {
				rows.Close()
				return err
			}
			count++
			value, err := time.Parse(time.RFC3339Nano, strings.Replace(raw, " ", "T", 1))
			if err == nil && value.UTC().Format("2006-01-02 15:04:05.999999999-07:00") != raw {
				changes[cursor] = value.UTC()
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		for id, value := range changes {
			if _, err = tx.Exec("UPDATE "+table+" SET "+field+"=? WHERE rowid=?", value, id); err != nil {
				return err
			}
		}
		if count < 500 {
			return nil
		}
	}
}
