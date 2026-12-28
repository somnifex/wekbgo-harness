package types

import (
	"time"
)

// AuditAction uses the area.event naming convention to keep events distinct
// across subsystems.
type AuditAction string

const (
	AuditActionMemorySubjectsListed AuditAction = "memory.subjects_listed"
	// AuditActionMemorySubjectInspected 记录管理员查看目标主体记忆列表，不包含正文。
	AuditActionMemorySubjectInspected AuditAction = "memory.subject_inspected"
	// AuditActionMemoryItemConfirmed 记录管理员确认待审核记忆。
	AuditActionMemoryItemConfirmed AuditAction = "memory.item_confirmed"
	// AuditActionMemoryItemRejected 记录管理员否决待审核记忆。
	AuditActionMemoryItemRejected AuditAction = "memory.item_rejected"
	// AuditActionMemorySubjectCleared 记录管理员清空主体记忆。
	AuditActionMemorySubjectCleared AuditAction = "memory.subject_cleared"
	// AuditActionMemorySubjectSettingsUpdated 记录管理员修改主体记忆开关。
	AuditActionMemorySubjectSettingsUpdated AuditAction = "memory.subject_settings_updated"

	AuditActionAccessDenied AuditAction = "rbac.access_denied"

	// VectorStore lifecycle actions. Emitted by VectorStoreService.
	// Cover both env-store-derived (__env_*) and DB store create /
	// update / delete paths. Details payload identifies the store_id
	// and the changed key set; secret values (Password, APIKey,
	// connection_config encrypted blob) MUST NOT appear in details.

	AuditActionVectorStoreCreated AuditAction = "vector_store.created"
	// AuditActionVectorStoreUpdated fires on UPDATE of any VectorStore
	// mutable field. Details payload carries the changed key set
	// (never the secret values themselves — only the field names).
	AuditActionVectorStoreUpdated AuditAction = "vector_store.updated"
	// AuditActionVectorStoreDeleted records the actor and store ID after a
	// soft deletion. Stores bound to knowledge bases cannot be deleted.
	AuditActionVectorStoreDeleted AuditAction = "vector_store.deleted"

	// OpenSearch index creation, deletion and reindexing are cluster operations
	// on resources derived from a vector store. Operators can correlate them
	// with the corresponding store lifecycle events.

	// AuditActionOpenSearchIndexCreated fires when the OpenSearch
	// driver lazily creates a per-dimension index (the first time a
	// KB with a given embedding dim binds to the store). Details
	// payload: index name, alias name, dimension.
	AuditActionOpenSearchIndexCreated AuditAction = "opensearch.index_created"
	// AuditActionOpenSearchIndexDeleted fires when the OpenSearch
	// driver drops an index (e.g. cascade from VectorStore delete).
	AuditActionOpenSearchIndexDeleted AuditAction = "opensearch.index_deleted"
	// AuditActionOpenSearchReindexExecuted fires when CopyIndices
	// initiates a _reindex (sync or async). Details payload: source
	// KB id, target KB id, sync-or-async, doc count if known.
	AuditActionOpenSearchReindexExecuted AuditAction = "opensearch.reindex_executed"

	AuditActionSystemSettingChanged AuditAction = "system.setting_changed"

	AuditActionSystemAdminPromoted AuditAction = "system.admin_promoted"
	AuditActionSystemAdminRevoked  AuditAction = "system.admin_revoked"

	// AuditActionSystemUserPasswordReset fires when a SystemAdmin replaces
	// another user's local password. Details identify the target and record
	// session revocation, but never contain the old or new password.
	AuditActionSystemUserPasswordReset AuditAction = "system.user_password_reset"

	AuditActionSystemUserCreated        AuditAction = "system.user_created"
	AuditActionSystemAPIKeyCreated      AuditAction = "system.api_key_created"
	AuditActionSystemAPIKeyRevoked      AuditAction = "system.api_key_revoked"
	AuditActionSystemDocReaderReconnect AuditAction = "system.docreader_reconnect"

	// Runtime queue mutations are privileged SystemAdmin actions. Retrying an
	// archived task can repeat its original side effects; deleting one removes
	// the Redis failure record. Both must leave a platform audit trail.
	AuditActionSystemQueueTaskRetried   AuditAction = "system.queue_task_retried"
	AuditActionSystemQueueTaskDeleted   AuditAction = "system.queue_task_deleted"
	AuditActionSystemQueueTaskRunNow    AuditAction = "system.queue_task_run_now"
	AuditActionSystemQueueTaskCancelled AuditAction = "system.queue_task_cancelled"
	// AuditActionSystemQueueArchivedPurged fires when an operator clears every
	// archived (finally-failed) task in one queue in a single action. The
	// detail payload records the queue and how many records were removed.
	AuditActionSystemQueueArchivedPurged AuditAction = "system.queue_archived_purged"

	// Knowledge-base activity actions. These rows use scope_type=knowledge_base
	// and scope_id=<kb id>; TargetType/TargetID identify the concrete child
	// resource when the operation is about a document, tag, data source, or share.
	AuditActionKBCreated        AuditAction = "kb.created"
	AuditActionKBUpdated        AuditAction = "kb.updated"
	AuditActionKBDeleted        AuditAction = "kb.deleted"
	AuditActionKBDuplicated     AuditAction = "kb.duplicated"
	AuditActionKBCloneStarted   AuditAction = "kb.clone_started"
	AuditActionKBCloneCompleted AuditAction = "kb.clone_completed"
	AuditActionKBCloneFailed    AuditAction = "kb.clone_failed"

	AuditActionKnowledgeCreated        AuditAction = "knowledge.created"
	AuditActionKnowledgeUpdated        AuditAction = "knowledge.updated"
	AuditActionKnowledgeDeleted        AuditAction = "knowledge.deleted"
	AuditActionKnowledgeBatchDeleted   AuditAction = "knowledge.batch_deleted"
	AuditActionKnowledgeReparseStarted AuditAction = "knowledge.reparse_started"
	AuditActionKnowledgeParseCanceled  AuditAction = "knowledge.parse_canceled"
	AuditActionKnowledgeMoveStarted    AuditAction = "knowledge.move_started"
	AuditActionKnowledgeMoveCompleted  AuditAction = "knowledge.move_completed"
	AuditActionKnowledgeMoveFailed     AuditAction = "knowledge.move_failed"

	AuditActionTagCreated AuditAction = "tag.created"
	AuditActionTagUpdated AuditAction = "tag.updated"
	AuditActionTagDeleted AuditAction = "tag.deleted"

	AuditActionDataSourceCreated       AuditAction = "datasource.created"
	AuditActionDataSourceUpdated       AuditAction = "datasource.updated"
	AuditActionDataSourceDeleted       AuditAction = "datasource.deleted"
	AuditActionDataSourceSyncStarted   AuditAction = "datasource.sync_started"
	AuditActionDataSourceSyncCompleted AuditAction = "datasource.sync_completed"
	AuditActionDataSourceSyncFailed    AuditAction = "datasource.sync_failed"
	AuditActionDataSourcePaused        AuditAction = "datasource.paused"
	AuditActionDataSourceResumed       AuditAction = "datasource.resumed"

	AuditActionWikiContentChanged AuditAction = "wiki.content_changed"

	AuditActionFAQImportStarted   AuditAction = "faq.import_started"
	AuditActionFAQImportCompleted AuditAction = "faq.import_completed"
	AuditActionFAQImportFailed    AuditAction = "faq.import_failed"

	// Unified IAM, role, KB grant and service account audit actions.
	AuditActionIAMRoleCreated           AuditAction = "iam.role_created"
	AuditActionIAMRoleUpdated           AuditAction = "iam.role_updated"
	AuditActionIAMRoleDeleted           AuditAction = "iam.role_deleted"
	AuditActionIAMRoleStatusChanged     AuditAction = "iam.role_status_changed"
	AuditActionIAMRolePermissionsSet    AuditAction = "iam.role_permissions_updated"
	AuditActionIAMRoleScopesSet         AuditAction = "iam.role_scopes_updated"
	AuditActionIAMUserRoleGranted       AuditAction = "iam.user_role_granted"
	AuditActionIAMUserRoleRevoked       AuditAction = "iam.user_role_revoked"
	AuditActionIAMKBOwnerAdded          AuditAction = "iam.kb_owner_added"
	AuditActionIAMKBOwnerRemoved        AuditAction = "iam.kb_owner_removed"
	AuditActionIAMKBRoleGrantUpserted   AuditAction = "iam.kb_role_grant_upserted"
	AuditActionIAMKBRoleGrantRevoked    AuditAction = "iam.kb_role_grant_revoked"
	AuditActionIAMKBUserGrantUpserted   AuditAction = "iam.kb_user_grant_upserted"
	AuditActionIAMKBUserGrantRevoked    AuditAction = "iam.kb_user_grant_revoked"
	AuditActionServiceAccountCreated    AuditAction = "system.service_account_created"
	AuditActionServiceAccountUpdated    AuditAction = "system.service_account_updated"
	AuditActionServiceAccountDeleted    AuditAction = "system.service_account_deleted"
	AuditActionServiceAccountRoleSet    AuditAction = "system.service_account_role_updated"
	AuditActionServiceAccountKeyIssued  AuditAction = "system.service_account_key_issued"
	AuditActionServiceAccountKeyRevoked AuditAction = "system.service_account_key_revoked"
)

// AuditOutcome separates asynchronous acceptance from terminal business
// results and middleware-level rejections. The UI can therefore avoid
// presenting a queued operation as already completed.
type AuditOutcome string

const (
	AuditOutcomeSuccess AuditOutcome = "success"
	// Accepted means the durable request was created and asynchronous work was
	// submitted, but the background operation has not reached a terminal state.
	AuditOutcomeAccepted AuditOutcome = "accepted"
	AuditOutcomeDenied   AuditOutcome = "denied"
	AuditOutcomeFailed   AuditOutcome = "failed"
	AuditOutcomePartial  AuditOutcome = "partial"
	AuditOutcomeCanceled AuditOutcome = "canceled"
)

// AuditLog is a single immutable audit event. The schema is intentionally
// generic so TargetType, TargetID and Details can represent events from
// different subsystems. Knowledge-base task events use a
// bounded convention inside Details: task_id, trigger, processing_status,
// source/target ids, aggregate counts, and operation-specific mode/attempt.
//
// Rows are append-only — no UpdatedAt, no soft-delete column. The
// monotonic ID acts as both primary key and pagination cursor (newest-
// first is `WHERE id < AfterID ORDER BY id DESC`).
type AuditLog struct {
	ID uint64 `json:"id"             gorm:"primaryKey;autoIncrement;index:idx_audit_logs_scope_desc,priority:4,sort:desc" extensions:"x-agent=event_id"`

	ActorUserID   string       `json:"actor_user_id"  gorm:"type:varchar(64);default:'';index:idx_audit_logs_actor"`
	ActorRole     string       `json:"actor_role"     gorm:"type:varchar(32);default:''" extensions:"x-agent"`
	Action        AuditAction  `json:"action"         gorm:"type:varchar(64);not null;index:idx_audit_logs_action,priority:2" extensions:"x-agent"`
	ScopeType     string       `json:"scope_type"     gorm:"type:varchar(32);default:'';index:idx_audit_logs_scope_desc,priority:2"`
	ScopeID       string       `json:"scope_id"       gorm:"type:varchar(64);default:'';index:idx_audit_logs_scope_desc,priority:3"`
	TargetType    string       `json:"target_type"    gorm:"type:varchar(32);default:''" extensions:"x-agent"`
	TargetID      string       `json:"target_id"      gorm:"type:varchar(64);default:''"`
	TargetUserID  string       `json:"target_user_id" gorm:"type:varchar(36);default:''"`
	RequestPath   string       `json:"request_path"   gorm:"type:varchar(512);default:''"`
	RequestMethod string       `json:"request_method" gorm:"type:varchar(16);default:''"`
	Outcome       AuditOutcome `json:"outcome"        gorm:"type:varchar(16);default:success" extensions:"x-agent"`
	Details       JSON         `json:"details"        gorm:"type:jsonb;default:'{}'" extensions:"x-agent,x-agent-keys=title|trigger|via|processing_status"`
	CreatedAt     time.Time    `json:"created_at"     gorm:"index:idx_audit_logs_id_desc,priority:2,sort:desc" extensions:"x-agent"`
}

// TableName pins the table name even if a future GORM convention
// pluralisation refactor would otherwise rename it.
func (AuditLog) TableName() string { return "audit_logs" }
