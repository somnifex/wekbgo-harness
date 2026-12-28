package docparser

import (
	"context"
	"errors"
	"fmt"
	"github.com/somnifex/wekbgo/internal/types"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCloudIdentity(t *testing.T) {
	allowLoopbackSSRF(t)
	for _, body := range []string{
		`{"batch_id":"other","extract_result":{"state":"done","data_id":"id"}}`,
		`{"extract_result":[{"state":"done","data_id":"other","markdown":"wrong"}]}`,
		`{"extract_result":{"state":"done","file_name":"other.pdf","markdown":"wrong"}}`,
		`{"extract_result":[{"state":"done","markdown":"wrong"}]}`,
		`{"extract_result":[{"state":"done","data_id":"id"},{"state":"failed"}]}`,
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprintf(w, `{"code":0,"data":%s}`, body) }))
		c := &MinerUCloudReader{baseURL: server.URL, timeout: time.Second}
		_, _, _, err := c.pollBatchResult(t.Context(), "batch", "id", "test.pdf")
		server.Close()
		if !errors.Is(err, errCloudMismatch) {
			t.Fatal(body, err)
		}
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(403) }))
	defer server.Close()
	c := &MinerUCloudReader{baseURL: server.URL}
	if e := c.uploadFile(t.Context(), server.URL+"?signature=private", []byte("content")); e == nil || strings.Contains(e.Error(), "private") {
		t.Fatal(e)
	}
}
func TestCloudOriginalPages(t *testing.T) {
	allowLoopbackSSRF(t)
	c, calls := mockSplitCloud(t)
	c.apiKey = "test"
	parts := map[int][]byte{201: testPDF(5), 101: testPDF(100), 1: testPDF(100)}
	req := &types.ReadRequest{FileName: "book.pdf", FileType: "pdf"}
	r, e := c.ReadPDFParts(t.Context(), req, 205, parts)
	if e != nil || calls.Load() != 3 || len(r.SourceBlocks) != 3 || len(r.ImageRefs) != 3 {
		t.Fatal(e, calls.Load())
	}
	for i, b := range r.SourceBlocks {
		if b.Locator.Page != 100*i+1 || r.ImageRefs[i].SourceLocators[0].Page != 100*i+3 || !strings.HasPrefix(string([]rune(r.MarkdownContent)[b.Start:b.End]), "pages") {
			t.Fatal(b)
		}
	}
	c.BeforeUpload = func(first, last int) error {
		if first > 100 {
			return context.Canceled
		}
		return nil
	}
	if r, e = c.ReadPDFParts(t.Context(), req, 205, parts); r != nil || !errors.Is(e, context.Canceled) || calls.Load() != 4 {
		t.Fatal(r, e, calls.Load())
	}
	delete(parts, 101)
	if r, e = c.ReadPDFParts(t.Context(), req, 205, parts); e == nil || r != nil || calls.Load() != 4 {
		t.Fatal(r, e)
	}
}
func TestCloudArchivePaths(t *testing.T) {
	for _, name := range []string{"../bad.png", "a/../bad.png", "/absolute.jpg", "folder\\bad.png", "C:/book.png"} {
		if _, _, e := extractMarkdownZip(buildZip(t, map[string]string{"doc.md": "body", name: "invalid"}), "Test"); e == nil {
			t.Fatal(name)
		}
	}
}
