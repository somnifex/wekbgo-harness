package service

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

const duckDBStartupBudget = 30 * time.Second

type duckTableReader struct {
	db         *sql.DB
	excelReady atomic.Bool
}

func newTableSampler(cleaner interfaces.ResourceCleaner) (tableSampler, error) {
	enabled, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("WEKBGO_DUCKDB_ENABLED")))
	if !enabled {
		return localTableSample, nil
	}
	reader, err := openDuckTableReader(cleaner)
	if err != nil {
		return nil, err
	}
	return reader.sample, nil
}

func openDuckTableReader(cleaner interfaces.ResourceCleaner) (*duckTableReader, error) {
	config := url.Values{
		"autoinstall_known_extensions": {"false"}, "autoload_known_extensions": {"false"},
		"threads": {"2"}, "memory_limit": {"256MB"},
	}
	if dir := strings.TrimSpace(os.Getenv("DUCKDB_EXTENSION_DIRECTORY")); dir != "" {
		config.Set("extension_directory", dir)
	}
	db, err := sql.Open("duckdb", "?"+config.Encode())
	if err != nil {
		return nil, fmt.Errorf("open DuckDB (requires CGO and -tags duckdb): %w", err)
	}
	db.SetMaxOpenConns(3)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	reader := &duckTableReader{db: db}
	offline, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("DUCKDB_SKIP_EXTENSION_LOAD")))
	stop := reader.prepare(offline, duckDBStartupBudget, func(ctx context.Context, cmd string) error {
		_, err := db.ExecContext(ctx, cmd)
		return err
	})
	cleaner.RegisterWithName("DuckDB", func() error { stop(); return db.Close() })
	return reader, nil
}

// Both extensions share a single startup budget. After that the loader stays
// alive until it finishes or the service shuts down.
func (r *duckTableReader) prepare(offline bool, budget time.Duration, exec func(context.Context, string) error) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, name := range []string{"excel", "spatial"} {
			if ctx.Err() != nil {
				return
			}
			if !offline {
				if err := exec(ctx, "INSTALL "+name); err != nil && ctx.Err() == nil {
					logger.Warnf(ctx, "DuckDB: failed to install %s: %v", name, err)
				}
			}
			if ctx.Err() != nil {
				return
			}
			if err := exec(ctx, "LOAD "+name); err != nil {
				if ctx.Err() == nil {
					logger.Warnf(ctx, "DuckDB: extension %s unavailable: %v", name, err)
				}
				continue
			}
			if name == "excel" {
				r.excelReady.Store(true)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(budget):
		logger.Warnf(ctx, "DuckDB extensions are still loading")
	}
	return func() { cancel(); <-done }
}

func (r *duckTableReader) sample(ctx context.Context, format string, raw []byte) (*tableSample, error) {
	var query string
	switch format {
	case "csv":
		if len(bytes.TrimSpace(raw)) == 0 {
			return nil, errors.New("table is empty")
		}
		query = "SELECT * FROM read_csv(?, header=true, all_varchar=true, delim=',')"
	case "xlsx":
		if !r.excelReady.Load() {
			return localTableSample(ctx, format, raw)
		}
		query = "SELECT * FROM read_xlsx(?, header=true, all_varchar=true, stop_at_empty=false)"
	default:
		return localTableSample(ctx, format, raw)
	}
	// Query the isolated file directly. No shared table or user-provided SQL.
	file, err := os.CreateTemp("", "wekbgo-table-*."+format)
	if err != nil {
		return nil, err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(raw)
	closeErr := file.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	rows, err := r.db.QueryContext(ctx, query, file.Name())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, errors.New("table is empty")
	}
	s := &tableSample{}
	s.add(ctx, names)
	cells := make([]sql.NullString, len(names))
	dest := make([]any, len(names))
	values := make([]string, len(names))
	for i := range cells {
		dest[i] = &cells[i]
	}
	for rows.Next() {
		if s.count >= tableSampleRows || s.remaining <= 0 {
			s.count++
			continue
		}
		if err := rows.Scan(dest...); err != nil {
			return nil, err
		}
		for i := range cells {
			values[i] = cells[i].String
		}
		s.add(ctx, values)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return s, nil
}
