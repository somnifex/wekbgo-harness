package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/types"
)

// Image vectors share one vector search with text, but they do not score
// like text: a text query lands measurably further from an image than from a
// passage saying the same thing (the modality gap). So they get their own
// threshold, and vector retrieval widens its pool to leave them room.
const (
	// imageVectorThreshold caps the image recall threshold at an empirical
	// value; a lower text threshold, or none, still wins.
	imageVectorThreshold = 0.2
	// imageRecallWidening is how much larger the vector pool is when image
	// hits compete in it: one half again, so text keeps close to the pool
	// it had before images arrived.
	imageRecallWidening = 2 // TopK + TopK/imageRecallWidening
)

// imageThreshold is the threshold an image hit must pass when text hits must
// pass textThreshold.
func imageThreshold(textThreshold float64) float64 {
	return min(textThreshold, imageVectorThreshold)
}

// applyImageRecall marks, on each store group, the KBs whose image vectors
// this search recalls. A KB takes part only when it opted in
// (KnowledgeBase.IsImageVectorEnabled) and the search's embedding model
// embeds images; a model that merely could is not enough, since one that
// takes images is often chosen for text alone. Groups left without such a
// KB search exactly as text-only ones and drop any image row they meet.
func (s *knowledgeBaseService) applyImageRecall(ctx context.Context,
	kbs []*types.KnowledgeBase, groups []*storeGroup, params types.SearchParams,
) {
	if params.DisableVectorMatch {
		return
	}
	optedIn := make(map[string]struct{})
	var modelKB *types.KnowledgeBase
	for _, kb := range kbs {
		if kb.IsImageVectorEnabled() && kb.EmbeddingModelID != "" {
			optedIn[kb.ID] = struct{}{}
			if modelKB == nil {
				modelKB = kb
			}
		}
	}
	// Ask about the model only when some KB wants images; the vector KBs of
	// a search share one model (validateSameEmbeddingModel).
	if modelKB == nil || !s.embeddingTakesImages(ctx, modelKB) {
		return
	}
	for _, g := range groups {
		for _, id := range g.KBIDs {
			if _, ok := optedIn[id]; !ok {
				continue
			}
			if g.ImageKBIDs == nil {
				g.ImageKBIDs = make(map[string]struct{})
			}
			g.ImageKBIDs[id] = struct{}{}
		}
		if g.imageRecall() {
			g.VectorThreshold = params.VectorThreshold
		}
	}
}

// embeddingTakesImages reports whether kb's embedding model embeds images,
// which is what puts image vectors in its index.
func (s *knowledgeBaseService) embeddingTakesImages(ctx context.Context, kb *types.KnowledgeBase) bool {
	var (
		model embedding.Embedder
		err   error
	)
	model, err = s.modelService.GetEmbeddingModel(ctx, kb.EmbeddingModelID)
	if err != nil {
		// The query embedding already resolved this model, so a failure here
		// is transient; searching as text-only is the safe fallback.
		logger.Warnf(ctx, "image recall: resolve embedding model %s: %v", kb.EmbeddingModelID, err)
		return false
	}
	_, ok := embedding.AsImageEmbedder(model)
	return ok
}

// withImageRecall widens a document vector search to leave room for image
// hits and lowers its threshold to theirs; filterImageHits restores the text
// threshold on text hits afterwards. FAQ indexes hold no images.
func withImageRecall(p types.RetrieveParams) types.RetrieveParams {
	if p.RetrieverType != types.VectorRetrieverType || p.KnowledgeType != "" {
		return p
	}
	p.TopK = min(p.TopK+p.TopK/imageRecallWidening, maxRetrievalPoolSize)
	p.Threshold = imageThreshold(p.Threshold)
	return p
}

// filterImageHits holds each hit of one store group to the threshold of its
// kind. It runs before score normalization, while scores are still on the
// scale the thresholds were set in.
//
// Keyword hits on image rows are dropped whatever the group: the row's
// Content is the caption, whose own chunk is already keyword-indexed, so a
// match there would count the same text twice. Vector hits on image rows
// are kept only for KBs that recall images; a KB that indexed images while
// opted in and has since opted out gets none back.
func filterImageHits(results []*types.RetrieveResult, g *storeGroup) {
	for _, rr := range results {
		if rr == nil {
			continue
		}
		kept := rr.Results[:0]
		for _, hit := range rr.Results {
			if keepHit(hit, rr.RetrieverType, g) {
				kept = append(kept, hit)
			}
		}
		// Clear the tail so dropped hits are not kept alive by the array.
		clear(rr.Results[len(kept):])
		rr.Results = kept
	}
}

func keepHit(hit *types.IndexWithScore, retriever types.RetrieverType, g *storeGroup) bool {
	if hit != nil && retriever == types.VectorRetrieverType {
		// Preserve the raw score before normalization and fusion.
		hit.VectorScore = hit.Score
	}
	return imageHitDropReason(hit, retriever, g) == ""
}

// imageHitDropReason is shared by filtering and diagnostics so the trace uses
// the actual admission rules. It does not mutate scores or candidate order.
func imageHitDropReason(hit *types.IndexWithScore, retriever types.RetrieverType, g *storeGroup) string {
	if hit == nil {
		return "nil_hit"
	}
	image := hit.SourceType == types.ImageSourceType
	switch retriever {
	case types.KeywordsRetrieverType:
		if image {
			return "duplicate_image_keyword"
		}
	case types.VectorRetrieverType:
		if image {
			if staleImage(hit, g) {
				return "image_recall_disabled"
			}
			if !(hit.Score >= imageThreshold(g.VectorThreshold)) {
				return "below_image_threshold"
			}
		} else if g.imageRecall() && !(hit.Score >= g.VectorThreshold) {
			return "below_text_threshold"
		}
	}
	return ""
}

// staleImage reports whether a vector hit is an image row of a KB that does
// not recall images: indexed while it was opted in, kept after it opted out.
func staleImage(hit *types.IndexWithScore, g *storeGroup) bool {
	if hit == nil || hit.SourceType != types.ImageSourceType {
		return false
	}
	_, recalled := g.ImageKBIDs[hit.KnowledgeBaseID]
	return !recalled
}

// droppedImage reports whether filterImageHits drops a hit for being an
// image row, whatever it scored: any keyword hit on one, and a vector hit on
// a stale one.
func droppedImage(hit *types.IndexWithScore, retriever types.RetrieverType, g *storeGroup) bool {
	if retriever == types.KeywordsRetrieverType {
		return hit != nil && hit.SourceType == types.ImageSourceType
	}
	return staleImage(hit, g)
}

func countDroppedImages(hits []*types.IndexWithScore, retriever types.RetrieverType, g *storeGroup) int {
	n := 0
	for _, hit := range hits {
		if droppedImage(hit, retriever, g) {
			n++
		}
	}
	return n
}

// Validate each returned pool against its original request. A document and
// a FAQ request can finish in either order, including when neither has hits.
func validateAndRefill(ctx context.Context, g *storeGroup, params []types.RetrieveParams, res []*types.RetrieveResult) error {
	for i, rr := range res {
		if rr == nil {
			continue
		}
		idx := slices.IndexFunc(params, func(p types.RetrieveParams) bool {
			return p.RetrieverType == rr.RetrieverType && p.KnowledgeType == rr.KnowledgeType
		})
		if idx < 0 {
			return fmt.Errorf("unexpected retrieval pool")
		}
		p := params[idx]
		want := p.TopK
		external := rr.RetrieverEngineType != types.PostgresRetrieverEngineType && rr.RetrieverEngineType != types.SQLiteRetrieverEngineType
		var previous []*types.IndexWithScore
		best := -1
		for {
			if err := ctx.Err(); err != nil {
				return err
			}
			raw := len(rr.Results)
			if external && (raw > 0 || len(previous) > 0) {
				if g.validateHits == nil {
					return fmt.Errorf("missing current document validator")
				}
				// Approximate search need not return the same prefix at a larger
				// depth. Recheck and deduplicate both sets against the current DB.
				current, err := g.validateHits(ctx, p.KnowledgeBaseIDs, append(previous, rr.Results...))
				if err != nil {
					return err
				}
				rr.Results = current
				previous = current
			}
			kept := len(rr.Results) - countDroppedImages(rr.Results, rr.RetrieverType, g)
			// Only the latest external pool has been revalidated. Built-in
			// image refills can retain a fuller previous search.
			if external || kept > best {
				res[i] = rr
				best = kept
			}
			if want <= 0 || kept >= want || raw < p.TopK || p.TopK >= maxRetrievalPoolSize || rr.Error != nil {
				break
			}
			p.TopK = min(2*p.TopK, maxRetrievalPoolSize)
			more, ok := refillSearch(ctx, g, p)
			if !ok {
				break
			}
			if more.RetrieverEngineType != rr.RetrieverEngineType || more.RetrieverType != p.RetrieverType || more.KnowledgeType != p.KnowledgeType {
				return fmt.Errorf("unexpected refill retrieval pool")
			}
			rr = more
		}
		if want > 0 && p.TopK > want {
			res[i].Results = keepFirstKept(res[i].Results, want, p.RetrieverType, g)
		}
	}
	return ctx.Err()
}

// A failed refill leaves the previously verified pool in place.
func refillSearch(ctx context.Context, g *storeGroup, p types.RetrieveParams) (*types.RetrieveResult, bool) {
	more, err := retrieveObservedImagePool(ctx, g, []types.RetrieveParams{p}, "refill")
	if err == nil && len(more) == 1 && more[0] != nil && more[0].Error != nil {
		err = more[0].Error
	}
	if err == nil && (len(more) != 1 || more[0] == nil) {
		err = fmt.Errorf("expected one result set, got %d", len(more))
	}
	if err != nil {
		logger.WarnWithFields(ctx, logger.Fields{

			"kb_count":   len(g.KBIDs),
			"store_kind": storeKindLabel(g.StoreID),
			"retriever":  p.RetrieverType,
			"top_k":      p.TopK,
		}, fmt.Sprintf("retrieval refill incomplete, keeping the smaller pool: %v", err))
		return nil, false
	}
	return more[0], true
}

// keepFirstKept cuts hits after the n-th one that is not a dropped image row.
func keepFirstKept(
	hits []*types.IndexWithScore, n int, retriever types.RetrieverType, g *storeGroup,
) []*types.IndexWithScore {
	for i, hit := range hits {
		if !droppedImage(hit, retriever, g) {
			if n--; n == 0 {
				return hits[:i+1]
			}
		}
	}
	return hits
}
