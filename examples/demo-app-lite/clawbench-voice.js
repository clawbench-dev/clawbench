/**
 * 应用页面（iframe 里）这一侧的语音桥代码。
 *
 * 应用把这段脚本引进去（或者抄进去，它没有依赖），父文档才知道"这个框里有人在
 * 写字、写的什么、光标在哪"。没有它，语音输入进不了应用的输入框——会掉进父文档
 * 的胶囊缓冲。这**不是必须的**：不引就没有语音，其他能力照常。
 *
 * 用法：
 *
 *   <script type="module" src="/api/apps/<id>/ui/clawbench-voice.js"></script>
 *
 * 它自动接管页面里所有 `input` / `textarea`，不需要逐个绑定。要排除某个框，给它
 * 加 `data-voice-ignore`。
 *
 * # 为什么是"父侧问、子侧答"
 *
 * 浏览器不允许父文档读 iframe 内部的 `activeElement`。所以这里做两件事让父侧能
 * 知道：
 *
 *   1. 焦点进来 / 光标移动 / 内容变化时，**主动推**一条状态给父窗口；
 *   2. 父窗口发来 probe / read / replace / select 时**如实回答或执行**。
 *
 * # 安全
 *
 * 只认 `window.parent`；只写用户正在写的那个框。收到的 replace 会先夹到当前内容
 * 长度内，越界参数一律当拒绝——不能因为外面发来一对非法下标就把页面搞崩。
 */

const VOICE_KEY = '__clawbenchVoice'

/** 排除标记：带这个属性的框不参与语音。 */
const IGNORE_ATTR = 'data-voice-ignore'

/** 可以在语音里写的类型（与父侧白名单一致）。 */
const TEXT_TYPES = new Set(['text', 'search', 'email', 'url', 'tel', ''])

/** 最近一次主动通知的距离上限：内容变化很快时不至于把消息刷爆。 */
const NOTIFY_THROTTLE_MS = 80

interface VoiceState {
  focused: boolean
  value: string
  from: number
  to: number
}

function isTarget(el: Element | null): el is HTMLInputElement | HTMLTextAreaElement {
  if (!el) return false
  if (el.closest(`[${IGNORE_ATTR}]`)) return false
  if (el instanceof HTMLTextAreaElement) return !el.disabled && !el.readOnly
  if (el instanceof HTMLInputElement) {
    if (el.disabled || el.readOnly) return false
    return TEXT_TYPES.has((el.type || '').toLowerCase())
  }
  return false
}

/** 当前拿着光标的可写框（含 shadow DOM 内部的）。 */
function activeTarget(): HTMLInputElement | HTMLTextAreaElement | null {
  let el: Element | null = document.activeElement
  // 一路钻进 shadow root：页面可能把输入框包在自定义元素里。
  while (el?.shadowRoot?.activeElement) el = el.shadowRoot.activeElement
  return isTarget(el) ? el : null
}

function snapshot(): VoiceState {
  const el = activeTarget()
  if (!el) return { focused: false, value: '', from: 0, to: 0 }
  const from = el.selectionStart ?? el.value.length
  return { focused: true, value: el.value, from, to: el.selectionEnd ?? from }
}

function reply(id: unknown, payload: Record<string, unknown>): void {
  // 没有 parent 说明这个页面被单独打开了，正常使用它即可。
  if (window.parent === window) return
  window.parent.postMessage({ [VOICE_KEY]: 'reply', id, ...payload }, '*')
}

/** 把当前状态推给父窗口（没有 id 的那条是"主动通知"）。 */
let lastNotify = 0
function notify(force = false): void {
  const now = Date.now()
  if (!force && now - lastNotify < NOTIFY_THROTTLE_MS) return
  lastNotify = now
  const s = snapshot()
  // 主动通知时不带 id：父侧会把它当成状态更新，而不是某次请求的应答。
  reply(undefined, { ok: true, focused: s.focused, value: s.value, from: s.from, to: s.to })
}

function clampRange(el: HTMLInputElement | HTMLTextAreaElement, from: number, to: number): [number, number] | null {
  const len = el.value.length
  if (!Number.isFinite(from) || !Number.isFinite(to)) return null
  const f = Math.max(0, Math.min(Math.trunc(from), len))
  const t = Math.max(f, Math.min(Math.trunc(to), len))
  return [f, t]
}

function onRequest(ev: MessageEvent): void {
  const data = ev.data as Record<string, unknown> | null
  if (!data || typeof data[VOICE_KEY] !== 'string') return
  const kind = data[VOICE_KEY]
  if (kind === 'reply') return // 自己发出去的那种，忽略
  const id = data.id

  if (kind === 'probe' || kind === 'read') {
    const s = snapshot()
    reply(id, { ok: true, focused: s.focused, value: s.value, from: s.from, to: s.to })
    return
  }

  const el = activeTarget()
  if (!el) {
    reply(id, { ok: false })
    return
  }

  if (kind === 'replace') {
    const range = clampRange(el, Number(data.from), Number(data.to))
    if (!range) {
      reply(id, { ok: false })
      return
    }
    const text = typeof data.text === 'string' ? data.text : ''
    try {
      el.setRangeText(text, range[0], range[1], 'end')
    } catch {
      reply(id, { ok: false })
      return
    }
    // 让 v-model / 受控组件看到这次变化——父侧写进来的字必须和用户自己打进去的
    // 一样触发 input 事件，否则下一次渲染会把文字抹掉。
    el.dispatchEvent(new Event('input', { bubbles: true }))
    const s = snapshot()
    reply(id, { ok: true, focused: s.focused, value: s.value, from: s.from, to: s.to })
    return
  }

  if (kind === 'select') {
    const range = clampRange(el, Number(data.from), Number(data.to))
    if (!range) {
      reply(id, { ok: false })
      return
    }
    try {
      el.setSelectionRange(range[0], range[1])
      reply(id, { ok: true })
    } catch {
      reply(id, { ok: false })
    }
    return
  }

  reply(id, { ok: false })
}

function install(): void {
  window.addEventListener('message', onRequest)
  // 焦点变化、光标移动、内容变化都推一次。用捕获阶段：这些事件不一定冒泡到
  // document，但捕获一定收得到。
  document.addEventListener('focusin', () => notify(true), true)
  document.addEventListener('focusout', () => setTimeout(() => notify(true), 0), true)
  document.addEventListener('selectionchange', () => notify(), true)
  document.addEventListener('input', () => notify(), true)
  // 冷启动时先报一次"我现在没有焦点"，父侧因此知道这个 iframe 已经就绪。
  notify(true)
}

if (document.readyState === 'loading') {
  document.addEventListener('DOMContentLoaded', install, { once: true })
} else {
  install()
}
