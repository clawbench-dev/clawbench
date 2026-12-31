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
        </div>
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
          <button
            v-if="address && activeTab()?.url"
            class="browser-address-star"
            :class="{ 'is-on': starred }"
            type="button"
            :title="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
            :aria-label="starred ? t('browser.bookmarkRemove') : t('browser.bookmarkAdd')"
            data-action="toggle-star"
            @mousedown.prevent
            @click="toggleStar"
          ><Star :size="14" :fill="starred ? 'currentColor' : 'none'" /></button>
          <button
            v-if="address"
            class="browser-address-clear"
            type="button"
            :title="t('browser.clearInput')"
            :aria-label="t('browser.clearInput')"
            data-action="address-clear"
            @mousedown.prevent
            @click="clearAddress"
          ><CircleX :size="14" /></button>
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
      <div v-if="loading" class="browser-progress" data-role="browser-progress" aria-hidden="true"></div>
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
        <button
          v-if="tabFilter"
          class="browser-tool-btn"
          type="button"
          :title="t('browser.clearInput')"
          data-action="tab-search-clear"
          @click="clearTabFilter"
        ><CircleX :size="14" /></button>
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
        <button
          v-if="findQuery"
          class="browser-tool-btn"
          type="button"
          :title="t('browser.clearInput')"
          data-action="find-clear"
          @click="clearFindQuery"
        ><CircleX :size="14" /></button>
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
        <button class="browser-menu-item" type="button" data-action="menu-history" @click="openList('history')">
          <History :size="14" /><span>{{ t('browser.history') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-bookmarks" @click="openList('bookmarks')">
          <Star :size="14" /><span>{{ t('browser.bookmarks') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-closed" @click="openList('closed')">
          <History :size="14" /><span>{{ t('browser.recentClosed') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-tabs" @click="openTabSwitcher">
          <Globe :size="14" /><span>{{ t('browser.tabs') }}</span>
        </button>
        <button class="browser-menu-item" type="button" data-action="menu-tab-search" @click="openTabSearchFromMenu">
          <Search :size="14" /><span>{{ t('browser.tabSearchPlaceholder') }}</span>
        </button>
        <button v-if="activeTab()?.url" class="browser-menu-item" type="button" data-action="menu-copy-link" @click="copyCurrentLink">
          <Copy :size="14" /><span>{{ t('browser.copyLink') }}</span>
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

    <!-- 提示条：认领失败 / 地址栏输入不合法 -->
    <div v-if="lastError" class="browser-error" role="status">
      {{ lastError }}
    </div>

    <!-- 本机地址提示横幅：浏览器跑在客户端里，127.0.0.1 默认是这台设备；
         如果服务其实在服务端那台机器上，可以建一条端口映射再打开。
         可关闭；关掉 / 点「不用」= 本次打开期间这个端口不再问。 -->
    <div v-if="loopbackOffer" class="browser-loopback-offer" role="status" data-role="browser-loopback-offer">
      <Globe :size="15" class="browser-loopback-offer-icon" aria-hidden="true" />
      <div class="browser-loopback-offer-text">
        <span class="browser-loopback-offer-title">{{ t('browser.loopbackOfferTitle', { address: loopbackOffer.address }) }}</span>
        <span class="browser-loopback-offer-desc">{{ t('browser.loopbackOfferDesc') }}</span>
      </div>
      <button
        class="browser-loopback-offer-btn primary"
        type="button"
        data-action="loopback-offer-create"
        @click="confirmLoopbackOffer"
      >{{ t('browser.loopbackOfferCreate') }}</button>
      <button
        class="browser-loopback-offer-btn"
        type="button"
        data-action="loopback-offer-dismiss"
        @click="dismissLoopbackOffer"
      >{{ t('browser.loopbackOfferDismiss') }}</button>
      <button
        class="browser-loopback-offer-close"
        type="button"
        :title="t('browser.done')"
        :aria-label="t('browser.done')"
        data-action="loopback-offer-close"
        @click="dismissLoopbackOffer"
      ><X :size="14" /></button>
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

      <!-- 空白标签页：保留桌面端原有顶部标签条和工具条，只在网页区域提供搜索与常用站点。 -->
      <div v-if="showEmptyState" class="browser-newtab" data-role="browser-newtab">
        <div class="browser-newtab-logo"><Globe :size="24" /></div>
        <div class="browser-newtab-searchbox">
          <Search :size="15" aria-hidden="true" />
          <input
            v-model="newTabQuery"
            type="text"
            spellcheck="false"
            :placeholder="t('browser.searchHint')"
            data-role="browser-newtab-search"
            @keydown.enter="openFromNewTab"
          />
          <button
            v-if="newTabQuery"
            class="browser-input-clear"
            type="button"
            :title="t('browser.clearInput')"
            :aria-label="t('browser.clearInput')"
            data-action="newtab-clear"
            @click="clearNewTabQuery"
          ><CircleX :size="14" /></button>
        </div>
        <div v-if="topSites().length" class="browser-newtab-sites" data-role="browser-newtab-sites">
          <button
            v-for="site in topSites().slice(0, 8)"
            :key="site.url"
            class="browser-newtab-site"
            type="button"
            :title="site.title"
            data-action="newtab-site"
            @click="openNewTabUrl(site.url)"
          >
            <span class="browser-newtab-fav">
              <img v-if="site.favicon" :src="site.favicon" alt="" aria-hidden="true" />
              <template v-else>{{ letterOf(site.title || site.url) }}</template>
            </span>
            <span class="browser-newtab-site-name">{{ site.title }}</span>
          </button>
        </div>
        <div v-if="recent()[0]" class="browser-newtab-continue-head">
          <span class="browser-newtab-continue-title">{{ t('browser.newTabContinue') }}</span>
          <button class="browser-newtab-more" type="button" data-action="newtab-history" @click="openList('history')">
            {{ t('browser.seeMore') }}
          </button>
        </div>
        <button
          v-if="recent()[0]"
          class="browser-newtab-continue"
          type="button"
          data-action="newtab-continue"
          @click="openNewTabUrl(recent()[0].url)"
        >
          <span class="browser-newtab-continue-fav">
            <img v-if="recent()[0].favicon" :src="recent()[0].favicon" alt="" aria-hidden="true" />
            <template v-else>{{ letterOf(recent()[0].title || recent()[0].url) }}</template>
          </span>
          <span class="browser-newtab-row-main">
            <span class="browser-newtab-row-title">{{ recent()[0].title || recent()[0].url }}</span>
            <span class="browser-newtab-row-url">{{ recent()[0].url }}</span>
          </span>
        </button>
      </div>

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

    <!-- 标签切换器：功能与安卓一致，沿用桌面原有顶部标签条，不改变工具条布局。 -->
    <div v-if="tabSwitcherOpen" class="browser-switcher" data-role="browser-tab-switcher">
      <div class="browser-switcher-head">
        <span class="browser-switcher-title">{{ t('browser.tabs') }}（{{ tabs.length }}）</span>
        <button class="browser-switcher-act" type="button" data-action="close-all-tabs" @click="closeAllTabs">
          {{ t('browser.closeAllTabs') }}
        </button>
        <button class="browser-switcher-act" type="button" data-action="tabs-close" @click="closeTabSwitcher">
          {{ t('browser.done') }}
        </button>
      </div>
      <div class="browser-find browser-switcher-searchbox">
        <Search :size="14" class="browser-find-icon" aria-hidden="true" />
        <input v-model="tabFilter" class="browser-find-input" :placeholder="t('browser.tabSearchPlaceholder')" data-role="browser-switcher-search" />
        <button v-if="tabFilter" class="browser-tool-btn" type="button" :title="t('browser.clearInput')" data-action="switcher-clear" @click="tabFilter = ''">
          <CircleX :size="14" />
        </button>
      </div>
      <div class="browser-switcher-grid">
        <div
          v-for="tab in filteredTabs"
          :key="tab.id"
          class="browser-switcher-card"
          :class="{ 'browser-switcher-card--active': tab.id === activeTabId }"
          data-action="switcher-card"
          :data-tab-id="tab.id"
          @click="selectTab(tab.id)"
        >
          <div class="browser-switcher-thumb">
            <img v-if="tab.thumb" :src="tab.thumb" alt="" aria-hidden="true" />
            <img v-else-if="tab.favicon" :src="tab.favicon" alt="" aria-hidden="true" />
            <span v-else>{{ letterOf(tab.title || tab.url) }}</span>
          </div>
          <div class="browser-switcher-card-head">
            <span class="browser-switcher-card-title">{{ tab.title || tab.url || t('browser.blankTabTitle') }}</span>
            <button class="browser-switcher-card-close" type="button" :title="t('browser.closeTab')" data-action="switcher-close" @click.stop="closeTab(tab.id)">×</button>
          </div>
        </div>
        <button v-if="!tabFilter.trim()" class="browser-switcher-card browser-switcher-card--new" type="button" data-action="switcher-new-tab" @click="newTabAndCloseSwitcher">
          <span class="browser-switcher-new-plus">＋</span><span>{{ t('browser.newTabAction') }}</span>
        </button>
      </div>
    </div>

    <!-- 更多菜单的遮罩：点别处收起菜单（盖在网页上，不拦键盘） -->
    <div v-if="menuOpen" class="browser-scrim" data-action="scrim" @click="closeMenu"></div>

    <!-- 历史记录 / 书签 / 最近打开的标签页共用一个列表弹窗（标题 + 清空 + 每行一个 ×）。
         桌面端用全站那个居中的模态框——底部滑出的抽屉是移动端那一套，这里不画。 -->
    <ModalDialog :open="listKind !== ''" :title="listTitle" @close="closeList">
      <template #header>
        <component :is="listIcon" :size="16" class="modal-header-icon" />
        <span class="modal-title">{{ listTitle }}</span>
        <button
          v-if="listRows.length > 0"
          class="browser-list-clear"
          type="button"
          data-action="list-clear"
          @click="clearList"
        >
          {{ t('browser.historyClear') }}
        </button>
      </template>
      <!-- .modal-body 自己不带内边距（见 modal-card.css），这里必须补上。 -->
      <div class="browser-list-body">
        <div v-if="listRows.length === 0" class="browser-history-empty" data-role="browser-list-empty">
          {{ listEmpty }}
        </div>
        <div v-else class="browser-history-list" data-role="browser-list" :data-list-kind="listKind">
          <div v-for="row in listRows" :key="row.url" class="browser-history-row">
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
            <button class="browser-history-main" type="button" data-action="list-open" @click="openListRow(row)">
              <span class="browser-history-title">{{ row.title || row.url }}</span>
              <span class="browser-history-url">{{ row.url }}</span>
            </button>
            <button
              class="browser-history-remove"
              type="button"
              :title="t('browser.historyRemove')"
              data-action="list-remove"
              @click="removeListRow(row)"
            >×</button>
          </div>
        </div>
      </div>
    </ModalDialog>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ArrowLeft,
  ArrowRight,
  Bot,
  CircleX,
  Copy,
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
import ModalDialog from '@/components/common/ModalDialog.vue'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { useAppMode } from '@/composables/useAppMode'
import { useDialog } from '@/composables/useDialog'
import { useToast } from '@/composables/useToast'
import { registerBackHandler } from '@/composables/useBackHandler'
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
import { pageIsLoopbackOrigin, parseLoopbackTarget, rewriteUrlToLocalPort } from '@/utils/loopbackUrl'
import {
  decideLoopbackOpen,
  declineLoopbackPort,
  findLoopbackMapping,
  type LoopbackOffer,
} from '@/composables/useBrowserLoopback'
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
 * 书签 / 最近打开的标签页（共用一个列表弹窗）、标签条上的搜索标签页、地址栏
 * 联想、清除浏览数据（要确认）；再往下是会话恢复（标签清单存本机）。
 */
const props = defineProps<{ active?: boolean }>()
const { t } = useI18n()
const { busy, lastError, claimed } = useBrowserPanel()
const { isAppMode } = useAppMode()
const { onEvent } = useGlobalEvents()
const toast = useToast()
const dialog = useDialog()
const { history, recent, topSites, bookmarks, closedTabs } = useBrowserChrome()

const address = ref('')
const canGoBack = ref(false)
const canGoForward = ref(false)

/** 当前标签是不是正在加载（决定刷新按钮显示成「停止」还是「刷新」）。 */
const loading = computed(() => activeTab()?.loading === true)

/** 页内查找（Ctrl+F）：条子开在工具条下面，不抢网页的键盘焦点。 */
const findOpen = ref(false)
const findQuery = ref('')
const findCount = ref('')
/** Last query sent to the native find bar, so a repeat advances the match. */
let lastNativeFind = ''

/** 空白标签页的搜索框。 */
const newTabQuery = ref('')
/** 标签切换器。 */
const tabSwitcherOpen = ref(false)

/** 地址栏联想（输入时掉下来那一串）。 */
const addressFocused = ref(false)

/** 更多菜单（右上角 ⋮ 掉下来的那张卡片）。 */
const menuOpen = ref(false)
/** 列表弹窗现在显示哪一种（'' = 没开）。 */
const listKind = ref<'' | 'history' | 'bookmarks' | 'closed'>('')
/** 清浏览数据的确认框现在开着（Escape 归它，面板别再顺手关底下的浮层）。 */
const confirmOpen = ref(false)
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
  /** 标签切换器缩略图。 */
  thumb: string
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

/** 列表弹窗里那几行（历史 / 书签 / 最近关闭共用一套行）。 */
interface ListRow {
  url: string
  title: string
  time: string
  /** 站点图标（空 = 用首字母占位）。 */
  favicon: string
}

const listRows = computed<ListRow[]>(() => {
  if (listKind.value === 'history') {
    return history.value.map((e) => ({
      url: e.url,
      title: e.title,
      time: formatHistoryTime(e.visitedAt),
      favicon: e.favicon || '',
    }))
  }
  if (listKind.value === 'bookmarks') {
    return bookmarks.value.map((b) => ({
      url: b.url,
      title: b.title,
      time: '',
      favicon: b.favicon || '',
    }))
  }
  if (listKind.value === 'closed') {
    return closedTabs.value.map((c) => ({
      url: c.url,
      title: c.title,
      time: '',
      favicon: c.favicon || '',
    }))
  }
  return []
})

const listTitle = computed(() => {
  if (listKind.value === 'history') return t('browser.history')
  if (listKind.value === 'bookmarks') return t('browser.bookmarks')
  if (listKind.value === 'closed') return t('browser.recentClosed')
  return ''
})

/** 弹窗标题前的图标（与菜单里那几项同一个图标）。 */
const listIcon = computed(() => (listKind.value === 'bookmarks' ? Star : History))

const listEmpty = computed(() => {
  if (listKind.value === 'history') return t('browser.historyEmpty')
  if (listKind.value === 'bookmarks') return t('browser.bookmarksEmpty')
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
  const tab: BrowserTab = { id: nextTabId(), src: url || 'about:blank', url, title: '', error: '', loading: false, favicon: '', thumb: '' }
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
    if (tabId === activeTabId.value && state.findCount !== undefined) {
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
  if (loopbackOfferTabId === tabId) {
    loopbackOffer.value = null
    loopbackOfferTabId = ''
  }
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
  const leaving = activeTabId.value
  if (leaving && leaving !== tabId) void captureThumb(leaving)
  if (nativeBrowser && tabId !== activeTabId.value) {
    findCount.value = ''
    lastNativeFind = ''
  }
  activeTabId.value = tabId
  if (loopbackOfferTabId && loopbackOfferTabId !== tabId) loopbackOffer.value = null
  tabSwitcherOpen.value = false
  tabFilter.value = ''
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

/** 标签切换器里的当前页预览；截图失败时仍可退回站点图标/首字母。 */
async function captureThumb(tabId: string): Promise<void> {
  if (nativeBrowser) return
  const view = webviews.get(tabId)
  if (!view || typeof view.capturePage !== 'function') return
  try {
    const image = await view.capturePage()
    const dataUrl = image?.toDataURL?.({ quality: 40 })
    const tab = tabs.value.find((item) => item.id === tabId)
    if (dataUrl && tab) tab.thumb = dataUrl
  } catch (err) {
    appLog.d(TAG, 'captureThumb failed', err)
  }
}

function openTabSwitcher(): void {
  closeMenu()
  tabFilter.value = ''
  void captureThumb(activeTabId.value)
  tabSwitcherOpen.value = true
}

function closeTabSwitcher(): void {
  tabSwitcherOpen.value = false
  tabFilter.value = ''
}

function closeAllTabs(): void {
  const ids = tabs.value.map((tab) => tab.id)
  for (const tab of tabs.value) pushRecentlyClosed(tab.url, tab.title, Date.now(), tab.favicon)
  for (const id of ids) detachTabWebview(id)
  for (const view of androidViews.values()) view.close()
  androidViews.clear()
  tabs.value = []
  activeTabId.value = ''
  closeTabSwitcher()
  newTab()
}

function newTabAndCloseSwitcher(): void {
  closeTabSwitcher()
  newTab()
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

/** 本机地址横幅：正在等用户回答的那一条（null = 不显示）。 */
const loopbackOffer = ref<LoopbackOffer | null>(null)
/** 这条横幅是在哪个标签上弹出来的（横幅期间可能切了标签或关掉它）。 */
let loopbackOfferTabId = ''
/** 导航代次：异步判定（要查映射列表）回来时，若用户已经发起了新导航就放弃。 */
let navGen = 0

/**
 * 所有「打开一个网址」的入口都走这里。
 *
 * 普通地址同步直开，不绕异步这一圈；本机地址（127.0.0.1 / localhost）先按原
 * 地址打开（默认不映射），再异步判一次要不要映射：已有覆盖这个端口的映射就
 * 改写到本机监听端口；没有就弹横幅问用户要不要建一条。
 */
function goToUrl(url: string): void {
  const gen = ++navGen
  loopbackOffer.value = null
  if (!parseLoopbackTarget(url) || !isAppMode.value || pageIsLoopbackOrigin(window.location)) {
    navigateTo(url)
    return
  }
  const tabId = activeTabId.value
  navigateTo(url)
  void refineLoopbackNavigation(url, tabId, gen)
}

async function refineLoopbackNavigation(url: string, tabId: string, gen: number): Promise<void> {
  let decision: ReturnType<typeof decideLoopbackOpen> = { kind: 'none' }
  try {
    const { usePortForward } = await import('@/composables/usePortForward')
    const pf = usePortForward()
    if (pf.isAppMode.value) {
      await pf.loadPorts(true)
      decision = decideLoopbackOpen(url, {
        appMode: true,
        sameMachine: pageIsLoopbackOrigin(window.location),
        tunnelSupported: getNative()?.getCapabilities?.().tunnel !== false,
        existing: findLoopbackMapping(pf.ports.value, loopbackPortOf(url)),
      })
    }
  } catch (err) {
    appLog.w(TAG, 'refineLoopbackNavigation failed', err)
  }
  // 用户在等的时候又发起了新导航（或关掉了那个标签）：放弃这次改写/横幅。
  if (gen !== navGen || !tabs.value.some(t => t.id === tabId)) return
  if (decision.kind === 'rewrite') {
    if (tabId !== activeTabId.value) selectTab(tabId)
    navigateTo(decision.url)
    return
  }
  if (decision.kind === 'offer') {
    loopbackOffer.value = decision.offer
    loopbackOfferTabId = tabId
  }
}

/** 从地址里取端口（不是本机地址或没写端口时返回 0）。 */
function loopbackPortOf(url: string): number {
  return parseLoopbackTarget(url)?.port ?? 0
}

/** 横幅里点「建立映射」：建一条 auto 映射，把地址改到本机监听端口再打开。 */
async function confirmLoopbackOffer(): Promise<void> {
  const offer = loopbackOffer.value
  if (!offer) return
  loopbackOffer.value = null
  // 横幅弹出后那个标签可能已经被关掉了：退回当前标签。
  const tabId = tabs.value.some(t => t.id === loopbackOfferTabId) ? loopbackOfferTabId : activeTabId.value
  try {
    const { usePortForward } = await import('@/composables/usePortForward')
    const pf = usePortForward()
    const localPort = await pf.ensurePortRegistered(offer.port, offer.protocol)
    await pf.ensureLocalListener(localPort)
    if (!tabs.value.some(t => t.id === tabId)) return
    if (tabId && tabId !== activeTabId.value) selectTab(tabId)
    const rewritten = rewriteUrlToLocalPort(offer.url, localPort)
    navGen += 1
    navigateTo(rewritten)
  } catch (err) {
    appLog.w(TAG, 'confirmLoopbackOffer failed', err)
    toast.show(t('browser.loadError.unknown'), { icon: 'error', type: 'error' })
  }
}

/** 横幅里点「不用 / 关闭」：这个端口本次打开期间不再问。 */
function dismissLoopbackOffer(): void {
  const offer = loopbackOffer.value
  if (offer) declineLoopbackPort(offer.port)
  loopbackOffer.value = null
}

/**
 * 地址栏回车。导航本身走 `goToUrl`：本机地址先按原地址打开，再判一次要不要
 * 映射（已有映射就改写到本机监听端口，没有就弹横幅问用户要不要建一条）。
 */
function clearAddress(): void {
  address.value = ''
  addressFocused.value = true
  void nextTick(() => viewHostRef.value?.parentElement?.querySelector<HTMLInputElement>('[data-role="browser-address"]')?.focus())
}

function navigateFromAddress(): void {
  const url = normalizeAddressInput(address.value)
  if (!url) return
  address.value = url
  goToUrl(url)
}

function openFromNewTab(): void {
  const url = normalizeAddressInput(newTabQuery.value)
  if (!url) return
  newTabQuery.value = ''
  address.value = url
  goToUrl(url)
}

function openNewTabUrl(url: string): void {
  if (!url) return
  newTabQuery.value = ''
  address.value = url
  goToUrl(url)
}

function clearNewTabQuery(): void {
  newTabQuery.value = ''
  void nextTick(() => viewHostRef.value?.querySelector<HTMLInputElement>('[data-role="browser-newtab-search"]')?.focus())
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
    tab.thumb = ''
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
 * 结果经 `found-in-page` 事件回来）。移动端通过 `browser_state` 接收查找计数。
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
  lastNativeFind = ''
  if (nativeBrowser) {
    androidViews.get(activeTabId.value)?.findInPage('')
    return
  }
  const view = activeWebview() as (WebviewElement & { stopFindInPage?: (action: string) => void }) | null
  if (typeof view?.stopFindInPage === 'function') view.stopFindInPage('clearSelection')
}

function clearFindQuery(): void {
  findQuery.value = ''
  findCount.value = ''
  void nextTick(() => viewHostRef.value?.parentElement?.querySelector<HTMLInputElement>('[data-role="browser-find-input"]')?.focus())
}

function findNext(backwards = false): void {
  const query = findQuery.value
  if (!query) return
  if (nativeBrowser) {
    const av = androidViews.get(activeTabId.value)
    if (!av) return
    // The first search for a query starts on the host (searchAllAsync); only a
    // repeat of the same query advances (searchNext), otherwise Enter would
    // re-run the search and jump back to the first match instead of the next one.
    const repeat = lastNativeFind === query
    lastNativeFind = query
    av.findInPage(query, backwards, repeat)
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
    // 清浏览数据的确认框 / 列表弹窗开着时，Escape 归它们各自那一层
    // （全站的确认框 / ModalDialog 自己的 escapeStack），这里不再多关一层。
    if (confirmOpen.value || listKind.value) return
    if (closeTopmostPanelOverlay()) e.preventDefault()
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
  goToUrl(tab.url)
}

/** 点了一条地址栏联想：搜索那条按搜索词走，历史那条直接打开。 */
function pickSuggestion(s: AddressSuggestion): void {
  address.value = s.url
  addressFocused.value = false
  navigateFromAddress()
}

// ── 更多菜单 / 列表弹窗 / 星标 ────────────────────────────────────────────

function toggleMenu(): void {
  menuOpen.value = !menuOpen.value
}

function closeMenu(): void {
  menuOpen.value = false
}

/** 打开列表弹窗（历史记录 / 书签 / 最近打开的标签页 共用）。 */
function openList(kind: 'history' | 'bookmarks' | 'closed'): void {
  menuOpen.value = false
  listKind.value = kind
}

function closeList(): void {
  listKind.value = ''
}

function newTabFromMenu(): void {
  closeMenu()
  newTab()
}

async function copyCurrentLink(): Promise<void> {
  const url = activeTab()?.url
  closeMenu()
  if (!url) return
  try {
    await navigator.clipboard?.writeText(url)
    toast.show(t('browser.linkCopied'), { icon: 'copy', type: 'success', duration: 1200 })
  } catch (err) {
    appLog.d(TAG, 'copy link failed', err)
  }
}

function openTabSearchFromMenu(): void {
  closeMenu()
  toggleTabSearch()
}

function openFindFromMenu(): void {
  closeMenu()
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

/** 列表弹窗里点一行：历史 / 书签在当前标签打开；最近关闭的重新开一个标签。 */
function openListRow(row: ListRow): void {
  const kind = listKind.value
  closeList()
  if (kind === 'closed') {
    removeRecentlyClosed(row.url)
    if (tabs.value.length >= MAX_TABS) {
      toast.show(t('browser.tabLimit', { max: MAX_TABS }), { icon: 'warning', type: 'info', duration: 2000 })
      return
    }
    newTab()
    goToUrl(row.url)
    return
  }
  address.value = row.url
  navigateFromAddress()
}

/** 列表弹窗里点「×」：删掉那一行（历史 / 书签 / 最近关闭各自删自己的）。 */
function removeListRow(row: ListRow): void {
  if (listKind.value === 'history') removeVisit(row.url)
  else if (listKind.value === 'bookmarks') removeBookmark(row.url)
  else removeRecentlyClosed(row.url)
}

/** 列表弹窗里的「清空」。 */
function clearList(): void {
  if (listKind.value === 'history') clearHistoryStore()
  else if (listKind.value === 'bookmarks') clearBookmarksStore()
  else clearRecentlyClosedStore()
}

/**
 * 清除浏览数据：先问一句（全站那一个确认框 `useDialog().confirm()`，不自己画），
 * 确认了才清。
 */
async function askClearData(): Promise<void> {
  closeMenu()
  confirmOpen.value = true
  try {
    const ok = await dialog.confirm(t('browser.clearDataConfirmMessage'), {
      title: t('browser.clearDataConfirmTitle'),
      confirmText: t('browser.clearDataConfirmOk'),
      cancelText: t('browser.clearDataConfirmCancel'),
      dangerous: true,
    })
    if (ok) await confirmClearData()
  } finally {
    confirmOpen.value = false
  }
}

/** 真的清：清浏览器分区的 Cookie/存储/缓存（主进程）+ 本机历史与存下来的标签。 */
async function confirmClearData(): Promise<void> {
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

function clearTabFilter(): void {
  tabFilter.value = ''
  void nextTick(() => viewHostRef.value?.parentElement?.querySelector<HTMLInputElement>('[data-role="browser-tab-search-input"]')?.focus())
}

function closeTabSearch(): void {
  tabSearchOpen.value = false
  tabFilter.value = ''
}

/**
 * The panel's own overlays, topmost first — one order for both the Escape key
 * and the platform back press (edge swipe / Android back).
 *
 * The Android shell's browser already peels these in exactly this order
 * (BrowserActivity#onBackPressed); the web panel only wired the keyboard, so a
 * back press inside the tab switcher or the menu fell through to "swipe again
 * to exit the app".
 */
function hasPanelOverlay(): boolean {
  return !!(findOpen.value || tabSwitcherOpen.value || menuOpen.value || tabSearchOpen.value)
}

function closeTopmostPanelOverlay(): boolean {
  if (findOpen.value) {
    closeFind()
    return true
  }
  if (tabSwitcherOpen.value) {
    closeTabSwitcher()
    return true
  }
  if (menuOpen.value) {
    closeMenu()
    return true
  }
  if (tabSearchOpen.value) {
    closeTabSearch()
    return true
  }
  return false
}

// Registered at mount (not on open) like the other in-flow overlays, so it sits
// in the `inFlow` tier: below any drawer, above the page-level handlers. The
// predicate is pure — Android reads the verdict synchronously.
const unregisterPanelOverlayBack = registerBackHandler({
  id: 'browser-panel-overlay',
  canGoBack: () => !!props.active && hasPanelOverlay(),
  goBack: () => { closeTopmostPanelOverlay() },
  tier: 'inFlow',
})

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
 * **只在「我本来还开着页签」时才补**（本地 `claimed` 为 true）：无条件 claim
 * 会把一台根本没开页签的设备也塞进可用名单，AI 选中它之后要白等一次「请开
 * 页签」。多台设备可以同时认领、谁也不接管谁，所以这里不再有「被抢走」的事。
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
        thumb: '',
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
  // 面板可能早就挂载着（切页签只是 v-show），而认领在 WebSocket 断开时被
  // 服务端清掉过——光切过来不够，要再 claim 一次才算数。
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
  if (tab) address.value = url
  goToUrl(url)
}

onBeforeUnmount(() => {
  unregisterPanelOverlayBack()
  document.removeEventListener('keydown', onPanelKeydown)
  window.removeEventListener('clawbench-reconnect', onReconnectClaim)
  window.removeEventListener('pagehide', onPageHide)
  loopbackOffer.value = null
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

/* 加号固定在标签滚动区外侧，始终靠页头右边；标签多时只有标签本身横向滚动。 */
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

/* 加载时显示细进度提示，不改变桌面工具条的原有排列。 */
.browser-progress {
  height: calc(2 * var(--dp));
  overflow: hidden;
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
}
.browser-progress::after {
  content: '';
  display: block;
  width: 35%;
  height: 100%;
  background: var(--accent-color);
  animation: browser-progress-slide 1.2s ease-in-out infinite;
}
@keyframes browser-progress-slide {
  from { transform: translateX(-110%); }
  to { transform: translateX(310%); }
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
  padding: 0 calc(58 * var(--dp)) 0 var(--space-4);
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

/* 地址栏联想：历史命中 + 一条「搜索」。右侧依次放清空输入和收藏按钮。 */
.browser-address-clear,
.browser-address-star {
  position: absolute;
  top: 50%;
  transform: translateY(-50%);
  display: grid;
  place-items: center;
  padding: var(--space-1);
  color: var(--text-muted);
  background: none;
  border: 0;
  cursor: pointer;
}

.browser-address-clear {
  right: calc(30 * var(--dp));
}

.browser-address-star {
  right: var(--space-2);
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-full);
}

.browser-address-star.is-on {
  color: var(--accent-color);
}

@media (hover: hover) {
  .browser-address-star:hover {
    background: var(--bg-secondary);
    color: var(--text-primary);
  }
  .browser-address-star.is-on:hover {
    color: var(--accent-color);
  }
}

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

/* 本机地址提示横幅：工具条下面、网页区上面的一条可关闭横幅。 */
.browser-loopback-offer {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-5);
  background: color-mix(in srgb, var(--color-warning, #f59e0b) 10%, var(--bg-primary));
  border-bottom: 1px solid var(--border-color);
}

.browser-loopback-offer-icon {
  flex-shrink: 0;
  color: var(--color-warning, #b45309);
}

.browser-loopback-offer-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 2px;
}

.browser-loopback-offer-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.browser-loopback-offer-desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.browser-loopback-offer-btn {
  flex-shrink: 0;
  height: calc(28 * var(--dp));
  padding: 0 var(--space-5);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md, 6px);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  cursor: pointer;
}

.browser-loopback-offer-btn.primary {
  border-color: transparent;
  background: var(--accent-color, #3b82f6);
  color: #fff;
}

.browser-loopback-offer-close {
  flex-shrink: 0;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: 0;
  border-radius: var(--radius-md, 6px);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}

@media (max-width: 560px) {
  .browser-loopback-offer {
    flex-wrap: wrap;
  }

  .browser-loopback-offer-desc {
    display: none;
  }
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

/* 空白标签页：搜索、常用站点和继续浏览最近页面。 */
.browser-newtab {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  padding: calc(32 * var(--dp)) var(--space-6) var(--space-4);
  overflow-y: auto;
  background: var(--panel-page-bg);
}

.browser-newtab > * {
  width: 100%;
  max-width: calc(460 * var(--dp));
  flex-shrink: 0;
}

.browser-newtab-logo {
  width: calc(44 * var(--dp));
  height: calc(44 * var(--dp));
  margin: 0 auto var(--space-5);
  display: grid;
  place-items: center;
  color: var(--accent-color);
  background: var(--bg-tertiary);
  border-radius: calc(12 * var(--dp));
}

.browser-newtab-searchbox {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  height: calc(38 * var(--dp));
  padding: 0 var(--space-3);
  color: var(--text-muted);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-full);
}

.browser-newtab-searchbox input {
  flex: 1;
  min-width: 0;
  color: var(--text-primary);
  background: transparent;
  border: 0;
  outline: none;
}

.browser-input-clear {
  display: grid;
  place-items: center;
  padding: var(--space-1);
  color: var(--text-muted);
  background: none;
  border: 0;
  cursor: pointer;
}

.browser-newtab-sites {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  gap: var(--space-3) var(--space-2);
  margin-top: var(--space-6);
}

.browser-newtab-site {
  min-width: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: var(--space-2);
  padding: 0;
  background: none;
  border: 0;
  cursor: pointer;
}

.browser-newtab-fav, .browser-newtab-continue-fav {
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  display: grid;
  place-items: center;
  overflow: hidden;
  color: var(--text-secondary);
  background: var(--bg-tertiary);
  border-radius: var(--radius-full);
}

.browser-newtab-fav img, .browser-newtab-continue-fav img {
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  object-fit: contain;
}

.browser-newtab-site-name, .browser-newtab-row-title, .browser-newtab-row-url {
  max-width: 100%;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.browser-newtab-continue-head, .browser-newtab-continue {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-5);
}

.browser-newtab-continue-title { flex: 1; color: var(--text-primary); font-size: var(--font-size-sm); }
.browser-newtab-more { color: var(--accent-color); background: none; border: 0; cursor: pointer; }
.browser-newtab-continue {
  width: 100%;
  margin-top: var(--space-2);
  padding: var(--space-3);
  text-align: left;
  background: var(--bg-secondary);
  border: 0;
  border-radius: var(--radius-md);
  cursor: pointer;
}
.browser-newtab-continue-fav { flex: 0 0 auto; border-radius: var(--radius-sm); }
.browser-newtab-row-main { min-width: 0; display: flex; flex-direction: column; }
.browser-newtab-row-title { font-size: var(--font-size-sm); color: var(--text-primary); }
.browser-newtab-row-url { color: var(--text-muted); }

.browser-switcher {
  position: absolute;
  inset: 0;
  z-index: 24;
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  background: var(--panel-page-bg);
}
.browser-switcher-head { display: flex; align-items: center; gap: var(--space-3); }
.browser-switcher-title { flex: 1; color: var(--text-primary); font-weight: var(--font-weight-medium); }
.browser-switcher-act { color: var(--accent-color); background: none; border: 0; cursor: pointer; }
.browser-switcher-searchbox { flex: 0 0 auto; margin: var(--space-3) 0; }
.browser-switcher-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(calc(150 * var(--dp)), 1fr));
  align-content: start;
  gap: var(--space-3);
  min-height: 0;
  overflow: auto;
}
.browser-switcher-card {
  min-width: 0;
  padding: var(--space-2);
  color: var(--text-primary);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  cursor: pointer;
}
.browser-switcher-card--active { border-color: var(--accent-color); }
.browser-switcher-thumb { height: calc(86 * var(--dp)); display: grid; place-items: center; overflow: hidden; background: var(--bg-tertiary); border-radius: var(--radius-sm); }
.browser-switcher-thumb img { max-width: 100%; max-height: 100%; object-fit: contain; }
.browser-switcher-card-head { display: flex; align-items: center; gap: var(--space-2); padding-top: var(--space-2); }
.browser-switcher-card-title { flex: 1; min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; font-size: var(--font-size-xs); }
.browser-switcher-card-close { color: var(--text-secondary); background: none; border: 0; cursor: pointer; }
.browser-switcher-card--new { min-height: calc(120 * var(--dp)); display: flex; flex-direction: column; justify-content: center; align-items: center; gap: var(--space-2); }
.browser-switcher-new-plus { font-size: var(--font-size-xl); color: var(--accent-color); }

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

/* ── 遮罩（点别处收起更多菜单） ──────────────────────────────────────── */
.browser-scrim {
  position: absolute;
  inset: 0;
  z-index: 24;
  background: rgba(0, 0, 0, 0.4);
}

/* ── 列表弹窗（历史记录 / 书签 / 最近打开的标签页 共用，壳是 ModalDialog） ──
   外壳与卡片（遮罩、圆角、标题栏、关闭按钮）都来自全站共用的 modal-card.css，
   这里只排列表内容：标题栏右侧的「清空」与正文里的每一行。 */
.browser-list-clear {
  /* 标题栏里靠右排（关闭按钮是绝对定位、给右侧留了位置，这里不会撞上）。 */
  margin-left: auto;
  padding: var(--space-1) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  background: none;
  border: none;
  cursor: pointer;
}

/* 正文内边距：.modal-body 自己不带（见 modal-card.css），调用方必须补。 */
.browser-list-body {
  padding: var(--space-4) var(--space-5);
}

.browser-history-list {
  display: flex;
  flex-direction: column;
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
</style>
