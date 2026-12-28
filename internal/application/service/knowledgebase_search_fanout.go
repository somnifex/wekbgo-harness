package service

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	secutils "github.com/somnifex/wekbgo/internal/utils"
	"golang.org/x/sync/errgroup"
)

// Default fan-out limits. Tuned for current production sizing: at most 4
// stores per request and 30s per group, matching engine_factory.go defaults.
const (
	defaultMultiStoreRetrieveTimeout = 30 * time.Second
	defaultMultiStoreFanoutLimit     = 4
)

// retrieveFromStores executes Retrieve per storeGroup with bounded
// concurrency and a per-group timeout. When >1 group is present AND the
// collected results span >1 engine type, the normalizer rescales vector
// scores into [0, 1] before fusion.
//
// One failed group does not cancel its siblings. A successful empty
// response is still a successful retrieval. Parent cancellation takes priority.
//
// Fast path: len(groups) == 1 → returns the single engine's Retrieve
// directly with zero fan-out overhead. This is the dominant case today
// because every existing KB has vector_store_id = NULL.
//
// Concurrency cap: g.SetLimit(defaultMultiStoreFanoutLimit) bounds
// per-request fan-out concurrency. NOTE: this caps application-level
// goroutine count but does NOT set MaxOpenConns on the shared gorm pool
// (unlimited for Postgres unless DB_MAX_OPEN_CONNS is set). Operators
// should set DB_MAX_OPEN_CONNS per their PG max_connections budget.
func (s *knowledgeBaseService) retrieveFromStores(
	ctx context.Context,
	groups []*storeGroup,
	normalizer retriever.ScoreNormalizer,
) ([]*types.RetrieveResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if len(groups) == 0 {
		return nil, nil
	}
	run := func(ctx context.Context, group *storeGroup) ([]*types.RetrieveResult, error) {
		local := *group
		local.validateHits = s.currentHits
		return retrieveGroup(ctx, &local)
	}
	if len(groups) == 1 {
		out, err := run(ctx, groups[0])
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return out, err
	}

	timeout := multiStoreRetrieveTimeout()

	var (
		mu  sync.Mutex
		all []*types.RetrieveResult
	)
	var g errgroup.Group
	successes := 0
	g.SetLimit(defaultMultiStoreFanoutLimit)

	for i := range groups {
		if ctx.Err() != nil {
			break
		}
		grp := groups[i]
		g.Go(func() error {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			gcCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			res, err := run(gcCtx, grp)
			if err != nil {
				logger.WarnWithFields(ctx, logger.Fields{

					"kb_count":   len(grp.KBIDs),
					"store_kind": storeKindLabel(grp.StoreID),
				}, fmt.Sprintf("multi-store retrieve failed: %v", err))
				return fmt.Errorf("store group retrieve: %w", err)
			}
			mu.Lock()
			successes++
			all = append(all, res...)
			mu.Unlock()
			return nil
		})
	}
	_ = g.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if successes == 0 {
		return nil, apperrors.NewVectorStoreUnavailableError("vector retrieval unavailable")
	}

	// Apply normalizer only when results span >1 distinct engine type.
	// Same-engine results keep their native scale — raw scores produced by
	// the same engine are directly comparable.
	if hasMixedEngineTypes(all) {
		seenUnknown := make(map[types.RetrieverEngineType]struct{})
		for _, rr := range all {
			for _, hit := range rr.Results {
				hit.Score = normalizer.Normalize(
					ctx, hit.Score, rr.RetrieverType, rr.RetrieverEngineType)
			}
			if !isKnownEngineType(rr.RetrieverEngineType) {
				if _, dup := seenUnknown[rr.RetrieverEngineType]; !dup {
					seenUnknown[rr.RetrieverEngineType] = struct{}{}
					// Engine type strings can originate from operator
					// configuration; sanitize before logging to defeat
					// CR/LF/tab log injection.
					logger.WarnWithFields(ctx, logger.Fields{
						"engine_type": secutils.SanitizeForLog(string(rr.RetrieverEngineType)),
					}, "score normalizer: unknown engine type, applying clamp01 fallback")
				}
			}
		}
	}
	return all, nil
}

// retrieveGroup verifies and refills each pool before applying image rules.
func retrieveGroup(ctx context.Context, g *storeGroup) ([]*types.RetrieveResult, error) {
	params := paramsWithTopK(g)
	res, err := retrieveObservedImagePool(ctx, g, params, "initial")
	res, err = retainPartialResults(ctx, g, res, err)
	if err != nil {
		return nil, err
	}
	if err := validateAndRefill(ctx, g, params, res); err != nil {
		return nil, err
	}
	for _, rr := range res {
		if rr != nil {
			out := summarizeImagePool(rr, g)
			out["retriever"], out["kb_ids"] = rr.RetrieverType, g.KBIDs
			recordImageRecallDecision(ctx, "filter_decision", rr.RetrieverType, out)
		}
	}
	filterImageHits(res, g)
	return res, nil
}

// retainPartialResults keeps results that arrive together with an error.
//
// CompositeRetrieveEngine returns a non-nil error alongside results when a
// retriever leg or collection fails but other retrievals succeed. Dropping the
// results would turn a degraded store into a total search failure and lose the
// evidence that was retrieved; returning them without a trace would let callers
// treat an incomplete answer as complete. So the failure is logged at WARN —
// this is the closest consumer that still knows the store group — and the
// results are returned with a nil error. Failures with no results remain fatal.
func retainPartialResults(
	ctx context.Context, g *storeGroup, res []*types.RetrieveResult, err error,
) ([]*types.RetrieveResult, error) {
	if err == nil || len(res) == 0 {
		return res, err
	}
	logger.WarnWithFields(ctx, logger.Fields{

		"kb_count":    len(g.KBIDs),
		"store_kind":  storeKindLabel(g.StoreID),
		"result_sets": len(res),
	}, fmt.Sprintf("retrieve returned partial results: %v", err))
	return res, nil
}

// paramsWithTopK builds a fresh []RetrieveParams for a group. BaseParams
// stay immutable; only TopK is overridden. This isolates iterative FAQ's
// TopK mutation from the goroutines that read params inside Retrieve,
// so no aliasing assumption is required for the outer slice (and -race
// will not flag this path).
//
// The value-copy of each RetrieveParams shallow-copies its reference
// fields (Embedding, KnowledgeBaseIDs, TagIDs, KnowledgeIDs,
// AdditionalParams). All fan-out goroutines from a single
// retrieveFromStores call therefore share the same backing arrays for
// those fields. Every retriever implementation today treats them as
// read-only, so this is safe — but the immutability of reference
// fields is a caller contract. If a future retriever ever mutates
// Embedding in-place (e.g. to L2-normalize), -race will surface the
// regression.
func paramsWithTopK(g *storeGroup) []types.RetrieveParams {
	out := make([]types.RetrieveParams, len(g.BaseParams))
	for i, p := range g.BaseParams {
		p.TopK = g.TopK
		if g.imageRecall() {
			p = withImageRecall(p)
		}
		out[i] = p
	}
	return out
}

// hasMixedEngineTypes returns true if results span 2+ distinct
// RetrieverEngineType values. Empty/zero values count as their own bucket.
func hasMixedEngineTypes(results []*types.RetrieveResult) bool {
	if len(results) < 2 {
		return false
	}
	first := results[0].RetrieverEngineType
	for _, r := range results[1:] {
		if r.RetrieverEngineType != first {
			return true
		}
	}
	return false
}

// isKnownEngineType reports whether the given engine type has a
// hard-coded normalization entry in EngineAwareNormalizer. Used by the
// caller of Normalize to deduplicate "unknown engine" WARN logs per
// request.
func isKnownEngineType(t types.RetrieverEngineType) bool {
	switch t {
	case types.ElasticsearchRetrieverEngineType,
		types.ElasticFaissRetrieverEngineType,
		types.MilvusRetrieverEngineType,
		types.PostgresRetrieverEngineType,
		types.QdrantRetrieverEngineType,
		types.WeaviateRetrieverEngineType,
		types.SQLiteRetrieverEngineType,
		types.InfinityRetrieverEngineType,
		types.TencentVectorDBRetrieverEngineType,
		types.DorisRetrieverEngineType:
		return true
	}
	return false
}

// multiStoreRetrieveTimeout reads MULTI_STORE_RETRIEVE_TIMEOUT_SEC; falls
// back to defaultMultiStoreRetrieveTimeout (30s) on absence, parse error,
// or non-positive values.
func multiStoreRetrieveTimeout() time.Duration {
	raw := os.Getenv("MULTI_STORE_RETRIEVE_TIMEOUT_SEC")
	if raw == "" {
		return defaultMultiStoreRetrieveTimeout
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return defaultMultiStoreRetrieveTimeout
	}
	return time.Duration(n) * time.Second
}

// storeKindLabel returns "env" or "bound" for log fields. Never echoes the
// raw store UUID.
func storeKindLabel(storeID string) string {
	if storeID == "" {
		return "env"
	}
	return "bound"
}
