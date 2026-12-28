package database

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
)

// PostgresDSNs keeps installation-only settings out of the runtime pool.
func PostgresDSNs(internalSearch bool) (app, install string, err error) {
	mode := strings.TrimSpace(os.Getenv("DB_SSLMODE"))
	switch mode {
	case "":
		mode = "disable"
	case "disable", "require", "verify-ca", "verify-full":
	default:
		return "", "", fmt.Errorf("invalid DB_SSLMODE %q", mode)
	}
	dsn := url.URL{Scheme: "postgres", User: url.UserPassword(os.Getenv("DB_USER"), os.Getenv("DB_PASSWORD")), Host: net.JoinHostPort(os.Getenv("DB_HOST"), os.Getenv("DB_PORT")), Path: "/" + os.Getenv("DB_NAME")}
	opts := url.Values{"sslmode": {mode}, "timezone": {"UTC"}}
	if mode == "disable" {
		// pgx reads PGSSLROOTCERT before checking sslmode unless the URL overrides it.
		opts.Set("sslrootcert", "")
	} else if path := os.Getenv("PGSSLROOTCERT"); path != "" {
		opts.Set("sslrootcert", path)
	}
	dsn.RawQuery = opts.Encode()
	app = dsn.String()
	opts.Set("options", fmt.Sprintf("-c app.skip_embedding=%t", !internalSearch))
	if mode == "verify-ca" && os.Getenv("PGSSLSNI") == "" {
		opts.Set("sslsni", "0")
	}
	dsn.RawQuery = opts.Encode()
	return app, dsn.String(), nil
}
