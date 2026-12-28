package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/hibiken/asynq"
	"github.com/somnifex/wekbgo/internal/application/access"
	"github.com/somnifex/wekbgo/internal/application/repository"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/datasource"
	apperrors "github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	secutils "github.com/somnifex/wekbgo/internal/utils"
	"gorm.io/gorm"
)

const kbTaskCleanupTimeout = 5 * time.Second

// kbWikiCleanupTimeout bounds the wiki cleanup step (pages, folders,
// revisions, issues) in the ProcessKBDelete defer. It is deliberately much
// longer than kbTaskCleanupTimeout: the wiki DELETE statements themselves are
// fast once unblocked (idx_wiki_pages_kb_id covers them), but the KB's wiki
// workers may still be holding row locks at delete time. With a 5s budget the
// statements were killed while waiting on those locks and all asynq retries
// landed in the same lock window, leaving thousands of wiki rows orphaned
// after MaxRetry was exhausted (see issue #4288).
const kbWikiCleanupTimeout = 2 * time.Minute

// kbDeleteTaskMaxRetry is the asynq retry budget for the KB delete task,
// mirrored here so the defer can detect the final attempt and escalate
// logging when the task is about to land in the dead letter queue.
const kbDeleteTaskMaxRetry = 3

// knowledgeBaseService implements the knowledge base service interface
type knowledgeBaseService struct {
	db        *gorm.DB
	settings  interfaces.SystemSettingRepository
	repo      interfaces.KnowledgeBaseRepository
	kgRepo    interfaces.KnowledgeRepository
	chunkRepo interfaces.ChunkRepository

	modelService   interfaces.ModelService
	retrieveEngine interfaces.RetrieveEngineRegistry
	ownership      retriever.StoreAvailability

	storageResolver interfaces.StorageBackendResolver
	graphEngine     interfaces.RetrieveGraphRepository
	asynqClient     interfaces.TaskEnqueuer
	taskInspector   interfaces.TaskInspector
	taskPendingRepo interfaces.TaskPendingOpsRepository
	dsRepo          interfaces.DataSourceRepository
	syncLogRepo     interfaces.SyncLogRepository
	dsScheduler     *datasource.Scheduler
	audit           interfaces.AuditLogService
	resourceCatalog interfaces.ResourceCatalog
	wikiRepo        interfaces.WikiPageRepository
}

// NewKnowledgeBaseService creates a new knowledge base service
func NewKnowledgeBaseService(db *gorm.DB, settings interfaces.SystemSettingRepository,
	repo interfaces.KnowledgeBaseRepository,
	kgRepo interfaces.KnowledgeRepository,
	chunkRepo interfaces.ChunkRepository,

	modelService interfaces.ModelService,
	retrieveEngine interfaces.RetrieveEngineRegistry,
	ownership retriever.StoreAvailability,

	storageResolver interfaces.StorageBackendResolver,
	graphEngine interfaces.RetrieveGraphRepository,
	asynqClient interfaces.TaskEnqueuer,
	taskInspector interfaces.TaskInspector,
	taskPendingRepo interfaces.TaskPendingOpsRepository,
	dsRepo interfaces.DataSourceRepository,
	syncLogRepo interfaces.SyncLogRepository,
	dsScheduler *datasource.Scheduler,
	audit interfaces.AuditLogService,
	resourceCatalog interfaces.ResourceCatalog,
	wikiRepo interfaces.WikiPageRepository,
) interfaces.KnowledgeBaseService {
	return &knowledgeBaseService{
		db:        db,
		settings:  settings,
		repo:      repo,
		kgRepo:    kgRepo,
		chunkRepo: chunkRepo,

		modelService:   modelService,
		retrieveEngine: retrieveEngine,
		ownership:      ownership,

		storageResolver: storageResolver,
		graphEngine:     graphEngine,
		asynqClient:     asynqClient,
		taskInspector:   taskInspector,
		taskPendingRepo: taskPendingRepo,
		dsRepo:          dsRepo,
		syncLogRepo:     syncLogRepo,
		dsScheduler:     dsScheduler,
		audit:           audit,
		resourceCatalog: resourceCatalog,
		wikiRepo:        wikiRepo,
	}
}

// GetRepository gets the knowledge base repository
// Parameters:
//   - ctx: Context with authentication and request information
//
// Returns:
//   - interfaces.KnowledgeBaseRepository: Knowledge base repository
func (s *knowledgeBaseService) GetRepository() interfaces.KnowledgeBaseRepository {
	return s.repo
}

func (s *knowledgeBaseService) CreateKnowledgeBase(ctx context.Context,
	kb *types.KnowledgeBase,
) (*types.KnowledgeBase, error) {
	// Generate UUID and set creation timestamps
	if err := validateKnowledgeNames(kb.Name); err != nil {
		return nil, err
	}
	if kb.ID == "" {
		kb.ID = uuid.New().String()
	}
	kb.CreatedAt = time.Now()

	kb.UpdatedAt = time.Now()
	kb.CreatorID = ""
	if uid, ok := types.UserIDFromContext(ctx); ok && !types.IsSyntheticUserID(uid) {
		kb.CreatorID = uid
	}
	useDefaultIndexing := kb.IndexingStrategy.IsZero()
	kb.EnsureDefaults()
	if err := validateUpdateThreshold(kb.Type, kb.UpdateThreshold); err != nil {
		return nil, err
	}
	bindings := KBModelBindings{Vision: &kb.VLMConfig, Speech: &kb.ASRConfig}
	// 允许先创建空库，稍后再绑定问答与向量模型。
	if kb.SummaryModelID != "" {
		bindings.Summary = &kb.SummaryModelID
	}
	if kb.EmbeddingModelID != "" {
		bindings.Embedding = &kb.EmbeddingModelID
	}
	if err := bindings.Validate(ctx, s.modelService); err != nil {
		return nil, err
	}
	if err := s.applyAndValidateStorageBackend(ctx, kb); err != nil {
		return nil, err
	}

	// Fold empty-string vector_store_id into nil so this path and the
	// retrieve-engine factory's pre-condition share a single representation.
	wasEmpty := kb.VectorStoreID != nil && *kb.VectorStoreID == ""
	kb.Normalize()
	if wasEmpty {
		logger.Debugf(ctx,
			"[kb.create] empty vector_store_id normalized to nil",
		)
	}

	if kb.HasVectorStore() {
		if err := s.validateVectorStoreBinding(ctx, *kb.VectorStoreID); err != nil {
			return nil, err
		}
	}

	if err := s.validateIndexCapabilities(kb, useDefaultIndexing); err != nil {
		return nil, err
	}
	// The image settings have to survive the same check the settings panel
	// makes: a pipeline whose every action switch is off would process images
	// by ignoring them.
	if err := s.validateImagePipelineConfig(ctx, kb); err != nil {
		return nil, err
	}
	if err := ValidateChunkSize(kb.ChunkingConfig.ChunkSize); err != nil {
		return nil, err
	}
	if err := docparser.ValidateParserEngineRules(kb.ChunkingConfig.ParserEngineRules); err != nil {
		return nil, apperrors.NewBadRequestError(err.Error())
	}

	if kb.QuestionGenerationConfig != nil {
		id, err := ValidateQuestionGenerationModel(ctx, s.modelService, kb.QuestionGenerationConfig.ModelID)
		if err != nil {
			return nil, err
		}
		kb.QuestionGenerationConfig.ModelID = id
	}

	logger.Infof(ctx, "Creating knowledge base, ID: %s, name: %s", kb.ID, kb.Name)

	if err := s.repo.CreateKnowledgeBase(ctx, kb); err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": kb.ID,
		})
		return nil, err
	}
	recordKBActivity(ctx, s.audit, kb.ID, types.AuditActionKBCreated,
		"knowledge_base", kb.ID, types.AuditOutcomeSuccess, map[string]any{
			"name": kb.Name, "type": kb.Type,
		})

	logger.Infof(ctx, "Knowledge base created successfully, ID: %s, name: %s", kb.ID, kb.Name)
	return kb, nil
}

func (s *knowledgeBaseService) applyAndValidateStorageBackend(ctx context.Context, kb *types.KnowledgeBase) error {
	if s.storageResolver == nil || kb == nil {
		return apperrors.NewBadRequestError("缺少知识库存储实例解析器")
	}
	id := ""
	if kb.StorageBackendID != nil {
		id = strings.TrimSpace(*kb.StorageBackendID)
	}
	backend, err := s.storageResolver.ResolveBackend(ctx, id, "")
	if err != nil {
		return apperrors.NewBadRequestError("storage backend is unavailable").WithDetails(err.Error())
	}
	if backend == nil || backend.ID == "" || (id != "" && backend.ID != id) {
		return apperrors.NewBadRequestError("知识库存储实例不可用")
	}
	kb.StorageBackendID = &backend.ID
	kb.SetStorageProvider(backend.Provider)
	return nil
}

func (s *knowledgeBaseService) validateIndexCapabilities(kb *types.KnowledgeBase, defaults bool) error {
	if s.retrieveEngine == nil || !kb.IndexingStrategy.NeedsEmbedding() {
		return nil
	}
	var caps types.RetrievalCapabilities
	if kb.HasVectorStore() {
		svc, err := s.retrieveEngine.GetByStoreID(*kb.VectorStoreID)
		if err != nil || svc == nil {
			return apperrors.NewVectorStoreBindingInvalidError("retrieval instance unavailable")
		}
		caps.Add(svc.Support())
	} else {
		for _, svc := range s.retrieveEngine.GetAllRetrieveEngineServices() {
			caps.Add(svc.Support())
		}
	}
	if defaults && (caps.Vector || caps.Keyword) {
		kb.IndexingStrategy.VectorEnabled = caps.Vector
		kb.IndexingStrategy.KeywordEnabled = caps.Keyword
	}
	if kb.IsVectorEnabled() && !caps.Vector {
		return apperrors.NewVectorStoreBindingInvalidError("retrieval instance does not support vector search")
	}
	if kb.IsKeywordEnabled() && !caps.Keyword {
		return apperrors.NewVectorStoreBindingInvalidError("retrieval instance does not support keyword search")
	}
	return nil
}

func (s *knowledgeBaseService) validateVectorStoreBinding(
	ctx context.Context, storeID string,
) error {
	sanitized := secutils.SanitizeForLog(storeID)

	if _, err := uuid.Parse(storeID); err != nil {
		logger.WarnWithFields(ctx, logger.Fields{

			"store_id": sanitized,
			"reason":   "malformed vector_store_id",
		}, "[kb.create] vector store id is not a valid UUID")
		return apperrors.NewVectorStoreBindingInvalidError("vector store not found")
	}

	switch err := retriever.VerifyBinding(
		ctx, s.retrieveEngine, s.ownership, storeID,
	); {
	case err == nil:
		return nil
	case errors.Is(err, retriever.ErrVectorStoreForbidden):
		logger.WarnWithFields(ctx, logger.Fields{

			"store_id": sanitized,
			"reason":   "unknown store",
		}, "[kb.create] vector store unavailable")
		return apperrors.NewVectorStoreBindingInvalidError("vector store not found")
	case errors.Is(err, retriever.ErrVectorStoreNotFound),
		errors.Is(err, retriever.ErrVectorStoreUnavailable):
		logger.WarnWithFields(ctx, logger.Fields{

			"store_id": sanitized,
			"reason":   "store recorded in DB but no engine could be resolved",
		}, "[kb.create] vector store currently unavailable")
		return apperrors.NewVectorStoreUnavailableError(
			"vector store is currently unavailable; check its connection configuration")
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		// The caller went away or ran out of time while the binding was being
		// verified, which can now include rebuilding the store's engine. That
		// is not a server fault, so it must not be logged and answered as one.
		return err
	default:
		logger.ErrorWithFields(ctx, err, map[string]interface{}{

			"store_id": sanitized,
			"reason":   "binding verification failed",
		})
		return apperrors.NewInternalServerError("failed to verify vector store binding")
	}
}

// GetKnowledgeBaseByID retrieves a knowledge base by its ID
func (s *knowledgeBaseService) GetKnowledgeBaseByID(ctx context.Context, id string) (*types.KnowledgeBase, error) {
	if id == "" {
		logger.Error(ctx, "Knowledge base ID is empty")
		return nil, errors.New("knowledge base ID cannot be empty")
	}

	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return nil, err
	}

	kb.EnsureDefaults()
	return kb, nil
}

func (s *knowledgeBaseService) GetKnowledgeBaseByIDOnly(ctx context.Context, id string) (*types.KnowledgeBase, error) {
	if id == "" {
		logger.Error(ctx, "Knowledge base ID is empty")
		return nil, errors.New("knowledge base ID cannot be empty")
	}

	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return nil, err
	}

	kb.EnsureDefaults()
	return kb, nil
}

func (s *knowledgeBaseService) GetKnowledgeBasesByIDsOnly(ctx context.Context, ids []string) ([]*types.KnowledgeBase, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	kbs, err := s.repo.GetKnowledgeBaseByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, kb := range kbs {
		if kb != nil {
			kb.EnsureDefaults()
		}
	}
	return kbs, nil
}

func (s *knowledgeBaseService) ListKnowledgeBases(ctx context.Context) ([]*types.KnowledgeBase, error) {

	kbs, err := s.repo.ListKnowledgeBases(ctx)
	if err != nil {

		logger.ErrorWithFields(ctx, err, map[string]interface{}{})
		return nil, err
	}

	if err := access.PrimePolicies(ctx, kbs); err != nil {
		return nil, err
	}
	visible := make([]*types.KnowledgeBase, 0, len(kbs))
	for _, kb := range kbs {
		ok, e := access.CheckPolicy(ctx, kb.ID, "")
		if e != nil {
			return nil, e
		}
		if ok {
			visible = append(visible, kb)
		}
	}
	kbs = visible
	// Query knowledge count and chunk count for each knowledge base
	for _, kb := range kbs {
		kb.EnsureDefaults()

		// Get knowledge count
		switch kb.Type {
		case types.KnowledgeBaseTypeDocument:
			knowledgeCount, err := s.kgRepo.CountKnowledgeByKnowledgeBaseID(ctx, kb.ID)
			if err != nil {
				logger.Warnf(ctx, "Failed to get knowledge count for knowledge base %s: %v", kb.ID, err)
			} else {
				kb.KnowledgeCount = knowledgeCount
			}
		case types.KnowledgeBaseTypeFAQ:
			// Get chunk count
			chunkCount, err := s.chunkRepo.CountChunksByKnowledgeBaseID(ctx, kb.ID)
			if err != nil {
				logger.Warnf(ctx, "Failed to get chunk count for knowledge base %s: %v", kb.ID, err)
			} else {
				kb.ChunkCount = chunkCount
			}
		}

		// Check if there is a processing import task
		processingCount, err := s.kgRepo.CountKnowledgeByStatus(
			ctx,

			kb.ID,
			[]string{"pending", "processing"},
		)
		if err != nil {
			logger.Warnf(ctx, "Failed to check processing status for knowledge base %s: %v", kb.ID, err)
		} else {
			kb.IsProcessing = processingCount > 0
			kb.ProcessingCount = processingCount
		}
	}

	// Apply the current user's pins when ordering the knowledge base list.
	if userID, ok := types.UserIDFromContext(ctx); ok && userID != "" {
		s.applyUserKBPins(ctx, userID, kbs)
	}
	return kbs, nil
}

func (s *knowledgeBaseService) FillKnowledgeBaseCounts(ctx context.Context, kb *types.KnowledgeBase) error {
	if kb == nil {
		return nil
	}

	kb.EnsureDefaults()
	switch kb.Type {
	case types.KnowledgeBaseTypeDocument:
		if cnt, err := s.kgRepo.CountKnowledgeByKnowledgeBaseID(ctx, kb.ID); err == nil {
			kb.KnowledgeCount = cnt
		}
	case types.KnowledgeBaseTypeFAQ:
		if cnt, err := s.chunkRepo.CountChunksByKnowledgeBaseID(ctx, kb.ID); err == nil {
			kb.ChunkCount = cnt
		}
	}
	if processingCount, err := s.kgRepo.CountKnowledgeByStatus(ctx, kb.ID, []string{"pending", "processing"}); err == nil {
		kb.IsProcessing = processingCount > 0
		kb.ProcessingCount = processingCount
	}
	return nil
}

// UpdateKnowledgeBase updates a knowledge base's mutable properties.
//
// IMPORTANT — vector_store_id immutability contract:
// The vector_store_id binding is deliberately not accepted by this method.
// Two layers enforce immutability:
//
//  1. ORM layer: the GORM tag `<-:create` on KnowledgeBase.VectorStoreID
//     makes every UPDATE path (Save / Updates / Select-Updates) a no-op for
//     that column. Verified by repository/knowledgebase_sqlite_test.go.
//  2. Service layer: this method intentionally omits VectorStoreID from its
//     parameter list, and the matching handler DTO UpdateKnowledgeBaseRequest
//     omits the field as well. A reflection-based regression test
//     (handler/knowledgebase_request_test.go) fails if either DTO field
//     is added back, alerting future maintainers.
//
// Any future cross-store rebind workflow must use raw SQL through a
// dedicated repository method — the only sanctioned write path post-creation.
func (s *knowledgeBaseService) UpdateKnowledgeBase(ctx context.Context,
	id string,
	name string,
	description string,
	config *types.KnowledgeBaseConfig,
	vlmConfig *types.VLMConfig,
) (*types.KnowledgeBase, error) {
	if id == "" {
		logger.Error(ctx, "Knowledge base ID is empty")
		return nil, errors.New("knowledge base ID cannot be empty")
	}

	logger.Infof(ctx, "Updating knowledge base, ID: %s, name: %s", id, name)

	// Get existing knowledge base
	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return nil, err
	}

	if kb.Name != name {
		if err := validateKnowledgeNames(name); err != nil {
			return nil, err
		}
	}
	bindings := KBModelBindings{Vision: vlmConfig}
	if config != nil {
		bindings.Summary = config.SummaryModelID
		bindings.Embedding = config.EmbeddingModelID
		bindings.Speech = config.ASRConfig
	}
	if err := bindings.Validate(ctx, s.modelService); err != nil {
		return nil, err
	}

	changedFields := make([]string, 0, 3)
	profileWasEnabled := kb.ProfileConfig.IsEnabled()
	if kb.Name != name {
		changedFields = append(changedFields, "name")
	}
	if kb.Description != description {
		changedFields = append(changedFields, "description")
	}
	if config != nil {
		changedFields = append(changedFields, "config")
	}

	// Update the knowledge base properties
	kb.Name = name
	kb.Description = description
	if config != nil {
		if config.ChunkingConfig != nil {
			if kb.ChunkingConfig.ChunkSize != config.ChunkingConfig.ChunkSize {
				if err := ValidateChunkSize(config.ChunkingConfig.ChunkSize); err != nil {
					return nil, err
				}
			}
			kb.ChunkingConfig = *config.ChunkingConfig
			if err := docparser.ValidateParserEngineRules(kb.ChunkingConfig.ParserEngineRules); err != nil {
				return nil, apperrors.NewBadRequestError(err.Error())
			}
		}
		// Replaced only when the request carried one, so a caller that does not
		// know about the image settings cannot wipe them.
		if config.ImageProcessingConfig != nil {
			kb.ImageProcessingConfig = *config.ImageProcessingConfig
			// Same rule as on create: the update lands only if the pipeline the
			// request names can actually run what it declares.
			if err := s.validateImagePipelineConfig(ctx, kb); err != nil {
				return nil, err
			}
		}
		if config.FAQConfig != nil {
			kb.FAQConfig = config.FAQConfig
		}
		if config.WikiConfig != nil {
			kb.WikiConfig = config.WikiConfig
		}
		if config.UpdateThresholdSet {
			if err := validateUpdateThreshold(kb.Type, config.UpdateThreshold); err != nil {
				return nil, err
			}
			kb.UpdateThresholdDirty = true
			kb.UpdateThreshold = config.UpdateThreshold
		}
		if config.AutoTagConfig != nil {
			config.AutoTagConfig.Normalize()
			kb.AutoTagConfig = config.AutoTagConfig
		}
		if config.ProfileConfig != nil {
			profileWasEnabled = kb.ProfileConfig.IsEnabled()
			kb.ProfileConfig = config.ProfileConfig
		}
		if config.ExtractConfig != nil {
			kb.ExtractConfig = config.ExtractConfig
			changedFields = append(changedFields, "extract_config")
		}
		// Update indexing strategy — syncs to ExtractConfig for backward compat
		if config.IndexingStrategy != nil {
			if !config.IndexingStrategy.HasAnyIndexing() {
				return nil, apperrors.NewBadRequestError("at least one indexing strategy must be enabled")
			}
			kb.IndexingStrategy = *config.IndexingStrategy
			// Ensure WikiConfig exists when wiki indexing is enabled so that
			// wiki-specific tunables (synthesis model, granularity, …) have a home.
			if kb.WikiConfig == nil && config.IndexingStrategy.WikiEnabled {
				kb.WikiConfig = &types.WikiConfig{}
			}
			// Sync GraphEnabled → ExtractConfig
			if kb.ExtractConfig != nil {
				extract := *kb.ExtractConfig
				extract.Enabled = config.IndexingStrategy.GraphEnabled
				kb.ExtractConfig = &extract
			} else if config.IndexingStrategy.GraphEnabled {
				kb.ExtractConfig = &types.ExtractConfig{Enabled: true}
			}
		}
		if config.EmbeddingModelID != nil {
			next := *config.EmbeddingModelID
			if next != kb.EmbeddingModelID {
				if err := s.rejectEmbeddingModelChange(ctx, kb); err != nil {
					return nil, err
				}
				changedFields = append(changedFields, "embedding_model_id")
				kb.EmbeddingModelID = next
			}
		}
		if config.SummaryModelID != nil {
			next := *config.SummaryModelID
			if kb.SummaryModelID != next {
				changedFields = append(changedFields, "summary_model_id")
			}
			kb.SummaryModelID = next
		}
		if config.StorageBackendID != nil {
			changed, err := s.updateStorageBackend(ctx, kb, *config.StorageBackendID)
			if err != nil {
				return nil, err
			}
			if changed {
				changedFields = append(changedFields, "storage_backend_id")
			}
		}
		if config.ASRConfig != nil {
			kb.ASRConfig = *config.ASRConfig
			changedFields = append(changedFields, "asr_config")
		}
		if config.QuestionGenerationConfig != nil {
			next := *config.QuestionGenerationConfig
			next.ModelID, err = ValidateQuestionGenerationModel(ctx, s.modelService, next.ModelID)
			if err != nil {
				return nil, err
			}
			kb.QuestionGenerationConfig = &next
			changedFields = append(changedFields, "question_generation_config")
		}
	}
	// Apply multimodal (vision) config only when the caller provided it,
	// mirroring the nil-means-no-change semantics used above.
	if vlmConfig != nil {
		next := *vlmConfig
		if kb.VLMConfig != next {
			changedFields = append(changedFields, "vlm_config")
		}
		kb.VLMConfig = next
	}
	kb.UpdatedAt = time.Now()
	kb.EnsureDefaults()

	logger.Info(ctx, "Saving knowledge base update")
	if err := s.repo.UpdateKnowledgeBase(ctx, kb); err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return nil, err
	}
	recordKBActivity(ctx, s.audit, kb.ID, types.AuditActionKBUpdated,
		"knowledge_base", kb.ID, types.AuditOutcomeSuccess, map[string]any{
			"name": kb.Name, "changed_fields": changedFields,
		})
	// Turning automatic description generation on should produce a
	// description now, not after the next upload.
	if !profileWasEnabled && kb.ProfileConfig.IsEnabled() {
		_ = requestKnowledgeBaseProfileRefresh(ctx, s.asynqClient, kb, false)
	}

	logger.Infof(ctx, "Knowledge base updated successfully, ID: %s, name: %s", kb.ID, kb.Name)
	return kb, nil
}

func (s *knowledgeBaseService) updateStorageBackend(
	ctx context.Context, kb *types.KnowledgeBase, id string,
) (bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, apperrors.NewBadRequestError("storage_backend_id cannot be empty")
	}
	if kb.StorageBackendID != nil && strings.TrimSpace(*kb.StorageBackendID) == id {
		return false, nil
	}
	total, err := s.kgRepo.CountKnowledgeByKnowledgeBaseID(ctx, kb.ID)
	if err != nil {
		return false, fmt.Errorf("check files before changing storage backend: %w", err)
	}
	if total > 0 {
		return false, apperrors.NewBadRequestError(
			"Storage backend cannot be changed while the knowledge base contains files; migrate storage first")
	}
	next := *kb
	next.StorageBackendID = &id
	if err := s.applyAndValidateStorageBackend(ctx, &next); err != nil {
		return false, err
	}
	kb.StorageBackendID = next.StorageBackendID
	kb.StorageProviderConfig = next.StorageProviderConfig
	return true, nil
}

func (s *knowledgeBaseService) rejectEmbeddingModelChange(
	ctx context.Context, kb *types.KnowledgeBase,
) error {
	if kb.EmbeddingModelID == "" {
		return nil
	}
	_, total, err := s.kgRepo.ListPagedKnowledgeByKnowledgeBaseID(ctx, kb.ID,
		&types.Pagination{Page: 1, PageSize: 1}, types.KnowledgeListFilter{})
	if err != nil {
		return err
	}
	if total > 0 {
		return apperrors.NewBadRequestError("知识库中已有文件，无法修改Embedding模型")
	}
	return nil
}

func (s *knowledgeBaseService) TogglePinKnowledgeBase(
	ctx context.Context, id string,
) (*types.KnowledgeBase, error) {
	if id == "" {
		return nil, errors.New("knowledge base ID cannot be empty")
	}

	userID, ok := types.UserIDFromContext(ctx)
	if !ok || userID == "" {
		return nil, errors.New("pin requires an authenticated user")
	}

	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return nil, err
	}

	// Read current pin state to decide direction. ListUserKBPinIDs is
	// already optimised for the "many KBs at once" path; for a single-id
	// check the round-trip is acceptable and avoids leaking a second
	// repository method just for this.
	if err := requireKBRead(ctx, kb); err != nil {
		return nil, err
	}
	pins, err := s.repo.ListUserKBPinIDs(ctx, userID)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,

			"user_id": userID,
		})
		return nil, err
	}
	_, currentlyPinned := pins[id]

	pinnedAt, err := s.repo.SetUserKBPin(ctx, userID, id, !currentlyPinned)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,

			"user_id":       userID,
			"target_pinned": !currentlyPinned,
		})
		return nil, err
	}

	kb.EnsureDefaults()
	kb.IsPinned = !currentlyPinned
	kb.PinnedAt = pinnedAt
	logger.Infof(ctx, "Knowledge base pin toggled, ID: %s, user: %s, is_pinned: %v",
		id, userID, kb.IsPinned)
	return kb, nil
}

// applyUserKBPins stamps IsPinned / PinnedAt onto each KB in the slice
// from the caller's perspective and sorts the slice so pinned rows
// float to the top (newest pin first, ties broken by created_at desc).
// Safe to call with an empty userID (no-op stamp; default sort by
// created_at preserved).
func (s *knowledgeBaseService) applyUserKBPins(
	ctx context.Context, userID string, kbs []*types.KnowledgeBase,
) {
	if len(kbs) == 0 || userID == "" {
		return
	}
	pins, err := s.repo.ListUserKBPinIDs(ctx, userID)
	if err != nil {
		// Pin enrichment is best-effort: a transient DB blip here
		// should not break listing KBs. Log and bail without altering
		// the slice — caller still gets a valid list, just unsorted by
		// pin.
		logger.Warnf(ctx, "applyUserKBPins: failed to load pins user=%s: %v",
			userID, err)
		return
	}
	if len(pins) == 0 {
		return
	}
	for _, kb := range kbs {
		if ts, ok := pins[kb.ID]; ok {
			kb.IsPinned = true
			t := ts
			kb.PinnedAt = &t
		}
	}
	sort.SliceStable(kbs, func(i, j int) bool {
		a, b := kbs[i], kbs[j]
		if a.IsPinned != b.IsPinned {
			return a.IsPinned
		}
		if a.IsPinned && b.IsPinned {
			at, bt := a.PinnedAt, b.PinnedAt
			if at != nil && bt != nil && !at.Equal(*bt) {
				return at.After(*bt)
			}
		}
		return a.CreatedAt.After(b.CreatedAt)
	})
}

// DeleteKnowledgeBase deletes a knowledge base by its ID
// This method marks the knowledge base as deleted and enqueues an async task
// to handle the heavy cleanup operations (embeddings, chunks, files, graph data)
func (s *knowledgeBaseService) DeleteKnowledgeBase(ctx context.Context, id string) error {
	if id == "" {
		logger.Error(ctx, "Knowledge base ID is empty")
		return errors.New("knowledge base ID cannot be empty")
	}

	logger.Infof(ctx, "Deleting knowledge base, ID: %s", id)

	// Load the KB before soft-delete so we can snapshot its VectorStoreID
	// into the async cleanup payload. GORM's soft-delete filter hides the
	// row from subsequent reads, so this read must happen first.
	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return err
	}
	var vectorStoreIDSnapshot *string
	var storageBackendIDSnapshot, storageProviderSnapshot string
	if kb == nil || kb.ID != id {
		return apperrors.NewNotFoundError("knowledge base not found")
	}
	if kb.VectorStoreID != nil {
		id := *kb.VectorStoreID
		vectorStoreIDSnapshot = &id
	}
	storageBackendIDSnapshot = storageBackendID(kb.StorageBackendID)
	storageProviderSnapshot = kb.GetStorageProvider()

	logger.Infof(ctx, "Deleting knowledge base from database")
	err = s.repo.DeleteKnowledgeBase(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return err
	}
	deletedName := ""
	if kb != nil {
		deletedName = kb.Name
	}
	recordKBActivity(ctx, s.audit, id, types.AuditActionKBDeleted,
		"knowledge_base", id, types.AuditOutcomeSuccess, map[string]any{"name": deletedName})

	// Stop both ephemeral queue work and durable wiki operations that target
	// the now-deleted KB. ProcessKBDelete repeats this with document IDs and
	// performs one final scrub after heavy cleanup to close enqueue races.
	//
	// Run detached with a bounded timeout so a disconnecting API client cannot
	// truncate this best-effort scrub mid-scan, matching ProcessKBDelete's
	// cleanup semantics. The KB row is already soft-deleted, so the async
	// delete task remains the durable backstop even if this pass is cut short.
	kbCleanupCtx, cancelKBCleanup := context.WithTimeout(
		context.WithoutCancel(ctx), kbTaskCleanupTimeout,
	)
	s.cleanupTasksForKnowledgeBase(kbCleanupCtx, id, nil, nil)
	cancelKBCleanup()

	// Stop bound data sources so scheduled syncs cannot outlive the deleted knowledge base.
	dataSourceIDs := s.deleteDataSourcesForKnowledgeBase(ctx, id)
	if len(dataSourceIDs) > 0 {
		dsCancelCtx, cancelDSCancel := context.WithTimeout(
			context.WithoutCancel(ctx), kbTaskCleanupTimeout,
		)
		s.cancelTasksForKnowledgeBase(dsCancelCtx, id, nil, dataSourceIDs)
		cancelDSCancel()
	}

	payload := types.KBDeletePayload{

		KnowledgeBaseID:  id,
		DataSourceIDs:    dataSourceIDs,
		EffectiveEngines: types.GetDefaultRetrieverEngines(),
		VectorStoreID:    vectorStoreIDSnapshot, // snapshot taken before soft-delete
		StorageBackendID: storageBackendIDSnapshot,
		StorageProvider:  storageProviderSnapshot,
	}
	langfuse.InjectTracing(ctx, &payload)

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		logger.Warnf(ctx, "Failed to marshal KB delete payload: %v", err)
		// Don't fail the request, the KB record is already deleted
		return nil
	}

	task := asynq.NewTask(types.TypeKBDelete, payloadBytes,
		asynq.Queue(types.QueueMaintenance), asynq.MaxRetry(kbDeleteTaskMaxRetry), asynq.Timeout(2*time.Hour))
	info, err := s.asynqClient.Enqueue(task)
	if err != nil {
		logger.Warnf(ctx, "Failed to enqueue KB delete task: %v", err)
		// Don't fail the request, the KB record is already deleted
		return nil
	}

	logger.Infof(ctx, "KB delete task enqueued: %s, knowledge base ID: %s", info.ID, id)
	logger.Infof(ctx, "Knowledge base deleted successfully, ID: %s", id)
	return nil
}

// ProcessKBDelete handles async knowledge base deletion task
// This method performs heavy cleanup operations: deleting embeddings, chunks, files, and graph data
func (s *knowledgeBaseService) ProcessKBDelete(ctx context.Context, t *asynq.Task) (err error) {
	var payload types.KBDeletePayload
	if unmarshalErr := json.Unmarshal(t.Payload(), &payload); unmarshalErr != nil {
		logger.Errorf(ctx, "Failed to unmarshal KB delete payload: %v", unmarshalErr)
		return unmarshalErr
	}

	kbID := payload.KnowledgeBaseID
	if strings.TrimSpace(kbID) == "" {
		return fmt.Errorf("删除任务缺少知识库标识")
	}
	var knowledgeIDs []string

	defer func() {
		// Wiki rows are independent of the vector engine. Run this on every
		// return path — including SkipRetry — with its own timeout so a slow
		// Redis queue scan cannot starve the SQL deletes.
		//
		// The budget is kbWikiCleanupTimeout (not the shared 5s
		// kbTaskCleanupTimeout): the wiki DELETEs are fast once unblocked,
		// but in-flight wiki workers may hold row locks at delete time and a
		// 5s budget was being exhausted while waiting on them, orphaning
		// thousands of wiki rows after retries ran out (issue #4288).
		wikiCtx, cancelWiki := context.WithTimeout(context.WithoutCancel(ctx), kbWikiCleanupTimeout)
		wikiErr := s.cleanupWikiForKnowledgeBase(wikiCtx, kbID)
		cancelWiki()
		if wikiErr != nil {
			if retryCount, _ := asynq.GetRetryCount(ctx); retryCount >= kbDeleteTaskMaxRetry {
				// Retries are exhausted; the returned error sends this task
				// to the dead letter queue. Log at ERROR so the residual wiki
				// rows are visible to operators instead of silently orphaned.
				logger.Errorf(ctx,
					"Wiki cleanup for KB %s failed on final retry (attempt %d): %v. "+
						"Wiki pages/folders/revisions/issues may be orphaned — manual cleanup required.",
					kbID, retryCount+1, wikiErr)
			} else {
				logger.Warnf(ctx, "Failed to clean wiki data for KB %s: %v", kbID, wikiErr)
			}
			// SkipRetry would otherwise drop the task while wiki orphans
			// remain. Promote the wiki error so asynq retries; a later
			// attempt that succeeds at wiki cleanup can still SkipRetry.
			if err == nil || errors.Is(err, asynq.SkipRetry) {
				err = wikiErr
			}
		} else if err == nil {
			logger.Infof(ctx, "KB delete task completed successfully, knowledge base ID: %s", kbID)
		}

		// Workers may enqueue downstream work while the delete task performs
		// heavy storage cleanup. A detached, bounded final scrub runs on every
		// return path, including retryable failures and cancellation.
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), kbTaskCleanupTimeout)
		defer cancel()
		s.cleanupTasksForKnowledgeBase(cleanupCtx, kbID, knowledgeIDs, payload.DataSourceIDs)
	}()

	logger.Infof(ctx, "Processing KB delete task for knowledge base: %s", kbID)

	logger.Infof(ctx, "Fetching all knowledge entries in knowledge base, ID: %s", kbID)
	knowledgeList, err := s.kgRepo.ListKnowledgeByKnowledgeBaseID(ctx, kbID)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": kbID,
		})
		return err
	}
	logger.Infof(ctx, "Found %d knowledge entries to delete", len(knowledgeList))
	knowledgeIDs = make([]string, 0, len(knowledgeList))
	for _, knowledge := range knowledgeList {
		if knowledge == nil || knowledge.KnowledgeBaseID != kbID {
			return fmt.Errorf("删除任务的知识所属范围不一致")
		}
		knowledgeIDs = append(knowledgeIDs, knowledge.ID)
	}

	// Repeat the best-effort queue scrub with document IDs. Some batch tasks
	// only carry knowledge_id(s), and active work from the first pass may have
	// enqueued another downstream task before cancellation reached it.
	s.cleanupTasksForKnowledgeBase(ctx, kbID, knowledgeIDs, payload.DataSourceIDs)

	if len(knowledgeList) > 0 {
		logger.Infof(ctx, "Deleting all knowledge entries and their resources")

		// 在修改索引与切片前收集全部文件，并固定每个文件的存储实例。
		chunkImageInfos, imgErr := s.chunkRepo.ListImageInfoByKnowledgeIDs(ctx, knowledgeIDs)
		if imgErr != nil {
			return fmt.Errorf("读取待清理图片失败: %w", imgErr)
		}
		var imageInfoStrs []string
		for _, ci := range chunkImageInfos {
			imageInfoStrs = append(imageInfoStrs, ci.ImageInfo)
		}
		imageURLs := collectImageURLs(ctx, imageInfoStrs)
		history, err := versionPaths(ctx, s.db, knowledgeIDs)
		if err != nil {
			return err
		}
		imageURLs = append(imageURLs, history...)
		if s.resourceCatalog != nil {
			refs, listErr := s.resourceCatalog.ListReferencesByOwner(ctx, types.ResourceOwnerKnowledge, knowledgeIDs...)
			if listErr != nil {
				return fmt.Errorf("读取待清理资源绑定失败: %w", listErr)
			}
			imageURLs = append(imageURLs, refs...)
		}
		fileServices, resolveErr := s.storage().resolveKBDeleteFiles(ctx, payload, knowledgeList, imageURLs)
		if resolveErr != nil {
			return resolveErr
		}

		// 草稿与仅生成 Wiki 的记录没有向量模型，不依赖向量存储即可清理。
		type groupKey struct {
			EmbeddingModelID string
			Type             string
		}
		embeddingGroups := make(map[groupKey][]string)
		for _, knowledge := range knowledgeList {
			if strings.TrimSpace(knowledge.EmbeddingModelID) == "" {
				continue
			}
			key := groupKey{EmbeddingModelID: knowledge.EmbeddingModelID, Type: knowledge.Type}
			embeddingGroups[key] = append(embeddingGroups[key], knowledge.ID)
		}
		if len(embeddingGroups) > 0 {
			retrieveEngine, err := retriever.CreateRetrieveEngineFromPayload(
				ctx, s.retrieveEngine, s.ownership, payload.EffectiveEngines, payload.VectorStoreID,
			)
			if errors.Is(err, retriever.ErrVectorStoreForbidden) || errors.Is(err, retriever.ErrVectorStoreNotFound) {
				logger.Errorf(ctx, "KB delete task aborted: %v (kb=%s)", err, payload.KnowledgeBaseID)
				return asynq.SkipRetry
			}
			if err != nil {
				return err
			}
			for key, knowledgeGroup := range embeddingGroups {
				embeddingModel, err := s.modelService.GetEmbeddingModel(ctx, key.EmbeddingModelID)
				if err != nil {
					return fmt.Errorf("读取向量模型 %s 失败: %w", key.EmbeddingModelID, err)
				}
				if err := retrieveEngine.DeleteByKnowledgeIDList(ctx, knowledgeGroup, embeddingModel.GetDimensions(), key.Type); err != nil {
					return fmt.Errorf("删除模型 %s 的向量失败: %w", key.EmbeddingModelID, err)
				}
			}
		}

		// 文件清理成功后才删除切片，保留图片路径供失败重试。
		logger.Infof(ctx, "Deleting physical files and extracted images")
		if err := s.storage().deleteKBDeleteFiles(ctx, knowledgeIDs, fileServices); err != nil {
			return err
		}
		for _, knowledgeID := range knowledgeIDs {
			if err := s.chunkRepo.DeleteChunksByKnowledgeID(ctx, knowledgeID); err != nil {
				return fmt.Errorf("删除知识 %s 的切片失败: %w", knowledgeID, err)
			}
		}

		// Delete knowledge graph data
		logger.Infof(ctx, "Deleting knowledge graph data")
		namespaces := make([]types.NameSpace, 0, len(knowledgeList))
		for _, knowledge := range knowledgeList {
			namespaces = append(namespaces, types.NameSpace{
				KnowledgeBase: knowledge.KnowledgeBaseID,
				Knowledge:     knowledge.ID,
			})
		}
		if s.graphEngine != nil && len(namespaces) > 0 {
			if err := s.graphEngine.DelGraph(ctx, namespaces); err != nil {
				return fmt.Errorf("删除知识图谱失败: %w", err)
			}
		}

		// Delete all knowledge entries from database
		logger.Infof(ctx, "Deleting knowledge entries from database")
		if err := s.kgRepo.DeleteKnowledgeListWithStorageAccounting(ctx, kbID, knowledgeIDs); err != nil {
			logger.ErrorWithFields(ctx, err, map[string]interface{}{
				"knowledge_base_id": kbID,
			})
			return err
		}
	}

	logger.Infof(ctx, "KB resource cleanup finished, knowledge base ID: %s", kbID)
	return nil
}

// cleanupWikiForKnowledgeBase removes wiki pages, folders, revisions, and
// issues for a deleted knowledge base. Pages, folders, and issues are
// soft-deleted (they carry DeletedAt); revisions are hard-deleted (no
// deleted_at column — they are immutable snapshots).
//
// nil-safe for tests that construct knowledgeBaseService without wikiRepo.
// Failures are returned so the KB delete task can retry; the caller logs.
func (s *knowledgeBaseService) cleanupWikiForKnowledgeBase(
	ctx context.Context, kbID string,
) error {
	if s.wikiRepo == nil || kbID == "" {
		return nil
	}
	logger.Infof(ctx, "Cleaning up wiki data for knowledge base")
	var errs error
	if err := s.wikiRepo.DeleteByKnowledgeBaseID(ctx, kbID); err != nil {
		logger.Warnf(ctx, "Failed to delete wiki pages for KB %s: %v", kbID, err)
		errs = errors.Join(errs, err)
	}
	if err := s.wikiRepo.DeleteFoldersByKnowledgeBaseID(ctx, kbID); err != nil {
		logger.Warnf(ctx, "Failed to delete wiki folders for KB %s: %v", kbID, err)
		errs = errors.Join(errs, err)
	}
	if err := s.wikiRepo.DeleteRevisionsByKnowledgeBaseID(ctx, kbID); err != nil {
		logger.Warnf(ctx, "Failed to delete wiki revisions for KB %s: %v", kbID, err)
		errs = errors.Join(errs, err)
	}
	if err := s.wikiRepo.DeleteIssuesByKnowledgeBaseID(ctx, kbID); err != nil {
		logger.Warnf(ctx, "Failed to delete wiki issues for KB %s: %v", kbID, err)
		errs = errors.Join(errs, err)
	}
	return errs
}

// cancelTasksForKnowledgeBase removes queue work for a deleted KB when the
// configured task backend supports knowledge-base-wide inspection. Queue
// cleanup is an optimization: the soft-deleted database row remains the
// durable source of truth, so backend failures must not fail KB deletion.
func (s *knowledgeBaseService) cancelTasksForKnowledgeBase(
	ctx context.Context,
	kbID string,
	knowledgeIDs []string,
	dataSourceIDs []string,
) {
	canceller, ok := s.taskInspector.(interfaces.KnowledgeBaseTaskCanceller)
	if !ok || kbID == "" {
		return
	}
	if _, _, err := canceller.CancelTasksForKnowledgeBase(ctx, kbID, knowledgeIDs, dataSourceIDs); err != nil {
		logger.Warnf(ctx, "Failed to cancel queued tasks for deleted KB %s: %v", kbID, err)
	}
}

// cleanupTasksForKnowledgeBase removes both asynq records and durable wiki
// operations. The latter must be cleared as well or startup recovery can
// recreate Redis triggers for a KB that no longer exists.
func (s *knowledgeBaseService) cleanupTasksForKnowledgeBase(
	ctx context.Context,
	kbID string,
	knowledgeIDs []string,
	dataSourceIDs []string,
) {
	if kbID == "" {
		return
	}
	cleaner, ok := s.taskPendingRepo.(interfaces.TaskPendingOpsScopeCleaner)
	if ok {
		// Clear durable work before scanning Redis. A large or degraded queue
		// must not consume the caller's entire deadline and starve the database
		// fence that prevents startup recovery from reviving this KB.
		if err := cleaner.DeleteByScope(ctx, types.TaskScopeKnowledgeBase, kbID); err != nil {
			logger.Warnf(ctx, "Failed to clear durable tasks for deleted KB %s: %v", kbID, err)
		}
	}
	s.cancelTasksForKnowledgeBase(ctx, kbID, knowledgeIDs, dataSourceIDs)
}

// deleteDataSourcesForKnowledgeBase mirrors DataSourceService.DeleteDataSource for
// every data source attached to the KB. Errors on individual sources are logged
// but do not fail KB deletion — the KB record is already soft-deleted.
func (s *knowledgeBaseService) deleteDataSourcesForKnowledgeBase(ctx context.Context, kbID string) []string {
	if s.dsRepo == nil {
		return nil
	}

	dataSources, err := s.dsRepo.FindByKnowledgeBase(ctx, kbID)
	if err != nil {
		logger.Warnf(ctx, "Failed to list data sources for deleted KB %s: %v", kbID, err)
		return nil
	}
	dataSourceIDs := make([]string, 0, len(dataSources))
	for _, ds := range dataSources {
		if ds == nil || ds.ID == "" {
			continue
		}
		dataSourceIDs = append(dataSourceIDs, ds.ID)
		if err := s.dsRepo.Delete(ctx, ds.ID); err != nil {
			logger.Warnf(ctx, "Failed to delete data source %s for KB %s: %v", ds.ID, kbID, err)
			continue
		}
		if s.dsScheduler != nil {
			s.dsScheduler.Remove(ds.ID)
		}
		if s.syncLogRepo != nil {
			if err := s.syncLogRepo.CancelPendingByDataSource(ctx, ds.ID); err != nil {
				logger.Warnf(ctx, "Failed to cancel pending sync logs for ds=%s (kb=%s): %v", ds.ID, kbID, err)
			}
		}
		logger.Infof(ctx, "Data source deleted with knowledge base: ds=%s kb=%s", ds.ID, kbID)
	}
	return dataSourceIDs
}

// SetEmbeddingModel sets the embedding model for a knowledge base
func (s *knowledgeBaseService) SetEmbeddingModel(ctx context.Context, id string, modelID string) error {
	if id == "" {
		logger.Error(ctx, "Knowledge base ID is empty")
		return errors.New("knowledge base ID cannot be empty")
	}

	if modelID == "" {
		logger.Error(ctx, "Model ID is empty")
		return errors.New("model ID cannot be empty")
	}

	logger.Infof(ctx, "Setting embedding model for knowledge base, knowledge base ID: %s, model ID: %s", id, modelID)

	// Get the knowledge base
	kb, err := s.repo.GetKnowledgeBaseByID(ctx, id)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id": id,
		})
		return err
	}

	// Update the knowledge base's embedding model
	kb.EmbeddingModelID = modelID
	kb.UpdatedAt = time.Now()

	logger.Info(ctx, "Saving knowledge base embedding model update")
	err = s.repo.UpdateKnowledgeBase(ctx, kb)
	if err != nil {
		logger.ErrorWithFields(ctx, err, map[string]interface{}{
			"knowledge_base_id":  id,
			"embedding_model_id": modelID,
		})
		return err
	}

	logger.Infof(
		ctx,
		"Knowledge base embedding model set successfully, knowledge base ID: %s, model ID: %s",
		id,
		modelID,
	)
	return nil
}

func (s *knowledgeBaseService) CopyKnowledgeBase(ctx context.Context,
	srcKB string, dstKB string,
) (*types.KnowledgeBase, *types.KnowledgeBase, error) {
	destinationID, create, creatorID, err := access.CloneDestination(ctx, srcKB)
	if err != nil {
		return nil, nil, err
	}
	if dstKB != "" && dstKB != destinationID {
		return nil, nil, access.ErrForbidden
	}

	sourceKB, err := s.repo.GetKnowledgeBaseByID(ctx, srcKB)
	if err != nil {
		return nil, nil, err
	}
	if sourceKB == nil || sourceKB.ID != srcKB {
		return nil, nil, access.ErrForbidden
	}
	sourceCopy := *sourceKB
	sourceKB = &sourceCopy
	sourceKB.EnsureDefaults()
	targetKB, err := s.repo.GetKnowledgeBaseByID(ctx, destinationID)
	if err != nil && (!create || !errors.Is(err, repository.ErrKnowledgeBaseNotFound)) {
		return nil, nil, err
	}
	if targetKB != nil {
		targetCopy := *targetKB
		targetKB = &targetCopy
		targetKB.EnsureDefaults()
		if err := access.RequireKBTransfer(ctx, sourceKB, targetKB, access.KBTransferClone); err != nil {
			return nil, nil, err
		}
		if err := access.ValidateKBTransferCompatibility(sourceKB,
			targetKB,
			access.KBTransferClone,
			""); err != nil {
			return nil, nil, apperrors.NewBadRequestError(err.Error())
		}
	} else {
		reserved := &types.KnowledgeBase{ID: destinationID}
		if !create {
			return nil, nil, access.ErrNotFound
		}
		if err := access.RequireKBTransfer(ctx, sourceKB, reserved, access.KBTransferClone); err != nil {
			return nil, nil, err
		}
		var faqConfig *types.FAQConfig
		if sourceKB.FAQConfig != nil {
			cfg := *sourceKB.FAQConfig
			faqConfig = &cfg
		}
		var profileConfig *types.KnowledgeBaseProfileConfig
		if sourceKB.ProfileConfig != nil {
			cfg := *sourceKB.ProfileConfig
			profileConfig = &cfg
		}
		// Preserve VectorStoreID so the cloned KB lands on the same
		// physical index. GORM `<-:create` permits the value at INSERT.
		targetKB = &types.KnowledgeBase{
			ID:        destinationID,
			CreatorID: creatorID,
			Name:      sourceKB.Name, UpdateThreshold: sourceKB.UpdateThreshold,
			Type:        sourceKB.Type,
			Description: sourceKB.Description,

			ChunkingConfig:        sourceKB.ChunkingConfig,
			ImageProcessingConfig: sourceKB.ImageProcessingConfig,
			EmbeddingModelID:      sourceKB.EmbeddingModelID,
			SummaryModelID:        sourceKB.SummaryModelID,
			VLMConfig:             sourceKB.VLMConfig,
			StorageProviderConfig: sourceKB.StorageProviderConfig,
			StorageBackendID:      sourceKB.StorageBackendID,
			FAQConfig:             faqConfig,
			ProfileConfig:         profileConfig,
			VectorStoreID:         sourceKB.VectorStoreID,
		}
		// The clone is owned by the caller, not the original creator —
		// otherwise a Contributor copying someone else's KB would still
		// not be able to edit the result. Skip synthetic API-key users
		// (see CreateKnowledgeBase for the same reasoning).
		if uid, ok := types.UserIDFromContext(ctx); ok && !types.IsSyntheticUserID(uid) {
			targetKB.CreatorID = uid
		}
		targetKB.EnsureDefaults()
		if err := s.repo.CreateKnowledgeBase(repository.WithCopySource(ctx, srcKB), targetKB); err != nil {
			return nil, nil, err
		}
	}
	return sourceKB, targetKB, nil
}

// DuplicateKnowledgeBase creates a new KB from the source KB's settings only.
// Runtime/content state is deliberately reset so this path never copies
// knowledge entries, chunks, FAQ content, wiki pages, indexes, shares or pins.
func (s *knowledgeBaseService) DuplicateKnowledgeBase(
	ctx context.Context,
	srcKB string,
) (*types.KnowledgeBase, error) {
	srcKB = strings.TrimSpace(srcKB)
	if srcKB == "" {
		return nil, apperrors.NewBadRequestError("source knowledge base ID cannot be empty")
	}

	sourceKB, err := s.repo.GetKnowledgeBaseByID(ctx, srcKB)
	if err != nil {
		logger.Errorf(ctx, "Get source knowledge base failed: %v", err)
		return nil, err
	}
	sourceKB.EnsureDefaults()

	targetKB, err := cloneKnowledgeBaseConfiguration(sourceKB)
	if err != nil {
		return nil, err
	}
	// A duplicate copies settings, not content. The generated description is
	// derived from the source's documents, so carrying it over would describe
	// documents the copy does not have; ProfileConfig is kept so the copy
	// produces its own once documents arrive.
	targetKB.GeneratedProfile = nil
	targetKB.ID = uuid.New().String()

	targetKB.Name = s.buildDuplicateKnowledgeBaseName(ctx, sourceKB.Name)
	targetKB.CreatorID = ""
	if uid, ok := types.UserIDFromContext(ctx); ok && !types.IsSyntheticUserID(uid) {
		targetKB.CreatorID = uid
	}
	now := time.Now()
	targetKB.CreatedAt = now
	targetKB.UpdatedAt = now
	targetKB.DeletedAt.Valid = false
	targetKB.DeletedAt.Time = time.Time{}
	targetKB.IsTemporary = false
	targetKB.IsPinned = false
	targetKB.PinnedAt = nil
	targetKB.KnowledgeCount = 0
	targetKB.ChunkCount = 0
	targetKB.IsProcessing = false
	targetKB.ProcessingCount = 0
	targetKB.CreatorName = ""
	targetKB.EnsureDefaults()
	targetKB.Normalize()

	if targetKB.HasVectorStore() {
		if err := s.validateVectorStoreBinding(ctx, *targetKB.VectorStoreID); err != nil {
			return nil, err
		}
	}

	if err := s.repo.CreateKnowledgeBase(repository.WithCopySource(ctx, srcKB), targetKB); err != nil {
		return nil, err
	}
	recordKBActivity(ctx, s.audit, targetKB.ID, types.AuditActionKBDuplicated,
		"knowledge_base", targetKB.ID, types.AuditOutcomeSuccess, map[string]any{
			"source_kb_id": sourceKB.ID, "name": targetKB.Name,
		})
	return targetKB, nil
}

func duplicateKBCopySuffix(locale string) string {
	locale = strings.ToLower(locale)
	switch {
	case strings.HasPrefix(locale, "zh"):
		return " 副本"
	case strings.HasPrefix(locale, "ko"):
		return " 사본"
	case strings.HasPrefix(locale, "ru"):
		return " копия"
	default:
		return " Copy"
	}
}

func duplicateKBDefaultName(locale string) string {
	locale = strings.ToLower(locale)
	switch {
	case strings.HasPrefix(locale, "zh"):
		return "知识库"
	case strings.HasPrefix(locale, "ko"):
		return "지식베이스"
	case strings.HasPrefix(locale, "ru"):
		return "База знаний"
	default:
		return "Knowledge Base"
	}
}

func (s *knowledgeBaseService) buildDuplicateKnowledgeBaseName(
	ctx context.Context,

	sourceName string,
) string {
	locale := types.LanguageFromContextOrDefault(ctx)
	suffix := duplicateKBCopySuffix(locale)

	baseName := strings.TrimSpace(sourceName)
	if baseName == "" {
		baseName = duplicateKBDefaultName(locale)
	}

	kbs, err := s.repo.ListKnowledgeBases(ctx)
	if err != nil {
		logger.Warnf(ctx, "List knowledge bases failed while building duplicate name: %v", err)
		return baseName + suffix
	}

	existing := make(map[string]struct{}, len(kbs))
	for _, kb := range kbs {
		if kb == nil {
			continue
		}
		existing[kb.Name] = struct{}{}
	}

	candidate := baseName + suffix
	if _, ok := existing[candidate]; !ok {
		return candidate
	}
	for i := 2; ; i++ {
		candidate = fmt.Sprintf("%s%s %d", baseName, suffix, i)
		if _, ok := existing[candidate]; !ok {
			return candidate
		}
	}
}

func cloneKnowledgeBaseConfiguration(sourceKB *types.KnowledgeBase) (*types.KnowledgeBase, error) {
	if sourceKB == nil {
		return nil, apperrors.NewBadRequestError("source knowledge base cannot be empty")
	}
	data, err := json.Marshal(sourceKB)
	if err != nil {
		return nil, err
	}
	var targetKB types.KnowledgeBase
	if err := json.Unmarshal(data, &targetKB); err != nil {
		return nil, err
	}
	return &targetKB, nil
}

func validateUpdateThreshold(kind string, v *int) error {
	if v != nil && (kind != types.KnowledgeBaseTypeDocument || *v < 1 || *v > 100) {
		return apperrors.NewBadRequestError("invalid document update threshold")
	}
	return nil
}
