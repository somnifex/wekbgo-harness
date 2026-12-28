package service

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"   // MySQL driver for database/sql, used by Doris connection test
	_ "github.com/jackc/pgx/v5/stdlib" // pgx driver for database/sql
	"github.com/milvus-io/milvus/client/v2/milvusclient"
	"github.com/qdrant/go-client/qdrant"
	openSearchRepo "github.com/somnifex/wekbgo/internal/application/repository/retriever/opensearch"
	"github.com/somnifex/wekbgo/internal/errors"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/types"
	secutils "github.com/somnifex/wekbgo/internal/utils"
	"github.com/tencent/vectordatabase-sdk-go/tcvectordb"
	"github.com/weaviate/weaviate-go-client/v5/weaviate"
	wgrpc "github.com/weaviate/weaviate-go-client/v5/weaviate/grpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	health "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const connectionTestTimeout = 10 * time.Second

// TestConnection tests connectivity to a vector database.
// Returns the detected server version on success (e.g., "7.10.1"), empty string if unknown.
func (s *vectorStoreService) TestConnection(
	ctx context.Context,
	engineType types.RetrieverEngineType,
	config types.ConnectionConfig,
) (string, error) {
	switch engineType {
	case types.ElasticsearchRetrieverEngineType:
		return DetectElasticsearchVersion(ctx, config)
	case types.PostgresRetrieverEngineType:
		return testPostgresConnection(ctx, config)
	case types.QdrantRetrieverEngineType:
		return testQdrantConnection(ctx, config)
	case types.MilvusRetrieverEngineType:
		return testMilvusConnection(ctx, config)
	case types.TencentVectorDBRetrieverEngineType:
		return testTencentVectorDBConnection(ctx, config)
	case types.WeaviateRetrieverEngineType:
		return testWeaviateConnection(ctx, config)
	case types.DorisRetrieverEngineType:
		return testDorisConnection(ctx, config)
	case types.OpenSearchRetrieverEngineType:
		return testOpenSearchConnection(ctx, config)
	case types.SQLiteRetrieverEngineType:
		// SQLite is file-based, no remote connection to test
		return "", nil
	default:
		return "", errors.NewBadRequestError(
			fmt.Sprintf("connection test not supported for engine type: %s", engineType))
	}
}

func DetectElasticsearchVersion(ctx context.Context, config types.ConnectionConfig) (string, error) {
	// Use plain HTTP GET to the root endpoint instead of the go-elasticsearch SDK.
	// The v8 SDK's TypedClient performs a product check that rejects ES7 servers,
	// so we use a raw HTTP request to support both v7 and v8.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, config.Addr, nil)
	if err != nil {
		return "", errors.NewBadRequestError("failed to create elasticsearch request: invalid address")
	}
	if config.Username != "" {
		req.SetBasicAuth(config.Username, config.Password)
	}

	clientCfg := secutils.DefaultSSRFSafeHTTPClientConfig()
	clientCfg.Timeout = connectionTestTimeout
	client := secutils.NewSSRFSafeHTTPClient(clientCfg)
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		// A health probe must not follow redirects: a malicious or compromised
		// endpoint could return a 302 to an internal address, defeating the
		// SSRF check that only validated the original (user-supplied) Addr.
		return http.ErrUseLastResponse
	}
	resp, err := client.Do(req)
	if err != nil {
		logger.Warnf(ctx, "Elasticsearch connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to elasticsearch: connection refused or authentication failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		logger.Warnf(ctx, "Elasticsearch connection test returned status %d", resp.StatusCode)
		return "", errors.NewBadRequestError("failed to connect to elasticsearch: authentication failed or server error")
	}

	// Parse version from response: {"version": {"number": "7.10.1"}, ...}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return "", errors.NewBadRequestError("cannot read Elasticsearch version")
	}

	var esInfo struct {
		Version struct {
			Number string `json:"number"`
		} `json:"version"`
	}
	if json.Unmarshal(body, &esInfo) != nil || !(strings.HasPrefix(esInfo.Version.Number, "7.") || strings.HasPrefix(esInfo.Version.Number, "8.")) {
		return "", errors.NewBadRequestError("Elasticsearch 7.x or 8.x required")
	}

	return esInfo.Version.Number, nil
}

func testPostgresConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	if config.UseDefaultConnection {
		// Using the default app DB connection — always reachable if the app is running.
		// Cannot query version without a DB handle; return empty.
		return "", nil
	}

	db, err := sql.Open("pgx", config.Addr)
	if err != nil {
		return "", errors.NewBadRequestError("failed to create postgres connection: invalid configuration")
	}
	defer db.Close()

	if err := db.PingContext(testCtx); err != nil {
		logger.Warnf(ctx, "Postgres connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to postgres: connection refused or authentication failed")
	}

	// Detect version
	var version string
	if err := db.QueryRowContext(testCtx, "SHOW server_version").Scan(&version); err != nil {
		logger.Warnf(ctx, "Postgres version detection failed: %v", err)
		return "", nil // connected but version unknown
	}

	return version, nil
}

func testQdrantConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	port := config.Port
	if port == 0 {
		port = 6334
	}

	client, err := qdrant.NewClient(&qdrant.Config{
		Host:   config.Host,
		Port:   port,
		APIKey: config.APIKey,
		UseTLS: config.UseTLS,
		GrpcOptions: []grpc.DialOption{
			grpc.WithContextDialer(secutils.SSRFSafeGRPCDialer),
		},
	})
	if err != nil {
		return "", errors.NewBadRequestError("failed to create qdrant client: invalid configuration")
	}
	defer client.Close()

	result, err := client.HealthCheck(testCtx)
	if err != nil {
		logger.Warnf(ctx, "Qdrant connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to qdrant: connection refused or authentication failed")
	}

	return result.GetVersion(), nil
}

func testMilvusConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	// The same SDK handshake used by the runtime is needed here: a TCP dial can
	// succeed even when Milvus rejects the configured credentials or database.
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	addr := config.Addr
	if addr == "" {
		addr = "localhost:19530"
	}

	client, err := milvusclient.New(testCtx, &milvusclient.ClientConfig{
		Address:  addr,
		Username: config.Username,
		Password: config.Password,
		DBName:   config.Database,
		DialOptions: []grpc.DialOption{
			grpc.WithContextDialer(secutils.SSRFSafeGRPCDialer),
		},
	})
	if err != nil {
		logger.Warnf(ctx, "Milvus connection test failed (gRPC status: %s)", status.Code(err))
		switch status.Code(err) {
		case codes.Unauthenticated:
			return "", errors.NewBadRequestError(
				"failed to connect to milvus: authentication failed; check username and password",
			)
		case codes.PermissionDenied:
			return "", errors.NewBadRequestError("failed to connect to milvus: permission denied; check user access")
		case codes.NotFound:
			return "", errors.NewBadRequestError("failed to connect to milvus: database not found; check database name")
		default:
			return "", errors.NewBadRequestError(
				"failed to connect to milvus: server unreachable or connection configuration invalid",
			)
		}
	}
	defer func() {
		if closeErr := client.Close(context.Background()); closeErr != nil {
			logger.Warnf(ctx, "Failed to close Milvus connection test client: %v", closeErr)
		}
	}()

	return "", nil
}

func testTencentVectorDBConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	client, err := tcvectordb.NewRpcClient(config.Addr, config.Username, config.APIKey, &tcvectordb.ClientOption{
		ReadConsistency: tcvectordb.EventualConsistency,
		Timeout:         connectionTestTimeout,
		Transport: &secutils.SSRFValidatingRoundTripper{
			Base: secutils.NewSSRFSafeTransport(secutils.DefaultSSRFSafeHTTPClientConfig()),
		},
	})
	if err != nil {
		logger.Warnf(ctx, "Tencent VectorDB connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to tencent vectordb: connection refused or authentication failed")
	}
	defer client.Close()

	if _, err := client.ListDatabase(testCtx); err != nil {
		logger.Warnf(ctx, "Tencent VectorDB list database failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to tencent vectordb: authentication failed or server error")
	}
	return "", nil
}

func testWeaviateConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	_, version, err := OpenWeaviate(ctx, config, false)
	return version, err
}

// The SDK accepts a custom HTTP transport or AuthConfig. The headers option
// applies to both protocols and keeps the configured HTTP transport in use.
func OpenWeaviate(ctx context.Context, config types.ConnectionConfig, useGRPC bool) (*weaviate.Client, string, error) {
	ctx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()
	if config.Host == "" {
		config.Host = "weaviate:8080"
	}
	if config.GrpcAddress == "" {
		host, _, err := net.SplitHostPort(config.Host)
		if err != nil {
			host = config.Host
		}
		config.GrpcAddress = net.JoinHostPort(host, "50051")
	}
	if config.Scheme == "" {
		config.Scheme = "http"
	}
	if config.Scheme != "http" && config.Scheme != "https" {
		return nil, "", errors.NewValidationError("invalid Weaviate HTTP scheme")
	}
	if err := secutils.ValidateURLForSSRF(config.GrpcAddress); err != nil {
		return nil, "", errors.NewBadRequestError("invalid Weaviate gRPC address")
	}
	cfg := weaviate.Config{Host: config.Host, Scheme: config.Scheme, ConnectionClient: secutils.NewSSRFSafeHTTPClient(secutils.DefaultSSRFSafeHTTPClientConfig()), Headers: map[string]string{}}
	if config.APIKey != "" {
		cfg.Headers["Authorization"] = "Bearer " + config.APIKey
	}
	httpClient, err := weaviate.NewClient(cfg)
	if err != nil {
		return nil, "", errors.NewBadRequestError("invalid Weaviate HTTP configuration")
	}
	ready, err := httpClient.Misc().ReadyChecker().Do(ctx)
	if err != nil || !ready {
		return nil, "", errors.NewBadRequestError("Weaviate HTTP channel unavailable")
	}
	meta, err := httpClient.Misc().MetaGetter().Do(ctx)
	if err != nil || meta == nil {
		return nil, "", errors.NewBadRequestError("cannot read Weaviate metadata")
	}
	secure := config.Scheme == "https"
	creds := insecure.NewCredentials()
	if secure {
		creds = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	conn, err := grpc.NewClient(config.GrpcAddress, grpc.WithTransportCredentials(creds), grpc.WithContextDialer(secutils.SSRFSafeGRPCDialer))
	if err != nil {
		return nil, "", errors.NewBadRequestError("invalid Weaviate gRPC configuration")
	}
	defer conn.Close()
	if config.APIKey != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, "authorization", cfg.Headers["Authorization"])
	}
	state, err := health.NewHealthClient(conn).Check(ctx, &health.HealthCheckRequest{})
	if err != nil || state.GetStatus() != health.HealthCheckResponse_SERVING {
		return nil, "", errors.NewBadRequestError("Weaviate gRPC query channel unavailable")
	}
	if !useGRPC {
		return httpClient, meta.Version, nil
	}
	cfg.GrpcConfig = &wgrpc.Config{Host: config.GrpcAddress, Secured: secure}
	client, err := weaviate.NewClient(cfg)
	return client, meta.Version, err
}

// testDorisConnection 通过 MySQL 协议（database/sql + go-sql-driver）
// Ping Doris FE 并查询 @@version。
//
// Doris 的 @@version 形如 "5.7.99 Doris-4.1.0"——前半段是 MySQL 协议
// 兼容性表达式，"Doris-" 之后才是真实版本号。统一只返回 "4.1.0" 这类
// 裸版本号，与 Postgres/ES 路径的格式保持一致。
func testDorisConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()

	if config.Addr == "" {
		return "", errors.NewBadRequestError("failed to create doris connection: addr is required")
	}

	// Database 不强制要求；Ping 时无明确库则用 information_schema（任何 MySQL 兼容服务都有）。
	database := config.Database
	if database == "" {
		database = "information_schema"
	}

	// 用 mysql.Config.FormatDSN() 构造 DSN，避免用户名/密码中 `@` `:` `/`
	// 等特殊字符破坏字面量拼接（fmt.Sprintf 会跑偏，参考 issue #1234 类问题）。
	cfg := mysql.NewConfig()
	cfg.User = config.Username
	cfg.Passwd = config.Password
	secutils.RegisterMySQLSSRFDialer()
	cfg.Net = secutils.MySQLSSRFNetwork
	cfg.Addr = config.Addr
	cfg.DBName = database
	cfg.Timeout = 5 * time.Second
	db, err := sql.Open("mysql", cfg.FormatDSN())
	if err != nil {
		return "", errors.NewBadRequestError("failed to create doris connection: invalid configuration")
	}
	defer db.Close()

	if err := db.PingContext(testCtx); err != nil {
		logger.Warnf(ctx, "Doris connection test failed: %v", err)
		return "", errors.NewBadRequestError("failed to connect to doris: connection refused or authentication failed")
	}

	var version string
	if err := CheckDorisBackends(testCtx, config); err != nil {
		return "", err
	}
	if err := db.QueryRowContext(testCtx, "SELECT @@version").Scan(&version); err != nil {
		logger.Warnf(ctx, "Doris version detection failed: %v", err)
		return "", nil
	}
	if i := strings.Index(version, "Doris-"); i >= 0 {
		return strings.TrimSpace(version[i+len("Doris-"):]), nil
	}
	return version, nil
}

// testOpenSearchConnection verifies the cluster is reachable, runs a
// supported OpenSearch version, and has the k-NN plugin installed. The driver
// owns the probe logic; a generic message is returned on failure so cluster
// internals are not surfaced to the API caller.
// CheckDorisBackends uses the FE health endpoint, which reports live BEs.
func CheckDorisBackends(ctx context.Context, config types.ConnectionConfig) error {
	host, port, err := net.SplitHostPort(config.Addr)
	mysqlPort, parseErr := strconv.Atoi(port)
	if config.HTTPPort == 0 {
		config.HTTPPort = 8030
	}
	if err != nil || parseErr != nil || host == "" || mysqlPort < 1 || mysqlPort > 65535 || mysqlPort == config.HTTPPort || config.HTTPPort < 1 || config.HTTPPort > 65535 {
		return errors.NewValidationError("invalid Doris FE ports")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+net.JoinHostPort(host, strconv.Itoa(config.HTTPPort))+"/api/health", nil)
	if err != nil {
		return errors.NewBadRequestError("invalid Doris FE endpoint")
	}
	req.SetBasicAuth(config.Username, config.Password)
	client := secutils.NewSSRFSafeHTTPClient(secutils.DefaultSSRFSafeHTTPClientConfig())
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := client.Do(req)
	if err != nil {
		return errors.NewBadRequestError("Doris FE HTTP unavailable")
	}
	defer resp.Body.Close()
	var result struct {
		Data struct {
			Online int `json:"online_backend_num"`
		} `json:"data"`
		Online int `json:"online_backend_num"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result) != nil || result.Data.Online+result.Online < 1 {
		return errors.NewBadRequestError("Doris requires at least one available BE")
	}
	return nil
}

func testOpenSearchConnection(ctx context.Context, config types.ConnectionConfig) (string, error) {
	if config.Addr == "" {
		return "", errors.NewBadRequestError("failed to create opensearch connection: addr is required")
	}
	testCtx, cancel := context.WithTimeout(ctx, connectionTestTimeout)
	defer cancel()
	if err := openSearchRepo.TestConnection(testCtx, &config); err != nil {
		logger.Warnf(ctx, "OpenSearch connection test failed: %v", err)
		return "", errors.NewBadRequestError(
			"failed to connect to opensearch: check address, credentials, version (>= 2.4), and that the k-NN plugin is installed")
	}
	// Version is detected during the probe but not surfaced here; lazy index
	// creation re-validates on first use.
	return "", nil
}
