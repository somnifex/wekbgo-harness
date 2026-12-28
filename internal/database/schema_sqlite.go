package database

import (
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
)

//go:embed sqlite/schema.sql
var sqliteSchema string

//go:embed sqlite/triggers.sql
var sqliteTriggers string

func inspectSQLite(tx *sql.Tx) (bool, error) {
	var count, marker int
	if err := tx.QueryRow(`SELECT count(*),count(*) FILTER(WHERE name='wekbgo_schema' AND type='table') FROM sqlite_schema WHERE name NOT GLOB 'sqlite_*'`).Scan(&count, &marker); err != nil {
		return false, err
	}
	if count == 0 {
		return true, nil
	}
	if marker != 1 {
		return false, errors.New("SQLite file is not an independent WeKBGo installation")
	}
	var compatible bool
	if err := tx.QueryRow(`SELECT count(*)=1 AND min(format)='standalone-v2' AND min(document_updates)=2 FROM wekbgo_schema`).Scan(&compatible); err != nil {
		return false, err
	}
	if !compatible {
		return false, errors.New("unsupported WeKBGo SQLite schema version")
	}
	return false, nil
}

func prepareSQLite(pool *sql.DB, initialize bool) error {
	tx, err := pool.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	empty, err := inspectSQLite(tx)
	if err != nil {
		return err
	}
	if empty {
		if !initialize {
			return errors.New("empty SQLite database: enable AUTO_INIT_DB to initialize WeKBGo")
		}
		if _, err = tx.Exec(sqliteSchema + sqliteTriggers); err != nil {
			return fmt.Errorf("install SQLite schema: %w", err)
		}
		if empty, err = inspectSQLite(tx); err != nil || empty {
			return fmt.Errorf("failed to verify SQLite installation: %v", err)
		}
	}
	var hasStandalone bool
	if err = tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('model_catalog_configs') WHERE name='standalone')`).Scan(&hasStandalone); err != nil {
		return err
	}
	if !hasStandalone && initialize {
		if _, err = tx.Exec("ALTER TABLE model_catalog_configs ADD COLUMN standalone boolean NOT NULL DEFAULT false"); err != nil {
			return err
		}
	}
	if err = verifySQLite(tx); err != nil {
		return err
	}
	if initialize {
		if err = migrateSQLiteTimes(tx); err != nil {
			return err
		}
	}
	if err = prepareWiki(tx, "sqlite", initialize); err != nil {
		return err
	}
	if err := prepareModels(tx, "sqlite", initialize); err != nil {
		return err
	}
	if err := preparePublish(tx, "sqlite", initialize); err != nil {
		return err
	}
	if err := prepareRetiredFiles(tx, "sqlite", initialize); err != nil {
		return err
	}
	return tx.Commit()
}

func verifySQLite(tx *sql.Tx) error {
	// Use the installation manifest itself so new required indexes and triggers
	// cannot silently disappear when the schema evolves.
	objects := map[string]string{}
	rows, err := tx.Query("SELECT name,type FROM sqlite_schema")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, kind string
		if err = rows.Scan(&name, &kind); err != nil {
			return err
		}
		objects[name] = kind
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for line := range strings.Lines(sqliteSchema + sqliteTriggers) {
		if !strings.HasPrefix(line, "CREATE ") {
			continue
		}
		fields := strings.Fields(strings.NewReplacer("UNIQUE ", "", "IF NOT EXISTS ", "").Replace(line))
		name, _, _ := strings.Cut(fields[2], "(")
		if objects[name] != strings.ToLower(fields[1]) {
			return fmt.Errorf("incomplete SQLite installation: missing %s", name)
		}
	}
	var valid bool
	err = tx.QueryRow(`SELECT (SELECT foreign_keys FROM pragma_foreign_keys)=1 AND (SELECT count(*) FROM storage_usage)=1
 AND EXISTS(SELECT standalone FROM model_catalog_configs WHERE id=1)
 AND EXISTS(SELECT 1 FROM pragma_index_list('knowledge_update_items') WHERE name='idx_update_open' AND "unique" AND partial)
 AND (SELECT count(*) FROM sqlite_schema t,pragma_foreign_key_list(t.name) WHERE t.name IN ('knowledge_detection_batches','knowledge_detection_tasks','knowledge_document_features','knowledge_update_items','knowledge_update_candidates','knowledge_versions','knowledge_version_maintenance'))>=6
 AND (SELECT count(*) FROM sqlite_schema t,pragma_index_list(t.name) i WHERE t.name IN ('knowledge_detection_batches','knowledge_detection_tasks','knowledge_update_items') AND i.origin='u')>=3`).Scan(&valid)
	if err != nil {
		return err
	}
	if !valid {
		return errors.New("incomplete SQLite constraints or seed data")
	}
	_, err = tx.Exec(`SELECT image_paths,update_threshold,source_file_hash,version_stage,target_name,target_score,hash_retry_at,block_pairs,faq_cleanup,channel_id
 FROM knowledge_versions,knowledge_bases,knowledges,knowledge_update_items,knowledge_document_features,knowledge_update_candidates,task_scopes,models LIMIT 0`)
	return err
}
