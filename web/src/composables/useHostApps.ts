import { computed, ref } from 'vue'
import { apiDelete, apiGet, apiPatch, apiPost, apiPostForm } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { invalidateRenderers } from '@/utils/renderers'

const TAG = 'HostApps'

/**
 * 平台托管的应用（`internal/apphost`）。
 *
 * # 为什么单独一层，不并进 dockPluginRuntime
 *
 * 页签插件是**编译期**枚举的：构建时用 glob 扫 `plugins` 目录下的 plugin.ts，
 * 加一个页签等于改代码、重编、发版。应用是**运行期**数据：用户在数据目录里
 * 放一个 manifest 就多一个，删掉就少一个。两者的来源、生命周期、失败方式都
 * 不同，并进同一份清单会让"哪些是固定的、哪些是装上去的"再也没法回答。
 *
 * 所以这里只做一件事：把服务端 `/api/apps` 的结果变成"可以挂在左栏的条目"，
 * App.vue 再把它们和编译期页签拼在一起渲染。
 *
 * # 一个应用一个 iframe，但不给同源
 *
 * 应用页面走平台转发（`/api/apps/<id>/` 前缀），iframe 上**没有**
 * `allow-same-origin`：有它，页面就和主站同源，能读登录态、能发任意请求——
 * 正是"应用不可信"要挡的东西。代价是页面里拿不到 cookie，所以它的调用必须
 * 走 `/invoke` 由平台代发。
 */

/** 应用形态。与 `internal/apphost.Kind` 对齐。 */
export type HostAppKind = 'hosted' | 'frontend'

/** 服务端 `RuntimeView` 的前端形状。 */
export interface HostAppRuntime {
  appId: string
  state: 'stopped' | 'starting' | 'running' | 'failed'
  port?: number
  pid?: number
  startedAt?: number
  lastError?: string
}

/**
 * 服务端 `appEntry` 的前端形状。
 *
 * 读不起来的应用**也在这个数组里**，只是 `broken` 有值、`kind` 为空。服务端
 * 刻意不把它们藏到另一个字段：用户最需要知道的就是"我装了一个但它坏了、坏在
 * 哪"，分开两处只会让界面漏掉一种。
 */
export interface HostApp {
  id: string
  name: string
  description?: string
  /** 坏应用为空串。 */
  kind: HostAppKind | ''
  /** 应用自己的版本号；空串表示清单没写。 */
  version?: string
  runtime: HostAppRuntime
  capabilities: string[]
  /** 非空表示清单读不起来，内容是原因。 */
  broken?: string
  /** 应用自定义图标（data URL）。没配就是空，界面退回默认图标。 */
  icon?: string
  /** 卡片专用应用：只在聊天里出现，不进左栏。 */
  hidden?: boolean
  /**
   * 这个应用带的 MCP 服务摘要。
   *
   * 服务定义本身不在 config.yaml 里（应用目录是唯一来源），所以设置页只能
   * 从这里知道"哪些 MCP 来自哪个应用"。只有名字和传输方式——command/url/env
   * 可能带凭证，服务端不下发。
   */
  mcp?: Array<{ name: string; transport: string }>
  /**
   * Agents this app provides. The app center shows them so a user can see what
   * installing the app adds; the actual agents live in the agents table.
   */
  agents?: Array<{ id: string; agentId: string; name: string; description?: string; avatar?: string; welcome?: string }>
  /** Workflows the app ships: read-only, appear in the workflow list after install. */
  workflows?: Array<{ id: string; workflowId: string; name: string; description?: string }>
  /** Union of the tool grants the app's agents request (fs.read / fs.write / exec). */
  agentTools?: string[]
}

/** 读不起来的应用。它就是 `HostApp` 里 `broken` 有值的那些。 */
export type BrokenHostApp = HostApp & { broken: string }

const apps = ref<HostApp[]>([])
const broken = ref<BrokenHostApp[]>([])
const loaded = ref(false)
const loading = ref(false)
const lastError = ref<string | null>(null)
/**
 * 应用目录本身（服务器上的路径）。
 *
 * 设置页要把这个路径显示给用户：手动把目录放进去是最后一条安装路径，也是最
 * 不需要信任任何上传逻辑的那条。它不在前端算——数据目录可以自定，只有服务端
 * 知道它现在在哪。
 */
const appsDir = ref('')

/**
 * 哪些应用不在左栏显示。
 *
 * 这是**这台设备上的偏好**，不是应用自身的属性：同一个应用在手机上可以收起来，
 * 在电脑上仍然显示。所以它存在 localStorage，不写服务端，也不随项目切换重置。
 */
const HOST_APPS_HIDDEN_KEY = 'clawbench-hostapps-hidden'

function readHiddenAppIds(): string[] {
  try {
    const raw = localStorage.getItem(HOST_APPS_HIDDEN_KEY)
    const parsed: unknown = raw ? JSON.parse(raw) : []
    return Array.isArray(parsed) ? parsed.filter((x): x is string => typeof x === 'string') : []
  } catch {
    // 存储被禁用或内容坏了：当成"都显示"，而不是让整块界面炸掉。
    return []
  }
}

const hiddenAppIds = ref<string[]>(readHiddenAppIds())

/** 这个应用现在是否被用户收进了"不显示"。 */
export function isHostAppHidden(id: string): boolean {
  return hiddenAppIds.value.includes(id)
}

/** 显示/隐藏一个应用。隐藏只影响左栏入口，应用本身仍然装着、还能从这里管理。 */
export function setHostAppHidden(id: string, hidden: boolean): void {
  const next = hidden ? [...new Set([...hiddenAppIds.value, id])] : hiddenAppIds.value.filter((x) => x !== id)
  hiddenAppIds.value = next
  try {
    localStorage.setItem(HOST_APPS_HIDDEN_KEY, JSON.stringify(next))
  } catch {
    // 存不了就只在本次会话生效；不值得为此弹错误。
  }
}
/**
 * 正在进行的那一次拉取。
 *
 * 并发调用共享它，而不是第二个直接 return：直接 return 时，调用方拿到的
 * Promise 会**先于**数据落地就 resolve，界面刷新看不见变化；更糟的是只要
 * 有一次请求挂住（断网、服务端不响应），后续每次 reload 都变成 no-op，
 * 左栏从此永远空着。
 */
let inFlight: Promise<void> | null = null

/**
 * 拉一次应用清单。
 *
 * 失败不抛出：应用装不上不该让整块界面炸掉，`lastError` 让调用方决定是否
 * 显示一行提示。这与服务端"一个坏应用不拖垮整台服务器"是同一条原则。
 */
export function loadHostApps(): Promise<void> {
  if (inFlight) return inFlight
  inFlight = (async () => {
    loading.value = true
    try {
      const data = await apiGet<{ apps?: HostApp[]; appsDir?: string }>('/api/apps')
      const all = data.apps ?? []
      appsDir.value = data.appsDir ?? ''
      // 好坏分开是给界面用的，但来源只有一个数组——分开存是为了渲染时不必每次
      // 再过滤一遍，不是为了给它们两个来源。
      apps.value = all.filter((a) => !a.broken)
      broken.value = all.filter((a): a is BrokenHostApp => !!a.broken)
      lastError.value = null
      loaded.value = true
      // Renderer declarations live in the same manifests; a newly installed or
      // removed app must be visible without a page reload.
      invalidateRenderers()
    } catch (err) {
      lastError.value = err instanceof Error ? err.message : String(err)
      appLog.w(TAG, `load failed: ${lastError.value}`)
    } finally {
      loading.value = false
      inFlight = null
    }
  })()
  return inFlight
}

/**
 * 起停的结果：成功时给运行态，失败时给原因（两者必有一个）。
 *
 * 原因**随结果返回**而不是只写进模块级 `lastError`：调用方是 `await` 之后立刻
 * 拼 toast 的，模块级状态可能已经被另一次操作覆盖。
 */
export interface HostAppOpResult {
  runtime: HostAppRuntime | null
  error: string | null
}

/** 显式启动一个带后台的应用。纯前端形态会被服务端 400 拒绝。 */
export async function startHostApp(id: string): Promise<HostAppOpResult> {
  return await postRuntime(`/api/apps/${encodeURIComponent(id)}/start`)
}

/**
 * 点开/点击应用页签时确认它真的在跑：先问服务端要一份最新运行态（前端清单
 * 不会自动刷新，闲置回收停掉应用后这里可能还写着 running），没在跑就拉起。
 *
 * 启动是幂等的：已经在跑时服务端直接返回当前运行态。
 */
export async function ensureHostAppRunning(id: string): Promise<HostAppOpResult> {
  const app = apps.value.find((a) => a.id === id)
  if (!app || app.kind !== 'hosted') return { runtime: null, error: null }
  try {
    const fresh = await apiGet<HostAppRuntime>(`/api/apps/${encodeURIComponent(id)}/status`)
    applyRuntime(fresh)
    if (fresh.state === 'running' || fresh.state === 'starting') {
      return { runtime: fresh, error: null }
    }
  } catch (err) {
    // 查不到状态时继续走启动，让启动接口给出真正的原因。
    appLog.w(TAG, `GET /api/apps/${id}/status failed: ${err instanceof Error ? err.message : String(err)}`)
  }
  return await startHostApp(id)
}

/** 显式停止一个带后台的应用。 */
export async function stopHostApp(id: string): Promise<HostAppOpResult> {
  return await postRuntime(`/api/apps/${encodeURIComponent(id)}/stop`)
}

/**
 * 起停请求的共享体。
 *
 * 失败原因除了写进 `lastError`（给整块界面用），还**原样返回**给调用方：
 * `lastError` 是响应式值，调用方在 `await` 之后读到的可能已经是下一次操作
 * 覆盖过的内容，靠它拼 toast 文案并不可靠。
 */
async function postRuntime(url: string): Promise<HostAppOpResult> {
  try {
    const runtime = await apiPost<HostAppRuntime>(url, {})
    applyRuntime(runtime)
    lastError.value = null
    return { runtime, error: null }
  } catch (err) {
    // 调用方（管理面板）据此弹 toast：只返回 null 的话，用户点了按钮什么都没发生，
    // 会以为按钮坏了。
    const message = err instanceof Error ? err.message : String(err)
    lastError.value = message
    appLog.w(TAG, `POST ${url} failed: ${message}`)
    return { runtime: null, error: message }
  }
}

/** 把一次起停/状态的结果写回列表，避免整表重拉。 */
function applyRuntime(runtime: HostAppRuntime): void {
  apps.value = apps.value.map((a) => (a.id === runtime.appId ? { ...a, runtime } : a))
}

/**
 * 应用页面的地址。走平台转发，浏览器永远不直连应用端口。
 *
 * 两种形态的页面**不是同一个地址**：
 *
 *   - 纯前端：页面在平台这边，走 `/ui/`，由平台从应用目录里读文件发出去；
 *   - 带后台：页面在应用自己的进程里，走 `/`，整段转发过去。
 *
 * 以前两种都拼 `/ui/`，带后台的一律 400（`app is not a frontend app`）——
 * 用户看到的是"装好了、启动了，点进去什么都没有"。
 */
export function hostAppURL(app: Pick<HostApp, 'id' | 'kind'>): string {
  // 页面一律走 /ui/，由平台从应用目录发出——**有没有后端都一样**。
  //
  // 过去带后台的应用在这里拼 `/`，页面由它自己的进程发。那条分叉让"页面从
  // 哪来"随形态变化，于是写页面的人必须先知道自己是哪种。现在进程只提供
  // 接口，页面统一由平台发。
  //
  // kind 参数保留：坏的清单里 kind 可能是空串，调用方仍然要按 id 拼地址。
  return `/api/apps/${encodeURIComponent(app.id)}/ui/`
}

/**
 * 这个应用现在能不能打开。
 *
 * 带后台的应用必须处于 running——转发层对未启动的应用直接 409，先让用户点
 * "启动"比让他看见一个 409 页面好。纯前端应用没有进程，永远可打开。
 */
export function isHostAppOpenable(app: HostApp): boolean {
  return app.kind === 'frontend' || app.runtime.state === 'running'
}

/** 左栏条目的稳定 id。加前缀，避免和编译期页签撞名。 */
export function hostAppTabId(id: string): string {
  return `app:${id}`
}

/** 从左栏条目 id 还原应用 id；不是应用条目时返回 null。 */
export function hostAppIdFromTabId(tabId: string): string | null {
  return tabId.startsWith('app:') ? tabId.slice('app:'.length) : null
}

/** 只读视图，给渲染层用。 */
export function useHostApps() {
  return {
    apps: computed(() => apps.value),
    broken: computed(() => broken.value),
    loaded: computed(() => loaded.value),
    loading: computed(() => loading.value),
    lastError: computed(() => lastError.value),
    appsDir: computed(() => appsDir.value),
    hidden: computed(() => hiddenAppIds.value),
    isHidden: isHostAppHidden,
    setHidden: setHostAppHidden,
    reload: loadHostApps,
  }
}

/** 清空模块级状态。切项目时必须调用：应用清单随服务端当前项目变化。 */
export function resetHostApps(): void {
  apps.value = []
  broken.value = []
  loaded.value = false
  loading.value = false
  lastError.value = null
  inFlight = null
}

/**
 * 删掉一个应用。服务端会先停进程再删目录，所以这里不用先 stop。
 *
 * 成功后本地也移掉那一行，不再整表重拉：重拉会让用户看到一个短暂的"还在"，
 * 而这次操作的语义就是"它没了"。
 */
export async function deleteHostApp(id: string): Promise<{ ok: boolean; error: string | null }> {
  try {
    await apiDelete(`/api/apps/${encodeURIComponent(id)}`)
    apps.value = apps.value.filter((a) => a.id !== id)
    broken.value = broken.value.filter((a) => a.id !== id)
    lastError.value = null
    return { ok: true, error: null }
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    lastError.value = message
    appLog.w(TAG, `DELETE /api/apps/${id} failed: ${message}`)
    return { ok: false, error: message }
  }
}

/**
 * 安装的结果。
 *
 * 失败原因随结果返回而不是只写进模块级 `lastError`：调用方是 `await` 之后立刻
 * 拼提示的，模块级状态可能已经被另一次操作覆盖（与起停同一套理由）。
 */
export interface HostAppInstallResult {
  ok: boolean
  error: string | null
  /** 成功时才有：应用 id 与显示名。 */
  id?: string
  name?: string
  /** 成功时为 true 表示覆盖了同名应用（等于升级）。 */
  replaced?: boolean
}

/**
 * 上传一个 zip 安装应用。
 *
 * 服务端会把包里的顶层目录抹平（打包工具都会多套一层），所以用户直接把下载
 * 下来的压缩包传上来就行，不用先解压再挑目录。
 */
export async function installHostAppFromArchive(file: File): Promise<HostAppInstallResult> {
  const form = new FormData()
  form.append('file', file)
  try {
    const res = await apiPostForm<{ id: string; name: string; replaced?: boolean }>('/api/apps/_install', form)
    await loadHostApps()
    return { ok: true, error: null, id: res.id, name: res.name, replaced: !!res.replaced }
  } catch (err) {
    return { ok: false, error: installErrorText(err) }
  }
}

/** 把安装失败变成一个能显示的原因。 */
function installErrorText(err: unknown): string {
  const message = err instanceof Error ? err.message : String(err)
  appLog.w(TAG, `install failed: ${message}`)
  return message
}

/** 应用当前状态的短标签，给左栏和列表共用。坏应用优先报坏。 */
export function hostAppStatusLabel(app: HostApp): string {
  if (app.broken) return 'broken'
  if (app.kind === 'frontend') return 'frontend'
  return app.runtime.state
}

/**
 * 详情页的形状：`appEntry` 的字段 + 清单原文 + 目录/logPath。
 *
 * 与 `HostApp` 分开而不是"在原类型上多几个可选字段"：列表接口不返回这些（它会
 * 被轮询），把它们挂到 HostApp 上会让读代码的人以为列表里也有。
 */
/** 应用详情里的一张聊天卡片。字段与后端 appDetail.Cards 对齐。 */
export interface HostAppCard {
  tag: string
  title?: string
  /** 模块加载失败时显示的纯文本模板，{{name}} 会被属性值替换。 */
  fallback?: string
  /** 数据来源：卡片只带 id 时，平台按它去读。 */
  dataSource?: string
  /** 带后台应用的按 id 取数路径。 */
  readPath?: string
  /** 卡片模块文件，默认 card.js。 */
  entry?: string
  icon?: string
  idField?: string
  /** 模块文件的修改时间，用于给预览的模块 URL 换缓存。 */
  version?: string
  attributes?: Array<{ name: string; required?: boolean; type?: string }>
  /**
   * 详情页预览用的样例数据。没有它，靠 readPath 取数的卡片在预览里只能
   * 显示自己的失败态；有它就能直接渲染成聊天里的样子。
   *
   * `attributes` 是 JSON 值（不是字符串）：它就是模型会写的那份 `data`，
   * 所以 `{"id": 1}` 里的 1 是数字。
   */
  demo?: {
    attributes?: Record<string, unknown>
    data?: unknown
  }
  /**
   * 模型该写的那段 `cb-card` 围栏块示例，由 Go 侧 cardkit.FormatExample 生成
   * （清单里没有这个字段）。详情页直接显示它。
   */
  example?: string
  /** 呈现方式：`inline`（缺省）/ `expand`。详情页只用来显示。 */
  presentation?: string
}

/**
 * 应用详情里的一条工具渲染，就是清单 `toolRenderers[]` 的那四个字段原文。
 * 字段与后端 appDetail.ToolRenderers 对齐。
 */
export interface HostAppToolRenderer {
  server: string
  /** 留空或 `["*"]` 表示这个服务下所有工具。 */
  tools?: string[]
  entry?: string
  /** `expand`（缺省）/ `inline`——这里给的是作者写的那份，不补缺省值。 */
  presentation?: string
}

export interface HostAppDetail {
  id: string
  name: string
  description?: string
  /** 应用自己的版本号。没写就是空串——平台不比较它。 */
  version?: string
  /** 作者/发布者。自由文本，仅展示。 */
  author?: string
  kind: HostAppKind | ''
  icon?: string
  hidden?: boolean
  capabilities?: string[]
  mcp?: Array<{ name: string; transport: string }>
  /** 这个应用自带的专家；详情页也要展示，不能只在列表里出现。 */
  agents?: Array<{ id: string; agentId: string; name: string; description?: string; avatar?: string; welcome?: string }>
  /** Workflows the app ships: read-only, appear in the workflow list after install. */
  workflows?: Array<{ id: string; workflowId: string; name: string; description?: string }>
  /** 这些专家请求的工具权限并集。 */
  agentTools?: string[]
  /** 这个应用声明的全部聊天卡片。一个应用可以有多张。 */
  cards?: HostAppCard[]
  /** 这个应用给自己 MCP 工具声明的渲染（清单 `toolRenderers[]`）。 */
  toolRenderers?: HostAppToolRenderer[]
  /**
   * 从应用目录 skills/ 里扫到的技能。
   *
   * 清单里没有这个字段：技能是放进去就被扫到的数据，所以详情页要从接口拿。
   */
  skills?: Array<{ name: string; description?: string; nameMismatch?: boolean }>
  /** 启动命令原文，只有带后台的应用有。 */
  command?: string[]
  workingDir?: string
  env?: Record<string, string>
  /** 空串表示没配健康检查。 */
  healthPath?: string
  /** 崩了会不会自动重启。 */
  restartOnFailure: boolean
  /** 应用目录的绝对路径。 */
  dir: string
  /** app.log 的位置；只有页面的应用没有。 */
  logPath?: string
  runtime: HostAppRuntime
  broken?: string
}

/** 读一个应用的详情。失败抛错——详情页自己决定怎么显示。 */
/** Toggle auto-restart for a hosted app. Writes the manifest and applies now. */
export async function setHostAppRestartOnFailure(id: string, on: boolean): Promise<void> {
  await apiPatch(`/api/apps/${encodeURIComponent(id)}/restart-on-failure`, { restartOnFailure: on })
}

export async function loadHostAppDetail(id: string): Promise<HostAppDetail> {
  return await apiGet<HostAppDetail>(`/api/apps/${encodeURIComponent(id)}/detail`)
}

/**
 * 读应用日志的尾部。
 *
 * 只返回行，不返回"有没有更多"：日志是 append-only 的，用户要的是"最后发生了什么"，
 * 不是分页浏览。读失败不抛，返回空数组加错误——日志读不到不该把详情页整块变红。
 */
export async function loadHostAppLog(id: string): Promise<{ lines: string[]; error: string | null }> {
  try {
    const data = await apiGet<{ lines?: string[] }>(`/api/apps/${encodeURIComponent(id)}/log`)
    return { lines: data.lines ?? [], error: null }
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    appLog.w(TAG, `load log failed: ${message}`)
    return { lines: [], error: message }
  }
}
