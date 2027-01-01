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
    <ActionBar class="list-header host-app-header" mode="menu" size="header" v-tip>
      <div class="host-app-heading" data-role="host-app-heading">
        <img
          v-if="app.icon"
          class="host-app-heading-icon"
          :src="app.icon"
          alt=""
          aria-hidden="true"
        />
        <span v-else class="panel-header-icon" aria-hidden="true"><Boxes :size="16" /></span>
        <span class="host-app-heading-name panel-header-title" :title="app.name">{{ app.name }}</span>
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
          - 启动进程的那几秒（页面还没开始取）；
          - 页面取回来、注入进去的那几秒——这一段常常比启动还长，
            因为带后台的应用要等它自己的后端起来；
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
          <button class="fbtn fbtn--lg fbtn-primary" :disabled="busy" @click="onStart">
            {{ t('hostApps.start') }}
          </button>
        </template>
      </EmptyState>

      <!--
        应用页面（同页渲染）。

        它不再是一个隔离的 iframe：应用页面直接挂在这个容器里，和主界面同一个
        文档。这个决定的前提是**做应用的是自己人**——不需要防应用作恶。

        拆掉跨源隔断换来的东西：页面里的请求就是同源请求，SDK 不再需要经父页面
        转交；语音桥、拖拽坐标回传这些"因为跨源才需要"的中间层都不必要了。

        代价（在方案文档里记明了，这里再写一遍免得后来人以为是遗漏）：
        - 一个应用死循环会让主界面一起卡死，刷新才恢复；
        - 一个应用写坏 CSS 可能让整个 ClawBench 白屏；
        - 两个应用往 window 上挂同名东西会互相覆盖；
        - 应用页面能读到主界面的内容与登录态。

        前两条靠 `hosted-apps-dev/AGENTS.md` 的约定 + 下面的错误兜底；将来若要允许装
        别人写的应用，必须先在这里加回隔离。
      -->
      <!--
        应用跑起来之后自己抛的错。

        与上面的 `mountError` 分开：那是"页面根本挂不上"，整块换成错误页是对的；
        这里是"页面在跑，但某次操作炸了"，把应用整个换掉反而更糟。所以只加一条
        横幅，页面照常留着，用户可以重试或继续用别的功能。
      -->
      <div v-if="!mountError && runtimeError" class="host-app-runtime-error">
        <WarningBanner :title="t('hostApps.runtimeErrorTitle')" :text="runtimeError" />
      </div>

      <!--
        页面挂不出来：取不到 HTML、注入时抛错。

        同页渲染之后，应用坏掉的表现是"这一块是空的"——没有任何报错，用户只能猜。
        所以这里必须显式说一句。复用整页提示的形状（与"清单读不起来"同一套），
        因为对用户来说它们是同一件事：这个应用现在打不开。
      -->
      <EmptyState
        v-if="!app.broken && !needsStart && mountError"
        :title="t('hostApps.loadFailed')"
      >
        <template #icon>
          <Boxes class="empty-state__icon" aria-hidden="true" />
        </template>
        <template #desc>
          <WarningBanner :title="t('hostApps.loadFailed')" :text="mountError" />
        </template>
        <template #action>
          <button class="fbtn fbtn--lg" @click="retryFromError">{{ t('hostApps.retry') }}</button>
        </template>
      </EmptyState>

      <!--
        应用页面（同页渲染）。

        切走时**不拆**：面板只是被 `v-show` 藏起来，页面、脚本、输入到一半的
        内容、滚动位置都留着（用户切回来不该像重新打开一次）。页面各自有一份
        window / document 替身，所以两个应用同时活着不会互相覆盖
        （见 `utils/appScope.ts`）。
      -->
      <div
        v-else-if="!app.broken && !needsStart"
        :key="reloadKey"
        ref="frameRef"
        class="host-app-page"
        :data-host-app="app.id"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Boxes } from 'lucide-vue-next'
import type { HostApp } from '@/composables/useHostApps'
import { hostAppURL, isHostAppOpenable, loadHostApps, startHostApp } from '@/composables/useHostApps'
import { scopeAppCss } from '@/utils/styleScope'
import { createAppScope, wrapAppScript, type AppScope } from '@/utils/appScope'
import EmptyState from '@/components/common/EmptyState.vue'
import WarningBanner from '@/components/common/WarningBanner.vue'
import ActionBar from '@/components/common/ActionBar.vue'
import '@/assets/modal-footer-btn.css'
import { localConfig } from '@/composables/useSettingsConfig'
import { useUiScale } from '@/composables/useUiScale'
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
 * # 平台还在替应用做哪几件事（2026-12-10 之后）
 *
 * 页面改同页渲染之后，原来"因为应用没有同源权限，所以必须由父文档代办"的那些事
 * 大多消失了：语音可以直接进同一个文档、拖拽是普通 HTML5 拖拽、宿主环境的 CSS
 * 变量直接就可用。这里只剩三件：
 *
 *   - **把页面取回来并挂进去**：页面由平台从应用目录发出，这里 fetch 之后按节点
 *     注入（不能一把 innerHTML：那样插进去的 <script> 不会执行）。
 *   - **给每个应用一份自己的 `window` / `document`**（`utils/appScope.ts`）：宿主
 *     接口挂在这份替身的 `__clawbenchHostApp` 上，`getElementById` 这类整篇文档的
 *     查询也限定在它自己的容器里。有了它，两个应用的页面才能同时活着——用户切走
 *     再切回来看到的是原来那一份，不是重新加载过的。
 *   - **推宿主环境**：主题、语言、缩放。虽然是同一个文档，应用的 CSS 变量也能用，
 *     但它自己的配色要跟着深浅切换，仍然得知道当前是哪种。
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
  /** 应用请求打开它自己的某个专家的聊天。 */
  (e: 'open-chat', payload: { appId: string; agent: string; text: string }): void
  /** 应用请求用平台的文件查看器打开一个文件。 */
  (e: 'open-file', payload: { path: string }): void
  (e: 'open-workflow', payload: { appId: string; workflow: string }): void
}>()

const { t, locale } = useI18n()
const uiScale = useUiScale()

const busy = ref(false)
/** 这一次启动失败的原因。props 里的 runtime 是打开那一刻的快照，装不下它。 */
const startError = ref<string | null>(null)
/** 起停后换 key 强制重新挂载页面，否则还停在启动前的失败态。 */
const reloadKey = ref(0)
/**
 * 页面挂进去了没有。
 *
 * 从 false 开始：应用在跑的时候这一段也是空白——页面要从应用目录取回来再注入，
 * 不给占位就是一片纯白，用户分不清"在加载"和"没有内容"。
 */
const frameReady = ref(false)
/** 页面挂载失败的原因（取不到 HTML、注入时抛错）。空串表示没问题。 */
const mountError = ref('')
/**
 * 应用跑起来之后自己抛的错。
 *
 * 与 `mountError` 分开：挂载失败整块换成错误页；运行期出错只加一条横幅，页面
 * 照常留着——一次请求失败不该让整个应用消失。
 */
const runtimeError = ref('')
const frameRef = ref<HTMLDivElement | null>(null)
/** 已注入到这个容器里的脚本与样式，卸载时一并清掉。 */
let injectedNodes: HTMLElement[] = []
/**
 * 这个应用页面自己的 `window` / `document` 替身。
 *
 * 应用页面**切走不拆**（见下面 `watch(props.active)`），所以两个应用的页面会同时
 * 活着。它们撞的是 `window.clawbench` / `__clawbenchHostApp` 那几个全局名字，
 * 以及整篇文档的 `getElementById`、`document.addEventListener('paste')`——替身
 * 把这些都关进本应用的容器里（见 `utils/appScope.ts`）。
 */
let scope: AppScope | null = null
/**
 * 这一次打开是否已经自动启动过。
 *
 * 一次打开只试一次：失败后停手，等用户自己去点按钮，或者切走再切回来（那算
 * 新的一次打开）。不做自动重试——起不来的应用会变成不停地起、不停地弹同一个错。
 */
let autoStarted = false
/**
 * 这一次打开里是否已经因为收到 `app is not running` 自动重试过一次。
 *
 * 一次打开只自动救一次：救完页面又收到同样的错，说明应用起不来或者又被停了，
 * 再自己起就会变成不停重启的死循环。此时把原因摆出来，让用户点重试（重试会
 * 重新允许下一次自动救援）。
 */
let recoverAttempted = false
/**
 * 上一次自动救援的时间。与 `recoverAttempted` 一起构成"同一波故障只救一次"：
 * 短时间内又收到 `app is not running` 说明救不活，直接给重试入口；隔了很久
 * 再次发生（例如又闲置回收了一次）算新的一波，允许再自动救一次。
 */
let lastNotRunningAt = 0
const RECOVER_COOLDOWN_MS = 30_000
/** 正在因为 `app is not running` 自动拉起应用并重新加载页面。 */
const recovering = ref(false)

const src = computed(() => hostAppURL(props.app))
/** 应用样式的作用域：容器自己。见 utils/styleScope.ts。 */
const styleScope = computed(() => `.host-app-page[data-host-app="${props.app.id}"]`)
const needsStart = computed(() => props.app.kind === 'hosted' && !isHostAppOpenable(props.app))

/**
 * 正在起：自己刚发起的启动，或服务端说它已经在起（别处点的、上一次没结束）。
 *
 * 两种都要显示"正在启动"，不能因为本地没在等就画一个"没有在运行 + 启动按钮"——
 * 用户点下去只会得到一句"它已经在起了"。
 */
const starting = computed(() => busy.value || recovering.value || props.app.runtime.state === 'starting')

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
  if (recovering.value) return t('hostApps.starting')
  return frameReady.value ? '' : t('common.loading')
})

/** 打开即起：只在页签是当前页、应用确实没在跑、这一次还没试过的时候动手。 */
async function maybeAutoStart(): Promise<void> {
  if (autoStarted || busy.value || recovering.value || recoverAttempted || !props.active || !needsStart.value) return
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
 * 应用页面里的请求收到了转发层的 409 `app is not running`。
 *
 * 这是"前端清单以为它在跑、后台其实已经被闲置回收"的那条路。第一次自动拉起
 * 并重新加载页面；第二次还发生就停手，换成带重试按钮的失败页，避免死循环。
 */
async function onNotRunning(): Promise<void> {
  if (props.app.kind !== 'hosted') return
  if (busy.value || recovering.value) return
  const now = Date.now()
  if (recoverAttempted && now - lastNotRunningAt < RECOVER_COOLDOWN_MS) {
    mountError.value = t('hostApps.notRunning')
    return
  }
  recoverAttempted = true
  lastNotRunningAt = now
  await recoverByStart()
}

/** 自动拉起一次应用，成功后重新挂载页面，让应用从头取数。 */
async function recoverByStart(): Promise<void> {
  if (busy.value || recovering.value) return
  recovering.value = true
  startError.value = null
  mountError.value = ''
  runtimeError.value = ''
  try {
    const { runtime, error } = await startHostApp(props.app.id)
    if (runtime?.state === 'running') {
      emit('runtime-changed')
      reloadKey.value++
      return
    }
    const reason = error || runtime?.lastError || t('hostApps.notRunning')
    startError.value = reason
    mountError.value = reason
    if (runtime) emit('runtime-changed')
  } finally {
    recovering.value = false
  }
}

/**
 * 应用请求"把这段文字放进聊天输入框"。
 *
 * 应用调完 `/invoke` 的 `chat.inject` 之后，把返回的文字原样交给宿主——它自己不
 * 知道待发送区在哪，也不该知道。
 *
 * 同页运行之后这条不再经 postMessage：SDK 的 `notifyHost('injectChat', …)` 直接
 * 调用 `installHostBridge` 挂在 window 上的回调。**没有窗口身份可校验了，也不
 * 需要**——每个应用页面独占一个容器，注入脚本时把 appId 作为闭包变量传进去，
 * 一个应用因此调不到另一个应用的回调。附件路径仍然要在这里再挡一次（见
 * `normalizeInjectFiles`）：应用不能把项目里的任意文件塞进待发送区。
 */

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

/** 把当前上下文推给页面；应用脚本还没执行时什么也不做。 */
function postContext(): void {
  // 同页之后不再走 postMessage：SDK 把接收入口挂在它自己那份 window.clawbench 上。
  // 应用脚本可能还没执行，所以拿不到就跳过——脚本装好 SDK 时会再推一次
  // （见 createAppScope 的 onSdkAssigned）。
  const api = scope?.sdk() as { __hostSetContext?: (c: unknown) => void } | undefined
  api?.__hostSetContext?.(hostAppContext.value)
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
  const api = scope?.sdk() as { __hostDataChanged?: () => void } | undefined
  api?.__hostDataChanged?.()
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

/**
 * 宿主交给应用页面的接口：SDK 里的 `notifyHost` 会调这里。
 *
 * 同页之后不再需要"按窗口身份认人"——没有第二个窗口了。取而代之的是**每个
 * 应用页面独占一份 window 替身**（见 `utils/appScope.ts`），这份接口装在替身的
 * `__clawbenchHostApp` 上，所以一个应用调不到另一个应用的回调。
 */
function buildHostBridge(appId: string): Record<string, unknown> {
  return {
    dataChanged: () => onAppDataChanged(),
    // SDK 收到转发层 409 `app is not running` 时调这里。
    notRunning: () => { void onNotRunning() },
    injectChat: (payload: { text?: string; files?: unknown }) => {
      const text = typeof payload?.text === 'string' ? payload.text : ''
      const files = normalizeInjectFiles(payload?.files)
      if (!text.trim() && !files.length) return
      emitInjectChat(text, files)
    },
    // 应用页面请求打开自己的某个专家。只带应用 id + 清单里的 key 或平台
    // agent id；真正的归属校验在 App.vue（它能看到完整的专家列表）。
    openChat: (payload: { agent?: string; text?: string }) => {
      const agent = typeof payload?.agent === 'string' ? payload.agent : ''
      if (!agent) return
      emit('open-chat', {
        appId,
        agent,
        text: typeof payload?.text === 'string' ? payload.text : '',
      })
    },
    // 拖拽：同页之后主界面直接读 dataTransfer，这两条只是为了让旧写法不报错。
    dragItem: (payload: { item?: Record<string, unknown> }) => {
      setPendingItemDrag(useAppScopedItem(itemEntryFromPayload(payload?.item), appId))
    },
    dragItemEnd: () => setPendingItemDrag(null),
    // 应用页面请求打开它自带的某个流程（只读画布）。归属校验在 App.vue。
    openWorkflow: (payload: { workflow?: string }) => {
      const workflow = typeof payload?.workflow === 'string' ? payload.workflow : ''
      if (!workflow) return
      emit('open-workflow', { appId, workflow })
    },
    // 应用请求"用平台查看器打开这个文件"。
    //
    // 与 openChat 同一条路子：真正能打开什么由主界面决定（它持有项目路径、
    // 查看器与返回目标）。这里只把载荷收成"一个非空字符串路径"，别的形态一律
    // 丢掉——应用是外来代码，不该让一个对象/数组一路流到导航层。
    openFile: (payload: { path?: unknown }) => {
      const path = typeof payload?.path === 'string' ? payload.path : ''
      if (!path.trim()) return
      emit('open-file', { path })
    },
  }
}


/** 把应用要注入的文字与图片交给界面（App.vue 接 `inject-chat`）。 */
function emitInjectChat(text: string, files: string[]): void {
  emit('inject-chat', { text, files })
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


/**
 * 这个错误是不是本应用的页面抛的。
 *
 * 同页渲染之后，应用脚本的未捕获错误会冒到 window 上，和主界面自己的错误混在
 * 一起。只能靠 `filename`（出错脚本的地址）区分：外链脚本的地址在
 * `/api/apps/<id>/` 下面，主界面的脚本不在。
 *
 * 内联脚本的 `filename` 是当前文档地址，归因不出来——这类错误跳过，不误报成
 * 应用的问题。
 */
function isOwnAppError(filename: string): boolean {
  if (!filename) return false
  return filename.includes(`/api/apps/${encodeURIComponent(props.app.id)}/`)
}

/** 应用脚本运行期抛的错：记下来，给用户一句提示。 */
function onWindowError(ev: ErrorEvent): void {
  if (!isOwnAppError(ev.filename)) return
  runtimeError.value = ev.message || t('hostApps.opFailedGeneric')
}

onMounted(() => {
  window.addEventListener('clawbench-theme-change', onThemeChange)
  window.addEventListener('error', onWindowError)
  // 冷启动恢复出来的页签、以及第一次点开：先刷新运行态（清单可能还是回收前
  // 的 running），再按真实状态决定要不要起。
  if (props.active && props.app.kind === 'hosted') void loadHostApps()
  void maybeAutoStart()
})

onBeforeUnmount(() => {
  window.removeEventListener('clawbench-theme-change', onThemeChange)
  window.removeEventListener('error', onWindowError)
  // 同页渲染：样式挂在文档 head 上，不随组件一起消失，必须自己收。
  clearInjectedNodes()
  scope?.release()
  scope = null
})

/**
 * 取一段资源的文本：`<style>` 直接读，`<link href>` / `<script src>` 先按页面
 * 地址解析再取。
 *
 * 取不到返回 null——调用方保留原节点，宁可少一层作用域，也不要让它完全失效。
 * 相对地址必须基于**应用页面**解析（`/api/apps/<id>/ui/`），基于主文档会指到
 * 平台根目录。
 */
async function readAssetText(node: HTMLElement, pageUrl: string): Promise<string | null> {
  if (node.tagName === 'STYLE') return node.textContent ?? ''
  const ref = node.getAttribute('href') || node.getAttribute('src')
  if (!ref) return null
  try {
    const url = new URL(ref, new URL(pageUrl, location.href)).href
    const res = await fetch(url, { credentials: 'same-origin' })
    if (!res.ok) return null
    return await res.text()
  } catch {
    return null
  }
}

/**
 * 把应用页面挂到容器里。
 *
 * 步骤：取回页面 HTML → 清掉上一次注入的节点 → 装宿主接口 → 按顺序插入
 * 样式与脚本 → 把宿主环境推给它。
 *
 * 为什么不用 `innerHTML` 一把塞进去：那样塞进来的 `<script>` **不会执行**
 * （HTML 规范如此），而应用页面全靠脚本动起来。所以这里逐个建节点。
 *
 * 出错要兜住：同页运行之后，应用抛出的错误会冒到主界面。这里至少保证
 * "这个应用打不开"这件事有话说，而不是整块白掉。
 */
async function mountAppPage(): Promise<void> {
  const container = frameRef.value
  if (!container) return

  clearInjectedNodes()
  container.replaceChildren()
  frameReady.value = false
  // 重新挂载等于重新开始：上一次的运行期错误不再成立。
  runtimeError.value = ''

  // 只在这里赋值一次：下面的 catch 会 return，所以离开 try 时一定有值。
  let html: string
  try {
    const res = await fetch(src.value, { credentials: 'same-origin' })
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    html = await res.text()
  } catch (err) {
    mountError.value = err instanceof Error ? err.message : String(err)
    return
  }

  mountError.value = ''
  try {
    const doc = new DOMParser().parseFromString(html, 'text/html')
    // 页面被注入主文档，location 是主界面的地址，SDK 解析不出应用 id。
    // 这里在它执行之前告诉它——SDK 的 appBase 优先读自己那份 window 上的这个字段。
    //
    // 每挂一次换一份新的替身：容器元素是 `:key="reloadKey"` 重建的，旧的页面
    // 连同它的 `document` 查询边界一起作废了，替身必须指向新的容器。
    scope?.release()
    scope = createAppScope({
      appId: props.app.id,
      container,
      host: buildHostBridge(props.app.id),
      // 页面脚本可能比挂载完成晚（外链脚本走浏览器加载那条路）：SDK 一装上就
      // 把当前环境推给它，否则那个应用的主题/语言会停在默认值上。
      onSdkAssigned: () => postContext(),
    })

    // 样式：**先加作用域再注入**。同页渲染下应用样式直接进主界面 head，
    // 不限定就会改到整个 ClawBench（一句 body{} 就能改掉全站字体和背景）。
    for (const node of Array.from(doc.querySelectorAll('style, link[rel="stylesheet"]'))) {
      const cssText = await readAssetText(node as HTMLElement, src.value)
      if (cssText === null) {
        // 取不到（跨域 / 404）：保留原 link，样式照旧生效，只是没法加作用域。
        const el = node.cloneNode(true) as HTMLElement
        document.head.appendChild(el)
        injectedNodes.push(el)
        continue
      }
      const el = document.createElement('style')
      el.textContent = scopeAppCss(cssText, {
        scope: styleScope.value,
        keyframesPrefix: `${props.app.id}-`,
      })
      document.head.appendChild(el)
      injectedNodes.push(el)
    }

    // 正文：只搬 body 里的元素，脚本单独处理。
    for (const node of Array.from(doc.body.children)) {
      if (node.tagName === 'SCRIPT') continue
      container.appendChild(document.importNode(node, true))
    }

    // 脚本：重建节点才会执行。**head 里的也要跑**——很多人习惯把 `<script defer>`
    // 放 head，只搬 body 会让这类页面静默不工作。顺序按文档顺序：head 先、body 后，
    // 且都在正文节点插入之后执行（脚本要能拿到 DOM）。
    const scripts = [
      ...Array.from(doc.head.querySelectorAll('script')),
      ...Array.from(doc.body.querySelectorAll('script')),
    ]
    for (const old of scripts) {
      await runScript(old as HTMLScriptElement, container, src.value)
    }

    frameReady.value = true
    postContext()
  } catch (err) {
    mountError.value = err instanceof Error ? err.message : String(err)
  }
}

/** 执行一个页面里的 `<script>`。内联与外链都包函数作用域——见下。 */
async function runScript(old: HTMLScriptElement, container: HTMLElement, pageUrl: string): Promise<void> {
  const srcUrl = old.getAttribute('src')
  const isModule = (old.getAttribute('type') || '').toLowerCase() === 'module'

  const el = document.createElement('script')
  const text = srcUrl ? await readAssetText(old, pageUrl) : (old.textContent ?? '')

  if (text === null) {
    // 取不到文本（跨域 / 404）：只能保留 src，浏览器自己加载。这是唯一漏掉的
    // 场景——脚本会在异步加载后执行，平台推送 context 可能跑在它前面（SDK 装好
    // 时 createAppScope 的 onSdkAssigned 会补推一次）。
    el.setAttribute('src', srcUrl ?? '')
    for (const attr of Array.from(old.attributes)) {
      if (attr.name.toLowerCase() !== 'src') el.setAttribute(attr.name, attr.value)
    }
    injectedNodes.push(el)
    return new Promise<void>((resolve) => {
      el.addEventListener('load', () => resolve(), { once: true })
      el.addEventListener('error', () => resolve(), { once: true })
      container.appendChild(el)
    })
  }

  // 只复制非 src 属性，内容改成**内联执行**：内联普通脚本是同步的，平台推送
  // context 一定跑在脚本之后。保留 src 会变成异步加载，推送可能跑在前面——
  // 待办的主题就是这么丢的。
  for (const attr of Array.from(old.attributes)) {
    if (attr.name.toLowerCase() !== 'src') el.setAttribute(attr.name, attr.value)
  }
  // 包一层函数作用域 + 换上这个应用自己的 window / document：
  //   - 函数作用域让顶层 `const` / `let` 重复执行不报"已声明"；
  //   - 替身让两个应用的页面能同时活着（见 utils/appScope.ts）。
  // 模块脚本自带作用域、不能包函数，改成在顶部用同名常量遮蔽全局名字。
  el.textContent = wrapAppScript(text, scope?.token ?? '', isModule)
  injectedNodes.push(el)
  container.appendChild(el)
}

/** 清掉上一次注入到文档里的节点（样式挂在 head 上，不随容器一起消失）。 */
function clearInjectedNodes(): void {
  for (const node of injectedNodes) node.remove()
  injectedNodes = []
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

// 切到别处再回来：**不重建页面**。
//
// 页面切走时留在原地（面板只是被藏起来），所以切回来看到的还是原来那一份——
// 输入到一半的内容、滚动位置、筛选状态都在。以前这里会 `reloadKey++` 强制重挂，
// 用户切一下页签再回来应用就像刚打开，这正是被反馈的那个毛病。
//
// 只有一种情况要动手：应用在后台被停掉/闲置回收了（`needsStart`），那它现在
// 打不开，得再起一次（一次打开只自动试一次，见 maybeAutoStart）。
watch(
  () => props.active,
  (nowActive) => {
    if (!nowActive) {
      autoStarted = false
      recoverAttempted = false
      return
    }
    // 切回应用时重拉清单：闲置回收停掉应用后前端那份状态是旧的。
    if (props.app.kind === 'hosted') void loadHostApps()
    if (needsStart.value) void maybeAutoStart()
  },
)

// 清单刷新后运行态可能从 running 变成 stopped（闲置回收）：这时才轮到自动拉起。
watch(needsStart, (needs) => {
  if (needs && props.active) void maybeAutoStart()
})

// 运行态变成 running（例如点页签时 App.vue 已经帮它拉起）：错误页该收起，
// 页面重新挂载一次，而不是把用户留在"打不开"上。
watch(
  () => props.app.runtime.state,
  (state) => {
    if (state !== 'running' || !props.active || !mountError.value) return
    mountError.value = ''
    runtimeError.value = ''
    reloadKey.value++
  },
)

// 换 key 就是重新挂载：新页面从零开始加载，占位块要跟着回来。
/**
 * 容器出现、以及每次重建时，把页面挂进去。
 *
 * 用 `flush: 'post'`：要等 DOM 真的把容器渲染出来，否则 `frameRef` 还是 null。
 *
 * 容器只在"坏了 / 还没启动"时不在（页面被卸载是因为那两种状态，不是因为切走）：
 * 那时候要把注入到 head 的样式收回来——同页渲染下它们不随组件消失，攒着会一直
 * 命中文档。全局名字不用管了：每个应用有自己的替身，删不删都不影响别人。
 */
watch(
  [frameRef, reloadKey, needsStart, () => props.app.broken],
  () => {
    if (!frameRef.value) {
      clearInjectedNodes()
      // 容器没了（应用被停掉 / 闲置回收 / 清单坏了）：它那份 window 替身也一起收掉，
      // 别让注册表里留一条指向已卸载容器的记录。
      scope?.release()
      scope = null
      return
    }
    if (props.app.broken || needsStart.value) return
    void mountAppPage()
  },
  { immediate: true, flush: 'post' },
)

watch(reloadKey, () => {
  frameReady.value = false
})

/**
 * 失败页上点"重试"：清掉错误并重新挂载页面。带后台的应用先确认/拉起它，
 * 否则重挂一次页面还是只会撞上同一个 409。
 */
async function retryFromError(): Promise<void> {
  mountError.value = ''
  runtimeError.value = ''
  recoverAttempted = false
  if (props.app.kind === 'hosted') {
    await recoverByStart()
    return
  }
  reloadKey.value++
}

defineExpose({
  // 重新加载就是重新开始：上一次的运行期错误不该跟着带过来。
  reload: () => { runtimeError.value = ''; reloadKey.value++ },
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

/* 应用自带图标是图片：和所有页签的页头标识同一枚圆形淡底徽章——26dp 圆底、
   16dp 图片（比同页其它 14dp 的工具图标大一圈），和 `panel-header-icon` 的
   几何一致。 */
.host-app-heading-icon {
  flex: 0 0 auto;
  /* Same circular accent tile as every other tab's header glyph
     (`panel-header-icon`): 26dp tile, 16dp picture inside. */
  box-sizing: border-box;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: calc(5 * var(--dp));
  object-fit: contain;
  border-radius: 50%;
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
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

/* 应用运行期出错的横幅：不占满，也不把页面挤走。 */
.host-app-runtime-error {
  flex: none;
  padding: calc(8 * var(--dp)) calc(12 * var(--dp)) 0;
}

/* 应用页面（同页渲染，不再是 iframe）。
   几何与旧的 iframe 一致：撑满内容区、自己承担滚动。少了 `flex: 1` 它会塌成
   内容高度，页面里任何 `height: 100%` 都跟着失效；少了 `overflow: auto`，
   页面比内容区高时会顶出面板。 */
.host-app-page {
  flex: 1;
  width: 100%;
  min-height: 0;
  overflow: auto;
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

/* 盖在应用页面之上：页面加载的那几秒里容器已经在 DOM 里了（不然它不会开始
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
