package database

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	_ "github.com/lib/pq"
)

//go:embed schema.sql
var schemaSQL string

//go:embed document_updates.sql
var documentUpdatesSQL string

//go:embed document_update_indexes.sql
var documentIndexesSQL string

// inspectSchema 只接受空库或当前安装结构。PostgreSQL 扩展自带的对象不属于应用数据。
func inspectSchema(tx *sql.Tx) (bool, error) {
	var empty, marked bool
	err := tx.QueryRow(`WITH objects AS (
      SELECT 'pg_class'::regclass AS classid, oid, relname::text AS name
      FROM pg_class WHERE relnamespace=current_schema()::regnamespace AND relkind IN ('r','p','m','v','f','S')
      UNION ALL SELECT 'pg_proc'::regclass, oid, NULL FROM pg_proc WHERE pronamespace=current_schema()::regnamespace
      UNION ALL SELECT 'pg_type'::regclass, oid, NULL FROM pg_type WHERE typnamespace=current_schema()::regnamespace AND (typtype IN ('d','e','r') OR (typtype='c' AND typrelid IN (SELECT oid FROM pg_class WHERE relkind='c')))
    ), app AS (
      SELECT name FROM objects o WHERE NOT EXISTS (
        SELECT FROM pg_depend d WHERE d.classid=o.classid AND d.objid=o.oid AND d.deptype='e'
      )
    ) SELECT NOT EXISTS (SELECT FROM app), EXISTS(SELECT FROM app WHERE name='wekbgo_schema')`).Scan(&empty, &marked)
	if err != nil {
		return false, err
	}
	if empty {
		return true, nil
	}
	if !marked {
		return false, errors.New("database is not an independent WeKBGo installation, use a new empty database")
	}
	var (
		format       string
		baseValid    bool
		channelValid bool
		roleValid    bool
	)
	err = tx.QueryRow(`SELECT
        (SELECT format FROM wekbgo_schema),
        (to_regclass('kb_permissions') IS NOT NULL AND to_regclass('mcp_endpoints') IS NOT NULL AND to_regclass('users') IS NOT NULL
         AND to_regclass('knowledge_bases') IS NOT NULL AND to_regclass('api_keys') IS NOT NULL
         AND to_regclass('storage_usage') IS NOT NULL AND to_regclass('task_scopes') IS NOT NULL
         AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='task_scopes' AND column_name='faq_cleanup' AND data_type='jsonb')
         ),
        (to_regclass('model_channels') IS NOT NULL
         AND EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='models' AND column_name='channel_id' AND is_nullable='NO')),
        (to_regclass('role_management_scopes') IS NOT NULL AND to_regclass('roles') IS NOT NULL AND to_regclass('role_permissions') IS NOT NULL
         AND to_regclass('user_roles') IS NOT NULL AND to_regclass('kb_role_grants') IS NOT NULL
         AND to_regclass('kb_user_grants') IS NOT NULL AND to_regclass('kb_owners') IS NOT NULL
         AND to_regclass('service_accounts') IS NOT NULL AND to_regclass('service_account_roles') IS NOT NULL
         AND to_regclass('api_key_roles') IS NOT NULL AND to_regclass('mcp_endpoint_roles') IS NOT NULL)`).Scan(&format, &baseValid, &channelValid, &roleValid)
	if err != nil {
		return false, fmt.Errorf("cannot verify WeKBGo schema: %w", err)
	}
	if format != "standalone-v2" || !baseValid || !channelValid || !roleValid {
		return false, errors.New("incompatible WeKBGo schema, use a new empty database")
	}
	return false, nil
}

// PrepareSchema 在同一事务中串行检查、建表和复核。失败时不留下半套表结构。
func PrepareSchema(dsn string, initialize bool) error {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(context.Background(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec("SELECT pg_advisory_xact_lock(hashtext(current_database()),hashtext('wekbgo:bootstrap'))"); err != nil {
		return err
	}
	empty, err := inspectSchema(tx)
	if err != nil {
		return err
	}
	if empty {
		if !initialize {
			return errors.New("empty database: enable AUTO_INIT_DB to initialize WeKBGo")
		}
		if _, err := tx.Exec(schemaSQL); err != nil {
			return fmt.Errorf("initialize WeKBGo: %w", err)
		}
		if empty, err = inspectSchema(tx); err != nil {
			return err
		} else if empty {
			return errors.New("missing WeKBGo schema after initialization")
		}
	}
	if initialize {
		if _, err := tx.Exec("ALTER TABLE model_catalog_configs ADD COLUMN IF NOT EXISTS standalone boolean NOT NULL DEFAULT false"); err != nil {
			return fmt.Errorf("prepare model catalog: %w", err)
		}
	}
	if _, err := tx.Exec("SELECT standalone FROM model_catalog_configs LIMIT 0"); err != nil {
		return fmt.Errorf("model catalog schema incomplete: add standalone boolean NOT NULL DEFAULT false: %w", err)
	}
	var version int
	if err := tx.QueryRow(`SELECT coalesce((to_jsonb(s)->>'document_updates')::int,0) FROM wekbgo_schema s`).Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > 2 {
		return errors.New("unsupported document schema version")
	}
	if version < 2 && initialize {
		for _, script := range []string{documentUpdatesSQL, documentIndexesSQL} {
			if _, err := tx.Exec(script); err != nil {
				return fmt.Errorf("install document updates: %w", err)
			}
		}
	}
	if err := verifyDocumentSchema(tx); err != nil {
		return err
	}
	if version < 2 && initialize {
		if _, err := tx.Exec("UPDATE wekbgo_schema SET document_updates=2"); err != nil {
			return err
		}
	}
	if err := prepareWiki(tx, "postgres", initialize); err != nil {
		return err
	}
	if err := preparePostgresSearch(tx, initialize); err != nil {
		return err
	}
	if err := prepareModels(tx, "postgres", initialize); err != nil {
		return err
	}
	if err := preparePublish(tx, "postgres", initialize); err != nil {
		return err
	}
	if err := prepareRetiredFiles(tx, "postgres", initialize); err != nil {
		return err
	}
	return tx.Commit()
}

// 自动安装和运维预建库共用检查，尤其要识别并发建索引中断留下的无效对象。
func verifyDocumentSchema(tx *sql.Tx) error {
	if _, err := tx.Exec(`SELECT image_paths,update_threshold,source_file_hash,version_stage,document_updates,target_name,target_score,hash_retry_at,block_pairs
 FROM knowledge_versions,knowledge_bases,knowledges,wekbgo_schema,knowledge_update_items,knowledge_document_features,knowledge_update_candidates LIMIT 0`); err != nil {
		return fmt.Errorf("document schema incomplete, run document_updates.sql and document_update_indexes.sql: %w", err)
	}
	var valid bool
	err := tx.QueryRow(`WITH tables AS (SELECT unnest(ARRAY['knowledge_detection_batches'::regclass,'knowledge_detection_tasks'::regclass,'knowledge_document_features'::regclass,
	 'knowledge_update_items'::regclass,'knowledge_update_candidates'::regclass,'knowledge_versions'::regclass,'knowledge_version_maintenance'::regclass]) AS id)
 SELECT (SELECT count(*)=7 FROM pg_class WHERE oid IN (SELECT id FROM tables) AND relnamespace=current_schema()::regnamespace) AND (SELECT count(*) FILTER(WHERE contype='p')=7 AND count(*) FILTER(WHERE contype='f' AND convalidated)>=6 AND count(*) FILTER(WHERE contype='u')>=3 FROM pg_constraint WHERE conrelid IN (SELECT id FROM tables))
	AND (SELECT count(*)=3 FROM pg_trigger WHERE tgfoid='document_feature_changed()'::regprocedure AND tgenabled IN ('O','A') AND tgrelid IN ('knowledges'::regclass,'chunks'::regclass) AND tgname IN ('document_features_change','document_features_edit','document_features_insert'))
 AND NOT EXISTS (SELECT FROM unnest(ARRAY[
 'idx_detection_due','idx_detection_kb','idx_detection_document',
 'idx_document_exact','idx_document_signature','idx_update_pending',
 'idx_update_history','idx_update_open','idx_update_scores',
 'idx_update_pair','idx_version_source','idx_feature_hash_retry',
 'idx_version_maintenance_due','idx_detection_target','idx_feature_dirty',
 'idx_update_candidate_document','idx_detection_batch_items','idx_update_document',
 'idx_version_owner','idx_detection_upload','idx_detection_abandoned',
 'idx_update_submitting','idx_knowledge_source_file','idx_knowledge_scan',
 'idx_knowledge_filename']) AS expected(name) WHERE NOT EXISTS(SELECT FROM pg_index WHERE indexrelid=to_regclass(format('%I.%I',current_schema(),name)) AND indisvalid AND indisready AND (name<>'idx_update_open' OR indisunique)))`).Scan(&valid)
	if err != nil {
		return fmt.Errorf("verify document schema: %w", err)
	}
	if !valid {
		return errors.New("document schema incomplete: check constraints, triggers and index validity")
	}
	return nil
}

func preparePostgresSearch(tx *sql.Tx, initialize bool) error {
	var skip, installed bool
	if err := tx.QueryRow(`SELECT coalesce(current_setting('app.skip_embedding',true),'false')='true', to_regclass('embeddings') IS NOT NULL`).Scan(&skip, &installed); err != nil {
		return err
	}
	if skip {
		return nil
	}
	if !installed && initialize {
		// Reuse the standalone installation script when enabling local search later.
		_, script, ok := strings.Cut(schemaSQL, "DO $search$")
		script, _, end := strings.Cut(script, "END $search$;")
		if !ok || !end {
			return errors.New("missing PostgreSQL search installation script")
		}
		if _, err := tx.Exec("DO $search$" + script + "END $search$;"); err != nil {
			return fmt.Errorf("install postgres search: %w", err)
		}
	}
	var ready bool
	// Check the usable index definitions, including installations with custom
	// names. HNSW is optional and created per dimension on first use.
	if err := tx.QueryRow(`WITH columns AS (
		SELECT attname, attnum, atttypid, atttypmod FROM pg_attribute
		WHERE attrelid=to_regclass('embeddings') AND NOT attisdropped
	), indexes AS (
		SELECT i.*, am.amname FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
		JOIN pg_am am ON am.oid=c.relam
		WHERE i.indrelid=to_regclass('embeddings') AND i.indisvalid AND i.indisready AND i.indpred IS NULL
	)
	SELECT (SELECT count(*) FROM pg_extension WHERE extname IN ('vector','pg_search'))=2
		AND EXISTS (SELECT FROM columns WHERE attname='embedding' AND atttypid=to_regtype('halfvec') AND atttypmod=-1)
		AND EXISTS (SELECT FROM columns WHERE attname='dimension' AND atttypid='integer'::regtype)
		AND EXISTS (SELECT FROM indexes WHERE amname='bm25' AND
			(SELECT count(*) FROM columns WHERE attname IN ('id','content') AND attnum=ANY(indkey))=2)
		AND EXISTS (SELECT FROM indexes WHERE indisunique AND indimmediate AND indnkeyatts=2 AND
			(SELECT count(*) FROM columns WHERE attname IN ('source_id','source_type') AND attnum IN (indkey[0], indkey[1]))=2)`).Scan(&ready); err != nil {
		return err
	}
	if !ready {
		return errors.New("PostgreSQL search requires vector, pg_search, embeddings with halfvec and dimension, a BM25 index and a unique (source_id, source_type) key")
	}
	return nil
}
