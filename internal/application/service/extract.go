package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/models/chat"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// tableDescriptionPromptTemplate is the prompt template for generating table descriptions
	tableDescriptionPromptTemplate = `You are a data analysis expert. Based on the following table structure information and data samples, generate a concise table metadata description (200-300 words).

Table name: %s

%s

%s

Please describe the table from the following dimensions:
1. **Data Subject**: What type of data does this table record? (e.g., user information, sales records, log data, etc.)
2. **Core Fields**: List 3-5 most important fields and their meanings
3. **Data Scale**: Total number of rows and columns
4. **Business Scenarios**: What business analysis or application scenarios might this table be used for?
5. **Key Characteristics**: What notable features does the data have? (e.g., contains geographic locations, has category labels, has hierarchical relationships, etc.)

**Important Notes**:
- Do not output specific data values or sample content
- Use general descriptions so users can quickly determine if this table contains the information they need
- Use concise and professional language for easy retrieval and understanding
- Write the description in the same language as the data content`

	// columnDescriptionsPromptTemplate is the prompt template for generating column descriptions
	columnDescriptionsPromptTemplate = `You are a data analysis expert. Based on the following table structure information and data samples, generate structured description information for each column.

Table name: %s

%s

%s

Please generate a detailed description for each column, including the following information:
1. **Field Meaning**: What information does this column store? (e.g., user ID, order amount, creation time, etc.)
2. **Data Type**: The type and format of the data (e.g., integer, string, datetime, boolean, etc.)
3. **Business Purpose**: The role of this field in business (e.g., for user identification, amount calculation, time sorting, etc.)
4. **Data Characteristics**: Notable features of the data (e.g., unique identifier, nullable, has enum values, has units, etc.)

Please output in the following format (one paragraph per column):

**Column1** (data type)
- Field Meaning: xxx
- Business Purpose: xxx
- Data Characteristics: xxx

**Column2** (data type)
- Field Meaning: xxx
- Business Purpose: xxx
- Data Characteristics: xxx

**Important Notes**:
- Do not output specific data values, only describe the field metadata
- Use clear business terms for easy user understanding and search
- If enum value ranges can be inferred from sample data, provide a summary (e.g., status field contains pending/in-progress/completed states)
- Write descriptions in the same language as the data content`
)

// ChunkExtractService is a service for extracting chunks
type ChunkExtractService struct {
	db                *gorm.DB
	template          *types.PromptTemplateStructured
	modelService      interfaces.ModelService
	knowledgeBaseRepo interfaces.KnowledgeBaseRepository
	knowledgeRepo     interfaces.KnowledgeRepository
	chunkRepo         interfaces.ChunkRepository
	graphEngine       interfaces.RetrieveGraphRepository
	// spanTracker records this graph-extract task's subspan under the
	// parent attempt's postprocess stage so the trace viewer shows real
	// per-chunk graph extraction time rather than the upstream's enqueue.
	spanTracker SpanTracker
}

// NewChunkExtractService creates a new chunk extract service
func NewChunkExtractService(db *gorm.DB,
	config *config.Config,
	modelService interfaces.ModelService,
	knowledgeBaseRepo interfaces.KnowledgeBaseRepository,
	knowledgeRepo interfaces.KnowledgeRepository,
	chunkRepo interfaces.ChunkRepository,
	graphEngine interfaces.RetrieveGraphRepository,
	spanTracker SpanTracker,
) interfaces.TaskHandler {
	return &ChunkExtractService{db: db,
		template:          config.ExtractManager.ExtractGraph,
		modelService:      modelService,
		knowledgeBaseRepo: knowledgeBaseRepo,
		knowledgeRepo:     knowledgeRepo,
		chunkRepo:         chunkRepo,
		graphEngine:       graphEngine,
		spanTracker:       spanTracker,
	}
}

func (s *ChunkExtractService) tracker() SpanTracker {
	if s.spanTracker == nil {
		return noopSpanTracker{}
	}
	return s.spanTracker
}

// Handle handles the chunk extraction task
func (s *ChunkExtractService) Handle(ctx context.Context, t *asynq.Task) (retErr error) {
	var p types.ExtractChunkPayload
	if err := json.Unmarshal(t.Payload(), &p); err != nil {
		logger.Errorf(ctx, "failed to unmarshal task payload: %v", err)
		return err
	}
	if p.PendingOpID != 0 {
		claim := p.DocumentClaim
		finish, err := beginDocumentTask(ctx, s.db, claim, types.TypeChunkExtract, p.KnowledgeID, p.KnowledgeBaseID, p.Attempt, &p)
		if err != nil || finish == nil {
			return err
		}
		p.DocumentClaim = claim
		defer finish(&retErr)
	}
	ctx = logger.WithRequestID(ctx, uuid.New().String())
	ctx = logger.WithField(ctx, "extract", p.ChunkID)

	// Legacy messages resolve the parent locally without acquiring a new counter.
	id := p.KnowledgeID
	var chunk *types.Chunk
	var err error
	if id == "" {
		chunk, err = s.chunkRepo.GetChunkByID(ctx, p.ChunkID)
		if documentMissing(err) {
			return nil
		}
		if err != nil || chunk == nil {
			return err
		}
		id = chunk.KnowledgeID
	}
	doc, err := s.knowledgeRepo.GetKnowledgeByIDOnly(ctx, id)
	if documentMissing(err) {
		return nil
	}
	if err != nil || doc == nil {
		return err
	}
	if p.KnowledgeBaseID != "" && p.KnowledgeBaseID != doc.KnowledgeBaseID {
		return nil
	}
	if ok, e := currentDocument(ctx, s.db, doc, p.Attempt); e != nil || !ok {
		return e
	}
	if s.db == nil && attemptSuperseded(ctx, s.tracker(), id, p.Attempt) {
		return nil
	}
	kb, err := s.knowledgeBaseRepo.GetKnowledgeBaseByID(ctx, doc.KnowledgeBaseID)
	if documentMissing(err) {
		return nil
	}
	if err != nil || kb == nil {
		return err
	}
	// Open a postprocess subspan keyed by chunk ordinal so the trace
	// shows real per-chunk graph extraction time. Skipped silently when
	// upstream didn't pass the parent attempt (legacy in-flight tasks)
	// or when the postprocess stage span isn't found.
	var gSpan *Span
	if p.KnowledgeID != "" && p.Attempt > 0 {
		parent := s.tracker().LookupStage(ctx, p.KnowledgeID, p.Attempt, types.StagePostProcess)
		if parent != nil {
			gSpan = s.tracker().BeginSubSpan(ctx, parent,
				fmt.Sprintf("postprocess.graph.chunk[%d]", p.ChunkIndex),
				types.SpanKindSubSpan,
				types.JSONMap{
					"chunk_id":    p.ChunkID,
					"chunk_index": p.ChunkIndex,
					"model_id":    p.ModelID,
				})
		}
	}
	var handleErr error
	graphOut := types.JSONMap{}
	defer func() {
		// Persisted tasks release their slot in finishDocumentWork. Only legacy tasks need separate finalization.

		if p.PendingOpID == 0 {
			finalizeSubtaskDetached(ctx, s.knowledgeRepo, p.KnowledgeID,
				fmt.Sprintf("graph_chunk[%d]", p.ChunkIndex),
				handleErr, false, isFinalAsynqAttempt(ctx), p.Attempt)
		}
		if gSpan == nil {
			return
		}
		if handleErr != nil {
			s.tracker().FailSpan(ctx, gSpan, "GRAPH_EXTRACT_FAILED", handleErr.Error(), handleErr)
		} else {
			s.tracker().EndSpan(ctx, gSpan, graphOut)
		}
	}()

	if chunk == nil {
		chunk, err = s.chunkRepo.GetChunkByID(ctx, p.ChunkID)
		if documentMissing(err) {
			return nil
		}
		if err != nil {
			handleErr = err
			return err
		}
	}
	if chunk == nil || chunk.KnowledgeID != id || chunk.KnowledgeBaseID != kb.ID {
		return nil
	}
	graphOut["chunk_chars"] = len([]rune(chunk.Content))
	cfg, err := resolveStoredProcessConfig(kb, doc)
	if err != nil {
		handleErr = err
		return err
	}
	extractCfg := cfg.ExtractConfig
	if !extractCfg.Enabled {
		logger.Warnf(ctx, "extract config not enabled")
		graphOut["skipped"] = "extract_disabled"
		return nil
	}

	chatModel, err := s.modelService.GetChatModel(ctx, p.ModelID)
	if err != nil {
		logger.Errorf(ctx, "failed to get chat model: %v", err)
		handleErr = err
		return err
	}

	template := &types.PromptTemplateStructured{
		Description: types.AppendCustomPromptInstructions(
			s.template.Description, extractCfg.CustomInstructions, "graph_extraction"),
		Tags: extractCfg.Tags,
		Examples: []types.GraphData{
			{
				Text:     extractCfg.Text,
				Node:     extractCfg.Nodes,
				Relation: extractCfg.Relations,
			},
		},
	}
	extractor := NewExtractor(chatModel, template)
	graph, err := extractor.Extract(ctx, chunk.Content)
	if errors.Is(err, ErrModelDeclined) {
		// The model answered in prose (e.g. declined a table-of-contents
		// chunk). Replaying the same input cannot help, so finish the task
		// instead of letting asynq retry it (issue #3600).
		logger.Warnf(ctx, "graph extraction skipped for chunk %s: %v", p.ChunkID, err)
		graphOut["skipped"] = "model_declined"
		return nil
	}
	if err != nil {
		handleErr = err
		return err
	}

	valid := func() (bool, error) {
		if ok, e := currentDocument(ctx, s.db, doc, p.Attempt); e != nil || !ok {
			return false, e
		}
		fresh, e := s.chunkRepo.GetChunkByID(ctx, p.ChunkID)
		if documentMissing(e) {
			return false, nil
		}
		if e != nil {
			return false, e
		}
		if fresh == nil || fresh.KnowledgeBaseID != kb.ID || fresh.KnowledgeID != id || fresh.ContentRevision != chunk.ContentRevision || fresh.Content != chunk.Content {
			return false, nil
		}
		base, e := s.knowledgeBaseRepo.GetKnowledgeBaseByID(ctx, kb.ID)
		if documentMissing(e) {
			return false, nil
		}
		if e != nil || base == nil {
			return false, e
		}
		current, e := s.knowledgeRepo.GetKnowledgeByIDOnly(ctx, id)
		if documentMissing(e) {
			return false, nil
		}
		if e != nil || current == nil {
			return false, e
		}
		if current.KnowledgeBaseID != kb.ID || current.FileHash != doc.FileHash || current.FilePath != doc.FilePath || current.Source != doc.Source || current.ParseStatus == types.ParseStatusCancelled || current.ParseStatus == types.ParseStatusDeleting {
			return false, nil
		}
		latest, e := resolveStoredProcessConfig(base, current)
		if e != nil {
			return false, e
		}
		return latest.ExtractConfig.Enabled, nil
	}
	if ok, e := valid(); e != nil || !ok {
		handleErr = e
		return e
	}
	for _, node := range graph.Node {
		node.Chunks = []string{chunk.ID}
	}
	if err = s.graphEngine.AddGraph(ctx,
		types.NameSpace{KnowledgeBase: chunk.KnowledgeBaseID, Knowledge: chunk.KnowledgeID},
		[]*types.GraphData{graph},
	); err != nil {
		logger.Errorf(ctx, "failed to add graph: %v", err)
		handleErr = err
		return err
	}
	if ok, e := valid(); e != nil || !ok {
		if e == nil {
			if cleanup, yes := s.graphEngine.(interface {
				RemoveGraphChunk(context.Context, types.NameSpace, string) error
			}); yes {
				e = cleanup.RemoveGraphChunk(ctx, types.NameSpace{KnowledgeBase: kb.ID, Knowledge: id}, chunk.ID)
			}
		}
		handleErr = e
		return e
	}
	graphOut["nodes_added"] = len(graph.Node)
	graphOut["relations_added"] = len(graph.Relation)
	// Capture a couple of sample nodes/relations so the trace viewer can
	// answer "what did the LLM actually extract?" without round-tripping
	// to the graph store. Cap to two each — anything more bloats span
	// rows and the full graph is queryable elsewhere.
	if len(graph.Node) > 0 {
		samples := graph.Node
		if len(samples) > 2 {
			samples = samples[:2]
		}
		names := make([]string, 0, len(samples))
		for _, n := range samples {
			names = append(names, n.Name)
		}
		graphOut["sample_nodes"] = names
	}
	if len(graph.Relation) > 0 {
		samples := graph.Relation
		if len(samples) > 2 {
			samples = samples[:2]
		}
		out := make([]string, 0, len(samples))
		for _, r := range samples {
			out = append(out, fmt.Sprintf("%s --[%s]--> %s", r.Node1, r.Type, r.Node2))
		}
		graphOut["sample_relations"] = out
	}
	return nil
}

// DataTableSummaryPayload identifies a published spreadsheet revision.
type DataTableSummaryPayload struct {
	types.TracingContext
	types.DocumentClaim
	KnowledgeBaseID string `json:"knowledge_base_id"`
	Attempt         int    `json:"attempt"`

	KnowledgeID    string `json:"knowledge_id"`
	SummaryModel   string `json:"summary_model"`
	EmbeddingModel string `json:"embedding_model"`
}

// DataTableSummaryService is a service for extracting tables
type DataTableSummaryService struct {
	db                   *gorm.DB
	modelService         interfaces.ModelService
	knowledgeBaseService interfaces.KnowledgeBaseService
	knowledgeService     interfaces.KnowledgeService
	resourceCatalog      interfaces.ResourceCatalog

	retrieveEngine  interfaces.RetrieveEngineRegistry
	ownership       retriever.StoreAvailability
	storageResolver interfaces.StorageBackendResolver
	sample          tableSampler
}

// NewDataTableSummaryService creates a new DataTableSummaryService
func NewDataTableSummaryService(
	db *gorm.DB,
	modelService interfaces.ModelService,
	knowledgeBaseService interfaces.KnowledgeBaseService,
	knowledgeService interfaces.KnowledgeService,
	resourceCatalog interfaces.ResourceCatalog,

	retrieveEngine interfaces.RetrieveEngineRegistry,
	ownership retriever.StoreAvailability,
	storageResolver interfaces.StorageBackendResolver,
	cleaner interfaces.ResourceCleaner,
) (interfaces.TaskHandler, error) {
	sample, err := newTableSampler(cleaner)
	if err != nil {
		return nil, err
	}
	return &DataTableSummaryService{
		db:                   db,
		sample:               sample,
		modelService:         modelService,
		knowledgeBaseService: knowledgeBaseService,
		knowledgeService:     knowledgeService,
		resourceCatalog:      resourceCatalog,

		retrieveEngine:  retrieveEngine,
		ownership:       ownership,
		storageResolver: storageResolver,
	}, nil
}

// Handle implements the TaskHandler interface for table extraction
// 整体流程：初始化 -> 准备资源 -> 加载数据 -> 生成摘要 -> 创建索引
func (s *DataTableSummaryService) Handle(ctx context.Context, t *asynq.Task) (retErr error) {
	// 1. 解析任务并初始化上下文
	var payload DataTableSummaryPayload
	if err := json.Unmarshal(t.Payload(), &payload); err != nil {
		logger.Errorf(ctx, "failed to unmarshal table extract task payload: %v", err)
		return err
	}

	var pending *types.TaskPendingOp
	if payload.PendingOpID != 0 {
		row, stop, err := claimDocumentWork(ctx, s.db, payload.DocumentClaim, types.TypeDataTableSummary, payload.KnowledgeID, payload.KnowledgeBaseID, payload.Attempt, nil)
		if err != nil || row == nil {
			return err
		}
		defer stop()
		pending = row
		defer func() {
			if failure := recover(); failure != nil {
				panic(failure)
			}
			if pending != nil {
				retErr = errors.Join(retErr, finishDocumentWork(ctx, s.db, pending, retErr))
			}
		}()
		payload = DataTableSummaryPayload{}
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			return err
		}
	}
	ctx = logger.WithRequestID(ctx, uuid.New().String())
	ctx = logger.WithField(ctx, "knowledge", payload.KnowledgeID)

	logger.Infof(ctx, "Processing table extraction for knowledge: %s", payload.KnowledgeID)

	knowledge, err := s.knowledgeService.GetRepository().GetKnowledgeByID(ctx, payload.KnowledgeID)
	if errors.Is(err, repository.ErrKnowledgeNotFound) {
		logger.Infof(ctx, "Skipping orphaned table summary task: knowledge %s not found",
			payload.KnowledgeID)
		return nil
	}
	if err != nil {
		logger.Errorf(ctx, "failed to get knowledge: %v", err)
		return err
	}

	// 2. 准备所有必需的资源（知识、模型、引擎等）
	if knowledge == nil || knowledge.VersionStage || (payload.KnowledgeBaseID != "" && payload.KnowledgeBaseID != knowledge.KnowledgeBaseID) {
		return nil
	}
	if ok, err := currentDocument(ctx, s.db, knowledge, payload.Attempt); err != nil || !ok {
		return err
	}
	resources, err := s.prepareResources(ctx, payload, knowledge)
	if documentMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}

	ctx, err = access.WithKBTaskWrite(ctx, resources.knowledgeBase)
	if err != nil {
		return err
	}

	// 3. 加载表格数据并生成摘要
	chunks, err := s.processTableData(ctx, resources)
	if err != nil {
		return err
	}

	// The model may have been running while a new parse was started.
	if ok, err := currentDocument(ctx, s.db, knowledge, payload.Attempt); err != nil || !ok {
		return err
	}
	ids := []string{chunks[0].ID, chunks[1].ID}
	stage, err := stageChunkIndexes(s.db.WithContext(ctx), resources.knowledgeBase, knowledge.ID, resources.embeddingModel.GetDimensions(), ids)
	if err != nil {
		return err
	}
	if err = s.indexToVectorDB(ctx, chunks, resources.retrieveEngine, resources.embeddingModel); err == nil {
		err = s.publishTable(ctx, resources, payload.Attempt, pending, stage, chunks)
	}
	if err != nil {
		// If the commit succeeded but its acknowledgement was lost, the
		// maintenance row is already gone and the live indexes stay intact.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if e := s.db.WithContext(cleanup).Exec("UPDATE knowledge_version_maintenance SET next_run_at=? WHERE id=?", time.Now().UTC(), stage).Error; e != nil {
			logger.Warnf(ctx, "schedule table cleanup: %v", e)
		}
		return err
	}
	pending = nil
	return nil
}

// extractionResources 封装提取过程所需的所有资源
type extractionResources struct {
	knowledge      *types.Knowledge
	knowledgeBase  *types.KnowledgeBase
	chatModel      chat.Chat
	embeddingModel embedding.Embedder
	retrieveEngine *retriever.CompositeRetrieveEngine
}

// prepareResources 准备提取所需的所有资源
// 思路：集中加载所有依赖，统一错误处理，避免分散的资源获取逻辑
func (s *DataTableSummaryService) prepareResources(
	ctx context.Context,
	payload DataTableSummaryPayload,
	knowledge *types.Knowledge,
) (*extractionResources, error) {
	// 验证知识文件
	if knowledge == nil || knowledge.ID != payload.KnowledgeID {
		return nil, fmt.Errorf("invalid table summary knowledge scope")
	}
	kb, err := knowledgeWriteKB(ctx, s.knowledgeBaseService, knowledge)
	if err != nil {
		return nil, err
	}

	// 验证文件类型
	fileType := tableFileType(knowledge)
	if !isDataTableFileType(fileType) {
		logger.Warnf(ctx, "knowledge %s is not a CSV or Excel file, skipping table summary", payload.KnowledgeID)
		return nil, fmt.Errorf("unsupported file type: %s", fileType)
	}

	// 获取聊天模型（用于生成摘要）
	chatModel, err := s.modelService.GetChatModel(ctx, payload.SummaryModel)
	if err != nil {
		logger.Errorf(ctx, "failed to get chat model: %v", err)
		return nil, err
	}

	// 获取嵌入模型（用于向量化）
	embeddingModel, err := s.modelService.GetEmbeddingModel(ctx, payload.EmbeddingModel)
	if err != nil {
		logger.Errorf(ctx, "failed to get embedding model: %v", err)
		return nil, err
	}

	var vectorStoreID *string
	if kb != nil {
		vectorStoreID = kb.VectorStoreID
	}

	retrieveEngine, err := retriever.CreateRetrieveEngineForKB(
		ctx, s.retrieveEngine, s.ownership, vectorStoreID)
	if err != nil {
		logger.Errorf(ctx, "failed to get retrieve engine: %v", err)
		return nil, err
	}

	return &extractionResources{
		knowledge:      knowledge,
		knowledgeBase:  kb,
		chatModel:      chatModel,
		embeddingModel: embeddingModel,
		retrieveEngine: retrieveEngine,
	}, nil
}

// resolveFileServiceForKnowledge 使用资源登记或知识库绑定的具体实例。
func (s *DataTableSummaryService) resolveFileServiceForKnowledge(ctx context.Context, resources *extractionResources) (interfaces.FileService, error) {
	if resources == nil || resources.knowledge == nil {
		return nil, fmt.Errorf("表格不可用")
	}

	storage := knowledgeStorage{resolver: s.storageResolver, catalog: s.resourceCatalog}
	return storage.forPath(ctx, resources.knowledgeBase, resources.knowledge.FilePath)
}

const dataTableSummaryTableName = "data_table"

// processTableData 处理表格数据：加载 -> 分析 -> 生成摘要 -> 创建chunks
func (s *DataTableSummaryService) processTableData(ctx context.Context, resources *extractionResources) ([]*types.Chunk, error) {
	fileSvc, err := s.resolveFileServiceForKnowledge(ctx, resources)
	if err != nil {
		return nil, err
	}
	rc, err := fileSvc.GetFile(ctx, resources.knowledge.FilePath)
	if err != nil {
		return nil, fmt.Errorf("open table file: %w", err)
	}
	defer rc.Close()

	const maxTableBytes = 64 << 20
	rawBytes, err := io.ReadAll(io.LimitReader(rc, maxTableBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read table file: %w", err)
	}

	if len(rawBytes) > maxTableBytes {
		return nil, fmt.Errorf("table file exceeds 64 MiB")
	}
	sample, err := s.sample(ctx, tableFileType(resources.knowledge), rawBytes)
	if err != nil {
		return nil, fmt.Errorf("parse table sample: %w", err)
	}
	schemaDesc, sampleDesc := sample.describe()

	customInstructions := ""
	if resources.knowledgeBase != nil {
		var processOverrides *types.KnowledgeProcessOverrides
		if resources.knowledge != nil {
			processOverrides, _ = resources.knowledge.ProcessOverrides()
		}
		customInstructions = ResolveProcessConfig(resources.knowledgeBase, processOverrides).ChunkingConfig.TableMetadataInstructions
	}
	tableDescription, err := s.generateTableDescription(ctx, resources.chatModel, dataTableSummaryTableName,
		schemaDesc, sampleDesc, customInstructions)
	if err != nil {
		logger.Errorf(ctx, "failed to generate table description: %v", err)
		return nil, err
	}
	logger.Debugf(ctx, "table describe of knowledge %s: %s", resources.knowledge.ID, tableDescription)

	columnDescription, err := s.generateColumnDescriptions(ctx, resources.chatModel, dataTableSummaryTableName,
		schemaDesc, sampleDesc, customInstructions)
	if err != nil {
		logger.Errorf(ctx, "failed to generate column descriptions: %v", err)
		return nil, err
	}
	logger.Debugf(ctx, "column describe of knowledge %s: %s", resources.knowledge.ID, columnDescription)

	chunks := s.buildChunks(resources, tableDescription, columnDescription)
	return chunks, nil
}

// buildChunks 构建chunk对象
// tableDescription和columnDescriptions分别生成一个chunk
func (s *DataTableSummaryService) buildChunks(resources *extractionResources, tableDescription string, columnDescription string) []*types.Chunk {
	chunks := make([]*types.Chunk, 0, 2)

	// 表格摘要chunk
	summaryChunk := &types.Chunk{
		ID: uuid.New().String(),

		KnowledgeID:     resources.knowledge.ID,
		KnowledgeBaseID: resources.knowledge.KnowledgeBaseID,
		Content:         tableDescription,
		ChunkIndex:      0,
		IsEnabled:       true,
		ChunkType:       types.ChunkTypeTableSummary,
		Status:          int(types.ChunkStatusStored),
	}
	chunks = append(chunks, summaryChunk)

	// 列描述chunk（所有列的描述合并为一个chunk）
	columnChunk := &types.Chunk{
		ID: uuid.New().String(),

		KnowledgeID:     resources.knowledge.ID,
		KnowledgeBaseID: resources.knowledge.KnowledgeBaseID,
		Content:         columnDescription,
		ChunkIndex:      1,
		IsEnabled:       true,
		ChunkType:       types.ChunkTypeTableColumn,
		ParentChunkID:   summaryChunk.ID,
		Status:          int(types.ChunkStatusStored),
	}
	chunks = append(chunks, columnChunk)

	summaryChunk.NextChunkID = columnChunk.ID
	columnChunk.PreChunkID = summaryChunk.ID

	return chunks
}

// indexToVectorDB 将chunks索引到向量数据库
// 思路：批量构建索引信息，统一索引，更新状态
func (s *DataTableSummaryService) indexToVectorDB(
	ctx context.Context,
	chunks []*types.Chunk,
	engine *retriever.CompositeRetrieveEngine,
	embedder embedding.Embedder,
) error {
	// 构建索引信息列表
	indexInfoList := make([]*types.IndexInfo, 0, len(chunks))
	for _, chunk := range chunks {
		indexInfoList = append(indexInfoList, &types.IndexInfo{
			Content:         chunk.Content,
			SourceID:        chunk.ID,
			SourceType:      types.ChunkSourceType,
			ChunkID:         chunk.ID,
			KnowledgeID:     chunk.KnowledgeID,
			KnowledgeBaseID: chunk.KnowledgeBaseID,
			IsEnabled:       true,
		})
	}

	return engine.BatchIndex(ctx, embedder, indexInfoList)
}

// Publish the pair and settle the lease together. A crash before commit leaves
// only staged index entries, never a half-published table or a duplicate pair.
func (s *DataTableSummaryService) publishTable(ctx context.Context, r *extractionResources, attempt int, row *types.TaskPendingOp, stage string, chunks []*types.Chunk) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var kb types.KnowledgeBase
		if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", r.knowledgeBase.ID).Take(&kb).Error; err != nil {
			return err
		}
		if !sameBinding(kb.VectorStoreID, r.knowledgeBase.VectorStoreID) || kb.EmbeddingModelID != r.knowledgeBase.EmbeddingModelID {
			return asynq.SkipRetry
		}
		var doc types.Knowledge
		if err := currentAttemptQuery(tx, r.knowledge.ID, kb.ID, attempt).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&doc).Error; err != nil {
			if documentMissing(err) {
				return asynq.SkipRetry
			}
			return err
		}
		if ok, err := currentDocument(ctx, tx, r.knowledge, attempt); err != nil {
			return err
		} else if !ok || doc.VersionStage {
			return asynq.SkipRetry
		}
		if row != nil {
			if doc.ParseStatus != types.ParseStatusFinalizing || doc.PendingSubtasksCount < 1 {
				return asynq.SkipRetry
			}
			if err := repository.CheckClaimUpdate(repository.ClaimedPendingOp(tx, row).Updates(map[string]any{"op": "done", "claimed_at": nil})); err != nil {
				return err
			}
		}
		if err := requireChanged(tx.Exec("DELETE FROM knowledge_version_maintenance WHERE id=? AND knowledge_id=? AND knowledge_base_id=?", stage, doc.ID, kb.ID)); err != nil {
			return err
		}
		for _, c := range chunks {
			if c.KnowledgeID != doc.ID || c.KnowledgeBaseID != kb.ID {
				return asynq.SkipRetry
			}
			c.Status = int(types.ChunkStatusIndexed)
		}
		if err := repository.NewChunkRepository(tx).CreateChunks(ctx, chunks); err != nil {
			return err
		}
		if row != nil {
			_, _, err := repository.NewKnowledgeRepository(tx).FinalizeSubtask(ctx, doc.ID, attempt)
			return err
		}
		return nil
	})
}

// generateTableDescription generates a summary description for the entire table
func (s *DataTableSummaryService) generateTableDescription(ctx context.Context, chatModel chat.Chat,
	tableName, schemaDesc, sampleDesc, customInstructions string,
) (string, error) {
	prompt := fmt.Sprintf(tableDescriptionPromptTemplate, tableName, schemaDesc, sampleDesc)
	prompt = types.AppendCustomPromptInstructions(prompt, customInstructions, "table_metadata")
	// logger.Debugf(ctx, "generateTableDescription prompt: %s", prompt)

	thinking := false
	response, err := chatModel.Chat(ctx, []chat.Message{
		{Role: "user", Content: prompt},
	}, &chat.ChatOptions{
		Temperature: 0.3,
		MaxTokens:   512,
		Thinking:    &thinking,
	})
	if err != nil {
		return "", fmt.Errorf("failed to generate table description: %w", err)
	}
	if _, err := validateSummaryOutput(response); err != nil {
		return "", fmt.Errorf("failed to generate table description: %w", err)
	}

	return fmt.Sprintf("# Table Summary\n\nTable name: %s\n\n%s", tableName, response.Content), nil
}

// generateColumnDescriptions generates descriptions for each column in batch
func (s *DataTableSummaryService) generateColumnDescriptions(ctx context.Context, chatModel chat.Chat,
	tableName, schemaDesc, sampleDesc, customInstructions string,
) (string, error) {
	// Build batch prompt for all columns
	prompt := fmt.Sprintf(columnDescriptionsPromptTemplate, tableName, schemaDesc, sampleDesc)
	prompt = types.AppendCustomPromptInstructions(prompt, customInstructions, "table_metadata")
	// logger.Debugf(ctx, "generateColumnDescriptions prompt: %s", prompt)

	// Call LLM once for all columns
	thinking := false
	response, err := chatModel.Chat(ctx, []chat.Message{
		{Role: "user", Content: prompt},
	}, &chat.ChatOptions{
		Temperature: 0.3,
		MaxTokens:   2048,
		Thinking:    &thinking,
	})
	if err != nil {
		return "", fmt.Errorf("failed to generate column descriptions: %w", err)
	}
	if _, err := validateSummaryOutput(response); err != nil {
		return "", fmt.Errorf("failed to generate column descriptions: %w", err)
	}

	return fmt.Sprintf("# Table Column Information\n\nTable name: %s\n\n%s", tableName, response.Content), nil
}
