<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { RefreshCw } from 'lucide-vue-next'
import { MessagePlugin } from 'tdesign-vue-next'
import { useI18n } from 'vue-i18n'
import SettingDrawer from '@/components/settings/SettingDrawer.vue'
import type { ModelConfig } from '@/api/model'
import { getPolicy, getUsage, updatePolicy, type ModelPolicy, type UsageReport } from '@/api/model/governance'

const visible = defineModel<boolean>('visible', { required: true })
const props = defineProps<{ models: ModelConfig[] }>()
const { t, locale } = useI18n()
const label = (key: string) => t('modelSettings.governance.' + key)
const tab = ref('overview')
const report = ref<UsageReport>()
const draft = ref<ModelPolicy>()
const dates = ref<string[]>([])
const loading = ref(false)
const saving = ref(false)
const conflict = ref(false)
const periods = ['daily', 'monthly'] as const
const charges = ['tokens', 'reserved_tokens', 'cost', 'reserved_cost', 'audio_seconds'] as const
const columns = ['calls', 'estimated_calls', 'unknown_calls', ...charges] as const
const format = (n: number) => n.toLocaleString(locale.value, { maximumFractionDigits: 9 })
const models = computed(() => props.models.flatMap(m => m.id ? [{
  id: m.id, name: m.display_name || m.name, type: m.type,
  disabled: m.status === 'disabled' || m.channel?.status === 'disabled',
}] : []))
const rows = computed(() => [...(report.value?.totals || []), ...(report.value?.models || [])])

async function refresh() {
  loading.value = true
  try {
    if (tab.value === 'policy') {
      draft.value = await getPolicy()
      conflict.value = false
    } else {
      report.value = await getUsage(dates.value[0], dates.value[1])
      dates.value = [report.value.start, report.value.end]
    }
  } catch {
    if (report.value) dates.value = [report.value.start, report.value.end]
    MessagePlugin.error(label('loadFailed'))
  } finally {
    loading.value = false
  }
}

async function save() {
  if (!draft.value || saving.value || conflict.value) return
  saving.value = true
  try {
    draft.value = await updatePolicy(draft.value)
    MessagePlugin.success(t('common.saveSuccess'))
  } catch (error: any) {
    conflict.value = error?.$httpStatus === 409 || error?.status === 409
    if (!conflict.value) MessagePlugin.error(t('common.saveFailed'))
  } finally {
    saving.value = false
  }
}
function switchTab() {
  if (tab.value === 'policy' && !draft.value) void refresh()
}
onMounted(refresh)
</script>

<template>
  <SettingDrawer v-model:visible="visible" :title="label('title')" width="880px"
    :hide-footer="tab !== 'policy'" :confirm-disabled="!draft || conflict || loading" :confirm-loading="saving" @confirm="save">
    <t-tabs v-model="tab" @change="switchTab">
      <t-tab-panel v-for="key in ['overview', 'recent', 'policy']" :key="key" :value="key" :label="label(key)" :disabled="loading || saving" />
    </t-tabs>
    <div class="controls">
      <t-date-range-picker v-if="tab !== 'policy'" v-model="dates" :disabled="loading" :clearable="false" @change="refresh" />
      <span v-if="tab !== 'policy'">UTC</span>
      <span v-else-if="conflict" role="alert">{{ label('conflict') }}</span>
      <t-tooltip :content="t('common.refresh')">
        <t-button variant="text" shape="square" :aria-label="t('common.refresh')" :loading="loading" :disabled="saving" @click="refresh">
          <template #icon><RefreshCw :size="16" /></template>
        </t-button>
      </t-tooltip>
    </div>
    <template v-if="tab === 'policy'">
      <fieldset v-if="draft" :disabled="loading || saving">
        <div class="limits">
          <strong>{{ label('limit') }}</strong>
          <strong v-for="p in periods" :key="p">{{ label(p) }}</strong>
          <template v-for="key in (['calls', 'tokens'] as const)" :key="key">
            <span>{{ label(key) }}</span>
            <t-input-number v-for="p in periods" :key="p" v-model="draft[`${p}_${key}`]" :aria-label="label(p) + ' ' + label(key)"
              theme="normal" :min="0" :decimal-places="0" :max="Number.MAX_SAFE_INTEGER" />
          </template>
          <template v-for="currency in ['CNY', 'USD']" :key="currency">
            <span>{{ label('cost') }} ({{ currency }})</span>
            <t-input-number v-for="p in periods" :key="p" v-model="draft[`${p}_cost`][currency]" :aria-label="label(p) + ' ' + currency"
              theme="normal" :min="0" :max="1e9" placeholder="0" />
          </template>
        </div>
        <h4>{{ label('fallbacks') }}</h4>
        <div class="fallbacks">
          <label>{{ label('threshold') }}<t-input-number v-model="draft.failure_threshold" theme="normal" :min="1" :max="1000" :decimal-places="0" /></label>
          <label>{{ label('cooldown') }}<t-input-number v-model="draft.cooldown_seconds" theme="normal" :min="1" :max="86400" :decimal-places="0" /></label>
        </div>
        <div v-for="m in models" :key="m.id" class="primary">
          <span>{{ m.name }}</span>
          <t-select v-model="draft.fallbacks[m.id]" multiple clearable filterable :max="5" :aria-label="m.name" :placeholder="label('fallbacks')">
            <t-option v-for="choice in models.filter(c => c.id !== m.id && c.type === m.type)" :key="choice.id"
              :value="choice.id" :label="choice.name" :disabled="choice.disabled" />
          </t-select>
        </div>
      </fieldset>
    </template>
    <div v-else-if="report" class="report">
      <table v-if="tab === 'overview' && rows.length">
        <thead><tr><th>{{ label('model') }}</th><th>{{ label('currency') }}</th><th v-for="k in columns" :key="k">{{ label(k) }}</th></tr></thead>
        <tbody>
          <tr v-for="(r, i) in rows" :key="i" :class="{ total: i < report.totals.length }">
            <th>{{ i < report.totals.length ? label('total') : r.model_name || '—' }}</th>
            <td>{{ r.currency || '—' }}</td><td v-for="k in columns" :key="k">{{ format(r[k]) }}</td>
          </tr>
        </tbody>
      </table>
      <table v-else-if="tab === 'recent' && report.recent.length">
        <thead><tr><th>{{ label('model') }}</th><th>{{ label('time') }}</th><th>{{ label('status') }}</th>
          <th>{{ label('currency') }}</th><th v-for="k in charges" :key="k">{{ label(k) }}</th></tr></thead>
        <tbody><tr v-for="r in report.recent" :key="r.id">
          <th>{{ r.model_name || '—' }}</th><td>{{ new Date(r.started_at).toLocaleString(locale, { timeZone: 'UTC' }) }}</td>
          <td>{{ label(r.status) }}</td><td>{{ r.currency || '—' }}</td><td v-for="k in charges" :key="k">{{ format(r[k]) }}</td>
        </tr></tbody>
      </table>
      <t-empty v-else :description="t('common.noData')" />
    </div>
  </SettingDrawer>
</template>

<style scoped lang="less">
.controls { display: flex; gap: 10px; align-items: center; margin: 16px 0; color: var(--td-text-color-secondary); }
.controls > :last-child { margin-left: auto; }
[role='alert'] { color: var(--td-warning-color); }
.report { overflow: auto; max-width: 100%; font-variant-numeric: tabular-nums; }
table { border-collapse: collapse; width: 100%; }
th, td { padding: 10px; font-weight: 400; text-align: right; white-space: nowrap; border-bottom: 1px solid var(--td-component-stroke); }
thead th, .total > * { font-weight: 500; }
thead th { color: var(--td-text-color-secondary); }
th:first-child { text-align: left; position: sticky; left: 0; background: var(--td-bg-color-container); max-width: 200px; white-space: normal; overflow-wrap: anywhere; }
fieldset { padding: 0; margin: 0; border: 0; min-width: 0; }
.limits, .fallbacks, .primary { display: grid; align-items: center; gap: 12px; overflow-wrap: anywhere; }
.limits { grid-template-columns: 1fr repeat(2, minmax(0, 1fr)); }
.fallbacks { grid-template-columns: repeat(auto-fit, minmax(140px, 1fr)); margin-bottom: 18px; }
.primary { grid-template-columns: minmax(0, 1fr) minmax(0, 2fr); margin-block: 10px; }
fieldset :deep(.t-input-number) { display: flex; width: 100%; min-width: 0; }
h4 { margin: 24px 0 16px; padding-top: 16px; border-top: 1px solid var(--td-component-stroke); }
</style>
