import {
  AUDIT_ACTION_I18N_ROOTS,
  KB_ACTIVITY_DETAIL_VALUES,
  KB_ACTIVITY_I18N_ROOTS,
  KB_ACTIVITY_OUTCOMES,
  REGISTERED_AUDIT_ACTION_ENTRIES,
} from './auditActionRegistry.ts'

/**
 * Canonical English labels for audit / KB-activity runtime keys.
 * Used when locale files or git history lack a registered key during prune/regenerate.
 */

const SYSTEM_GLOBAL_AUDIT_ACTION_LABELS_EN: Record<string, string> = {
  'system.api_key_updated': 'Application key updated',
  'system.configuration_updated': 'System configuration updated',
  'account.close': 'Account closed',
  'rbac.access_denied': 'Access denied',
  'system.setting_changed': 'System setting changed',
  'system.docreader_reconnect': 'Reconnect document parser',
  'system.admin_promoted': 'System admin granted',
  'system.api_key_created': 'Platform API key created',
  'system.api_key_revoked': 'Platform API key revoked',
  'system.admin_revoked': 'System admin revoked',
  'system.user_password_reset': 'User password reset',
  'system.user_created': 'User created',
  'system.queue_task_retried': 'Failed task run again',
  'system.queue_task_deleted': 'Failed task record cleared',
  'system.queue_task_run_now': 'Queue task run now',
  'system.queue_task_cancelled': 'Queue task cancelled',
  'iam.role_created': 'Role created',
  'iam.role_updated': 'Role updated',
  'iam.role_deleted': 'Role deleted',
  'iam.role_status_changed': 'Role status changed',
  'iam.role_permissions_updated': 'Role permissions updated',
  'iam.role_scopes_updated': 'Management scope updated',
  'iam.user_role_granted': 'Role assigned',
  'iam.user_role_revoked': 'Role revoked',
  'iam.kb_owner_added': 'Knowledge base owner added',
  'iam.kb_owner_removed': 'Knowledge base owner removed',
  'iam.kb_role_grant_upserted': 'Role access to knowledge base set',
  'iam.kb_role_grant_revoked': 'Role access to knowledge base revoked',
  'iam.kb_user_grant_upserted': 'User access to knowledge base set',
  'iam.kb_user_grant_revoked': 'User access to knowledge base revoked',
  'system.service_account_created': 'Service account created',
  'system.service_account_updated': 'Service account updated',
  'system.service_account_deleted': 'Service account deleted',
  'system.service_account_role_updated': 'Service account roles updated',
  'system.service_account_key_issued': 'Service account key issued',
  'system.service_account_key_revoked': 'Service account key revoked',
  'memory.subjects_listed': 'Memory list viewed',
  'memory.subject_inspected': 'Memory details viewed',
  'memory.item_confirmed': 'Memory confirmed',
  'memory.item_rejected': 'Memory rejected',
  'memory.subject_cleared': 'Memory cleared',
  'memory.subject_settings_updated': 'Memory settings updated',
  'vector_store.created': 'Vector store created',
  'vector_store.updated': 'Vector store updated',
  'vector_store.deleted': 'Vector store deleted',
  'opensearch.index_created': 'OpenSearch index created',
  'opensearch.index_deleted': 'OpenSearch index deleted',
  'opensearch.reindex_executed': 'OpenSearch index rebuilt',
  'system.queue_archived_purged': 'All failed tasks cleared',
}

const KB_ACTIVITY_ACTION_LABELS_EN: Record<string, string> = {
  'kb.permissions.update': 'Knowledge base permissions updated',
  'kb.created': 'Knowledge base created',
  'kb.updated': 'Knowledge base updated',
  'kb.deleted': 'Knowledge base deleted',
  'kb.duplicated': 'Knowledge base duplicated',
  'kb.clone_started': 'Clone started',
  'kb.clone_completed': 'Clone completed',
  'kb.clone_failed': 'Clone failed',
  'knowledge.created': 'Knowledge added',
  'knowledge.updated': 'Knowledge updated',
  'knowledge.deleted': 'Knowledge deleted',
  'knowledge.batch_deleted': 'Knowledge batch deleted',
  'knowledge.reparse_started': 'Reparse started',
  'knowledge.parse_canceled': 'Parsing canceled',
  'knowledge.move_started': 'Knowledge move started',
  'knowledge.move_completed': 'Knowledge move completed',
  'knowledge.move_failed': 'Knowledge move failed',
  'tag.created': 'Tag created',
  'tag.updated': 'Tag updated',
  'tag.deleted': 'Tag deleted',
  'datasource.created': 'Data source created',
  'datasource.updated': 'Data source updated',
  'datasource.deleted': 'Data source deleted',
  'datasource.sync_started': 'Data source sync started',
  'datasource.sync_completed': 'Data source sync completed',
  'datasource.sync_failed': 'Data source sync failed',
  'datasource.paused': 'Data source paused',
  'datasource.resumed': 'Data source resumed',
  'wiki.content_changed': 'Wiki content changed',
  'faq.import_started': 'FAQ import started',
  'faq.import_completed': 'FAQ import completed',
  'faq.import_failed': 'FAQ import failed',
}

const KB_ACTIVITY_OUTCOME_LABELS_EN: Record<string, string> = {
  accepted: 'Accepted',
  success: 'Success',
  failed: 'Failed',
  partial: 'Partial',
  canceled: 'Canceled',
  denied: 'Denied',
}

const KB_ACTIVITY_DETAIL_VALUE_LABELS_EN: Record<string, string> = {
  user: 'User initiated',
  manual: 'Manual',
  schedule: 'Scheduled',
  system: 'System',
  pending: 'Pending',
  completed: 'Completed',
  partial: 'Partially completed',
  canceled: 'Canceled',
  failed: 'Failed',
  enqueue: 'Task submission',
  reuse_vectors: 'Reuse vectors',
  reparse: 'Reparse',
  viewer: 'Read-only',
  editor: 'Can edit',
  admin: 'Manage',
  append: 'Append',
  replace: 'Replace',
}

function flattenBag(root: string, labels: Record<string, string>): Record<string, string> {
  const flat: Record<string, string> = {}
  for (const [key, value] of Object.entries(labels)) {
    flat[`${root}.${key}`] = value
  }
  return flat
}

export const AUDIT_ACTION_LOCALE_DEFAULTS: Readonly<Record<string, string>> = {
  ...flattenBag(AUDIT_ACTION_I18N_ROOTS.systemGlobal, SYSTEM_GLOBAL_AUDIT_ACTION_LABELS_EN),
  ...flattenBag(AUDIT_ACTION_I18N_ROOTS.kbActivity, KB_ACTIVITY_ACTION_LABELS_EN),
  ...flattenBag(KB_ACTIVITY_I18N_ROOTS.outcomes, KB_ACTIVITY_OUTCOME_LABELS_EN),
  ...flattenBag(KB_ACTIVITY_I18N_ROOTS.detailValues, KB_ACTIVITY_DETAIL_VALUE_LABELS_EN),
}

export function getAuditActionLocaleDefault(path: string): string | undefined {
  return AUDIT_ACTION_LOCALE_DEFAULTS[path]
}

/** Verify registry lists and baked-in English defaults stay aligned. */
export function findAuditActionDefaultRegistryMismatches(): string[] {
  const failures: string[] = []

  for (const { root, actions } of REGISTERED_AUDIT_ACTION_ENTRIES) {
    for (const action of actions) {
      const path = `${root}.${action}`
      if (!AUDIT_ACTION_LOCALE_DEFAULTS[path]) failures.push(`missing default for ${path}`)
    }
  }
  for (const outcome of KB_ACTIVITY_OUTCOMES) {
    const path = `${KB_ACTIVITY_I18N_ROOTS.outcomes}.${outcome}`
    if (!AUDIT_ACTION_LOCALE_DEFAULTS[path]) failures.push(`missing default for ${path}`)
  }
  for (const value of KB_ACTIVITY_DETAIL_VALUES) {
    const path = `${KB_ACTIVITY_I18N_ROOTS.detailValues}.${value}`
    if (!AUDIT_ACTION_LOCALE_DEFAULTS[path]) failures.push(`missing default for ${path}`)
  }

  return failures
}
