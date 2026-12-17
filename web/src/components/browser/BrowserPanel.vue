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
      <!-- 「+」放在工具条上，不在标签条里：只有一个标签时标签条不显示，放那儿
           就永远点不到第二个标签了。 -->
      <button
        class="header-btn"
        :title="t('browser.newTab')"
        :aria-label="t('browser.newTab')"
        data-action="new-tab"
        @click="newTab"
      >
        <Plus :size="14" />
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

    <!-- 多标签：每个标签一个 <webview>，用 v-show 保留（切标签不丢页面状态）。
         共用同一个存储分区，所以标签之间共享登录态——就是一个普通浏览器的行为。 -->
    <div v-if="tabs.length > 1" class="browser-tabs" role="tablist">
      <button
        v-for="tab in tabs"
        :key="tab.id"
        type="button"
        role="tab"
        class="browser-tab"
        :class="{ 'browser-tab--active': tab.id === activeTabId }"
        :aria-selected="tab.id === activeTabId"
        :title="tab.url || t('browser.newTab')"
        :data-tab-id="tab.id"
        @click="selectTab(tab.id)"
      >
        <span class="browser-tab-title">{{ tab.title || tab.url || t('browser.newTab') }}</span>
        <span
          v-if="tabs.length > 1"
          class="browser-tab-close"
          role="button"
          :aria-label="t('browser.closeTab')"
          data-action="close-tab"
          @click.stop="closeTab(tab.id)"
        >×</span>
      </button>
    </div>

    <!-- 网页本身：Electron 的 <webview>，跟别的插件面板一样是页签里的一块内容 -->
    <div class="browser-view-host">
      <webview
        v-for="tab in tabs"
        :key="tab.id"
        :ref="(el: unknown) => setWebviewRef(tab.id, el)"
        v-show="tab.id === activeTabId"
        class="browser-view"
        :partition="BROWSER_PARTITION"
        :src="tab.src"
        data-role="browser-webview"
        :data-tab-id="tab.id"
      ></webview>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, ArrowRight, Globe, Loader2, Pause, Play, Plus, RotateCw } from 'lucide-vue-next'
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
import { browserOpenSignal, takeBrowserUrl } from '@/composables/useBrowserOpen'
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

const address = ref('')
const canGoBack = ref(false)
const canGoForward = ref(false)

const TAG = 'BrowserPanel'

/**
 * 多标签：每个标签一个 <webview>，共用同一个存储分区。
 *
 * 标签的 `src` 只写一次（创建时），之后由用户或 AI 导航改写——不给它绑
 * 一个会随每次输入变化的值，否则地址栏里敲一个字就会触发一次导航。
 */
interface BrowserTab {
  id: string
  src: string
  url: string
  title: string
}

const MAX_TABS = 8
const tabs = ref<BrowserTab[]>([])
const activeTabId = ref('')
/** tab id → <webview> 元素。多标签时每个标签一个，按 id 取。 */
const webviews = new Map<string, WebviewElement>()

let tabSeq = 0
function nextTabId(): string {
  tabSeq += 1
  return `tab-${tabSeq}`
}

function activeTab(): BrowserTab | undefined {
  return tabs.value.find((t) => t.id === activeTabId.value)
}

/** 当前标签的 <webview>：AI 的命令与工具条按钮都作用在它上面。 */
function activeWebview(): WebviewElement | null {
  return webviews.get(activeTabId.value) ?? null
}

/** `<webview>` 的 ref 回调：按标签 id 记下来，并绑定它的事件。 */
function setWebviewRef(tabId: string, el: unknown): void {
  const view = (el as WebviewElement | null) ?? null
  if (!view) {
    webviews.delete(tabId)
    return
  }
  if (webviews.get(tabId) === view) return
  webviews.set(tabId, view)
  bindTabWebview(tabId, view)
  if (tabId === activeTabId.value) registerWebview(view)
}

/** 新建一个空白标签并切过去。 */
function newTab(): void {
  if (tabs.value.length >= MAX_TABS) {
    appLog.w(TAG, `tab limit reached (${MAX_TABS}), ignoring newTab`)
    return
  }
  const tab: BrowserTab = { id: nextTabId(), src: 'about:blank', url: '', title: '' }
  tabs.value.push(tab)
  selectTab(tab.id)
}

/** 关掉一个标签；关掉当前标签时切到邻居（没有邻居就留一个空白标签）。 */
function closeTab(tabId: string): void {
  const idx = tabs.value.findIndex((t) => t.id === tabId)
  if (idx === -1) return
  tabs.value.splice(idx, 1)
  webviews.delete(tabId)
  if (tabs.value.length === 0) {
    newTab()
    return
  }
  if (tabId === activeTabId.value) {
    const next = tabs.value[Math.min(idx, tabs.value.length - 1)]
    selectTab(next.id)
  }
}

/** 切到一个标签：地址栏与工具条状态跟着它走，AI 的命令也作用在它上面。 */
function selectTab(tabId: string): void {
  activeTabId.value = tabId
  const tab = tabs.value.find((t) => t.id === tabId)
  address.value = tab?.url || tab?.src || ''
  const view = webviews.get(tabId) ?? null
  registerWebview(view)
  canGoBack.value = !!view?.canGoBack?.()
  canGoForward.value = !!view?.canGoForward?.()
}

/** 给一个标签的 <webview> 绑导航事件（地址栏 / 前进后退 / 标题）。 */
function bindTabWebview(tabId: string, el: WebviewElement): void {
  const update = (url?: string) => {
    const tab = tabs.value.find((t) => t.id === tabId)
    if (!tab) return
    const resolved = url || el.getURL?.() || ''
    if (resolved && resolved !== 'about:blank') tab.url = resolved
    tab.title = el.getTitle?.() || tab.title
    if (tabId === activeTabId.value) {
      if (resolved && resolved !== 'about:blank') address.value = resolved
      canGoBack.value = !!el.canGoBack?.()
      canGoForward.value = !!el.canGoForward?.()
    }
  }
  const onNavigate = (ev: Event) => update((ev as unknown as { url?: string }).url)
  const onTitle = () => update()
  const events: Array<[string, (ev: Event) => void]> = [
    ['did-navigate', onNavigate],
    ['did-navigate-in-page', onNavigate],
    ['page-title-updated', onTitle],
  ]
  for (const [type, fn] of events) {
    el.addEventListener(type, fn)
    tabListeners.set(`${tabId}:${type}`, fn)
  }
}

/** tabId:event → listener，卸载时按这个表逐个摘掉。 */
const tabListeners = new Map<string, (ev: Event) => void>()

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
  const tab = activeTab()
  if (tab) tab.src = url
  const view = activeWebview()
  if (view && typeof view.loadURL === 'function') void view.loadURL(url)
}

function goBack(): void {
  activeWebview()?.goBack()
}

function goForward(): void {
  activeWebview()?.goForward()
}

function reload(): void {
  activeWebview()?.reload()
}

async function togglePaused(): Promise<void> {
  await setPaused(!paused.value)
}

let uninstallListeners: (() => void) | null = null

onMounted(() => {
  // 至少一个标签：页面一打开就有一块能用的网页。
  newTab()
  uninstallListeners = installBrowserListeners(onEvent)
  void refreshState()
  void claimBrowser()
  openParkedUrl()
})

/**
 * 取走端口映射停放的网址（「沙箱打开」）。
 *
 * 面板是按需加载的，所以那条请求可能在本组件挂载之前就到了——深链处理器
 * 把它停了起来（useBrowserOpen），这里取走并导航。
 */
function openParkedUrl(): void {
  const url = takeBrowserUrl()
  if (!url) return
  const tab = activeTab()
  if (tab) {
    // 当前标签还是空白（刚打开页签时那个）：直接用它，不再多开一个。
    tab.src = url
    tab.url = url
    address.value = url
  } else {
    newTab()
    const created = activeTab()
    if (created) {
      created.src = url
      created.url = url
      address.value = url
    }
  }
  // `loadURL` only exists on a real Electron <webview>; in a plain browser
  // (and in tests) the element is an unknown tag with no such method. Setting
  // `src` above is what actually navigates in that case.
  const view = activeWebview() as (WebviewElement & { loadURL?: (u: string) => Promise<void> }) | null
  if (typeof view?.loadURL === 'function') void view.loadURL(url)
}

onBeforeUnmount(() => {
  for (const [key, fn] of tabListeners) {
    const [tabId, type] = key.split(':')
    webviews.get(tabId)?.removeEventListener(type, fn)
  }
  tabListeners.clear()
  webviews.clear()
  uninstallListeners?.()
  uninstallListeners = null
  registerWebview(null)
  void releaseBrowser()
})

// 页签从别的 tab 切回来时重新绑定一次（<webview> 可能刚挂载）。
watch(
  () => props.active,
  (isActive) => {
    if (isActive) registerWebview(activeWebview())
  },
)

// 端口映射的「沙箱打开」：面板可能早就挂载着（切页签只是 v-show），所以
// 除了挂载时取一次，还要 watch 停放的网址——值一变就去导航。
const { pending: pendingBrowserUrl } = browserOpenSignal()
watch(pendingBrowserUrl, (url) => {
  if (url) openParkedUrl()
})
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

.browser-tabs {
  display: flex;
  align-items: center;
  gap: 4px;
  flex-shrink: 0;
  padding: 4px 8px 0;
  overflow-x: auto;
  border-bottom: 1px solid var(--border-color, #e5e7eb);
}

.browser-tab {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  flex: 0 1 auto;
  max-width: 180px;
  height: 26px;
  padding: 0 6px 0 10px;
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #6b7280);
  background: transparent;
  border: 1px solid transparent;
  border-bottom: none;
  border-radius: 6px 6px 0 0;
  cursor: pointer;
}

.browser-tab--active {
  color: var(--text-primary, #111);
  background: var(--bg-secondary, #fff);
  border-color: var(--border-color, #e5e7eb);
}

.browser-tab-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.browser-tab-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  flex-shrink: 0;
  border-radius: 4px;
  font-size: 14px;
  line-height: 1;
  color: var(--text-secondary, #6b7280);
}

.browser-tab-close:hover {
  background: var(--bg-tertiary, #f3f4f6);
  color: var(--text-primary, #111);
}

.browser-tab-add {
  flex-shrink: 0;
  width: 24px;
  height: 24px;
  border: none;
  border-radius: 6px;
  background: transparent;
  color: var(--text-secondary, #6b7280);
  font-size: 16px;
  line-height: 1;
  cursor: pointer;
}

.browser-tab-add:hover {
  background: var(--bg-tertiary, #f3f4f6);
  color: var(--text-primary, #111);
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
