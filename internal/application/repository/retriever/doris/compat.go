package doris

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/go-sql-driver/mysql"
	"github.com/somnifex/wekbgo/internal/logger"
)

const envDorisCompatMode = "DORIS_COMPAT_MODE"

type dorisCompatMode string

const (
	dorisCompatModeAuto                  dorisCompatMode = "auto"
	dorisCompatModeLegacy                dorisCompatMode = "legacy"
	dorisCompatModeInnerProductDuplicate dorisCompatMode = "inner_product_duplicate"
)

func resolveConfiguredDorisCompatMode() (mode dorisCompatMode, invalid string) {
	raw := strings.TrimSpace(os.Getenv(envDorisCompatMode))
	if raw == "" {
		return dorisCompatModeAuto, ""
	}

	switch strings.ToLower(raw) {
	case string(dorisCompatModeAuto):
		return dorisCompatModeAuto, ""
	case string(dorisCompatModeLegacy):
		return dorisCompatModeLegacy, ""
	case string(dorisCompatModeInnerProductDuplicate), "inner-product-duplicate", "inner_product", "inner-product":
		return dorisCompatModeInnerProductDuplicate, ""
	default:
		return dorisCompatModeAuto, raw
	}
}

func (r *dorisRepository) resolveCompatMode(ctx context.Context) (dorisCompatMode, error) {
	r.compatMu.Lock()
	defer r.compatMu.Unlock()
	if r.compatModeResolved != "" {
		return r.compatModeResolved, nil
	}
	// Only cache a successful probe. Startup and network failures are retryable.
	mode, err := r.detectCompatMode(ctx)
	if err != nil {
		return "", err
	}
	r.compatModeResolved = mode
	logger.Infof(ctx, "[Doris] Using compat mode %s for %s", mode, r.tableBaseName)
	return mode, nil
}

func (r *dorisRepository) detectCompatMode(ctx context.Context) (dorisCompatMode, error) {
	requested := r.compatModeRequested
	if requested == "" {
		return dorisCompatModeInnerProductDuplicate, nil
	}
	existing, table, found, err := r.detectExistingCompatMode(ctx)
	if err != nil {
		return "", err
	}
	if found {
		if requested != dorisCompatModeAuto && requested != existing {
			return "", fmt.Errorf("Doris compat mode %q does not match existing embedding tables (detected %q from %s). %s is not interchangeable after %s_* tables are created. Set %s=%s or recreate the tables before switching modes", requested, existing, table, envDorisCompatMode, r.tableBaseName, envDorisCompatMode, existing)
		}
		return existing, nil
	}
	if requested != dorisCompatModeAuto {
		return requested, nil
	}
	if err := r.probeVectorFunction(ctx, "inner_product_approximate"); err == nil {
		return dorisCompatModeInnerProductDuplicate, nil
	} else if !missingVectorFunction(err) {
		return "", fmt.Errorf("probe Doris inner product: %w", err)
	}
	if err := r.probeVectorFunction(ctx, "cosine_distance_approximate"); err != nil {
		return "", fmt.Errorf("probe Doris cosine distance: %w", err)
	}
	return dorisCompatModeLegacy, nil
}

func (r *dorisRepository) detectExistingCompatMode(ctx context.Context) (dorisCompatMode, string, bool, error) {
	tables, err := r.listEmbeddingTables(ctx)
	if err != nil {
		return "", "", false, fmt.Errorf("list Doris embedding tables: %w", err)
	}
	if len(tables) == 0 {
		return "", "", false, nil
	}
	sort.Strings(tables)

	var detected dorisCompatMode
	for _, table := range tables {
		ddl, err := r.showCreateTable(ctx, table)
		if err != nil {
			return "", "", false, fmt.Errorf("show create table %s: %w", table, err)
		}
		mode, err := compatModeFromDDL(ddl)
		if err != nil {
			return "", "", false, fmt.Errorf("detect compat mode from %s: %w", table, err)
		}
		if detected == "" {
			detected = mode
			continue
		}
		if detected != mode {
			return "", "", false, fmt.Errorf(
				"existing Doris embedding tables use mixed compat modes (%s and %s). %s is not interchangeable after %s_* tables are created; recreate the existing %s_* tables with a single mode",
				detected,
				mode,
				envDorisCompatMode,
				r.tableBaseName,
				r.tableBaseName,
			)
		}
	}

	return detected, tables[0], true, nil
}

func (r *dorisRepository) showCreateTable(ctx context.Context, table string) (string, error) {
	row := r.db.QueryRowContext(ctx, fmt.Sprintf("SHOW CREATE TABLE `%s`", table))
	var tableName, ddl string
	if err := row.Scan(&tableName, &ddl); err != nil {
		return "", err
	}
	return ddl, nil
}

func compatModeFromDDL(ddl string) (dorisCompatMode, error) {
	normalized := strings.ToLower(ddl)
	switch {
	case strings.Contains(normalized, "duplicate key("):
		return dorisCompatModeInnerProductDuplicate, nil
	case strings.Contains(normalized, "unique key("):
		return dorisCompatModeLegacy, nil
	default:
		return "", fmt.Errorf("unsupported table definition; expected UNIQUE KEY or DUPLICATE KEY")
	}
}

func (r *dorisRepository) probeVectorFunction(ctx context.Context, name string) error {
	var value float64
	return r.db.QueryRowContext(ctx, "SELECT "+name+"([1.0],[1.0])").Scan(&value)
}

func missingVectorFunction(err error) bool {
	var serverErr *mysql.MySQLError
	if !errors.As(err, &serverErr) {
		return false
	}
	// Doris may report an unknown function as a generic analysis error.
	msg := strings.ToLower(serverErr.Message)
	return serverErr.Number == 1305 || strings.Contains(msg, "unknown function") ||
		strings.Contains(msg, "no matching function") || strings.Contains(msg, "can not found function") ||
		(strings.Contains(msg, "function") && strings.Contains(msg, "does not exist"))
}

func (m dorisCompatMode) normalizeEmbeddings() bool {
	return m != dorisCompatModeLegacy
}

func (m dorisCompatMode) usesReplaceWrite() bool {
	return m != dorisCompatModeLegacy
}

func (m dorisCompatMode) usesRewriteChunkUpdates() bool {
	return m != dorisCompatModeLegacy
}
