import { ref } from 'vue'
import { apiPost } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import {
  appendErrorsToSnapshot,
  buildSnapshotScript,
  clickScript,
  drainErrorsScript,
  formatSnapshot,
  highlightScript,
  installErrorCollectorScript,
  pressScript,
  scrollScript,
  typeScript,
} from '@/utils/browserScripts'

const TAG = 'BrowserPanel'

/**
 * 浏览器页签的状态机：认领、执行命令、回传结果。
 *
 * 服务端把命令经 WS 推过来（`browser_command`），这里拿 `<webview>` 的
 * `executeJavaScript` 跑注入脚本，跑完把结果 POST 回 `/api/browser/result`。
 * 服务端那一侧见 internal/plugin/browser。
 */

/** 服务端推来的一条命令。字段名是前后端约定。 */
export interface BrowserCommand {
  id: string
  name: string
  args?: Record<string, unknown>
}

/** 服务端推来的「你被接管了」事件。 */
export interface BrowserOwnerChanged {
  reason: string
}

/** 客户端 id（与 WS 连接用同一个）。 */
function clientId(): string {
  try {
    return localStorage.getItem('clawbench_client_id') || ''
  } catch {
    return ''
  }
}

/**
 * `<webview>` 元素在 TypeScript 里没有全局类型（Electron 的类型只声明在桌面
 * 端工程里），这里只写用到的几个方法。
 */
export interface WebviewElement extends HTMLElement {
  loadURL(url: string): Promise<void>
  executeJavaScript(code: string): Promise<unknown>
  goBack(): void
  goForward(): void
  reload(): void
  canGoBack(): boolean
  canGoForward(): boolean
  getURL(): string
  getTitle(): string
  capturePage(): Promise<{ toDataURL?: (opts?: { quality?: number }) => string; getSize?: () => { width: number; height: number } }>
  insertCSS(css: string): Promise<string>
  addEventListener(type: string, listener: (ev: Event) => void): void
}

/** 当前页签是否被这台设备认领着（认领成功后置 true）。 */
const claimed = ref(false)
/** 服务端说 AI 被暂停了（界面上按钮变成「恢复」）。 */
const paused = ref(false)
/** 有 AI 命令正在执行（界面上那盏灯亮）。 */
const busy = ref(false)
/** 上一次认领/执行失败的原因（面板顶部的一条提示）。 */
const lastError = ref('')

let currentWebview: WebviewElement | null = null
let unregisterCommand: (() => void) | null = null
let unregisterOwnerChanged: (() => void) | null = null

/** 让面板组件登记它渲染的那个 `<webview>`。 */
export function registerWebview(el: WebviewElement | null): void {
  currentWebview = el
}

/** 本设备是否认领成功。 */
export function isClaimed(): boolean {
  return claimed.value
}

/** 认领浏览器（页签打开 / 挂载完成时调一次）。 */
export async function claimBrowser(): Promise<void> {
  const id = clientId()
  if (!id) return
  try {
    await apiPost('/api/browser/claim', { client_id: id })
    claimed.value = true
    lastError.value = ''
  } catch (err) {
    lastError.value = err instanceof Error ? err.message : String(err)
    appLog.w(TAG, 'claim failed', err)
  }
}

/** 放弃认领（页签关掉 / 页面卸载）。 */
export async function releaseBrowser(): Promise<void> {
  const id = clientId()
  claimed.value = false
  if (!id) return
  try {
    await apiPost('/api/browser/release', { client_id: id })
  } catch (err) {
    appLog.d(TAG, 'release failed (ignored)', err)
  }
}

/** 暂停 / 恢复 AI 操作。 */
export async function setPaused(next: boolean): Promise<void> {
  try {
    const res = await apiPost<{ owner: string; paused: boolean }>('/api/browser/control', { paused: next })
    paused.value = res.paused === true
  } catch (err) {
    lastError.value = err instanceof Error ? err.message : String(err)
    appLog.w(TAG, 'control failed', err)
  }
}

/** 读一次服务端状态（面板挂载时对齐一次）。 */
export async function refreshState(): Promise<void> {
  try {
    const res = await (await fetch('/api/browser/state')).json() as { owner?: string; paused?: boolean }
    paused.value = res.paused === true
  } catch {
    // 状态读不到不影响使用：按钮还是能点，认领会自己再发一次。
  }
}

/** 把一次执行的结果交回服务端。 */
async function postResult(id: string, ok: boolean, text: string, error = '', image?: string): Promise<void> {
  try {
    const body: Record<string, unknown> = { id, ok, text, error }
    if (image) body.image_base64 = image
    await apiPost('/api/browser/result', body)
  } catch (err) {
    // 交不回去（多半是已经超时了）：记一条日志，别再抛——服务端已经在等
    // 超时或已经给了模型一个结论。
    appLog.w(TAG, 'result not delivered', err)
  }
}

/** 等页面安静下来：加载停稳后再等一小段，让 JS 渲染出内容。 */
function settle(webview: WebviewElement): Promise<void> {
  return new Promise((resolve) => {
    let done = false
    const finish = () => {
      if (done) return
      done = true
      resolve()
    }
    webview.addEventListener('did-stop-loading', () => {
      setTimeout(finish, 300)
    })
    // 页面根本没在加载（大多数动作）：300ms 后自己收尾。
    setTimeout(finish, 500)
  })
}

/**
 * 确保页面里装了错误收集器（幂等：页面自己用 `__clawbenchErrors` 做标记）。
 *
 * 每次动作前调一次：页面刚加载完时收集器还没装，装晚了会漏掉加载期的报错。
 */
async function ensureErrorCollector(webview: WebviewElement): Promise<void> {
  try {
    await webview.executeJavaScript(installErrorCollectorScript())
  } catch {
    // 收集器装不上（页面还没就绪）不影响主流程：下一张快照里少一段错误而已。
  }
}

/** 取一次快照（执行注入脚本），顺带把页面报的错误附在末尾。 */
async function snapshot(webview: WebviewElement): Promise<string> {
  const raw = await webview.executeJavaScript(buildSnapshotScript(200, 2000))
  const snap = raw as Parameters<typeof formatSnapshot>[0]
  let text = formatSnapshot(snap)
  try {
    const drained = await webview.executeJavaScript(drainErrorsScript()) as { errors?: string[] }
    text = appendErrorsToSnapshot(text, drained?.errors ?? [])
  } catch {
    // 读不到错误列表不影响快照本身。
  }
  return text
}

/** 执行一条命令，返回给服务端的 `{ ok, text, error, image }`。 */
async function runCommand(
  cmd: BrowserCommand,
): Promise<{ ok: boolean; text: string; error: string; image?: string }> {
  const webview = currentWebview
  if (!webview) return { ok: false, text: '', error: '浏览器页签还没准备好' }

  try {
    switch (cmd.name) {
      case 'navigate': {
        const url = String((cmd.args?.url ?? '') as string)
        if (!/^https?:\/\//i.test(url)) {
          return { ok: false, text: '', error: '只允许打开 http 或 https 网址' }
        }
        await webview.loadURL(url)
        await settle(webview)
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'back': {
        webview.goBack()
        await settle(webview)
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'snapshot': {
        await ensureErrorCollector(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'screenshot': {
        const image = await webview.capturePage()
        const dataUrl = image.toDataURL?.({ quality: 60 }) ?? ''
        const base64 = dataUrl.replace(/^data:image\/\w+;base64,/, '')
        return { ok: true, text: '', error: '', image: base64 }
      }
      case 'click': {
        const ref = String(cmd.args?.ref ?? '')
        // 先闪一下高亮框再点：用户看得见 AI 点的是哪个元素。
        // 高亮失败不影响点击（那只是给眼睛看的）。
        try {
          await webview.executeJavaScript(highlightScript(ref))
        } catch {
          // 忽略
        }
        const raw = await webview.executeJavaScript(clickScript(ref))
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '点击失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'type': {
        const ref = String(cmd.args?.ref ?? '')
        try {
          await webview.executeJavaScript(highlightScript(ref))
        } catch {
          // 忽略
        }
        const raw = await webview.executeJavaScript(
          typeScript(ref, String(cmd.args?.text ?? ''), cmd.args?.submit === true),
        )
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '填写失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'press': {
        await webview.executeJavaScript(pressScript(String(cmd.args?.key ?? '')))
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      case 'scroll': {
        const raw = await webview.executeJavaScript(
          scrollScript(String(cmd.args?.direction ?? 'down'), String(cmd.args?.ref ?? '')),
        )
        const res = raw as { ok?: boolean; error?: string }
        if (res?.ok === false) return { ok: false, text: '', error: res.error || '滚动失败' }
        await settle(webview)
        return { ok: true, text: await snapshot(webview), error: '' }
      }
      default:
        return { ok: false, text: '', error: `不认识的动作 ${cmd.name}` }
    }
  } catch (err) {
    return { ok: false, text: '', error: err instanceof Error ? err.message : String(err) }
  }
}

/** 收到一条服务端命令。 */
export async function handleCommand(cmd: BrowserCommand): Promise<void> {
  if (!cmd?.id) return
  busy.value = true
  try {
    const result = await runCommand(cmd)
    await postResult(cmd.id, result.ok, result.text, result.error, result.image)
  } finally {
    busy.value = false
  }
}

/**
 * 装上 WS 事件监听（面板挂载时调）。
 *
 * 两个事件：`browser_command`（要执行的命令）与 `browser_owner_changed`
 * （另一台设备接管了浏览器）。返回一个卸载函数。
 */
export function installBrowserListeners(
  onEvent: (handler: (event: string, data: unknown) => void) => () => void,
): () => void {
  unregisterCommand?.()
  unregisterOwnerChanged?.()
  unregisterCommand = onEvent((event, data) => {
    if (event !== 'browser_command') return
    const cmd = data as BrowserCommand
    if (cmd?.id) void handleCommand(cmd)
  })
  unregisterOwnerChanged = onEvent((event, data) => {
    if (event !== 'browser_owner_changed') return
    claimed.value = false
    lastError.value = '已被另一台设备接管，AI 的操作不会再到这台设备上。'
    appLog.i(TAG, 'owner changed', data)
  })
  return () => {
    unregisterCommand?.()
    unregisterOwnerChanged?.()
    unregisterCommand = null
    unregisterOwnerChanged = null
  }
}

/** 测试用：重置模块级状态。 */
export function _resetBrowserPanelForTesting(): void {
  claimed.value = false
  paused.value = false
  busy.value = false
  lastError.value = ''
  currentWebview = null
}

export function useBrowserPanel() {
  return { claimed, paused, busy, lastError }
}
