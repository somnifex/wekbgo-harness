package docparser

import (
	"context"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/docreader/proto"
	"github.com/somnifex/wekbgo/internal/models/limiter"
	"github.com/somnifex/wekbgo/internal/types"

	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/stretchr/testify/require"
)

// stubRemote stands in for the docreader client. NewReader only ever hands it
// back, so the embedded interface is never called — and would panic if routing
// ever sent a parse here by mistake.
type stubRemote struct{ interfaces.DocReader }

func TestNewReaderRoutesByEngine(t *testing.T) {
	ctx := context.Background()
	remote := &stubRemote{}
	deps := ReaderDeps{Remote: remote}

	cases := []struct {
		name     string
		engine   string
		fileType string
		isURL    bool
		want     any
	}{
		{name: "simple engine", engine: SimpleEngineName, fileType: "md", want: &SimpleFormatReader{}},
		{name: "builtin engine goes remote", engine: BuiltinEngineName, fileType: "md", want: remote},
		{name: "unset engine handles simple formats in Go", fileType: "csv", want: &SimpleFormatReader{}},
		{name: "unset engine sends complex formats to docreader", fileType: "docx", want: remote},
		{name: "default pptx engine is remote markitdown", engine: "markitdown", fileType: "pptx", want: remote},
		{name: "URLs always go to docreader", fileType: "md", isURL: true, want: remote},
		{name: "docreader-only engines fall through", engine: "markitdown", fileType: "docx", want: remote},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader, err := NewReader(ctx, tc.engine, tc.fileType, tc.isURL, deps)
			if err != nil {
				t.Fatalf("NewReader: %v", err)
			}
			if _, isSimple := tc.want.(*SimpleFormatReader); isSimple {
				if _, ok := reader.(*SimpleFormatReader); !ok {
					t.Fatalf("reader = %T, want *SimpleFormatReader", reader)
				}
				return
			}
			if reader != tc.want {
				t.Fatalf("reader = %T, want the docreader client", reader)
			}
		})
	}
}

// A disconnected docreader has to surface as an error, not as a nil reader the
// caller would dereference.
func TestNewReaderReportsDisconnectedDocReader(t *testing.T) {
	if _, err := NewReader(context.Background(), BuiltinEngineName, "docx", false, ReaderDeps{}); err == nil {
		t.Fatal("NewReader succeeded without a docreader connection, want an error")
	}
}

// A knowledge base rule that pins xlsx to the self-hosted MinerU engine must
// build the MinerU reader instead of falling through to the docreader.
func TestNewReaderRoutesXlsxToMinerU(t *testing.T) {
	deps := ReaderDeps{
		Remote:    &stubRemote{},
		Overrides: map[string]string{"mineru_endpoint": "http://mineru.example:8000"},
	}
	reader, err := NewReader(context.Background(), MinerUEngineName, "xlsx", false, deps)
	if err != nil {
		t.Fatalf("NewReader: %v", err)
	}
	reader, release := AcquireParseSlot(context.Background(), reader)
	defer release()
	if _, ok := reader.(*MinerUReader); !ok {
		t.Fatalf("reader = %T, want *MinerUReader", reader)
	}
}

type parseSlotCounter struct{ calls int }

func (c *parseSlotCounter) Acquire(context.Context, string, int) (func(), error) {
	c.calls++
	return func() {}, nil
}

type xlsxServer struct {
	proto.UnimplementedDocReaderServer
}

func (*xlsxServer) Read(_ context.Context, req *proto.ReadRequest) (*proto.ReadResponse, error) {
	return &proto.ReadResponse{MarkdownContent: req.FileName}, nil
}

func TestXLSXSwitchBackToGRPC(t *testing.T) {
	allowReaderTest(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	remote, err := NewGRPCDocumentReader(serveReader(t, &xlsxServer{}))
	require.NoError(t, err)
	defer remote.Close()
	counter := &parseSlotCounter{}
	limiter.SetGovernor(counter, 0)
	defer limiter.SetGovernor(nil, 0)
	defer SetParseMaxConcurrency(ParseMaxConcurrency())
	SetParseMaxConcurrency(1)
	deps := ReaderDeps{Remote: remote, Overrides: map[string]string{"mineru_endpoint": "http://mineru.example:8000"}}
	for _, engine := range []string{BuiltinEngineName, MinerUEngineName, BuiltinEngineName} {
		reader, err := NewReader(ctx, engine, "xlsx", false, deps)
		require.NoError(t, err)
		inner, release := AcquireParseSlot(ctx, reader)
		if engine == MinerUEngineName {
			require.IsType(t, &MinerUReader{}, inner)
			require.Equal(t, 1, counter.calls)
		} else {
			require.Same(t, remote, inner)
			result, err := inner.Read(ctx, &types.ReadRequest{FileName: "report.xlsx", FileType: "xlsx"})
			require.NoError(t, err)
			require.Equal(t, "report.xlsx", result.MarkdownContent)
		}
		release()
	}
	require.Equal(t, 1, counter.calls)
}
