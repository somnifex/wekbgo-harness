<template>
  <div class="system-info">
    <div class="section-header">
      <h2>{{ $t('settings.versionInfo') }}</h2>
    </div>

    <!-- Loading state -->
    <div v-if="loading" class="loading-inline">
      <t-loading size="small" />
      <span>{{ $t('system.loadingInfo') }}</span>
    </div>

    <!-- Error state -->
    <div v-else-if="error" class="error-inline">
      <t-alert theme="error" :message="error">
        <template #operation>
          <t-button size="small" @click="loadInfo">{{ $t('system.retry') }}</t-button>
        </template>
      </t-alert>
    </div>

    <!-- Content -->
    <div v-else class="settings-group">
      <!-- System version -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.versionLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">
              {{ versionLabel(systemInfo?.version) }}
              <t-tag
                v-if="systemInfo?.edition"
                :theme="systemInfo.edition === 'lite' ? 'primary' : 'default'"
                variant="light"
                size="small"
                style="margin-left: 8px;"
              >{{ systemInfo.edition === 'lite' ? 'Harness' : 'Standard' }}</t-tag>
              <span v-if="systemInfo?.commit_id && systemInfo.commit_id !== 'unknown'" class="commit-info">
                ({{ systemInfo.commit_id }})
              </span>
          </span>
        </div>
      </div>

      <!-- Frontend version -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.frontendVersionLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">
            {{ frontendVersion }}
            <t-tag
              v-if="systemInfo?.version && systemInfo.version !== 'unknown' && frontendVersion !== 'unknown' && systemInfo.version !== frontendVersion"
              theme="warning"
              variant="light"
              size="small"
              style="margin-left: 8px;"
            >{{ $t('system.versionMismatch') }}</t-tag>
            <span v-if="frontendCommit && frontendCommit !== 'unknown'" class="commit-info">
              ({{ frontendCommit }})
            </span>
          </span>
        </div>
      </div>

      <!-- Build time -->
      <div v-if="systemInfo?.build_time && systemInfo.build_time !== 'unknown'" class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.buildTimeLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ formatStartedAt(systemInfo.build_time) }}</span>
        </div>
      </div>

      <!-- Go version -->
      <div v-if="systemInfo?.go_version" class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.goVersionLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ systemInfo.go_version }}</span>
        </div>
      </div>

      <!-- Version reported by the connected docreader instance -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.docreaderVersionLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">
            {{ versionLabel(systemInfo?.docreader_version) }}
            <span v-if="systemInfo?.docreader_commit_id && systemInfo.docreader_commit_id !== 'unknown'" class="commit-info">
              ({{ systemInfo.docreader_commit_id }})
            </span>
          </span>
        </div>
      </div>

      <!-- Service started at -->
      <div v-if="systemInfo?.started_at" class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.startedAtLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ formatStartedAt(systemInfo.started_at) }}</span>
        </div>
      </div>

      <!-- Service uptime -->
      <div v-if="displayUptimeSeconds != null" class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.uptimeLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ formatUptime(displayUptimeSeconds) }}</span>
        </div>
      </div>

      <!-- Keyword Index Engine -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.keywordIndexEngineLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ engineLabel(systemInfo?.keyword_index_engine) }}</span>
        </div>
      </div>

      <!-- Vector Store Engine -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.vectorStoreEngineLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ engineLabel(systemInfo?.vector_store_engine) }}</span>
        </div>
      </div>

      <!-- Graph Database Engine -->
      <div class="setting-row">
        <div class="setting-info">
          <label>{{ $t('system.graphDatabaseEngineLabel') }}</label>
        </div>
        <div class="setting-control">
          <span class="info-value">{{ engineLabel(systemInfo?.graph_database_engine) }}</span>
        </div>
      </div>

    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { getSystemInfo, type SystemInfo } from '@/api/system'
import { useI18n } from 'vue-i18n'

const { t, locale } = useI18n()

// Reactive state
const loadedAt = ref(0)
const systemInfo = ref<SystemInfo | null>(null)
const loading = ref(true)
const error = ref('')
const frontendVersion = __FRONTEND_VERSION__
const frontendCommit = __FRONTEND_COMMIT__

let uptimeTicker: ReturnType<typeof setInterval> | null = null
const uptimeTick = ref(0)

const displayUptimeSeconds = computed(() => {
  const seconds = systemInfo.value?.uptime_seconds
  if (seconds == null) return null
  return seconds + Math.max(0, Math.floor((uptimeTick.value - loadedAt.value) / 1000))
})

const engineNames: Record<string, string> = {
  postgres: 'PostgreSQL', elasticsearch_v7: 'Elasticsearch 7', elasticsearch_v8: 'Elasticsearch 8',
  milvus: 'Milvus', weaviate: 'Weaviate', doris: 'Apache Doris', sqlite: 'SQLite',
  tencent_vectordb: 'Tencent Cloud VectorDB', opensearch: 'OpenSearch', qdrant: 'Qdrant',
}
function engineLabel(value?: string) {
  return value?.split(',').map(name => engineNames[name.trim()] || name.trim()).join(', ') || t('system.engineDisabled')
}
function versionLabel(value?: string) {
  return value && value !== 'unknown' ? value : t('system.unknown')
}

function formatStartedAt(iso: string): string {
  const d = new Date(iso)
  if (Number.isNaN(d.getTime())) return iso
  return d.toLocaleString(locale.value)
}

function formatUptime(totalSeconds: number): string {
  const sec = Math.max(0, Math.floor(totalSeconds))
  const days = Math.floor(sec / 86400)
  const hours = Math.floor((sec % 86400) / 3600)
  const minutes = Math.floor((sec % 3600) / 60)
  const seconds = sec % 60
  const parts: string[] = []
  if (days > 0) parts.push(t('system.uptimeDays', { n: days }))
  if (hours > 0 || days > 0) parts.push(t('system.uptimeHours', { n: hours }))
  if (minutes > 0 || hours > 0 || days > 0) parts.push(t('system.uptimeMinutes', { n: minutes }))
  if (parts.length === 0) return t('system.uptimeSeconds', { n: seconds })
  if (seconds > 0 && days === 0) parts.push(t('system.uptimeSeconds', { n: seconds }))
  return parts.join(' ')
}

// Methods
const loadInfo = async () => {
  try {
    loading.value = true
    error.value = ''
    const { data } = await getSystemInfo()
    if (!data) throw new Error(t('system.messages.fetchFailed'))
    systemInfo.value = data
    loadedAt.value = uptimeTick.value = performance.now()
  } catch (err: any) {
    error.value = err?.message || t('system.messages.networkError')
  } finally {
    loading.value = false
  }
}

// Lifecycle
onMounted(() => {
  loadInfo()
  uptimeTicker = setInterval(() => {
    uptimeTick.value = performance.now()
  }, 1000)
})

onUnmounted(() => {
  if (uptimeTicker) {
    clearInterval(uptimeTicker)
    uptimeTicker = null
  }
})
</script>

<style lang="less" scoped>
@import (reference) '@/components/css/settings-section.less';

.system-info {
  width: 100%;
}

.section-header {
  .settings-section-header();
}

.loading-inline {
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 40px 0;
  justify-content: center;
  color: var(--td-text-color-secondary);
  font-size: var(--app-text-base);
}

.error-inline {
  padding: 20px 0;
}

.settings-group {
  display: flex;
  flex-direction: column;
  gap: 0;
}

.setting-row {
  .setting-row();
}

.setting-info {
  .setting-info();
}

.setting-control {
  .setting-control();

  .info-value {
    font-size: var(--app-text-base);
    color: var(--td-text-color-primary);
    text-align: right;
    word-break: break-word;

    .commit-info {
      color: var(--td-text-color-placeholder);
      font-size: var(--app-text-sm);
      margin-left: 6px;
    }
  }
}
</style>
