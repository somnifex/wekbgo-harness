package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/somnifex/wekbgo/internal/handler"
	"github.com/somnifex/wekbgo/internal/middleware"
	"github.com/somnifex/wekbgo/internal/ratelimit"
	"github.com/somnifex/wekbgo/internal/types"
)

// RegisterAuthRoutes registers authentication routes
func RegisterAuthRoutes(r *gin.RouterGroup, handler *handler.AuthHandler, g *rbacGuards, limiter *ratelimit.Limiter) {
	r.POST("/auth/register", handler.Register)
	r.POST("/auth/login", handler.Login)
	r.POST("/auth/auto-setup", handler.AutoSetup)
	r.GET("/auth/config", handler.GetAuthConfig)
	r.GET("/auth/oidc/config", handler.GetOIDCConfig)
	r.GET("/auth/oidc/url", handler.GetOIDCAuthorizationURL)
	r.GET("/auth/oidc/callback", handler.OIDCRedirectCallback)
	// /auth/oidc/start：直连 302 跳转到 OIDC 提供方，供前端无法走 JS 拉取 URL 的场景直接发起登录
	r.GET("/auth/oidc/start", handler.OIDCStart)
	r.POST("/auth/refresh", handler.RefreshToken)
	r.GET("/auth/validate", handler.ValidateToken)
	r.POST("/auth/logout", handler.Logout)
	r.POST("/auth/me/close/verify", middleware.PublicAuthRateLimit(limiter), handler.VerifyClosure)
	r.POST("/auth/me/close", handler.CloseAccount)
	r.GET("/auth/me", handler.GetCurrentUser)
	r.PUT("/auth/me/preferences", handler.UpdateMyPreferences)
	r.POST("/auth/change-password", handler.ChangePassword)
}

// RegisterSystemRoutes registers system information routes
func RegisterSystemRoutes(
	r *gin.RouterGroup,
	handler *handler.SystemHandler,
	g *rbacGuards,
) {
	systemRoutes := g.apiKeyGroup(r.Group("/system"), apiKeyPlatform(types.APIKeyCapabilityManageVectorStores))
	{
		r.GET("/system/capabilities", handler.GetDeploymentCapabilities)
		systemRoutes.GET("/info", g.SystemAdmin(), handler.GetSystemInfo)
		systemRoutes.GET("/parser-engines", handler.ListParserEngines)
		systemRoutes.POST("/parser-engines/check", g.SystemAdmin(), handler.CheckParserEngines)
		systemRoutes.POST("/docreader/reconnect", g.SystemAdmin(), handler.ReconnectDocReader)
		systemRoutes.GET("/storage-engine-status", handler.GetStorageEngineStatus)
		systemRoutes.POST("/storage-engine-check", g.SystemAdmin(), handler.CheckStorageEngine)
	}
}

// RegisterSystemAdminRoutes registers system administration routes.
func RegisterSystemAdminRoutes(
	r *gin.RouterGroup,
	handler *handler.SystemHandler,
	auditLogHandler *handler.AuditLogHandler,
	g *rbacGuards,
) {
	// Apply SystemAdmin() at the group level — every route below inherits
	// the guard, so adding new endpoints can't accidentally drop the gate.
	keys := r.Group("/api-keys", g.SystemAdmin())
	keys.GET("", handler.ListAPIKeys)
	keys.POST("", handler.CreateAPIKey)
	keys.PUT("/:key_id", handler.UpdateAPIKey)
	keys.DELETE("/:key_id", handler.DeleteAPIKey)
	keys.GET("/:key_id/identity", handler.IdentityMapping)
	keys.PUT("/:key_id/identity", handler.IdentityMapping)
	myKeys := r.Group("/me/api-keys")
	myKeys.GET("", handler.ListMyAPIKeys)
	myKeys.POST("", handler.CreateMyAPIKey)
	myKeys.PUT("/:key_id", handler.UpdateMyAPIKey)
	myKeys.DELETE("/:key_id", handler.DeleteMyAPIKey)
	r.GET("/system/model-defaults", handler.GetModelDefaults)
	r.GET("/system/prompt-templates", handler.GetPromptTemplates)
	adminRoutes := r.Group("/system/admin", g.SystemAdmin())
	{
		// Catalog mutation is reserved to authenticated system-admin users.
		// API keys remain default-denied by the API-key gate.
		adminRoutes.PUT("/model-defaults", handler.UpdateModelDefaults)
		adminRoutes.GET("/parser-config", handler.GetParserConfig)
		adminRoutes.PUT("/parser-config", handler.UpdateParserConfig)
		adminRoutes.GET("/retrieval-config", handler.GetRetrievalConfig)
		adminRoutes.PUT("/retrieval-config", handler.UpdateRetrievalConfig)
		adminRoutes.GET("/model-catalog", handler.GetModelCatalog)
		adminRoutes.GET("/model-catalog/template", handler.DownloadModelCatalogTemplate)
		adminRoutes.POST("/model-catalog/preview", handler.PreviewModelCatalog)
		adminRoutes.PUT("/model-catalog", handler.PublishModelCatalog)

		// System administrator roles, user accounts and platform API keys.
		adminRoutes.POST("/promote", handler.PromoteUserToSystemAdmin)
		adminRoutes.POST("/revoke", handler.RevokeSystemAdmin)
		adminRoutes.GET("/list", handler.ListSystemAdmins)
		adminRoutes.GET("/users", handler.ListUsers)
		adminRoutes.POST("/users/status", handler.SetUserStatus)
		adminRoutes.POST("/users/reset-password", handler.ResetUserPassword)
		adminRoutes.POST("/users/create", handler.CreateSystemUser)
		adminRoutes.GET("/api-keys", handler.ListPlatformAPIKeys)
		adminRoutes.POST("/api-keys", handler.CreatePlatformAPIKey)
		adminRoutes.DELETE("/api-keys/:key_id", handler.DeletePlatformAPIKey)

		adminRoutes.GET("/settings-summary", handler.ListSystemSettingSummaries)

		// Storage usage and settings reads return their payloads directly for
		// the frontend HTTP interceptor.
		g.apiKeyRoute(adminRoutes, http.MethodGet, "/storage-usage",
			apiKeyPlatform(types.APIKeyCapabilitySystemSettingsRead, types.APIKeyCapabilitySystemSettingsManage),
			handler.GetStorageUsage)
		g.apiKeyRoute(adminRoutes, http.MethodGet, "/settings",
			apiKeyPlatform(types.APIKeyCapabilitySystemSettingsRead, types.APIKeyCapabilitySystemSettingsManage),
			handler.ListSystemSettings)
		g.apiKeyRoute(adminRoutes, http.MethodGet, "/settings/:key",
			apiKeyPlatform(types.APIKeyCapabilitySystemSettingsRead, types.APIKeyCapabilitySystemSettingsManage),
			handler.GetSystemSetting)
		g.apiKeyRoute(adminRoutes, http.MethodPut, "/settings/:key",
			apiKeyPlatform(types.APIKeyCapabilitySystemSettingsManage), handler.UpdateSystemSetting)
		g.apiKeyRoute(adminRoutes, http.MethodDelete, "/settings/:key",
			apiKeyPlatform(types.APIKeyCapabilitySystemSettingsManage), handler.ResetSystemSetting)

		// Runtime operations: live asynq queue depths, safe task projections,
		// and state-checked task actions for the SystemAdmin dashboard. Lite
		// mode returns available=false.
		g.apiKeyRoute(adminRoutes, http.MethodGet, "/runtime/queues",
			apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeRead, types.APIKeyCapabilitySystemRuntimeManage),
			handler.GetRuntimeQueues)
		// Document metadata requires a web administrator with per-library grants.
		adminRoutes.GET("/runtime/documents", handler.ListDocumentProgress)
		adminRoutes.GET("/runtime/documents/:knowledge_id", handler.GetDocumentProgress)
		adminRoutes.POST("/runtime/documents/wiki-start", handler.StartDocumentWiki)
		g.apiKeyRoute(adminRoutes, http.MethodGet, "/runtime/queues/:queue/tasks",
			apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeRead, types.APIKeyCapabilitySystemRuntimeManage),
			handler.ListRuntimeTasks)
		g.apiKeyRoute(adminRoutes, http.MethodPost, "/runtime/queues/:queue/tasks/:task_id/actions/:action",
			apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeManage), handler.MutateRuntimeTask)
		g.apiKeyRoute(adminRoutes, http.MethodDelete, "/runtime/queues/:queue/archived",
			apiKeyPlatform(types.APIKeyCapabilitySystemRuntimeManage), handler.PurgeArchivedRuntimeTasks)

		if auditLogHandler != nil {
			g.apiKeyRoute(adminRoutes, http.MethodGet, "/audit-log",
				apiKeyPlatform(types.APIKeyCapabilitySystemAuditRead), auditLogHandler.ListSystemAuditLog)
		}
	}
}

func RegisterUserFavoriteRoutes(r *gin.RouterGroup, h *handler.UserResourceFavoriteHandler, g *rbacGuards) {
	favs := r.Group("/user/favorites")
	{
		favs.GET("", h.ListFavorites)
		favs.POST("", h.AddFavorite)
		favs.DELETE("/:type/:id", h.RemoveFavorite)
	}
}
