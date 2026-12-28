package docparser

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/somnifex/wekbgo/internal/models/limiter"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"strings"
	"sync/atomic"
)

const DefaultParseMaxConcurrency = 4

var parseLimit atomic.Int64

func init()                        { SetParseMaxConcurrency(DefaultParseMaxConcurrency) }
func SetParseMaxConcurrency(n int) { parseLimit.Store(int64(n)) }
func ParseMaxConcurrency() int     { return int(parseLimit.Load()) }

type gatedParseReader struct {
	key   string
	inner interfaces.DocReader
}

// Scope capacity to the resolved endpoint. Neither URLs nor credentials
// are exposed in the shared limiter's keys.
func gateParseReader(engine string, reader interfaces.DocReader) interfaces.DocReader {
	var endpoint string
	switch r := reader.(type) {
	case *mcReader:
		endpoint = r.endpoint
	case *MinerUReader:
		endpoint = r.endpoint
	case *PaddleOCRVLReader:
		endpoint = r.endpoint
	case *PaddleOCRVLCloudReader:
		endpoint = r.baseURL
	case *MinerUCloudReader: // shared cloud endpoint
	default:
		return reader
	}
	key := "docparse:" + engine
	if endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/"); endpoint != "" {
		key += fmt.Sprintf(":%x", sha256.Sum256([]byte(endpoint)))
	}
	return &gatedParseReader{key: key, inner: reader}
}

func (g *gatedParseReader) Read(ctx context.Context, req *types.ReadRequest) (*types.ReadResult, error) {
	reader, release := AcquireParseSlot(ctx, g)
	defer release()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return reader.Read(ctx, req)
}

// AcquireParseSlot unwraps a gated reader before starting its request timeout.
func AcquireParseSlot(ctx context.Context, reader interfaces.DocReader) (interfaces.DocReader, func()) {
	if g, ok := reader.(*gatedParseReader); ok {
		return g.inner, limiter.GateResource(ctx, g.key, ParseMaxConcurrency())
	}
	return reader, func() {}
}
