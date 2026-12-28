package database

import (
	"database/sql"
	_ "embed"
	"fmt"
)

//go:embed model_governance.sql
var modelGovernanceSQL string

func prepareModels(tx *sql.Tx, dialect string, initialize bool) error {
	if dialect != "postgres" && dialect != "sqlite" {
		return fmt.Errorf("unknown model dialect %s", dialect)
	}
	if initialize {
		if _, err := tx.Exec(modelGovernanceSQL); err != nil {
			return fmt.Errorf("model schema: %w", err)
		}
	}
	var revision int64
	if err := tx.QueryRow("SELECT revision FROM model_policy WHERE id=1 AND revision>0 AND policy<>''").Scan(&revision); err != nil {
		return fmt.Errorf("model policy: %w", err)
	}
	for _, q := range []string{
		"SELECT id,day,model_id,model_name,channel_id,kind,started_at,status,source,actor,key_id,knowledge_base_id,knowledge_id,task_id,documents,price,currency,tokens,reserved_tokens,cost_units,reserved_units,audio_seconds FROM model_attempts LIMIT 0",
		"SELECT day,model_id,model_name,currency,tokens,reserved_tokens,cost_units,reserved_units,calls,estimated_calls,unknown_calls,audio_seconds FROM model_daily_usage LIMIT 0",
		"SELECT model_id,channel_id,failures,blocked_until,probe,revision FROM model_circuits LIMIT 0",
	} {
		rows, err := tx.Query(q)
		if err != nil {
			return fmt.Errorf("model schema verification: %w", err)
		}
		if err = rows.Close(); err != nil {
			return err
		}
	}
	index := "SELECT 1 FROM pg_indexes WHERE schemaname=current_schema() AND tablename='model_attempts' AND indexname='model_attempts_by_day'"
	if dialect == "sqlite" {
		index = "SELECT 1 FROM pragma_index_list('model_attempts') WHERE name='model_attempts_by_day'"
	}
	return tx.QueryRow(index).Scan(&revision)
}
