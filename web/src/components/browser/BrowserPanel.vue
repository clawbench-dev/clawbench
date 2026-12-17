<template>
  <div class="browser-panel">
    <!-- 顶部：标签条 + 工具条，跟普通浏览器一样「标签在上面、地址栏跟着当前标签」 -->
    <div class="browser-chrome">
      <!-- 标签条恒显示：关掉只剩一个标签时条一消失，看起来就像「两个标签都
           没了」。空白标签的标题用「新标签页」，不能跟加号按钮的提示语同词，
           否则点一次加号会看到两个一模一样的「新建标签」。 -->
      <div class="browser-tabs" role="tablist">
        <button
          v-for="tab in tabs"
          :key="tab.id"
          type="button"
          role="tab"
          class="browser-tab"
          :class="{ 'browser-tab--active': tab.id === activeTabId }"
          :aria-selected="tab.id === activeTabId"
          :title="tab.url || t('browser.blankTabTitle')"
          :data-tab-id="tab.id"
          @click="selectTab(tab.id)"
        >
          <span class="browser-tab-title">{{ tab.title || tab.url || t('browser.blankTabTitle') }}</span>
          <span
            v-if="tabs.length > 1"
            class="browser-tab-close"
            role="button"
            :aria-label="t('browser.closeTab')"
            data-action="close-tab"
            @click.stop="closeTab(tab.id)"
          >×</span>
        </button>
        <button
          class="browser-tab-add"
          type="button"
          :title="t('browser.newTab')"
          :aria-label="t('browser.newTab')"
          data-action="new-tab"
          @click="newTab()"
        >
          <Plus :size="14" />
        </button>
      </div>

      <!-- 工具条：后退 / 前进 / 刷新 / 地址栏 / 暂停 -->
      <div class="browser-toolbar">
        <button
          class="browser-tool-btn"
          :disabled="!canGoBack"
          :title="t('browser.back')"
          data-action="back"
          @click="goBack"
        >
          <ArrowLeft :size="14" />
        </button>
        <button
          class="browser-tool-btn"
          :disabled="!canGoForward"
          :title="t('browser.forward')"
          data-action="forward"
          @click="goForward"
        >
          <ArrowRight :size="14" />
        </button>
        <button class="browser-tool-btn" :title="t('browser.reload')" data-action="reload" @click="reload">
          <RotateCw :size="14" />
        </button>
        <input
          v-model="address"
          class="browser-address"
          type="text"
          spellcheck="false"
          :placeholder="t('browser.addressPlaceholder')"
          data-role="browser-address"
          @keydown.enter="navigateFromAddress"
        />
        <!-- AI 只在真的在操作时才露面；平时不显示，更不常驻「AI 待命」。
             暂停是用户自己按的，那时必须有个地方说明「已暂停」，不然恢复
             按钮就没有对应的状态。 -->
        <span
          v-if="busy || paused"
          class="browser-ai-state"
          :class="{ 'browser-ai-state--busy': busy, 'browser-ai-state--paused': paused }"
          :title="aiStateTitle"
          data-role="browser-ai-state"
        >
          <Loader2 v-if="busy" :size="12" class="browser-ai-spinner" />
          <span>{{ aiStateLabel }}</span>
        </span>
        <button
          class="browser-tool-btn"
          :class="{ 'is-on': paused }"
          :title="paused ? t('browser.resume') : t('browser.pause')"
          data-action="toggle-ai"
          @click="togglePaused"
        >
          <Play v-if="paused" :size="14" />
          <Pause v-else :size="14" />
        </button>
      </div>
    </div>

    <!-- 提示条：认领失败 / 被接管 / 地址栏输入不合法 -->
    <div v-if="lastError" class="browser-error" role="status">
      {{ lastError }}
    </div>

    <!-- 网页本身。

         桌面端：每个标签一个 <webview>，用 v-show 保留（切标签不丢页面状态）。
         共用同一个存储分区，所以标签之间共享登录态。

         安卓端：安卓的 WebView 里放不了另一个 WebView，所以网页是原生盖在
         这块区域上的一块视图，位置由这里量好再报过去（`reportViewRect`）。
         这一层（标签条、工具条、空状态）两边是同一份代码。

         `allowpopups`：没有它，网页里 `target="_blank"` 的链接和 window.open
         连请求都到不了主进程（实测：不开时 setWindowOpenHandler 根本不触发，
         新窗口请求被 Electron 直接吞掉）。它不代表会弹窗——主进程的
         setWindowOpenHandler 一律 deny，只是把网址转回这个页签新开一个标签
         （见 desktop/src/main/browser.ts）。 -->
    <div ref="viewHostRef" class="browser-view-host">
      <template v-if="!nativeBrowser">
        <webview
          v-for="tab in tabs"
          :key="tab.id"
          :ref="(el: unknown) => setWebviewRef(tab.id, el)"
          v-show="tab.id === activeTabId"
          class="browser-view"
          :class="{ 'browser-view--hidden': !tabHasPage(tab) }"
          :partition="BROWSER_PARTITION"
          :src="tab.src"
          allowpopups
          data-role="browser-webview"
          :data-tab-id="tab.id"
        ></webview>
      </template>
      <!-- 安卓上这块是透明的：原生网页视图就盖在它上面，所以它自己不画内容，
           只用来量「网页区有多大、在哪儿」。 -->
      <div v-else class="browser-native-slot" data-role="browser-native-slot"></div>

      <!-- 空状态：当前标签还没打开任何网页时，页面上居中放一块跟其他页签一样
           的空状态，而不是一片没有解释的空白。盖在 <webview> 上面：它是个
           透明叠层，页面一加载就撤掉（`tabHasPage`）。 -->
      <EmptyState
        v-if="showEmptyState"
        class="browser-empty"
        :icon="Globe"
        :title="t('browser.empty.title')"
        :desc="t('browser.empty.desc')"
      />

      <!-- 加载失败：页面上给一句话，而不是让用户对着空白页猜。 -->
      <div v-if="activeTabError" class="browser-load-error" role="alert" data-role="browser-load-error">
        <Globe :size="28" class="browser-load-error-icon" />
        <span class="browser-load-error-title">{{ activeTabError }}</span>
        <span class="browser-load-error-url">{{ activeTab()?.url }}</span>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft, ArrowRight, Globe, Loader2, Pause, Play, Plus, RotateCw } from 'lucide-vue-next'
import EmptyState from '@/components/common/EmptyState.vue'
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
import { browserOpenSignal, takeBrowserRequest } from '@/composables/useBrowserOpen'
import { browserErrorReason, normalizeAddressInput } from '@/utils/browserAddress'
import {
  createAndroidBrowserView,
  hideAndroidBrowser,
  installAndroidBrowserResultHook,
  isAndroidBrowserHost,
  type AndroidBrowserTabView,
} from '@/utils/androidBrowserBridge'
import { appLog } from '@/utils/appLog'

/**
 * 浏览器页签：标签条 + 工具条 + 网页区。
 *
 * 两个平台各有一套「网页」，页签的界面是同一份：
 *  - 桌面端：Electron 的 `<webview>` 元素（长得像 iframe，但里面是一整页独立
 *    网页、独立存储分区）。要主窗口打开 `webviewTag` 开关才能用；
 *  - 安卓端：安卓的 WebView 里放不了另一个 WebView，所以网页是原生盖在这块
 *    区域上的一块视图，位置由本组件量好再报过去（`reportViewRect`）。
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
 * 安卓上网页是原生盖上去的，不是 `<webview>` 元素。
 *
 * 一次性判定（宿主不会中途变）：真机上是安卓就一路走原生，测试里没这个桥
 * 就走 `<webview>` 那条路（jsdom 里 `<webview>` 只是个未知标签，够测了）。
 */
const nativeBrowser = isAndroidBrowserHost()
/** 安卓上每个标签对应的原生视图（tab id → 视图）。 */
const androidViews = new Map<string, AndroidBrowserTabView>()
/** 量网页区位置用的容器（安卓上把原生视图摆到这里）。 */
const viewHostRef = ref<HTMLElement | null>(null)

/**
 * 多标签：每个标签一个网页，共用同一份存储（安卓没有独立分区 API）。
 *
 * 标签的 `src` 只写一次（创建时是 about:blank，之后由用户或 AI 导航改写）
 * ——不给它绑一个会随每次输入变化的值，否则地址栏里敲一个字就会触发一次
 * 导航。
 */
interface BrowserTab {
  id: string
  src: string
  url: string
  title: string
  /** 加载失败的原因（空串 = 没失败）。失败时页面上给一块提示而不是空白。 */
  error: string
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

/** 当前标签的网页（桌面是 `<webview>`，安卓是原生视图的包装）：AI 的命令与工具条按钮都作用在它上面。 */
function activeWebview(): WebviewElement | null {
  if (nativeBrowser) {
    return (androidViews.get(activeTabId.value) as unknown as WebviewElement) ?? null
  }
  return webviews.get(activeTabId.value) ?? null
}

/** 这个标签是不是已经打开过网页（有真实网址，不是空白页）。 */
function tabHasPage(tab: BrowserTab): boolean {
  return !!tab.url && tab.url !== 'about:blank'
}

/** 当前标签还是空白：这时盖一块空状态。 */
const showEmptyState = computed(() => {
  const tab = activeTab()
  return !!tab && !tabHasPage(tab)
})

/** 当前标签的加载失败文案（空串 = 没失败）。 */
const activeTabError = computed(() => activeTab()?.error ?? '')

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
function newTab(url = ''): void {
  if (tabs.value.length >= MAX_TABS) {
    appLog.w(TAG, `tab limit reached (${MAX_TABS}), ignoring newTab`)
    return
  }
  const tab: BrowserTab = { id: nextTabId(), src: url || 'about:blank', url, title: '', error: '' }
  tabs.value.push(tab)
  if (nativeBrowser) ensureAndroidView(tab.id)
  selectTab(tab.id)
}

/**
 * 安卓上给一个标签建原生视图（幂等）。
 *
 * 建好之后把它的状态接到标签上：网址、标题、能否前进后退、失败原因——跟
 * 桌面端 `bindTabWebview` 里那几件事一一对应。
 */
function ensureAndroidView(tabId: string): AndroidBrowserTabView {
  const existing = androidViews.get(tabId)
  if (existing) return existing
  const view = createAndroidBrowserView(tabId)
  androidViews.set(tabId, view)
  view.onState((state) => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    if (state.url && state.url !== 'about:blank') current.url = state.url
    if (state.title) current.title = state.title
    if (state.error) current.error = t(`browser.loadError.${browserErrorReasonByCode(state.error)}`)
    else if (!state.loading) current.error = ''
    if (tabId === activeTabId.value) {
      if (state.url && state.url !== 'about:blank') address.value = state.url
      canGoBack.value = state.canGoBack
      canGoForward.value = state.canGoForward
    }
  })
  return view
}

/** 原生报来的错误码 → `browserErrorReason` 的分类（原生只给几个粗类）。 */
function browserErrorReasonByCode(code: string): ReturnType<typeof browserErrorReason> {
  if (code === 'schemeNotAllowed') return 'refused'
  return 'unknown'
}

/**
 * 把网页区的位置报给原生（安卓上原生网页视图按这个摆）。
 *
 * 量的是 `.browser-view-host` 这块：原生视图会盖在它上面，所以坐标取它相对
 * 视口的位置，尺寸取它自己的。还要判断「这块现在是不是真在屏幕上」——切到
 * 别的页签、被弹层盖住时它不显示，那就该把原生视图藏起来，否则一块网页会
 * 浮在别的界面上。
 */
function reportViewRect(): void {
  if (!nativeBrowser) return
  const host = viewHostRef.value
  const tab = activeTab()
  if (!host || !tab || !tabHasPage(tab) || !props.active) {
    hideAndroidBrowser()
    return
  }
  const r = host.getBoundingClientRect()
  if (r.width <= 0 || r.height <= 0) {
    hideAndroidBrowser()
    return
  }
  const view = androidViews.get(activeTabId.value)
  if (!view) return
  view.show({
    x: Math.round(r.left),
    y: Math.round(r.top),
    w: Math.round(r.width),
    h: Math.round(r.height),
    dpr: window.devicePixelRatio || 1,
  })
}

/** 网页区尺寸/位置变了（转屏、软键盘、分屏）就重新报一次。 */
let viewHostObserver: ResizeObserver | null = null

/** 关掉一个标签；关掉当前标签时切到邻居（没有邻居就留一个空白标签）。 */
function closeTab(tabId: string): void {
  const idx = tabs.value.findIndex((t) => t.id === tabId)
  if (idx === -1) return
  detachTabWebview(tabId)
  const av = androidViews.get(tabId)
  if (av) {
    av.close()
    androidViews.delete(tabId)
  }
  tabs.value.splice(idx, 1)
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
  address.value = tab?.url || ''
  if (nativeBrowser) {
    const av = ensureAndroidView(tabId)
    registerWebview(av as unknown as WebviewElement)
    const st = av.readState()
    canGoBack.value = st?.canGoBack === true
    canGoForward.value = st?.canGoForward === true
    // 空白标签没有网页可看：把原生视图藏掉，让前端的空状态露出来。
    if (tab && tabHasPage(tab)) reportViewRect()
    else hideAndroidBrowser()
    return
  }
  const view = webviews.get(tabId) ?? null
  registerWebview(view)
  canGoBack.value = !!view?.canGoBack?.()
  canGoForward.value = !!view?.canGoForward?.()
}

/** 给一个标签的 <webview> 绑导航事件（地址栏 / 前进后退 / 标题 / 失败）。 */
function bindTabWebview(tabId: string, el: WebviewElement): void {
  const tab = tabs.value.find((t) => t.id === tabId)
  if (!tab) return
  const update = (url?: string) => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    const resolved = url || el.getURL?.() || ''
    if (resolved && resolved !== 'about:blank') current.url = resolved
    current.title = el.getTitle?.() || current.title
    if (tabId === activeTabId.value) {
      if (resolved && resolved !== 'about:blank') address.value = resolved
      canGoBack.value = !!el.canGoBack?.()
      canGoForward.value = !!el.canGoForward?.()
    }
  }
  const onNavigate = (ev: Event) => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (current) current.error = ''
    update((ev as unknown as { url?: string }).url)
  }
  const onTitle = () => update()
  const onStart = () => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (current) current.error = ''
  }
  const onFail = (ev: Event) => {
    const e = ev as unknown as { errorCode?: number; isMainFrame?: boolean }
    // 子框架（广告、嵌入的播放器）失败不算这一页打不开，忽略。
    if (e.isMainFrame === false) return
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    current.error = t(`browser.loadError.${browserErrorReason(e.errorCode ?? 0)}`)
  }
  const events: Array<[string, (ev: Event) => void]> = [
    ['did-navigate', onNavigate],
    ['did-navigate-in-page', onNavigate],
    ['page-title-updated', onTitle],
    ['did-start-loading', onStart],
    ['did-fail-load', onFail],
  ]
  for (const [type, fn] of events) {
    el.addEventListener(type, fn)
    tabListeners.set(`${tabId}:${type}`, fn)
  }
}

/** 摘掉一个标签的 <webview> 上挂的监听（关标签时调，否则监听留在已删元素上）。 */
function detachTabWebview(tabId: string): void {
  for (const [key, fn] of tabListeners) {
    const [id, type] = key.split(':')
    if (id !== tabId) continue
    webviews.get(tabId)?.removeEventListener(type, fn)
    tabListeners.delete(key)
  }
  webviews.delete(tabId)
}

/** tabId:event → listener，卸载时按这个表逐个摘掉。 */
const tabListeners = new Map<string, (ev: Event) => void>()

/** 状态灯上的一句话：只在「正在操作」或「已暂停」时才有内容。 */
const aiStateLabel = computed(() => {
  if (busy.value) return t('browser.aiWorking')
  if (paused.value) return t('browser.aiPaused')
  return ''
})

const aiStateTitle = computed(() => aiStateLabel.value)

/**
 * 地址栏回车。
 *
 * 这里做的三件事都不能省：把输入补成网址（`天气` → 搜索，`localhost:3000`
 * → http://localhost:3000）；导航失败要看得见——`loadURL` 会抛错，吞掉它
 * 就变成「回车毫无反应」；成功时地址栏写成规范化后的网址。
 */
function navigateFromAddress(): void {
  const url = normalizeAddressInput(address.value)
  if (!url) return
  address.value = url
  const tab = activeTab()
  if (tab) {
    tab.src = url
    tab.url = url
    tab.title = ''
    tab.error = ''
  }
  const view = activeWebview()
  if (view && typeof view.loadURL === 'function') {
    view.loadURL(url).catch((err: unknown) => {
      const tabNow = activeTab()
      if (tabNow) tabNow.error = t('browser.loadError.unknown')
      appLog.w(TAG, 'loadURL failed', err)
    })
  }
  // 安卓上原生视图在「这个标签有网页了」之前是藏着的：地址栏一按回车就得
  // 把它摆出来，否则页面加载了但用户看不到。
  if (nativeBrowser) reportViewRect()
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

let uninstallAndroidResultHook: (() => void) | null = null

onMounted(() => {
  if (nativeBrowser) uninstallAndroidResultHook = installAndroidBrowserResultHook()
  // 至少一个标签：页面一打开就有一块能用的网页。
  newTab()
  uninstallListeners = installBrowserListeners(onEvent)
  void refreshState()
  void claimBrowser()
  openParkedUrl()
  // 网页区一动（转屏、软键盘弹出、侧栏折叠）就重新量一次位置给原生。
  if (nativeBrowser && typeof ResizeObserver !== 'undefined' && viewHostRef.value) {
    viewHostObserver = new ResizeObserver(() => reportViewRect())
    viewHostObserver.observe(viewHostRef.value)
  }
})

/**
 * 取走端口映射停放的网址（「沙箱打开」）或网页里「新窗口打开」的链接。
 *
 * 面板是按需加载的，所以那条请求可能在本组件挂载之前就到了——深链处理器
 * 把它停了起来（useBrowserOpen），这里取走并导航。`newTab` 的请求新开一个
 * 标签，否则复用当前的空白标签（没有空白标签时也新开一个）。
 */
function openParkedUrl(): void {
  const req = takeBrowserRequest()
  if (!req) return
  const { url, newTab: wantsNewTab } = req
  let tab = activeTab()
  if (wantsNewTab || !tab || tabHasPage(tab)) {
    const before = tab?.id
    newTab()
    tab = activeTab()
    // 标签上限已满时 newTab() 什么都没做，当前标签也就没换——这时别再往它上面
    // 硬导航，当作这条请求没被受理。
    if (tab && tab.id === before) return
  }
  if (tab) {
    tab.src = url
    tab.url = url
    tab.title = ''
    tab.error = ''
    address.value = url
  }
  const view = activeWebview() as (WebviewElement & { loadURL?: (u: string) => Promise<void> }) | null
  // `loadURL` only exists on a real Electron <webview>; in a plain browser
  // (and in tests) the element is an unknown tag with no such method. Setting
  // `src` above is what actually navigates in that case.
  if (typeof view?.loadURL === 'function') {
    view.loadURL(url).catch((err: unknown) => appLog.w(TAG, 'open parked url failed', err))
  }
  if (nativeBrowser) reportViewRect()
}

onBeforeUnmount(() => {
  for (const [key, fn] of tabListeners) {
    const [tabId, type] = key.split(':')
    webviews.get(tabId)?.removeEventListener(type, fn)
  }
  tabListeners.clear()
  webviews.clear()
  if (viewHostObserver) {
    viewHostObserver.disconnect()
    viewHostObserver = null
  }
  for (const view of androidViews.values()) view.close()
  androidViews.clear()
  if (nativeBrowser) hideAndroidBrowser()
  uninstallAndroidResultHook?.()
  uninstallAndroidResultHook = null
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
    // 安卓上切走页签要把原生网页视图藏掉——它盖在所有界面上面，不藏的话
    // 用户切到别的页签还看得见它。
    if (nativeBrowser) {
      if (isActive) reportViewRect()
      else hideAndroidBrowser()
    }
  },
)

// 端口映射的「沙箱打开」与网页里的「新窗口打开」：面板可能早就挂载着（切页签
// 只是 v-show），所以除了挂载时取一次，还要 watch 停放的请求——值一变就去
// 导航。
const { pending: pendingBrowserUrl } = browserOpenSignal()
watch(pendingBrowserUrl, (req) => {
  if (req) openParkedUrl()
})
</script>

<style scoped>
.browser-panel {
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--panel-page-bg);
}

.browser-chrome {
  flex-shrink: 0;
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
}

/* ── 标签条 ─────────────────────────────────────────────────────────────
   恒显示，贴在最上面（跟普通浏览器一致）。标签是扁平的，选中项用底色 +
   下方一条强调线标记；关闭按钮平时淡、悬停/选中时显现。 */
.browser-tabs {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  padding: var(--space-2) var(--space-3) 0;
  overflow-x: auto;
  scrollbar-width: none;
}

.browser-tabs::-webkit-scrollbar {
  display: none;
}

.browser-tab {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: 0 1 auto;
  min-width: 0;
  max-width: calc(160 * var(--dp));
  height: calc(28 * var(--dp));
  padding: 0 var(--space-2) 0 var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .browser-tab:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

.browser-tab--active,
.browser-tab--active:hover {
  background: var(--panel-page-bg);
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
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
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  flex-shrink: 0;
  border-radius: var(--radius-xs);
  font-size: calc(14 * var(--dp));
  line-height: 1;
  color: var(--text-muted);
  opacity: 0;
  transition: opacity var(--duration-fast) ease, background var(--duration-fast) ease;
}

.browser-tab--active .browser-tab-close,
.browser-tab:hover .browser-tab-close {
  opacity: 1;
}

@media (hover: hover) {
  .browser-tab-close:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

/* 「+」跟标签同一行，一直在（标签条恒显示，所以永远点得到）。 */
.browser-tab-add {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  flex-shrink: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .browser-tab-add:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

/* ── 工具条（第二行） ───────────────────────────────────────────────────
   后退 / 前进 / 刷新 与地址栏、暂停同一行。按钮尺寸与共享的 ActionBar
   header 行一致（28dp 方形），形状/颜色也走同一套 token，只是这行里有一个
   输入框，ActionBar 管不了它（它只认图标按钮），所以自己排。 */
.browser-toolbar {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3) var(--space-3);
}

.browser-tool-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  flex-shrink: 0;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .browser-tool-btn:hover:not(:disabled) {
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
    color: var(--text-primary);
  }
}

.browser-tool-btn:active:not(:disabled) {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
}

.browser-tool-btn:disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

.browser-tool-btn.is-on {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.browser-address {
  flex: 1 1 auto;
  min-width: 0;
  height: calc(28 * var(--dp));
  padding: 0 var(--space-4);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid transparent;
  border-radius: var(--radius-full);
  outline: none;
  transition: border-color var(--duration-slow) ease, background var(--duration-slow) ease;
}

.browser-address:focus {
  background: var(--bg-primary);
  border-color: var(--accent-color);
}

.browser-address::placeholder {
  color: var(--text-muted);
}

.browser-ai-state {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  padding: 0 var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: nowrap;
}

.browser-ai-state--busy {
  color: var(--accent-color);
}

.browser-ai-state--paused {
  color: var(--color-yellow);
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
  padding: var(--space-3) var(--space-5);
  font-size: var(--font-size-xs);
  color: var(--color-red);
  background: color-mix(in srgb, var(--color-red) 8%, transparent);
  border-bottom: 1px solid var(--border-color);
}

/* ── 网页区 ─────────────────────────────────────────────────────────── */
.browser-view-host {
  flex: 1 1 auto;
  min-height: 0;
  position: relative;
  display: flex;
}

/* 安卓上这块只用来量位置（原生网页视图盖在它上面），自己什么都不画。 */
.browser-native-slot {
  flex: 1 1 auto;
  width: 100%;
  height: 100%;
  background: var(--panel-page-bg);
}

.browser-view {
  flex: 1 1 auto;
  width: 100%;
  height: 100%;
  border: 0;
  display: flex;
}

/* 空白标签的 <webview> 先藏起来：它里面是 about:blank 的白页，会把空状态
   底下的背景盖成一片白。`v-show` 控制的是标签切换（标签 id），这个类控制的
   是「这个标签还没打开网页」，两件事。 */
.browser-view--hidden {
  visibility: hidden;
}

/* 空状态盖在网页区上（它是透明叠层，不拦点击——空白标签也没有可点的）。
   EmptyState 自带 `flex: 1` 与居中，这里只负责定位。 */
.browser-empty {
  position: absolute;
  inset: 0;
  pointer-events: none;
}

/* 加载失败：盖在网页区上（失败时页面是 Chromium 的错误页/上一页残影，不该
   让用户对着它猜）。 */
.browser-load-error {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  padding: var(--space-8);
  text-align: center;
  background: var(--panel-page-bg);
  color: var(--text-muted);
}

.browser-load-error-icon {
  color: var(--text-muted);
}

.browser-load-error-title {
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.browser-load-error-url {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
}
</style>
