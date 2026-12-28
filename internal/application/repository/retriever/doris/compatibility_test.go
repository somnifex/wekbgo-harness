package doris

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestStreamLoadPublishTimeoutReportsCommittedTransaction(t *testing.T) {
	repo, _, _, cleanup := newTestRepo(t)
	defer cleanup()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Status":"Publish Timeout","TxnId":42,"Label":"chunk_update","NumberTotalRows":1,"NumberLoadedRows":1}`))
	}))
	defer server.Close()
	repo.feHTTPBase = server.URL
	err := repo.streamLoadOnce(context.Background(), "docs", []string{"id"}, []map[string]any{{"id": "1"}})
	require.ErrorContains(t, err, "committed but visibility unconfirmed")
	require.ErrorContains(t, err, "txn=42 label=chunk_update")
}

func TestStreamLoadFilteredRowsFail(t *testing.T) {
	repo, _, _, cleanup := newTestRepo(t)
	defer cleanup()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"Status":"Success","NumberTotalRows":1,"NumberLoadedRows":0,"NumberFilteredRows":1}`))
	}))
	defer server.Close()
	repo.feHTTPBase = server.URL
	err := repo.streamLoadOnce(context.Background(), "docs", []string{"id"}, []map[string]any{{"id": "1"}})
	require.ErrorContains(t, err, "filtered 1")
}
