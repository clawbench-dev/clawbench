<template>
  <div class="browser-panel">
    <!-- 顶部：标签条 + 工具条，跟普通浏览器一样「标签在上面、地址栏跟着当前标签」 -->
    <div class="browser-chrome">
      <!-- 标签条恒显示：关掉只剩一个标签时条一消失，看起来就像「两个标签都
           没了」。空白标签的标题用「新标签页」，不能跟加号按钮的提示语同词，
           否则点一次加号会看到两个一模一样的「新建标签」。

           这一行是面板页头（browser-header），共享页头规则给高度 / 底色 / 分隔线 /
           左右内边距。最左是页签图标（Globe），然后是横向滚动的标签条；图标放在
           滚动区外面，标签再多也不会被滚走。宽屏下这个图标由面板上方的页签栏
           显示，这里的会被全局规则隐藏（见 components.css 的 panel-header-icon）。 -->
      <div class="browser-header">
        <span class="panel-header-icon" aria-hidden="true"><Globe :size="16" /></span>
        <div class="browser-tabs" role="tablist">
          <button
            v-for="tab in filteredTabs"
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
            <!-- 网页图标（favicon）：跟正经浏览器一样，标题前面一个小小的站点
                 图标。还没有图标时用个地球兜底，不占位也不留白。 -->
            <img
              v-if="tab.favicon"
              class="browser-tab-icon"
              :src="tab.favicon"
              alt=""
              aria-hidden="true"
              @error="onFaviconError(tab.id)"
            />
            <Globe v-else :size="12" class="browser-tab-icon browser-tab-icon--fallback" aria-hidden="true" />
            <span class="browser-tab-title">{{ tab.title || tab.url || t('browser.blankTabTitle') }}</span>
            <!-- 正在加载的小圈：标签多了以后只有当前标签能看见网页，转圈让
                 别的标签也在说「我在加载」。 -->
            <Loader2 v-if="tab.loading" :size="12" class="browser-tab-loading" aria-hidden="true" />
            <!-- 关闭按钮在触屏上必须一直看得见：手机上没法悬停，靠 :hover 显出来
                 的按钮等于没有。桌面上仍然悬停/选中才出现（省地方）。

                 只用一个标签时也留着：关掉它就是关掉当前这一页、回到刚打开的
                 空白状态（关完会自动补一个新的空白标签），跟普通浏览器的最后一个
                 标签一样——按钮突然消失才是反直觉。 -->
            <span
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
          <!-- 搜索标签页：标签一多时按标题或网址筛。跟「+」一样放在标签条末尾，
               打开后输入框出现在工具条下方（与页内查找同一条样式），标签条实时筛。 -->
          <button
            class="browser-tab-add"
            :class="{ 'is-on': tabSearchOpen }"
            type="button"
            :title="t('browser.tabSearchPlaceholder')"
            :aria-label="t('browser.tabSearchPlaceholder')"
            data-action="tab-search"
            @click="toggleTabSearch"
          >
            <Search :size="14" />
          </button>
        </div>
      </div>

      <!-- 工具条：后退 / 前进 / 刷新 / 地址栏 / 收藏 / 更多 -->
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
        <!-- 正在加载时刷新变「停止」，跟普通浏览器一样：点一下就不等了。 -->
        <button
          v-if="loading"
          class="browser-tool-btn"
          :title="t('browser.stop')"
          data-action="stop"
          @click="stopLoading"
        >
          <X :size="14" />
        </button>
        <button v-else class="browser-tool-btn" :title="t('browser.reload')" data-action="reload" @click="reload">
          <RotateCw :size="14" />
        </button>
        <div class="browser-address-wrap">
          <input
            v-model="address"
            class="browser-address"
            type="text"
            spellcheck="false"
            :placeholder="t('browser.searchHint')"
            data-role="browser-address"
            @focus="addressFocused = true"
            @blur="addressFocused = false"
            @keydown.enter="navigateFromAddress"
          />
          <!-- 地址栏联想：输入时掉下来历史命中（最后一条永远是「搜索」）。 -->
          <div
            v-if="addressFocused && addressSuggestions.length > 0"
            class="browser-suggest"
            data-role="browser-suggest"
          >
            <button
              v-for="s in addressSuggestions"
              :key="(s.search ? 's:' : 'h:') + s.url"
              class="browser-suggest-item"
              type="button"
              data-action="suggest"
              @mousedown.prevent="pickSuggestion(s)"
            >
              <span class="browser-suggest-kind">
                {{ s.search ? t('browser.suggestKindSearch') : t('browser.suggestKindHistory') }}
              </span>
              <span class="browser-suggest-text">
                {{ s.search ? t('browser.suggestSearch', { text: s.title }) : (s.title || s.url) }}
              </span>
            </button>
          </div>
        </div>
        <!-- AI 只在真的在操作时才露面；平时不显示，更不常驻「AI 待命」。
             只留一个高亮的小机器人图标（带一点呼吸感），说明文字放进悬停提示——
             工具条这一行本来就挤，一句话常驻会把地址栏压短。
             没有「暂停 AI」按钮：要中止就在对话里停（命令是一条一条来的，
             停了就不会有下一条）。 -->
        <span
          v-if="busy"
          class="browser-ai-state"
          role="status"
          :aria-label="aiStateLabel"
          v-tip="aiStateLabel"
          data-role="browser-ai-state"
        >
          <Bot :size="14" class="browser-ai-icon" aria-hidden="true" />
        </span>
        <!-- 收藏本页（星标）：收藏了就是实心、强调色；再点一下取消收藏。 -->
        <button
          class="browser-tool-btn"
          :class="{ 'is-on': starred }"
          :disabled="!activeTab()?.url"
          :title="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
          :aria-label="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
          data-action="toggle-star"
          @click="toggleStar"
        >
          <Star :size="14" :fill="starred ? 'currentColor' : 'none'" />
        </button>
        <!-- 更多：新建标签页 / 历史记录 / 书签 / 最近打开的标签页 / 页内查找 / 清除浏览数据 -->
        <button
          class="browser-tool-btn"
          :class="{ 'is-on': menuOpen }"
          :title="t('browser.menu')"
          :aria-label="t('browser.menu')"
          data-action="menu"
          @click="toggleMenu"
        >
          <MoreVertical :size="14" />
        </button>
      </div>
      <!-- 搜索标签页：跟页内查找同一条样式（都在工具条下面，不挤标签条）。 -->
      <div v-if="tabSearchOpen" class="browser-find browser-tabsearch" data-role="browser-tab-search">
        <Search :size="14" class="browser-find-icon" aria-hidden="true" />
        <input
          v-model="tabFilter"
          class="browser-find-input"
          type="text"
          spellcheck="false"
          :placeholder="t('browser.tabSearchPlaceholder')"
          data-role="browser-tab-search-input"
          @keydown.escape="closeTabSearch"
        />
        <span v-if="filteredTabs.length === 0" class="browser-find-count">
          {{ t('browser.tabSearchEmpty') }}
        </span>
        <button
          class="browser-tool-btn"
          :title="t('browser.done')"
          data-action="tab-search-close"
          @click="closeTabSearch"
        >
          <X :size="14" />
        </button>
      </div>
      <!-- 页内查找（Ctrl+F）。条子放在工具条下面，不抢网页的键盘焦点：
           输入框由本组件拿着，回车/上下一路找下去。 -->
      <div v-if="findOpen" class="browser-find" data-role="browser-find">
        <Search :size="14" class="browser-find-icon" aria-hidden="true" />
        <input
          v-model="findQuery"
          class="browser-find-input"
          type="text"
          spellcheck="false"
          :placeholder="t('browser.findPlaceholder')"
          data-role="browser-find-input"
          @keydown.enter.prevent="findNext(($event as KeyboardEvent).shiftKey)"
          @keydown.escape="closeFind"
        />
        <span v-if="findCount" class="browser-find-count">{{ findCount }}</span>
        <button class="browser-tool-btn" :title="t('browser.findPrev')" data-action="find-prev" @click="findNext(true)">
          <ArrowLeft :size="14" />
        </button>
        <button class="browser-tool-btn" :title="t('browser.findNext')" data-action="find-next" @click="findNext(false)">
          <ArrowRight :size="14" />
        </button>
        <button class="browser-tool-btn" :title="t('browser.findClose')" data-action="find-close" @click="closeFind">
          <X :size="14" />
        </button>
      </div>

      <!-- 更多菜单（从工具条那个 ⋮ 掉下来）。放在页头容器里，定位直接跟着
           页头走——查找条展开时菜单跟着下移，不会被它压住。 -->
      <div v-if="menuOpen" class="browser-menu" data-role="browser-menu">
        <button class="browser-menu-item" type="button" data-action="menu-new-tab" @click="newTabFromMenu">
          <Plus :size="14" /><span>{{ t('browser.newTab') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-history" @click="openSheet('history')">
          <History :size="14" /><span>{{ t('browser.history') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-bookmarks" @click="openSheet('bookmarks')">
          <Star :size="14" /><span>{{ t('browser.bookmarks') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-closed" @click="openSheet('closed')">
          <History :size="14" /><span>{{ t('browser.recentClosed') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-find" @click="openFindFromMenu">
          <Search :size="14" /><span>{{ t('browser.findPlaceholder') }}</span>
        </button>
        <div class="browser-menu-sep"></div>
        <button class="browser-menu-item" type="button" data-action="menu-clear-data" @click="askClearData">
          <Trash2 :size="14" /><span>{{ t('browser.clearData') }}</span>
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
        <button class="browser-load-error-retry" type="button" data-action="retry" @click="retryActive">
          {{ t('browser.retry') }}
        </button>
      </div>
    </div>

    <!-- 浮层：点别处收起菜单 / 列表抽屉（盖在网页上，不拦键盘） -->
    <div v-if="menuOpen || sheetKind" class="browser-scrim" data-action="scrim" @click="closeSheets"></div>

    <!-- 列表抽屉：历史记录 / 书签 / 最近打开的标签页共用一套（标题 + 清空 + 每行一个 ×） -->
    <div v-if="sheetKind" class="browser-sheet" data-role="browser-sheet" :data-sheet-kind="sheetKind">
      <div class="browser-sheet-head">
        <span class="browser-sheet-title">{{ sheetTitle }}</span>
        <button
          v-if="sheetRows.length > 0"
          class="browser-sheet-act"
          type="button"
          data-action="sheet-clear"
          @click="clearSheet"
        >
          {{ t('browser.historyClear') }}
        </button>
        <button class="browser-sheet-close" type="button" :title="t('browser.done')" data-action="sheet-close" @click="closeSheets">
          <X :size="14" />
        </button>
      </div>
      <div v-if="sheetRows.length === 0" class="browser-history-empty" data-role="browser-sheet-empty">
        {{ sheetEmpty }}
      </div>
      <div v-else class="browser-history-list">
        <div v-for="row in sheetRows" :key="row.url" class="browser-history-row">
          <span v-if="row.time" class="browser-history-time">{{ row.time }}</span>
          <!-- 站点图标：有就画图标（加载失败 / 没有才退回首字母）。 -->
          <span class="browser-history-fav">
            <img
              v-if="row.favicon && !failedFavicons[row.url]"
              class="browser-history-fav-img"
              :src="row.favicon"
              alt=""
              aria-hidden="true"
              @error="onRowFaviconError(row.url)"
            />
            <template v-else>{{ letterOf(row.title || row.url) }}</template>
          </span>
          <button class="browser-history-main" type="button" data-action="sheet-open" @click="openSheetRow(row)">
            <span class="browser-history-title">{{ row.title || row.url }}</span>
            <span class="browser-history-url">{{ row.url }}</span>
          </button>
          <button
            class="browser-history-remove"
            type="button"
            :title="t('browser.historyRemove')"
            data-action="sheet-remove"
            @click="removeSheetRow(row)"
          >×</button>
        </div>
      </div>
    </div>

    <!-- 清除浏览数据的确认（与安卓端同一个措辞） -->
    <div v-if="clearDataOpen" class="browser-confirm-scrim" data-role="browser-clear-confirm">
      <div class="browser-confirm">
        <div class="browser-confirm-title">{{ t('browser.clearDataConfirmTitle') }}</div>
        <div class="browser-confirm-message">{{ t('browser.clearDataConfirmMessage') }}</div>
        <div class="browser-confirm-actions">
          <button class="browser-confirm-btn" type="button" data-action="clear-cancel" @click="clearDataOpen = false">
            {{ t('browser.clearDataConfirmCancel') }}
          </button>
          <button
            class="browser-confirm-btn browser-confirm-btn--primary"
            type="button"
            data-action="clear-confirm"
            @click="confirmClearData"
          >
            {{ t('browser.clearDataConfirmOk') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ArrowLeft,
  ArrowRight,
  Bot,
  Globe,
  History,
  Loader2,
  MoreVertical,
  Plus,
  RotateCw,
  Search,
  Star,
  Trash2,
  X,
} from 'lucide-vue-next'
import EmptyState from '@/components/common/EmptyState.vue'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { useToast } from '@/composables/useToast'
import {
  claimBrowser,
  installBrowserListeners,
  refreshState,
  registerTabBridge,
  registerWebview,
  releaseBrowser,
  useBrowserPanel,
  type WebviewElement,
} from '@/composables/useBrowserPanel'
import { BROWSER_PARTITION } from '@/utils/browserPartition'
import { browserOpenSignal, takeBrowserRequest } from '@/composables/useBrowserOpen'
import { browserErrorReason, normalizeAddressInput, SEARCH_BASE_URL } from '@/utils/browserAddress'
import { parseLoopbackTarget } from '@/utils/loopbackUrl'
import {
  createAndroidBrowserView,
  hideAndroidBrowser,
  installAndroidBrowserResultHook,
  isAndroidBrowserHost,
  type AndroidBrowserTabView,
} from '@/utils/androidBrowserBridge'
import {
  clearBrowserData,
  formatHistoryTime,
  letterOf,
  loadHistory,
  loadSavedTabs,
  pushRecentlyClosed,
  recordVisit,
  removeBookmark,
  removeRecentlyClosed,
  removeVisit,
  saveSavedTabs,
  setBookmarkFavicon,
  setHistoryFavicon,
  suggestFor,
  toggleBookmark,
  useBrowserChrome,
  clearHistory as clearHistoryStore,
  clearBookmarks as clearBookmarksStore,
  clearRecentlyClosed as clearRecentlyClosedStore,
  type AddressSuggestion,
} from '@/composables/useBrowserChrome'
import { getNative } from '@/utils/clawbenchNative'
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
 *
 * 桌面端是「标签条 + 工具条」的老样子（标签在上面、地址栏跟着当前标签）。
 * 这一版补上的功能都从工具条与「更多」菜单进去：星标收藏本页、历史记录 /
 * 书签 / 最近打开的标签页（共用一个列表抽屉）、标签条上的搜索标签页、地址栏
 * 联想、清除浏览数据（要确认）；再往下是会话恢复（标签清单存本机）。
 */
const props = defineProps<{ active?: boolean }>()
const { t } = useI18n()
const { busy, lastError, claimed } = useBrowserPanel()
const { onEvent } = useGlobalEvents()
const toast = useToast()
const { history, bookmarks, closedTabs } = useBrowserChrome()

const address = ref('')
const canGoBack = ref(false)
const canGoForward = ref(false)

/** 当前标签是不是正在加载（决定刷新按钮显示成「停止」还是「刷新」）。 */
const loading = computed(() => activeTab()?.loading === true)

/** 页内查找（Ctrl+F）：条子开在工具条下面，不抢网页的键盘焦点。 */
const findOpen = ref(false)
const findQuery = ref('')
const findCount = ref('')

/** 地址栏联想（输入时掉下来那一串）。 */
const addressFocused = ref(false)

/** 更多菜单（右上角 ⋮ 掉下来的那张卡片）。 */
const menuOpen = ref(false)
/** 列表抽屉现在显示哪一种（'' = 没开）。 */
const sheetKind = ref<'' | 'history' | 'bookmarks' | 'closed'>('')
/** 清除浏览数据的确认框。 */
const clearDataOpen = ref(false)
/** 标签条上的「搜索标签页」。 */
const tabSearchOpen = ref(false)
const tabFilter = ref('')
/** 列表行里那些加载失败的站点图标（地址打不开的）：退回首字母，别留个碎图。 */
const failedFavicons = ref<Record<string, boolean>>({})

function onRowFaviconError(url: string): void {
  failedFavicons.value = { ...failedFavicons.value, [url]: true }
}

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
  /** 这一页正在加载（标签上转圈、刷新按钮变停止）。 */
  loading: boolean
  /** 网页图标（favicon 的 URL）；空 = 还没有，用地球兜底。 */
  favicon: string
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

/** 标签条上按标题或网址筛出来的标签（没输入就是全部）。 */
const filteredTabs = computed(() => {
  const q = tabFilter.value.trim().toLowerCase()
  if (!q) return tabs.value
  return tabs.value.filter((tab) =>
    (tab.title || '').toLowerCase().includes(q) || (tab.url || '').toLowerCase().includes(q))
})

/** 当前页收藏了没有（星标实心 / 空心看它）。 */
const starred = computed(() => {
  const tab = activeTab()
  return !!tab && !!tab.url && bookmarks.value.some((b) => b.url === tab.url)
})

/** 地址栏联想：历史命中 + 一条「搜索」（输入为空时 suggestFor 自己给空数组）。 */
const addressSuggestions = computed<AddressSuggestion[]>(() =>
  suggestFor(history.value, address.value, (q) => SEARCH_BASE_URL + encodeURIComponent(q)),
)

/** 列表抽屉里那几行（历史 / 书签 / 最近关闭共用一套行）。 */
interface SheetRow {
  url: string
  title: string
  time: string
  /** 站点图标（空 = 用首字母占位）。 */
  favicon: string
}

const sheetRows = computed<SheetRow[]>(() => {
  if (sheetKind.value === 'history') {
    return history.value.map((e) => ({
      url: e.url,
      title: e.title,
      time: formatHistoryTime(e.visitedAt),
      favicon: e.favicon || '',
    }))
  }
  if (sheetKind.value === 'bookmarks') {
    return bookmarks.value.map((b) => ({
      url: b.url,
      title: b.title,
      time: '',
      favicon: b.favicon || '',
    }))
  }
  if (sheetKind.value === 'closed') {
    return closedTabs.value.map((c) => ({
      url: c.url,
      title: c.title,
      time: '',
      favicon: c.favicon || '',
    }))
  }
  return []
})

const sheetTitle = computed(() => {
  if (sheetKind.value === 'history') return t('browser.history')
  if (sheetKind.value === 'bookmarks') return t('browser.bookmarks')
  if (sheetKind.value === 'closed') return t('browser.recentClosed')
  return ''
})

const sheetEmpty = computed(() => {
  if (sheetKind.value === 'history') return t('browser.historyEmpty')
  if (sheetKind.value === 'bookmarks') return t('browser.bookmarksEmpty')
  return t('browser.recentClosedEmpty')
})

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
    toast.show(t('browser.tabLimit', { max: MAX_TABS }), { icon: 'warning', type: 'info', duration: 2000 })
    return
  }
  const tab: BrowserTab = { id: nextTabId(), src: url || 'about:blank', url, title: '', error: '', loading: false, favicon: '' }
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
    if (state.favicon !== undefined) {
      current.favicon = state.favicon
      if (state.favicon) {
        setHistoryFavicon(current.url, state.favicon)
        setBookmarkFavicon(current.url, state.favicon)
      }
    }
    current.loading = state.loading
    if (state.findCount !== undefined) {
      if (state.findCount === '') findCount.value = ''
      else if (state.findCount === '0') findCount.value = t('browser.findNoResult')
      else {
        const parts = state.findCount.split('/')
        findCount.value = t('browser.findCount', { active: parts[0], total: parts[1] })
      }
    }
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
  // 记住它：「最近打开的标签页」里还能把它重新打开（空白标签没有网址，会被忽略）。
  const closing = tabs.value[idx]
  pushRecentlyClosed(closing.url, closing.title, Date.now(), closing.favicon)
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
    // 记进历史（同一网址只留最近一次；带上站点图标，列表里才不是首字母）。
    if (resolved && resolved !== 'about:blank') {
      recordVisit(resolved, current.title, Date.now(), current.favicon)
    }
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
  const onFavicon = (ev: Event) => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    const list = (ev as unknown as { favicons?: string[] }).favicons
    const icon = Array.isArray(list) ? list[0] : ''
    if (!icon) return
    current.favicon = icon
    // 图标比页面标题晚到：补进历史 / 书签里，打开着的列表下次就看得到图标。
    setHistoryFavicon(current.url, icon)
    setBookmarkFavicon(current.url, icon)
  }
  const onStart = () => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    current.error = ''
    current.loading = true
  }
  const onStop = () => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (current) current.loading = false
  }
  const onFail = (ev: Event) => {
    const e = ev as unknown as { errorCode?: number; isMainFrame?: boolean }
    // 子框架（广告、嵌入的播放器）失败不算这一页打不开，忽略。
    if (e.isMainFrame === false) return
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    current.loading = false
    current.error = t(`browser.loadError.${browserErrorReason(e.errorCode ?? 0)}`)
  }
  const events: Array<[string, (ev: Event) => void]> = [
    ['did-navigate', onNavigate],
    ['did-navigate-in-page', onNavigate],
    ['page-title-updated', onTitle],
    ['page-favicon-updated', onFavicon],
    ['did-start-loading', onStart],
    ['did-stop-loading', onStop],
    ['did-fail-load', onFail],
    ['found-in-page', onFoundInPage],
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

/** 状态灯上的一句话：只在 AI 真的在操作时才有内容。 */
const aiStateLabel = computed(() => (busy.value ? t('browser.aiWorking') : ''))

/**
 * 地址栏回车。
 *
 * 这里做的三件事都不能省：把输入补成网址（`天气` → 搜索，`localhost:3000`
 * → http://localhost:3000）；导航失败要看得见——`loadURL` 会抛错，吞掉它
 * 就变成「回车毫无反应」；成功时地址栏写成规范化后的网址。
 *
 * 本机地址（`127.0.0.1:3000` / `localhost:5173`）在客户端里指的是**用户那台
 * 电脑**，而用户想看的东西常常长在服务端那台机器上：先补一条端口映射并把
 * 地址改到客户端本地监听的那个端口再打开。不是本机地址时同步直开，不绕这
 * 一圈。
 */
function navigateFromAddress(): void {
  const url = normalizeAddressInput(address.value)
  if (!url) return
  address.value = url
  if (!parseLoopbackTarget(url)) {
    navigateTo(url)
    return
  }
  void resolveLoopbackUrl(url).then(navigateTo)
}

/**
 * 本机地址 → 该真正打开的那个地址（失败时原样返回，让浏览器把真实的失败
 * 报出来）。动态 import 是为了不把端口映射那一整串依赖拖进这个面板的静态
 * 依赖图——与 `useBrowserPanel.ensureLocalPortFor` 同一个做法。
 */
async function resolveLoopbackUrl(url: string): Promise<string> {
  try {
    const { usePortForward } = await import('@/composables/usePortForward')
    return await usePortForward().ensureBrowserLoopbackUrl(url)
  } catch (err) {
    appLog.w(TAG, 'resolveLoopbackUrl failed', err)
    return url
  }
}

/** 真的把当前标签导航到 `url`。 */
function navigateTo(url: string): void {
  const tab = activeTab()
  if (tab) {
    tab.src = url
    tab.url = url
    tab.title = ''
    tab.error = ''
    tab.loading = true
    tab.favicon = ''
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

/**
 * 页内查找：Ctrl+F 打开条子，回车/Shift+回车在匹配之间跳。
 *
 * 桌面端的 `<webview>` 自带 `findInPage` / `stopFindInPage`（返回请求号，
 * 结果经 `found-in-page` 事件回来）；安卓的原生视图没有查找接口，所以安卓上
 * 这个条子会给出「搜不到」的提示而不是假装成功。
 */
function openFind(): void {
  findOpen.value = true
  findCount.value = ''
  // 打开后焦点落在输入框（nextTick 让 v-if 先渲染出来）。
  void nextTick(() => {
    const el = viewHostRef.value?.parentElement?.querySelector<HTMLInputElement>('[data-role="browser-find-input"]')
    el?.focus()
    el?.select()
  })
}

function closeFind(): void {
  findOpen.value = false
  findCount.value = ''
  if (nativeBrowser) {
    androidViews.get(activeTabId.value)?.findInPage('')
    return
  }
  const view = activeWebview() as (WebviewElement & { stopFindInPage?: (action: string) => void }) | null
  if (typeof view?.stopFindInPage === 'function') view.stopFindInPage('clearSelection')
}

function findNext(backwards = false): void {
  const query = findQuery.value
  if (!query) return
  if (nativeBrowser) {
    const av = androidViews.get(activeTabId.value)
    if (!av) return
    av.findInPage(query)
    return
  }
  const view = activeWebview() as (WebviewElement & {
    findInPage?: (text: string, options?: { forward?: boolean; findNext?: boolean }) => number
  }) | null
  if (!view || typeof view.findInPage !== 'function') {
    findCount.value = t('browser.findUnsupported')
    return
  }
  view.findInPage(query, { forward: !backwards, findNext: true })
}

/** `<webview>` 的 `found-in-page` 事件：把「第几个 / 共几个」写进条子。 */
function onFoundInPage(ev: Event): void {
  const e = ev as unknown as { result?: { activeMatchOrdinal?: number; matches?: number } }
  const active = e.result?.activeMatchOrdinal ?? 0
  const total = e.result?.matches ?? 0
  findCount.value = total > 0
    ? t('browser.findCount', { active, total })
    : t('browser.findNoResult')
}

/**
 * 键盘（只在浏览器页签激活时接管）：Ctrl+F 查找、Ctrl+T 新标签、Ctrl+W 关标签、
 * Ctrl+Tab 切标签、Alt+← / Alt+→ 后退前进、Esc 收浮层。
 *
 * Ctrl+Shift+T / Ctrl+Shift+W 不接管——那是「恢复关闭的标签 / 关窗口」，
 * 当成「新标签 / 关标签」是误触。
 */
function onPanelKeydown(e: KeyboardEvent): void {
  if (!props.active) return
  if (e.altKey && !e.ctrlKey && !e.metaKey && e.key === 'ArrowLeft') {
    e.preventDefault()
    goBack()
    return
  }
  if (e.altKey && !e.ctrlKey && !e.metaKey && e.key === 'ArrowRight') {
    e.preventDefault()
    goForward()
    return
  }
  const mod = e.ctrlKey || e.metaKey
  const key = e.key.toLowerCase()
  if (mod && key === 'f') {
    e.preventDefault()
    openFind()
    return
  }
  if (mod && !e.shiftKey && key === 't') {
    e.preventDefault()
    newTab()
    return
  }
  if (mod && !e.shiftKey && key === 'w') {
    e.preventDefault()
    if (activeTabId.value) closeTab(activeTabId.value)
    return
  }
  if (e.ctrlKey && e.key === 'Tab') {
    e.preventDefault()
    cycleTab(e.shiftKey ? -1 : 1)
    return
  }
  if (e.key === 'Escape') {
    if (clearDataOpen.value) {
      e.preventDefault()
      clearDataOpen.value = false
      return
    }
    if (findOpen.value) {
      e.preventDefault()
      closeFind()
      return
    }
    if (menuOpen.value || sheetKind.value) {
      e.preventDefault()
      closeSheets()
      return
    }
    if (tabSearchOpen.value) {
      e.preventDefault()
      closeTabSearch()
    }
  }
}

/** 切到下一个 / 上一个标签（Ctrl+Tab）。 */
function cycleTab(step: number): void {
  const list = tabs.value
  if (list.length <= 1) return
  const idx = list.findIndex((t) => t.id === activeTabId.value)
  if (idx === -1) return
  const next = (idx + step + list.length) % list.length
  selectTab(list[next].id)
}

/** 图标加载失败（有的站点给的 favicon 地址打不开）：退回地球，别留个碎图。 */
function onFaviconError(tabId: string): void {
  const tab = tabs.value.find((t) => t.id === tabId)
  if (tab) tab.favicon = ''
}

/** 停止加载：点一下就不等了（加载慢的站、点错了链接时用）。 */
function stopLoading(): void {
  const view = activeWebview() as (WebviewElement & { stop?: () => void }) | null
  if (typeof view?.stop === 'function') {
    view.stop()
  } else {
    // 安卓的原生视图没有 stop：用 about:blank 之外的办法没有，先记一条日志。
    appLog.d(TAG, 'stopLoading: view has no stop()')
  }
  const tab = activeTab()
  if (tab) tab.loading = false
}

/** 加载失败页上的「重试」（把当前网址再导航一次）。 */
function retryActive(): void {
  const tab = activeTab()
  if (!tab?.url) return
  tab.error = ''
  navigateTo(tab.url)
}

/** 点了一条地址栏联想：搜索那条按搜索词走，历史那条直接打开。 */
function pickSuggestion(s: AddressSuggestion): void {
  address.value = s.url
  addressFocused.value = false
  navigateFromAddress()
}

// ── 更多菜单 / 列表抽屉 / 星标 ────────────────────────────────────────────

function toggleMenu(): void {
  sheetKind.value = ''
  menuOpen.value = !menuOpen.value
}

/** 打开列表抽屉（历史记录 / 书签 / 最近打开的标签页 共用）。 */
function openSheet(kind: 'history' | 'bookmarks' | 'closed'): void {
  menuOpen.value = false
  sheetKind.value = kind
}

function closeSheets(): void {
  menuOpen.value = false
  sheetKind.value = ''
}

function newTabFromMenu(): void {
  closeSheets()
  newTab()
}

function openFindFromMenu(): void {
  closeSheets()
  openFind()
}

/** 星标：当前页收藏 / 取消收藏。 */
function toggleStar(): void {
  const tab = activeTab()
  if (!tab || !tab.url) return
  const added = toggleBookmark(tab.url, tab.title, Date.now(), tab.favicon)
  toast.show(added ? t('browser.bookmarkAdded') : t('browser.bookmarkRemoved'), {
    icon: 'star', type: 'success', duration: 1500,
  })
}

/** 列表抽屉里点一行：历史 / 书签在当前标签打开；最近关闭的重新开一个标签。 */
function openSheetRow(row: SheetRow): void {
  const kind = sheetKind.value
  closeSheets()
  if (kind === 'closed') {
    removeRecentlyClosed(row.url)
    if (tabs.value.length >= MAX_TABS) {
      toast.show(t('browser.tabLimit', { max: MAX_TABS }), { icon: 'warning', type: 'info', duration: 2000 })
      return
    }
    newTab()
    navigateTo(row.url)
    return
  }
  address.value = row.url
  navigateFromAddress()
}

/** 列表抽屉里点「×」：删掉那一行（历史 / 书签 / 最近关闭各自删自己的）。 */
function removeSheetRow(row: SheetRow): void {
  if (sheetKind.value === 'history') removeVisit(row.url)
  else if (sheetKind.value === 'bookmarks') removeBookmark(row.url)
  else removeRecentlyClosed(row.url)
}

/** 列表抽屉里的「清空」。 */
function clearSheet(): void {
  if (sheetKind.value === 'history') clearHistoryStore()
  else if (sheetKind.value === 'bookmarks') clearBookmarksStore()
  else clearRecentlyClosedStore()
}

/** 清浏览数据前问一句（与安卓端同一个流程）。 */
function askClearData(): void {
  closeSheets()
  clearDataOpen.value = true
}

/** 真的清：清浏览器分区的 Cookie/存储/缓存（主进程）+ 本机历史与存下来的标签。 */
async function confirmClearData(): Promise<void> {
  clearDataOpen.value = false
  // 走 getNative()（与别处同一个入口：它会先看鸿蒙桥再回落到 ClawBenchNative），
  // 测试里也是注入一个假桥进来验这一条。
  const native = getNative() as unknown as { browserClearData?: () => Promise<boolean> } | undefined
  const clearPartition = typeof native?.browserClearData === 'function'
    ? () => native.browserClearData!()
    : undefined
  const done = await clearBrowserData({ clearPartition })
  if (done.includes('partition')) {
    toast.show(t('browser.clearDataDone'), { icon: 'success', type: 'success', duration: 2000 })
  } else if (clearPartition) {
    toast.show(t('browser.clearDataFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } else {
    toast.show(t('browser.clearDataLocalOnly'), { icon: 'info', type: 'info', duration: 2500 })
  }
}

// ── 搜索标签页（标签条上那个放大镜） ──────────────────────────────────────

function toggleTabSearch(): void {
  if (tabSearchOpen.value) {
    closeTabSearch()
    return
  }
  tabSearchOpen.value = true
  void nextTick(() => {
    const el = viewHostRef.value?.parentElement?.querySelector<HTMLInputElement>(
      '[data-role="browser-tab-search-input"]',
    )
    el?.focus()
  })
}

function closeTabSearch(): void {
  tabSearchOpen.value = false
  tabFilter.value = ''
}

let uninstallListeners: (() => void) | null = null

let uninstallAndroidResultHook: (() => void) | null = null
let unregisterOpenTabClaim: (() => void) | null = null

/**
 * 重连后重新认领。
 *
 * 服务端在客户端 WebSocket 一断就把它的浏览器认领清掉（见
 * cmd/server/main.go 的 ws.OnClientDisconnected）——认领只在那张页面活着时
 * 算数。代价是网络抖一下、切个网、手机熄屏再亮之后，认领就没了：如果这里
 * 不补回去，AI 下一次调浏览器工具时会以为没人开着页签，去「请客户端打开
 * 页签」——用户正看着的浏览器页签会被无端切一下。
 *
 * **只在「我本来还认领着」时才补。** 认领是「后来者接管」的语义：另一台设备
 * （比如手机）正在操作时，这台设备网络抖一下重连上来就无条件 claim，会把
 * 对方的认领抢走，对方收到「已被另一台设备接管」，AI 的下一步动作也跑到
 * 这边来——这正是要避免的事。被接管时服务端会推 `browser_owner_changed`，
 * 本地 `claimed` 随之变 false，所以它正好就是「我还算不算数」这个判断。
 */
function onReconnectClaim(): void {
  if (!claimed.value) return
  void claimBrowser()
}

/**
 * 页面正在离开时（刷新 / 关页 / 跳走）放弃认领。
 *
 * **这一步不能只靠 `onBeforeUnmount`**：Vue 的卸载钩子在页面刷新和关闭时
 * 根本不跑（整个应用没有 `app.unmount()`），所以刷新时那条「撤销认领」以前
 * 一次都没发出去——服务端就一直以为还有人开着浏览器页签，跳过「自动把页签
 * 打开」，把命令推给一个已经不存在的页面，等满 60 秒超时。
 *
 * `pagehide` 才是页面真正会收到的那一下；`releaseBrowser` 里的请求带
 * `keepalive`，所以它能在文档销毁之后仍然送达。
 *
 * 服务端还有一道兜底（`ws.OnClientDisconnected`：socket 一断就清认领），
 * 所以即使这一下没发出去、或者被浏览器拒了，也不会退回到旧症状。
 */
function onPageHide(): void {
  releaseBrowser()
  saveTabs()
}

/** 把当前标签清单存下来（会话恢复：关掉客户端下次还能接着看）。 */
function saveTabs(): void {
  try {
    saveSavedTabs(
      tabs.value.map((t) => ({ url: t.url, title: t.title })),
      activeTab()?.url ?? '',
    )
  } catch (err) {
    appLog.d(TAG, 'save tabs failed', err)
  }
}

onMounted(() => {
  document.addEventListener('keydown', onPanelKeydown)
  if (nativeBrowser) uninstallAndroidResultHook = installAndroidBrowserResultHook()
  loadHistory()
  // 会话恢复：上次开着哪些标签，这次接着看（没有就开一个空白标签）。
  const saved = loadSavedTabs()
  if (saved.length > 0) {
    for (const s of saved.slice(0, MAX_TABS)) {
      const tab: BrowserTab = {
        id: nextTabId(),
        src: s.url,
        url: s.url,
        title: s.title || '',
        error: '',
        loading: true,
        favicon: '',
      }
      tabs.value.push(tab)
      if (nativeBrowser) ensureAndroidView(tab.id)
    }
    const activeSaved = saved.find((s) => s.active)
    const activeIndex = saved.findIndex((s) => s.url === (activeSaved?.url ?? saved[0].url))
    selectTab(tabs.value[activeIndex >= 0 ? activeIndex : 0].id)
  } else {
    newTab()
  }
  uninstallListeners = installBrowserListeners(onEvent)
  registerTabBridge({
    list: () => tabs.value.map((t) => ({
      id: t.id,
      title: t.title,
      url: t.url,
      active: t.id === activeTabId.value,
    })),
    switchTo: (tabId) => {
      if (!tabs.value.some((t) => t.id === tabId)) return false
      selectTab(tabId)
      return true
    },
    open: (url) => {
      if (tabs.value.length >= MAX_TABS) {
        return { ok: false, error: `标签已经到上限（${MAX_TABS} 个），先关掉一个再开` }
      }
      const before = activeTabId.value
      newTab(url ?? '')
      const tab = activeTab()
      if (!tab || tab.id === before) return { ok: false, error: '新开标签失败' }
      if (url) {
        tab.src = url
        tab.url = url
        tab.title = ''
        tab.error = ''
        tab.loading = true
        tab.favicon = ''
        address.value = url
        const view = activeWebview() as (WebviewElement & { loadURL?: (u: string) => Promise<void> }) | null
        if (typeof view?.loadURL === 'function') {
          view.loadURL(url).catch((err: unknown) => appLog.w(TAG, 'new tab loadURL failed', err))
        }
        if (nativeBrowser) reportViewRect()
      }
      return { ok: true, tabId: tab.id }
    },
    close: (tabId) => {
      if (!tabs.value.some((t) => t.id === tabId)) return false
      closeTab(tabId)
      return true
    },
  })
  void refreshState()
  void claimBrowser()
  // 服务端请这台客户端开页签时（AI 调浏览器工具而页签没开着）重新认领一次：
  // 面板可能早就挂载着（切页签只是 v-show），但当时的认领可能被另一台设备
  // 接管过，光切过来不够——要再 claim 一次才算数。
  unregisterOpenTabClaim = onEvent((event) => {
    if (event === 'browser_open_tab') void claimBrowser()
  })
  // 重连后重新认领：服务端在 socket 断开时会清掉认领（认领只在那张页面
  // 活着时算数），所以网络抖动之后要把认领补回去，别让 AI 白切一次页签。
  window.addEventListener('clawbench-reconnect', onReconnectClaim)
  // 页面真正离开时（刷新 / 关页）也要放掉认领：卸载钩子在这两个场景不跑。
  window.addEventListener('pagehide', onPageHide)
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
    tab.loading = true
    tab.favicon = ''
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
  document.removeEventListener('keydown', onPanelKeydown)
  window.removeEventListener('clawbench-reconnect', onReconnectClaim)
  window.removeEventListener('pagehide', onPageHide)
  saveTabs()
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
  unregisterOpenTabClaim?.()
  unregisterOpenTabClaim = null
  uninstallListeners?.()
  uninstallListeners = null
  registerWebview(null)
  registerTabBridge(null)
  // 页签被关掉 / 组件被拆掉时放掉认领。页面刷新与关页走不到这里（Vue 的
  // 卸载钩子在那两种场景不跑），那一条路由 `pagehide` 监听负责。
  releaseBrowser()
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

// 标签变化就存一次（会话恢复：关掉客户端下次还能接着看）。
watch(tabs, () => saveTabs(), { deep: true })
</script>

<style scoped>
.browser-panel {
  position: relative; /* 浮层（菜单 / 抽屉 / 确认框 / 遮罩）按它定位 */
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--panel-page-bg);
}

.browser-chrome {
  position: relative; /* 更多菜单从页头往下掉，按它定位 */
  flex-shrink: 0;
  /* 底色与分隔线由标签条那一行（`.browser-header`，共享页头规则）给；
     工具条那一行跟它同底色，自己补一条下边线。 */
  background: var(--bg-secondary);
}

/* ── 标签条（页头那一行） ───────────────────────────────────────────────
   这一行就是面板的页头（`.browser-header`）：共享规则（css/components.css 的
   .col-left .tab-panel 规则）给它统一的高度、底色、左右内边距与分隔线；最左的
   页签图标在共享页头规则之外，由全局 `.panel-header-icon` 样式负责几何（窄屏才
   显示，宽屏由面板上方的页签栏显示同一个图标）。

   下面是可滚动的标签条：标签是**固定宽度**、不按内容伸缩的，一行放不下就横向
   滚动。早先写的是 `flex: 0 1 auto` + `min-width: 0`，一行挤不下时所有标签一起
   被压缩，而压缩按内容长度来——标题长的被挤成一条缝，刚打开的「新标签页」反而
   几乎不缩，看起来就是「中间几个特别窄、最右边还挺宽」。 */
.browser-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.browser-tabs {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: 1;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
  -webkit-overflow-scrolling: touch;
}

.browser-tabs::-webkit-scrollbar {
  display: none;
}

.browser-tab {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  /* 宽度跟着标题走（不留一块固定的空档），但封顶：
     - 短标题就短，不占多余地方；
     - 撑到上限就不再长，放不下时整条标签栏横向滚动。 */
  flex: 0 1 auto;
  min-width: calc(56 * var(--dp));
  max-width: calc(160 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0 var(--space-2) 0 var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: transparent;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
  user-select: none;
  -webkit-user-select: none;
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

/* 标签上那个小小的站点图标（favicon）。固定尺寸、不缩放：favicon 原图有
   16 也有 32，缩小到同一个尺寸看起来才齐。 */
.browser-tab-icon {
  flex: 0 0 auto;
  width: calc(14 * var(--dp));
  height: calc(14 * var(--dp));
  border-radius: 2px;
  object-fit: contain;
  color: var(--text-muted);
}

.browser-tab-icon--fallback {
  color: var(--text-muted);
}

.browser-tab-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 加载中的小圈：标签多了以后只有当前标签能看见网页，转圈让别的标签也在说
   「我在加载」。 */
.browser-tab-loading {
  flex: 0 0 auto;
  color: var(--accent-color);
  animation: browser-ai-spin 1s linear infinite;
}

.browser-tab-close {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  flex: 0 0 auto;
  border-radius: var(--radius-xs);
  font-size: calc(14 * var(--dp));
  line-height: 1;
  color: var(--text-muted);
  /* 桌面上悬停/选中才显现（省地方）；触屏上没有悬停，必须一直看得见——
     否则手机上根本关不掉标签（写 `opacity: 0` + `:hover` 显出来，触屏
     设备永远等不到那个 hover）。 */
  opacity: 1;
  transition: opacity var(--duration-fast) ease, background var(--duration-fast) ease;
}

@media (hover: hover) and (pointer: fine) {
  .browser-tab-close {
    opacity: 0;
  }

  .browser-tab--active .browser-tab-close,
  .browser-tab:hover .browser-tab-close {
    opacity: 1;
  }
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
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  flex: 0 0 auto;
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

/* 搜索标签页那个放大镜打开时亮一下（跟工具条按钮的 is-on 同一个意思）。 */
.browser-tab-add.is-on {
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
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
  border-bottom: 1px solid var(--border-color);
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

/* 地址栏与它的联想下拉共用一个定位容器：下拉要贴在输入框正下方。 */
.browser-address-wrap {
  position: relative;
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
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

/* 地址栏联想：历史命中 + 一条「搜索」。 */
.browser-suggest {
  position: absolute;
  top: calc(100% + 4px);
  left: 0;
  right: 0;
  z-index: 22;
  display: flex;
  flex-direction: column;
  padding: var(--space-1) 0;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  box-shadow: var(--shadow-lg);
  max-height: calc(280 * var(--dp));
  overflow-y: auto;
}

.browser-suggest-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-3);
  background: none;
  border: none;
  cursor: pointer;
  text-align: left;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

@media (hover: hover) {
  .browser-suggest-item:hover {
    background: var(--bg-tertiary);
  }
}

.browser-suggest-kind {
  flex: 0 0 auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.browser-suggest-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* AI 在操作时的状态标：一个高亮的小机器人，旁边不占文字。
   位置尺寸对齐旁边的 28dp 工具按钮，图标自己轻轻呼吸（不转圈——转圈是
   「在加载」，这里说的是「有人在动这一页」）。 */
.browser-ai-state {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  flex-shrink: 0;
  color: var(--accent-color);
}

.browser-ai-icon {
  animation: browser-ai-breathe 1.6s ease-in-out infinite;
}

@keyframes browser-ai-breathe {
  0%,
  100% {
    opacity: 1;
    transform: scale(1);
  }
  50% {
    opacity: var(--opacity-soft);
    transform: scale(0.9);
  }
}

/* 呼吸是在说「还在动」——冻结它就读作卡住了，所以刻意不做
   prefers-reduced-motion opt-out（与 BusyBar / 加载环同一条规则）。 */

/* 标签上加载圈用的旋转（`.browser-tab-loading`）。 */
@keyframes browser-ai-spin {
  from {
    transform: rotate(0deg);
  }
  to {
    transform: rotate(360deg);
  }
}

/* ── 页内查找条 ──────────────────────────────────────────────────────── */
.browser-find {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: 0 var(--space-3) var(--space-2);
}

.browser-find-icon {
  flex: 0 0 auto;
  color: var(--text-muted);
}

.browser-find-input {
  flex: 1 1 auto;
  min-width: 0;
  height: calc(26 * var(--dp));
  padding: 0 var(--space-3);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid transparent;
  border-radius: var(--radius-sm);
  outline: none;
}

.browser-find-input:focus {
  background: var(--bg-primary);
  border-color: var(--accent-color);
}

.browser-find-count {
  flex: 0 0 auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  white-space: nowrap;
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

.browser-load-error-retry {
  padding: var(--space-2) var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

/* ── 更多菜单（从工具条的 ⋮ 掉下来） ─────────────────────────────────── */
.browser-menu {
  position: absolute;
  top: 100%;
  right: var(--space-2);
  z-index: 25;
  width: calc(220 * var(--dp));
  display: flex;
  flex-direction: column;
  padding: var(--space-2) 0;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
}

.browser-menu-sep {
  height: 1px;
  margin: var(--space-1) var(--space-3) var(--space-2);
  background: var(--border-color);
}

.browser-menu-item {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: none;
  border: none;
  cursor: pointer;
  text-align: left;
}

@media (hover: hover) {
  .browser-menu-item:hover {
    background: var(--bg-tertiary);
    color: var(--text-primary);
  }
}

/* ── 遮罩（点别处收起菜单 / 抽屉） ───────────────────────────────────── */
.browser-scrim {
  position: absolute;
  inset: 0;
  z-index: 24;
  background: rgba(0, 0, 0, 0.4);
}

/* ── 列表抽屉（历史记录 / 书签 / 最近打开的标签页 共用） ─────────────── */
.browser-sheet {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 25;
  max-height: 70%;
  display: flex;
  flex-direction: column;
  padding-bottom: var(--space-3);
  background: var(--bg-secondary);
  border-top: 1px solid var(--border-color);
  border-radius: var(--radius-lg) var(--radius-lg) 0 0;
  box-shadow: var(--shadow-lg);
}

.browser-sheet-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
}

.browser-sheet-title {
  flex: 1 1 auto;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.browser-sheet-act {
  padding: var(--space-1) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  background: none;
  border: none;
  cursor: pointer;
}

.browser-sheet-close {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  background: none;
  border: none;
  border-radius: var(--radius-sm);
  color: var(--text-muted);
  cursor: pointer;
}

.browser-history-list {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  padding: 0 var(--space-2) var(--space-2);
}

.browser-history-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-2) var(--space-2);
  border-radius: var(--radius-sm);
}

@media (hover: hover) {
  .browser-history-row:hover {
    background: var(--bg-tertiary);
  }
}

.browser-history-time {
  flex: 0 0 auto;
  width: calc(48 * var(--dp));
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.browser-history-fav {
  flex: 0 0 auto;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  background: var(--bg-tertiary);
  border-radius: calc(7 * var(--dp));
}

/* 列表行里的站点图标：跟首字母同一个方块，留一点内边距不贴边。 */
.browser-history-fav-img {
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  object-fit: contain;
}

.browser-history-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  background: none;
  border: none;
  cursor: pointer;
  text-align: left;
}

.browser-history-title {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.browser-history-url {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  max-width: 100%;
}

.browser-history-remove {
  flex: 0 0 auto;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  padding: 0;
  background: none;
  border: none;
  border-radius: var(--radius-sm);
  color: var(--text-muted);
  cursor: pointer;
}

.browser-history-empty {
  padding: var(--space-8) var(--space-4);
  text-align: center;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

/* ── 清除数据的确认 ─────────────────────────────────────────────────── */
.browser-confirm-scrim {
  position: absolute;
  inset: 0;
  z-index: 30;
  display: flex;
  align-items: center;
  justify-content: center;
  padding: var(--space-6);
  background: rgba(0, 0, 0, 0.45);
}

.browser-confirm {
  width: 100%;
  max-width: calc(320 * var(--dp));
  padding: var(--space-5);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
}

.browser-confirm-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.browser-confirm-message {
  margin-top: var(--space-3);
  font-size: var(--font-size-sm);
  line-height: 1.6;
  color: var(--text-secondary);
}

.browser-confirm-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
  margin-top: var(--space-5);
}

.browser-confirm-btn {
  padding: var(--space-2) var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  background: none;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.browser-confirm-btn--primary {
  color: var(--accent-color);
  font-weight: var(--font-weight-medium);
}
</style>
