package container

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	esv7 "github.com/elastic/go-elasticsearch/v7"
	"github.com/elastic/go-elasticsearch/v8"
	"github.com/go-sql-driver/mysql" // 通过 database/sql 注册 mysql 驱动给 Doris 使用
	"github.com/milvus-io/milvus/client/v2/milvusclient"
	"github.com/qdrant/go-client/qdrant"
	"github.com/somnifex/wekbgo/internal/application/service"
	"google.golang.org/grpc"
	"gorm.io/gorm"

	dorisRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/doris"
	elasticsearchRepoV7 "github.com/somnifex/wekbgo/internal/application/repository/retriever/elasticsearch/v7"
	elasticsearchRepoV8 "github.com/somnifex/wekbgo/internal/application/repository/retriever/elasticsearch/v8"
	milvusRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/milvus"
	openSearchRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/opensearch"
	postgresRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/postgres"
	qdrantRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/qdrant"
	sqliteRetrieverRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/sqlite"
	tencentVectorDBRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/tencentvectordb"
	weaviateRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/weaviate"
	"github.com/somnifex/wekbgo/internal/application/service/retriever"
	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/types"
	"github.com/somnifex/wekbgo/internal/types/interfaces"
	"github.com/somnifex/wekbgo/internal/utils"
	"github.com/tencent/vectordatabase-sdk-go/tcvectordb"
)

// NewEngineFactory returns an EngineFactory function closed over db, cfg, and
// an audit sink (built from the AuditLogService). Registered in dig and
// injected into VectorStoreService for dynamic registry updates. The
// EngineFactory type itself is unchanged — the audit sink is captured in the
// closure rather than added to the signature.
func NewEngineFactory(db *gorm.DB, cfg *config.Config, auditSvc interfaces.AuditLogService) interfaces.EngineFactory {
	sink := newAuditSinkAdapter(auditSvc)
	return func(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
		return createEngineServiceFromStore(ctx, store, db, cfg, sink)
	}
}

// createEngineServiceFromStore creates a RetrieveEngineService from a VectorStore's config.
// This is the DB store counterpart of the env-based initialization in initRetrieveEngineRegistry.
// auditSink may be nil (audit becomes a no-op).
func createEngineServiceFromStore(
	ctx context.Context,
	store types.VectorStore,
	db *gorm.DB,
	cfg *config.Config,
	auditSink openSearchRepo.AuditSink,
) (interfaces.RetrieveEngineService, error) {
	if err := prepareStore(&store); err != nil {
		return nil, err
	}
	if err := validateRuntimeVectorStoreAddresses(store); err != nil {
		return nil, err
	}
	switch store.EngineType {
	case types.PostgresRetrieverEngineType:
		return createPostgresEngine(store, db)
	case types.ElasticsearchRetrieverEngineType:
		return createElasticsearchEngine(ctx, store, cfg)
	case types.QdrantRetrieverEngineType:
		return createQdrantEngine(ctx, store)
	case types.MilvusRetrieverEngineType:
		return createMilvusEngine(ctx, store)
	case types.WeaviateRetrieverEngineType:
		return createWeaviateEngine(ctx, store)
	case types.DorisRetrieverEngineType:
		return createDorisEngine(ctx, store)
	case types.SQLiteRetrieverEngineType:
		return createSQLiteEngine(store, db)
	case types.TencentVectorDBRetrieverEngineType:
		return createTencentVectorDBEngine(ctx, store)
	case types.OpenSearchRetrieverEngineType:
		return createOpenSearchEngine(ctx, store, auditSink)
	default:
		return nil, fmt.Errorf("unsupported engine type: %s", store.EngineType)
	}
}

// managedEngine owns only connections created for this instance.
type managedEngine struct {
	interfaces.RetrieveEngineService
	close func() error
}

func (e *managedEngine) Close() error { return e.close() }

// Explicitly fill in defaults before handing the store to a repository. A
// persisted instance must never inherit an environment instance's target.
func prepareStore(store *types.VectorStore) error {
	cc, ic := &store.ConnectionConfig, &store.IndexConfig
	if err := types.ValidateIndexConfig(*ic); err != nil {
		return err
	}
	name := ic.GetIndexNameOrDefault(store.EngineType)
	switch store.EngineType {
	case types.ElasticsearchRetrieverEngineType:
		ic.IndexName = name
	case types.OpenSearchRetrieverEngineType:
		if ic.IndexName == "" {
			ic.IndexName = "wekbgo"
		}
	case types.QdrantRetrieverEngineType:
		ic.CollectionPrefix = name
		if cc.Port < 0 || cc.Port > 65535 {
			return fmt.Errorf("invalid Qdrant gRPC port")
		}
		if err := utils.CheckSSRFWhitelistOnly(cc.Host); err != nil {
			return err
		}
	case types.WeaviateRetrieverEngineType:
		ic.CollectionPrefix = name
		if cc.Host == "" {
			cc.Host = "weaviate:8080"
		}
	case types.DorisRetrieverEngineType:
		ic.CollectionPrefix = name
		if types.IsEnvStoreID(store.ID) {
			if cc.Database == "" {
				cc.Database = "wekbgo"
			}
			if cc.Username == "" {
				cc.Username = "root"
			}
			if cc.Addr == "" {
				cc.Addr = "doris-fe:9030"
			}
		}
	case types.MilvusRetrieverEngineType:
		ic.CollectionName = name
		if cc.Addr == "" {
			cc.Addr = "localhost:19530"
		}
		host, _, err := net.SplitHostPort(cc.Addr)
		if err != nil {
			host = cc.Addr
		}
		if err := utils.CheckSSRFWhitelistOnly(host); err != nil {
			return err
		}
	case types.TencentVectorDBRetrieverEngineType:
		if cc.Database == "" {
			cc.Database = "wekbgo"
		}
		if cc.Addr == "" || cc.Username == "" || cc.APIKey == "" {
			return fmt.Errorf("incomplete Tencent VectorDB connection configuration")
		}
		// The environment collection is a base name. Explicitly named managed
		// collections keep their original unsuffixed name.
		ic.CollectionPrefix = name
		if types.IsEnvStoreID(store.ID) {
			ic.CollectionName = ""
		}
	}
	return nil
}

// Validate imported and stored rows even if they predate the management API.
func validateRuntimeVectorStoreAddresses(store types.VectorStore) error {
	cc := store.ConnectionConfig
	check := func(label, endpoint string) error {
		endpoint = strings.TrimSpace(endpoint)
		if endpoint == "" {
			return nil
		}
		if err := utils.ValidateURLForSSRF(endpoint); err != nil {
			return fmt.Errorf("%s failed SSRF validation: %w", label, err)
		}
		return nil
	}

	switch store.EngineType {
	case types.PostgresRetrieverEngineType, types.SQLiteRetrieverEngineType:
		return nil
	case types.ElasticsearchRetrieverEngineType,
		types.OpenSearchRetrieverEngineType,
		types.MilvusRetrieverEngineType,
		types.TencentVectorDBRetrieverEngineType,
		types.DorisRetrieverEngineType:
		return check("vector store address", cc.Addr)
	case types.QdrantRetrieverEngineType:
		endpoint := cc.Host
		if endpoint != "" && cc.Port != 0 {
			endpoint = net.JoinHostPort(strings.Trim(cc.Host, "[]"), strconv.Itoa(cc.Port))
		}
		return check("qdrant address", endpoint)
	case types.WeaviateRetrieverEngineType:
		if err := check("weaviate HTTP address", cc.Host); err != nil {
			return err
		}
		return check("weaviate gRPC address", cc.GrpcAddress)
	default:
		return fmt.Errorf("vector store engine %q has no SSRF address policy", store.EngineType)
	}
}

// createOpenSearchEngine builds an OpenSearch k-NN retrieve engine. Mirrors
// createElasticsearchV8Engine but uses the driver's TLS-hardened client
// constructor and injects the audit sink. NewRepository probes the cluster
// (version + k-NN plugin), so an unreachable cluster fails here at
// registration rather than on first query.
func createOpenSearchEngine(
	ctx context.Context, store types.VectorStore, auditSink openSearchRepo.AuditSink,
) (interfaces.RetrieveEngineService, error) {
	client, err := openSearchRepo.NewOpenSearchClient(&store.ConnectionConfig)
	if err != nil {
		return nil, fmt.Errorf("create opensearch client: %w", err)
	}
	// Env stores share the cluster without a per-store index prefix; DB stores
	// fold their (>=16-char) ID into the index name. NewRepository enforces the
	// length rule, so map env-store IDs to "".
	storeID := store.ID
	if types.IsEnvStoreID(storeID) {
		storeID = ""
	}
	repo, err := openSearchRepo.NewRepository(ctx, client, storeID, &store.IndexConfig,
		openSearchRepo.WithAuditSink(auditSink))
	if err != nil {
		return nil, fmt.Errorf("create opensearch repository: %w", err)
	}
	return retriever.NewKVHybridRetrieveEngine(repo, types.OpenSearchRetrieverEngineType), nil
}

func createPostgresEngine(store types.VectorStore, db *gorm.DB) (interfaces.RetrieveEngineService, error) {
	if store.ConnectionConfig.UseDefaultConnection {
		repo := postgresRepo.NewPostgresRetrieveEngineRepository(db)
		return retriever.NewKVHybridRetrieveEngine(repo, types.PostgresRetrieverEngineType), nil
	}
	// Phase 1: only UseDefaultConnection is supported.
	// Custom connections require connection pool management and migration handling.
	return nil, fmt.Errorf("custom postgres connections not yet supported; use use_default_connection=true")
}

func createSQLiteEngine(_ types.VectorStore, db *gorm.DB) (interfaces.RetrieveEngineService, error) {
	repo, err := sqliteRetrieverRepo.NewSQLiteRetrieveEngineRepository(db, autoInitDatabase())
	if err != nil {
		return nil, err
	}
	return retriever.NewKVHybridRetrieveEngine(repo, types.SQLiteRetrieverEngineType), nil
}

func createElasticsearchEngine(ctx context.Context, store types.VectorStore, cfg *config.Config) (interfaces.RetrieveEngineService, error) {
	version, err := service.DetectElasticsearchVersion(ctx, store.ConnectionConfig)
	if err != nil {
		return nil, err
	}
	expected := store.ConnectionConfig.Version
	if store.ID == "__env_elasticsearch_v7__" {
		expected = "7."
	} else if store.ID == "__env_elasticsearch_v8__" {
		expected = "8."
	}
	if expected != "" && isESv7(expected) != isESv7(version) {
		return nil, fmt.Errorf("Elasticsearch version mismatch: detected %s", version)
	}
	if isESv7(version) {
		return createElasticsearchV7Engine(ctx, store, cfg)
	}
	return createElasticsearchV8Engine(ctx, store, cfg)
}

// isESv7 checks if the detected ES version is 7.x.
func isESv7(version string) bool {
	return strings.HasPrefix(version, "7.")
}

func createElasticsearchV8Engine(ctx context.Context, store types.VectorStore, cfg *config.Config) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	if err := utils.ValidateURLForSSRF(cc.Addr); err != nil {
		return nil, fmt.Errorf("elasticsearch address failed SSRF validation: %w", err)
	}
	client, err := elasticsearch.NewTypedClient(elasticsearch.Config{
		Addresses: []string{cc.Addr},
		Username:  cc.Username,
		Password:  cc.Password,
		Transport: &utils.SSRFValidatingRoundTripper{
			Base: utils.NewSSRFSafeTransport(utils.DefaultSSRFSafeHTTPClientConfig()),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create elasticsearch v8 client: %w", err)
	}
	repo, err := elasticsearchRepoV8.NewElasticsearchEngineRepository(ctx, client, cfg, &store.IndexConfig)
	if err != nil {
		return nil, err
	}
	return retriever.NewKVHybridRetrieveEngine(repo, types.ElasticsearchRetrieverEngineType), nil
}

func createElasticsearchV7Engine(ctx context.Context, store types.VectorStore, cfg *config.Config) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	if err := utils.ValidateURLForSSRF(cc.Addr); err != nil {
		return nil, fmt.Errorf("elasticsearch address failed SSRF validation: %w", err)
	}
	client, err := esv7.NewClient(esv7.Config{
		Addresses: []string{cc.Addr},
		Username:  cc.Username,
		Password:  cc.Password,
		Transport: &utils.SSRFValidatingRoundTripper{
			Base: utils.NewSSRFSafeTransport(utils.DefaultSSRFSafeHTTPClientConfig()),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create elasticsearch v7 client: %w", err)
	}
	repo, err := elasticsearchRepoV7.NewElasticsearchEngineRepository(ctx, client, cfg, &store.IndexConfig)
	if err != nil {
		return nil, err
	}
	return retriever.NewKVHybridRetrieveEngine(repo, types.ElasticsearchRetrieverEngineType), nil
}

func createQdrantEngine(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	port := cc.Port
	if port == 0 {
		port = 6334
	}

	client, err := qdrant.NewClient(&qdrant.Config{
		Host:        cc.Host,
		Port:        port,
		APIKey:      cc.APIKey,
		UseTLS:      cc.UseTLS,
		GrpcOptions: []grpc.DialOption{grpc.WithContextDialer(utils.SSRFSafeGRPCDialer)},
	})
	if err != nil {
		return nil, fmt.Errorf("create qdrant client: %w", err)
	}
	if _, err := client.HealthCheck(ctx); err != nil {
		client.Close()
		return nil, fmt.Errorf("Qdrant gRPC health: %w", err)
	}
	repo := qdrantRepo.NewQdrantRetrieveEngineRepository(client, &store.IndexConfig)
	return &managedEngine{retriever.NewKVHybridRetrieveEngine(repo, types.QdrantRetrieverEngineType), client.Close}, nil
}

func createMilvusEngine(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	milvusCfg := buildMilvusClientConfig(store.ConnectionConfig)
	client, err := milvusclient.New(ctx, &milvusCfg)
	if err != nil {
		return nil, fmt.Errorf("create milvus client: %w", err)
	}
	repo := milvusRepo.NewMilvusRetrieveEngineRepository(client, &store.IndexConfig)
	return &managedEngine{retriever.NewKVHybridRetrieveEngine(repo, types.MilvusRetrieverEngineType), func() error { return client.Close(context.Background()) }}, nil
}

func buildMilvusClientConfig(cc types.ConnectionConfig) milvusclient.ClientConfig {
	addr := cc.Addr
	if addr == "" {
		addr = "localhost:19530"
	}

	milvusCfg := milvusclient.ClientConfig{
		Address: addr,
		DialOptions: []grpc.DialOption{
			grpc.WithTimeout(5 * time.Second),
			grpc.WithContextDialer(utils.SSRFSafeGRPCDialer),
		},
	}
	if cc.Username != "" {
		milvusCfg.Username = cc.Username
	}
	if cc.Password != "" {
		milvusCfg.Password = cc.Password
	}
	if cc.Database != "" {
		milvusCfg.DBName = cc.Database
	}
	return milvusCfg
}

func createWeaviateEngine(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	client, _, err := service.OpenWeaviate(ctx, store.ConnectionConfig, true)
	if err != nil {
		return nil, err
	}
	repo := weaviateRepo.NewWeaviateRetrieveEngineRepository(client, &store.IndexConfig)
	return retriever.NewKVHybridRetrieveEngine(repo, types.WeaviateRetrieverEngineType), nil
}

// createDorisEngine 创建 Apache Doris 检索引擎服务。
//
// Doris 同时使用两个端口：
//   - MySQL 协议（默认 9030）走 database/sql 做主链路读写；
//   - HTTP（默认 FE 8030）走 Stream Load 做 partial update。
//
// Addr 字段承担 host:9030 的 MySQL 端点；HTTPPort + Addr 的 host 部分组成 HTTP base URL。
func createDorisEngine(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	if cc.Addr == "" {
		return nil, fmt.Errorf("doris connection requires addr (host:port)")
	}
	if cc.Database == "" {
		return nil, fmt.Errorf("doris connection requires database")
	}

	mc := mysql.NewConfig()
	mc.User = cc.Username
	mc.Passwd = cc.Password
	utils.RegisterMySQLSSRFDialer()
	mc.Net = utils.MySQLSSRFNetwork
	mc.Addr = cc.Addr
	mc.DBName = cc.Database
	mc.Params = map[string]string{"charset": "utf8mb4"}
	mc.ParseTime = true
	mc.Loc = time.Local
	db, err := sql.Open("mysql", mc.FormatDSN())
	if err != nil {
		return nil, fmt.Errorf("create doris client: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := service.CheckDorisBackends(ctx, cc); err != nil {
		db.Close()
		return nil, err
	}
	db.SetMaxOpenConns(20)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(time.Hour)

	httpPort := cc.HTTPPort
	if httpPort <= 0 {
		httpPort = 8030
	}
	httpBase := "http://" + hostFromAddr(cc.Addr) + ":" + strconv.Itoa(httpPort)

	repo := dorisRepo.NewDorisRetrieveEngineRepository(
		db, httpBase, cc.Username, cc.Password, cc.Database, &store.IndexConfig,
	)
	return &managedEngine{retriever.NewKVHybridRetrieveEngine(repo, types.DorisRetrieverEngineType), db.Close}, nil
}

// hostFromAddr 从 "host:port" 中拆出 host 部分；Addr 没有冒号时整段当作 host。
func hostFromAddr(addr string) string {
	if i := strings.LastIndex(addr, ":"); i > 0 {
		return addr[:i]
	}
	return addr
}

func createTencentVectorDBEngine(ctx context.Context, store types.VectorStore) (interfaces.RetrieveEngineService, error) {
	cc := store.ConnectionConfig
	client, err := tcvectordb.NewRpcClient(cc.Addr, cc.Username, cc.APIKey, &tcvectordb.ClientOption{
		ReadConsistency: tcvectordb.EventualConsistency,
		Timeout:         10 * time.Second,
		Transport: &utils.SSRFValidatingRoundTripper{
			Base: utils.NewSSRFSafeTransport(utils.DefaultSSRFSafeHTTPClientConfig()),
		},
	})
	if err != nil {
		return nil, fmt.Errorf("create tencent vectordb client: %w", err)
	}
	if _, err := client.ListDatabase(ctx); err != nil {
		client.Close()
		return nil, err
	}
	repo := tencentVectorDBRepo.NewTencentVectorDBRetrieveEngineRepository(client, cc.Database, &store.IndexConfig)
	return &managedEngine{retriever.NewKVHybridRetrieveEngine(repo, types.TencentVectorDBRetrieverEngineType), func() error { client.Close(); return nil }}, nil
}
