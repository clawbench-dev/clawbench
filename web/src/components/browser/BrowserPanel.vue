<template>
  <div class="browser-panel" :class="{ 'browser-panel--active': active }">
    <!-- 工具条：后退 / 前进 / 刷新 / 地址栏 / AI 状态灯 / 暂停 / 菜单 -->
    <ActionBar class="list-header browser-toolbar" mode="menu" size="header" v-tip>
      <div class="browser-heading">
        <Globe :size="14" class="panel-header-icon" aria-hidden="true" />
        <span>{{ t('nav.browser') }}</span>
      </div>
      <button
        class="header-btn"
        :disabled="!canGoBack"
        :title="t('browser.back')"
        data-action="back"
        @click="goBack"
      >
        <ArrowLeft :size="14" />
      </button>
      <button
        class="header-btn"
        :disabled="!canGoForward"
        :title="t('browser.forward')"
        data-action="forward"
        @click="goForward"
      >
        <ArrowRight :size="14" />
      </button>
      <button class="header-btn" :title="t('browser.reload')" data-action="reload" @click="reload">
        <RotateCw :size="14" />
      </button>
    </ActionBar>

    <!-- 地址栏 + AI 状态灯 -->
    <div class="browser-bar">
      <input
        v-model="address"
        class="browser-address"
        type="text"
        spellcheck="false"
        :placeholder="t('browser.addressPlaceholder')"
        data-role="browser-address"
        @keydown.enter="navigateFromAddress"
      />
      <span
        class="browser-ai-state"
        :class="{ 'browser-ai-state--busy': busy, 'browser-ai-state--paused': paused }"
        :title="aiStateTitle"
        data-role="browser-ai-state"
      >
        <Loader2 v-if="busy" :size="12" class="browser-ai-spinner" />
        <span>{{ aiStateLabel }}</span>
      </span>
      <button
        class="header-btn"
        :title="paused ? t('browser.resume') : t('browser.pause')"
        data-action="toggle-ai"
        @click="togglePaused"
      >
        <Play v-if="paused" :size="14" />
        <Pause v-else :size="14" />
      </button>
    </div>

    <!-- 提示条：认领失败 / 被接管 / 只支持 http(s) -->
    <div v-if="lastError" class="browser-error" role="status">
      {{ lastError }}
    </div>

    <!-- 网页本身：Electron 的 <webview>，跟别的插件面板一样是页签里的一块内容 -->
    <div class="browser-view-host">
      <webview
        ref="webviewEl"
        class="browser-view"
        :partition="BROWSER_PARTITION"
        :src="currentSrc"
        data-role="browser-webview"
      ></webview>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, ArrowRight, Globe, Loader2, Pause, Play, RotateCw } from 'lucide-vue-next'
import ActionBar from '@/components/common/ActionBar.vue'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import {
  claimBrowser,
  installBrowserListeners,
  refreshState,
  registerWebview,
  releaseBrowser,
  setPaused,
  useBrowserPanel,
  type WebviewElement,
} from '@/composables/useBrowserPanel'
import { BROWSER_PARTITION } from '@/utils/browserPartition'
import { appLog } from '@/utils/appLog'

/**
 * 浏览器页签：工具条 + 一个 `<webview>`。
 *
 * `<webview>` 是 Electron 提供的页面元素（长得像 iframe，但里面是一整页
 * 独立网页、独立存储分区）。它要主窗口打开 `webviewTag` 开关才能用，所以
 * 这个页签只在桌面客户端里出现（见 plugins/browser/plugin.ts 的 available）。
 *
 * 命令由服务端经 WS 推过来（`browser_command`），本组件只负责把命令交给
 * useBrowserPanel 跑，再把结果交回去——动作本身在页面里执行。
 */
const props = defineProps<{ active?: boolean }>()
const { t } = useI18n()
const { paused, busy, lastError } = useBrowserPanel()
const { onEvent } = useGlobalEvents()

const webviewEl = ref<WebviewElement | null>(null)
const address = ref('')
const currentSrc = ref('about:blank')
const canGoBack = ref(false)
const canGoForward = ref(false)

const TAG = 'BrowserPanel'

/** 状态灯上的一句话：正在操作 / 已暂停 / 待命。 */
const aiStateLabel = computed(() => {
  if (paused.value) return t('browser.aiPaused')
  if (busy.value) return t('browser.aiWorking')
  return t('browser.aiIdle')
})

const aiStateTitle = computed(() => aiStateLabel.value)

function navigateFromAddress(): void {
  const raw = address.value.trim()
  if (!raw) return
  const url = /^https?:\/\//i.test(raw) ? raw : `https://${raw}`
  currentSrc.value = url
  void webviewEl.value?.loadURL(url)
}

function goBack(): void {
  webviewEl.value?.goBack()
}

function goForward(): void {
  webviewEl.value?.goForward()
}

function reload(): void {
  webviewEl.value?.reload()
}

async function togglePaused(): Promise<void> {
  await setPaused(!paused.value)
}

let uninstallListeners: (() => void) | null = null
let webviewListeners: Array<{ type: string; fn: (ev: Event) => void }> = []

onMounted(() => {
  registerWebview(webviewEl.value)
  uninstallListeners = installBrowserListeners(onEvent)
  void refreshState()
  void claimBrowser()
  bindWebview()
})

onBeforeUnmount(() => {
  for (const { type, fn } of webviewListeners) webviewEl.value?.removeEventListener(type, fn)
  webviewListeners = []
  uninstallListeners?.()
  uninstallListeners = null
  registerWebview(null)
  void releaseBrowser()
})

/** `<webview>` 的导航事件 → 地址栏与前进后退按钮的状态。 */
function bindWebview(): void {
  const el = webviewEl.value
  if (!el) return
  const onNavigate = (ev: Event) => {
    const url = (ev as unknown as { url?: string }).url || el.getURL?.() || ''
    if (url && url !== 'about:blank') address.value = url
    canGoBack.value = !!el.canGoBack?.()
    canGoForward.value = !!el.canGoForward?.()
  }
  const onTitle = () => {
    appLog.d(TAG, `title: ${el.getTitle?.() || ''}`)
  }
  const events: Array<[string, (ev: Event) => void]> = [
    ['did-navigate', onNavigate],
    ['did-navigate-in-page', onNavigate],
    ['page-title-updated', onTitle],
  ]
  for (const [type, fn] of events) {
    el.addEventListener(type, fn)
    webviewListeners.push({ type, fn })
  }
}

// 页签从别的 tab 切回来时重新绑定一次（<webview> 可能刚挂载）。
watch(
  () => props.active,
  (isActive) => {
    if (isActive && webviewEl.value) {
      registerWebview(webviewEl.value)
      if (!webviewListeners.length) bindWebview()
    }
  },
)
</script>

<style scoped>
.browser-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
}

.browser-toolbar {
  flex-shrink: 0;
}

.browser-heading {
  display: flex;
  align-items: center;
  gap: 6px;
  flex: 1 1 auto;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: 600;
}

.browser-bar {
  display: flex;
  align-items: center;
  gap: 6px;
  padding: 6px 8px;
  flex-shrink: 0;
  border-bottom: 1px solid var(--border-color, #e5e7eb);
}

.browser-address {
  flex: 1 1 auto;
  min-width: 0;
  height: 28px;
  padding: 0 8px;
  font-size: var(--font-size-sm);
  color: var(--text-primary, #111);
  background: var(--bg-tertiary, #f3f4f6);
  border: 1px solid var(--border-color, #e5e7eb);
  border-radius: 6px;
  outline: none;
}

.browser-address:focus {
  border-color: var(--accent-color, #3b82f6);
}

.browser-ai-state {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #6b7280);
  white-space: nowrap;
}

.browser-ai-state--busy {
  color: var(--accent-color, #3b82f6);
}

.browser-ai-state--paused {
  color: var(--warning-color, #d97706);
}

.browser-ai-spinner {
  animation: browser-ai-spin 1s linear infinite;
}

@keyframes browser-ai-spin {
  from {
    transform: rotate(0deg);
  }
  to {
    transform: rotate(360deg);
  }
}

.browser-error {
  flex-shrink: 0;
  padding: 6px 8px;
  font-size: var(--font-size-xs);
  color: var(--danger-color, #dc2626);
  background: var(--bg-tertiary, #fef2f2);
  border-bottom: 1px solid var(--border-color, #e5e7eb);
}

.browser-view-host {
  flex: 1 1 auto;
  min-height: 0;
  position: relative;
}

.browser-view {
  width: 100%;
  height: 100%;
  border: 0;
  display: flex;
}
</style>
