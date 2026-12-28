package database

import "database/sql"

// Publication receipts share task_pending_ops with Wiki, in their own scope.
func preparePublish(tx *sql.Tx, dialect string, initialize bool) error {
	if !initialize {
		return nil
	}
	_, err := tx.Exec("CREATE INDEX IF NOT EXISTS idx_document_pending_dispatch ON task_pending_ops(scope,op,claimed_at,id)")
	return err
}
