import { captureClosureCallback } from './utils/accountClosure'
import { createApp } from "vue";
import { createPinia } from "pinia";
import App from "./App.vue";
import AppIcon from "@/components/AppIcon.vue";
import router from "./router";
import TDesign from "tdesign-vue-next";
// 引入组件库的少量全局样式变量
import "tdesign-vue-next/dist/tdesign.css";
import "@/assets/theme/theme.css";
import "@/assets/theme/tdesign-overrides.less";
import "@/assets/dropdown-menu.less";
import "@/components/css/chat-hljs-theme.less";
import "@/components/css/assistant-page-fill.less";
// vue-virtual-scroller ships its own tiny stylesheet — required for
// RecycleScroller/DynamicScroller to size their viewport correctly.
// Without it the scroller computes 0 height and renders no items.
import "vue-virtual-scroller/dist/vue-virtual-scroller.css";
import i18n, { initI18n } from "./i18n";
import { initTheme } from "@/composables/useTheme";
import { initFont } from "@/composables/useFont";
import { installTDesignIconOfflineGuard } from "@/utils/tdesign-icon-offline";
import { installAutofillGuard } from "@/utils/disable-autofill";
import { useAuthStore } from "@/stores/auth";

// 必须在 Vue 组件挂载之前执行，避免 tdesign-icons 运行时请求 tdesign.gtimg.com
installTDesignIconOfflineGuard();

initTheme();
initFont();

async function bootstrap() {
  const app = createApp(App);

  // 全局错误处理：捕获未处理的组件错误，防止白屏
  app.config.errorHandler = (err, instance, info) => {
    console.error("[WeKBGo] Unhandled Vue error:", err, "\nComponent:", instance, "\nInfo:", info);
  };

  app.use(TDesign);
  app.component("AppIcon", AppIcon);
  const pinia = createPinia();
  app.use(pinia);

  try {
    await initI18n();
  } catch (err) {
    console.error("[WeKBGo] Failed to load initial locale bundle:", err);
  }

  const authStore = useAuthStore();
  // 其他标签页退出或注销后立即清空当前页，避免继续展示上一账号的数据。
  window.addEventListener('storage', (event) => {
    if (event.storageArea !== localStorage || !authStore.token) return;
    if (event.key === 'wekbgo_token' || event.key === null) {
      const token = localStorage.getItem('wekbgo_token');
      if (!token) {
        authStore.logout();
        window.location.replace(import.meta.env.BASE_URL + 'login');
      } else if (token !== authStore.token) {
        window.location.reload();
      }
    }
  });
  if (localStorage.getItem("wekbgo_token")) {
    try {
      await authStore.refreshFromAuthMe();
    } catch {
      // best-effort; capabilities stay at defaults until the next refresh
    }
  }

  app.use(router);
  app.use(i18n);

  // 等首屏路由（含导航守卫、Harness 自动登录）完成后再挂载，避免先闪默认页再跳转
  await router.isReady();
  app.mount("#app");
  installAutofillGuard();
}

captureClosureCallback()
bootstrap();
