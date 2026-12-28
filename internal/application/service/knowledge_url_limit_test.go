package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
)

func TestFileURLDownloadLimit(t *testing.T) {
	t.Setenv("SSRF_WHITELIST_EXTRA", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	for _, tc := range []struct {
		url, upload string
		limit       int
	}{{"", "", 10}, {"100", "20", 20}, {"", "5", 5}} {
		t.Run(fmt.Sprintf("%dMiB", tc.limit), func(t *testing.T) {
			t.Setenv("MAX_FILE_SIZE_MB", tc.upload)
			t.Setenv("MAX_FILE_URL_SIZE_MB", tc.url)
			limit := tc.limit << 20
			data := make([]byte, limit+1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/declared.txt":
					w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				case "/stream.txt":
					w.(http.Flusher).Flush()
					_, _ = w.Write(data)
				default:
					w.Header().Set("Content-Length", strconv.Itoa(limit))
					_, _ = w.Write(data[:limit])
				}
			}))
			defer srv.Close()
			for _, path := range []string{"/declared.txt", "/stream.txt", "/exact.txt"} {
				var name, ext string
				body, err := downloadFileFromURL(t.Context(), srv.URL+path, &name, &ext)
				if path == "/exact.txt" {
					require.NoError(t, err)
					require.Len(t, body, limit)
					require.Equal(t, "txt", ext)
				} else {
					require.ErrorContains(t, err, fmt.Sprintf("URL import limit of %d bytes (MAX_FILE_URL_SIZE_MB)", limit))
					require.Nil(t, body)
				}
			}
		})
	}
}
