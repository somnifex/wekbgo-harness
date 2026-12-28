package docparser

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/internal/models/limiter"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/stretchr/testify/require"
)

func TestParseEndpointRequests(t *testing.T) {
	allowLoopbackSSRF(t)
	defer SetParseMaxConcurrency(ParseMaxConcurrency())
	limiter.SetGovernor(limiter.NewLocalLimiter(), 0)
	defer limiter.SetGovernor(nil, 0)
	SetParseMaxConcurrency(1)
	started := make(chan struct{})
	blocked, release := context.WithCancel(t.Context())
	var requests atomic.Int32
	reply := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"errorCode":0,"result":{"layoutParsingResults":[{"markdown":{"text":"parsed"}}]}}`)
	}
	primary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requests.Add(1) == 1 {
			close(started)
			select {
			case <-blocked.Done():
			case <-r.Context().Done():
				return
			}
		}
		reply(w, r)
	}))
	defer primary.Close()
	defer release()
	other := httptest.NewServer(http.HandlerFunc(reply))
	defer other.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	read := func(ctx context.Context, addr string) error {
		reader := NewPaddleOCRVLReader(map[string]string{"paddleocr_vl_endpoint": addr})
		result, err := gateParseReader(PaddleOCRVLEngineName, reader).Read(ctx, &types.ReadRequest{
			FileName: "report.pdf", FileType: "pdf", FileContent: []byte("test"),
		})
		if err == nil && result.MarkdownContent != "parsed" {
			return errors.New("missing parsed document")
		}
		return err
	}
	done := make(chan error, 1)
	go func() { done <- read(ctx, primary.URL) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("first request returned before reaching server: %v", err)
	}
	wait, stop := context.WithTimeout(ctx, 100*time.Millisecond)
	defer stop()
	require.ErrorIs(t, read(wait, primary.URL+"/"), context.DeadlineExceeded)
	require.EqualValues(t, 1, requests.Load())
	require.NoError(t, read(ctx, other.URL))
	SetParseMaxConcurrency(0)
	require.NoError(t, read(ctx, primary.URL))
	require.EqualValues(t, 2, requests.Load())
	release()
	require.NoError(t, <-done)
}

func TestIndependentParseGate(t *testing.T) {
	old := ParseMaxConcurrency()
	defer SetParseMaxConcurrency(old)
	limiter.SetGovernor(limiter.NewLocalLimiter(), 0)
	defer limiter.SetGovernor(nil, 0)
	SetParseMaxConcurrency(1)
	reader := func(addr string) *gatedParseReader {
		return gateParseReader(MinerUEngineName, &MinerUReader{endpoint: addr}).(*gatedParseReader)
	}
	a, b, c := reader("https://example.org/"), reader("https://example.org"), reader("https://other.org")
	if a.key != b.key || a.key == c.key {
		t.Fatal("unexpected limiter keys")
	}
	_, release := AcquireParseSlot(context.Background(), a)
	defer release()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := b.Read(ctx, &types.ReadRequest{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected canceled wait, got %v", err)
	}
	SetParseMaxConcurrency(0)
	unwrapped, free := AcquireParseSlot(context.Background(), b)
	free()
	if unwrapped != b.inner {
		t.Fatal("gate was acquired twice")
	}
}
func TestMinerUArchiveLimits(t *testing.T) {
	for _, v := range []string{" ", "0", "-1", "9223372036854775808"} {
		t.Setenv(mineruMaxZipBytesEnv, v)
		if minerUMaxZipBytes() != 1<<30 {
			t.Fatal(v)
		}
	}
	t.Setenv(mineruMaxZipBytesEnv, "4")
	if _, err := readResultPackage(strings.NewReader("1234"), minerUMaxZipBytes()); err != nil {
		t.Fatal(err)
	}
	if _, err := readResultPackage(strings.NewReader("12345"), minerUMaxZipBytes()); err == nil || !strings.Contains(err.Error(), mineruMaxZipBytesEnv) {
		t.Fatal(err)
	}
	t.Setenv(mineruMaxZipEntryBytesEnv, "4")
	if _, _, err := extractMarkdownZip(buildZip(t, map[string]string{"a.md": "12345"}), "test"); err == nil || !strings.Contains(err.Error(), mineruMaxZipEntryBytesEnv) {
		t.Fatal(err)
	}
}
