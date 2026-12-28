<script setup lang="ts">
import { computed, onUnmounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { MessagePlugin } from 'tdesign-vue-next'
import { listWikiDocuments, listWikiPages, retryWikiDocuments, type WikiDocument, type WikiPage } from '@/api/wiki'

const props = defineProps<{ kbId: string; canEdit: boolean }>()
const emit = defineEmits<{ close: []; retried: []; open: [page: WikiPage] }>()
const { t } = useI18n()
const label = (key: string) => t('knowledgeEditor.wikiBrowser.documentResults.' + key)
const states = computed<Record<string, string>>(() => ({
  pending: t('knowledgeBase.parseStatusPending'),
  processing: t('knowledgeBase.parseStatusProcessing'),
  running: t('knowledgeBase.parseStatusProcessing'),
  completed: t('knowledgeBase.parseStatusCompleted'),
  failed: t('knowledgeBase.parseStatusFailed'),
  cancelled: t('knowledgeBase.parseStatusCancelled'),
  finalizing: t('knowledgeBase.parseStatusFinalizing'),
  draft: t('knowledgeBase.parseStatusDraft'),
  partial: label('partial'), skipped: label('skipped'), not_started: label('notStarted'),
}))
const filters = ['', 'failed', 'partial', 'pending', 'running', 'completed', 'skipped', 'not_started']
const documents = ref<WikiDocument[]>([])
const total = ref(0)
const pageSize = 20
const page = ref(1)
const status = ref('')
const loading = ref(false)
const failed = ref(false)
const retrying = ref('')
const related = ref<WikiPage[]>([])
const relatedId = ref('')
const relatedPage = ref(1)
const relatedTotal = ref(0)
const relatedLoading = ref(false)
const relatedFailed = ref(false)
let request = 0
let action = 0
let source = 0

function invalidate() {
  ++request
  ++action
  ++source
  retrying.value = ''
  relatedId.value = ''
}

async function load(target = 1): Promise<void> {
  const seq = ++request
  ++source
  relatedId.value = ''
  loading.value = true
  failed.value = false
  try {
    const res: any = await listWikiDocuments(props.kbId, target, pageSize, status.value)
    if (seq !== request) return
    const data = res.data ?? res
    if (!Array.isArray(data.documents)) throw new Error('Invalid Wiki documents')
    if (!data.documents.length && target > 1 && data.total < (target - 1) * pageSize + 1) {
      return load(Math.max(1, Math.ceil(data.total / pageSize)))
    }
    documents.value = data.documents
    total.value = data.total
    page.value = target
  } catch {
    if (seq === request) failed.value = true
  } finally {
    if (seq === request) loading.value = false
  }
}

async function retry(doc: WikiDocument) {
  if (!props.canEdit || !doc.can_retry || retrying.value || !documents.value.includes(doc)) return
  const seq = ++action
  retrying.value = doc.knowledge_id
  try {
    const res: any = await retryWikiDocuments(props.kbId, [doc.knowledge_id])
    if (seq !== action) return
    if (!(res.data ?? res).requeued) throw new Error('No document queued')
    MessagePlugin.success(label('requeued'))
    emit('retried')
    await load(page.value)
  } catch {
    if (seq === action) MessagePlugin.error(t('common.operationFailed'))
  } finally {
    if (seq === action) retrying.value = ''
  }
}

async function showRelated(id: string, target = 1) {
  const seq = ++source
  relatedId.value = id
  relatedLoading.value = true
  relatedFailed.value = false
  try {
    const res: any = await listWikiPages(props.kbId, { source_ref: id, page: target, page_size: pageSize })
    if (seq !== source) return
    const data = res.data ?? res
    related.value = data.pages ?? []
    relatedTotal.value = data.total ?? 0
    relatedPage.value = target
  } catch {
    if (seq === source) relatedFailed.value = true
  } finally {
    if (seq === source) relatedLoading.value = false
  }
}

function reason(value: string) {
  // The API returns public messages. Fall back to a generic message on older deployments.
  return /https?:\/\/|bearer\s|sk-|token[=:]|api[_ -]?key|password|authorization/i.test(value)
    ? t('common.operationFailed') : value
}

function tokens(doc: WikiDocument) {
  return doc.model_calls > 0 && doc.reported_calls === doc.model_calls ? doc.tokens.toLocaleString() : '—'
}

watch(() => props.kbId, () => {
  invalidate()
  documents.value = []
  status.value = ''
  page.value = 1
  total.value = 0
  void load()
}, { immediate: true })
watch(() => props.canEdit, allowed => {
  if (!allowed) { ++action; retrying.value = '' }
})
onUnmounted(invalidate)
</script>

<template>
  <t-drawer visible :header="label('title')" size="min(620px, 100vw)" :footer="false" attach="body" @close="emit('close')">
    <div class="toolbar">
      <t-select v-model="status" :aria-label="label('wiki')" :disabled="!!retrying" @change="load()">
        <t-option v-for="state in filters" :key="state" :value="state" :label="state ? states[state] : t('common.all')" />
      </t-select>
      <t-button theme="default" variant="text" :disabled="loading || !!retrying" :aria-label="t('common.refresh')" @click="load(page)">
        <AppIcon name="refresh" />
      </t-button>
    </div>
    <t-loading v-if="loading" size="small" />
    <t-button v-else-if="failed" variant="text" @click="load(page)">{{ t('common.retry') }}</t-button>
    <t-empty v-else-if="!documents.length" :description="t('common.noData')" />
    <template v-else>
      <article v-for="doc in documents" :key="doc.knowledge_id">
        <header>
          <strong>{{ doc.title || '—' }}</strong>
          <t-button v-if="canEdit && doc.can_retry" size="small" variant="outline" :disabled="!!retrying"
            :loading="retrying === doc.knowledge_id" @click="retry(doc)">{{ t('common.retry') }}</t-button>
        </header>
        <dl>
          <div><dt>{{ t('knowledgeBase.parseStatusFilter') }}</dt><dd>{{ states[doc.parse_status] || '—' }}</dd></div>
          <div><dt>{{ label('wiki') }}</dt><dd :class="doc.wiki_status">{{ states[doc.wiki_status] || '—' }}</dd></div>
          <div><dt>{{ label('attempts') }}</dt><dd>{{ doc.attempts ?? '—' }}</dd></div>
          <div><dt>{{ label('pages') }}</dt><dd>{{ doc.pages_done }}/{{ doc.pages_total }}</dd></div>
          <div><dt>{{ label('calls') }}</dt><dd>{{ doc.model_calls }}</dd></div>
          <div><dt>{{ label('tokens') }}</dt><dd>{{ tokens(doc) }}</dd></div>
          <div><dt>{{ label('retries') }}</dt><dd>{{ doc.page_retries }}</dd></div>
        </dl>
        <p v-if="doc.last_error" class="failed">{{ label('reason') }} · {{ reason(doc.last_error) }}</p>
        <t-link theme="primary" :aria-expanded="doc.knowledge_id === relatedId"
          @click="relatedId === doc.knowledge_id ? relatedId = '' : showRelated(doc.knowledge_id)">{{ label('related') }}</t-link>
        <section v-if="relatedId === doc.knowledge_id">
          <t-loading v-if="relatedLoading" size="small" />
          <t-link v-else-if="relatedFailed" @click="showRelated(relatedId)">{{ t('common.retry') }}</t-link>
          <span v-else-if="!related.length">{{ t('common.noData') }}</span>
          <template v-else>
            <t-link v-for="item in related" :key="item.id" @click="emit('open', item)">{{ item.title }}</t-link>
            <t-pagination v-if="relatedTotal > pageSize" size="small" :current="relatedPage" :total="relatedTotal"
              :page-size="pageSize" :show-page-size="false" @current-change="showRelated(relatedId, $event)" />
          </template>
        </section>
      </article>
      <t-pagination v-if="total > pageSize" :current="page" :total="total" :page-size="pageSize" :show-page-size="false"
        :disabled="!!retrying" @current-change="load" />
    </template>
  </t-drawer>
</template>

<style scoped lang="less">
.toolbar, header { display: flex; gap: 12px; align-items: center; justify-content: space-between; }
.toolbar { margin-bottom: 16px; }
article { padding: 16px 0; border-top: 1px solid var(--td-component-stroke); overflow-wrap: anywhere; }
strong { color: var(--td-text-color-primary); font-weight: 600; }
dl { display: flex; flex-wrap: wrap; gap: 6px 18px; margin: 10px 0; font-size: var(--app-text-sm); }
dl div { display: flex; gap: 6px; }
dt, section { color: var(--td-text-color-secondary); }
dd { margin: 0; font-variant-numeric: tabular-nums; }
.failed { color: var(--td-error-color); }
.partial { color: var(--td-warning-color); }
section { display: grid; gap: 8px; padding-block: 10px; }
</style>
