package docparser

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/docreader/proto"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
)

func allowReaderTest(t *testing.T) {
	t.Setenv("SSRF_WHITELIST", "127.0.0.1")
	utils.ResetSSRFWhitelistForTest()
	t.Cleanup(utils.ResetSSRFWhitelistForTest)
	t.Setenv("GRPC_TLS_ENABLED", "false")
}
func TestDocReaderHTTPReconnect(t *testing.T) {
	allowReaderTest(t)
	addr, transport, err := NormalizeReaderAddress("127.0.0.1:443/root/", "HTTPS")
	require.NoError(t, err)
	require.Equal(t, "https", transport)
	require.Equal(t, "https://127.0.0.1:443/root", addr)
	p, err := NewHTTPReaderForTransport("", "https")
	require.NoError(t, err)
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/fail/list-engines":
			w.WriteHeader(503)
			return
		case "/slow/list-engines":
			close(started)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case "/ok/list-engines":
		default:
			t.Error(r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"engines":[]}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	require.NoError(t, p.Reconnect(ctx, srv.URL+"/ok/"))
	require.Error(t, p.Reconnect(ctx, srv.URL+"/fail"))
	addr, transport, connected := p.ConnectionInfo()
	require.Equal(t, "http", transport)
	require.Equal(t, srv.URL+"/ok", addr)
	require.True(t, connected)
	done := make(chan error, 1)
	go func() { done <- p.Reconnect(ctx, srv.URL+"/slow") }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal(err)
	}
	require.NoError(t, p.Close())
	close(release)
	require.ErrorIs(t, <-done, errReaderChanged)
	require.False(t, p.IsConnected())
	require.Empty(t, p.base())
}

type infoServer struct {
	proto.UnimplementedDocReaderServer
	version          string
	err              error
	started, release chan struct{}
}

func (s *infoServer) GetInfo(ctx context.Context, _ *proto.GetInfoRequest) (*proto.GetInfoResponse, error) {
	if s.started != nil {
		close(s.started)
		select {
		case <-s.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return &proto.GetInfoResponse{Version: s.version}, s.err
}

func serveReader(t *testing.T, s proto.DocReaderServer, opts ...grpc.ServerOption) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer(opts...)
	proto.RegisterDocReaderServer(srv, s)
	go srv.Serve(l)
	t.Cleanup(srv.Stop)
	return l.Addr().String()
}

type readerConnectionStats struct {
	opened, closed atomic.Int32
}

func (*readerConnectionStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}
func (*readerConnectionStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}
func (*readerConnectionStats) HandleRPC(context.Context, stats.RPCStats) {}
func (s *readerConnectionStats) HandleConn(_ context.Context, event stats.ConnStats) {
	switch event.(type) {
	case *stats.ConnBegin:
		s.opened.Add(1)
	case *stats.ConnEnd:
		s.closed.Add(1)
	}
}

func TestLateGRPCConnectionRetired(t *testing.T) {
	allowReaderTest(t)
	for _, action := range []string{"close", "reconnect"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			p, err := NewGRPCDocumentReader("")
			require.NoError(t, err)
			defer p.Close()
			counts := &readerConnectionStats{}
			slow := &infoServer{started: make(chan struct{}), release: make(chan struct{})}
			addr := serveReader(t, slow, grpc.StatsHandler(counts))
			done := make(chan error, 1)
			go func() { done <- p.Reconnect(ctx, addr) }()
			select {
			case <-slow.started:
			case err := <-done:
				t.Fatalf("probe ended early: %v", err)
			}
			if action == "close" {
				require.NoError(t, p.Close())
			} else {
				require.NoError(t, p.Reconnect(ctx, serveReader(t, &infoServer{version: "current"})))
			}
			close(slow.release)
			require.ErrorIs(t, <-done, errReaderChanged)
			require.Eventually(t, func() bool { return counts.closed.Load() == 1 }, 3*time.Second, 10*time.Millisecond)
			require.EqualValues(t, 1, counts.opened.Load())
			require.Equal(t, action == "reconnect", p.IsConnected())
		})
	}
}

func TestDocReaderGRPCReconnect(t *testing.T) {
	allowReaderTest(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	old := serveReader(t, &infoServer{version: "first"})
	p, err := NewGRPCDocumentReader(old)
	require.NoError(t, err)
	defer p.Close()
	require.Error(t, p.Reconnect(ctx, serveReader(t, &infoServer{err: status.Error(codes.Unavailable, "no")})))
	v, _, err := p.GetVersionInfo(ctx)
	require.NoError(t, err)
	require.Equal(t, "first", v)
	leased, release := p.acquireClient()
	defer release()
	slow := &infoServer{started: make(chan struct{}), release: make(chan struct{})}
	target := serveReader(t, slow)
	done := make(chan error, 1)
	go func() { done <- p.Reconnect(ctx, target) }()
	select {
	case <-slow.started:
	case err := <-done:
		t.Fatal(err)
	}
	legacy := serveReader(t, &infoServer{err: status.Error(codes.Unimplemented, "legacy")})
	require.NoError(t, p.Reconnect(ctx, legacy))
	close(slow.release)
	require.ErrorIs(t, <-done, errReaderChanged)
	addr, _, connected := p.ConnectionInfo()
	require.True(t, connected)
	require.Equal(t, legacy, addr)
	info, err := leased.GetInfo(ctx, &proto.GetInfoRequest{})
	require.NoError(t, err)
	require.Equal(t, "first", info.GetVersion())
	require.NoError(t, p.Close())
	require.False(t, p.IsConnected())
	require.ErrorIs(t, p.Reconnect(ctx, old), errReaderChanged)
}

func TestBundledDocReaderReconnect(t *testing.T) {
	if os.Getenv("DOCREADER_REQUIRE_LIVE_TESTS") != "true" || os.Getenv("DOCREADER_TEST_ADDR") != "docreader:50051" {
		t.Skip("requires a dedicated bundled DocReader")
	}
	const address = "docreader:50051"
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	reader, err := NewGRPCDocumentReader(address)
	require.NoError(t, err)
	defer reader.Close()
	for i := 0; i < 2; i++ {
		if i == 1 {
			require.NoError(t, reader.Reconnect(ctx, address))
		}
		result, err := reader.Read(ctx, &types.ReadRequest{
			FileName: "sample.md", FileType: "md", FileContent: []byte("# 文档解析测试"),
		})
		require.NoError(t, err)
		require.Contains(t, result.MarkdownContent, "文档解析测试")
	}
}

func TestHTTPReaderClosesIdleConnection(t *testing.T) {
	allowReaderTest(t)
	var idle, closed atomic.Int32
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"engines":[]}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		switch s {
		case http.StateIdle:
			idle.Add(1)
		case http.StateClosed:
			closed.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	reader, err := NewHTTPDocumentReader(srv.URL)
	require.NoError(t, err)
	_, err = reader.ListEngines(t.Context(), nil)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return idle.Load() == 1 }, time.Second, 10*time.Millisecond)
	require.NoError(t, reader.Close())
	require.Eventually(t, func() bool { return closed.Load() == 1 }, time.Second, 10*time.Millisecond)
}
