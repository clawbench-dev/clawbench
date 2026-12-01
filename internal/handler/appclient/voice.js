/**
 * 应用页面（iframe 里）这一侧的语音桥代码。
 *
 * 平台在 `/clawbench-voice.js` 公开它。**应用不要再自己存一份**：沙箱 iframe 的
 * origin 是 opaque（"null"），它加载自己目录里的脚本时请求不带登录 cookie，会被
 * 鉴权挡成 401、再被浏览器的 ORB 拦掉（表现是脚本 401、页面里所有能力静默失效）。
 * 平台自己发这份脚本就没有这个问题——它是公开资源，不需要 cookie。
 *
 * 页面里这样引（普通脚本，不要写 type="module"：模块脚本按跨站请求处理，没有
 * CORS 头会直接加载失败；这段代码也没有 import/export）：
 *
 *   <script src="/clawbench-voice.js"></script>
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
 * 另外，父文档也收不到 iframe 里的按键（焦点在这个文档里）。所以功能键和带
 * Ctrl / Alt / Meta 的组合键会转给父窗口，由它按设置里的录音快捷键判断——否则
 * 用户在应用输入框里按 F9 是呼不出语音的。
 *
 * # 安全
 *
 * 只认 `window.parent`；只写用户正在写的那个框。收到的 replace 会先夹到当前内容
 * 长度内，越界参数一律当拒绝——不能因为外面发来一对非法下标就把页面搞崩。
 *
 * 注意：这个文件是**直接给浏览器加载的**，必须是普通 JavaScript，不能写
 * TypeScript 的类型标注（写 `el: Element` 之类会让整个脚本语法错误、一句都不执行）。
 */

const VOICE_KEY = '__clawbenchVoice'

/** 排除标记：带这个属性的框不参与语音。 */
const IGNORE_ATTR = 'data-voice-ignore'

/** 可以在语音里写的类型（与父侧白名单一致）。 */
const TEXT_TYPES = new Set(['text', 'search', 'email', 'url', 'tel', ''])

/** 最近一次主动通知的距离上限：内容变化很快时不至于把消息刷爆。 */
const NOTIFY_THROTTLE_MS = 80

function isTarget(el) {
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
function activeTarget() {
  let el = document.activeElement
  // 一路钻进 shadow root：页面可能把输入框包在自定义元素里。
  while (el && el.shadowRoot && el.shadowRoot.activeElement) el = el.shadowRoot.activeElement
  return isTarget(el) ? el : null
}

function snapshot() {
  const el = activeTarget()
  if (!el) return { focused: false, value: '', from: 0, to: 0 }
  const from = el.selectionStart == null ? el.value.length : el.selectionStart
  return { focused: true, value: el.value, from, to: el.selectionEnd == null ? from : el.selectionEnd }
}

function reply(id, payload) {
  // 没有 parent 说明这个页面被单独打开了，正常使用它即可。
  if (window.parent === window) return
  window.parent.postMessage(Object.assign({ [VOICE_KEY]: 'reply', id }, payload), '*')
}

/** 把当前状态推给父窗口（没有 id 的那条是"主动通知"）。 */
let lastNotify = 0
function notify(force) {
  const now = Date.now()
  if (!force && now - lastNotify < NOTIFY_THROTTLE_MS) return
  lastNotify = now
  const s = snapshot()
  // 主动通知时不带 id：父侧会把它当成状态更新，而不是某次请求的应答。
  reply(undefined, { ok: true, focused: s.focused, value: s.value, from: s.from, to: s.to })
}

function clampRange(el, from, to) {
  const len = el.value.length
  if (!Number.isFinite(from) || !Number.isFinite(to)) return null
  const f = Math.max(0, Math.min(Math.trunc(from), len))
  const t = Math.max(f, Math.min(Math.trunc(to), len))
  return [f, t]
}

function onRequest(ev) {
  const data = ev.data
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

/* ── 快捷键转发 ─────────────────────────────────────────────────────── */

/**
 * 父文档的 window 收不到 iframe 里的按键：焦点在 iframe 里时，keydown 只发给
 * 这个文档。语音的录音快捷键（默认 F9）注册在父文档，所以这里把"可能是快捷键"
 * 的按键转给父窗口，由它按设置里的真实绑定判断。
 *
 * 只转两类：功能键（F1–F24）和带 Ctrl / Alt / Meta 的组合键。普通字符不转——
 * 那是用户在打字，平台没必要看到。
 */
function isShortcutCandidate(e) {
  if (e.ctrlKey || e.altKey || e.metaKey) return true
  return /^F([1-9]|1[0-9]|2[0-4])$/.test(e.key)
}

function sendShortcut(e, phase) {
  if (window.parent === window) return
  window.parent.postMessage({
    [VOICE_KEY]: 'shortcut',
    phase,
    key: e.key,
    code: e.code,
    ctrl: e.ctrlKey === true,
    alt: e.altKey === true,
    shift: e.shiftKey === true,
    meta: e.metaKey === true,
    repeat: e.repeat === true,
  }, '*')
}

/** 按下但还没抬起的键；页面失焦时用它补一个 up，免得录音一直不停。 */
let heldShortcut = null

function releaseShortcut() {
  if (!heldShortcut) return
  sendShortcut(heldShortcut, 'up')
  heldShortcut = null
}

function installShortcutForwarding() {
  window.addEventListener('keydown', (e) => {
    if (!isShortcutCandidate(e) || e.repeat) return
    heldShortcut = e
    sendShortcut(e, 'down')
  }, true)
  window.addEventListener('keyup', (e) => {
    if (!isShortcutCandidate(e)) return
    heldShortcut = null
    sendShortcut(e, 'up')
  }, true)
  window.addEventListener('blur', releaseShortcut)
  document.addEventListener('visibilitychange', () => {
    if (document.hidden) releaseShortcut()
  })
}

function install() {
  window.addEventListener('message', onRequest)
  installShortcutForwarding()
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
