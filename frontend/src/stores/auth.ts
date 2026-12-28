import { useChatResourcesStore } from '@/stores/chatResources'
import { consumeClosureCallback } from '@/utils/accountClosure'
import { defineStore } from 'pinia'
import { ref, computed } from 'vue'
import type { UserInfo, KnowledgeBaseInfo } from '@/api/auth'
import { userInfoFromApi } from '@/api/auth'
import type { IAMSummary } from '@/api/iam'
import { reloadFontFromStorage } from '@/composables/useFont'
import { reloadThemeFromStorage } from '@/composables/useTheme'
import { resetMigrationLatch } from '@/composables/preferenceStorage'
import { useEditorResourcesStore } from '@/stores/editorResources'
import { createSequencedRefresh } from '@/stores/sequencedRefresh'
import { invalidateAuthRefresh } from '@/utils/authRefresh'
import { clearProtectedFileCache } from '@/utils/security'

function clearSessionResourceCaches() {
  useEditorResourcesStore().invalidate()
  useChatResourcesStore().invalidate()
  clearProtectedFileCache()
}

// Per-user UI preferences are namespaced by user id in localStorage.
// Reload them whenever the active user changes.
function reloadUserPreferences() {
  // Reset the latch so migration runs once for the new active user.
  resetMigrationLatch()
  reloadFontFromStorage()
  reloadThemeFromStorage()
}

export const useAuthStore = defineStore('auth', () => {
  // 状态
  const user = ref<UserInfo | null>(null)
  const token = ref<string>('')
  const refreshToken = ref<string>('')
  const knowledgeBases = ref<KnowledgeBaseInfo[]>([])
  const currentKnowledgeBase = ref<KnowledgeBaseInfo | null>(null)
  const isHarnessMode = ref(false)
  const iamSummary = ref<IAMSummary | null>(null)
  const isLoggedIn = computed(() => {
    return !!token.value && !!user.value
  })
  const currentUserId = computed(() => {
    return user.value?.id || ''
  })
  const isSystemAdmin = computed(() => {
    return user.value?.is_system_admin === true
  })
  const canAccessIAM = computed(() => {
    return isSystemAdmin.value || iamSummary.value?.can_access_iam === true
  })
  let iamSummarySynced = false
  const setUser = (userData: UserInfo) => {
    const previousId = user.value?.id
    user.value = userData
    // 保存到localStorage
    localStorage.setItem('wekbgo_user', JSON.stringify(userData))
    if (previousId !== userData.id) {
      iamSummary.value = null
      iamSummarySynced = false
      reloadUserPreferences()
    }
  }
  const setToken = (tokenValue: string) => {
    token.value = tokenValue
    localStorage.setItem('wekbgo_token', tokenValue)
  }

  const setRefreshToken = (refreshTokenValue: string) => {
    refreshToken.value = refreshTokenValue
    localStorage.setItem('wekbgo_refresh_token', refreshTokenValue)
  }

  const setKnowledgeBases = (kbList: KnowledgeBaseInfo[]) => {
    // 确保输入是数组
    knowledgeBases.value = Array.isArray(kbList) ? kbList : []
  }

  const setCurrentKnowledgeBase = (kb: KnowledgeBaseInfo | null) => {
    currentKnowledgeBase.value = kb
  }
  let authMeSynced = false

  const iamSummaryRequest = createSequencedRefresh<IAMSummary | null>(async (isCurrent) => {
    try {
      const { getMyIAMSummary } = await import('@/api/iam')
      const response = await getMyIAMSummary()
      if (!isCurrent()) return null
      if (response?.success && response.data) {
        iamSummary.value = response.data
        iamSummarySynced = true
        return response.data
      }
      return null
    } catch {
      return null
    }
  })
  const refreshIAMSummary = (): Promise<IAMSummary | null> => iamSummaryRequest.refresh()
  const ensureIAMSummary = (): Promise<IAMSummary | null> => {
    if (iamSummarySynced && iamSummary.value) return Promise.resolve(iamSummary.value)
    return iamSummaryRequest.share()
  }

  const authMeRequest = createSequencedRefresh<boolean>(async (isCurrent) => {
    try {
      const { getCurrentUser } = await import('@/api/auth')
      const response = await getCurrentUser()
      if (!isCurrent()) return false
      return applyAuthMeResponse(response)
    } catch {
      return false
    }
  })

  const refreshFromAuthMe = (): Promise<boolean> => authMeRequest.refresh()

  /** 会话内已校准过就直接返回，否则复用飞行中的 /auth/me，没有就拉一次。 */
  const ensureAuthMe = (): Promise<boolean> => {
    if (authMeSynced) return Promise.resolve(true)
    return authMeRequest.share()
  }

  type AuthMeResponse = Awaited<ReturnType<typeof import('@/api/auth')['getCurrentUser']>>
  const applyAuthMeResponse = (response: AuthMeResponse): boolean => {
    const u = response.data?.user
    if (!response.success || !u) return false

    setUser(userInfoFromApi(u))
    authMeSynced = true
    void refreshIAMSummary()
    return true
  }
  const setHarnessMode = (value: boolean) => {
    isHarnessMode.value = value
    if (value) {
      localStorage.setItem('wekbgo_harness_mode', 'true')
    } else {
      localStorage.removeItem('wekbgo_harness_mode')
    }
  }

  const logout = () => {
    consumeClosureCallback()
    invalidateAuthRefresh()
    authMeRequest.invalidate()
    iamSummaryRequest.invalidate()
    authMeSynced = false
    iamSummarySynced = false
    clearSessionResourceCaches()
    user.value = null
    token.value = refreshToken.value = ''
    knowledgeBases.value = []
    currentKnowledgeBase.value = null
    iamSummary.value = null
    setHarnessMode(false)
    for (const key of ['wekbgo_user', 'wekbgo_token', 'wekbgo_refresh_token']) localStorage.removeItem(key)
    sessionStorage.removeItem('wekbgo_harness_last_path')
    reloadUserPreferences()
  }

  const initFromStorage = () => {
    token.value = localStorage.getItem('wekbgo_token') || ''
    refreshToken.value = localStorage.getItem('wekbgo_refresh_token') || ''
    isHarnessMode.value = localStorage.getItem('wekbgo_harness_mode') === 'true'
  }
  initFromStorage()
  return {
    user, token, refreshToken, knowledgeBases, currentKnowledgeBase, isHarnessMode, iamSummary,
    isLoggedIn, currentUserId, isSystemAdmin, canAccessIAM, setUser, setToken, setRefreshToken,
    setKnowledgeBases, setCurrentKnowledgeBase, ensureAuthMe, refreshFromAuthMe,
    ensureIAMSummary, refreshIAMSummary,
    applyAuthMeResponse, setHarnessMode, logout, initFromStorage,
  }
})
