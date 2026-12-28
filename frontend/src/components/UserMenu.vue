<template>
  <div class="user-menu" :class="{ 'user-menu--collapsed': uiStore.sidebarCollapsed }" ref="menuRef">
    <div class="user-bar">
    <!-- 用户按钮 -->
    <div class="user-button" data-guide="user-menu" role="button" tabindex="0" :aria-expanded="menuVisible" :aria-label="userName"
      @click="toggleMenu" @keydown.enter.prevent="toggleMenu" @keydown.space.prevent="toggleMenu">
      <div class="user-avatar">
        <img v-if="userAvatar" :src="userAvatar" :alt="$t('common.avatar')" />
        <span v-else class="avatar-placeholder">{{ userInitial }}</span>
      </div>
      <div v-if="!uiStore.sidebarCollapsed" class="user-info">
            <div class="user-name">{{ userName }}</div>
            <div class="user-email">{{ userEmail }}</div>
        </div>
    </div>
    </div>

    <!-- 下拉菜单 -->
    <Transition name="dropdown">
      <div v-if="menuVisible" class="user-dropdown" @click.stop>
        <div v-if="userName" class="dropdown-user-header is-clickable" role="button" tabindex="0"
          @click="handleQuickNav('userprofile')" @keydown.enter.prevent="handleQuickNav('userprofile')"
          @keydown.space.prevent="handleQuickNav('userprofile')">
          <div class="dropdown-user-avatar">
            <img v-if="userAvatar" :src="userAvatar" :alt="$t('common.avatar')" />
            <span v-else class="dropdown-user-avatar-placeholder">{{ userInitial }}</span>
          </div>
          <div class="dropdown-user-meta">
            <div class="dropdown-user-name-row">
              <span class="dropdown-user-name">{{ userName }}</span>
              <t-tooltip :content="$t('newUserGuide.reopen')" placement="top">
                <button type="button" class="dropdown-guide-btn" :aria-label="$t('newUserGuide.reopen')"
                  @click.stop="reopenGuide">
                  <CircleHelp :size="14" />
                </button>
              </t-tooltip>
            </div>
            <span v-if="userEmail" class="dropdown-user-email">{{ userEmail }}</span>
          </div>
        </div>
        <div class="menu-divider"></div>
        <div class="menu-item" role="button" tabindex="0" @click="handleQuickNav('general')" @keydown.enter.prevent="handleQuickNav('general')" @keydown.space.prevent="handleQuickNav('general')">
          <UserRound class="menu-icon" :size="16" />
          <span>{{ $t('general.personalSettings') }}</span>
        </div>
        <div v-if="authStore.isSystemAdmin" class="menu-item" role="button" tabindex="0" @click="handleQuickNav('models')" @keydown.enter.prevent="handleQuickNav('models')" @keydown.space.prevent="handleQuickNav('models')">
          <Layers class="menu-icon" :size="16" />
          <span>{{ $t('settings.modelManagement') }}</span>
        </div>
        <div class="menu-divider"></div>
        <div class="menu-item" role="button" tabindex="0" @click="handleSettings" @keydown.enter.prevent="handleSettings" @keydown.space.prevent="handleSettings">
          <Settings class="menu-icon" :size="16" />
          <span>{{ $t('general.allSettings') }}</span>
        </div>
        <div v-if="authStore.isSystemAdmin" class="menu-item" role="button" tabindex="0" @click="handleSystemAdmin" @keydown.enter.prevent="handleSystemAdmin" @keydown.space.prevent="handleSystemAdmin">
          <Server class="menu-icon" :size="16" />
          <span>{{ $t('settings.navGroups.systemAdministration') }}</span>
        </div>
        <div class="menu-divider"></div>
        <div class="menu-item" role="button" tabindex="0" @click="openDocs" @keydown.enter.prevent="openDocs" @keydown.space.prevent="openDocs">
          <CircleHelp class="menu-icon" :size="16" />
          <span class="menu-text-with-icon">
            <span>{{ $t('general.helpAndDocs') }}</span>
            <ExternalLink class="menu-external-icon" :size="14" aria-hidden="true" />
          </span>
        </div>
        <div class="menu-item" :title="$t('common.githubStarTip')" role="button" tabindex="0" @click="openGithub" @keydown.enter.prevent="openGithub" @keydown.space.prevent="openGithub">
          <Github class="menu-icon" :size="16" />
          <span class="menu-text-with-icon">
            <span>{{ $t('common.github') }}</span>
            <Star class="menu-github-star-icon" :size="16" aria-hidden="true" />
            <ExternalLink class="menu-external-icon" :size="14" aria-hidden="true" />
          </span>
        </div>
        <template v-if="!authStore.isHarnessMode">
          <div class="menu-divider"></div>
          <div class="menu-item danger" role="button" tabindex="0" @click="handleLogout" @keydown.enter.prevent="handleLogout" @keydown.space.prevent="handleLogout">
            <LogOut class="menu-icon" :size="16" />
            <span>{{ $t('auth.logout') }}</span>
          </div>
        </template>
      </div>
    </Transition>

  </div>
</template>

<script setup lang="ts">
import { CircleHelp, ExternalLink, Github, Layers, LogOut, Server, Settings, Star, UserRound } from 'lucide-vue-next'
import { ref, computed, onMounted, onUnmounted } from 'vue'
import { useRouter } from 'vue-router'
import { useUIStore } from '@/stores/ui'
import { useAuthStore } from '@/stores/auth'
import { MessagePlugin } from 'tdesign-vue-next'
import { logout as logoutApi } from '@/api/auth'
import { useI18n } from 'vue-i18n'
import { openNewUserGuide } from '@/config/contextualGuides'
import { docsUrl } from '@/utils/docsUrl'
const { t } = useI18n()

const router = useRouter()
const uiStore = useUIStore()
const authStore = useAuthStore()
const menuRef = ref<HTMLElement>()
const menuVisible = ref(false)
// 用户信息直接读 auth store：启动时 main.ts 已用 /auth/me 校准过，
// 这里不再各自拉一份，避免首屏两次 /auth/me。
const userInfo = computed(() => ({
  username: authStore.user?.username || t('common.defaultUser'),
  email: authStore.user?.email || 'user@example.com',
  avatar: authStore.user?.avatar || '',
}))

const userName = computed(() => userInfo.value.username)
const userEmail = computed(() => userInfo.value.email)
const userAvatar = computed(() => userInfo.value.avatar)

// 用户名首字母（用于无头像时显示）
const userInitial = computed(() => {
  return userName.value.charAt(0).toUpperCase()
})

// 切换菜单显示
const toggleMenu = () => {
  menuVisible.value = !menuVisible.value
}

// 快捷导航到设置的特定部分
const handleQuickNav = (section: string) => {
  menuVisible.value = false
  uiStore.closeSettings()
  router.push({ path: '/platform/settings', query: { section } })
}

// 打开设置
const handleSettings = () => {
  menuVisible.value = false
  uiStore.closeSettings()
  router.push('/platform/settings')
}

// Open the platform administration group inside the standard Settings
// modal. Global settings is the group's landing page; task queues, platform
// API keys and the audit log remain available beside it in the settings nav.
const handleSystemAdmin = () => {
  menuVisible.value = false
  uiStore.closeSettings()
  router.push({ path: '/platform/settings', query: { section: 'system-global' } })
}

const reopenGuide = () => {
  menuVisible.value = false
  openNewUserGuide()
}

const openDocs = () => {
  menuVisible.value = false
  window.open(docsUrl('home'), '_blank')
}

// 打开 GitHub
const openGithub = () => {
  menuVisible.value = false
  window.open('https://github.com/somnifex/wekbgo', '_blank')
}

// 退出登录
const handleLogout = async () => {
  menuVisible.value = false

  try {
    await logoutApi()
  } catch (error) {
    // 即使API调用失败，也继续执行本地清理
    console.error('退出登录失败', error)
  }

  // 清理所有状态和本地存储
  authStore.logout()

  MessagePlugin.success(t('auth.logout'))

  // 跳转到登录页
  router.push('/login')
}

// ensureAuthMe 复用当前会话已校准的账号信息，避免首屏重复请求。
const loadUserInfo = async () => {
  try {
    await authStore.ensureAuthMe()
  } catch (error) {
    console.error('Failed to load user info:', error)
  }
}

// 点击外部关闭菜单
const handleClickOutside = (e: MouseEvent) => {
  const target = e.target as Node
  if (menuRef.value && menuRef.value.contains(target)) return
  menuVisible.value = false
}

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
  loadUserInfo()
})

onUnmounted(() => {
  document.removeEventListener('click', handleClickOutside)
})
</script>

<style lang="less" scoped>
.user-menu {
  position: relative;
  width: 100%;

  &--collapsed {
    display: flex;
    flex-direction: column-reverse;
    align-items: center;
    gap: 4px;

    .user-bar {
      width: auto;
      justify-content: center;
    }

    .user-button {
      flex: none;
      justify-content: center;
      width: 32px;
      height: 32px;
      margin: 0 auto;
      padding: 0;
      gap: 0;
      border-radius: var(--app-radius-sm);
    }

    .user-dropdown {
      left: calc(100% + 8px);
      bottom: 0;
      right: auto;
      /* 与展开侧栏时下拉可视宽度对齐（aside 宽 260px） */
      min-width: 260px;
    }
  }
}

.user-bar {
  display: flex;
  align-items: center;
  gap: 2px;
  width: 100%;
  min-width: 0;
}

.user-button {
  display: flex;
  flex: 1;
  align-items: center;
  gap: 6px;
  min-width: 0;
  padding: 8px 6px;
  border-radius: var(--app-radius-md);
  cursor: pointer;
  transition: background-color var(--app-motion-base);
  background: transparent;

  &:hover {
    background: var(--td-bg-color-container-hover);
  }

  &:active {
    transform: scale(0.98);
  }
}

.user-avatar {
  width: 24px;
  height: 24px;
  border-radius: 50%;
  overflow: hidden;
  flex-shrink: 0;
  background: var(--td-brand-color);
  display: flex;
  align-items: center;
  justify-content: center;
  transition: width var(--app-motion-base) ease, height var(--app-motion-base) ease;

  img {
    width: 100%;
    height: 100%;
    object-fit: cover;
  }

  .avatar-placeholder {
    color: var(--app-on-brand);
    font-size: var(--app-text-sm);
    font-weight: 600;
    line-height: 1;
  }
}

.user-info {
  flex: 1;
  min-width: 0;
  text-align: left;
  display: flex;
  flex-direction: column;
  gap: 2px;
  justify-content: center;

  .user-name {
    font-size: var(--app-text-base);
    font-weight: 500;
    color: var(--td-text-color-primary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .user-email {
    font-size: var(--app-text-sm);
    color: var(--td-text-color-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

}

.user-dropdown {
  position: absolute;
  bottom: 100%;
  /* 相对 .user-menu：左右由 left/right 拉宽；右缘用正值内缩，避免与侧栏内容区右边界完全重合 */
  left: -4px;
  right: -5px;
  margin-bottom: 6px;
  background: var(--td-bg-color-container);
  border-radius: var(--app-radius-md);
  box-shadow: 0 4px 20px rgba(0, 0, 0, 0.12);
  border: 1px solid var(--td-component-stroke);
  box-sizing: border-box;
  max-height: calc(100dvh - 84px);
  overflow: hidden auto;
  overscroll-behavior: contain;
  z-index: 1000;
}

// 下拉顶部 — 账号区：24px 头像中心与下方 16px 菜单图标中心同竖线；
// margin-left −4px、gap 6px 保持昵称起点与菜单文案对齐（12 + 24 + 6 − 4 = 38）
.dropdown-user-header {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 9px 12px;
  min-width: 0;

  &.is-clickable {
    cursor: pointer;
    transition: background-color var(--app-motion-fast) ease;

    &:hover,
    &:focus-visible {
      background: var(--td-bg-color-container-hover);
      outline: none;
    }
  }

  .dropdown-user-avatar {
    width: 24px;
    height: 24px;
    margin-left: -4px;
    border-radius: 50%;
    overflow: hidden;
    flex-shrink: 0;
    background: var(--td-brand-color);
    display: flex;
    align-items: center;
    justify-content: center;

    img {
      width: 100%;
      height: 100%;
      object-fit: cover;
    }

    .dropdown-user-avatar-placeholder {
      color: var(--app-on-brand);
      font-size: var(--app-text-sm);
      font-weight: 600;
      line-height: 1;
    }
  }

  .dropdown-user-meta {
    flex: 1;
    min-width: 0;
    display: flex;
    flex-direction: column;
    gap: 0;
    justify-content: center;
  }

  .dropdown-user-name-row {
    display: flex;
    align-items: center;
    gap: 2px;
    min-width: 0;
  }

  .dropdown-user-name {
    flex: 1;
    min-width: 0;
    font-size: var(--app-text-base);
    font-weight: 500;
    color: var(--td-text-color-primary);
    line-height: 1.35;
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .dropdown-user-email {
    min-width: 0;
    font-size: var(--app-text-sm);
    line-height: 1.35;
    color: var(--td-text-color-secondary);
    white-space: nowrap;
    overflow: hidden;
    text-overflow: ellipsis;
  }

  .dropdown-guide-btn {
    display: flex;
    align-items: center;
    justify-content: center;
    flex-shrink: 0;
    width: 20px;
    height: 20px;
    margin: 0;
    padding: 0;
    border: none;
    border-radius: var(--app-radius-xs);
    background: transparent;
    color: var(--td-text-color-placeholder);
    cursor: pointer;
    transition: background-color var(--app-motion-base) ease, color var(--app-motion-base) ease;

    &:hover {
      background: var(--td-bg-color-container-hover);
      color: var(--td-text-color-secondary);
    }
  }
}

.menu-item {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 9px 12px;
  cursor: pointer;
  transition: all var(--app-motion-base);
  font-size: var(--app-text-base);
  color: var(--td-text-color-primary);

  &:hover {
    background: var(--td-bg-color-container-hover);
  }

  &.danger {
    color: var(--td-error-color);

    &:hover {
      background: var(--td-error-color-light);
    }

    .menu-icon {
      color: var(--td-error-color);
    }
  }

  // 包含右弹子菜单的菜单项
  &--submenu {
    position: relative;

    .menu-item-label {
      flex: 1;
    }

    .menu-chevron {
      font-size: var(--app-text-xl);
      color: var(--td-text-color-placeholder);
      flex-shrink: 0;
      transition: transform var(--app-motion-fast);
    }

    &.is-open {
      background: var(--td-bg-color-container-hover);

      .menu-chevron {
        color: var(--td-text-color-secondary);
      }
    }
  }

  .menu-icon {
    font-size: var(--app-text-xl);
    color: var(--td-text-color-secondary);

    &.svg-icon {
      width: 16px;
      height: 16px;
      flex-shrink: 0;
    }

    &--emoji {
      width: 16px;
      height: 16px;
      display: inline-flex;
      align-items: center;
      justify-content: center;
      font-size: var(--app-text-lg);
      line-height: 1;
      flex-shrink: 0;
      color: inherit;
    }
  }

  .menu-text-with-icon {
    flex: 1;
    display: flex;
    align-items: center;
    gap: 6px;
    color: inherit;
    min-width: 0;

    >span:first-of-type {
      display: inline-flex;
      align-items: center;
      min-width: 0;
      overflow: hidden;
      text-overflow: ellipsis;
      white-space: nowrap;
    }
  }

  .menu-new-badge {
    flex-shrink: 0;
    font-size: var(--app-text-2xs);
    font-weight: 600;
    line-height: 1.2;
    padding: 2px 5px;
    border-radius: var(--app-radius-xs);
    background: var(--td-brand-color-light);
    color: var(--td-brand-color);
    letter-spacing: 0.02em;
  }

  .menu-github-star-icon {
    flex-shrink: 0;
    color: var(--td-warning-color);
  }

  .menu-external-icon {
    width: 16px;
    height: 16px;
    color: var(--td-text-color-disabled);
    flex-shrink: 0;
    transition: color var(--app-motion-base) ease;
    pointer-events: none;
  }

  &:hover .menu-external-icon {
    color: var(--td-brand-color);
  }
}

.menu-divider {
  height: 1px;
  background: var(--td-component-stroke);
  margin: 3px 0;
}

// 紧跟账号区块后的分隔线：略收紧与上方的留白
.dropdown-user-header+.menu-divider {
  margin-top: 1px;
}

// 下拉动画
.dropdown-enter-active,
.dropdown-leave-active {
  transition: all var(--app-motion-base) cubic-bezier(0.4, 0, 0.2, 1);
}

.dropdown-enter-from,
.dropdown-leave-to {
  opacity: 0;
  transform: translateY(8px);
}

.dropdown-enter-to,
.dropdown-leave-from {
  opacity: 1;
  transform: translateY(0);
}

</style>
