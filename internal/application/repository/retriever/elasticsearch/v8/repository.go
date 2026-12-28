package v8

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/elastic/go-elasticsearch/v8"
	"github.com/elastic/go-elasticsearch/v8/typedapi/core/bulk"
	"github.com/elastic/go-elasticsearch/v8/typedapi/core/search"
	"github.com/elastic/go-elasticsearch/v8/typedapi/types"
	"github.com/elastic/go-elasticsearch/v8/typedapi/types/enums/scriptlanguage"
	"github.com/google/uuid"
	elasticsearchRetriever "github.com/somnifex/wekbgo/internal/application/repository/retriever/elasticsearch"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/logger"
	typesLocal "github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

// elasticsearchRepository implements the RetrieveEngineRepository interface for Elasticsearch v8
type elasticsearchRepository struct {
	dimension        atomic.Int64
	client           *elasticsearch.TypedClient // Elasticsearch client instance
	index            string                     // Name of the Elasticsearch index to use
	useKeywordSuffix bool                       // Whether to append .keyword suffix to ID field names in queries
	numberOfShards   int                        // Shard count for index creation (0 = ES default)
	numberOfReplicas int                        // Replica count for index creation (-1 = unset, use ES default)
}

// NewElasticsearchEngineRepository creates and initializes a new Elasticsearch v8 repository.
// indexCfg is optional — pass nil to use env var / default values (env path).
func NewElasticsearchEngineRepository(ctx context.Context, client *elasticsearch.TypedClient,
	config *config.Config,
	indexCfg *typesLocal.IndexConfig,
) (interfaces.RetrieveEngineRepository, error) {
	log := logger.GetLogger(context.Background())
	log.Info("[Elasticsearch] Initializing Elasticsearch v8 retriever engine repository")

	indexName := typesLocal.ResolveIndexName(indexCfg, "ELASTICSEARCH_INDEX", "xwrag_default")

	// Create repository instance and ensure index exists
	res := &elasticsearchRepository{
		client:           client,
		index:            indexName,
		numberOfShards:   indexCfg.GetNumberOfShards(0),
		numberOfReplicas: indexCfg.GetNumberOfReplicas(-1),
	}
	if err := res.createIndexIfNotExists(ctx); err != nil {
		return nil, err
	}
	if err := res.detectFieldTypes(ctx); err != nil {
		return nil, err
	}
	return res, nil
}

// idField returns the query field name for an ID field, appending ".keyword"
// suffix when the index uses text-type mappings with keyword sub-fields.
func (e *elasticsearchRepository) idField(name string) string {
	if e.useKeywordSuffix {
		return name + ".keyword"
	}
	return name
}

func (e *elasticsearchRepository) detectFieldTypes(ctx context.Context) error {
	response, err := e.client.Indices.GetMapping().Index(e.index).Do(ctx)
	if err != nil {
		return err
	}
	if len(response) != 1 {
		return fmt.Errorf("Elasticsearch index %s requires one mapping", e.index)
	}
	for _, mapping := range response {
		raw, err := json.Marshal(mapping.Mappings.Properties)
		if err != nil {
			return err
		}
		return e.checkMapping(raw)
	}
	return fmt.Errorf("missing Elasticsearch mapping")
}

func (e *elasticsearchRepository) checkMapping(raw []byte) error {
	var props map[string]struct {
		Type   string `json:"type"`
		Dims   int    `json:"dims"`
		Index  *bool  `json:"index"`
		Fields map[string]struct {
			Type string `json:"type"`
		} `json:"fields"`
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		return err
	}
	embedding := props["embedding"]
	if embedding.Type != "dense_vector" || embedding.Index != nil && !*embedding.Index {
		return fmt.Errorf("Elasticsearch field embedding requires indexed dense_vector for kNN")
	}
	if props["is_enabled"].Type != "boolean" || props["content"].Type != "text" {
		return fmt.Errorf("incompatible Elasticsearch content or is_enabled mapping")
	}
	suffix := props["chunk_id"].Type == "text"
	for _, key := range []string{"chunk_id", "knowledge_id", "knowledge_base_id", "source_id", "tag_id"} {
		p := props[key]
		if p.Index != nil && !*p.Index || (!suffix && p.Type != "keyword") || (suffix && (p.Type != "text" || p.Fields["keyword"].Type != "keyword")) {
			return fmt.Errorf("incompatible Elasticsearch filter mapping: %s", key)
		}
	}
	e.useKeywordSuffix = suffix
	e.dimension.Store(int64(embedding.Dims))
	return nil
}

func (e *elasticsearchRepository) checkDimension(dim int) error {
	if dim <= 0 {
		return fmt.Errorf("empty Elasticsearch vector")
	}
	if expected := e.dimension.Load(); expected > 0 && expected != int64(dim) {
		return fmt.Errorf("Elasticsearch dimension mismatch: expected %d, got %d", expected, dim)
	}
	return nil
}

// EngineType returns the type of retriever engine (Elasticsearch)
func (e *elasticsearchRepository) EngineType() typesLocal.RetrieverEngineType {
	return typesLocal.ElasticsearchRetrieverEngineType
}

// Support returns the retrieval types supported by this repository (Keywords and Vector)
func (e *elasticsearchRepository) Support() []typesLocal.RetrieverType {
	return []typesLocal.RetrieverType{typesLocal.KeywordsRetrieverType, typesLocal.VectorRetrieverType}
}

// calculateStorageSize estimates the storage size in bytes for a single index document
func (e *elasticsearchRepository) calculateStorageSize(embedding *elasticsearchRetriever.VectorEmbedding) int64 {
	// 1. Content text size
	contentSizeBytes := int64(len(embedding.Content))

	// 2. Vector embedding size
	var vectorSizeBytes int64 = 0
	if embedding.Embedding != nil {
		// 4 bytes per dimension (full precision float)
		vectorSizeBytes = int64(len(embedding.Embedding) * 4)
	}

	// 3. Metadata size (IDs, timestamps, and other fixed overhead)
	metadataSizeBytes := int64(250) // Approximately 250 bytes of metadata

	// 4. Index overhead (Elasticsearch index expansion factor ~1.5)
	indexOverheadBytes := (contentSizeBytes + vectorSizeBytes) * 5 / 10

	// Total size in bytes
	totalSizeBytes := contentSizeBytes + vectorSizeBytes + metadataSizeBytes + indexOverheadBytes
	return totalSizeBytes
}

// EstimateStorageSize calculates the estimated storage size for a list of indices
// Returns the total size in bytes
func (e *elasticsearchRepository) EstimateStorageSize(ctx context.Context,
	indexInfoList []*typesLocal.IndexInfo, params map[string]any,
) int64 {
	var totalStorageSize int64 = 0
	for _, embedding := range indexInfoList {
		embeddingDB := elasticsearchRetriever.ToDBVectorEmbedding(embedding, params)
		totalStorageSize += e.calculateStorageSize(embeddingDB)
	}
	logger.GetLogger(ctx).Infof(
		"[Elasticsearch] Storage size for %d indices: %d bytes", len(indexInfoList), totalStorageSize,
	)
	return totalStorageSize
}

// Save stores a single index document in Elasticsearch
// Returns an error if the operation fails
func (e *elasticsearchRepository) Save(ctx context.Context,
	embedding *typesLocal.IndexInfo,
	additionalParams map[string]any,
) error {
	log := logger.GetLogger(ctx)
	log.Debugf("[Elasticsearch] Saving index for chunk ID: %s", embedding.ChunkID)

	// Convert to database format
	embeddingDB := elasticsearchRetriever.ToDBVectorEmbedding(embedding, additionalParams)
	if len(embeddingDB.Embedding) == 0 {
		err := fmt.Errorf("empty embedding vector for chunk ID: %s", embedding.ChunkID)
		log.Errorf("[Elasticsearch] %v", err)
		return err
	}

	if err := e.checkDimension(len(embeddingDB.Embedding)); err != nil {
		return err
	}
	// Index the document
	resp, err := e.client.Index(e.index).Request(embeddingDB).Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Failed to save index: %v", err)
		return err
	}

	e.dimension.CompareAndSwap(0, int64(len(embeddingDB.Embedding)))
	log.Infof("[Elasticsearch] Successfully saved index for chunk ID: %s, document ID: %s", embedding.ChunkID, resp.Id_)
	return nil
}

// BatchSave stores multiple index documents in Elasticsearch using bulk API
// Returns an error if the operation fails
func (e *elasticsearchRepository) BatchSave(ctx context.Context,
	embeddingList []*typesLocal.IndexInfo, additionalParams map[string]any,
) error {
	log := logger.GetLogger(ctx)
	if len(embeddingList) == 0 {
		log.Warn("[Elasticsearch] Empty list provided to BatchSave, skipping")
		return nil
	}

	log.Infof("[Elasticsearch] Batch saving %d indices", len(embeddingList))
	indexRequest := e.client.Bulk().Index(e.index)
	dim := 0

	// Add each document to the bulk request
	for _, embedding := range embeddingList {
		embeddingDB := elasticsearchRetriever.ToDBVectorEmbedding(embedding, additionalParams)
		if err := e.checkDimension(len(embeddingDB.Embedding)); err != nil {
			return err
		}
		if dim != 0 && dim != len(embeddingDB.Embedding) {
			return fmt.Errorf("mixed dimensions in Elasticsearch batch")
		}
		dim = len(embeddingDB.Embedding)
		err := indexRequest.CreateOp(types.CreateOperation{Index_: &e.index}, embeddingDB)
		if err != nil {
			log.Errorf("[Elasticsearch] Failed to create bulk operation: %v", err)
			return fmt.Errorf("failed to create op: %w", err)
		}
		log.Debugf("[Elasticsearch] Added chunk ID %s to bulk request", embedding.ChunkID)
	}

	// Execute the bulk request. Elasticsearch answers an accepted _bulk call
	// with HTTP 200 even when it rejects individual documents, so the
	// per-item errors in the response body are the only failure signal.
	resp, err := indexRequest.Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Failed to execute bulk operation: %v", err)
		return fmt.Errorf("failed to do bulk: %w", err)
	}
	if err := inspectBulkResponse(ctx, resp); err != nil {
		return err
	}

	e.dimension.CompareAndSwap(0, int64(dim))
	log.Infof("[Elasticsearch] Successfully batch saved %d indices", len(embeddingList))
	return nil
}

// bulkErrorSummaryLimit caps how many per-item failures are described in the
// returned error; the reported count always covers every failed item.
const bulkErrorSummaryLimit = 5

// inspectBulkResponse converts per-item _bulk failures into an error. A bulk
// request that the server accepted answers HTTP 200, so a document rejected
// for a mapping mismatch, a read-only index or an item-level rejection is
// visible only in the response body.
//
// The error names the document _id and the bounded error.type of up to
// bulkErrorSummaryLimit failed items. error.reason is deliberately excluded
// because it can embed document content.
func inspectBulkResponse(ctx context.Context, resp *bulk.Response) error {
	if resp == nil || !resp.Errors {
		return nil
	}

	log := logger.GetLogger(ctx)
	msgs := make([]string, 0, bulkErrorSummaryLimit)
	failed := 0
	for _, item := range resp.Items {
		for op, detail := range item {
			if detail.Error == nil {
				continue
			}
			failed++
			id := ""
			if detail.Id_ != nil {
				id = *detail.Id_
			}
			log.Debugf("[Elasticsearch] Bulk item failed: op=%s id=%s type=%s",
				op, id, detail.Error.Type)
			if len(msgs) < bulkErrorSummaryLimit {
				msgs = append(msgs, fmt.Sprintf("[%s %s] %s", op, id, detail.Error.Type))
			}
		}
	}
	if failed == 0 {
		return fmt.Errorf("elasticsearch: bulk reported errors without per-item failure detail")
	}
	return fmt.Errorf("elasticsearch: bulk partial failure (%d/%d documents failed, first %d: %s)",
		failed, len(resp.Items), len(msgs), strings.Join(msgs, "; "))
}

func (e *elasticsearchRepository) DeleteByChunkIDList(ctx context.Context, ids []string, dimension int, knowledgeType string) error {
	return e.deleteByFieldList(ctx, "chunk_id", ids)
}

func (e *elasticsearchRepository) DeleteBySourceIDList(ctx context.Context, ids []string, dimension int, knowledgeType string) error {
	return e.deleteByFieldList(ctx, "source_id", ids)
}

func (e *elasticsearchRepository) DeleteByKnowledgeIDList(ctx context.Context, ids []string, dimension int, knowledgeType string) error {
	return e.deleteByFieldList(ctx, "knowledge_id", ids)
}

func (e *elasticsearchRepository) deleteByFieldList(ctx context.Context, field string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	result, err := e.client.DeleteByQuery(e.index).Query(&types.Query{
		Terms: &types.TermsQuery{TermsQuery: map[string]types.TermsQueryField{e.idField(field): ids}},
	}).Refresh(true).Do(ctx)
	if err != nil {
		return fmt.Errorf("failed to delete by query: %w", err)
	}
	if result == nil || result.Total == nil || result.Deleted == nil {
		return fmt.Errorf("elasticsearch: delete response missing counts")
	}
	timedOut := result.TimedOut != nil && *result.TimedOut
	var conflicts int64
	if result.VersionConflicts != nil {
		conflicts = *result.VersionConflicts
	}
	if *result.Total < 0 || *result.Total != *result.Deleted || timedOut || conflicts != 0 || len(result.Failures) > 0 {
		return fmt.Errorf("elasticsearch: incomplete delete by %s (deleted=%d total=%d timeout=%t conflicts=%d failures=%d)",
			field, *result.Deleted, *result.Total, timedOut, conflicts, len(result.Failures))
	}
	return nil
}

// getBaseConds creates the base query conditions for retrieval operations
// Returns a slice of Query objects with must and must_not conditions
// KnowledgeBaseIDs and KnowledgeIDs use AND logic (search specific documents within knowledge bases)
func (e *elasticsearchRepository) getBaseConds(params typesLocal.RetrieveParams) []types.Query {
	must := []types.Query{}

	// KnowledgeBaseIDs and KnowledgeIDs use AND logic
	// - If only KnowledgeBaseIDs: search entire knowledge bases
	// - If only KnowledgeIDs: search specific documents
	// - If both: search specific documents within the knowledge bases (AND)
	if len(params.KnowledgeBaseIDs) > 0 {
		must = append(must, types.Query{Terms: &types.TermsQuery{
			TermsQuery: map[string]types.TermsQueryField{
				e.idField("knowledge_base_id"): params.KnowledgeBaseIDs,
			},
		}})
	}
	if len(params.KnowledgeIDs) > 0 {
		must = append(must, types.Query{Terms: &types.TermsQuery{
			TermsQuery: map[string]types.TermsQueryField{
				e.idField("knowledge_id"): params.KnowledgeIDs,
			},
		}})
	}
	// Filter by tag IDs if specified
	if len(params.TagIDs) > 0 {
		must = append(must, types.Query{Terms: &types.TermsQuery{
			TermsQuery: map[string]types.TermsQueryField{
				e.idField("tag_id"): params.TagIDs,
			},
		}})
	}

	mustNot := make([]types.Query, 0)
	// Exclude disabled chunks (is_enabled = false)
	// Note: Historical data without is_enabled field will be included (not matching must_not)
	mustNot = append(mustNot, types.Query{Term: map[string]types.TermQuery{
		"is_enabled": {Value: false},
	}})
	if len(params.ExcludeKnowledgeIDs) > 0 {
		mustNot = append(mustNot, types.Query{Terms: &types.TermsQuery{
			TermsQuery: map[string]types.TermsQueryField{e.idField("knowledge_id"): params.ExcludeKnowledgeIDs},
		}})
	}
	if len(params.ExcludeChunkIDs) > 0 {
		mustNot = append(mustNot, types.Query{Terms: &types.TermsQuery{
			TermsQuery: map[string]types.TermsQueryField{e.idField("chunk_id"): params.ExcludeChunkIDs},
		}})
	}
	return []types.Query{{Bool: &types.BoolQuery{Must: must, MustNot: mustNot}}}
}

// createIndexIfNotExists checks if the specified index exists and creates it if not
// Returns an error if the operation fails
func (e *elasticsearchRepository) createIndexIfNotExists(ctx context.Context) error {
	log := logger.GetLogger(ctx)
	log.Debugf("[Elasticsearch] Checking if index exists: %s", e.index)

	// Check if index exists
	exists, err := e.client.Indices.Exists(e.index).Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Failed to check if index exists: %v", err)
		return err
	}

	if exists {
		log.Debugf("[Elasticsearch] Index already exists: %s", e.index)
		return nil
	}

	// Create index if it doesn't exist, with optional shards/replicas settings
	log.Infof("[Elasticsearch] Creating index: %s", e.index)
	indexed := true
	vector := types.NewDenseVectorProperty()
	vector.Index = &indexed
	props := map[string]types.Property{"embedding": vector, "content": types.NewTextProperty(), "is_enabled": types.NewBooleanProperty(), "is_recommended": types.NewBooleanProperty(), "source_type": types.NewIntegerNumberProperty()}
	for _, key := range []string{"chunk_id", "knowledge_id", "knowledge_base_id", "source_id", "tag_id"} {
		props[key] = types.NewKeywordProperty()
	}
	createReq := e.client.Indices.Create(e.index).Mappings(&types.TypeMapping{Properties: props})
	if e.numberOfShards > 0 || e.numberOfReplicas >= 0 {
		settings := &types.IndexSettings{}
		if e.numberOfShards > 0 {
			shards := fmt.Sprintf("%d", e.numberOfShards)
			settings.NumberOfShards = &shards
		}
		if e.numberOfReplicas >= 0 {
			replicas := fmt.Sprintf("%d", e.numberOfReplicas)
			settings.NumberOfReplicas = &replicas
		}
		createReq = createReq.Settings(settings)
	}
	_, err = createReq.Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Failed to create index: %v", err)
		return err
	}

	log.Infof("[Elasticsearch] Index created successfully: %s", e.index)
	return nil
}

// Retrieve dispatches the retrieval operation to the appropriate method based on retriever type
// Returns a slice of RetrieveResult and an error if the operation fails
func (e *elasticsearchRepository) Retrieve(ctx context.Context,
	params typesLocal.RetrieveParams,
) ([]*typesLocal.RetrieveResult, error) {
	log := logger.GetLogger(ctx)
	log.Debugf("[Elasticsearch] Processing retrieval request of type: %s", params.RetrieverType)

	// Route to appropriate retrieval method
	switch params.RetrieverType {
	case typesLocal.VectorRetrieverType:
		return e.VectorRetrieve(ctx, params)
	case typesLocal.KeywordsRetrieverType:
		return e.KeywordsRetrieve(ctx, params)
	}

	err := fmt.Errorf("invalid retriever type: %v", params.RetrieverType)
	log.Errorf("[Elasticsearch] %v", err)
	return nil, err
}

// vectorScoreScriptSource scores every document by its cosine similarity to the
// query vector, floored at 0. Lucene rejects negative final script_score values
// ("script_score script returned an invalid score ... Must be a non-negative
// score!"), so an unclamped negative cosine — which occurs whenever any stored
// vector points away from the query — fails the entire search request with a
// 400 (all shards failed) instead of merely ranking that document last. The
// floor keeps the score in the [0, 1] range the shared retriever score
// normalizer documents for this engine; documents clamped to 0 fall below any
// positive min_score threshold.
var vectorScoreScriptSource = "Math.max(cosineSimilarity(params.query_vector, 'embedding'), 0.0)"

// buildVectorScriptScoreQuery wraps the cosine-similarity scoring script in a
// script_score query over the request's base filter conditions.
func (e *elasticsearchRepository) buildVectorScriptScoreQuery(
	params typesLocal.RetrieveParams,
) (*types.ScriptScoreQuery, error) {
	queryVectorJSON, err := json.Marshal(params.Embedding)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal query embedding: %w", err)
	}
	minScore := float32(params.Threshold)
	return &types.ScriptScoreQuery{
		Query: types.Query{Bool: &types.BoolQuery{Filter: e.getBaseConds(params)}},
		Script: types.Script{
			Source: &vectorScoreScriptSource,
			Params: map[string]json.RawMessage{
				"query_vector": json.RawMessage(queryVectorJSON),
			},
		},
		MinScore: &minScore,
	}, nil
}

// VectorRetrieve performs vector similarity search using cosine similarity
// Returns a slice of RetrieveResult containing matching documents
func (e *elasticsearchRepository) VectorRetrieve(ctx context.Context,
	params typesLocal.RetrieveParams,
) ([]*typesLocal.RetrieveResult, error) {
	log := logger.GetLogger(ctx)
	log.Infof("[Elasticsearch] Vector retrieval: dim=%d, topK=%d, threshold=%.4f",
		len(params.Embedding), params.TopK, params.Threshold)

	scriptScore, err := e.buildVectorScriptScoreQuery(params)
	if err != nil {
		log.Errorf("[Elasticsearch] Failed to marshal query vector: %v", err)
		return nil, err
	}
	// Exclude embedding field from source to reduce response size
	sourceFilter := &types.SourceFilter{
		Excludes: []string{"embedding"},
	}

	log.Debugf("[Elasticsearch] Executing vector search in index: %s", e.index)
	// Execute search with minimum score threshold
	response, err := e.client.Search().Index(e.index).Request(&search.Request{
		Query:   &types.Query{ScriptScore: scriptScore},
		Size:    &params.TopK,
		Source_: sourceFilter,
	}).Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Vector search failed: %v", err)
		return nil, err
	}

	// Process search results
	var results []*typesLocal.IndexWithScore
	for _, hit := range response.Hits.Hits {
		var embedding *elasticsearchRetriever.VectorEmbeddingWithScore
		if err := json.Unmarshal(hit.Source_, &embedding); err != nil {
			log.Errorf("[Elasticsearch] Failed to unmarshal search result: %v", err)
			return nil, err
		}
		embedding.Score = float64(*hit.Score_)
		results = append(results,
			elasticsearchRetriever.FromDBVectorEmbeddingWithScore(*hit.Id_, embedding, typesLocal.MatchTypeEmbedding))
	}

	if len(results) == 0 {
		log.Warnf("[Elasticsearch] No vector matches found that meet threshold %.4f", params.Threshold)
	} else {
		log.Infof("[Elasticsearch] Vector retrieval found %d results", len(results))
		log.Debugf("[Elasticsearch] Top result score: %.4f", results[0].Score)
	}

	return []*typesLocal.RetrieveResult{
		{
			Results:             results,
			RetrieverEngineType: typesLocal.ElasticsearchRetrieverEngineType,
			RetrieverType:       typesLocal.VectorRetrieverType,
			Error:               nil,
		},
	}, nil
}

// KeywordsRetrieve performs keyword-based search in document content
// Returns a slice of RetrieveResult containing matching documents
func (e *elasticsearchRepository) KeywordsRetrieve(ctx context.Context,
	params typesLocal.RetrieveParams,
) ([]*typesLocal.RetrieveResult, error) {
	log := logger.GetLogger(ctx)
	log.Infof("[Elasticsearch] Performing keywords retrieval with query: %s, topK: %d", params.Query, params.TopK)

	filter := e.getBaseConds(params)
	// Build must conditions for content matching
	must := []types.Query{
		{Match: map[string]types.MatchQuery{"content": {Query: params.Query}}},
	}
	// Exclude embedding field from source to reduce response size
	sourceFilter := &types.SourceFilter{
		Excludes: []string{"embedding"},
	}

	log.Debugf("[Elasticsearch] Executing keyword search in index: %s", e.index)
	response, err := e.client.Search().Index(e.index).Request(&search.Request{
		Query:   &types.Query{Bool: &types.BoolQuery{Filter: filter, Must: must}},
		Size:    &params.TopK,
		Source_: sourceFilter,
	}).Do(ctx)
	if err != nil {
		log.Errorf("[Elasticsearch] Keywords search failed: %v", err)
		return nil, err
	}

	// Process search results
	var results []*typesLocal.IndexWithScore
	for _, hit := range response.Hits.Hits {
		var embedding *elasticsearchRetriever.VectorEmbeddingWithScore
		if err := json.Unmarshal(hit.Source_, &embedding); err != nil {
			log.Errorf("[Elasticsearch] Failed to unmarshal search result: %v", err)
			return nil, err
		}
		embedding.Score = float64(*hit.Score_)
		results = append(results,
			elasticsearchRetriever.FromDBVectorEmbeddingWithScore(*hit.Id_, embedding, typesLocal.MatchTypeKeywords),
		)
	}

	if len(results) == 0 {
		log.Warnf("[Elasticsearch] No keyword matches found for query: %s", params.Query)
	} else {
		log.Infof("[Elasticsearch] Keywords retrieval found %d results", len(results))
		log.Debugf("[Elasticsearch] Top result score: %.4f", results[0].Score)
	}

	return []*typesLocal.RetrieveResult{
		{
			Results:             results,
			RetrieverEngineType: typesLocal.ElasticsearchRetrieverEngineType,
			RetrieverType:       typesLocal.KeywordsRetrieverType,
			Error:               nil,
		},
	}, nil
}

// copySourceDoc decodes a source row for CopyIndices. IsEnabled shadows the
// embedded field so a row written before is_enabled existed, which retrieval
// treats as enabled, can be told apart from an explicit false.
type copySourceDoc struct {
	elasticsearchRetriever.VectorEmbedding
	IsEnabled *bool `json:"is_enabled"`
}

// CopyIndices 复制索引数据
func (e *elasticsearchRepository) CopyIndices(ctx context.Context,
	sourceKnowledgeBaseID string,
	sourceToTargetKBIDMap map[string]string,
	sourceToTargetChunkIDMap map[string]string,
	targetKnowledgeBaseID string,
	dimension int,
	knowledgeType string,
) error {
	log := logger.GetLogger(ctx)
	log.Infof(
		"[Elasticsearch] Copying indices from source knowledge base %s to target knowledge base %s, count: %d",
		sourceKnowledgeBaseID, targetKnowledgeBaseID, len(sourceToTargetChunkIDMap),
	)

	if len(sourceToTargetChunkIDMap) == 0 {
		log.Warn("[Elasticsearch] Empty mapping, skipping copy")
		return nil
	}

	// Scan every row of the source knowledge base. getBaseConds is not used
	// here because it drops disabled rows, which must be copied as disabled.
	filter := []types.Query{{Terms: &types.TermsQuery{
		TermsQuery: map[string]types.TermsQueryField{
			e.idField("knowledge_base_id"): []string{sourceKnowledgeBaseID},
		},
	}}}

	// Set batch processing parameters
	batchSize := 500
	from := 0
	totalCopied := 0

	for {
		// Execute pagination query
		searchResponse, err := e.client.Search().Index(e.index).
			Query(&types.Query{Bool: &types.BoolQuery{Filter: filter}}).
			From(from).
			Size(batchSize).
			Do(ctx)
		if err != nil {
			log.Errorf("[Elasticsearch] Failed to query source index data: %v", err)
			return err
		}

		hitsCount := len(searchResponse.Hits.Hits)
		if hitsCount == 0 {
			break
		}

		log.Infof("[Elasticsearch] Found %d source index data, batch start position: %d", hitsCount, from)

		// Prepare index list for BatchSave
		var indexInfoList []*typesLocal.IndexInfo

		// Collect all embedding vector data for additionalParams
		embeddingMap := make(map[string][]float32)

		for _, hit := range searchResponse.Hits.Hits {
			// Parse source document
			var sourceDoc copySourceDoc
			if err := json.Unmarshal(hit.Source_, &sourceDoc); err != nil {
				log.Errorf("[Elasticsearch] Failed to parse source index data: %v", err)
				continue
			}

			// Get mapped target chunk ID and knowledge ID
			targetChunkID, ok := sourceToTargetChunkIDMap[sourceDoc.ChunkID]
			if !ok {
				log.Warnf("[Elasticsearch] Source chunk %s not found in target mapping, skipping", sourceDoc.ChunkID)
				continue
			}

			targetKnowledgeID, ok := sourceToTargetKBIDMap[sourceDoc.KnowledgeID]
			if !ok {
				log.Warnf(
					"[Elasticsearch] Source knowledge %s not found in target mapping, skipping",
					sourceDoc.KnowledgeID,
				)
				continue
			}

			// Handle SourceID transformation for generated questions
			// Generated questions have SourceID format: {chunkID}-{questionID}
			// Regular chunks have SourceID == ChunkID
			var targetSourceID string
			if sourceDoc.SourceID == sourceDoc.ChunkID {
				// Regular chunk, use targetChunkID as SourceID
				targetSourceID = targetChunkID
			} else if strings.HasPrefix(sourceDoc.SourceID, sourceDoc.ChunkID+"-") {
				// This is a generated question, preserve the questionID part
				questionID := strings.TrimPrefix(sourceDoc.SourceID, sourceDoc.ChunkID+"-")
				targetSourceID = fmt.Sprintf("%s-%s", targetChunkID, questionID)
			} else {
				// For other complex scenarios, generate new unique SourceID
				targetSourceID = uuid.New().String()
			}

			// BatchSave looks embeddings up by SourceID, so key by the target
			// SourceID; rows of one chunk would collide on the chunk ID.
			if len(sourceDoc.Embedding) > 0 {
				embeddingMap[targetSourceID] = sourceDoc.Embedding
			}

			// Create new index information
			indexInfo := &typesLocal.IndexInfo{
				Content:         sourceDoc.Content,
				SourceID:        targetSourceID,
				SourceType:      typesLocal.SourceType(sourceDoc.SourceType),
				ChunkID:         targetChunkID,
				KnowledgeID:     targetKnowledgeID,
				KnowledgeBaseID: targetKnowledgeBaseID,
				IsEnabled:       sourceDoc.IsEnabled == nil || *sourceDoc.IsEnabled,
			}

			indexInfoList = append(indexInfoList, indexInfo)
			totalCopied++
		}

		// Use BatchSave function to save index
		if len(indexInfoList) > 0 {
			// Add embedding vector to additional parameters
			additionalParams := map[string]any{
				"embedding": embeddingMap,
			}

			if err := e.BatchSave(ctx, indexInfoList, additionalParams); err != nil {
				log.Errorf("[Elasticsearch] Failed to batch save index: %v", err)
				return err
			}

			log.Infof("[Elasticsearch] Successfully copied batch data, batch size: %d, total copied: %d",
				len(indexInfoList), totalCopied)
		}

		// Move to next batch
		from += hitsCount

		// If the number of returned records is less than the request size, it means the last page has been reached
		if hitsCount < batchSize {
			break
		}
	}

	log.Infof("[Elasticsearch] Index copy completed, total copied: %d", totalCopied)
	return nil
}

// BatchUpdateChunkEnabledStatus updates the enabled status of chunks in batch
func (e *elasticsearchRepository) BatchUpdateChunkEnabledStatus(
	ctx context.Context,
	chunkStatusMap map[string]bool,
) error {
	log := logger.GetLogger(ctx)
	if len(chunkStatusMap) == 0 {
		log.Warnf("[Elasticsearch] Chunk status map is empty, skipping update")
		return nil
	}

	log.Infof("[Elasticsearch] Batch updating chunk enabled status, count: %d", len(chunkStatusMap))

	// Group chunks by enabled status for batch updates
	enabledChunkIDs := make([]string, 0)
	disabledChunkIDs := make([]string, 0)

	for chunkID, enabled := range chunkStatusMap {
		if enabled {
			enabledChunkIDs = append(enabledChunkIDs, chunkID)
		} else {
			disabledChunkIDs = append(disabledChunkIDs, chunkID)
		}
	}

	// Batch update enabled chunks using update_by_query
	if len(enabledChunkIDs) > 0 {
		query := types.NewQuery()
		query.Bool = &types.BoolQuery{
			Must: []types.Query{
				{Terms: &types.TermsQuery{
					TermsQuery: map[string]types.TermsQueryField{
						e.idField("chunk_id"): enabledChunkIDs,
					},
				}},
			},
		}
		source := "ctx._source.is_enabled = true"
		lang := scriptlanguage.Painless
		script := types.Script{
			Source: &source,
			Lang:   &lang,
		}
		_, err := e.client.UpdateByQuery(e.index).Query(query).Script(&script).Do(ctx)
		if err != nil {
			log.Errorf("[Elasticsearch] Failed to update enabled chunks: %v", err)
			return err
		}
		log.Infof("[Elasticsearch] Updated %d chunks to enabled", len(enabledChunkIDs))
	}

	// Batch update disabled chunks using update_by_query
	if len(disabledChunkIDs) > 0 {
		query := types.NewQuery()
		query.Bool = &types.BoolQuery{
			Must: []types.Query{
				{Terms: &types.TermsQuery{
					TermsQuery: map[string]types.TermsQueryField{
						e.idField("chunk_id"): disabledChunkIDs,
					},
				}},
			},
		}
		source := "ctx._source.is_enabled = false"
		lang := scriptlanguage.Painless
		script := types.Script{
			Source: &source,
			Lang:   &lang,
		}
		_, err := e.client.UpdateByQuery(e.index).Query(query).Script(&script).Do(ctx)
		if err != nil {
			log.Errorf("[Elasticsearch] Failed to update disabled chunks: %v", err)
			return err
		}
		log.Infof("[Elasticsearch] Updated %d chunks to disabled", len(disabledChunkIDs))
	}

	log.Infof("[Elasticsearch] Successfully batch updated chunk enabled status")
	return nil
}

// BatchUpdateChunkTagID updates the tag ID of chunks in batch
func (e *elasticsearchRepository) BatchUpdateChunkTagID(
	ctx context.Context,
	chunkTagMap map[string]string,
) error {
	log := logger.GetLogger(ctx)
	if len(chunkTagMap) == 0 {
		log.Warnf("[Elasticsearch] Chunk tag map is empty, skipping update")
		return nil
	}

	log.Infof("[Elasticsearch] Batch updating chunk tag ID, count: %d", len(chunkTagMap))

	// Group chunks by tag ID for batch updates
	tagGroups := make(map[string][]string)
	for chunkID, tagID := range chunkTagMap {
		tagGroups[tagID] = append(tagGroups[tagID], chunkID)
	}

	// Batch update chunks for each tag ID using update_by_query
	for tagID, chunkIDs := range tagGroups {
		query := types.NewQuery()
		query.Bool = &types.BoolQuery{
			Must: []types.Query{
				{Terms: &types.TermsQuery{
					TermsQuery: map[string]types.TermsQueryField{
						e.idField("chunk_id"): chunkIDs,
					},
				}},
			},
		}
		source := "ctx._source.tag_id = params.tag_id"
		lang := scriptlanguage.Painless
		script := types.Script{
			Source: &source,
			Lang:   &lang,
			Params: map[string]json.RawMessage{
				"tag_id": json.RawMessage(`"` + tagID + `"`),
			},
		}
		_, err := e.client.UpdateByQuery(e.index).Query(query).Script(&script).Do(ctx)
		if err != nil {
			log.Errorf("[Elasticsearch] Failed to update chunks with tag_id %s: %v", tagID, err)
			return err
		}
		log.Infof("[Elasticsearch] Updated %d chunks to tag_id=%s", len(chunkIDs), tagID)
	}

	log.Infof("[Elasticsearch] Successfully batch updated chunk tag ID")
	return nil
}
