package database

import "database/sql"

// File cleanup survives a successful publication followed by a storage outage.
func prepareRetiredFiles(tx *sql.Tx, dialect string, initialize bool) error {
	if initialize {
		timestamp := "timestamptz"
		if dialect == "sqlite" {
			timestamp = "datetime"
		}
		if _, err := tx.Exec(`CREATE TABLE IF NOT EXISTS knowledge_retired_files (
 id TEXT PRIMARY KEY,knowledge_id TEXT NOT NULL,knowledge_base_id TEXT NOT NULL,
 backend_id TEXT NOT NULL,ref TEXT NOT NULL,next_run_at ` + timestamp + ` NOT NULL);
 CREATE INDEX IF NOT EXISTS idx_retired_files_due ON knowledge_retired_files(next_run_at,id);`); err != nil {
			return err
		}
	}
	_, err := tx.Exec("SELECT id,knowledge_id,knowledge_base_id,backend_id,ref,next_run_at FROM knowledge_retired_files LIMIT 0")
	return err
}
