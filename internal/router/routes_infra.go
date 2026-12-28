package router

import (
	"net/http"

	"github.com/somnifex/wekbgo/internal/types"

	"github.com/gin-gonic/gin"

	"github.com/somnifex/wekbgo/internal/handler"
)

// RegisterModelRoutes registers model management and credential endpoints.
func RegisterModelRoutes(
	r *gin.RouterGroup,
	handler *handler.ModelHandler,
	ch *handler.ModelChannelHandler,
	g *rbacGuards,
) {
	governance := r.Group("/model-governance", g.SystemAdmin())
	governance.GET("/policy", handler.ModelPolicy)
	governance.PUT("/policy", handler.UpdateModelPolicy)
	governance.GET("/usage", handler.ModelReport)
	models := g.apiKeyGroup(r.Group("/models"), apiKeyPlatform(types.APIKeyCapabilityManageModels))
	{
		models.GET("/providers", handler.ListModelProviders)
		models.GET("/providers/:provider", handler.GetModelProvider)
		models.GET("/catalog/resolve", handler.ResolveModelCatalog)
		models.POST("/catalog/resolve", handler.ResolveModelCatalog)
		models.POST("", g.SystemAdmin(), handler.CreateModel)
		models.GET("", handler.ListModels)
		models.POST("/:id/debug", g.SystemAdmin(), handler.DebugModel)
		models.POST("/:id/copy", g.SystemAdmin(), handler.CopyModel)
		models.GET("/:id", handler.GetModel)
		models.PUT("/:id", g.SystemAdmin(), handler.UpdateModel)
		models.PATCH("/:id", g.SystemAdmin(), handler.PatchModel)
		models.DELETE("/:id", g.SystemAdmin(), handler.DeleteModel)
	}
	channels := g.apiKeyGroup(r.Group("/model-channels", g.SystemAdmin()), apiKeyPlatform(types.APIKeyCapabilityManageModels))
	channels.GET("", ch.List)
	channels.GET("/:id", ch.Get)
	channels.POST("", ch.Create)
	channels.PUT("/:id", ch.Update)
	channels.DELETE("/:id", ch.Delete)
	channels.GET("/:id/models", ch.Models)
	channels.POST("/:id/models", ch.Batch)
	channels.POST("/:id/test", ch.Test)
	channels.PUT("/:id/credentials", ch.Credentials)
	channels.DELETE("/:id/credentials/:field", ch.ClearCredential)
}

// RegisterInitializationRoutes registers KB initialization and model testing endpoints.
func RegisterInitializationRoutes(r *gin.RouterGroup, handler *handler.InitializationHandler, g *rbacGuards) {
	g.apiKeyRoute(r, http.MethodGet, "/initialization/config/:kbId",
		apiKeyRetrieve(apiKeyPolicy()), g.KBAccessRead("kbId"), handler.GetCurrentConfigByKB)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/initialize/:kbId",
		apiKeyManageKnowledgeBases(apiKeyPolicy()), g.KBAccessWrite("kbId"), handler.InitializeByKB)
	g.apiKeyRoute(r, http.MethodPut, "/initialization/config/:kbId",
		apiKeyManageKnowledgeBases(apiKeyPolicy()), g.KBAccessWrite("kbId"), handler.UpdateKBConfig)

	g.apiKeyRoute(r, http.MethodPost, "/initialization/remote/check", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.CheckRemoteModel)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/embedding/test", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.TestEmbeddingModel)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/rerank/check", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.CheckRerankModel)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/asr/check", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.CheckASRModel)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/multimodal/test", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.TestMultimodalFunction)

	g.apiKeyRoute(r, http.MethodPost, "/initialization/extract/text-relation", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.ExtractTextRelations)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/extract/fabri-tag", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.FabriTag)
	g.apiKeyRoute(r, http.MethodPost, "/initialization/extract/fabri-text", apiKeyPlatform(types.APIKeyCapabilityManageModels), g.SystemAdmin(), handler.FabriText)
}

// RegisterVectorStoreRoutes registers CRUD routes for vector store configurations.
func RegisterVectorStoreRoutes(r *gin.RouterGroup, h *handler.VectorStoreHandler, g *rbacGuards) {
	stores := g.apiKeyGroup(r.Group("/vector-stores"), apiKeyPlatform(types.APIKeyCapabilityManageVectorStores))
	{
		stores.GET("/types", h.ListStoreTypes)
		stores.POST("/test", g.SystemAdmin(), h.TestStoreRaw)
		stores.POST("", g.SystemAdmin(), h.CreateStore)
		stores.GET("", h.ListStores)
		stores.GET("/:id", h.GetStore)
		stores.PUT("/:id", g.SystemAdmin(), h.UpdateStore)
		stores.DELETE("/:id", g.SystemAdmin(), h.DeleteStore)
		stores.POST("/:id/test", g.SystemAdmin(), h.TestStoreByID)
	}
}

// RegisterStorageBackendRoutes manages concrete object/file storage instances.
func RegisterStorageBackendRoutes(r *gin.RouterGroup, h *handler.StorageBackendHandler, g *rbacGuards) {
	r.GET("/storage-backends/options", h.Options)
	backends := g.apiKeyGroup(r.Group("/storage-backends", g.SystemAdmin()), apiKeyPlatform(types.APIKeyCapabilityManageStorageBackends))
	{
		backends.GET("/types", h.Types)
		backends.POST("/test", h.TestRaw)
		backends.POST("", h.Create)
		backends.GET("", h.List)
		backends.GET("/:id", h.Get)
		backends.PUT("/:id", h.Update)
		backends.DELETE("/:id", h.Delete)
		backends.POST("/:id/test", h.TestByID)
		backends.PUT("/:id/default", h.SetDefault)
	}
}

// RegisterDataSourceRoutes registers data source connector routes.
func RegisterDataSourceRoutes(
	r *gin.RouterGroup,
	handler *handler.DataSourceHandler,
	credHandler *handler.DataSourceCredentialsHandler,
	g *rbacGuards,
) {
	ds := g.apiKeyGroup(r.Group("/datasource"), apiKeyManageDataSources(apiKeyPolicy()))
	{
		ds.GET("/types", handler.GetAvailableConnectors)
		ds.POST("/validate-credentials", handler.ValidateCredentials)
		ds.POST("", handler.CreateDataSource)
		ds.GET("", handler.ListDataSources)
		ds.GET("/:id", handler.GetDataSource)
		ds.PUT("/:id", handler.UpdateDataSource)
		ds.PATCH("/:id/sync-settings", handler.PatchSyncSettings)
		ds.DELETE("/:id", handler.DeleteDataSource)
		ds.PUT("/:id/credentials", credHandler.Put)
		ds.DELETE("/:id/credentials/:field", credHandler.DeleteField)
		ds.POST("/:id/validate", handler.ValidateConnection)
		ds.GET("/:id/resources", handler.ListAvailableResources)
		ds.POST("/:id/resource-ancestors", handler.ResolveResourceAncestors)
		ds.POST("/:id/sync", handler.ManualSync)
		ds.POST("/:id/pause", handler.PauseDataSource)
		ds.POST("/:id/resume", handler.ResumeDataSource)
		ds.GET("/:id/logs", handler.GetSyncLogs)
		ds.GET("/logs/:log_id", handler.GetSyncLog)
	}
}
