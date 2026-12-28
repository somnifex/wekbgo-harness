<template>
  <div class="login-layout">
    <a href="https://github.com/somnifex/wekbgo" target="_blank" class="header-logo" :title="$t('common.github')">
      <BrandLogo />
    </a>

    <!-- Header Links - Top Right -->
    <div class="header-links">
      <a href="https://github.com/somnifex/wekbgo#readme" target="_blank" class="header-link" :title="$t('common.website')">
        <WebsiteIcon :size="17" aria-hidden="true" />
        <span class="link-text">{{ $t('common.website') }}</span>
      </a>

      <a href="https://github.com/somnifex/wekbgo" target="_blank" class="header-link" :title="$t('common.github')">
        <Github :size="17" aria-hidden="true" />
        <span class="link-text">GitHub</span>
      </a>

      <div class="language-switch" @keydown.esc="showLanguageMenu = false">
        <button @click="toggleLanguageMenu" class="header-link" :title="currentLangOption?.label" :aria-expanded="showLanguageMenu">
          <Languages :size="17" aria-hidden="true" />
          <span class="link-text">{{ currentLangOption?.shortLabel }}</span>
          <DropdownIcon :size="12" aria-hidden="true" />
        </button>

        <!-- Language Dropdown -->
        <div v-if="showLanguageMenu" class="language-dropdown">
          <button v-for="lang in languageOptions" :key="lang.value" @click="selectLanguage(lang.value)"
            class="language-option" :class="{ active: currentLanguage === lang.value }">
            <span class="lang-label">{{ lang.label }}</span>
            <Check v-if="currentLanguage === lang.value" :size="16" aria-hidden="true" />
          </button>
        </div>
      </div>
    </div>

    <!-- Left Showcase Section -->
    <div class="showcase-section">
      <div class="showcase-content">
        <h1>{{ $t('platform.knowledgeBaseManagement') }}</h1>
        <p class="showcase-description">{{ $t('platform.description') }}</p>
        <div class="carousel-container">
          <swiper :modules="modules" :slides-per-view="1" :loop="true" :effect="'fade'" :fade-effect="{ crossFade: true }"
            :pagination="{ clickable: true }" :speed="speed" class="screenshot-swiper">
            <swiper-slide v-for="(slide, index) in slides" :key="index">
              <div class="slide-content">
                <img :src="slide.image" :alt="slide.title" class="slide-image" />
              </div>
            </swiper-slide>
          </swiper>
        </div>
      </div>
    </div>

    <!-- Right Form Section -->
    <div class="form-section">
      <div class="form-panel">
        <!-- Login Card -->
        <div class="form-card" v-if="!isRegisterMode">
          <div class="form-header">
            <h2 class="form-title">{{ $t('auth.login') }}</h2>
          </div>

          <div class="form-content">
            <t-form ref="formRef" :data="formData" :rules="formRules" @submit="handleLogin" layout="vertical"
              label-align="top">
              <t-form-item :label="$t('auth.email')" name="email">
                <t-input v-model="formData.email" :placeholder="$t('auth.emailPlaceholder')" type="text"
                  autocomplete="email" size="large" :disabled="loading" />
              </t-form-item>

              <t-form-item :label="$t('auth.password')" name="password">
                <t-input v-model="formData.password" :placeholder="$t('auth.passwordPlaceholder')" type="password"
                  autocomplete="current-password" size="large" :disabled="loading" @enter="handleLogin" />
              </t-form-item>

              <t-button type="submit" theme="primary" size="large" block :loading="loading" class="submit-button">
                {{ loading ? $t('auth.loggingIn') : $t('auth.login') }}
              </t-button>

              <div class="register-cta" v-if="registrationEnabled">
                <t-button theme="default" variant="outline" size="large" block class="register-cta__button"
                  :disabled="loading" @click="toggleMode">
                  {{ $t('auth.createAccount') }}
                </t-button>
              </div>

              <div v-if="oidcEnabled" class="oidc-divider">
                <span>{{ $t('auth.orContinueWith') }}</span>
              </div>

              <t-button v-if="oidcEnabled" theme="default" size="large" block :loading="oidcLoading" :disabled="loading"
                class="oidc-button" @click="handleOIDCLogin">
                {{ oidcLoading ? $t('auth.redirectingToOIDC') : oidcLoginText }}
              </t-button>
            </t-form>

          </div>
        </div>

        <div class="form-card" v-if="isRegisterMode && registrationEnabled">
          <div class="form-header">
            <h2 class="form-title">{{ $t('auth.createAccount') }}</h2>
          </div>

          <div class="form-content">
            <t-form ref="registerFormRef" :data="registerData" :rules="registerRules" @submit="handleRegister"
              layout="vertical" label-align="top">
              <t-form-item :label="$t('auth.username')" name="username">
                <t-input v-model="registerData.username" :placeholder="$t('auth.usernamePlaceholder')" size="large"
                  :disabled="loading" />
              </t-form-item>

              <t-form-item :label="$t('auth.email')" name="email">
                <t-input v-model="registerData.email" :placeholder="$t('auth.emailPlaceholder')" type="text"
                  autocomplete="email" size="large" :disabled="loading" />
              </t-form-item>

              <t-form-item :label="$t('auth.password')" name="password">
                <t-input v-model="registerData.password" :placeholder="$t('auth.passwordPlaceholder')" type="password"
                  autocomplete="new-password" size="large" :disabled="loading" />
              </t-form-item>

              <t-form-item :label="$t('auth.confirmPassword')" name="confirmPassword">
                <t-input v-model="registerData.confirmPassword" :placeholder="$t('auth.confirmPasswordPlaceholder')"
                  type="password" autocomplete="new-password" size="large" :disabled="loading"
                  @enter="handleRegister" />
              </t-form-item>

              <t-button type="submit" theme="primary" size="large" block :loading="loading" class="submit-button">
                {{ loading ? $t('auth.registering') : $t('auth.register') }}
              </t-button>
            </t-form>

            <div class="form-footer">
              <span>{{ $t('auth.haveAccount') }}</span>
              <a href="#" @click.prevent="toggleMode" class="link-button">
                {{ $t('auth.backToLogin') }}
              </a>
            </div>

          </div>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { Globe as WebsiteIcon, ChevronDown as DropdownIcon, Github, Languages, Check } from 'lucide-vue-next'
import BrandLogo from '@/components/BrandLogo.vue'
import { ref, reactive, onMounted, onBeforeUnmount, computed } from 'vue'
import { useRouter } from 'vue-router'
import { MessagePlugin } from 'tdesign-vue-next'
import { canRegister } from './registrationPolicy'
import { newPasswordRules } from '@/utils/passwordPolicy'
import { Swiper, SwiperSlide } from 'swiper/vue'
import { A11y, EffectFade, Pagination } from 'swiper/modules'
import 'swiper/css'
import 'swiper/css/effect-fade'
import 'swiper/css/pagination'
import {
  login,
  register,
  getOIDCAuthorizationURL,
  getOIDCConfig,
  autoSetup,
  getAuthConfig,
} from '@/api/auth'
import { useAuthStore } from '@/stores/auth'
import { normalizeMainLocale, setI18nLanguage } from '@/i18n'
import { useI18n } from 'vue-i18n'
import { getApiBaseUrl } from '@/utils/api-base'

import screenshot1 from '@/assets/img/screenshot-1.svg'
import screenshot2 from '@/assets/img/screenshot-2.svg'
import screenshot3 from '@/assets/img/screenshot-3.svg'

const router = useRouter()
const authStore = useAuthStore()
const { t, locale } = useI18n()

const modules = [A11y, EffectFade, Pagination]
const speed = window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 250

const slides = computed(() => [
  {
    image: screenshot2,
    title: t('platform.carousel.hybridSearchTitle')
  },
  {
    image: screenshot3,
    title: t('platform.carousel.wikiTitle')
  },
  {
    image: screenshot1,
    title: t('platform.carousel.smartDocRetrievalTitle')
  }
])

const formRef = ref()
const registerFormRef = ref()

const loading = ref(false)
const oidcLoading = ref(false)
const isRegisterMode = ref(false)
const showLanguageMenu = ref(false)
const oidcEnabled = ref(false)
const oidcProviderName = ref('')
// Wait for configuration before showing a registration entry.
const registrationMode = ref('')
const registrationEnabled = computed(() => canRegister(registrationMode.value))
const complexPasswordEnabled = ref(false)


const languageOptions = [
  { value: 'zh-CN', label: '简体中文', shortLabel: '中文' },
  { value: 'zh-TW', label: '繁體中文', shortLabel: '繁中' },
  { value: 'en-US', label: 'English', shortLabel: 'EN' },
  { value: 'ru-RU', label: 'Русский', shortLabel: 'RU' },
  { value: 'ko-KR', label: '한국어', shortLabel: '한국어' },
  { value: 'ja-JP', label: '日本語', shortLabel: '日本語' }
]

const currentLanguage = computed(() => locale.value)
const oidcLoginText = computed(() => {
  if (oidcProviderName.value) {
    return t('auth.oidcLoginWithProvider', { provider: oidcProviderName.value })
  }
  return t('auth.oidcLogin')
})
const currentLangOption = computed(() => languageOptions.find(l => l.value === currentLanguage.value))

const formData = reactive<{ [key: string]: any }>({
  email: '',
  password: '',
})

const registerData = reactive<{ [key: string]: any }>({
  username: '',
  email: '',
  password: '',
  confirmPassword: ''
})

const formRules = computed(() => ({
  email: [
    { required: true, message: t('auth.emailRequired'), type: 'error' },
    { email: true, message: t('auth.emailInvalid'), type: 'error' }
  ],
  password: [
    { required: true, message: t('auth.passwordRequired'), type: 'error' },
    { min: 8, message: t('auth.passwordMinLength'), type: 'error' },
    { max: 32, message: t('auth.passwordMaxLength'), type: 'error' }
  ],
}))

const registerRules = computed(() => ({
  username: [
    { required: true, message: t('auth.usernameRequired'), type: 'error' },
    { min: 2, message: t('auth.usernameMinLength'), type: 'error' },
    { max: 20, message: t('auth.usernameMaxLength'), type: 'error' },
    {
      pattern: /^[a-zA-Z0-9_\u4e00-\u9fa5]+$/,
      message: t('auth.usernameInvalid'),
      type: 'error'
    }
  ],
  email: [
    { required: true, message: t('auth.emailRequired'), type: 'error' },
    { email: true, message: t('auth.emailInvalid'), type: 'error' }
  ],
  password: newPasswordRules(t, complexPasswordEnabled.value),
  confirmPassword: [
    { required: true, message: t('auth.confirmPasswordRequired'), type: 'error' },
    {
      validator: (val: string) => val === registerData.password,
      message: t('auth.passwordMismatch'),
      type: 'error'
    }
  ]
}))

const toggleMode = () => {
  isRegisterMode.value = !isRegisterMode.value && registrationEnabled.value

  Object.keys(registerData).forEach(key => {
    (registerData as any)[key] = ''
  })
}

const toggleLanguageMenu = () => {
  showLanguageMenu.value = !showLanguageMenu.value
}

const selectLanguage = async (lang: string) => {
  showLanguageMenu.value = false
  const requested = normalizeMainLocale(lang)
  try {
    const applied = await setI18nLanguage(requested)
    if (applied === requested) {
      MessagePlugin.success(t('language.languageSaved'))
    }
  } catch (err) {
    console.error('[WeKBGo] Failed to switch language:', err)
    MessagePlugin.error(t('common.failed'))
  }
}

const handleClickOutside = (event: MouseEvent) => {
  const target = event.target as HTMLElement
  if (!target.closest('.language-switch')) {
    showLanguageMenu.value = false
  }
}

onMounted(() => {
  document.addEventListener('click', handleClickOutside)
})

onBeforeUnmount(() => {
  document.removeEventListener('click', handleClickOutside)
})

const persistLoginResponse = async (response: { token?: string; refresh_token?: string }) => {
  if (!response.token) throw new Error(t('auth.loginError'))
  authStore.setToken(response.token)
  authStore.setRefreshToken(response.refresh_token || '')
  if (!await authStore.refreshFromAuthMe()) {
    authStore.logout()
    throw new Error(t('auth.loginError'))
  }
  await router.replace('/platform/knowledge-bases')
}

const getBackendOIDCRedirectURI = () => `${window.location.origin}${getApiBaseUrl()}/api/v1/auth/oidc/callback`

const loadOIDCConfig = async () => {
  try {
    const response = await getOIDCConfig()
    oidcEnabled.value = !!response.success && !!response.enabled
    oidcProviderName.value = response.provider_display_name || ''
  } catch {
    oidcEnabled.value = false
    oidcProviderName.value = ''
  }
}

// Registration stays hidden if configuration cannot be loaded.
const loadAuthConfig = async () => {
  try {
    const response = await getAuthConfig()
    registrationMode.value = response.success ? response.registration_mode : ''
    complexPasswordEnabled.value = response.complex_password_enabled
  } catch {
    registrationMode.value = ''
    complexPasswordEnabled.value = false
  }
}

const handleOIDCLogin = async () => {
  try {
    oidcLoading.value = true
    const response = await getOIDCAuthorizationURL(getBackendOIDCRedirectURI())
    const authorizationURL = response.authorization_url

    if (!response.success || !authorizationURL) {
      MessagePlugin.error(response.message || t('auth.oidcLoginFailed'))
      return
    }

    window.location.href = authorizationURL
  } catch (error: any) {
    console.error('OIDC 登录跳转失败:', error)
    MessagePlugin.error(error.message || t('auth.oidcLoginFailed'))
  } finally {
    oidcLoading.value = false
  }
}

const handleLogin = async () => {
  try {
    const valid = await formRef.value?.validate()
    if (valid !== true) return

    loading.value = true

    const response = await login({
      email: formData.email,
      password: formData.password,
    })

    if (response.success) {
      await persistLoginResponse(response)
      MessagePlugin.success(t('auth.loginSuccessTitle'))
    } else {
      MessagePlugin.error(response.message || t('auth.loginError'))
    }
  } catch (error: any) {
    console.error('登录错误:', error)
    MessagePlugin.error(error.message || t('auth.loginErrorRetry'))
  } finally {
    loading.value = false
  }
}

const handleRegister = async () => {
  if (!registrationEnabled.value) return
  try {
    const valid = await registerFormRef.value?.validate()
    if (valid !== true) return

    loading.value = true


    const response = await register({
      username: registerData.username,
      email: registerData.email,
      password: registerData.password
    })

    if (response.success) {
      MessagePlugin.success(t('auth.registerSuccess'))

      isRegisterMode.value = false
      formData.email = registerData.email

      Object.keys(registerData).forEach(key => {
        (registerData as any)[key] = ''
      })
    } else {
      MessagePlugin.error(response.message || t('auth.registerFailed'))
    }
  } catch (error: any) {
    console.error('注册错误:', error)
    MessagePlugin.error(error.message || t('auth.registerError'))
  } finally {
    loading.value = false
  }
}

// Check if already logged in; for lite edition, attempt transparent auto-setup
onMounted(async () => {

  if (authStore.isLoggedIn) {
    router.replace('/platform/knowledge-bases')
    return
  }

  localStorage.removeItem('wekbgo_auto_setup_failed')
  try {
    const response = await autoSetup()
    if (response.success) {
      authStore.setHarnessMode(true)
      await persistLoginResponse(response)
      return
    }
  } catch {
    // Auto-setup may be unavailable outside the native Harness shell.
  }

  loadOIDCConfig()
  loadAuthConfig()
})
</script>
<style lang="less" scoped>
.login-layout {
  display: flex;
  min-height: 100dvh;
  color: var(--app-body);
  background: var(--app-surface);
  --gutter: clamp(28px, 4.8vw, 88px);
}
.header-logo, .header-links {
  position: absolute;
  top: 28px;
  z-index: 2;
  height: 44px;
  display: flex;
  align-items: center;
}
.header-logo {
  left: var(--gutter);
  --brand-size: 25px;
  text-decoration: none;
}
.header-links { right: var(--gutter); gap: 8px; }
.header-link, .language-option {
  display: flex;
  align-items: center;
  gap: 7px;
  min-height: 44px;
  padding: 0 12px;
  border: none;
  background: transparent;
  font: inherit;
  font-size: var(--app-text-base);
  color: var(--app-subtle);
  cursor: pointer;
  text-decoration: none;
  border-radius: var(--app-radius-md);
  &:hover, &.active { background: var(--app-selection); color: var(--app-brand); }
}
.language-switch { position: relative; }
.language-dropdown {
  position: absolute;
  top: 100%;
  right: 0;
  width: 160px;
  padding: 4px;
  border: 1px solid var(--app-divider);
  background: var(--app-surface);
  border-radius: var(--app-radius-md);
  box-shadow: var(--td-shadow-1);
}
.language-option { width: 100%; justify-content: space-between; }
.showcase-section, .form-section {
  box-sizing: border-box;
  display: flex;
  align-items: center;
  justify-content: center;
  min-width: 0;
  padding: 108px var(--gutter) 56px;
}
.showcase-section {
  width: 53%;
  background: var(--app-page);
  border-right: 1px solid var(--app-divider);
}
.showcase-content { width: min(100%, 580px); }
h1, .form-title {
  margin: 0;
  color: var(--app-brand-ink);
  font-weight: 650;
  line-height: 1.3;
  letter-spacing: -.025em;
}
h1 { font-size: clamp(30px, 2.6vw, 44px); }
.showcase-description {
  font-size: var(--app-text-lg);
  line-height: 1.75;
  color: var(--app-subtle);
  margin: 14px 0 32px;
}
.screenshot-swiper {
  --swiper-pagination-color: var(--app-brand);
  --swiper-pagination-bullet-inactive-color: var(--app-subtle);
  --swiper-pagination-bullet-inactive-opacity: .38;
  padding-bottom: 44px;
  :deep(.swiper-pagination-bullet) { position: relative; margin: 0 9px; }
  :deep(.swiper-pagination-bullet::before) { content: ''; position: absolute; inset: -9px; }
}
.slide-image { display: block; width: 100%; aspect-ratio: 4 / 3; border-radius: var(--app-radius-lg); }
.form-section { width: 47%; }
.form-panel { width: min(100%, 380px); }
.form-title { margin-bottom: 32px; font-size: var(--td-font-size-headline-medium); }
.form-content {
  :deep(.t-input) { min-height: 46px; border-radius: var(--app-radius-md); }
  :deep(.t-form__label) { font-weight: 500; }
  :deep(.t-button) { min-height: 46px; font-size: var(--app-text-lg); border-radius: var(--app-radius-md); }
}
.submit-button { margin-top: 16px; }
.register-cta { margin-top: 14px; }
.form-footer, .oidc-divider { margin: 22px 0; text-align: center; color: var(--app-subtle); }
.link-button { margin-left: 8px; color: var(--app-brand); text-underline-offset: 3px; }
@media (max-width: 980px) {
  .login-layout { --gutter: 28px; }
  .header-links { gap: 0; }
}
@media (max-width: 768px) {
  .login-layout { flex-direction: column; padding-top: 64px; }
  .header-logo, .header-links { top: 14px; }
  .header-logo { --brand-size: 20px; }
  .form-section { order: -1; width: 100%; padding: 48px var(--gutter); flex: 1; }
  .showcase-section { display: none; }
}
@media (max-width: 560px) {
  .login-layout { --gutter: 20px; }
  .header-links {
    .link-text { display: none; }
    .header-link { justify-content: center; width: 44px; padding: 0; }
    .language-switch .header-link { gap: 1px; }
  }
}
</style>
