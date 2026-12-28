<template>
  <div
    class="aside_box"
    :class="{
      'aside_box--collapsed': uiStore.sidebarCollapsed,
      'aside_box--resizing': uiStore.sidebarResizing,
    }"
  >
    <!-- 展开态顶栏：Logo + 全局搜索 + 折叠按钮 -->
    <div v-if="!uiStore.sidebarCollapsed" class="logo_row">
      <router-link class="logo_box" to="/platform/knowledge-bases">
        <BrandLogo />
        <sup v-if="isHarnessEdition" class="harness-badge">Harness</sup>
      </router-link>
      <div class="logo_actions">
        <t-tooltip placement="bottom">
          <template #content>
            <span class="cmdk-tip">
              <span class="cmdk-tip-label">{{ t('menu.search') }}</span>
              <span class="cmdk-tip-keys">{{ cmdModKeyLabel }}K</span>
            </span>
          </template>
          <button
            type="button"
            class="header-icon-btn"
            :aria-label="t('menu.search')"
            @click="commandPaletteStore.openPalette('')"
          >
            <Search
              :size="16"
              aria-hidden="true"
            />
          </button>
        </t-tooltip>
        <button
          type="button"
          class="sidebar-toggle"
          :title="t('menu.collapseSidebar')"
          :aria-label="t('menu.collapseSidebar')"
          @click="uiStore.toggleSidebar"
        >
          <PanelLeftClose
            :size="16"
            aria-hidden="true"
          />
        </button>
      </div>
    </div>

    <!-- 折叠态顶栏：展开按钮 -->
    <t-tooltip v-else :content="t('menu.expandSidebar')" placement="right">
      <button
        type="button"
        class="menu_item sidebar-toggle-item"
        :aria-label="t('menu.expandSidebar')"
        @click="uiStore.toggleSidebar"
      >
        <div class="menu_item-box">
          <div class="menu_icon">
            <PanelLeftOpen
              class="icon icon--toggle"
              :size="16"
              aria-hidden="true"
            />
          </div>
        </div>
      </button>
    </t-tooltip>

    <!-- 侧栏边缘拖拽调宽，拖窄时自动收缩 -->
    <PanelResizeHandle
      edge="right"
      :label="t('knowledgeStages.resizeDrawer')"
      :value="uiStore.sidebarDisplayWidth"
      :min="SIDEBAR_COLLAPSED_WIDTH"
      :max="SIDEBAR_MAX_WIDTH"
      @start="startSidebarResize"
      @resize="resizeSidebar"
      @end="uiStore.sidebarResizing = false"
    />

    <!-- 中间导航区：折叠态搜索 + 全部知识库固定入口 + 全部可见知识库列表 -->
    <div class="menu_top">
      <div v-if="uiStore.sidebarCollapsed" class="menu_box menu_box--cmdk">
        <t-tooltip placement="right">
          <template #content>
            <span class="cmdk-tip">
              <span class="cmdk-tip-label">{{ t('menu.search') }}</span>
              <span class="cmdk-tip-keys">{{ cmdModKeyLabel }}K</span>
            </span>
          </template>
          <button
            type="button"
            class="menu_item menu_item--cmdk"
            :aria-label="t('menu.search')"
            @click="commandPaletteStore.openPalette('')"
          >
            <div class="menu_item-box">
              <div class="menu_icon">
                <Search
                  class="icon"
                  :size="16"
                  aria-hidden="true"
                />
              </div>
            </div>
          </button>
        </t-tooltip>
      </div>

      <div class="menu_box menu_box--overview">
        <t-tooltip
          :content="t('menu.allKnowledgeBases')"
          placement="right"
          :disabled="!uiStore.sidebarCollapsed"
        >
          <button
            type="button"
            data-guide="nav-knowledge-bases"
            :aria-label="t('menu.allKnowledgeBases')"
            :aria-current="isKnowledgeBaseListActive ? 'page' : undefined"
            class="menu_item"
            :class="{ menu_item_active: isKnowledgeBaseListActive }"
            @click="goAllKnowledgeBases"
          >
            <div class="menu_item-box">
              <div class="menu_icon">
                <LibraryBig
                  class="icon"
                  :size="16"
                  aria-hidden="true"
                />
              </div>
              <span v-if="!uiStore.sidebarCollapsed" class="menu_title" :title="t('menu.allKnowledgeBases')">
                {{ t('menu.allKnowledgeBases') }}
              </span>
            </div>
          </button>
        </t-tooltip>
      </div>

      <div class="menu_kb_scroll">
        <KnowledgeBaseSidebar
          :collapsed="uiStore.sidebarCollapsed"
        />
      </div>
    </div>

    <!-- 底栏：用户菜单 -->
    <div class="menu_bottom">
      <UserMenu />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { LibraryBig, PanelLeftClose, PanelLeftOpen, Search } from 'lucide-vue-next'
import BrandLogo from '@/components/BrandLogo.vue'
import KnowledgeBaseSidebar from '@/components/KnowledgeBaseSidebar.vue'
import PanelResizeHandle from '@/components/PanelResizeHandle.vue'
import UserMenu from '@/components/UserMenu.vue'
import { useAuthStore } from '@/stores/auth'
import { useCommandPaletteStore } from '@/stores/commandPalette'
import { useDeploymentCapabilitiesStore } from '@/stores/deploymentCapabilities'
import { useUIStore } from '@/stores/ui'
import { SIDEBAR_COLLAPSED_WIDTH, SIDEBAR_MIN_WIDTH, SIDEBAR_MAX_WIDTH } from '@/utils/sidebarWidth'

const { t } = useI18n()
const route = useRoute()
const router = useRouter()
const authStore = useAuthStore()
const deploymentCapabilities = useDeploymentCapabilitiesStore()
const uiStore = useUIStore()
const commandPaletteStore = useCommandPaletteStore()

const isMacLike = typeof navigator !== 'undefined' && /Mac|iPod|iPhone|iPad/.test(navigator.platform || '')
const cmdModKeyLabel = isMacLike ? '⌘' : 'Ctrl'
const isHarnessEdition = ref(false)

const isKnowledgeBaseListActive = computed(() => route.name === 'knowledgeBaseList')

const goAllKnowledgeBases = () => {
  if (route.name === 'knowledgeBaseList' && !Object.keys(route.query).length) return
  router.push('/platform/knowledge-bases')
}

let sidebarResizeStartWidth = 0
const startSidebarResize = () => {
  sidebarResizeStartWidth = uiStore.sidebarDisplayWidth
  uiStore.sidebarResizing = true
}
const resizeSidebar = (delta: number, keyboard: boolean) => {
  if (keyboard && uiStore.sidebarCollapsed && delta > 0) {
    uiStore.expandSidebar()
  } else if (keyboard && uiStore.sidebarWidth === SIDEBAR_MIN_WIDTH && delta < 0) {
    uiStore.collapseSidebar()
  } else {
    uiStore.resizeSidebar(sidebarResizeStartWidth + delta)
  }
}

onMounted(() => {
  isHarnessEdition.value = authStore.isHarnessMode
  deploymentCapabilities.ensureLoaded().then(() => {
    if (deploymentCapabilities.edition === 'lite') {
      isHarnessEdition.value = true
      authStore.setHarnessMode(true)
    }
  }).catch(() => {})
})
</script>

<style lang="less" scoped>
.aside_box {
  --sidebar-inset-x: 10px;
  --sidebar-icon-size: 16px;
  --sidebar-icon-gap: 8px;

  min-width: 0;
  width: var(--sidebar-width, 260px);
  flex-shrink: 0;
  padding: 8px 6px 6px;
  background: var(--td-bg-color-sidebar);
  box-sizing: border-box;
  height: 100%;
  overflow: visible;
  display: flex;
  flex-direction: column;
  border-right: 1px solid var(--td-component-stroke);
  transition: width 0.25s ease, min-width 0.25s ease;
  position: relative;

  html.wails-desktop & {
    padding-top: 30px;
  }

  @media (prefers-reduced-motion: reduce) {
    transition: none;
  }

  &--resizing {
    transition: none;
  }

  &.aside_box--collapsed {
    min-width: 48px;
    width: 48px;
    padding: 8px 0 6px;
    overflow: visible;

    .menu_box {
      align-items: center;
    }

    .menu_item {
      justify-content: center;
      width: 32px;
      height: 32px;
      padding: 0;
      margin: 0 auto 6px;
      border-radius: var(--app-radius-sm);

      .menu_item-box {
        justify-content: center;
        width: auto;
      }

      .menu_icon {
        margin-right: 0;
      }
    }

    .menu_bottom {
      align-items: center;
    }

    .menu_kb_scroll {
      margin-right: 0;
      padding-right: 0;
    }
  }

  .logo_row {
    display: flex;
    align-items: center;
    justify-content: space-between;
    height: 39px;
    margin: 0 0 6px;
    flex-shrink: 0;
    padding: 0 2px 0 var(--sidebar-inset-x);
  }

  .logo_box {
    display: flex;
    align-items: center;
    flex: 1;
    min-width: 0;
    overflow: hidden;
    text-decoration: none;
    container-type: inline-size;
    --brand-size: clamp(16px, 13cqw, 20px);

    .harness-badge {
      margin-left: 2px;
      align-self: flex-start;
      margin-top: 2px;
      font-size: 9px;
      font-weight: 600;
      color: var(--td-text-color-placeholder);
      user-select: none;
      white-space: nowrap;
    }
  }

  .logo_actions {
    display: flex;
    align-items: center;
    gap: 2px;
    flex-shrink: 0;
  }

  .header-icon-btn,
  .sidebar-toggle {
    display: flex;
    align-items: center;
    justify-content: center;
    width: 28px;
    height: 28px;
    padding: 0;
    border: none;
    background: transparent;
    flex-shrink: 0;
    cursor: pointer;
    color: var(--td-text-color-secondary);
    border-radius: var(--app-radius-xs);
    transition: background-color var(--app-motion-base) ease, color var(--app-motion-base) ease;
    box-sizing: border-box;

    &:hover {
      background: var(--td-bg-color-container-hover);
      color: var(--td-text-color-primary);
    }
  }

  .menu_top {
    flex: 1;
    display: flex;
    flex-direction: column;
    min-height: 0;
    overflow: hidden;
  }

  .menu_box {
    display: flex;
    flex-direction: column;
    flex-shrink: 0;
  }

  .menu_kb_scroll {
    flex: 1;
    min-height: 0;
    overflow-y: auto;
    overflow-x: hidden;
    margin-right: -6px;
    padding-right: 6px;
    scrollbar-width: thin;
    scrollbar-color: transparent transparent;
    transition: scrollbar-color var(--app-motion-base) ease;

    &::-webkit-scrollbar {
      width: 6px;
    }

    &::-webkit-scrollbar-track {
      background: transparent;
    }

    &::-webkit-scrollbar-thumb {
      background-color: transparent;
      border-radius: var(--app-radius-sm);
      transition: background-color var(--app-motion-base) ease;
    }

    &:hover {
      scrollbar-color: var(--td-scrollbar-color) transparent;

      &::-webkit-scrollbar-thumb {
        background-color: var(--td-scrollbar-color);
      }
    }

    &::-webkit-scrollbar-thumb:hover {
      background-color: var(--td-scrollbar-hover-color);
    }
  }

  .menu_bottom {
    flex-shrink: 0;
    display: flex;
    flex-direction: column;
    padding-top: 6px;
  }

  .menu_item {
    cursor: pointer;
    display: flex;
    align-items: center;
    justify-content: space-between;
    width: 100%;
    height: 34px;
    padding: 0 8px 0 var(--sidebar-inset-x);
    border: none;
    background: transparent;
    box-sizing: border-box;
    margin-bottom: 1px;
    border-radius: var(--app-radius-xs);
    color: var(--td-text-color-primary);
    transition: background-color var(--app-motion-fast) ease, color var(--app-motion-fast) ease;

    .menu_item-box {
      display: flex;
      align-items: center;
      min-width: 0;
      flex: 1;
    }

    &:hover {
      background: var(--td-bg-color-container-hover);

      .menu_icon,
      .menu_title {
        color: var(--td-text-color-primary);
      }
    }
  }

  .menu_item_active {
    background: var(--td-brand-color-light) !important;

    .menu_icon,
    .menu_title {
      color: var(--td-brand-color) !important;
    }
  }

  .menu_icon {
    display: flex;
    align-items: center;
    justify-content: center;
    flex: 0 0 var(--sidebar-icon-size);
    width: var(--sidebar-icon-size);
    height: var(--sidebar-icon-size);
    margin-right: var(--sidebar-icon-gap);
    color: var(--td-text-color-secondary);

    .icon {
      width: 16px;
      height: 16px;
    }
  }

  .menu_title {
    color: var(--td-text-color-primary);
    text-overflow: ellipsis;
    font-family: var(--app-font-family);
    font-size: var(--app-text-base);
    font-weight: 500;
    line-height: 20px;
    overflow: hidden;
    white-space: nowrap;
    flex: 1;
    text-align: left;
  }
}

.cmdk-tip {
  display: inline-flex;
  align-items: center;
  gap: 8px;
  white-space: nowrap;

  .cmdk-tip-label {
    font-size: var(--app-text-md);
  }

  .cmdk-tip-keys {
    font-size: var(--app-text-md);
    opacity: 0.6;
    letter-spacing: 0.5px;
  }
}
</style>
