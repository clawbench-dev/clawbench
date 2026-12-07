<template>
  <div
    class="host-app-frame"
    @dragover="onDragOver"
    @drop="onDrop"
  >
    <!--
      面板头部：和其它左侧面板同一条 36dp 的行（应用中心 / 通知中心 / 任务
      面板都是这个形状）。左边是**应用自己的图标**，右边接着应用名。

      为什么要有它：应用页面是用户自己写的，页面顶部通常还自带一个标题栏。
      平台不给一条自己的头部，那块区域就完全由应用决定——同一个面板，装的应用
      不同、头部就忽有忽无、忽高忽低，和其它页签放一起像另一个程序。

      高度、左右内边距、底色、底部分隔线都由全局的
      `.col-left .tab-panel :is(… .list-header …)` 提供，宽屏下也自动给窗口控制
      让出右边那 52dp。这里只写这一行自己的排布，不重述几何——一旦重述，窄屏和
      宽屏迟早会长得不一样。
    -->
    <ActionBar class="list-header host-app-header" mode="menu" size="header">
      <div class="host-app-heading" data-role="host-app-heading">
        <img
          v-if="app.icon"
          class="host-app-heading-icon"
          :src="app.icon"
          alt=""
          aria-hidden="true"
        />
        <Boxes v-else :size="14" class="panel-header-icon" aria-hidden="true" />
        <span class="host-app-heading-name" :title="app.name">{{ app.name }}</span>
      </div>
    </ActionBar>

    <!-- 头部之外的全部内容。单独一层是为了让"页面加载占位"能只盖住内容区：
         它是 `position: absolute; inset: 0`，直接挂在 frame 上的话会连头部一起
         盖住，加载那几秒里连"这是哪个应用"都看不见。 -->
    <div class="host-app-body">
      <!-- 清单读不起来：说清坏在哪，而不是给一张 404 页面。
           和"起不来"用同一条警告横幅——两者都是"这东西现在用不了，原因在下面"，
           没有理由一个用红字、一个用横幅。 -->
      <div v-if="app.broken" class="host-app-broken">
        <WarningBanner :title="t('hostApps.broken')" :text="app.broken" />
      </div>

      <!--
        等一个还不知道长什么样的页面：先给一块骨架。

        为什么不是转圈：环只说"在等"，不说"要来的是一块内容"，而这正是全站对
        「等待一块内容」的规定用法（见 design-guide 的加载环一节）。而这里连骨架
        的形状都猜不出来——应用页面是用户自己写的，所以走 mermaid 那条路：图标坐在
        一块骨架色块上，扫光由色块承载。图标是**水印**，不参与动画（笔画太细，
        单独给图标做脉冲肉眼看不出来）。

        三种场合共用这一块，只有文案不同：
          - 启动进程的那几秒（还没有 iframe）；
          - 页面在 iframe 里加载的那几秒（盖在 iframe 上）——这一段常常比启动还长，
            因为它要跑应用自己的后端；
          - 服务端已经报 starting（别处发起的启动）。
      -->
      <div
        v-if="!app.broken && waitLabel"
        class="host-app-wait"
        :class="{ 'host-app-wait-cover': !needsStart }"
        role="status"
        aria-live="polite"
      >
        <span class="skeleton-block host-app-tile" aria-hidden="true">
          <img v-if="app.icon" class="host-app-tile-icon" :src="app.icon" alt="" />
          <Boxes v-else class="host-app-tile-icon" />
        </span>
        <p class="host-app-wait-label">{{ waitLabel }}</p>
      </div>

      <!--
        带后台但没在跑：打开这个页签就自动起，不再要用户点第二次。

        只在"这一次打开"里自动试一次，失败就停在下面这个空状态上（写清为什么没起来 +
        一个启动按钮），不自己循环重试：起不来的应用会变成每隔几秒弹一次同样的错，
        用户也分不清是自己在点还是平台在乱试。转发层那边仍然是 409（启动是显式动作，
        不能把等健康检查的 30 秒藏进一次普通请求里）——这里自动启动是界面的动作，
        不是转发层的动作。

        用共享的 EmptyState 而不是自拼一块：全站「这里还没有东西」只有这一个形状。
      -->
      <EmptyState
        v-if="!app.broken && needsStart && !waitLabel"
        :title="t('hostApps.startTitle')"
      >
        <template #icon>
          <img
            v-if="app.icon"
            class="empty-state__icon host-app-empty-icon"
            :src="app.icon"
            alt=""
            aria-hidden="true"
          />
          <Boxes v-else class="empty-state__icon" aria-hidden="true" />
        </template>
        <template #desc>
          <!--
            没起来的原因走共享的 `WarningBanner`（图标 + 标题 + 正文），不用一行红字。

            红字只表达"这里有问题"，说不出"问题是什么、有多少"。启动失败的原因常常
            是服务端拼回来的长句（端口被占、健康检查超时、应用自己打的日志），一行
            红色正文既读不下去、也和全站其它"警告"长得不一样。同一条横幅还用在
            清单读不起来（坏应用）和应用中心列表里。
          -->
          <WarningBanner
            v-if="failureReason"
            :title="t('hostApps.startFailed')"
            :text="failureReason"
          />
          <span v-else>{{ t('hostApps.notRunning') }}</span>
        </template>
        <template #action>
          <button class="fbtn fbtn-primary" :disabled="busy" @click="onStart">
            {{ t('hostApps.start') }}
          </button>
        </template>
      </EmptyState>

      <!--
        拖拽时跟手的标签。

        为什么由父页面画：应用页在 iframe 里，它自己画的东西出不了 iframe 的边界，
        拖到聊天区的路上就"消失"了。标签由父页面按页面坐标定位，跨出边界仍然看得见。
        纯装饰：不接收指针事件，否则它会挡住 elementFromPoint 的落点判定。
      -->
      <div
        v-if="dragGhost"
        class="host-app-drag-ghost"
        :style="{ left: dragGhost.x + 'px', top: dragGhost.y + 'px' }"
        aria-hidden="true"
      >
        <Boxes class="host-app-drag-ghost-icon" />
        <span class="host-app-drag-ghost-title">{{ dragGhost.title }}</span>
      </div>

      <!--
        应用页面。

        沙箱刻意**没有** allow-same-origin：有它，页面就和主站同源，能读登录态、
        能发任意请求。不给它，页面就是一个真正的外来者——它拿不到 cookie，
        所有能力必须走 /invoke 由平台代发。这条是这个功能的安全底线，任何
        "让它好用一点"的改动都不能把它加回来。

        allow-forms 是给应用里自己的表单用的（登录别人的服务不算：那个需要联网，
        而这里没有 allow-same-origin，跨站请求会被 CORS 挡下）。

        没有 allow-popups：应用不需要开新窗口，而一旦能开，它就能把 `opener` 交给
        一个外站页面；那个页面发回来的 postMessage，其 `source` 同样是这个 iframe
        的窗口，父侧按窗口身份认人的校验便形同虚设。要开窗先改这条。
      -->
      <iframe
        v-if="!app.broken && !needsStart"
        :key="reloadKey"
        ref="frameRef"
        class="host-app-iframe"
        :src="src"
        sandbox="allow-scripts allow-forms"
        :title="app.name"
        @load="onFrameLoad"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Boxes } from 'lucide-vue-next'
import type { HostApp } from '@/composables/useHostApps'
import { hostAppURL, isHostAppOpenable, startHostApp } from '@/composables/useHostApps'
import EmptyState from '@/components/common/EmptyState.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import '@/assets/modal-footer-btn.css'
import { localConfig } from '@/composables/useSettingsConfig'
import { useUiScale } from '@/composables/useUiScale'
import { attachVoiceBridge } from '@/utils/voiceBridge'
import { isDarkTheme } from '@/utils/themeMeta'
import { ATTACH_DRAG_MIME, attachDragTargets, readAttachDragData } from '@/utils/attachDrag'
import { QUOTE_DRAG_MIME, readQuoteDragData } from '@/utils/quoteDrag'
import { ITEM_DRAG_MIME, hasPendingItemDrag, itemEntryFromPayload, readItemDragData, setPendingItemDrag, takePendingItemDrag, useAppScopedItem } from '@/utils/itemDrag'
import { appDataScope, bumpDataRevision, dataRevision } from '@/composables/useDataRevision'

/**
 * 把一个托管应用渲染进左栏面板。
 *
 * 它只管"把页面显示出来"和"带后台的应用还没启动时先启动"，不关心应用里
 * 是什么。这是刻意的：应用是数据，容器不该认识任何一个具体应用。
 *
 * # 平台给应用的三样"接入"
 *
 * 除了页面本身，这里还负责另外三件事——它们都必须在**父文档**这一侧做，
 * 因为应用没有同源权限，做不到也看不见：
 *
 *   - **语音输入**：给 iframe 挂一条桥（`voiceBridge.ts`），否则语音永远进不了
 *     它内部的输入框（父文档只看到"那个 iframe 有焦点"）。
 *   - **拖拽**：站在 iframe 外面接住拖动，把路径/引用转成聊天区认的格式。
 *     应用内部可以有拖拽，但跨出 iframe 边界必须有外面帮忙。
 *   - **往聊天区塞文字**：由容器转交给 App.vue。
 *   - **宿主环境**：主题、语言、界面缩放。iframe 是独立文档，不继承主站的
 *     `data-theme` 和根字号；不主动告诉它，应用界面就会和平台两张皮。
 */
const props = defineProps<{
  app: HostApp
  active: boolean
}>()

const emit = defineEmits<{
  /** 起停有了结果（成功或服务端报失败）：外层据此重拉清单，拿到新运行态。 */
  (e: 'runtime-changed'): void
  /** 应用请求把文字/图片放进聊天输入框（不发送）。 */
  (e: 'inject-chat', payload: { text: string; files: string[] }): void
}>()

const { t, locale } = useI18n()
const uiScale = useUiScale()

const busy = ref(false)
/** 这一次启动失败的原因。props 里的 runtime 是打开那一刻的快照，装不下它。 */
const startError = ref<string | null>(null)
/** 起停后换 key 强制重建 iframe，否则页面还停在启动前的失败态。 */
const reloadKey = ref(0)
/**
 * iframe 里的页面加载完了没有。
 *
 * 从 false 开始：应用在跑的时候这一段也是空白——页面要由应用自己的后端吐出来，
 * 不给占位就是一片纯白，用户分不清"在加载"和"没有内容"。
 */
const frameReady = ref(false)
const frameRef = ref<HTMLIFrameElement | null>(null)
let detachBridge: (() => void) | null = null
/**
 * 这一次打开是否已经自动启动过。
 *
 * 一次打开只试一次：失败后停手，等用户自己去点按钮，或者切走再切回来（那算
 * 新的一次打开）。不做自动重试——起不来的应用会变成不停地起、不停地弹同一个错。
 */
let autoStarted = false

const src = computed(() => hostAppURL(props.app))
const needsStart = computed(() => props.app.kind === 'hosted' && !isHostAppOpenable(props.app))

/**
 * 正在起：自己刚发起的启动，或服务端说它已经在起（别处点的、上一次没结束）。
 *
 * 两种都要显示"正在启动"，不能因为本地没在等就画一个"没有在运行 + 启动按钮"——
 * 用户点下去只会得到一句"它已经在起了"。
 */
const starting = computed(() => busy.value || props.app.runtime.state === 'starting')

/** 这一次启动失败的原因：本次请求带回来的，或服务端记着的。 */
const failureReason = computed(() => startError.value || props.app.runtime.lastError || '')

/**
 * 占位块上的文案；空串表示不显示占位块。
 *
 * 启动那几秒说"正在启动"，页面加载那几秒说"加载中"——两者是不同的事，后者还
 * 要等应用自己的后端把页面吐出来，常常比启动更慢。
 */
const waitLabel = computed(() => {
  if (needsStart.value) return starting.value ? t('hostApps.starting') : ''
  return frameReady.value ? '' : t('common.loading')
})

/** 打开即起：只在页签是当前页、应用确实没在跑、这一次还没试过的时候动手。 */
async function maybeAutoStart(): Promise<void> {
  if (autoStarted || busy.value || !props.active || !needsStart.value) return
  autoStarted = true
  await onStart()
}

async function onStart(): Promise<void> {
  if (busy.value) return
  busy.value = true
  startError.value = null
  try {
    const { runtime, error } = await startHostApp(props.app.id)
    if (runtime?.state === 'running') {
      reloadKey.value++
      emit('runtime-changed')
      return
    }
    startError.value = error || runtime?.lastError || null
    // 失败也要重拉清单：左栏的状态点、服务端记的失败原因都在那一份里，
    // 不拉的话用户离开再回来还是看到"没启动"却不知道为什么。
    if (runtime) emit('runtime-changed')
  } finally {
    busy.value = false
  }
}

/**
 * 应用请求"把这段文字放进聊天输入框"。
 *
 * 应用在沙箱里，父文档只看到"那个 iframe 有焦点"，它自己没法把文字送到聊天区。
 * 所以走 postMessage：应用调完 `/invoke` 的 `chat.inject` 后，把返回的文字原样
 * 推过来，这里转交给 App.vue。
 *
 * 和语音桥一样按**来源窗口 identity** 认人。为什么不能用 `event.origin`：iframe 是
 * 不带 `allow-same-origin` 的沙箱，它文档的 origin 是 **opaque**（序列化成字符串
 * "null"），每个沙箱 iframe 都是 "null"，既区分不了窗口也校验不了任何东西。
 * `event.source === frame.contentWindow` 是唯一可靠的身份判据——它由浏览器在投递
 * 时填好，页面无法伪造。**这类校验成立的前提正是没有 allow-same-origin**：加了它，
 * 页面就与主站同源，能读登录态、能发任意请求，这个功能的安全底线也就没了。
 */
const HOST_APP_MESSAGE_KEY = '__clawbenchHostApp'

/**
 * 当前生效的主题 id。
 *
 * 不自己调 `resolveThemeId`：`'auto'` 要跟随系统，而系统偏好变化时这里没有
 * 任何东西会重新计算。`useSettingsConfig` 每次应用主题都会派发
 * `clawbench-theme-change`（detail 是**解析后**的 id，系统深色切换也会走这条），
 * 订阅它比在组件里复制一套解析规则可靠。
 */
const themeId = ref<string>(
  typeof document === 'undefined' ? 'light' : document.documentElement.dataset.theme || 'light',
)
const themeValue = computed(() => String(localConfig.theme ?? 'auto'))

/** 页面能拿到的宿主环境。字段名就是页面里 `onContext` 收到的键。 */
interface HostAppContext {
  /** 解析后的主题 id，如 `gruvbox-dark`。 */
  theme: string
  /** 深色还是浅色，页面通常只需要这个。 */
  themeBase: 'dark' | 'light'
  /** 用户的原始设置，可能是 `auto`。 */
  themeValue: string
  locale: string
  uiScale: number
}

const hostAppContext = computed<HostAppContext>(() => ({
  theme: themeId.value,
  themeBase: isDarkTheme(themeId.value) ? 'dark' : 'light',
  themeValue: themeValue.value,
  locale: locale.value,
  uiScale: uiScale.value,
}))

/** 把当前上下文推给页面；iframe 还没加载时什么也不做。 */
function postContext(): void {
  const win = frameRef.value?.contentWindow
  if (!win) return
  win.postMessage({ [HOST_APP_MESSAGE_KEY]: 'context', context: hostAppContext.value }, '*')
}

function onThemeChange(ev: Event): void {
  const detail = (ev as CustomEvent<string>).detail
  themeId.value = typeof detail === 'string' && detail
    ? detail
    : document.documentElement.dataset.theme || 'light'
}

watch(hostAppContext, () => postContext())

/**
 * 应用自己的数据变了（用户点了应用页面上的按钮），通知同一应用的其它视图
 * （聊天里的卡片、另一个窗口）重新取数。
 *
 * 只在本机广播：数据本身存在应用后端，平台不知道内容，也不需要知道。
 */
function onAppDataChanged(): void {
  bumpDataRevision(appDataScope(props.app.id))
  // 这次变化就是本页自己发起的：别再把同一条提示原样推回给它，否则页面
  // 会自己触发自己无限刷新。
  markPosted()
}

/** 把"数据可能变了"推给应用页面；页面用 `clawbench.onDataChange` 接。 */
function postDataChanged(): void {
  const win = frameRef.value?.contentWindow
  if (!win) return
  win.postMessage({ [HOST_APP_MESSAGE_KEY]: 'dataChanged' }, '*')
}

/** 已经推给页面的版本号：只在总线真的变了时才推，避免重复通知。 */
let posted = { project: 0, app: 0 }
function markPosted(): void {
  posted = { project: dataRevision('project'), app: dataRevision(appDataScope(props.app.id)) }
}

watch(
  () => [dataRevision('project'), dataRevision(appDataScope(props.app.id))],
  ([project, app]) => {
    if (project === posted.project && app === posted.app) return
    posted = { project, app }
    postDataChanged()
  },
  { immediate: true },
)

function onWindowMessage(ev: MessageEvent): void {
  if (!frameRef.value || ev.source !== frameRef.value.contentWindow) return
  const data = ev.data as Record<string, unknown> | null
  if (!data) return
  const kind = data[HOST_APP_MESSAGE_KEY]
  if (kind === 'contextRequest') {
    postContext()
    return
  }
  if (kind === 'request') {
    void handleAppRequest(ev.source as Window, data)
    return
  }
  if (kind === 'stream') {
    void handleAppStream(ev.source as Window, data)
    return
  }
  if (kind === 'dataChanged') {
    onAppDataChanged()
    return
  }
  if (kind === 'streamCancel') {
    const id = typeof data.id === 'string' ? data.id : ''
    if (id) activeStreams.get(id)?.abort()
    return
  }
  if (kind === 'itemDragStart' || kind === 'itemDragMove' || kind === 'itemDragEnd' || kind === 'itemDragCancel') {
    onItemPointerDrag(kind, data)
    return
  }
  if (kind === 'dragItem') {
    // 应用开始拖一条内容出来。载荷走 postMessage 而不是只放 dataTransfer：
    // 应用开始拖一条内容出来（HTML5 那条路）。沙箱 iframe 与主页面跨源，浏览器
    // 不会把拖拽事件投递给父页面，所以这条路只在未沙箱时有意义；载荷照样先收下，
    // 落点时先读 dataTransfer、读不到再用这一份。
    setPendingItemDrag(useAppScopedItem(itemEntryFromPayload(data.item), props.app.id))
    return
  }
  if (kind === 'dragItemEnd') {
    setPendingItemDrag(null)
    return
  }
  if (kind !== 'injectChat') return
  const text = typeof data.text === 'string' ? data.text : ''
  const files = normalizeInjectFiles(data.files)
  if (text || files.length > 0) emit('inject-chat', { text, files })
}

/**
 * 应用带上来的附件路径。接受 `'a/b.png'` 或 `{ path: 'a/b.png' }` 两种形态，
 * 与 SDK 的 `injectChat(text, files)` 保持一致。
 *
 * **必须在这里再挡一次**：纯前端应用的注入是页面直接 postMessage 过来的，不经过
 * 服务端的 `chat.inject` 校验。应用是外来代码，不能让它把项目里的任意文件
 * （私钥、配置）塞进待发送区——用户只看到"应用要发消息"，看不到夹带了什么。
 * 只放行平台上传接口分配的那种路径：`.clawbench/uploads/<64 位内容哈希>.<图片扩展名>`。
 * 不能放宽成"uploads 目录下的任意文件名"：那里还有用户自己粘贴上传的文件。
 */
/**
 * 应用页用指针驱动的一次拖拽。
 *
 * 为什么不是 HTML5 拖拽：应用页在沙箱 iframe 里（origin 是 opaque），对主界面
 * 来说是跨源文档，浏览器**根本不把拖拽事件投递给父页面**——实测同源 iframe 父页面
 * 能收到 dragenter/dragover，沙箱 iframe 一个都收不到，于是"松手落在聊天区"永远
 * 不会发生。指针事件没有这个限制：按住时事件仍回到按下它的元素（哪怕指针已经
 * 离开 iframe）。
 *
 * 所以坐标由应用报上来（iframe 内的 clientX/clientY），这里加上 iframe 在页面里的
 * 位置换成页面坐标，再广播给界面自己判断落点。落点判定不在这里做：哪个元素算
 * "聊天区"、哪些算"会话行"是界面的知识，不是应用容器的。
 */
const ITEM_POINTER_DRAG_EVENT = 'clawbench-item-pointer-drag'

interface DragGhostState {
  title: string
  x: number
  y: number
}

const dragGhost = ref<DragGhostState | null>(null)

/** 应用报上来的 iframe 内坐标 → 页面坐标。拿不到 iframe 或坐标不合法时返回 null。 */
function toPageCoords(data: Record<string, unknown>): { x: number; y: number } | null {
  const frame = frameRef.value
  if (!frame) return null
  const x = typeof data.x === 'number' ? data.x : Number.NaN
  const y = typeof data.y === 'number' ? data.y : Number.NaN
  if (!Number.isFinite(x) || !Number.isFinite(y)) return null
  const rect = frame.getBoundingClientRect()
  return { x: rect.left + x, y: rect.top + y }
}

function onItemPointerDrag(kind: string, data: Record<string, unknown>): void {
  if (kind === 'itemDragStart') {
    // 来源应用由这里盖章：只有容器知道这次拖拽来自哪个 iframe。
    const entry = useAppScopedItem(itemEntryFromPayload(data.item), props.app.id)
    // 校验不过（比如图片指向项目里任意文件）就当这次拖拽不存在：界面不该为一条
    // 落不了地的拖拽亮起落点提示。
    if (!entry) return
    setPendingItemDrag(entry)
    const pos = toPageCoords(data)
    dragGhost.value = { title: entry.title || entry.text || '', x: pos?.x ?? 0, y: pos?.y ?? 0 }
    return
  }

  if (kind === 'itemDragMove') {
    const pos = toPageCoords(data)
    if (!pos) return
    if (dragGhost.value) dragGhost.value = { ...dragGhost.value, x: pos.x, y: pos.y }
    window.dispatchEvent(new CustomEvent(ITEM_POINTER_DRAG_EVENT, {
      detail: { phase: 'move', x: pos.x, y: pos.y },
    }))
    return
  }

  dragGhost.value = null
  const pos = toPageCoords(data)
  const entry = takePendingItemDrag()
  if (kind === 'itemDragEnd' && pos && entry) {
    window.dispatchEvent(new CustomEvent(ITEM_POINTER_DRAG_EVENT, {
      detail: { phase: 'end', x: pos.x, y: pos.y, item: entry },
    }))
    return
  }
  window.dispatchEvent(new CustomEvent(ITEM_POINTER_DRAG_EVENT, { detail: { phase: 'cancel' } }))
}

const INJECT_FILE_RE = /^\.clawbench\/uploads\/[0-9a-f]{64}\.(?:png|jpe?g|gif|webp)$/
const INJECT_MAX_FILES = 4

function normalizeInjectFiles(raw: unknown): string[] {
  if (!Array.isArray(raw)) return []
  const out: string[] = []
  for (const item of raw) {
    const path = typeof item === 'string'
      ? item
      : item && typeof item === 'object' && typeof (item as { path?: unknown }).path === 'string'
        ? (item as { path: string }).path
        : ''
    if (!path || !INJECT_FILE_RE.test(path)) continue
    if (out.includes(path)) continue
    out.push(path)
    if (out.length >= INJECT_MAX_FILES) break
  }
  return out
}

/** 应用请求的默认上限：60 秒，够一次 AI 问答，又不会永远挂着。 */
const APP_REQUEST_TIMEOUT_MS = 60_000
/** 请求体上限，防止应用把主页面内存撑爆。 */
const APP_REQUEST_MAX_BODY = 1 << 20
/**
 * 图片上传的上限。与服务端单张 2MB 对齐，多出来的余量留给 multipart 头部。
 * 上传走 FormData 而不是 JSON，所以不受 APP_REQUEST_MAX_BODY 约束。
 */
const APP_UPLOAD_MAX_BYTES = 2 << 20
const APP_REQUEST_METHODS = ['GET', 'POST', 'PUT', 'PATCH', 'DELETE']

/**
 * 流式响应的空闲超时：不是“总共只能跑 120 秒”，而是“120 秒没有任何新帧
 * 才断开”。长答案可以一直流；卡死的上游不会永远占着这条连接。
 */
const STREAM_IDLE_TIMEOUT_MS = 120_000
/** 单次流式回答的累计文本上限，防止上游失控把主页面内存撑爆。 */
const STREAM_MAX_TEXT = 256 * 1024
/** 正在进行的流：id → 取消句柄。页面发 streamCancel 时按 id 找。 */
const activeStreams = new Map<string, AbortController>()

/**
 * 校验应用要访问的路径。
 *
 * 返回 null 表示拒绝。规则：
 *   - 只能是相对路径（不能以 `/` 开头、不能有 `..`、不能有 `//`），否则可以
 *     拼出 `/api/apps/别的应用/...` 甚至平台其它接口；
 *   - **纯前端应用只允许 `invoke`**。它是平台代发的唯一入口，能力白名单在那
 *     里校验；放开别的路径等于让页面绕过清单直接打 `_share`/`_script`。
 *     带后台的应用可以访问自己前缀下的任意路径（平台接口仍会校验能力）。
 */
function normalizeAppRequestPath(raw: unknown, kind: HostApp['kind']): string | null {
  if (typeof raw !== 'string') return null
  const path = raw.trim()
  if (!path || path.length > 2048) return null
  if (path.startsWith('/') || path.includes('\\') || path.includes('..') || path.includes('//')) return null
  // 百分号编码的 `.` / `/` / `\` 会被 URL 解析器还原成点段（`%2e%2e` → `..`），
  // 上面那几项字面检查就形同虚设：`%2e%2e/_script` 会被拼成 `/api/apps/_script`，
  // 直接打到平台能力接口。只看路径部分（查询串里的编码是应用自己的事），
  // 相对路径不需要编码这些字符，一律拒绝。
  const pathname = path.split(/[?#]/, 1)[0]
  if (/%2e|%2f|%5c/i.test(pathname)) return null
  // 纯前端应用只放开两个平台代发入口：`invoke`（能力调用）和 `_upload`
  // （图片上传，能力白名单在服务端校验）。其余路径仍然一律拒绝。
  if (kind === 'frontend') return path === 'invoke' || path === '_upload' ? path : null
  return path
}

/** 应用请求里与“怎么发”无关的部分：路径、方法、请求体。 */
interface PreparedBridgeRequest {
  id: string
  path: string
  method: string
  body: string | FormData | undefined
  contentType: string | undefined
}

/** 准备失败时返回的原因；id 为空表示连回包都不该发（畸形消息）。 */
interface BridgePrepareError {
  id: string
  error: string
}

/**
 * 校验并组装一次应用请求。普通请求与流式请求共用它，避免两边在路径白名单、
 * 方法白名单、1MB 请求体上限上各写一份、迟早分叉。
 */
function prepareBridgeRequest(data: Record<string, unknown>): PreparedBridgeRequest | BridgePrepareError {
  const id = typeof data.id === 'string' ? data.id : ''
  if (!id) return { id: '', error: 'missing request id' }

  const path = normalizeAppRequestPath(data.path, props.app.kind)
  if (!path) return { id, error: 'invalid request path' }

  const method = typeof data.method === 'string' ? data.method.toUpperCase() : 'GET'
  if (!APP_REQUEST_METHODS.includes(method)) return { id, error: 'invalid request method' }

  // 上传走 multipart：应用把 File/Blob 放进 `file`，父页面负责拼表单。
  // 不把图片转成 base64 塞 JSON——那会膨胀三分之一，还会被 1MB 的桥上限挡住。
  let body: string | FormData | undefined
  let contentType: string | undefined
  if (data.file instanceof Blob) {
    if (path !== '_upload' || method !== 'POST') {
      return { id, error: 'file payloads are only accepted on POST _upload' }
    }
    if (data.file.size > APP_UPLOAD_MAX_BYTES) {
      return { id, error: 'file is too large' }
    }
    const form = new FormData()
    const filename = typeof data.filename === 'string' && data.filename ? data.filename : 'image'
    form.append('file', data.file, filename)
    body = form
  } else if (data.body !== undefined && data.body !== null) {
    let json: string
    try {
      json = JSON.stringify(data.body)
    } catch {
      return { id, error: 'request body is not serializable' }
    }
    if (json.length > APP_REQUEST_MAX_BODY) {
      return { id, error: 'request body is too large' }
    }
    body = json
    contentType = 'application/json'
  }
  return { id, path, method, body, contentType }
}

function isBridgePrepareError(
  value: PreparedBridgeRequest | BridgePrepareError,
): value is BridgePrepareError {
  return 'error' in value
}

function appFetchURL(path: string): string {
  return `/api/apps/${encodeURIComponent(props.app.id)}/${path}`
}

function postBridge(target: Window, kind: string, payload: Record<string, unknown>): void {
  target.postMessage({ ...payload, [HOST_APP_MESSAGE_KEY]: kind }, '*')
}

function isEventStream(contentType: string | null): boolean {
  return !!contentType && contentType.toLowerCase().startsWith('text/event-stream')
}

/**
 * 替应用页面发一次请求。
 *
 * 应用页面在沙箱里是 opaque origin，自己 fetch 一定是跨站、一定被拦（表现为
 * "Failed to fetch"）。这里用平台自己的同源身份发出去，再把结果原样送回。
 * 应用看不到 cookie，也拿不到登录态，只能拿到这一次请求的响应。
 */
async function handleAppRequest(target: Window, data: Record<string, unknown>): Promise<void> {
  const prepared = prepareBridgeRequest(data)
  if (isBridgePrepareError(prepared)) {
    if (prepared.id) {
      postBridge(target, 'response', { id: prepared.id, ok: false, status: 0, error: prepared.error })
    }
    return
  }
  const { id, path, method, body, contentType } = prepared

  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), APP_REQUEST_TIMEOUT_MS)
  try {
    const resp = await fetch(appFetchURL(path), {
      method,
      credentials: 'same-origin',
      headers: {
        ...(contentType ? { 'Content-Type': contentType } : {}),
        'X-Locale': locale.value,
      },
      body,
      signal: controller.signal,
    })
    const text = await resp.text()
    let parsed: unknown = text
    try {
      parsed = JSON.parse(text)
    } catch {
      // 不是 JSON 就原样给回文本（应用自己的后端可能就返回纯文本）。
    }
    postBridge(target, 'response', { id, ok: resp.ok, status: resp.status, body: parsed })
  } catch (err) {
    postBridge(target, 'response', {
      id,
      ok: false,
      status: 0,
      error: err instanceof Error ? err.message : String(err),
    })
  } finally {
    clearTimeout(timer)
  }
}

/**
 * 替应用页面发一次**流式**请求。
 *
 * 父页面自己解析 SSE，只把 delta 文本转发给页面：页面不该知道 SSE 的帧格式，
 * 也不该自己维护“半行”缓冲。done 帧带完整答案，页面可以用它校正中途丢弃的块。
 *
 * 帧边界与网络 chunk 边界无关：一个 data 行可能被劈成两个 chunk，一个 chunk
 * 里也可能有好几个完整帧。所以这里按行缓冲、空行分帧；TextDecoder 必须带
 * `{stream:true}` 并在结束时 flush，否则中文尾巴会丢。
 */
async function handleAppStream(target: Window, data: Record<string, unknown>): Promise<void> {
  const prepared = prepareBridgeRequest(data)
  if (isBridgePrepareError(prepared)) {
    if (prepared.id) {
      postBridge(target, 'streamEnd', {
        id: prepared.id,
        ok: false,
        status: 0,
        error: prepared.error,
      })
    }
    return
  }
  const { id, path, method, body, contentType } = prepared

  const controller = new AbortController()
  activeStreams.set(id, controller)
  let idleTimer: ReturnType<typeof setTimeout> | undefined
  const armIdleTimer = (): void => {
    if (idleTimer) clearTimeout(idleTimer)
    idleTimer = setTimeout(() => controller.abort(), STREAM_IDLE_TIMEOUT_MS)
  }
  armIdleTimer()

  let text = ''
  try {
    const resp = await fetch(appFetchURL(path), {
      method,
      credentials: 'same-origin',
      headers: {
        ...(contentType ? { 'Content-Type': contentType } : {}),
        'X-Locale': locale.value,
        Accept: 'text/event-stream',
      },
      body,
      signal: controller.signal,
    })

    // 服务端在流开始前就能拒绝（400/403/409），此时响应是普通 JSON。
    if (!resp.ok || !isEventStream(resp.headers.get('content-type'))) {
      const raw = await resp.text()
      let message = raw
      try {
        const parsed = JSON.parse(raw) as { error?: unknown }
        if (parsed && typeof parsed.error === 'string') message = parsed.error
      } catch {
        // 非 JSON 错误体（反代 HTML、空响应）原样带回去。
      }
      postBridge(target, 'streamEnd', {
        id,
        ok: false,
        status: resp.status,
        error: message || `HTTP ${resp.status}`,
      })
      return
    }

    const reader = resp.body?.getReader()
    if (!reader) throw new Error('response has no body')

    const decoder = new TextDecoder()
    let buffer = ''
    let event = ''
    let payload = ''
    let finished = false

    const dispatch = (): boolean => {
      if (!event && !payload) return true
      const frameEvent = event
      const frameData = payload
      event = ''
      payload = ''

      if (frameEvent === 'delta') {
        const parsed = JSON.parse(frameData) as { text?: unknown }
        const delta = typeof parsed.text === 'string' ? parsed.text : ''
        if (!delta) return true
        text += delta
        if (text.length > STREAM_MAX_TEXT) throw new Error('stream text is too large')
        postBridge(target, 'streamChunk', { id, text: delta })
        return true
      }
      if (frameEvent === 'done') {
        const parsed = JSON.parse(frameData) as {
          text?: unknown
          truncated?: unknown
          finishReason?: unknown
        }
        if (typeof parsed.text === 'string' && parsed.text) text = parsed.text
        postBridge(target, 'streamEnd', {
          id,
          ok: true,
          status: resp.status,
          text,
          truncated: parsed.truncated === true,
          finishReason: typeof parsed.finishReason === 'string' ? parsed.finishReason : '',
        })
        finished = true
        return false
      }
      if (frameEvent === 'error') {
        const parsed = JSON.parse(frameData) as { error?: unknown; status?: unknown }
        postBridge(target, 'streamEnd', {
          id,
          ok: false,
          status: typeof parsed.status === 'number' ? parsed.status : 0,
          error: typeof parsed.error === 'string' ? parsed.error : 'stream failed',
        })
        finished = true
        return false
      }
      // start 以及未知事件：忽略。
      return true
    }

    const consumeLines = (): void => {
      let newline = buffer.indexOf('\n')
      while (newline >= 0) {
        const line = buffer.slice(0, newline).replace(/\r$/, '')
        buffer = buffer.slice(newline + 1)
        if (line === '') {
          if (!dispatch()) return
        } else if (line.startsWith('event:')) {
          event = line.slice('event:'.length).trim()
        } else if (line.startsWith('data:')) {
          const chunk = line.slice('data:'.length).trimStart()
          payload += payload ? `\n${chunk}` : chunk
        }
        newline = buffer.indexOf('\n')
      }
    }

    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      armIdleTimer()
      buffer += decoder.decode(value, { stream: true })
      consumeLines()
      if (finished) break
    }

    if (!finished) {
      buffer += decoder.decode()
      // 流结束时最后一帧可能没有换行结尾：补一个，让它走同一套分帧逻辑。
      if (buffer && !buffer.endsWith('\n')) buffer += '\n'
      consumeLines()
      // 没有空行结尾的帧还留在 event/payload 里，最后再收一次。
      if (!finished && !dispatch()) finished = true
      if (!finished) {
        postBridge(target, 'streamEnd', {
          id,
          ok: false,
          status: 0,
          error: 'stream ended without a final frame',
        })
      }
    }
  } catch (err) {
    postBridge(target, 'streamEnd', {
      id,
      ok: false,
      status: 0,
      error: controller.signal.aborted
        ? 'stream aborted'
        : err instanceof Error ? err.message : String(err),
      aborted: controller.signal.aborted,
    })
  } finally {
    if (idleTimer) clearTimeout(idleTimer)
    activeStreams.delete(id)
  }
}

onMounted(() => {
  window.addEventListener('message', onWindowMessage)
  window.addEventListener('clawbench-theme-change', onThemeChange)
  // 冷启动恢复出来的页签、以及第一次点开：都在这里起。
  void maybeAutoStart()
})

onBeforeUnmount(() => {
  window.removeEventListener('message', onWindowMessage)
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  // 组件没了，没人收流了：把还在跑的请求一起掐掉，别让它在后台继续烧模型。
  for (const controller of activeStreams.values()) controller.abort()
  activeStreams.clear()
})

/**
 * iframe 加载完成后挂上语音桥。
 *
 * 必须在 load 之后：桥要往 `contentWindow` 发消息，加载前那个窗口还不存在。
 * 每次换 key 重建 iframe 都要重挂，所以要先把上一条卸掉。
 */
function onFrameLoad(): void {
  frameReady.value = true
  detachBridge?.()
  detachBridge = null
  // 页面被重建了：旧页面收不到任何东西，继续跑只是白烧模型。
  for (const controller of activeStreams.values()) controller.abort()
  activeStreams.clear()
  if (frameRef.value) {
    detachBridge = attachVoiceBridge(frameRef.value)
    // 页面刚加载完就把宿主环境给它；SDK 也会自己发一次 contextRequest，
    // 两条路互为兜底（脚本可能比 load 晚执行）。
    postContext()
  }
}

/**
 * 从 iframe 里拖出来的东西，在这里接住。
 *
 * 应用**没法**直接往聊天区拖：它自己那个文档的 drop 事件发生在边界内部，聊天区
 * 收不到。所以应用把要丢的内容写成聊天区认识的格式（见 `attachDrag.ts` /
 * `quoteDrag.ts` / `itemDrag.ts`），父文档这边接住后再转交。
 *
 * 不拦文件本体（`dataTransfer.files`）：那需要同源才拿得到，而这条路上本来
 * 就传不过来——应用该传的是**路径**。
 */
function onDragOver(ev: DragEvent): void {
  const types = ev.dataTransfer?.types
  if (!types) return
  if (types.includes(ATTACH_DRAG_MIME) || types.includes(QUOTE_DRAG_MIME) || types.includes(ITEM_DRAG_MIME) || hasPendingItemDrag()) {
    // 只有认得的格式才 preventDefault，否则会让外层的拖拽落点以为这里不接。
    ev.preventDefault()
    if (ev.dataTransfer) ev.dataTransfer.dropEffect = 'copy'
  }
}

function onDrop(ev: DragEvent): void {
  const dt = ev.dataTransfer
  if (!dt) return
  const types = Array.from(dt.types ?? [])
  const known = types.includes(ATTACH_DRAG_MIME) || types.includes(QUOTE_DRAG_MIME) || types.includes(ITEM_DRAG_MIME)
  if (!known && !hasPendingItemDrag()) return

  // 两种格式**互斥解析**：先试引用，只有它为空才试附件。
  //
  // 同时读两份是错的：引用载荷的 `filePath` 是**标签**（"a1b2c3d 修了导出"），
  // 不是路径。若一次拖拽同时带两种 MIME，两边都解析成功就会把那个标签当路径去
  // 附件，发送时整个请求 404。引用优先，因为它是更具体的那一种。
  //
  // 解析一律走现成的读取函数，不在这里自己 JSON.parse：什么样算合法的附件／引用
  // 已经写在 attachDrag / quoteDrag / itemDrag 里，抄一份就多一处会和它们不一致的规则。
  //
  // 条目排在附件之前、引用之后：条目自带标题和图片（比"一个路径"更具体），
  // 但它没有路径，被当成附件解析只会得到一条空路径。
  const quote = readQuoteDragData(dt)
  // 条目：先读 dataTransfer，读不到就用应用通过 postMessage 交过来的那一份
  // （沙箱 iframe 跨源，自定义 MIME 可能读不到）。来源应用一律以本容器为准。
  const direct = quote ? null : readItemDragData(dt)
  const item = quote ? null : useAppScopedItem(direct ?? takePendingItemDrag(), props.app.id)
  const attach = quote || item ? null : readAttachDragData(dt)
  ev.preventDefault()
  ev.stopPropagation()
  if (!quote && !item && !attach) return
  window.dispatchEvent(new CustomEvent('clawbench-host-app-drop', {
    detail: {
      appId: props.app.id,
      // 展开成聊天区认的目标列表：多选逐项附上，带行范围的保留范围（与
      // `onChatColDrop` 的 `attachDragTargets` 同一套判定）。
      attach: attach ? attachDragTargets(attach) : null,
      quote,
      // 条目（应用里的待办、任务……）：一条附件同时带标题、正文和图片，
      // 已经由 readItemDragData 校验过（图片只收平台上传），这里原样转交。
      item,
    },
  }))
}

// 切到别处再回来时，状态可能已经在后台变了（被停掉了 / 被闲置回收了）。回来
// 就是一个新的"这一次打开"：没在跑就自动起，在跑就重挂页面，免得留下一张写着
// "未启动"却还在请求旧页面的空壳。
watch(
  () => props.active,
  (nowActive) => {
    if (!nowActive) {
      autoStarted = false
      return
    }
    if (!needsStart.value) {
      reloadKey.value++
      return
    }
    void maybeAutoStart()
  },
)

// 换 key 就是重建 iframe：新页面从零开始加载，占位块要跟着回来。
watch(reloadKey, () => {
  frameReady.value = false
})

onBeforeUnmount(() => {
  detachBridge?.()
  detachBridge = null
})

defineExpose({
  reload: () => { reloadKey.value++ },
  /** 供 App.vue 转交"应用要求把文字/图片放进聊天框"。 */
  injectChat: (text: string, files: string[] = []) =>
    emit('inject-chat', { text, files: normalizeInjectFiles(files) }),
})
</script>

<style scoped>

/* 拖拽时跟手的标签：定位在页面坐标（left/top 由模板给），不接收指针事件，
   否则 elementFromPoint 会命中它自己，落点判定永远失败。 */
.host-app-drag-ghost {
  position: fixed;
  z-index: var(--z-popover, 9999);
  transform: translate(12px, 10px);
  display: inline-flex;
  align-items: center;
  gap: calc(6 * var(--dp));
  max-width: calc(240 * var(--dp));
  padding: calc(6 * var(--dp)) calc(10 * var(--dp));
  border-radius: var(--radius-md, 10px);
  background: var(--bg-elevated, #fff);
  border: 1px solid var(--border-color);
  box-shadow: 0 calc(6 * var(--dp)) calc(20 * var(--dp)) rgba(0, 0, 0, 0.18);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  pointer-events: none;
}
.host-app-drag-ghost-icon {
  width: calc(14 * var(--dp));
  height: calc(14 * var(--dp));
  flex: none;
  opacity: 0.7;
}
.host-app-drag-ghost-title {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.host-app-frame {
  position: relative;
  display: flex;
  flex-direction: column;
  width: 100%;
  height: 100%;
  min-height: 0;
}

/* ---- 面板头部 ------------------------------------------------------------

   高度、左右内边距、底色、底部分隔线、宽屏下给窗口控制留的右边距，全部由
   `css/components.css` 的 `.col-left .tab-panel :is(… .list-header …)` 提供。
   这里只补这一行自己的排布——一旦重述几何，窄屏和宽屏就会各长一样。 */
.host-app-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

/* 图标 + 名称。`min-width: 0` 是关键：名字再长也只会被省略号截断，不会把
   右边的窗口控制顶出去。字号与颜色对齐应用中心 / 通知中心的面包屑。 */
.host-app-heading {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

/* 应用自带图标是图片：和左栏按钮同一个 16dp 方块。图片比同尺寸的字形看起来
   小一圈，所以比 14dp 的 lucide 大一号（应用中心列表 32dp / 26dp 是同一个
   比例）。 */
.host-app-heading-icon {
  flex: 0 0 auto;
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  object-fit: contain;
  border-radius: var(--radius-sm);
}

.host-app-heading-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 头部之外的内容区。单独一层，是为了让"页面加载占位"只盖住这一块（见下）。 */
.host-app-body {
  position: relative;
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.host-app-iframe {
  flex: 1;
  width: 100%;
  min-height: 0;
  border: 0;
  background: var(--bg-primary, #fff);
}

/* ---- 等待中的占位 --------------------------------------------------------

   一块骨架色块 + 应用图标当水印，扫光由色块承载（`.skeleton-block` 是全局
   原语，这里只给几何——`--skeleton-radius` 是它自己的变量）。

   色块必须是横向的：渐变是 90deg，太窄就没有行程，扫光会退化成"呼吸"。
   `min()` 让窄屏上不会顶出边界（`100%` 是长度，不与裸数字混用）。 */
.host-app-wait {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: calc(16 * var(--dp));
  padding: calc(24 * var(--dp));
}

/* 盖在 iframe 上：页面加载的那几秒里 iframe 已经在 DOM 里了（不然它不会开始
   加载），所以占位只能叠在它上面，不能在它旁边。它挂在 `.host-app-body` 里，
   所以 `inset: 0` 盖的是内容区，头部照常显示——加载那几秒里用户仍然看得到
   自己打开的是哪个应用。 */
.host-app-wait-cover {
  position: absolute;
  inset: 0;
  z-index: 1;
  background: var(--bg-primary, #fff);
}

.host-app-tile {
  --skeleton-radius: var(--radius-md);
  display: flex;
  align-items: center;
  justify-content: center;
  width: min(calc(300 * var(--dp)), 100%);
  height: calc(190 * var(--dp));
}

/* 图标是水印，不参与动画：笔画只有一两个像素，单独给它做脉冲肉眼看不出来。 */
.host-app-tile-icon {
  width: var(--empty-icon-size);
  height: var(--empty-icon-size);
  color: var(--text-muted);
  opacity: var(--opacity-muted);
  object-fit: contain;
}

.host-app-wait-label {
  margin: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

/* 自定义图标是图片：和字形同一个尺寸位，但要按比例塞进去，不能拉伸。 */
.host-app-empty-icon {
  object-fit: contain;
}

/* 空状态的说明区默认收在 280dp（一句话的宽度）。这里放进来的是一条横幅，
   服务端报错常常带完整地址，280dp 会折成十来行，所以给宽一档。
   `:deep()` 是因为 `.empty-state__desc` 属于共享组件内部，只有从容器这一侧
   够得到它。 */
.host-app-frame :deep(.empty-state__desc) {
  max-width: calc(440 * var(--dp));
}

/* 清单读不起来。它不是空状态（这里确实有东西，只是坏的），所以不用
   `EmptyState`，但居中和字号沿用同一套，不在角落堆两行小字。 */
.host-app-broken {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-4);
  padding: calc(32 * var(--dp)) var(--space-8);
}

</style>
