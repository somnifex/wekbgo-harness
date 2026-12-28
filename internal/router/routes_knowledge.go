package router

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/somnifex/wekbgo/internal/handler"
)

func RegisterChunkerDebugRoutes(r *gin.RouterGroup, g *rbacGuards) {
	g.apiKeyRoute(r, http.MethodPost, "/chunker/preview", apiKeyRetrieve(apiKeyIngest(apiKeyPolicy())), handler.PreviewChunking)
}

// RegisterChunkRoutes 注册分块相关的路由
func RegisterChunkRoutes(r *gin.RouterGroup, handler *handler.ChunkHandler, g *rbacGuards) {
	// 分块路由组。Scoped API key 需要 ingest 能力写内容，retrieve 能力读内容；
	// 两者仍受 KB 白名单约束。
	chunks := g.apiKeyGroup(r.Group("/chunks"), apiKeyIngest(apiKeyPolicy()))
	chunkRead := chunks.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		chunkRead.GET("/:knowledge_id", g.KBAccessReadFromKnowledgeIDParam("knowledge_id"), handler.ListKnowledgeChunks)
		chunkRead.GET("/by-id/:id", g.KBAccessReadFromChunkIDParam("id"), handler.GetChunkByIDOnly)
		chunkRead.GET("/:knowledge_id/:id/revisions", g.KBAccessReadFromKnowledgeIDParam("knowledge_id"), handler.ListChunkRevisions)
		chunks.DELETE("/:knowledge_id/:id", g.KBAccessWriteFromKnowledgeIDParam("knowledge_id"), handler.DeleteChunk)
		chunks.DELETE("/:knowledge_id", g.KBAccessWriteFromKnowledgeIDParam("knowledge_id"), handler.DeleteChunksByKnowledgeID)
		chunks.PUT("/:knowledge_id/:id", g.KBAccessWriteFromKnowledgeIDParam("knowledge_id"), handler.UpdateChunk)
		chunks.POST("/:knowledge_id/:id/revert", g.KBAccessWriteFromKnowledgeIDParam("knowledge_id"), handler.RevertChunk)
		chunks.DELETE("/by-id/:id/questions", g.KBAccessWriteFromChunkIDParam("id"), handler.DeleteGeneratedQuestion)
		chunks.PUT("/by-id/:id/questions", g.KBAccessWriteFromChunkIDParam("id"), handler.UpsertGeneratedQuestion)
		chunks.POST("/by-id/:id/questions/regenerate", g.KBAccessWriteFromChunkIDParam("id"), handler.RegenerateGeneratedQuestions)
	}
}

// RegisterKnowledgeRoutes 注册知识相关的路由
func RegisterKnowledgeRoutes(r *gin.RouterGroup, handler *handler.KnowledgeHandler, g *rbacGuards) {
	// 知识库下的知识路由组（URL :id is the KB id）。Scoped API key 需要
	// ingest 能力才能写内容，且仍受 KB 范围限制。
	kb := g.apiKeyGroup(r.Group("/knowledge-bases/:id/knowledge"), apiKeyIngest(apiKeyPolicy()))
	updates := g.apiKeyGroup(r.Group("/knowledge-bases/:id/document-updates"), apiKeyPolicy())
	updates.GET("", g.KBAccessRead("id"), handler.ListDocumentUpdates)
	updates.GET("/compare", g.KBAccessRead("id"), handler.CompareDocuments)
	updates.POST("/detect", g.KBAccessWrite("id"), handler.DetectDocuments)
	updates.POST("/batch", g.KBAccessRead("id"), handler.ResolveDocumentUpdates)
	versions := kb.With(apiKeyPolicy())
	versions.GET("/:knowledge_id/versions", g.KBAccessRead("id"), handler.ListDocumentVersions)
	versions.POST("/:knowledge_id/versions", g.KBAccessWrite("id"), handler.UploadDocumentVersion)
	versions.GET("/:knowledge_id/versions/:number/download", g.KBAccessRead("id"), handler.DownloadDocumentVersion)
	versions.POST("/:knowledge_id/versions/:number/restore", g.KBAccessWrite("id"), handler.RestoreDocumentVersion)
	kbRead := kb.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		kb.POST("/file", g.KBAccessWrite("id"), handler.CreateKnowledgeFromFile)
		kb.POST("/url", g.KBAccessWrite("id"), handler.CreateKnowledgeFromURL)
		kb.POST("/manual", g.KBAccessWrite("id"), handler.CreateManualKnowledge)
		// KB-scoped aliases use :id for the KB and :knowledge_id for the document.
		// The handlers also verify that all requested documents belong to this KB.
		kb.POST("/:knowledge_id/reparse", g.KBAccessWrite("id"), handler.ReparseKnowledge)
		kb.POST("/batch-reparse", g.KBAccessWrite("id"), handler.BatchReparseKnowledge)
		kbRead.GET("", g.KBAccessRead("id"), handler.ListKnowledge)
		kbRead.POST("/batch-download", g.KBAccessRead("id"), handler.BatchDownloadKnowledge)
		kbRead.GET("/folders", g.KBAccessRead("id"), handler.ListKnowledgeFolders)
		kb.PUT("/folders", g.KBAccessWrite("id"), handler.RenameKnowledgeFolder)
		kb.With(apiKeyPolicy()).DELETE("", g.KBAccessWrite("id"), handler.ClearKnowledgeBaseContents)
	}

	kbImages := g.apiKeyGroup(r.Group("/knowledge-bases/:id"), apiKeyRetrieve(apiKeyPolicy()))
	kbImagesRead := kbImages.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		kbImagesRead.GET("/images", g.KBAccessRead("id"), handler.ListImages)
		// Same listing with the filter as a JSON body: knowledge_ids escapes
		// the URL-length cap, so the source picker's select-all can name
		// every document of a large KB.
		kbImagesRead.POST("/images", g.KBAccessRead("id"), handler.ListImagesPost)
		// Self-describing gallery contract: live attribute sources, the
		// resolved attribute list (definitions + merged usage) and the
		// caller's search activation state. Per-KB because KB-defined
		// attribute sources resolve against :id.
		kbImagesRead.GET("/gallery-config", g.KBAccessRead("id"), handler.GetGalleryConfig)
	}

	// Whole-KB index rebuild after an indexing-strategy change (called by the
	// KB settings modal via POST /api/v1/knowledge-bases/:id/rebuild-index).
	kbRebuild := g.apiKeyGroup(r.Group("/knowledge-bases/:id"), apiKeyIngest(apiKeyPolicy()))
	kbRebuild.POST("/rebuild-index", g.KBAccessWrite("id"), handler.RebuildKnowledgeBaseIndex)

	// 知识路由组（URL :id is a knowledge id; the guard walks it to the parent KB）
	kgrp := r.Group("/knowledge")
	k := g.apiKeyGroup(kgrp, apiKeyIngest(apiKeyPolicy()))
	kRead := k.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		kRead.GET("/batch", handler.GetKnowledgeBatch)
		kRead.GET("/:id", g.KBAccessReadFromKnowledgeIDParam("id"), handler.GetKnowledge)
		kRead.GET("/:id/stages", g.KBAccessReadFromKnowledgeIDParam("id"), handler.GetKnowledgeSpans)
		kRead.GET("/:id/spans", g.KBAccessReadFromKnowledgeIDParam("id"), handler.GetKnowledgeSpans)
		k.DELETE("/:id", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.DeleteKnowledge)
		k.PUT("/:id", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.UpdateKnowledge)
		k.POST("/:id/regenerate-summary", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.RegenerateKnowledgeSummary)
		k.PUT("/manual/:id", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.UpdateManualKnowledge)
		k.POST("/:id/reparse", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.ReparseKnowledge)
		k.POST("/:id/cancel-parse", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.CancelKnowledgeParse)
		kRead.GET("/:id/download", g.KBAccessReadFromKnowledgeIDParam("id"), handler.DownloadKnowledgeFile)
		kRead.GET("/:id/preview", g.KBAccessReadFromKnowledgeIDParam("id"), handler.PreviewKnowledgeFile)
		k.PUT("/image/:id/:chunk_id", g.KBAccessWriteFromKnowledgeIDParam("id"), handler.UpdateImageInfo)
		kRead.GET("/search", handler.SearchKnowledge)
		kRead.GET("/move/progress/:task_id", handler.GetKnowledgeMoveProgress)
		k.PUT("/tags", handler.UpdateKnowledgeTagBatch)
		k.POST("/batch-reparse", handler.BatchReparseKnowledge)
		k.POST("/batch-delete", handler.BatchDeleteKnowledge)
		k.POST("/folder", handler.MoveKnowledgeToFolder)
		k.POST("/move", handler.MoveKnowledge)
	}
}

// RegisterFAQRoutes 注册 FAQ 相关路由
func RegisterFAQRoutes(r *gin.RouterGroup, handler *handler.FAQHandler, g *rbacGuards) {
	if handler == nil {
		return
	}
	faq := g.apiKeyGroup(r.Group("/knowledge-bases/:id/faq"), apiKeyIngest(apiKeyPolicy()))
	faqRead := faq.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		faqRead.GET("/entries", g.KBAccessRead("id"), handler.ListEntries)
		faqRead.GET("/entries/export", g.KBAccessRead("id"), handler.ExportEntries)
		faqRead.GET("/entries/:entry_id", g.KBAccessRead("id"), handler.GetEntry)
		faq.POST("/entries", g.KBAccessWrite("id"), handler.UpsertEntries)
		faq.PATCH("/entries", g.KBAccessWrite("id"), handler.PatchEntriesBatch)
		faq.POST("/entry", g.KBAccessWrite("id"), handler.CreateEntry)
		faq.PUT("/entries/:entry_id", g.KBAccessWrite("id"), handler.UpdateEntry)
		faq.POST("/entries/:entry_id/similar-questions", g.KBAccessWrite("id"), handler.AddSimilarQuestions)
		// Unified batch update API - supports is_enabled, is_recommended, tag_id
		faq.PUT("/entries/fields", g.KBAccessWrite("id"), handler.UpdateEntryFieldsBatch)
		faq.PUT("/entries/tags", g.KBAccessWrite("id"), handler.UpdateEntryTagBatch)
		faq.DELETE("/entries", g.KBAccessWrite("id"), handler.DeleteEntries)
		// Search is a read route: scoped API keys may call it with retrieve
		// even though POST is otherwise an unsafe method.
		faqRead.POST("/search", g.KBAccessRead("id"), handler.SearchFAQ)
		// FAQ import result display status
		faq.PUT("/import/last-result/display", g.KBAccessWrite("id"), handler.UpdateLastImportResultDisplayStatus)
	}
	g.apiKeyRoute(r, http.MethodGet, "/faq/import/progress/:task_id",
		apiKeyRetrieve(apiKeyIngest(apiKeyPolicy())), handler.GetImportProgress)
}

// RegisterKnowledgeBaseRoutes 注册知识库相关的路由
func RegisterKnowledgeBaseRoutes(r *gin.RouterGroup, handler *handler.KnowledgeBaseHandler, g *rbacGuards) {
	search := g.apiKeyGroup(r.Group("/knowledge-search"), apiKeyRetrieve(apiKeyPolicy()))
	search.POST("", handler.SearchKnowledge)

	kbgrp := r.Group("/knowledge-bases")
	kb := g.apiKeyGroup(kbgrp, apiKeyRetrieve(apiKeyPolicy()))
	kbManagement := kb.With(apiKeyManageKnowledgeBases(apiKeyPolicy()))
	{
		// 创建知识库 — 有效账号；API key 需 manage_kbs。
		kbManagement.POST("", handler.CreateKnowledgeBase)
		kb.GET("", handler.ListKnowledgeBases)
		kb.GET("/:id", g.KBAccessRead("id"), handler.GetKnowledgeBase)
		kbManagement.PUT("/:id", g.KBAccessWrite("id"), handler.UpdateKnowledgeBase)
		kbManagement.PATCH("/:id", g.KBAccessWrite("id"), handler.PatchKnowledgeBase)
		// 立即重新生成知识库 AI 描述 — 与更新知识库同档鉴权；同步执行一次小模型调用。
		kbManagement.POST("/:id/profile/generate", g.KBAccessWrite("id"),
			handler.GenerateKnowledgeBaseProfile)
		kbManagement.DELETE("/:id", g.KBAccessWrite("id"), handler.DeleteKnowledgeBase)
		kb.PUT("/:id/pin", g.KBAccessRead("id"), handler.TogglePinKnowledgeBase)
		// POST is preferred; GET with JSON body is kept for backward compatibility (#1727).
		kb.POST("/:id/hybrid-search", g.KBAccessRead("id"), handler.HybridSearch)
		kb.GET("/:id/hybrid-search", g.KBAccessRead("id"), handler.HybridSearch)
		kbManagement.POST("/copy", handler.CopyKnowledgeBase)
		kbManagement.POST("/:id/duplicate", g.KBAccessRead("id"), handler.DuplicateKnowledgeBase)
		kb.With(apiKeyRetrieve(apiKeyManageKnowledgeBases(apiKeyPolicy()))).
			GET("/copy/progress/:task_id", handler.GetKBCloneProgress)
		kb.GET("/:id/move-targets", g.KBAccessRead("id"), handler.ListMoveTargets)
	}
}

// RegisterImageAttrRoutes wires the global, read-only image-attribute registry
// that drives the KB editor's attribute panel.
func RegisterImageAttrRoutes(r *gin.RouterGroup, handler *handler.KnowledgeBaseHandler, g *rbacGuards) {
	g.apiKeyRoute(r, http.MethodGet, "/image-attrs/schema",
		apiKeyRetrieve(apiKeyPolicy()), handler.GetImageAttrsSchema)
	g.apiKeyRoute(r, http.MethodGet, "/image-pipelines",
		apiKeyRetrieve(apiKeyPolicy()), handler.GetImagePipelines)
	g.apiKeyRoute(r, http.MethodPost, "/image-pipelines/validate",
		apiKeyRetrieve(apiKeyPolicy()), handler.ValidateImagePipelines)
}

func RegisterKnowledgeBaseActivityRoutes(r *gin.RouterGroup, auditHandler *handler.AuditLogHandler, g *rbacGuards) {
	if auditHandler == nil {
		return
	}
	r.GET("/knowledge-bases/:id/activity",
		g.KBAccessRead("id"), auditHandler.ListKnowledgeBaseActivity)
}

// RegisterKnowledgeTagRoutes 注册知识库标签相关路由。
func RegisterKnowledgeTagRoutes(r *gin.RouterGroup, tagHandler *handler.TagHandler, g *rbacGuards) {
	if tagHandler == nil {
		return
	}
	kbTags := g.apiKeyGroup(r.Group("/knowledge-bases/:id/tags"), apiKeyIngest(apiKeyPolicy()))
	kbTagsRead := kbTags.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		kbTagsRead.GET("", g.KBAccessRead("id"), tagHandler.ListTags)
		kbTags.POST("", g.KBAccessWrite("id"), tagHandler.CreateTag)
		kbTags.PUT("/:tag_id", g.KBAccessWrite("id"), tagHandler.UpdateTag)
		kbTags.DELETE("/:tag_id", g.KBAccessWrite("id"), tagHandler.DeleteTag)
	}
}

func RegisterWikiPageRoutes(r *gin.RouterGroup, wikiHandler *handler.WikiPageHandler, g *rbacGuards) {
	wiki := g.apiKeyGroup(r.Group("/knowledgebase/:kb_id/wiki"), apiKeyIngest(apiKeyPolicy()))
	wikiRead := wiki.With(apiKeyRetrieve(apiKeyPolicy()))
	{
		// Page CRUD
		wikiRead.GET("/documents", g.KBAccessRead("kb_id"), wikiHandler.ListDocuments)
		wiki.POST("/documents/retry", g.KBAccessWrite("kb_id"), wikiHandler.RetryDocuments)
		wikiRead.GET("/pages", g.KBAccessRead("kb_id"), wikiHandler.ListPages)
		wiki.POST("/pages", g.KBAccessWrite("kb_id"), wikiHandler.CreatePage)
		wiki.PUT("/move-page", g.KBAccessWrite("kb_id"), wikiHandler.MovePage)
		wikiRead.GET("/pages/*slug", g.KBAccessRead("kb_id"), wikiHandler.GetPage)
		wiki.PUT("/pages/*slug", g.KBAccessWrite("kb_id"), wikiHandler.UpdatePage)
		wiki.DELETE("/pages/*slug", g.KBAccessWrite("kb_id"), wikiHandler.DeletePage)

		// Revision history (slug is a catch-all like /pages; revert carries
		// the slug in the body for the same reason move-page does)
		wikiRead.GET("/revisions/*slug", g.KBAccessRead("kb_id"), wikiHandler.ListRevisions)
		wiki.POST("/revert", g.KBAccessWrite("kb_id"), wikiHandler.RevertPage)

		// Folder tree (directory nodes)
		wikiRead.GET("/folders", g.KBAccessRead("kb_id"), wikiHandler.ListFolders)
		wiki.POST("/folders", g.KBAccessWrite("kb_id"), wikiHandler.CreateFolder)
		wiki.PUT("/folders/:folder_id", g.KBAccessWrite("kb_id"), wikiHandler.UpdateFolder)
		wiki.DELETE("/folders/:folder_id", g.KBAccessWrite("kb_id"), wikiHandler.DeleteFolder)

		// Special pages
		wikiRead.GET("/index", g.KBAccessRead("kb_id"), wikiHandler.GetIndex)

		// Graph and stats
		wikiRead.GET("/graph", g.KBAccessRead("kb_id"), wikiHandler.GetGraph)
		wikiRead.GET("/stats", g.KBAccessRead("kb_id"), wikiHandler.GetStats)

		// Search and maintenance
		wikiRead.GET("/search", g.KBAccessRead("kb_id"), wikiHandler.SearchPages)
		wiki.POST("/rebuild-links", g.KBAccessWrite("kb_id"), wikiHandler.RebuildLinks)
		wikiRead.GET("/lint", g.KBAccessRead("kb_id"), wikiHandler.Lint)
		wiki.POST("/auto-fix", g.KBAccessWrite("kb_id"), wikiHandler.AutoFix)

		// Issues
		wikiRead.GET("/issues", g.KBAccessRead("kb_id"), wikiHandler.ListIssues)
		wiki.PUT("/issues/:issue_id/status", g.KBAccessWrite("kb_id"), wikiHandler.UpdateIssueStatus)
	}

	wikiSearch := g.apiKeyGroup(r.Group("/wiki-search"), apiKeyRetrieve(apiKeyPolicy()))
	{
		wikiSearch.POST("", wikiHandler.SearchPagesAcross)
	}
}
