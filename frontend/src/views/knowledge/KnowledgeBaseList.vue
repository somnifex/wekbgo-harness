<template>
  <div class="kb-list-container">
    <div class="kb-list-content">
      <div class="header" style="--wails-draggable: drag">
        <div class="header-title" style="--wails-draggable: drag">
          <div class="title-row" style="--wails-draggable: drag">
            <h2 style="--wails-draggable: drag">
              <ResourceIcon type="knowledge" :size="24" />
              {{ $t('knowledgeBase.title') }}
            </h2>
            <div class="header-actions" :class="{ 'header-actions-harness': authStore.isHarnessMode }" style="--wails-draggable: no-drag">
              <ResourceListToolbar v-if="authStore.isHarnessMode" hide-scopes v-model="listScope" v-model:query="keyword" />
              <ResourceSortControl v-model="selectedResourceSort" />
              <t-tooltip :content="$t('knowledgeList.create')" placement="bottom">
                 <t-button theme="primary" size="small" class="header-action-btn"
                   data-guide="kb-list-create" style="--wails-draggable: no-drag" @click="handleCreateKnowledgeBase">
                   <template #icon><FolderPlus :size="16" aria-hidden="true" /></template>
                  {{ $t('knowledgeList.create') }}
                 </t-button>
               </t-tooltip>
             </div>
          </div>
        </div>
      </div>
      <ResourceListToolbar v-if="!authStore.isHarnessMode" v-model="listScope" v-model:query="keyword" :count-all="kbs.length"
      :count-mine="created.length" :count-direct="direct.length" :count-favorites="kbFavoritesCount"
      :count-recents="kbRecentsCount" />
      <div class="kb-list-main">
        <EmptyState v-if="keyword.trim() && !loading && filteredKnowledgeBases.length === 0" icon="search"
          :title="$t('common.noResult')">
          <t-button variant="outline" @click="keyword = ''">{{ $t('common.clear') }}</t-button>
        </EmptyState>
        <!-- 未初始化知识库提示 -->
        <div v-if="hasUninitializedKbs" class="warning-banner">
          <Info :size="16" aria-hidden="true" />
          <span>{{ $t('knowledgeList.uninitializedBanner') }}</span>
        </div>

        <!-- 骨架屏占位 -->
        <div v-if="loading && kbs.length === 0" class="kb-card-wrap">
          <div v-for="n in 6" :key="'skel-' + n" class="kb-card kb-card-skeleton is-skeleton">
            <div class="card-header">
              <t-skeleton animation="gradient" :row-col="[{ width: '60%', height: '20px' }]" />
            </div>
            <div class="card-content">
              <t-skeleton animation="gradient"
                :row-col="[{ width: '100%', height: '14px' }, { width: '80%', height: '14px' }]" />
            </div>
            <div class="card-bottom">
              <t-skeleton animation="gradient"
                :row-col="[[{ width: '28px', height: '28px', type: 'rect' }, { width: '28px', height: '28px', type: 'rect' }]]" />
            </div>
          </div>
        </div>

        <div
          v-if="filteredKnowledgeBases.length > 0"
          class="kb-card-wrap">
          <template v-for="(kb, index) in filteredKnowledgeBases" :key="kb.id">
            <div v-if="index === 0 || kbSectionOf(filteredKnowledgeBases[index - 1]) !== kbSectionOf(kb)"
              class="kb-section-header" role="button" tabindex="0" :aria-expanded="!isKbSectionCollapsed(kbSectionOf(kb))"
              @click="toggleKbSection(kbSectionOf(kb))" @keydown.enter.prevent="toggleKbSection(kbSectionOf(kb))"
              @keydown.space.prevent="toggleKbSection(kbSectionOf(kb))">
              <span>{{ t('resourceFilter.' + kbSectionOf(kb)) }}</span>
              <span class="kb-section-count">{{ sectionCounts[kbSectionOf(kb)] }}</span>
              <component :is="isKbSectionCollapsed(kbSectionOf(kb)) ? ChevronRight : ChevronDown" :size="14" aria-hidden="true" />
            </div>
            <div v-show="!isKbSectionCollapsed(kbSectionOf(kb))" class="kb-card" :class="{
              'uninitialized': !isInitialized(kb),
              'kb-type-document': (kb.type || 'document') === 'document',
              'kb-type-faq': kb.type === 'faq',
              'highlight-flash': highlightedKbId !== null && highlightedKbId === kb.id
            }"
              :ref="el => { if (highlightedKbId !== null && highlightedKbId === kb.id && el) highlightedCardRef = el as HTMLElement }"
              role="link" tabindex="0" @keydown.enter.self.prevent="handleCardClick(kb)" @keydown.space.self.prevent="handleCardClick(kb)" @click="handleCardClick(kb)">
              <!-- 行尾收藏操作，与更多菜单分开。 -->
              <button type="button" class="kb-favorite-star" :class="{ 'is-favorited': isKbFavorited(kb.id) }"
                :aria-label="$t('resourceFilter.favorites')" :aria-pressed="isKbFavorited(kb.id)" @click.stop="toggleFavoriteKb(kb.id, $event)">
                <Star :fill="isKbFavorited(kb.id) ? 'currentColor' : 'none'" :size="14" aria-hidden="true" />
              </button>
              <!-- 卡片头部 -->
              <div class="card-header">
                <KbTypeAvatar :type="kb.type" />
                <span class="card-title" :title="kb.name">
                  <span class="card-title-text">{{ kb.name }}</span>
                </span>
                <!-- The card menu always exists when the card is visible: pin
                     is now per-user and available to anyone who can see the KB
                     (backend route only requires KB read access). Settings and deletion check their respective permissions. -->
                <t-popup :visible="openKbMenuId === kb.id" @visible-change="(visible: boolean) => setOpenKbMenu(kb.id, visible)"
                  overlayClassName="card-more-popup" trigger="click" destroy-on-close placement="bottom-right">
                  <button type="button" :aria-label="$t('common.expand')" class="more-wrap" @click.stop
                    :class="{ 'active-more': openKbMenuId === kb.id }" :aria-expanded="openKbMenuId === kb.id" aria-haspopup="true">
                    <Ellipsis :size="16" aria-hidden="true" />
                  </button>
                  <template #content>
                    <div class="popup-menu" @click.stop>
                      <div class="popup-menu-item" @click.stop="handleTogglePinById(kb.id)">
                        <Pin class="menu-icon" :fill="kb.is_pinned ? 'currentColor' : 'none'" :size="16" aria-hidden="true" />
                        <span>{{ kb.is_pinned ? $t('knowledgeList.pin.unpin') : $t('knowledgeList.pin.pin') }}</span>
                      </div>
                      <div v-if="canDuplicateKBCard(kb)" class="popup-menu-item"
                        @click.stop="handleDuplicateById(kb.id)">
                        <Copy class="menu-icon" :size="16" aria-hidden="true" />
                        <span>{{ $t('knowledgeList.menu.duplicate') }}</span>
                      </div>
                      <div v-if="kb.allowed_actions?.includes('member.manage')" class="popup-menu-item" @click.stop="openPermissions(kb)">
                          <ShieldCheck class="menu-icon" :size="16" aria-hidden="true" /><span>{{ t('resourceFilter.access') }}</span>
                      </div>
                      <div v-if="canManageKBCard(kb)" class="popup-menu-item" @click.stop="handleSettingsById(kb.id)">
                        <Settings class="menu-icon" :size="16" aria-hidden="true" />
                        <span>{{ $t('knowledgeBase.settings') }}</span>
                      </div>
                      <div v-if="kb.allowed_actions?.includes('kb.delete')" class="popup-menu-item delete" @click.stop="handleDeleteById(kb.id)">
                        <Trash2 class="menu-icon" :size="16" aria-hidden="true" />
                        <span>{{ $t('common.delete') }}</span>
                      </div>
                    </div>
                  </template>
                </t-popup>
              </div>

              <!-- 卡片内容 -->
              <div class="card-content">
                <div class="card-description" :class="{ 'is-empty': !kb.description }" :title="kb.description || $t('knowledgeBase.noDescription')">
                  {{ kb.description || $t('knowledgeBase.noDescription') }}
                </div>
              </div>

              <!-- 卡片底部 -->
              <div class="card-bottom">
                <div class="bottom-left">
                  <div class="feature-badges">
                    <t-tooltip
                      :content="kb.type === 'faq' ? $t('knowledgeEditor.basic.typeFAQ') : $t('knowledgeEditor.basic.typeDocument')"
                      placement="top">
                      <div class="feature-badge is-count"
                        :class="{ 'type-document': (kb.type || 'document') === 'document', 'type-faq': kb.type === 'faq' }">
                        <component :is="kb.type === 'faq' ? MessageCircleQuestion : FileText" :size="14" aria-hidden="true" />
                        <span class="badge-count">{{ kbCountLabel(kb) }}</span>
                        <LoaderCircle v-if="kb.isProcessing" class="processing-icon" :size="12" aria-hidden="true" />
                      </div>
                    </t-tooltip>
                    <div v-if="isWikiKb(kb)" class="feature-badge wiki">
                      <KbWikiBadge />
                    </div>
                    <t-tooltip v-if="kb.extract_config?.enabled" :content="$t('knowledgeList.features.knowledgeGraph')"
                      placement="top">
                      <div class="feature-badge kg">
                        <Network :size="14" aria-hidden="true" />
                      </div>
                    </t-tooltip>
                    <t-tooltip v-if="kb.vlm_config?.enabled" :content="$t('knowledgeList.features.multimodal')"
                      placement="top">
                      <div class="feature-badge multimodal">
                        <ImageIcon :size="14" aria-hidden="true" />
                      </div>
                    </t-tooltip>
                    <t-tooltip v-if="kb.question_generation_config?.enabled"
                      :content="$t('knowledgeList.features.questionGeneration')" placement="top">
                      <div class="feature-badge question">
                        <CircleHelp :size="14" aria-hidden="true" />
                      </div>
                    </t-tooltip>
                  </div>
                </div>
              </div>
            </div>
          </template>
        </div>
        <EmptyState v-if="!keyword.trim() && ['all', 'mine', 'direct'].includes(listScope) && filteredKnowledgeBases.length === 0 && !loading" :title="$t('knowledgeList.empty.title')">
          <template #icon><ResourceIcon type="knowledge" :size="32" /></template>
          <t-button theme="primary" class="kb-create-btn"
            data-guide="kb-list-create" @click="handleCreateKnowledgeBase">
            <template #icon><FolderPlus :size="16" aria-hidden="true" /></template>
            {{ $t('knowledgeList.create') }}
          </t-button>
        </EmptyState>

        <!-- 收藏空状态：不放创建按钮——「没有收藏」 ≠ 「没有知识库」，
             正确引导是「去星标一下」，不是「再建一个」。 -->
        <EmptyState v-if="!keyword.trim() && listScope === 'favorites' && filteredKnowledgeBases.length === 0 && !loading" icon="star" :title="$t('knowledgeList.empty.favoritesTitle')"
          :description="$t('knowledgeList.empty.favoritesDescription')" />

        <!-- 最近空状态：同理，引导是「去打开一个」。 -->
        <EmptyState v-if="!keyword.trim() && listScope === 'recents' && filteredKnowledgeBases.length === 0 && !loading" icon="history" :title="$t('knowledgeList.empty.recentsTitle')"
          :description="$t('knowledgeList.empty.recentsDescription')" />

      </div>
    </div>

    <KBPermissions v-if="permissionKB" :key="permissionKB.id" v-bind="permissionKB" @close="permissionKB=null" @saved="permissionKB=null;fetchList(true)" />
    <ContextualGuide tour="kbList" :when="showKbListContextualGuide" />
  </div>
</template>

<script setup lang="ts">
import {
  ChevronDown, ChevronRight, CircleHelp, Copy, Ellipsis, FileText, FolderPlus, Image as ImageIcon,
  Info, LoaderCircle, MessageCircleQuestion, Network, Pin, Settings, ShieldCheck, Star, Trash2,
} from 'lucide-vue-next'
import KBPermissions from './components/KBPermissions.vue'
import { useAssistantDataChange } from '@/utils/assistantDataChange'
import { onMounted, onUnmounted, ref, computed, watch, nextTick } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import EmptyState from '@/components/EmptyState.vue'
import ResourceIcon from '@/components/icons/ResourceIcon.vue'
import { useConfirmDelete } from '@/components/settings/useConfirmDelete'
import { deleteKnowledgeBase, duplicateKnowledgeBase } from '@/api/knowledge-base'
import { useChatResourcesStore } from '@/stores/chatResources'
import { formatStringDate } from '@/utils/index'
import { useUIStore } from '@/stores/ui'
import { useAuthStore } from '@/stores/auth'
import { KB_SAVED_EVENT, type KbSavedDetail, useKnowledgeBaseActions } from '@/composables/useKnowledgeBaseActions'
import KbWikiBadge from './components/KbWikiBadge.vue'
import KbTypeAvatar from './components/KbTypeAvatar.vue'
import ResourceListToolbar from '@/components/ResourceListToolbar.vue'
import { matchesResourceQuery } from '@/utils/resourceListSearch'
import ContextualGuide from '@/components/ContextualGuide.vue'
import ResourceSortControl from '@/components/ResourceSortControl.vue'
import { isContextualGuideDone } from '@/config/contextualGuides'
import { canManageKb as canManageKBCard, isKbInitialized as isInitialized } from '@/composables/knowledgeBaseSidebarHelpers'
import { useI18n } from 'vue-i18n'
import { useListUrlState } from '@/composables/useListUrlState'
import { useResourcePins } from '@/composables/useResourcePins'
import {
  DEFAULT_RESOURCE_SORT,
  sortResourcesWithinGroups,
  type ResourceSortAccessors,
  type ResourceSortValue,
} from '@/utils/resourceSorting'

const router = useRouter()
const route = useRoute()
const uiStore = useUIStore()
const authStore = useAuthStore()
const chatResources = useChatResourcesStore()
const { t } = useI18n()
const permissionKB = ref<{id:string;name:string}|null>(null)
function openPermissions(kb: KB) {
  if (!kbResourceIndex.value.get(kb.id)?.allowed_actions?.includes('member.manage')) return
  openKbMenuId.value = null
  permissionKB.value = { id: kb.id, name: kb.name }
}
const selectedResourceSort = ref<ResourceSortValue>(DEFAULT_RESOURCE_SORT)
const { scope: listScope, creator: creatorFilter, query: keyword } = useListUrlState({
  defaultScope: 'all',
  defaultCreator: 'all',
})
const pins = useResourcePins()

interface KB {
  directly_granted?: boolean;
  allowed_actions?: string[];
  id: string;
  name: string;
  description?: string;
  updated_at?: string;
  created_at?: string;
  pinned_at?: string;
  embedding_model_id?: string;
  summary_model_id?: string;
  type?: 'document' | 'faq';
  vlm_config?: { enabled?: boolean; model_id?: string };
  extract_config?: { enabled?: boolean };
  storage_provider_config?: { provider?: string };
  question_generation_config?: { enabled?: boolean; question_count?: number };
  knowledge_count?: number;
  chunk_count?: number;
  isProcessing?: boolean;
  processing_count?: number;
  is_pinned?: boolean;
  creator_id?: string;
  creator_name?: string;
}

const flatKnowledgeBaseSortAccessors: ResourceSortAccessors<any> = {
  getName: item => item?.name,
  getUpdatedAt: item => item?.updated_at ,
  getCreatedAt: item => item?.created_at ,
}

// 侧栏和卡片共用全量快照，创建者筛选只影响总览。
const kbs = computed<KB[]>(() => chatResources.rawKnowledgeBases
  .filter(kb => creatorFilter.value === 'all' ||
    (kb.creator_id && isMyKb(kb) === (creatorFilter.value === 'mine')))
  .map(kb => ({
    ...kb,
    updated_at: kb.updated_at ? formatStringDate(new Date(kb.updated_at)) : '',
    isProcessing: !!kb.is_processing,
    processing_count: kb.processing_count || 0,
  })))
const loading = ref(false)
const confirmDelete = useConfirmDelete()
const openKbMenuId = ref<string | null>(null)
const highlightedKbId = ref<string | null>(null)
const highlightedCardRef = ref<HTMLElement | null>(null)
let uploadRefreshTimer: ReturnType<typeof setTimeout> | null = null

const created = computed(() => kbs.value.filter(isMyKb))
const direct = computed(() => kbs.value.filter(kb => kb.directly_granted))
const kbResourceIndex = computed(() => new Map(kbs.value.map(kb => [kb.id, kb])))
function accessibleEntries(entries: readonly { id: string; type: string }[]) {
  return entries.filter(e => e.type === 'kb').map(e => kbResourceIndex.value.get(e.id)).filter((kb): kb is KB => !!kb)
}
const favoritesList = computed(() => accessibleEntries(pins.favorites.value))
const recentsList = computed(() => accessibleEntries(pins.recents.value))
const kbFavoritesCount = computed(() => favoritesList.value.length)
const kbRecentsCount = computed(() => recentsList.value.length)
type KbSectionKey = 'mine' | 'direct' | 'allUsers' | 'pinned' | 'recents' | 'favorites'
function kbSectionOf(kb: KB): KbSectionKey {
  if (listScope.value === 'recents' || listScope.value === 'favorites') return listScope.value
  if (kb.is_pinned) return 'pinned'
  return isMyKb(kb) ? 'mine' : kb.directly_granted ? 'direct' : 'allUsers'
}
const unsearchedFilteredKnowledgeBases = computed<KB[]>(() => {
  const items = ({ mine: created.value, direct: direct.value, favorites: favoritesList.value,
    recents: recentsList.value } as Record<string, KB[]>)[listScope.value]
  if (items && ['favorites', 'recents'].includes(listScope.value) && selectedResourceSort.value === DEFAULT_RESOURCE_SORT) return items
  return sortResourcesWithinGroups(Array.isArray(items) ? items : kbs.value, selectedResourceSort.value, kbSectionOf,
    ['pinned','mine','direct','allUsers','favorites','recents'], flatKnowledgeBaseSortAccessors)
})
const sectionCounts = computed(() => {
  const counts = { pinned: 0, mine: 0, direct: 0, allUsers: 0, favorites: 0, recents: 0 }
  for (const kb of filteredKnowledgeBases.value) counts[kbSectionOf(kb)]++
  return counts
})
const collapsedKbSections = ref<Set<KbSectionKey>>(new Set())
const isKbSectionCollapsed = (key: KbSectionKey) => {
  return collapsedKbSections.value.has(key)
}
const toggleKbSection = (key: KbSectionKey) => {
  // 重新赋一个新的 Set 是为了让 ref 的 .value 身份变化触发模板重渲染；
  // 直接 .add/.delete 在 Vue 3 的 reactive Set 里也能 work，但 ref(Set) 的
  // 内层代理行为在不同版本上略有差异，整体替换最稳。
  const next = new Set(collapsedKbSections.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  collapsedKbSections.value = next
}
const filteredKnowledgeBases = computed(() => unsearchedFilteredKnowledgeBases.value.filter(item => matchesResourceQuery(item, keyword.value)))

const showKbListEmpty = computed(() => {
  if (loading.value || keyword.value.trim()) return false
  if (['all', 'mine', 'direct'].includes(listScope.value) && filteredKnowledgeBases.value.length === 0) return true
  return false
})

const showKbListContextualGuide = computed(
  () => showKbListEmpty.value && !uiStore.showKBEditorModal,
)

watch(kbResourceIndex, () => {
  if (permissionKB.value && !kbResourceIndex.value.get(permissionKB.value.id)?.allowed_actions?.includes('member.manage')) {
    permissionKB.value = null
  }
})

function openRequestedPermissions() {
  const id = route.query.permissions
  if (typeof id !== 'string' || loading.value) return
  const kb = kbResourceIndex.value.get(id)
  if (kb?.allowed_actions?.includes('member.manage')) openPermissions(kb)
  else MessagePlugin.warning(t('kbPermissions.loadFailed'))
  const { permissions: _, ...query } = route.query
  void router.replace({ query })
}

let listVersion = 0
const fetchList = (force = false) => {
  const version = ++listVersion
  loading.value = true
  return chatResources.ensureKnowledgeBases(force)
    .catch(() => { MessagePlugin.error(t('menu.knowledgeBasesLoadFailed')) })
    .finally(() => { if (version === listVersion) loading.value = false })
}
watch(() => route.query.permissions, id => {
  if (typeof id === 'string') void fetchList(true).then(openRequestedPermissions)
})
watch(listScope, (value) => {
  if (!['all', 'mine', 'direct', 'favorites', 'recents'].includes(value)) listScope.value = 'all'
}, { immediate: true })
// Document and FAQ changes move the counts on the cards. Deletes and moves
// finish in the background, so look again once they likely have.
let settleTimer: ReturnType<typeof setTimeout> | undefined
useAssistantDataChange((changes) => {
  void fetchList(true)
  if (changes.some(change => ['knowledge.delete', 'knowledge.batch_delete', 'knowledge.move'].includes(change.operation))) {
    clearTimeout(settleTimer)
    settleTimer = setTimeout(() => { void fetchList(true) }, 5000)
  }
}, { areas: ['knowledge_base', 'knowledge', 'faq'] })
onUnmounted(() => clearTimeout(settleTimer))

onMounted(() => {
  fetchList(!!route.query.permissions).then(() => {
    if (route.query.permissions) return openRequestedPermissions()
    // 检查路由参数中是否有需要高亮的知识库ID
    const highlightKbId = route.query.highlightKbId as string
    if (highlightKbId) {
      triggerHighlightFlash(highlightKbId)
      // Drop the transient highlight param but preserve other state
      // (scope / creator / q) so refreshing doesn't reset the user's view.
      const { highlightKbId: _drop, ...rest } = route.query
      router.replace({ query: rest })
    }
  })

  window.addEventListener('knowledgeFileUploaded', handleUploadFinishedEvent as EventListener)
  window.addEventListener(KB_SAVED_EVENT, handleKbSavedEvent as EventListener)
})

onUnmounted(() => {
  window.removeEventListener('knowledgeFileUploaded', handleUploadFinishedEvent as EventListener)
  window.removeEventListener(KB_SAVED_EVENT, handleKbSavedEvent as EventListener)

  if (uploadRefreshTimer) {
    clearTimeout(uploadRefreshTimer)
    uploadRefreshTimer = null
  }
})

// 监听路由变化，处理从其他页面跳转过来的高亮需求
watch(() => route.query.highlightKbId, (newKbId) => {
  if (newKbId && typeof newKbId === 'string' && kbs.value.length > 0) {
    triggerHighlightFlash(newKbId)
    const { highlightKbId: _drop, ...rest } = route.query
    router.replace({ query: rest })
  }
})

function setOpenKbMenu(id: string, visible: boolean) {
  if (visible) openKbMenuId.value = id
  else if (openKbMenuId.value === id) openKbMenuId.value = null
}

function kbCountLabel(kb: { type?: string; chunk_count?: number; knowledge_count?: number }): string {
  const isFaq = kb.type === 'faq'
  const count = (isFaq ? kb.chunk_count : kb.knowledge_count) ?? '—'
  return t(isFaq ? 'mentionDetail.faqCount' : 'knowledgeBase.documentCount', { count })
}

function canDuplicateKBCard(kb: KB): boolean {
  return !!kb.allowed_actions?.includes('asset.download')
}

// 创建者仅用于展示归属徽章。
function isMyKb(kb: { creator_id?: string }): boolean {
  const userId = authStore.user?.id || ''
  return !!(kb.creator_id && userId && kb.creator_id === userId)
}
const handleSettingsById = (id: string) => {
  openKbMenuId.value = null
  goSettings(id)
}

const handleDeleteById = (id: string) => {
  openKbMenuId.value = null
  const kb = kbs.value.find(k => k.id === id)
  if (kb) requestDelete(kb)
}

const { openKnowledgeBase, openCreateKnowledgeBase, togglePin: togglePinKb } = useKnowledgeBaseActions()

const handleTogglePinById = async (id: string) => {
  openKbMenuId.value = null
  await togglePinKb(id)
}

const handleDuplicateById = async (id: string) => {
  openKbMenuId.value = null
  await duplicateKB(id)
}

const duplicateKB = async (id: string) => {
  if (!kbs.value.some(kb => kb.id === id && canDuplicateKBCard(kb))) return
  try {
    const res: any = await duplicateKnowledgeBase(id)
    if (res?.success) {
      const newKbId = res.data?.target_id || res.data?.knowledge_base?.id
      MessagePlugin.success(t('knowledgeList.messages.duplicateSuccess'))
      await fetchList(true)
      if (newKbId) {
        triggerHighlightFlash(newKbId)
      }
    } else {
      MessagePlugin.error(res?.message || t('knowledgeList.messages.duplicateFailed'))
    }
  } catch (e: any) {
    MessagePlugin.error(e?.message || t('knowledgeList.messages.duplicateFailed'))
  }
}

const requestDelete = (kb: KB) => {
  const canDelete = () => kbs.value.some(current => current.id === kb.id && current.allowed_actions?.includes('kb.delete'))
  if (!canDelete()) return
  confirmDelete({
    title: t('knowledgeList.delete.confirmTitle'),
    body: t('knowledgeList.delete.confirmMessage', { name: kb.name }),
    onConfirm: async () => {
      if (!canDelete()) return
      try {
        const res: any = await deleteKnowledgeBase(kb.id)
        if (res.success) {
          MessagePlugin.success(t('knowledgeList.messages.deleted'))
          fetchList(true)
        } else {
          MessagePlugin.error(res.message || t('knowledgeList.messages.deleteFailed'))
        }
      } catch (e: any) {
        MessagePlugin.error(e?.message || t('knowledgeList.messages.deleteFailed'))
      }
    },
  })
}

const isWikiKb = (kb: unknown) =>
  !!(kb as { indexing_strategy?: { wiki_enabled?: boolean } } | null | undefined)?.indexing_strategy?.wiki_enabled

// 计算是否有未初始化的知识库
const hasUninitializedKbs = computed(() => {
  return filteredKnowledgeBases.value.some(kb => canManageKBCard(kb) && !isInitialized(kb))
})

const handleCardClick = (kb: KB) => {
  openKnowledgeBase(kb)
}

// toggleFavoriteKb is the click handler for the star icon rendered on
// each card. Stops propagation so it doesn't bubble into the card's
// own @click which would open the KB.
const toggleFavoriteKb = (kbId: string, evt?: Event) => {
  evt?.stopPropagation()
  pins.toggleFavorite('kb', kbId)
}
const isKbFavorited = (kbId: string) => pins.isFavorite('kb', kbId)

const goDetail = (id: string) => {
  router.push(`/platform/knowledge-bases/${id}`)
}

const goSettings = (id: string) => {
  // 使用模态框打开设置
  uiStore.openKBSettings(id)
}

// 创建知识库
const handleCreateKnowledgeBase = () => {
  openCreateKnowledgeBase('document')
}

// 知识库编辑器成功回调（创建或编辑成功）
const handleKbSavedEvent = (event: CustomEvent<KbSavedDetail>) => {
  const kbId = event.detail?.kbId
  if (!kbId) return
  const shouldOpenDetailForUploadGuide = event.detail.mode === 'create' && !isContextualGuideDone('kbDetail')
  nextTick(() => {
    if (shouldOpenDetailForUploadGuide && kbId && !uiStore.showKBEditorModal) {
      goDetail(kbId)
    }
    // 如果是从路由参数中获取的高亮ID，触发闪烁效果
    if (route.query.highlightKbId === kbId) {
      triggerHighlightFlash(kbId)
      const { highlightKbId: _drop, ...rest } = route.query
      router.replace({ query: rest })
    }
  })
}

// 触发高亮闪烁效果
const triggerHighlightFlash = (kbId: string) => {
  highlightedKbId.value = kbId
  nextTick(() => {
    if (highlightedCardRef.value) {
      // 滚动到高亮的卡片
      highlightedCardRef.value.scrollIntoView({
        behavior: 'smooth',
        block: 'center'
      })
    }
    // 3秒后清除高亮
    setTimeout(() => {
      highlightedKbId.value = null
    }, 3000)
  })
}

const handleUploadFinishedEvent = (event: Event) => {
  const detail = (event as CustomEvent<{ kbId?: string | number; settled?: boolean }>).detail
  if (!detail?.kbId) return
  // Counts only need the batch's final refresh; a forced reload every couple
  // of seconds mid-batch would also close any open card menu.
  if (detail.settled === false) return
  if (uploadRefreshTimer) {
    clearTimeout(uploadRefreshTimer)
  }
  uploadRefreshTimer = setTimeout(() => {
    fetchList(true)
    uploadRefreshTimer = null
  }, 800)
}
// A new search reveals matching rows even if their group was previously collapsed.
watch(keyword, () => { collapsedKbSections.value = new Set() })
</script>

<style scoped lang="less">
@import (reference) '@/components/css/resource-card.less';

.kb-list-container {
  flex: 1;
  min-width: 0;
  min-height: 0;
  height: 100%;
  display: flex;
}

.kb-list-content { .resource-list-content(); }

.header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  margin-bottom: 16px;
  padding-right: 28px;

  .header-title {
    display: flex;
    flex-direction: column;
    gap: 4px;
  }

  .title-row {
    display: flex;
    align-items: center;
    gap: 8px;
  }

  h2 {
    display: flex;
    align-items: center;
    gap: 8px;
    margin: 0;
    color: var(--td-text-color-primary);
    font-family: var(--app-font-family);
    font-size: var(--app-text-4xl);
    font-weight: 600;
    line-height: 32px;
  }

}

.kb-list-main {
  .resource-list-main();
  .kb-create-btn { scroll-margin-block: 10px; }
}

.kb-list-main-loading {
  display: flex;
  align-items: center;
  justify-content: center;
  min-height: 200px;
  padding: 12px;
  background: var(--td-bg-color-container);
}

.header-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;
}

.warning-banner {
  display: flex;
  align-items: center;
  gap: 8px;
  padding: 12px 16px;
  margin-bottom: 20px;
  background: var(--td-warning-color-light);
  border: 1px solid var(--td-warning-color-focus);
  border-radius: var(--app-radius-sm);
  color: var(--td-warning-color);
  font-family: var(--app-font-family);
  font-size: var(--app-text-base);

  .lucide {
    color: var(--td-warning-color);
    flex-shrink: 0;
  }
}

.kb-card-wrap {
  .resource-card-grid();
}

.kb-section-header {
  .resource-section-header();
}

.kb-card {
  .resource-card();
  .resource-card-footer();

  :deep(.kb-type-avatar) {
    width: 16px;
    height: 16px;
    background: transparent;
    color: var(--td-text-color-secondary);
    transition: color var(--app-motion-fast);
  }

  @media (hover: hover) and (pointer: fine) {
    &:hover :deep(.kb-type-avatar) {
      --kb-icon-transform: translateY(-1px) scale(1.12);
    }
  }

  &:hover, &:focus-visible, &:has(:focus-visible) {
    :deep(.kb-type-avatar) { color: var(--td-text-color-primary); }
  }

  .card-description {
    font-size: var(--app-text-md);
    line-height: 20px;

    &.is-empty {
      font-size: var(--app-text-sm);
    }
  }

  .card-bottom {
    border-top: 0;
    padding-top: 4px;
  }

  :deep(.resource-origin-badge) {
    background: transparent;
    color: var(--td-text-color-secondary);
    font-weight: 400;
  }

  &.uninitialized {
    opacity: 0.9;
  }

  .kb-favorite-star {
    .resource-favorite-button();
    right: 8px;
  }

  // Keep the favorite state anchored to the outer edge even when other actions are hidden.
  &:has(.kb-favorite-star) {
    .more-wrap { right: 38px; }
  }

  .kb-favorite-star:not(.is-favorited), .more-wrap {
    opacity: 0;
    pointer-events: none;
    transition: opacity var(--app-motion-fast), background var(--app-motion-fast);
  }

  // Mouse clicks retain focus, but only keyboard focus should keep actions visible.
  &:hover, &:focus-visible, &:has(:focus-visible) {
    .kb-favorite-star, .more-wrap {
      opacity: 1;
      pointer-events: auto;
    }
  }

  .more-wrap.active-more {
    opacity: 1;
    pointer-events: auto;
  }

  @media (hover: none) {
    .kb-favorite-star, .more-wrap {
      opacity: 1;
      pointer-events: auto;
    }
  }

  @media (prefers-reduced-motion: reduce) {
    :deep(.kb-type-avatar) { transition: none; }
    .kb-favorite-star, .more-wrap { transition: none; }
  }
}

/* 三个列表卡片统一：描述字体 */
.bottom-left {
  display: flex;
  align-items: center;
  gap: 8px;
  flex: 1;
  min-width: 0;
}

.bottom-right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-shrink: 0;

  .card-time {
    font-size: var(--app-text-sm);
    color: var(--td-text-color-placeholder);
  }
}

.feature-badge {
  .resource-feature-badge();

  .processing-icon {
    animation: wk-spin 1s linear infinite;
  }

  &.role-admin {
    background: color-mix(in srgb, var(--td-brand-color) 10%, transparent);
    color: var(--td-brand-color-active);

    &:hover {
      background: color-mix(in srgb, var(--td-brand-color) 15%, transparent);
    }
  }

  &.role-editor {
    background: color-mix(in srgb, var(--td-warning-color) 10%, transparent);
    color: var(--td-warning-color);

    &:hover {
      background: color-mix(in srgb, var(--td-warning-color) 15%, transparent);
    }
  }

  &.role-viewer {
    background: var(--td-bg-color-container-hover);
    color: var(--td-text-color-secondary);

    &:hover {
      background: var(--td-bg-color-component);
    }
  }
}

.kb-card.highlight-flash {
  outline: 2px solid var(--app-focus-border);
  outline-offset: 2px;
}

// 删除确认对话框样式
:deep(.t-dialog__position.t-dialog--top) {
  padding-top: 40vh !important;
}

.resource-list-header();

.header .header-action-btn {
  border-radius: var(--app-radius-sm);
  color: var(--app-on-brand);
  background: var(--td-brand-color);
  &:hover:not(:disabled) { background: var(--td-brand-color-hover); }
  &:active:not(:disabled) { background: var(--td-brand-color-active); }
}

</style>
