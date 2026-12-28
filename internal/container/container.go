// Package container implements dependency injection container setup
// Provides centralized configuration for services, repositories, and handlers
// This package is responsible for wiring up all dependencies and ensuring proper lifecycle management
package container

import (
	"context"
	"errors"
	"fmt"

	"os"

	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	modelruntime "github.com/somnifex/wekbgo/internal/models/runtime"

	"github.com/neo4j/neo4j-go-driver/v6/neo4j"
	"github.com/panjf2000/ants/v2"
	"github.com/redis/go-redis/v9"
	"go.uber.org/dig"
	"gorm.io/driver/postgres"

	"gorm.io/gorm"

	"github.com/somnifex/wekbgo/internal/application/repository"
	neo4jRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/neo4j"
	postgresRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/postgres"
	sqliteRetrieverRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/sqlite"
	"github.com/somnifex/wekbgo/internal/application/service"
	"github.com/somnifex/wekbgo/internal/application/service/file"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/common"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/database"
	"github.com/somnifex/wekbgo/internal/datasource"
	confluenceConnector "github.com/somnifex/wekbgo/internal/datasource/connector/confluence"
	dingtalkConnector "github.com/somnifex/wekbgo/internal/datasource/connector/dingtalk"
	"github.com/somnifex/wekbgo/internal/datasource/connector/feishu/core"
	"github.com/somnifex/wekbgo/internal/datasource/connector/feishu/drive"
	"github.com/somnifex/wekbgo/internal/datasource/connector/feishu/wiki"
	gitlabConnector "github.com/somnifex/wekbgo/internal/datasource/connector/gitlab"
	imaConnector "github.com/somnifex/wekbgo/internal/datasource/connector/ima"
	nextcloudConnector "github.com/somnifex/wekbgo/internal/datasource/connector/nextcloud"
	notionConnector "github.com/somnifex/wekbgo/internal/datasource/connector/notion"
	rssConnector "github.com/somnifex/wekbgo/internal/datasource/connector/rss"
	seafileConnector "github.com/somnifex/wekbgo/internal/datasource/connector/seafile"
	"github.com/somnifex/wekbgo/internal/datasource/connector/wecomdrive"
	yuqueConnector "github.com/somnifex/wekbgo/internal/datasource/connector/yuque"
	"github.com/somnifex/wekbgo/internal/handler"
	"github.com/somnifex/wekbgo/internal/infrastructure/docparser"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/mcpserver"
	"github.com/somnifex/wekbgo/internal/middleware"
	"github.com/somnifex/wekbgo/internal/models/embedding"
	"github.com/somnifex/wekbgo/internal/models/governance"
	"github.com/somnifex/wekbgo/internal/models/limiter"
	"github.com/somnifex/wekbgo/internal/router"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
)

// BuildContainer constructs the dependency injection container for WeKBGo.
func BuildContainer(container *dig.Container) *dig.Container {
	cleaner := NewResourceCleaner()
	workers := &router.WorkerLifecycle{}
	defer rollbackStartup(workers, cleaner)
	must(os.Setenv("REDIS_ADDR", strings.TrimSpace(os.Getenv("REDIS_ADDR"))))
	if err := modelruntime.Initialize(config.ConfigDir()); err != nil {
		logger.Warnf(context.Background(), "Load models catalog overlay failed: %v", err)
	}
	ctx := context.Background()
	logger.Debugf(ctx, "[Container] Starting container initialization...")

	must(container.Provide(func() interfaces.ResourceCleaner { return cleaner }))
	must(container.Provide(func() *router.WorkerLifecycle { return workers }))

	// Core infrastructure
	must(container.Provide(config.LoadConfig))
	must(container.Provide(initLangfuse))
	must(container.Provide(initDatabase))
	must(container.Provide(initFileService))
	must(container.Provide(initRedisClient))
	must(container.Provide(initAntsPool))

	must(container.Invoke(registerLangfuseCleanup))
	must(container.Invoke(registerPoolCleanup))

	// Retrieval engine registry
	must(container.Provide(initRetrieveEngineRegistry))

	// External service clients
	must(container.Provide(initDocReaderClient))
	must(container.Provide(docparser.NewImageResolver))
	must(container.Provide(initNeo4jClient))

	// Repositories
	must(container.Provide(repository.NewAPIKeyRepository))
	must(container.Provide(repository.NewAuditLogRepository))
	must(container.Provide(repository.NewKnowledgeBaseRepository))
	must(container.Provide(repository.NewKnowledgeRepository))
	must(container.Provide(repository.NewKnowledgeSpanRepository))
	must(container.Provide(repository.NewChunkRepository))
	must(container.Provide(repository.NewKnowledgeTagRepository))
	must(container.Provide(repository.NewModelRepository))
	must(container.Provide(repository.NewModelChannelRepository))
	must(container.Provide(service.NewModelChannelService))
	must(container.Provide(repository.NewUserRepository))
	must(container.Provide(repository.NewAuthTokenRepository))
	must(container.Provide(repository.NewSystemSettingRepository))
	must(container.Provide(repository.NewModelCatalogRepository))
	must(container.Provide(neo4jRepo.NewNeo4jRepository))
	must(container.Provide(neo4jRepo.NewGraphSearchRepository))
	must(container.Provide(repository.NewGraphSearchEvidenceRepository))
	must(container.Provide(repository.NewMCPEndpointRepository))
	must(container.Provide(repository.NewUserResourceFavoriteRepository))
	must(container.Provide(repository.NewDataSourceRepository))
	must(container.Provide(repository.NewSyncLogRepository))
	must(container.Provide(repository.NewWikiPageRepository))
	must(container.Provide(repository.NewTaskPendingOpsRepository))
	must(container.Provide(repository.NewTaskDeadLetterRepository))
	must(container.Provide(repository.NewVectorStoreRepository))
	must(container.Invoke(service.InitializeStorage))
	must(container.Provide(repository.NewStorageBackendRepository))
	must(container.Provide(repository.NewResourceRepository))

	// Business services
	must(container.Provide(service.NewAPIKeyService))
	must(container.Provide(service.NewAuditLogService))
	must(container.Provide(service.NewAuditLogRetentionRunner))
	must(container.Provide(service.NewIAMService))
	must(container.Provide(service.NewServiceAccountService))
	must(container.Provide(service.NewKnowledgeBaseService))
	must(container.Provide(service.NewGraphSearchService))
	must(container.Provide(service.NewKnowledgeService))
	must(container.Provide(service.NewSpanTracker))
	must(container.Provide(service.NewChunkService))
	must(container.Provide(service.NewKnowledgeTagService))
	must(container.Provide(embedding.NewBatchEmbedder))
	must(container.Provide(governance.New))
	must(container.Provide(service.NewGovernedModelService))
	must(container.Provide(service.NewUserService))
	must(container.Provide(service.NewSystemSettingService))
	must(container.Provide(service.NewModelCatalogService))

	// Extract / Enrichment / Post-process services
	must(container.Provide(service.NewChunkExtractService, dig.Name("chunkExtractor")))
	must(container.Provide(service.NewDataTableSummaryService, dig.Name("dataTableSummary")))
	must(container.Provide(service.NewImageMultimodalService, dig.Name("imageMultimodal")))
	must(container.Provide(service.NewKnowledgePostProcessService, dig.Name("knowledgePostProcess")))
	must(container.Provide(service.NewKnowledgeAutoTagService, dig.Name("knowledgeAutoTag")))
	must(container.Provide(service.NewKnowledgeBaseProfileService))
	must(container.Provide(func(s *service.KnowledgeBaseProfileService) interfaces.KnowledgeBaseProfileService {
		return s
	}))
	must(container.Provide(func(s *service.KnowledgeBaseProfileService) interfaces.TaskHandler { return s },
		dig.Name("knowledgeBaseProfile")))

	must(container.Provide(service.NewUserResourceFavoriteService))
	must(container.Provide(service.NewWikiPageService))
	must(container.Provide(service.NewWikiIngestService, dig.Name("wikiIngest")))
	must(container.Provide(service.NewWikiLintService))
	must(container.Provide(service.NewMCPEndpointService))
	must(container.Provide(mcpserver.NewServer))

	must(container.Provide(service.NewResourceCatalogWithStorage))
	must(container.Provide(retriever.NewVectorStoreAvailability))
	must(container.Provide(NewEngineFactory))
	must(container.Provide(func(r interfaces.RetrieveEngineRegistry) (interfaces.StoreRegistry, error) {
		sr, ok := r.(*retriever.RetrieveEngineRegistry)
		if !ok {
			return nil, fmt.Errorf("registry does not implement StoreRegistry")
		}
		return sr, nil
	}))
	must(container.Provide(service.NewVectorStoreService))
	must(container.Provide(service.NewStorageBackendServiceWithResources))
	must(container.Provide(func(s *service.StorageBackendService) interfaces.StorageBackendService { return s }))
	must(container.Provide(func(s *service.StorageBackendService) interfaces.StorageBackendResolver { return s }))

	// Task enqueuer & worker pools
	redisAvailable := os.Getenv("REDIS_ADDR") != ""
	if redisAvailable {
		must(container.Provide(router.NewAsyncqClient, dig.As(new(interfaces.TaskEnqueuer))))
		must(container.Provide(router.NewCoreAsynqServer, dig.Name("coreAsynqServer")))
		must(container.Provide(router.NewPostProcessAsynqServer, dig.Name("postProcessAsynqServer")))
		must(container.Provide(router.NewEnrichmentAsynqServer, dig.Name("enrichmentAsynqServer")))
		must(container.Provide(router.NewMaintenanceAsynqServer, dig.Name("maintenanceAsynqServer")))
		must(container.Provide(router.NewSharedAsynqServer, dig.Name("sharedAsynqServer")))
		must(container.Provide(router.NewWikiAsynqServer, dig.Name("wikiAsynqServer")))
		must(container.Provide(router.NewAsynqInspector))
		must(container.Provide(router.NewAsynqTaskInspector))
		must(container.Invoke(registerModelConcurrencyLimiter))
	} else {
		syncExec := router.NewSyncTaskExecutor()
		must(container.Provide(func() interfaces.TaskEnqueuer { return syncExec }))
		must(container.Provide(func() *router.SyncTaskExecutor { return syncExec }))
		must(container.Provide(router.NewNoopTaskInspector))
		must(container.Invoke(registerLiteModelConcurrencyLimiter))
	}

	// Data source sync framework
	must(container.Provide(initConnectorRegistry))
	must(container.Provide(datasource.NewScheduler))
	must(container.Provide(service.NewDataSourceService))
	must(container.Provide(service.NewHousekeepingService))

	// HTTP handlers
	must(container.Provide(handler.NewAuditLogHandler))
	must(container.Provide(handler.NewKnowledgeBaseHandler))
	must(container.Provide(handler.NewGraphSearchHandler))
	must(container.Provide(handler.NewKnowledgeHandler))
	must(container.Provide(handler.NewChunkHandler))
	must(container.Provide(handler.NewFAQHandler))
	must(container.Provide(handler.NewTagHandler))
	must(container.Provide(handler.NewModelHandler))
	must(container.Provide(handler.NewInitializationHandler))
	must(container.Provide(handler.NewAuthHandler))
	must(container.Provide(service.NewDocumentProgressService))
	must(container.Provide(handler.NewSystemHandler))
	must(container.Provide(handler.NewModelChannelHandler))
	must(container.Provide(handler.NewDataSourceCredentialsHandler))
	must(container.Provide(handler.NewVectorStoreHandler))
	must(container.Provide(handler.NewStorageBackendHandler))
	must(container.Provide(handler.NewUserResourceFavoriteHandler))
	must(container.Provide(handler.NewDataSourceHandler))
	must(container.Provide(handler.NewWikiPageHandler))
	must(container.Provide(handler.NewMCPEndpointHandler))
	must(container.Provide(handler.NewIAMHandler))
	must(container.Provide(handler.NewServiceAccountHandler))

	// Router & task server
	must(container.Provide(middleware.NewClosureLimiter))
	must(container.Provide(router.NewRouter))
	if redisAvailable {
		must(container.Invoke(router.RunAsynqServer))
	} else {
		must(container.Invoke(router.RegisterSyncHandlers))
	}
	must(container.Invoke(recoverPendingWikiTasks))
	// Scanners must see registered handlers, and stop before workers drain.
	must(container.Invoke(startDataSourceScheduler))
	must(container.Invoke(startAuditLogRetention))
	must(container.Invoke(startHousekeepingService))
	must(container.Invoke(startDocumentDetections))

	logger.Infof(ctx, "[Container] WeKBGo container initialization completed successfully")
	return container
}

// must is a helper function for error handling
// Panics if the error is not nil, useful for configuration steps that must succeed
// Parameters:
//   - err: Error to check
func must(err error) {
	if err != nil {
		panic(err)
	}
}

// initLangfuse initializes the Langfuse ingestion client.
// Configuration is read from LANGFUSE_* environment variables (see .env.example).
// Returns a disabled manager if credentials are absent —
// never an error — so deployments that don't use Langfuse are unaffected.
func initLangfuse() (*langfuse.Manager, error) {
	cfg := langfuse.LoadConfigFromEnv()
	return langfuse.Init(cfg)
}

// defaultModelMaxConcurrency is the per-model cap on concurrent background
// (ingestion/enrichment) chat calls when WEKBGO_MODEL_MAX_CONCURRENCY /
// model.max_concurrency is unset. summary / question / graph enrichment all
// share the same model, so this bounds their combined pressure on one provider
// across every replica. Interactive chat is never gated.
const defaultModelMaxConcurrency = 32

// resolveModelMaxConcurrency reads the per-model background concurrency limit
// from system settings / env, defaulting to defaultModelMaxConcurrency when
// unset. A configured value of 0 (or negative) is honoured and disables the
// governor — that is the supported way to turn throttling off via config/env.
func resolveModelMaxConcurrency(ss interfaces.SystemSettingService) int {
	if ss == nil {
		return defaultModelMaxConcurrency
	}
	return int(ss.GetInt(context.Background(), "model.max_concurrency",
		"WEKBGO_MODEL_MAX_CONCURRENCY", int64(defaultModelMaxConcurrency)))
}

func configureParseLimit(ss interfaces.SystemSettingService) {
	if ss != nil {
		docparser.SetParseMaxConcurrency(int(ss.GetInt(context.Background(), "docparse.max_concurrency", "WEKBGO_DOCPARSE_MAX_CONCURRENCY", docparser.DefaultParseMaxConcurrency)))
	}
}

// registerModelConcurrencyLimiter builds the Redis-backed per-model background
// concurrency governor (chat + vlm) and installs it. Only available with Redis
// (the shared semaphore backend); Lite mode uses registerLiteModelConcurrencyLimiter.
func registerModelConcurrencyLimiter(rdb *redis.Client, ss interfaces.SystemSettingService) {
	configureParseLimit(ss)
	limit := resolveModelMaxConcurrency(ss)
	limiter.SetGovernor(limiter.NewRedisLimiter(rdb), limit)
	if limit <= 0 {
		logger.Infof(context.Background(),
			"[ModelLimiter] background concurrency governor DISABLED (model.max_concurrency<=0)")
		return
	}
	logger.Infof(context.Background(),
		"[ModelLimiter] background model concurrency governed per-model, limit=%d (distributed via redis)", limit)
}

// registerLiteModelConcurrencyLimiter installs an in-process per-model governor
// for Lite mode (no Redis). Lite runs a single process, so an in-process
// semaphore is sufficient to keep a background ingestion storm from bursting
// the whole worker pool against one provider.
func registerLiteModelConcurrencyLimiter(ss interfaces.SystemSettingService) {
	configureParseLimit(ss)
	limit := resolveModelMaxConcurrency(ss)
	limiter.SetGovernor(limiter.NewLocalLimiter(), limit)
	if limit <= 0 {
		logger.Infof(context.Background(),
			"[ModelLimiter] background concurrency governor DISABLED (model.max_concurrency<=0)")
		return
	}
	logger.Infof(context.Background(),
		"[ModelLimiter] background model concurrency governed per-model, limit=%d (in-process, lite mode)", limit)
}

func initRedisClient(cleaner interfaces.ResourceCleaner) (*redis.Client, error) {
	redisAddr := os.Getenv("REDIS_ADDR")
	if redisAddr == "" {
		logger.Infof(context.Background(), "[Redis] No REDIS_ADDR configured, Redis disabled (Lite mode)")
		return nil, nil
	}
	db, err := strconv.Atoi(os.Getenv("REDIS_DB"))
	if err != nil {
		db = 1
	}

	client := redis.NewClient(&redis.Options{
		Addr:      redisAddr,
		Username:  os.Getenv("REDIS_USERNAME"),
		Password:  os.Getenv("REDIS_PASSWORD"),
		DB:        db,
		TLSConfig: common.RedisTLSConfig(),
	})

	_, err = client.Ping(context.Background()).Result()
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("连接Redis失败: %w", err)
	}
	cleaner.RegisterWithName("Redis", client.Close)

	return client, nil
}

func openPostgres(internalSearch, auto bool, cfg *gorm.Config) (*gorm.DB, func() error, error) {
	app, install, err := database.PostgresDSNs(internalSearch)
	if err != nil {
		return nil, nil, err
	}
	if err = database.PrepareSchema(install, auto); err != nil {
		return nil, nil, fmt.Errorf("database initialization stopped: %w", err)
	}
	db, err := gorm.Open(postgres.Open(app), cfg)
	if err != nil {
		return nil, nil, err
	}
	pool, err := db.DB()
	if err != nil {
		return nil, nil, err
	}
	pool.SetMaxIdleConns(10)
	applyDBMaxOpenConns(context.Background(), pool)
	pool.SetConnMaxLifetime(10 * time.Minute)
	return db, pool.Close, nil
}

func autoInitDatabase() bool {
	return !strings.EqualFold(strings.TrimSpace(os.Getenv("AUTO_INIT_DB")), "false")
}

func initDatabase(cleaner interfaces.ResourceCleaner) (*gorm.DB, error) {
	primary := strings.TrimSpace(os.Getenv("DB_DRIVER"))
	if primary == "" {
		primary = "postgres"
	}
	drivers, err := types.ResolveDrivers(primary, os.Getenv("RETRIEVE_DRIVER"))
	if err != nil {
		return nil, err
	}
	// All consumers, including virtual stores, see the same validated order.
	if err = os.Setenv("RETRIEVE_DRIVER", strings.Join(drivers, ",")); err != nil {
		return nil, err
	}
	auto := autoInitDatabase()
	cfg := &gorm.Config{NowFunc: func() time.Time { return time.Now().UTC() }, Logger: newGormLogger(os.Stdout)}
	var db *gorm.DB
	var closeDB func() error
	builtin := slices.Contains(drivers, primary)
	if primary == "sqlite" {
		db, closeDB, err = database.OpenSQLite(os.Getenv("DB_PATH"), builtin, auto, cfg)
	} else {
		db, closeDB, err = openPostgres(builtin, auto, cfg)
	}
	if err != nil {
		return nil, err
	}
	cleaner.RegisterWithName("Database", closeDB)
	if auto {
		// Recover tasks interrupted by an application restart.
		resetPendingTasks(db)

		types.ValidateBuiltinChannel = service.ValidateChannel
		types.BindBuiltinModel = service.BindModelChannel
		if err := types.LoadBuiltinModelsConfig(context.Background(), db, config.ConfigDir()); err != nil {
			logger.Warnf(context.Background(), "Load builtin models config failed: %v", err)
		}
	} else {
		logger.Infof(context.Background(), "Database initialization is disabled (AUTO_INIT_DB=false)")
	}

	return db, nil
}

// initFileService initializes file storage service
// Creates the appropriate file storage service based on configuration
// Supports multiple storage backends (MinIO, COS, local filesystem)
// Parameters:
//   - cfg: Application configuration
//
// Returns:
//   - Configured file service implementation
//   - Error if initialization fails
func initFileService(cfg *config.Config, catalog interfaces.ResourceCatalog) (interfaces.FileService, error) {
	inner, err := initRawFileService(cfg)
	if err != nil {
		return nil, err
	}
	if _, dummy := inner.(*file.DummyFileService); dummy {
		return file.NewResourceCatalogFileService(inner, catalog), nil
	}
	return file.NewGlobalResourceCatalogFileService(inner, catalog), nil
}

func initRawFileService(_ *config.Config) (interfaces.FileService, error) {
	storageType := strings.TrimSpace(os.Getenv("STORAGE_TYPE"))
	if storageType == "" {
		storageType = "local"
	}
	switch storageType {
	case "minio":
		if os.Getenv("MINIO_ENDPOINT") == "" ||
			os.Getenv("MINIO_ACCESS_KEY_ID") == "" ||
			os.Getenv("MINIO_SECRET_ACCESS_KEY") == "" ||
			os.Getenv("MINIO_BUCKET_NAME") == "" {
			return nil, fmt.Errorf("missing MinIO configuration")
		}
		return file.NewMinioFileService(
			os.Getenv("MINIO_ENDPOINT"),
			os.Getenv("MINIO_ACCESS_KEY_ID"),
			os.Getenv("MINIO_SECRET_ACCESS_KEY"),
			os.Getenv("MINIO_BUCKET_NAME"),
			strings.EqualFold(os.Getenv("MINIO_USE_SSL"), "true"),
		)
	case "cos":
		if os.Getenv("COS_BUCKET_NAME") == "" ||
			os.Getenv("COS_REGION") == "" ||
			os.Getenv("COS_SECRET_ID") == "" ||
			os.Getenv("COS_SECRET_KEY") == "" ||
			os.Getenv("COS_PATH_PREFIX") == "" {
			return nil, fmt.Errorf("missing COS configuration")
		}
		return file.NewCosFileServiceWithTempBucket(
			os.Getenv("COS_BUCKET_NAME"),
			os.Getenv("COS_REGION"),
			os.Getenv("COS_SECRET_ID"),
			os.Getenv("COS_SECRET_KEY"),
			os.Getenv("COS_PATH_PREFIX"),
			os.Getenv("COS_TEMP_BUCKET_NAME"),
			os.Getenv("COS_TEMP_REGION"),
		)
	case "tos":
		if os.Getenv("TOS_ENDPOINT") == "" ||
			os.Getenv("TOS_REGION") == "" ||
			os.Getenv("TOS_ACCESS_KEY") == "" ||
			os.Getenv("TOS_SECRET_KEY") == "" ||
			os.Getenv("TOS_BUCKET_NAME") == "" {
			return nil, fmt.Errorf("missing TOS configuration")
		}
		return file.NewTosFileServiceWithTempBucket(
			os.Getenv("TOS_ENDPOINT"),
			os.Getenv("TOS_REGION"),
			os.Getenv("TOS_ACCESS_KEY"),
			os.Getenv("TOS_SECRET_KEY"),
			os.Getenv("TOS_BUCKET_NAME"),
			os.Getenv("TOS_PATH_PREFIX"),
			os.Getenv("TOS_TEMP_BUCKET_NAME"), // 可选：临时桶名称（桶需配置生命周期规则自动过期）
			os.Getenv("TOS_TEMP_REGION"),      // 可选：临时桶 region，默认与主桶相同
		)
	case "s3":
		accessKey, secretKey := os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY")
		if os.Getenv("S3_REGION") == "" ||
			os.Getenv("S3_BUCKET_NAME") == "" ||
			(accessKey == "") != (secretKey == "") {
			return nil, fmt.Errorf("missing S3 configuration")
		}
		pathPrefix := os.Getenv("S3_PATH_PREFIX")
		if pathPrefix == "" {
			pathPrefix = "wekbgo/"
		}
		return file.NewS3FileService(
			os.Getenv("S3_ENDPOINT"),
			accessKey,
			secretKey,
			os.Getenv("S3_BUCKET_NAME"),
			os.Getenv("S3_REGION"),
			pathPrefix,
		)
	case "obs":
		if os.Getenv("OBS_ENDPOINT") == "" ||
			os.Getenv("OBS_ACCESS_KEY") == "" ||
			os.Getenv("OBS_SECRET_KEY") == "" ||
			os.Getenv("OBS_BUCKET_NAME") == "" {
			return nil, fmt.Errorf("missing OBS configuration")
		}
		obsRegion := os.Getenv("OBS_REGION")
		obsPathPrefix := os.Getenv("OBS_PATH_PREFIX")
		if obsPathPrefix == "" {
			obsPathPrefix = "wekbgo/"
		}
		return file.NewObsFileService(
			os.Getenv("OBS_ENDPOINT"),
			obsRegion,
			os.Getenv("OBS_ACCESS_KEY"),
			os.Getenv("OBS_SECRET_KEY"),
			os.Getenv("OBS_BUCKET_NAME"),
			obsPathPrefix,
		)
	case "oss":
		if os.Getenv("OSS_ENDPOINT") == "" ||
			os.Getenv("OSS_REGION") == "" ||
			os.Getenv("OSS_ACCESS_KEY") == "" ||
			os.Getenv("OSS_SECRET_KEY") == "" ||
			os.Getenv("OSS_BUCKET_NAME") == "" {
			return nil, fmt.Errorf("missing OSS configuration")
		}
		pathPrefix := os.Getenv("OSS_PATH_PREFIX")
		if pathPrefix == "" {
			pathPrefix = "wekbgo/"
		}
		return file.NewOssFileServiceWithTempBucket(
			os.Getenv("OSS_ENDPOINT"),
			os.Getenv("OSS_REGION"),
			os.Getenv("OSS_ACCESS_KEY"),
			os.Getenv("OSS_SECRET_KEY"),
			os.Getenv("OSS_BUCKET_NAME"),
			pathPrefix,
			os.Getenv("OSS_TEMP_BUCKET_NAME"),
			os.Getenv("OSS_TEMP_REGION"),
		)
	case "local":
		baseDir := os.Getenv("LOCAL_STORAGE_BASE_DIR")
		if baseDir == "" {
			baseDir = "/data/files"
		}
		externalURL := strings.TrimSpace(os.Getenv("APP_EXTERNAL_URL"))
		return file.NewLocalFileService(baseDir, externalURL), nil
	case "dummy":
		return file.NewDummyFileService(), nil
	default:
		return nil, fmt.Errorf("unsupported storage type: %s", storageType)
	}
}

// Environment and persisted stores use the same factory. Only the former
// participate in default engine selection.
func initRetrieveEngineRegistry(
	db *gorm.DB, storeRepo interfaces.VectorStoreRepository, engineFactory interfaces.EngineFactory,
) (interfaces.RetrieveEngineRegistry, error) {
	// storeRepo and engineFactory let the registry rebuild a store engine that
	// is absent from this process, which happens when startup skipped it after
	// a construction failure or when another instance registered it.
	registry := retriever.NewRetrieveEngineRegistry(storeRepo, engineFactory)
	retrieveDriver := strings.Split(os.Getenv("RETRIEVE_DRIVER"), ",")
	log := logger.GetLogger(context.Background())

	if slices.Contains(retrieveDriver, "postgres") {
		postgresRepo := postgresRepo.NewPostgresRetrieveEngineRepository(db)
		if err := registry.Register(
			retriever.NewKVHybridRetrieveEngine(postgresRepo, types.PostgresRetrieverEngineType),
		); err != nil {
			log.Errorf("Register postgres retrieve engine failed: %v", err)
		} else {
			log.Infof("Register postgres retrieve engine success")
		}
	}
	if slices.Contains(retrieveDriver, "sqlite") {
		sqliteRepo, err := sqliteRetrieverRepo.NewSQLiteRetrieveEngineRepository(db, autoInitDatabase())
		if err != nil {
			return nil, err
		}
		if err := registry.Register(
			retriever.NewKVHybridRetrieveEngine(sqliteRepo, types.SQLiteRetrieverEngineType),
		); err != nil {
			log.Errorf("Register sqlite retrieve engine failed: %v", err)
		} else {
			log.Infof("Register sqlite retrieve engine success")
		}
	}
	for _, store := range types.BuildEnvVectorStores(os.Getenv("RETRIEVE_DRIVER"), os.Getenv) {
		if store.EngineType == types.PostgresRetrieverEngineType || store.EngineType == types.SQLiteRetrieverEngineType {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), retriever.EngineBuildTimeout)
		svc, err := engineFactory(ctx, store)
		cancel()
		if err != nil {
			log.Errorf("Initialize retrieval engine %s: %v", store.ID, err)
			continue
		}
		if err := registry.Register(svc); err != nil {
			log.Errorf("Register retrieval engine %s: %v", store.ID, err)
		}
	}
	loadDBStoresIntoRegistry(registry, db)
	return registry, nil
}

func loadDBStoresIntoRegistry(registry interfaces.RetrieveEngineRegistry, db *gorm.DB) {
	ctx := context.Background()
	var ids []string
	if err := db.Model(&types.VectorStore{}).Pluck("id", &ids).Error; err != nil {
		logger.Warnf(ctx, "Failed to list retrieval instances: %v", err)
		return
	}
	for _, id := range ids {
		if _, err := registry.GetOrLoadByStoreID(ctx, id); err != nil {
			logger.Warnf(ctx, "Failed to load retrieval instance %s: %v", id, err)
		}
	}
}

// initAntsPool initializes the goroutine pool
// Creates a managed goroutine pool for concurrent task execution
// Parameters:
//   - cfg: Application configuration
//
// Returns:
//   - Configured goroutine pool
//   - Error if initialization fails
func initAntsPool(cfg *config.Config) (*ants.Pool, error) {
	// Default to 5 if not specified in config
	poolSize := os.Getenv("CONCURRENCY_POOL_SIZE")
	if poolSize == "" {
		poolSize = "5"
	}
	poolSizeInt, err := strconv.Atoi(poolSize)
	if err != nil {
		return nil, err
	}
	// Set up the pool with pre-allocation for better performance
	return ants.NewPool(poolSizeInt, ants.WithPreAlloc(true))
}

// registerPoolCleanup registers the goroutine pool for cleanup
// Ensures proper cleanup of the goroutine pool when application shuts down
// Parameters:
//   - pool: Goroutine pool
//   - cleaner: Resource cleaner
func registerPoolCleanup(pool *ants.Pool, cleaner interfaces.ResourceCleaner) {
	cleaner.RegisterWithName("AntsPool", func() error {
		pool.Release()
		return nil
	})
}

// registerLangfuseCleanup ensures buffered Langfuse events are flushed on
// shutdown. A 5-second timeout matches other external-service cleanups and
// balances data durability against a slow remote endpoint holding up exit.
func registerLangfuseCleanup(mgr *langfuse.Manager, cleaner interfaces.ResourceCleaner) {
	if mgr == nil {
		return
	}
	cleaner.RegisterWithName("Langfuse", func() error {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return mgr.Shutdown(ctx)
	})
}

// initDocReaderClient initializes the DocumentReader client (lightweight API).
func initDocReaderClient(cleaner interfaces.ResourceCleaner) (interfaces.DocumentReader, error) {
	addr, transport, err := docparser.NormalizeReaderAddress(os.Getenv("DOCREADER_ADDR"), os.Getenv("DOCREADER_TRANSPORT"))
	if err != nil {
		return nil, err
	}
	var reader interfaces.DocumentReader
	if transport == "grpc" {
		reader, err = docparser.NewGRPCDocumentReader(addr)
	} else {
		reader, err = docparser.NewHTTPReaderForTransport(addr, transport)
	}
	if err != nil {
		return nil, err
	}
	cleaner.RegisterWithName("DocReader", reader.Close)
	return reader, nil
}

func initNeo4jClient(cleaner interfaces.ResourceCleaner) (neo4j.Driver, error) {
	ctx := context.Background()
	if strings.ToLower(os.Getenv("NEO4J_ENABLE")) != "true" {
		logger.Debugf(ctx, "NOT SUPPORT RETRIEVE GRAPH")
		return nil, nil
	}
	uri := os.Getenv("NEO4J_URI")
	username := os.Getenv("NEO4J_USERNAME")
	password := os.Getenv("NEO4J_PASSWORD")

	// Retry configuration
	maxRetries := 30                 // Max retry attempts
	retryInterval := 2 * time.Second // Wait between retries

	var driver neo4j.Driver
	var err error

	for attempt := 1; attempt <= maxRetries; attempt++ {
		driver, err = neo4j.NewDriver(uri, neo4j.BasicAuth(username, password, ""))
		if err != nil {
			logger.Warnf(ctx, "Failed to create Neo4j driver (attempt %d/%d): %v", attempt, maxRetries, err)
			time.Sleep(retryInterval)
			continue
		}

		err = driver.VerifyAuthentication(ctx, nil)
		if err == nil {
			probe, cancel := context.WithTimeout(ctx, 10*time.Second)
			capabilities, probeErr := neo4j.ExecuteQuery(probe, driver, `SHOW PROCEDURES YIELD name WHERE name IN ['apoc.merge.node','apoc.merge.relationship','apoc.periodic.iterate'] RETURN name`, nil, neo4j.EagerResultTransformer)
			if probeErr == nil && len(capabilities.Records) == 3 {
				_, probeErr = neo4j.ExecuteQuery(probe, driver, "RETURN apoc.coll.union([1],[2])", nil, neo4j.EagerResultTransformer)
			} else if probeErr == nil {
				probeErr = errors.New("required APOC procedures are unavailable")
			}
			cancel()
			if probeErr != nil {
				_ = driver.Close(ctx)
				return nil, fmt.Errorf("Neo4j graph capability check: %w", probeErr)
			}
			cleaner.RegisterWithName("Neo4j", func() error {
				closeCtx, done := context.WithTimeout(context.Background(), cleanupStepTimeout)
				defer done()
				return driver.Close(closeCtx)
			})
			if attempt > 1 {
				logger.Infof(ctx, "Successfully connected to Neo4j after %d attempts", attempt)
			}
			return driver, nil
		}

		logger.Warnf(ctx, "Failed to verify Neo4j authentication (attempt %d/%d): %v", attempt, maxRetries, err)
		driver.Close(ctx)
		time.Sleep(retryInterval)
	}

	return nil, fmt.Errorf("failed to connect to Neo4j after %d attempts: %w", maxRetries, err)
}

// initConnectorRegistry creates and populates the connector registry with all available connectors.
// Aggregates registration errors via errors.Join so a misconfigured or duplicated connector fails
// container initialization loudly instead of silently disabling the feature at runtime.
func initConnectorRegistry() (*datasource.ConnectorRegistry, error) {
	registry := datasource.NewConnectorRegistry()

	var errs error
	if err := registry.Register(wiki.NewConnector(core.RegionFeishu)); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register feishu connector: %w", err))
	}
	// Lark is Feishu's international cloud: same connector, different host/tenant.
	if err := registry.Register(wiki.NewConnector(core.RegionLark)); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register lark connector: %w", err))
	}
	// Feishu/Lark Drive (云盘) mode: different connector type so the registry
	// dispatches to the Drive connector. Shares core.Client/Region/export logic
	// with the wiki connector. See 飞书云盘数据源设计.md / ADR-0001.
	if err := registry.Register(drive.NewDriveConnector(core.RegionFeishuDrive)); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register feishu_drive connector: %w", err))
	}
	if err := registry.Register(drive.NewDriveConnector(core.RegionLarkDrive)); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register lark_drive connector: %w", err))
	}
	if err := registry.Register(notionConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register notion connector: %w", err))
	}
	if err := registry.Register(confluenceConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register confluence connector: %w", err))
	}
	if err := registry.Register(yuqueConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register yuque connector: %w", err))
	}
	if err := registry.Register(dingtalkConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register dingtalk connector: %w", err))
	}
	if err := registry.Register(imaConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register ima connector: %w", err))
	}
	if err := registry.Register(rssConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register rss connector: %w", err))
	}
	if err := registry.Register(gitlabConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register gitlab connector: %w", err))
	}
	if err := registry.Register(wecomdrive.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register wecom_drive connector: %w", err))
	}
	if err := registry.Register(seafileConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register seafile connector: %w", err))
	}
	if err := registry.Register(nextcloudConnector.NewConnector()); err != nil {
		errs = errors.Join(errs, fmt.Errorf("register nextcloud connector: %w", err))
	}

	// Future connectors will be registered here:
	// if err := registry.Register(githubConnector.NewConnector()); err != nil { ... }

	if errs != nil {
		return nil, errs
	}
	return registry, nil
}

// startDataSourceScheduler starts the data source cron scheduler and registers cleanup.
func startDataSourceScheduler(scheduler *datasource.Scheduler, lifecycle *router.WorkerLifecycle, client *redis.Client) {
	scheduler.BindRedis(client)
	if err := scheduler.Start(context.Background()); err != nil {
		logger.Warnf(context.Background(), "[Container] data source scheduler start failed: %v", err)
	}

	lifecycle.RegisterScheduler(scheduler.BeginStop)
}

// startHousekeepingService starts the knowledge housekeeping cron and registers
// cleanup. This is the safety net that recovers any knowledge stuck in
// "processing" past a configurable threshold (see HousekeepingService for
// rationale). Best-effort: a startup error is logged but does NOT abort the
// container — the rest of the system stays usable.
func startHousekeepingService(svc *service.HousekeepingService, lifecycle *router.WorkerLifecycle) {
	if svc == nil {
		return
	}
	if err := svc.Start(context.Background()); err != nil {
		logger.Warnf(context.Background(), "[Container] housekeeping start failed: %v", err)
	}
	lifecycle.RegisterScheduler(svc.BeginStop)
}

// startAuditLogRetention registers the purge sweep with other schedulers.
//
// retention_days <= 0 is the configured way to disable retention;
// the runner short-circuits Start() on that path so we don't need
// to gate the wiring here.
func startAuditLogRetention(
	runner *service.AuditLogRetentionRunner, lifecycle *router.WorkerLifecycle,
) {
	runner.Start(context.Background())
	lifecycle.RegisterScheduler(runner.BeginStop)
}

func startDocumentDetections(svc interfaces.KnowledgeService, lifecycle *router.WorkerLifecycle) {
	ctx, cancel := context.WithCancel(context.Background())
	var workers sync.WaitGroup
	workers.Go(func() {
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				svc.DispatchDocumentDetections(ctx)
			}
		}
	})
	workers.Go(func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				svc.MaintainDocumentVersions(ctx)
			}
		}
	})
	lifecycle.Register(cancel, workers.Wait)
}
