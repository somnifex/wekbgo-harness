<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { ChevronRight, FileText, Folder, Search } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { listResourcePage, type Resource } from '@/api/datasource'

const props = defineProps<{ id: string, revision: string }>()
const ids = defineModel<string[]>({ required: true })
const names = defineModel<Record<string, { name: string, path: string }>>('names', { default: () => ({}) })
const { t } = useI18n()
const path = ref<Resource[]>([])
const query = ref('')
const rows = ref<Resource[]>([])
const next = ref('')
const busy = ref(false)
const failed = ref(false)
const parent = computed(() => path.value.at(-1)?.external_id ?? '')
let generation = 0
let cursors = new Set<string>()

async function load(request: number) {
  if (!props.id || busy.value || request !== generation) return
  busy.value = true
  failed.value = false
  try {
    do {
      const page = await listResourcePage(props.id, parent.value, next.value, query.value.trim())
      if (request !== generation) return
      const cursor = page.next_cursor ?? ''
      if (cursor && cursors.has(cursor)) throw new Error('Repeated cursor')
      if (cursor) cursors.add(cursor)
      next.value = cursor
      const seen = new Set(rows.value.map(row => row.external_id))
      const start = rows.value.length
      for (const row of page.resources) {
        if (!seen.has(row.external_id)) rows.value.push(row)
        seen.add(row.external_id)
      }
      if (rows.value.length > start) break
    } while (next.value)
  } catch {
    if (request === generation) failed.value = true
  } finally {
    if (request === generation) busy.value = false
  }
}

watch([() => props.id, () => props.revision, parent, query], (_, __, cleanup) => {
  const request = ++generation
  rows.value = []
  next.value = ''
  failed.value = busy.value = false
  cursors = new Set()
  const timer = setTimeout(() => load(request), query.value ? 300 : 0)
  cleanup(() => { clearTimeout(timer); generation++ })
}, { immediate: true })

function open(row: Resource) {
  query.value = ''
  path.value.push(row)
}
function remove(key: string) {
  ids.value = ids.value.filter(id => id !== key)
  const keep = { ...names.value }
  delete keep[key]
  names.value = keep
}
function toggle(row: Resource) {
  const key = row.external_id
  if (ids.value.includes(key)) return remove(key)
  ids.value = [...ids.value, key]
  names.value = { ...names.value, [key]: { name: row.name, path: row.metadata?.path ?? '' } }
}
</script>

<template>
  <div class="drive-picker">
    <t-input v-model="query" clearable :placeholder="t('common.search')" :aria-label="t('common.search')" @change="() => { if (query) path = [] }">
      <template #prefix-icon><Search :size="15" /></template>
    </t-input>
    <nav :aria-label="t('datasource.wecom.spaces')">
      <button type="button" @click="query = ''; path = []">{{ t('datasource.wecom.spaces') }}</button>
      <template v-for="(folder, i) in path" :key="folder.external_id">
        <ChevronRight :size="13" />
        <button type="button" @click="path = path.slice(0, i + 1)">{{ folder.name }}</button>
      </template>
    </nav>
    <div class="drive-rows">
      <div v-for="row in rows" :key="row.external_id" class="drive-row">
        <t-checkbox :checked="ids.includes(row.external_id)" :aria-label="row.name" @change="toggle(row)" />
        <component :is="row.has_children ? Folder : FileText" :size="16" />
        <button type="button" :title="row.name" @click="row.has_children ? open(row) : toggle(row)">{{ row.name }}</button>
        <ChevronRight v-if="row.has_children" :size="14" />
      </div>
      <div class="drive-status" aria-live="polite">
        <t-loading v-if="busy" size="small" />
        <template v-else-if="failed">
          {{ t('datasource.resourceLoadFailed') }}
          <t-button variant="text" @click="load(generation)">{{ t('common.retry') }}</t-button>
        </template>
        <t-button v-else-if="next" variant="text" @click="load(generation)">{{ t('common.loadMore') }}</t-button>
        <span v-else-if="!rows.length">{{ t('common.noData') }}</span>
      </div>
    </div>
    <div v-if="ids.length" class="drive-tags">
      <t-tag v-for="key in ids" :key="key" closable :title="names[key]?.path" @close="remove(key)">
        {{ names[key]?.name || t('datasource.wecom.unavailable') }}
      </t-tag>
    </div>
  </div>
</template>

<style scoped lang="less">
.drive-picker { display: flex; flex: 1; flex-direction: column; min-height: 0; gap: 10px; }
nav, .drive-row, .drive-tags { display: flex; align-items: center; gap: 8px; }
nav, .drive-tags { flex-wrap: wrap; max-height: 90px; overflow: auto; }
button { border: 0; padding: 0; background: none; text-align: left; cursor: pointer; font: inherit; color: inherit; max-width: 100%; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
button:hover, nav button { color: var(--td-brand-color); }
.drive-rows { flex: 1; min-height: 120px; overflow: auto; border-block: 1px solid var(--td-component-border); }
.drive-row { padding: 0 8px; min-height: 36px; }
.drive-row:hover { background: var(--td-bg-color-container-hover); }
.drive-row button { flex: 1; line-height: 36px; }
.drive-tags :deep(.t-tag) { max-width: 100%; }
.drive-status { text-align: center; color: var(--td-text-color-secondary); padding: 12px; }
</style>
