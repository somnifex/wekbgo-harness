package database

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/require"
)

func TestDisabledTLSIgnoresMissingRoot(t *testing.T) {
	t.Setenv("DB_HOST", "127.0.0.1")
	t.Setenv("DB_PORT", "5432")
	t.Setenv("DB_SSLMODE", "disable")
	t.Setenv("PGSSLROOTCERT", filepath.Join(t.TempDir(), "missing.crt"))
	app, _, err := PostgresDSNs(true)
	require.NoError(t, err)
	config, err := pgx.ParseConfig(app)
	require.NoError(t, err)
	require.Nil(t, config.TLSConfig)
}

// tests/e2e/postgres-tls.mjs provides a fresh local cluster and its temporary CA.
func TestPostgresTLSIntegration(t *testing.T) {
	port := os.Getenv("WEKBGO_TLS_TEST_PORT")
	if port == "" {
		t.Skip("run node tests/e2e/postgres-tls.mjs")
	}
	t.Setenv("DB_PORT", port)
	t.Setenv("DB_USER", "postgres")
	t.Setenv("DB_NAME", "wekbgo_tls")
	t.Setenv("PGSSLSNI", "")
	ca := os.Getenv("PGSSLROOTCERT")
	require.NotEmpty(t, ca)
	for _, tc := range []struct {
		mode, host, root, failure string
	}{
		{"verify-full", "127.0.0.1", ca, ""},
		{"verify-full", "localhost", ca, "certificate"},
		{"verify-ca", "localhost", ca, ""},
		{"verify-ca", "127.0.0.1", ca + ".other", "unknown authority"},
		{"verify-full", "127.0.0.1", ca + ".other", "unknown authority"},
		{"verify-ca", "127.0.0.1", ca + ".missing", "root"},
		{"require", "127.0.0.1", "", ""},
		{"disable", "127.0.0.1", ca + ".missing", ""},
	} {
		t.Run(tc.mode+"/"+tc.host, func(t *testing.T) {
			t.Setenv("DB_HOST", tc.host)
			t.Setenv("DB_SSLMODE", tc.mode)
			t.Setenv("PGSSLROOTCERT", tc.root)
			app, install, err := PostgresDSNs(true)
			require.NoError(t, err)
			for driver, dsn := range map[string]string{"postgres": install, "pgx": app} {
				t.Run(driver, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					db, err := sql.Open(driver, dsn)
					var encrypted bool
					if err == nil {
						defer db.Close()
						err = db.QueryRowContext(ctx, "SELECT ssl FROM pg_stat_ssl WHERE pid=pg_backend_pid()").Scan(&encrypted)
					}
					if tc.failure != "" {
						require.ErrorContains(t, err, tc.failure)
						return
					}
					require.NoError(t, err)
					require.Equal(t, tc.mode != "disable", encrypted)
				})
			}
			if tc.failure == "" {
				if tc.mode == "verify-full" {
					require.ErrorContains(t, PrepareSchema(install, false), "empty database")
					require.NoError(t, PrepareSchema(install, true))
				}
				require.NoError(t, PrepareSchema(install, false))
			}
		})
	}
}
