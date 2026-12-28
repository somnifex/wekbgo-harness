package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	sqlitevec "github.com/asg017/sqlite-vec-go-bindings/cgo"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

var registerVec = sync.OnceFunc(sqlitevec.Auto)

// The embedded *sql.DB owns all transactions, statements and writes. GORM
// replaces this pool with *sql.Tx inside a transaction, including nested reads.
type sqlitePool struct {
	*sql.DB
	reader *sql.DB
}

func (p *sqlitePool) GetDBConn() (*sql.DB, error) { return p.DB, nil }
func (p *sqlitePool) Close() error                { return errors.Join(p.reader.Close(), p.DB.Close()) }
func (p *sqlitePool) route(query string) *sql.DB {
	q := strings.TrimSpace(query)
	if len(q) > 6 && strings.EqualFold(q[:6], "select") && strings.ContainsRune(" \t\r\n", rune(q[6])) && !strings.ContainsAny(q, ";") {
		return p.reader
	}
	return p.DB
}
func (p *sqlitePool) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	return p.route(q).QueryContext(ctx, q, args...)
}
func (p *sqlitePool) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	return p.route(q).QueryRowContext(ctx, q, args...)
}

func sqlitePath(raw string, initialize bool) (string, bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false, errors.New("DB_PATH required for sqlite")
	}
	if strings.HasPrefix(raw, "file:") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", false, err
		}
		if u.Host != "" && u.Host != "localhost" || u.Fragment != "" {
			return "", false, errors.New("DB_PATH requires a local SQLite file")
		}
		mode := u.Query().Get("mode")
		if mode == "memory" {
			return ":memory:", true, nil
		}
		if mode != "" && mode != "rwc" && mode != "rw" || u.Query().Get("immutable") == "1" {
			return "", false, errors.New("SQLite requires a writable database")
		}
		raw = u.Path
		if u.Opaque != "" {
			raw, err = url.PathUnescape(u.Opaque)
			if err != nil {
				return "", false, err
			}
		}
		if runtime.GOOS == "windows" && len(raw) > 3 && raw[0] == '/' && raw[2] == ':' {
			raw = raw[1:]
		}
		if raw == "" {
			return "", false, errors.New("empty sqlite file path")
		}
		if mode == "rw" {
			initialize = false
		}
	}
	if raw == ":memory:" {
		return raw, true, nil
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return "", false, err
	}
	if initialize {
		err = os.MkdirAll(filepath.Dir(abs), 0700)
	} else {
		_, err = os.Stat(abs)
	}
	if err != nil {
		return "", false, err
	}
	return (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")}).String(), false, nil
}

func checkSQLiteSearch(pool *sql.DB) error {
	var ok bool
	if err := pool.QueryRow(`SELECT sqlite_compileoption_used('ENABLE_FTS5') AND vec_version()<>'' AND EXISTS(SELECT 1 FROM pragma_module_list WHERE name='vec0')`).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return errors.New("SQLite search requires CGO, sqlite_fts5 and sqlite-vec")
	}
	return nil
}

func OpenSQLite(path string, builtin, initialize bool, cfg *gorm.Config) (*gorm.DB, func() error, error) {
	file, memory, err := sqlitePath(path, initialize)
	if err != nil {
		return nil, nil, err
	}
	if builtin {
		registerVec()
	}
	const opts = "?_foreign_keys=on&_busy_timeout=5000"
	dsn := file + opts + "&_txlock=immediate"
	if !memory {
		if initialize {
			dsn += "&mode=rwc"
		} else {
			dsn += "&mode=rw"
		}
	}
	db, err := gorm.Open(sqlite.Open(dsn), cfg)
	if err != nil {
		return nil, nil, err
	}
	writer, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	writer.SetMaxOpenConns(1)
	writer.SetMaxIdleConns(1)
	closeDB := writer.Close
	ready := false
	defer func() {
		if !ready {
			_ = closeDB()
		}
	}()
	if builtin {
		if err = checkSQLiteSearch(writer); err != nil {
			return nil, nil, err
		}
	}
	if err = prepareSQLite(writer, initialize); err != nil {
		return nil, nil, err
	}
	if !memory {
		pragma := "PRAGMA journal_mode"
		if initialize {
			pragma += "=WAL"
		}
		var mode string
		if err = writer.QueryRow(pragma).Scan(&mode); err != nil {
			return nil, nil, err
		}
		if mode != "wal" && initialize {
			return nil, nil, fmt.Errorf("SQLite WAL unavailable: %s", mode)
		}
		if mode == "wal" && !cfg.PrepareStmt {
			reader, err := sql.Open("sqlite3", file+opts+"&mode=ro&_query_only=on")
			if err != nil {
				return nil, nil, err
			}
			pool := &sqlitePool{writer, reader}
			closeDB = pool.Close
			size := min(8, max(4, runtime.GOMAXPROCS(0)))
			reader.SetMaxOpenConns(size)
			reader.SetMaxIdleConns(size)
			if err = reader.Ping(); err != nil {
				return nil, nil, err
			}
			if builtin {
				if err = checkSQLiteSearch(reader); err != nil {
					return nil, nil, err
				}
			}
			db.ConnPool = pool
			db.Statement.ConnPool = pool
		}
	}
	ready = true
	return db, closeDB, nil
}
