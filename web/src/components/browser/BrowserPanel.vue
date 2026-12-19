<template>
  <div class="browser-panel">
    <!-- 顶部工具条 = 面板的页头行（`browser-header` 是共享页头规则认的那个类：
         高、底色、左右内边距、宽屏下给右上角的窗口控制按钮留位都从它来）。
         Chrome 移动版：首页 / 地址栏（只显示域名）/「+」/ 标签数 / 更多。 -->
    <div class="browser-toolbar browser-header">
      <button
        class="browser-tool-btn"
        type="button"
        :title="t('browser.home')"
        :aria-label="t('browser.home')"
        data-action="home"
        @click="goHome"
      >
        <Home :size="16" />
      </button>
      <!-- 地址栏：Chrome 那样只显示域名；点一下展开搜索页（新标签页上整条收起） -->
      <button
        v-if="!showEmptyState"
        class="browser-address"
        type="button"
        :title="t('browser.openAddress')"
        :aria-label="t('browser.openAddress')"
        data-action="open-search"
        @click="openAddressOverlay"
      >
        <span class="browser-address-text">{{ addressText }}</span>
      </button>
      <span v-else class="browser-address browser-address--blank" aria-hidden="true"></span>
      <button
        v-if="!showEmptyState"
        class="browser-tool-btn"
        type="button"
        :title="t('browser.newTab')"
        :aria-label="t('browser.newTab')"
        data-action="new-tab"
        @click="newTab()"
      >
        <Plus :size="16" />
      </button>
      <!-- AI 只在真的在操作时才露面；平时不显示。 -->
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
      <!-- 标签数（点开标签切换器） -->
      <button
        class="browser-tab-count"
        type="button"
        :title="t('browser.tabs')"
        :aria-label="t('browser.tabs')"
        data-action="tabs"
        @click="openTabSwitcher"
      >
        {{ tabs.length }}
      </button>
      <!-- 更多（右上角菜单）；加载中换成「停止」（Chrome 移动版就是这样） -->
      <button
        v-if="!loading"
        class="browser-tool-btn"
        type="button"
        :title="t('browser.more')"
        :aria-label="t('browser.more')"
        data-action="menu"
        @click="openMenu"
      >
        <MoreVertical :size="16" />
      </button>
      <button
        v-else
        class="browser-tool-btn"
        type="button"
        :title="t('browser.stop')"
        :aria-label="t('browser.stop')"
        data-action="stop"
        @click="stopLoading"
      >
        <X :size="16" />
      </button>
      <span v-if="loading" class="browser-progress" data-role="browser-progress"></span>
    </div>

    <!-- 页内查找条（Ctrl+F / 菜单里展开） -->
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

    <!-- 提示条：认领失败 / 被接管 / 地址栏输入不合法 -->
    <div v-if="lastError" class="browser-error" role="status">
      {{ lastError }}
    </div>

    <!-- 网页区 + 新标签页 + 加载失败 -->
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

      <!-- 新标签页（当前标签还空白）：搜索框 + 常用站点 + 「继续使用此标签页」 -->
      <div v-if="showEmptyState" class="browser-newtab" data-role="browser-newtab">
        <div class="browser-newtab-logo" aria-hidden="true">C</div>
        <input
          v-model="newTabQuery"
          class="browser-newtab-search"
          type="text"
          spellcheck="false"
          :placeholder="t('browser.searchHint')"
          data-role="browser-newtab-search"
          @keydown.enter="openFromNewTab"
        />
        <div v-if="topSites.length > 0" class="browser-newtab-sites" data-role="browser-newtab-sites">
          <button
            v-for="site in topSites"
            :key="site.url"
            class="browser-newtab-site"
            type="button"
            :title="site.title"
            data-action="newtab-site"
            @click="navigateTo(site.url)"
          >
            <span class="browser-newtab-fav">{{ letterOf(site.title) }}</span>
            <span class="browser-newtab-site-name">{{ site.title }}</span>
          </button>
        </div>
        <template v-if="continueEntry">
          <div class="browser-newtab-continue-head">
            <span class="browser-newtab-continue-title">{{ t('browser.newTabContinue') }}</span>
            <button class="browser-newtab-more" type="button" data-action="newtab-more" @click="openSheet('history')">
              {{ t('browser.seeMore') }}
            </button>
          </div>
          <button
            class="browser-newtab-continue"
            type="button"
            data-action="newtab-continue"
            @click="navigateTo(continueEntry.url)"
          >
            <span class="browser-newtab-continue-fav">{{ letterOf(continueEntry.title || continueEntry.url) }}</span>
            <span class="browser-newtab-row-main">
              <span class="browser-newtab-row-title">{{ continueEntry.title || continueEntry.url }}</span>
              <span class="browser-newtab-row-url">{{ shortHost(continueEntry.url) }}</span>
            </span>
          </button>
        </template>
      </div>

      <!-- 加载失败：页面上给一句话，而不是让用户对着空白页猜。 -->
      <div v-if="activeTabError" class="browser-load-error" role="alert" data-role="browser-load-error">
        <Globe :size="28" class="browser-load-error-icon" />
        <span class="browser-load-error-title">{{ activeTabError }}</span>
        <span class="browser-load-error-url">{{ activeTab()?.url }}</span>
        <button class="browser-retry" type="button" data-action="retry" @click="retryActive">
          {{ t('browser.retry') }}
        </button>
      </div>
    </div>

    <!-- ── 浮层：地址栏搜索页（点顶部地址栏展开，整页盖住） ── -->
    <div v-if="overlayOpen" class="browser-search-page" data-role="browser-search-page">
      <div class="browser-search-head">
        <button
          class="browser-tool-btn"
          type="button"
          :title="t('browser.back')"
          :aria-label="t('browser.back')"
          data-action="search-close"
          @click="hideAddressOverlay"
        >
          <ArrowLeft :size="16" />
        </button>
        <input
          ref="overlayInputRef"
          v-model="overlayInput"
          class="browser-address-input"
          type="text"
          spellcheck="false"
          :placeholder="t('browser.searchHint')"
          data-role="browser-address"
          @keydown.enter="submitOverlay"
          @keydown.escape="hideAddressOverlay"
        />
      </div>

      <!-- 输入为空：当前页卡片 + 常用站点 -->
      <template v-if="!overlayTyping">
        <div v-if="overlayPageUrl" class="browser-search-card" data-role="browser-page-card">
          <span class="browser-search-card-fav">{{ letterOf(overlayPageTitle || overlayPageUrl) }}</span>
          <span class="browser-newtab-row-main">
            <span class="browser-newtab-row-title">{{ overlayPageTitle }}</span>
            <span class="browser-newtab-row-url">{{ shortHost(overlayPageUrl) }}</span>
          </span>
          <button
            class="browser-tool-btn"
            type="button"
            :title="t('browser.copyLink')"
            :aria-label="t('browser.copyLink')"
            data-action="page-copy"
            @click="copyPageLink"
          >
            <Link2 :size="15" />
          </button>
          <button
            class="browser-tool-btn"
            type="button"
            :title="t('browser.edit')"
            :aria-label="t('browser.edit')"
            data-action="page-edit"
            @click="editPageUrl"
          >
            <Pencil :size="15" />
          </button>
        </div>
        <div v-if="topSites.length > 0" class="browser-search-sites" data-role="browser-search-sites">
          <button
            v-for="site in topSites.slice(0, 4)"
            :key="site.url"
            class="browser-newtab-site"
            type="button"
            :title="site.title"
            data-action="search-site"
            @click="navigateAndClose(site.url)"
          >
            <span class="browser-newtab-fav">{{ letterOf(site.title) }}</span>
            <span class="browser-newtab-site-name">{{ site.title }}</span>
          </button>
        </div>
      </template>

      <!-- 输入非空：历史命中 + 一条「搜索」 -->
      <div v-else class="browser-suggest" data-role="browser-suggest">
        <button
          v-for="(s, i) in suggestions"
          :key="`${s.url}-${i}`"
          class="browser-suggest-row"
          type="button"
          data-action="suggest"
          @click="pickSuggestion(s)"
        >
          <span class="browser-suggest-title">{{ s.search ? t('browser.suggestSearch', { text: s.title }) : s.title }}</span>
          <span class="browser-suggest-kind">
            {{ s.search ? t('browser.suggestKindSearch') : t('browser.suggestKindHistory') }}
          </span>
        </button>
      </div>
    </div>

    <!-- ── 浮层：标签切换器（带缩略图的卡片网格 + 搜索标签页） ── -->
    <div v-if="tabSwitcherOpen" class="browser-switcher" data-role="browser-tab-switcher">
      <div class="browser-switcher-head">
        <span class="browser-switcher-title">{{ t('browser.tabs') }}</span>
        <button class="browser-switcher-act" type="button" data-action="close-all-tabs" @click="closeAllTabs">
          {{ t('browser.closeAllTabs') }}
        </button>
        <button class="browser-switcher-act" type="button" data-action="tabs-close" @click="closeTabSwitcher">
          {{ t('browser.done') }}
        </button>
      </div>
      <input
        v-model="tabFilter"
        class="browser-switcher-search"
        type="text"
        spellcheck="false"
        :placeholder="t('browser.tabSearchPlaceholder')"
        data-role="browser-tab-search"
      />
      <div v-if="tabFilter.trim() && filteredTabs.length === 0" class="browser-switcher-empty" data-role="browser-tab-search-empty">
        {{ t('browser.tabSearchEmpty') }}
      </div>
      <div v-else class="browser-switcher-grid">
        <div
          v-for="tab in filteredTabs"
          :key="tab.id"
          class="browser-switcher-card"
          :class="{ 'browser-switcher-card--active': tab.id === activeTabId }"
          :data-tab-id="tab.id"
          data-action="switcher-card"
          @click="selectTab(tab.id)"
        >
          <div class="browser-switcher-thumb">
            <img v-if="tab.thumb" :src="tab.thumb" alt="" aria-hidden="true" />
            <img
              v-else-if="tab.favicon"
              class="browser-tab-icon"
              :src="tab.favicon"
              alt=""
              aria-hidden="true"
              @error="onFaviconError(tab.id)"
            />
            <span v-else class="browser-switcher-thumb-letter">{{ letterOf(tab.title || tab.url) }}</span>
          </div>
          <div class="browser-switcher-card-head">
            <span class="browser-switcher-card-title">{{ tab.title || tab.url || t('browser.blankTabTitle') }}</span>
            <button
              class="browser-switcher-card-close"
              type="button"
              :title="t('browser.closeTab')"
              data-action="close-tab"
              @click.stop="closeTab(tab.id)"
            >×</button>
          </div>
        </div>
        <!-- 网格最后那张：打开新标签页 -->
        <button
          v-if="!tabFilter.trim()"
          class="browser-switcher-card browser-switcher-card--new"
          type="button"
          data-action="new-tab"
          @click="newTabAndCloseSwitcher"
        >
          <span class="browser-switcher-new-plus" aria-hidden="true">＋</span>
          <span class="browser-switcher-new-label">{{ t('browser.newTabAction') }}</span>
        </button>
      </div>
    </div>

    <!-- ── 浮层：菜单（右上角弹出：顶部一排圆形快捷按钮 + 分组菜单） ── -->
    <div v-if="menuOpen || sheetKind" class="browser-scrim" data-action="scrim" @click="closeSheets"></div>
    <div v-if="menuOpen" class="browser-menu" data-role="browser-menu">
      <div class="browser-menu-quick" role="group" :aria-label="t('browser.quickActions')">
        <button
          class="browser-quick-btn"
          type="button"
          :disabled="!canGoBack"
          :title="t('browser.back')"
          :aria-label="t('browser.back')"
          data-action="quick-back"
          @click="quickGoBack"
        >
          <ArrowLeft :size="16" />
        </button>
        <button
          class="browser-quick-btn"
          type="button"
          :disabled="!canGoForward"
          :title="t('browser.forward')"
          :aria-label="t('browser.forward')"
          data-action="quick-forward"
          @click="quickGoForward"
        >
          <ArrowRight :size="16" />
        </button>
        <button
          class="browser-quick-btn"
          :class="{ 'browser-quick-btn--on': starred }"
          type="button"
          :title="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
          :aria-label="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
          data-action="quick-star"
          @click="toggleStar"
        >
          <Star :size="16" :fill="starred ? 'currentColor' : 'none'" />
        </button>
        <button
          class="browser-quick-btn"
          type="button"
          :title="t('browser.reload')"
          :aria-label="t('browser.reload')"
          data-action="quick-reload"
          @click="quickReload"
        >
          <RotateCw :size="16" />
        </button>
      </div>
      <div class="browser-menu-sep"></div>
      <button class="browser-menu-item" type="button" data-action="menu-new-tab" @click="newTabFromMenu">
        <Plus :size="16" /><span>{{ t('browser.newTab') }}</span>
      </button>
      <button class="browser-menu-item" type="button" data-action="menu-history" @click="openSheet('history')">
        <History :size="16" /><span>{{ t('browser.history') }}</span>
      </button>
      <button class="browser-menu-item" type="button" data-action="menu-bookmarks" @click="openSheet('bookmarks')">
        <Star :size="16" /><span>{{ t('browser.bookmarks') }}</span>
      </button>
      <button class="browser-menu-item" type="button" data-action="menu-closed" @click="openSheet('closed')">
        <History :size="16" /><span>{{ t('browser.recentClosed') }}</span>
      </button>
      <button class="browser-menu-item" type="button" data-action="menu-find" @click="openFindFromMenu">
        <Search :size="16" /><span>{{ t('browser.findPlaceholder') }}</span>
      </button>
      <button class="browser-menu-item" type="button" data-action="menu-clear-data" @click="askClearData">
        <Trash2 :size="16" /><span>{{ t('browser.clearData') }}</span>
      </button>
    </div>

    <!-- ── 浮层：列表抽屉（历史记录 / 书签 / 最近打开的标签页 共用） ── -->
    <div v-if="sheetKind" class="browser-sheet" data-role="browser-sheet" :data-sheet-kind="sheetKind">
      <div class="browser-sheet-handle" aria-hidden="true"></div>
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
          <span class="browser-history-fav">{{ letterOf(row.title || row.url) }}</span>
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
  Home,
  Link2,
  MoreVertical,
  Pencil,
  Plus,
  RotateCw,
  Search,
  Star,
  Trash2,
  X,
} from 'lucide-vue-next'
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
  shortHost,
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
 * 浏览器页签：Chrome 移动版布局（界面以用户给的安卓 Chrome 截图为准）。
 *
 * 两个平台各有一套「网页」，界面是同一份：
 *  - 桌面端：Electron 的 `<webview>` 元素；
 *  - 安卓端：原生盖在这块区域上的一块视图，位置由本组件量好再报过去。
 *
 * 结构：
 *  顶部工具条（首页 / 地址栏 / 「+」/ 标签数 / 更多）→ 查找条（按需）→ 网页区。
 *  浮层：地址栏搜索页、标签切换器（缩略图 + 搜索标签页）、右上角菜单、
 *  列表抽屉（历史记录 / 书签 / 最近打开的标签页）。
 */
const props = defineProps<{ active?: boolean }>()
const { t } = useI18n()
const { busy, lastError, claimed } = useBrowserPanel()
const { onEvent } = useGlobalEvents()
const toast = useToast()
const {
  history,
  topSites: topSitesOfHistory,
  bookmarks,
  closedTabs,
  recent,
} = useBrowserChrome()

const canGoBack = ref(false)
const canGoForward = ref(false)

/** 当前标签是不是正在加载（决定「更多」显示成「停止」，以及顶部那条进度线）。 */
const loading = computed(() => activeTab()?.loading === true)

/** 页内查找（Ctrl+F）：条子开在工具条下方，不抢网页的键盘焦点。 */
const findOpen = ref(false)
const findQuery = ref('')
const findCount = ref('')

/** 新标签页上的搜索框。 */
const newTabQuery = ref('')

/** 地址栏搜索页（点顶部地址栏展开）。 */
const overlayOpen = ref(false)
const overlayInput = ref('')
const overlayInputRef = ref<HTMLInputElement | null>(null)
const overlayTyping = computed(() => overlayInput.value.trim().length > 0)

/** 浮层开关。 */
const tabSwitcherOpen = ref(false)
const menuOpen = ref(false)
const clearDataOpen = ref(false)
/** 列表抽屉现在显示哪一种（'' = 没开）。 */
const sheetKind = ref<'' | 'history' | 'bookmarks' | 'closed'>('')
/** 标签切换器里的搜索词。 */
const tabFilter = ref('')

const TAG = 'BrowserPanel'

const nativeBrowser = isAndroidBrowserHost()
const androidViews = new Map<string, AndroidBrowserTabView>()
const viewHostRef = ref<HTMLElement | null>(null)

/**
 * 多标签：每个标签一个网页，共用同一份存储（安卓没有独立分区 API）。
 */
interface BrowserTab {
  id: string
  src: string
  url: string
  title: string
  error: string
  loading: boolean
  favicon: string
  /** 标签切换器里的缩略图（data URL；空 = 还没抓到，用图标/字母占位）。 */
  thumb: string
}

const MAX_TABS = 8
const tabs = ref<BrowserTab[]>([])
const activeTabId = ref('')
const webviews = new Map<string, WebviewElement>()

let tabSeq = 0
function nextTabId(): string {
  tabSeq += 1
  return `tab-${tabSeq}`
}

function activeTab(): BrowserTab | undefined {
  return tabs.value.find((t) => t.id === activeTabId.value)
}

/** 当前标签的网页（桌面是 `<webview>`，安卓是原生视图的包装）。 */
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

/** 当前标签还是空白：这时盖一块新标签页。 */
const showEmptyState = computed(() => {
  const tab = activeTab()
  return !!tab && !tabHasPage(tab)
})

/** 当前标签的加载失败文案（空串 = 没失败）。 */
const activeTabError = computed(() => activeTab()?.error ?? '')

/** 顶部地址栏显示的字：只显示域名（Chrome 那样，不显示 https:// 和长路径）。 */
const addressText = computed(() => {
  const tab = activeTab()
  return tab && tab.url ? shortHost(tab.url) : ''
})

/** 新标签页上的常用站点（按访问次数排）。 */
const topSites = computed(() => topSitesOfHistory())

/** 新标签页上「继续使用此标签页」那一张：最近访问的一页。 */
const continueEntry = computed(() => recent()[0] ?? null)

/** 搜索页上的当前页卡片（没有打开网页就不显示）。 */
const overlayPageTitle = computed(() => {
  const tab = activeTab()
  if (!tab || !tab.url) return ''
  return tab.title || tab.url
})
const overlayPageUrl = computed(() => {
  const tab = activeTab()
  return tab && tab.url ? tab.url : ''
})

/** 搜索页里的联想：历史命中 + 一条「搜索」（输入为空时不给）。 */
const suggestions = computed<AddressSuggestion[]>(() =>
  overlayTyping.value
    ? suggestFor(history.value, overlayInput.value, (q) => SEARCH_BASE_URL + encodeURIComponent(q))
    : [],
)

/** 标签切换器里筛出来的标签（按标题或网址包含）。 */
const filteredTabs = computed(() => {
  const q = tabFilter.value.trim().toLowerCase()
  if (!q) return tabs.value
  return tabs.value.filter((tab) =>
    (tab.title || '').toLowerCase().includes(q) || (tab.url || '').toLowerCase().includes(q),
  )
})

/** 菜单上那颗星：当前页收藏了就是实心。 */
const starred = computed(() => {
  const tab = activeTab()
  return !!tab && bookmarks.value.some((b) => b.url === tab.url)
})

/** 列表抽屉里那几行（三种模式同一套行）。 */
interface SheetRow {
  url: string
  title: string
  time: string
}

const sheetRows = computed<SheetRow[]>(() => {
  if (sheetKind.value === 'history') {
    return history.value.map((e) => ({
      url: e.url,
      title: e.title,
      time: formatHistoryTime(e.visitedAt),
    }))
  }
  if (sheetKind.value === 'bookmarks') {
    return bookmarks.value.map((b) => ({ url: b.url, title: b.title, time: '' }))
  }
  if (sheetKind.value === 'closed') {
    return closedTabs.value.map((c) => ({ url: c.url, title: c.title, time: '' }))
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
  const tab: BrowserTab = {
    id: nextTabId(), src: url || 'about:blank', url, title: '',
    error: '', loading: false, favicon: '', thumb: '',
  }
  tabs.value.push(tab)
  if (nativeBrowser) ensureAndroidView(tab.id)
  selectTab(tab.id)
}

/**
 * 抓一张标签当前画面的缩略图（标签切换器里那张预览）。
 *
 * 只有桌面端的 `<webview>` 有 `capturePage()`；安卓的原生视图抓不了、没有
 * 也不影响——卡片上用图标 / 字母占位。抓不到不是错误（只是没预览图）。
 */
async function captureThumb(tabId: string): Promise<void> {
  if (nativeBrowser) return
  const view = webviews.get(tabId)
  if (!view || typeof view.capturePage !== 'function') return
  try {
    const img = await view.capturePage()
    const dataUrl = img?.toDataURL?.({ quality: 40 })
    const tab = tabs.value.find((x) => x.id === tabId)
    if (dataUrl && tab) tab.thumb = dataUrl
  } catch (err) {
    appLog.d(TAG, 'captureThumb failed', err)
  }
}

/**
 * 安卓上给一个标签建原生视图（幂等）。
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
    if (state.favicon !== undefined) current.favicon = state.favicon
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
  const closing = tabs.value[idx]
  // 记住它：菜单里「最近打开的标签页」还能把它重新打开。
  pushRecentlyClosed(closing.url, closing.title)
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

/** 关掉全部标签（标签切换器上的「关闭全部」）：留一个空白标签。 */
function closeAllTabs(): void {
  for (const tab of tabs.value) pushRecentlyClosed(tab.url, tab.title)
  const ids = tabs.value.map((t) => t.id)
  for (const id of ids) detachTabWebview(id)
  for (const av of androidViews.values()) av.close()
  androidViews.clear()
  tabs.value = []
  activeTabId.value = ''
  tabSwitcherOpen.value = false
  newTab()
}

/** 切到一个标签：地址栏与工具条状态跟着它走，AI 的命令也作用在它上面。 */
function selectTab(tabId: string): void {
  const leaving = activeTabId.value
  if (leaving && leaving !== tabId) void captureThumb(leaving)
  activeTabId.value = tabId
  tabSwitcherOpen.value = false
  if (nativeBrowser) {
    const av = ensureAndroidView(tabId)
    registerWebview(av as unknown as WebviewElement)
    const st = av.readState()
    canGoBack.value = st?.canGoBack === true
    canGoForward.value = st?.canGoForward === true
    const tab = tabs.value.find((x) => x.id === tabId)
    if (tab && tabHasPage(tab)) reportViewRect()
    else hideAndroidBrowser()
    return
  }
  const view = webviews.get(tabId) ?? null
  registerWebview(view)
  canGoBack.value = !!view?.canGoBack?.()
  canGoForward.value = !!view?.canGoForward?.()
}

/** 给一个标签的 <webview> 绑导航事件（地址 / 前进后退 / 标题 / 失败）。 */
function bindTabWebview(tabId: string, el: WebviewElement): void {
  const tab = tabs.value.find((t) => t.id === tabId)
  if (!tab) return
  const update = (url?: string) => {
    const current = tabs.value.find((t) => t.id === tabId)
    if (!current) return
    const resolved = url || el.getURL?.() || ''
    if (resolved && resolved !== 'about:blank') {
      current.url = resolved
      // 记进历史（同一网址只留最近一次）。
      recordVisit(resolved, current.title || el.getTitle?.() || '')
    }
    current.title = el.getTitle?.() || current.title
    if (tabId === activeTabId.value) {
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
    if (icon) current.favicon = icon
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

/** 首页：把当前标签退回「新标签页」（Chrome 那个房子按钮就是起始页）。 */
function goHome(): void {
  hideAddressOverlay()
  closeSheets()
  const tab = activeTab()
  if (!tab) {
    newTab()
    return
  }
  tab.src = 'about:blank'
  tab.url = ''
  tab.title = ''
  tab.error = ''
  tab.loading = false
  tab.favicon = ''
  tab.thumb = ''
  if (nativeBrowser) reportViewRect()
}

/** 本机地址 → 该真正打开的那个地址（失败时原样返回）。 */
async function resolveLoopbackUrl(url: string): Promise<string> {
  try {
    const { usePortForward } = await import('@/composables/usePortForward')
    return await usePortForward().ensureBrowserLoopbackUrl(url)
  } catch (err) {
    appLog.w(TAG, 'resolveLoopbackUrl failed', err)
    return url
  }
}

/** 打开一个已经归一化好的网址（本机地址走端口映射改写）。 */
function navigateAndClose(url: string): void {
  hideAddressOverlay()
  if (!parseLoopbackTarget(url)) {
    navigateTo(url)
    return
  }
  void resolveLoopbackUrl(url).then(navigateTo)
}

/** 真的把当前标签导航到 `url`。 */
function navigateTo(url: string): void {
  hideAddressOverlay()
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

/** 加载失败页上的「重试」。 */
function retryActive(): void {
  const tab = activeTab()
  if (!tab?.url) return
  tab.error = ''
  navigateTo(tab.url)
}

/** 新标签页的搜索框回车：当网址或搜索词打开。 */
function openFromNewTab(): void {
  const input = newTabQuery.value.trim()
  if (!input) return
  newTabQuery.value = ''
  const url = normalizeAddressInput(input)
  if (!url) return
  navigateAndClose(url)
}

// ── 地址栏搜索页 ──────────────────────────────────────────────────────────

/**
 * 点顶部地址栏：展开搜索页。
 *
 * 输入框**不预填**当前网址（Chrome 那样：框里是占位提示，下面那张卡片才是
 * 当前页——网址太长填进去会整条被选住，用户想输新东西还得先删一遍）。
 * 真想改当前网址，点卡片上的「编辑」。
 */
function openAddressOverlay(): void {
  closeSheets()
  overlayOpen.value = true
  overlayInput.value = ''
  void nextTick(() => overlayInputRef.value?.focus())
}

function hideAddressOverlay(): void {
  overlayOpen.value = false
  overlayInput.value = ''
}

/** 搜索页里回车：归一化后导航，并收起搜索页。 */
function submitOverlay(): void {
  const input = overlayInput.value.trim()
  if (!input) return
  navigateAndClose(normalizeAddressInput(input))
}

/** 点了一条联想：搜索那条按搜索词走，历史那条直接打开。 */
function pickSuggestion(s: AddressSuggestion): void {
  navigateAndClose(s.search ? s.url : s.url)
}

/** 搜索页上的当前页卡片：复制链接。 */
function copyPageLink(): void {
  const url = overlayPageUrl.value
  if (!url) return
  try {
    void navigator.clipboard?.writeText(url)
    toast.show(t('browser.bookmarkAdded'), { icon: 'copy', type: 'success', duration: 1200 })
  } catch (err) {
    appLog.d(TAG, 'copy link failed', err)
  }
}

/** 搜索页上的当前页卡片：把网址放进输入框（编辑后回车重新打开）。 */
function editPageUrl(): void {
  overlayInput.value = overlayPageUrl.value
  const el = overlayInputRef.value
  el?.focus()
  el?.select()
}

// ── 浮层 ──────────────────────────────────────────────────────────────────

function openTabSwitcher(): void {
  hideAddressOverlay()
  closeSheets()
  void captureThumb(activeTabId.value)
  tabFilter.value = ''
  tabSwitcherOpen.value = true
}

function closeTabSwitcher(): void {
  tabSwitcherOpen.value = false
  tabFilter.value = ''
}

function openMenu(): void {
  tabSwitcherOpen.value = false
  sheetKind.value = ''
  menuOpen.value = true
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

/** 菜单里的「后退 / 前进 / 刷新」（菜单隐藏后执行）。 */
function quickGoBack(): void {
  closeSheets()
  goBack()
}
function quickGoForward(): void {
  closeSheets()
  goForward()
}
function quickReload(): void {
  closeSheets()
  reload()
}

/** 菜单顶部那颗星：当前页收藏 / 取消收藏。 */
function toggleStar(): void {
  const tab = activeTab()
  if (!tab || !tab.url) {
    toast.show(t('browser.bookmarksEmpty'), { icon: 'info', type: 'info', duration: 1500 })
    return
  }
  const added = toggleBookmark(tab.url, tab.title)
  toast.show(added ? t('browser.bookmarkAdded') : t('browser.bookmarkRemoved'), {
    icon: 'star', type: 'success', duration: 1500,
  })
  closeSheets()
}

/** 列表抽屉里点一行：历史/书签在当前标签打开；最近关闭的重新开一个标签。 */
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
  navigateAndClose(row.url)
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

function newTabAndCloseSwitcher(): void {
  tabSwitcherOpen.value = false
  newTab()
}

function newTabFromMenu(): void {
  closeSheets()
  newTab()
}

function openFindFromMenu(): void {
  closeSheets()
  openFind()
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

/**
 * 页内查找：Ctrl+F 打开条子，回车/Shift+回车在匹配之间跳。
 */
function openFind(): void {
  findOpen.value = true
  findCount.value = ''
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

/** 键盘：Ctrl+F 查找、Ctrl+T 新标签、Ctrl+W 关标签、Ctrl+Tab 切标签、Alt+←/→ 后退前进。 */
function onPanelKeydown(e: KeyboardEvent): void {
  if (!props.active) return
  // Alt+← / Alt+→：工具条上已经没有后退/前进按钮了（Chrome 移动版靠返回键），
  // 桌面上得有一条键盘的路。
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
  // Shift 一起按时不接管：Ctrl+Shift+T / Ctrl+Shift+W 是别的东西（恢复关闭的
  // 标签 / 关窗口），把它们当成「新标签 / 关标签」是误触。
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
    if (overlayOpen.value) {
      e.preventDefault()
      hideAddressOverlay()
      return
    }
    if (findOpen.value) {
      e.preventDefault()
      closeFind()
      return
    }
    if (tabSwitcherOpen.value) {
      e.preventDefault()
      closeTabSwitcher()
      return
    }
    if (menuOpen.value || sheetKind.value) {
      e.preventDefault()
      closeSheets()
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

/** 停止加载：点一下就不等了。 */
function stopLoading(): void {
  const view = activeWebview() as (WebviewElement & { stop?: () => void }) | null
  if (typeof view?.stop === 'function') {
    view.stop()
  } else {
    appLog.d(TAG, 'stopLoading: view has no stop()')
  }
  const tab = activeTab()
  if (tab) tab.loading = false
}

let uninstallListeners: (() => void) | null = null

let uninstallAndroidResultHook: (() => void) | null = null
let unregisterOpenTabClaim: (() => void) | null = null

/**
 * 重连后重新认领（只在本地 `claimed` 仍为 true 时）。
 */
function onReconnectClaim(): void {
  if (!claimed.value) return
  void claimBrowser()
}

/** 页面正在离开时（刷新 / 关页 / 跳走）放弃认领。 */
function onPageHide(): void {
  releaseBrowser()
  saveTabs()
}

/** 把当前标签清单存下来（会话恢复）。 */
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
        thumb: '',
      }
      tabs.value.push(tab)
      if (nativeBrowser) ensureAndroidView(tab.id)
    }
    const activeSaved = saved.find((s) => s.active)
    selectTab(
      tabs.value[saved.findIndex((s) => s.url === (activeSaved?.url ?? saved[0].url))]?.id
        ?? tabs.value[0].id,
    )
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
  unregisterOpenTabClaim = onEvent((event) => {
    if (event === 'browser_open_tab') void claimBrowser()
  })
  window.addEventListener('clawbench-reconnect', onReconnectClaim)
  window.addEventListener('pagehide', onPageHide)
  openParkedUrl()
  if (nativeBrowser && typeof ResizeObserver !== 'undefined' && viewHostRef.value) {
    viewHostObserver = new ResizeObserver(() => reportViewRect())
    viewHostObserver.observe(viewHostRef.value)
  }
})

/**
 * 取走端口映射停放的网址（「沙箱打开」）或网页里「新窗口打开」的链接。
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
    if (tab && tab.id === before) return
  }
  if (tab) {
    tab.src = url
    tab.url = url
    tab.title = ''
    tab.error = ''
    tab.loading = true
    tab.favicon = ''
  }
  const view = activeWebview() as (WebviewElement & { loadURL?: (u: string) => Promise<void> }) | null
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
  releaseBrowser()
})

watch(
  () => props.active,
  (isActive) => {
    if (isActive) registerWebview(activeWebview())
    if (nativeBrowser) {
      if (isActive) reportViewRect()
      else hideAndroidBrowser()
    }
  },
)

// 标签变化就存一次（会话恢复：关掉客户端下次还能接着看）。
watch(tabs, () => saveTabs(), { deep: true })

// 端口映射的「沙箱打开」与网页里的「新窗口打开」：面板可能早就挂载着。
const { pending: pendingBrowserUrl } = browserOpenSignal()
watch(pendingBrowserUrl, (req) => {
  if (req) openParkedUrl()
})
</script>

<style scoped>
.browser-panel {
  position: relative;
  display: flex;
  flex-direction: column;
  height: 100%;
  min-height: 0;
  background: var(--panel-page-bg);
}

/* ── 顶部工具条（也是面板页头：高度 / 底色 / 内边距 / 窗口控制按钮留位
      都由 css/components.css 的 .browser-header 共享规则给） ───────────── */
.browser-toolbar {
  position: relative;
  display: flex;
  align-items: center;
  gap: 2px;
  min-width: 0;
}

.browser-tool-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(30 * var(--dp));
  height: calc(30 * var(--dp));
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

/* 地址栏：平时只显示域名（Chrome 那样），点一下展开搜索页。 */
.browser-address {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  align-items: center;
  height: calc(30 * var(--dp));
  padding: 0 var(--space-5);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid transparent;
  border-radius: var(--radius-full);
  cursor: pointer;
  text-align: left;
}

@media (hover: hover) {
  .browser-address:hover {
    border-color: var(--border-color);
  }
}

.browser-address-text {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.browser-address--blank {
  cursor: default;
  background: transparent;
  border-color: transparent;
}

/* 顶部那条加载进度线（页头行底部一条细线）。 */
.browser-progress {
  position: absolute;
  left: 0;
  bottom: 0;
  width: 40%;
  height: calc(2 * var(--dp));
  background: var(--accent-color);
  animation: browser-progress-slide 1.2s ease-in-out infinite;
}

@keyframes browser-progress-slide {
  0% { transform: translateX(-40%); }
  50% { transform: translateX(40%); }
  100% { transform: translateX(-40%); }
}

/* AI 在操作时的状态标 */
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

/* 标签数（Chrome 移动版那个方框数字） */
.browser-tab-count {
  flex: 0 0 auto;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  margin: 0 var(--space-1);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-bold);
  color: var(--text-secondary);
  background: transparent;
  border: 2px solid var(--text-secondary);
  border-radius: calc(8 * var(--dp));
  cursor: pointer;
}

/* ── 页内查找条 ──────────────────────────────────────────────────────── */
.browser-find {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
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

.browser-view--hidden {
  visibility: hidden;
}

/* ── 新标签页：搜索框 + 常用站点 + 「继续使用此标签页」 ──────────────── */
.browser-newtab {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  padding: calc(56 * var(--dp)) var(--space-6) var(--space-4);
  overflow-y: auto;
  background: var(--panel-page-bg);
}

.browser-newtab-logo {
  flex: 0 0 auto;
  width: calc(56 * var(--dp));
  height: calc(56 * var(--dp));
  margin: 0 auto var(--space-5);
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-bold);
  color: var(--accent-color);
  background: var(--bg-tertiary);
  border-radius: calc(14 * var(--dp));
}

.browser-newtab-search {
  flex: 0 0 auto;
  width: 100%;
  height: calc(42 * var(--dp));
  padding: 0 var(--space-5);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  outline: none;
}

.browser-newtab-search:focus {
  border-color: var(--accent-color);
}

.browser-newtab-sites {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: var(--space-3) var(--space-2);
  margin-top: var(--space-6);
}

.browser-newtab-site {
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
  padding: 0;
  background: none;
  border: none;
  cursor: pointer;
}

.browser-newtab-fav {
  width: calc(48 * var(--dp));
  height: calc(48 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-bold);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  border-radius: var(--radius-full);
}

.browser-newtab-site-name {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.browser-newtab-continue-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-6);
}

.browser-newtab-continue-title {
  flex: 1 1 auto;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-bold);
  color: var(--text-primary);
}

.browser-newtab-more {
  padding: var(--space-1) var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--accent-color);
  background: none;
  border: none;
  cursor: pointer;
}

.browser-newtab-continue {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-3);
  padding: var(--space-3);
  background: var(--bg-secondary);
  border: none;
  border-radius: var(--radius-md);
  cursor: pointer;
  text-align: left;
}

.browser-newtab-continue-fav {
  flex: 0 0 auto;
  width: calc(44 * var(--dp));
  height: calc(44 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border-radius: calc(10 * var(--dp));
}

.browser-newtab-row-main {
  flex: 1 1 auto;
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: flex-start;
}

.browser-newtab-row-title {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.browser-newtab-row-url {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* 加载失败：盖在网页区上 */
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

.browser-retry {
  height: calc(30 * var(--dp));
  padding: 0 var(--space-5);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
  cursor: pointer;
}

/* ── 地址栏搜索页（点顶部地址栏展开，整页盖住） ─────────────────────── */
.browser-search-page {
  position: absolute;
  inset: 0;
  z-index: 18;
  display: flex;
  flex-direction: column;
  background: var(--panel-page-bg);
}

.browser-search-head {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-3);
}

.browser-address-input {
  flex: 1 1 auto;
  min-width: 0;
  height: calc(38 * var(--dp));
  padding: 0 var(--space-5);
  font-size: var(--font-size-md);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid transparent;
  border-radius: var(--radius-full);
  outline: none;
}

.browser-address-input:focus {
  background: var(--bg-primary);
  border-color: var(--accent-color);
}

.browser-search-card {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin: var(--space-2) var(--space-4) 0;
  padding: var(--space-3);
  background: var(--bg-secondary);
  border-radius: var(--radius-md);
}

.browser-search-card-fav {
  flex: 0 0 auto;
  width: calc(36 * var(--dp));
  height: calc(36 * var(--dp));
  display: flex;
  align-items: center;
  justify-content: center;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-bold);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  border-radius: calc(8 * var(--dp));
}

.browser-search-sites {
  display: grid;
  grid-template-columns: repeat(4, 1fr);
  gap: var(--space-3) var(--space-2);
  padding: var(--space-5) var(--space-4) 0;
}

/* ── 地址栏联想 ──────────────────────────────────────────────────────── */
.browser-suggest {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: flex;
  flex-direction: column;
  padding: var(--space-2);
}

.browser-suggest-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-3);
  background: none;
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
  text-align: left;
}

@media (hover: hover) {
  .browser-suggest-row:hover {
    background: var(--bg-tertiary);
  }
}

.browser-suggest-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.browser-suggest-kind {
  flex: 0 0 auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

/* ── 标签切换器（带缩略图的卡片网格 + 搜索标签页） ───────────────────── */
.browser-switcher {
  position: absolute;
  inset: 0;
  z-index: 20;
  display: flex;
  flex-direction: column;
  background: var(--panel-page-bg);
}

.browser-switcher-head {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-4) var(--space-2);
}

.browser-switcher-title {
  flex: 1 1 auto;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.browser-switcher-act {
  padding: var(--space-1) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  border: none;
  border-radius: var(--radius-sm);
  cursor: pointer;
}

.browser-switcher-search {
  flex-shrink: 0;
  margin: 0 var(--space-4) var(--space-2);
  height: calc(34 * var(--dp));
  padding: 0 var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  background: var(--bg-tertiary);
  border: 1px solid transparent;
  border-radius: var(--radius-full);
  outline: none;
}

.browser-switcher-search:focus {
  background: var(--bg-primary);
  border-color: var(--accent-color);
}

.browser-switcher-empty {
  padding: var(--space-8) var(--space-4);
  text-align: center;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.browser-switcher-grid {
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
  align-content: start;
  padding: 0 var(--space-4) var(--space-4);
}

.browser-switcher-card {
  display: flex;
  flex-direction: column;
  padding: var(--space-2);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  cursor: pointer;
  text-align: left;
}

.browser-switcher-card--active {
  border-color: var(--accent-color);
}

/* 缩略图（16:10 左右的一块）；没抓到就放图标 / 字母。 */
.browser-switcher-thumb {
  display: flex;
  align-items: center;
  justify-content: center;
  width: 100%;
  height: calc(96 * var(--dp));
  margin-bottom: var(--space-2);
  overflow: hidden;
  background: var(--bg-tertiary);
  border-radius: calc(8 * var(--dp));
  color: var(--text-hint);
}

.browser-switcher-thumb img {
  width: 100%;
  height: 100%;
  object-fit: cover;
}

.browser-switcher-thumb-letter {
  font-size: var(--font-size-xl);
  font-weight: var(--font-weight-bold);
  color: var(--text-muted);
}

.browser-switcher-card-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

/* 卡片上的站点图标（固定尺寸、不缩放：favicon 原图有 16 也有 32）。 */
.browser-tab-icon {
  flex: 0 0 auto;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  border-radius: 3px;
  object-fit: contain;
  color: var(--text-muted);
}

.browser-switcher-card-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.browser-switcher-card-close {
  flex: 0 0 auto;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  padding: 0;
  background: none;
  border: none;
  border-radius: var(--radius-xs);
  color: var(--text-muted);
  cursor: pointer;
}

/* 网格最后那张「打开新标签页」 */
.browser-switcher-card--new {
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  min-height: calc(150 * var(--dp));
  border-style: dashed;
  border-color: var(--accent-color);
  background: transparent;
}

.browser-switcher-new-plus {
  font-size: var(--font-size-xl);
  color: var(--accent-color);
}

.browser-switcher-new-label {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
}

/* ── 右上角菜单（圆形快捷按钮 + 分组菜单） ───────────────────────────── */
.browser-scrim {
  position: absolute;
  inset: 0;
  z-index: 24;
  background: rgba(0, 0, 0, 0.4);
}

.browser-menu {
  position: absolute;
  top: calc(46 * var(--dp));
  right: var(--space-2);
  z-index: 25;
  width: calc(240 * var(--dp));
  display: flex;
  flex-direction: column;
  padding: var(--space-2) 0;
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-lg);
  box-shadow: var(--shadow-lg);
}

.browser-menu-quick {
  display: flex;
  justify-content: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-2) var(--space-3);
}

.browser-quick-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  cursor: pointer;
  transition: background var(--duration-fast) ease, color var(--duration-fast) ease;
}

@media (hover: hover) {
  .browser-quick-btn:hover:not(:disabled) {
    color: var(--text-primary);
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
  }
}

.browser-quick-btn:disabled {
  opacity: var(--opacity-disabled);
  cursor: not-allowed;
}

.browser-quick-btn--on {
  color: var(--accent-color);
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

.browser-sheet-handle {
  width: calc(34 * var(--dp));
  height: calc(4 * var(--dp));
  margin: var(--space-3) auto var(--space-1);
  border-radius: var(--radius-full);
  background: var(--bg-tertiary);
}

.browser-sheet-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-1) var(--space-4) var(--space-3);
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
