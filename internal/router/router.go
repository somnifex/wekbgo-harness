package router

import (
	"context"
	"os"
	"strings"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/somnifex/wekbgo/internal/application/access"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"go.uber.org/dig"
	"gorm.io/gorm"

	"github.com/somnifex/wekbgo/internal/config"
	"github.com/somnifex/wekbgo/internal/handler"
	"github.com/somnifex/wekbgo/internal/logger"
	"github.com/somnifex/wekbgo/internal/mcpserver"
	"github.com/somnifex/wekbgo/internal/middleware"
	"github.com/somnifex/wekbgo/internal/ratelimit"
	"github.com/somnifex/wekbgo/internal/tracing/langfuse"
	"github.com/somnifex/wekbgo/internal/types/interfaces"

	_ "github.com/somnifex/wekbgo/docs" // swagger docs
)

// RouterParams holds the dependencies required to construct the HTTP router.
type RouterParams struct {
	dig.In
	DB *gorm.DB

	Config           *config.Config
	UserService      interfaces.UserService
	KBService        interfaces.KnowledgeBaseService
	KnowledgeService interfaces.KnowledgeService
	ChunkService     interfaces.ChunkService
	ModelService     interfaces.ModelService

	KBHandler          *handler.KnowledgeBaseHandler
	GraphSearchHandler *handler.GraphSearchHandler
	KnowledgeHandler   *handler.KnowledgeHandler
	Settings           interfaces.SystemSettingRepository

	APIKeyService interfaces.APIKeyService

	AuditLogHandler        *handler.AuditLogHandler
	AuditLogService        interfaces.AuditLogService
	ChunkHandler           *handler.ChunkHandler
	ModelHandler           *handler.ModelHandler
	ModelChannelHandler    *handler.ModelChannelHandler
	AuthHandler            *handler.AuthHandler
	InitializationHandler  *handler.InitializationHandler
	SystemHandler          *handler.SystemHandler
	VectorStoreHandler     *handler.VectorStoreHandler
	StorageBackendHandler  *handler.StorageBackendHandler
	StorageBackendResolver interfaces.StorageBackendResolver
	ResourceCatalog        interfaces.ResourceCatalog
	FAQHandler             *handler.FAQHandler
	TagHandler             *handler.TagHandler
	UserFavoriteHandler    *handler.UserResourceFavoriteHandler

	MCPEndpointHandler           *handler.MCPEndpointHandler
	MCPEndpointService           interfaces.MCPEndpointService
	MCPServer                    *mcpserver.Server
	RedisClient                  *redis.Client
	ClosureLimiter               *ratelimit.Limiter
	DataSourceHandler            *handler.DataSourceHandler
	DataSourceCredentialsHandler *handler.DataSourceCredentialsHandler
	WikiPageHandler              *handler.WikiPageHandler
	IAMHandler                   *handler.IAMHandler
	ServiceAccountHandler        *handler.ServiceAccountHandler
}

// NewRouter creates and configures the Gin HTTP engine.
func NewRouter(params RouterParams) *gin.Engine {
	r := gin.New()
	r.ContextWithFallback = true
	r.Use(middleware.MultipartFormCleanup())

	if err := r.SetTrustedProxies(trustedProxies()); err != nil {
		logger.Errorf(context.Background(), "[Router] failed to set trusted proxies: %v", err)
	}

	r.Use(cors.New(cors.Config{
		AllowOrigins: []string{"*"},
		AllowMethods: []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders: []string{
			"Origin", "Content-Type", "Accept", "Authorization", "X-API-Key", "X-Request-ID", "X-External-User-Token",
			"MCP-Protocol-Version", "Mcp-Method", "Mcp-Name", "Mcp-Session-Id", "Last-Event-ID",
		},
		ExposeHeaders:    []string{"Content-Length", "Access-Control-Allow-Origin", "Mcp-Session-Id"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	r.Use(middleware.RequestID())
	r.Use(middleware.Language())
	r.Use(middleware.Logger())
	r.Use(middleware.Recovery())
	r.Use(middleware.ErrorHandler())

	r.GET("/health", func(c *gin.Context) {
		c.JSON(200, gin.H{"status": "ok"})
	})

	if gin.Mode() != gin.ReleaseMode {
		r.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler,
			ginSwagger.DefaultModelsExpandDepth(-1),
			ginSwagger.DocExpansion("list"),
			ginSwagger.DeepLinking(true),
			ginSwagger.PersistAuthorization(true),
		))
	}

	if handler.Edition == "lite" || strings.TrimSpace(os.Getenv("WEKBGO_WEB_DIR")) != "" {
		serveFrontendStatic(r)
	}

	store := access.PermissionStore{DB: params.DB, AllowAllUsers: params.AuthHandler.AllowAllUsers}
	r.Use(permissionContext(store))
	RegisterMCPServerRoutes(r, params.MCPServer, params.MCPEndpointService)

	// Short-lived capability URLs for resource access
	serveResourceGrants(r, params.ResourceCatalog, params.StorageBackendResolver)

	// Global authentication middleware
	r.Use(middleware.Auth(params.UserService, params.APIKeyService, params.Settings))

	// File proxy and presigned URLs
	serveFilesWithResources(r, params.StorageBackendResolver, params.ResourceCatalog)
	servePresignedFiles(r, params.StorageBackendResolver)
	servePresignedPreview(r, params.StorageBackendResolver, params.ResourceCatalog)

	r.Use(langfuse.GinMiddleware())
	r.Use(middleware.AuditServiceProvider(params.AuditLogService))

	v1 := r.Group("/api/v1")
	{
		rbacGuards := newRBACGuards(
			params.KBService,
			params.KnowledgeService,
			params.ChunkService,
		)

		v1.Use(rbacGuards.apiKeyAuthorizer.Middleware())

		RegisterAuthRoutes(v1, params.AuthHandler, rbacGuards, params.ClosureLimiter)

		RegisterKnowledgeBaseRoutes(v1, params.KBHandler, rbacGuards)
		v1.GET("/knowledge-bases/:id/permissions", getPermissionSettings(store))
		v1.GET("/knowledge-bases/:id/permissions/users", permissionUsers(store))
		v1.PUT("/knowledge-bases/:id/permissions", permissionSettings(store))
		RegisterImageAttrRoutes(v1, params.KBHandler, rbacGuards)
		RegisterKnowledgeBaseActivityRoutes(v1, params.AuditLogHandler, rbacGuards)
		serveKBScopedFiles(
			v1,
			rbacGuards,

			params.StorageBackendResolver,
			params.ResourceCatalog,
		)
		RegisterKnowledgeTagRoutes(v1, params.TagHandler, rbacGuards)
		RegisterKnowledgeRoutes(v1, params.KnowledgeHandler, rbacGuards)
		RegisterGraphSearchRoutes(v1, params.GraphSearchHandler, rbacGuards)
		RegisterFAQRoutes(v1, params.FAQHandler, rbacGuards)
		RegisterChunkRoutes(v1, params.ChunkHandler, rbacGuards)
		RegisterWikiPageRoutes(v1, params.WikiPageHandler, rbacGuards)
		RegisterChunkerDebugRoutes(v1, rbacGuards)

		RegisterModelRoutes(v1, params.ModelHandler, params.ModelChannelHandler, rbacGuards)
		RegisterInitializationRoutes(v1, params.InitializationHandler, rbacGuards)
		params.SystemHandler.BindDeploymentCapabilities(deploymentCapabilitiesFromRouter(params))
		RegisterSystemRoutes(v1, params.SystemHandler, rbacGuards)
		RegisterSystemAdminRoutes(v1, params.SystemHandler, params.AuditLogHandler, rbacGuards)

		RegisterVectorStoreRoutes(v1, params.VectorStoreHandler, rbacGuards)
		RegisterStorageBackendRoutes(v1, params.StorageBackendHandler, rbacGuards)
		RegisterUserFavoriteRoutes(v1, params.UserFavoriteHandler, rbacGuards)
		RegisterMCPEndpointRoutes(v1, params.MCPEndpointHandler, rbacGuards)
		RegisterDataSourceRoutes(v1, params.DataSourceHandler, params.DataSourceCredentialsHandler, rbacGuards)
		RegisterIAMRoutes(v1, params.IAMHandler, params.ServiceAccountHandler, rbacGuards)

		rbacGuards.assertAPIKeyPoliciesMatchRoutes(r)
	}

	return r
}

func trustedProxies() []string {
	raw, ok := os.LookupEnv("WEKBGO_TRUSTED_PROXIES")
	if !ok {
		return []string{
			"127.0.0.0/8",
			"::1/128",
			"10.0.0.0/8",
			"172.16.0.0/12",
			"192.168.0.0/16",
			"fc00::/7",
		}
	}
	proxies := make([]string, 0)
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			proxies = append(proxies, p)
		}
	}
	return proxies
}
