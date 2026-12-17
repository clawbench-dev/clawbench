/**
 * The injected helper: what actually runs INSIDE the browser page.
 *
 * One self-contained function, serialized with `toString()` and executed in the
 * guest page through `webview.executeJavaScript`. It must not reference
 * anything outside its own body — no imports, no closures, no `window` names
 * that the page could have shadowed.
 *
 * Four rules that decide whether this works on real sites:
 *
 *  1. **Dispatch events, don't focus.** `sendInputEvent` (Electron's OS-level
 *     input) requires the webContents to have focus, so the AI's first click
 *     would steal the keyboard from whatever the user was typing in. Everything
 *     here is a synthetic DOM event instead.
 *  2. **Use the native value setter when filling an input.** React/Vue keep
 *     their own value tracker; assigning `.value` directly is ignored by the
 *     framework, which reverts it on the next render. The native setter plus
 *     `input`/`change` events is what the framework listens for.
 *  3. **Tag elements with `data-clawbench-ref`.** A ref from one snapshot is
 *     only meaningful in the page that produced it, so the marker is written
 *     into the DOM and looked up by later actions. Old markers are cleared
 *     before each new snapshot.
 *  4. **Cap everything.** 200 elements and 2000 characters of text: a long page
 *     would otherwise flood the model's context with one tool result.
 */

/** The snapshot limits, shared with the tool description and the tests. */
export const SNAPSHOT_MAX_ELEMENTS = 200
export const SNAPSHOT_MAX_TEXT = 2000

/** The ref attribute written into the page. */
export const REF_ATTR = 'data-clawbench-ref'

/**
 * Build the snapshot: `{ url, title, text, elements: [{ ref, role, name, value, checked, disabled }] }`.
 *
 * Serialized and run inside the page.
 */
export function buildSnapshotScript(maxElements: number, maxText: number): string {
  return `(${snapshotInPage.toString()})(${maxElements}, ${maxText})`
}

/**
 * The snapshot function itself. Runs INSIDE the page — see the file header for
 * why it cannot close over anything.
 *
 * 导出只为让单元测试能直接调它（`toString()` 序列化后在页面里跑的那份是同一
 * 个函数体）。测试直接调才能被覆盖率统计到，也才能断言「快照里到底有什么」。
 */
export function snapshotInPage(maxElements: number, maxText: number): {
  url: string
  title: string
  text: string
  elements: Array<{
    ref: string
    role: string
    name: string
    value?: string
    checked?: boolean
    disabled?: boolean
  }>
} {
  const REF = 'data-clawbench-ref'
  // Clear the previous snapshot's markers: refs are positional and must not
  // accumulate across snapshots.
  document.querySelectorAll('[' + REF + ']').forEach((el) => el.removeAttribute(REF))

  const INTERACTIVE = [
    'a[href]',
    'button',
    'input',
    'select',
    'textarea',
    '[role="button"]',
    '[role="link"]',
    '[role="textbox"]',
    '[role="checkbox"]',
    '[role="combobox"]',
    '[contenteditable="true"]',
  ].join(',')

  const elements: Array<{
    ref: string
    role: string
    name: string
    value?: string
    checked?: boolean
    disabled?: boolean
  }> = []

  let n = 0
  for (const el of Array.from(document.querySelectorAll(INTERACTIVE))) {
    if (n >= maxElements) break
    const html = el as HTMLElement
    // Skip anything invisible: a hidden button cannot be clicked, and offering
    // it makes the model try again and again.
    const rect = html.getBoundingClientRect()
    const style = window.getComputedStyle(html)
    if (rect.width === 0 && rect.height === 0) continue
    if (style.visibility === 'hidden' || style.display === 'none') continue

    const tag = html.tagName.toLowerCase()
    let role = 'element'
    if (tag === 'a') role = 'link'
    else if (tag === 'button') role = 'button'
    else if (tag === 'select') role = 'select'
    else if (tag === 'textarea') role = 'textbox'
    else if (tag === 'input') {
      const type = (html as HTMLInputElement).type
      if (type === 'checkbox' || type === 'radio') role = type
      else if (type === 'submit' || type === 'button' || type === 'reset') role = 'button'
      else role = 'textbox'
    } else if (html.getAttribute('role')) role = html.getAttribute('role') as string
    else if (html.isContentEditable) role = 'textbox'

    const ref = 'r' + ++n
    html.setAttribute(REF, ref)

    const entry: {
      ref: string
      role: string
      name: string
      value?: string
      checked?: boolean
      disabled?: boolean
    } = {
      ref,
      role,
      name: (html.getAttribute('aria-label') || html.textContent || html.getAttribute('placeholder') || '').trim().slice(0, 120),
    }

    if (tag === 'input' || tag === 'textarea' || tag === 'select') {
      const value = (html as HTMLInputElement).value
      if (value) entry.value = String(value).slice(0, 120)
      if ((html as HTMLInputElement).type === 'checkbox' || (html as HTMLInputElement).type === 'radio') {
        entry.checked = !!(html as HTMLInputElement).checked
      }
      if ((html as HTMLInputElement).disabled) entry.disabled = true
    }
    elements.push(entry)
  }

  // Visible text: body innerText excludes hidden nodes, which is what the model
  // should read. Cap it — a long article would flood one tool result.
  const text = ((document.body && (document.body as HTMLElement).innerText) || '').trim().slice(0, maxText)

  return {
    url: location.href,
    title: document.title,
    text,
    elements,
  }
}

/** Click the element with the given ref. */
export function clickScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} + '（页面可能变了，请重新取快照）' }
    el.scrollIntoView({ block: 'center' })
    const rect = el.getBoundingClientRect()
    const opts = { bubbles: true, cancelable: true, view: window, clientX: rect.left + rect.width / 2, clientY: rect.top + rect.height / 2 }
    el.dispatchEvent(new MouseEvent('mouseover', opts))
    el.dispatchEvent(new MouseEvent('mousedown', opts))
    el.dispatchEvent(new MouseEvent('mouseup', opts))
    el.dispatchEvent(new MouseEvent('click', opts))
    return { ok: true }
  })()`
}

/** Fill an input with text (and optionally press Enter). */
export function typeScript(ref: string, text: string, submit: boolean): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} + '（页面可能变了，请重新取快照）' }
    el.scrollIntoView({ block: 'center' })
    if (el.isContentEditable) {
      el.textContent = ${JSON.stringify(text)}
    } else {
      // The native setter: React/Vue's controlled inputs ignore a plain
      // \`.value =\` (their value tracker sees no change and reverts it).
      const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype
      const setter = Object.getOwnPropertyDescriptor(proto, 'value')
      if (setter && setter.set) setter.set.call(el, ${JSON.stringify(text)})
      else el.value = ${JSON.stringify(text)}
    }
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new Event('change', { bubbles: true }))
    ${submit ? `el.dispatchEvent(new KeyboardEvent('keydown', { key: 'Enter', bubbles: true, cancelable: true }))
    el.dispatchEvent(new KeyboardEvent('keyup', { key: 'Enter', bubbles: true, cancelable: true }))` : ''}
    return { ok: true }
  })()`
}

/** Press a key in the page. */
export function pressScript(key: string): string {
  return `(() => {
    const key = ${JSON.stringify(key)}
    const target = document.activeElement || document.body
    const opts = { key, bubbles: true, cancelable: true }
    target.dispatchEvent(new KeyboardEvent('keydown', opts))
    target.dispatchEvent(new KeyboardEvent('keyup', opts))
    return { ok: true }
  })()`
}

/** Scroll the page, or bring an element into view. */
export function scrollScript(direction: string, ref: string): string {
  return `(() => {
    const ref = ${JSON.stringify(ref)}
    if (ref) {
      const el = document.querySelector('[${REF_ATTR}="' + ref + '"]')
      if (!el) return { ok: false, error: '找不到元素 ' + ref }
      el.scrollIntoView({ block: 'center' })
      return { ok: true }
    }
    const down = ${JSON.stringify(direction)} !== 'up'
    window.scrollBy(0, down ? window.innerHeight * 0.8 : -window.innerHeight * 0.8)
    return { ok: true }
  })()`
}

/** Format a snapshot as the text the model reads. */export function formatSnapshot(snap: {
  url: string
  title: string
  text: string
  elements: Array<{ ref: string; role: string; name: string; value?: string; checked?: boolean; disabled?: boolean }>
}): string {
  const lines = [`url: ${snap.url}`, `title: ${snap.title}`]
  if (snap.text) lines.push(`text: ${snap.text}`)
  if (snap.elements.length) {
    lines.push('elements:')
    for (const el of snap.elements) {
      const bits = [`  ${el.ref}`, el.role, JSON.stringify(el.name)]
      if (el.value) bits.push(`value=${JSON.stringify(el.value)}`)
      if (el.checked !== undefined) bits.push(el.checked ? 'checked' : 'unchecked')
      if (el.disabled) bits.push('disabled')
      lines.push(bits.join('  '))
    }
  }
  return lines.join('\n')
}

/**
 * 在目标元素上闪一下高亮框：让用户看见「AI 刚才是点了这里」。
 *
 * 只画一个绝对定位的空心框、1.2 秒后自己摘掉——不改元素自身的样式（改
 * outline 会在动画结束后残留，或者被站点自己的样式覆盖掉）。位置用
 * `position: fixed` 跟着视口，页面滚动时框会跟着错位，但 1.2 秒内无妨。
 *
 * 顺带把「命中框」的坐标返回给调用方，测试与将来的录制都用得上。
 */
export function highlightScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false }
    const rect = el.getBoundingClientRect()
    const box = document.createElement('div')
    box.setAttribute('data-clawbench-highlight', '')
    box.style.cssText = [
      'position: fixed',
      'left: ' + rect.left + 'px',
      'top: ' + rect.top + 'px',
      'width: ' + rect.width + 'px',
      'height: ' + rect.height + 'px',
      'border: 2px solid #3b82f6',
      'border-radius: 4px',
      'background: rgba(59, 130, 246, 0.12)',
      'pointer-events: none',
      'z-index: 2147483647',
      'transition: opacity 0.3s ease',
    ].join(';')
    document.documentElement.appendChild(box)
    setTimeout(() => {
      box.style.opacity = '0'
      setTimeout(() => box.remove(), 350)
    }, 900)
    return { ok: true }
  })()`
}

/**
 * 装一个页面内的错误收集器：把 `error` / `unhandledrejection` 记进一个数组，
 * 后面的动作顺手把它读回来。
 *
 * 为什么要它：页面报错时页面上往往**什么都没变**，模型看到快照跟上一张
 * 一模一样，只会反复重试同一个动作。把最近几条错误贴进快照，它才有线索
 * 换个做法。收集器只装一次（用 `__clawbenchErrors` 做幂等标记），并且
 * 只留最近 10 条、每条 300 字。
 */
export function installErrorCollectorScript(): string {
  return `(() => {
    if (window.__clawbenchErrors) return { ok: true, already: true }
    const list = []
    window.__clawbenchErrors = list
    const push = (msg) => {
      try {
        list.push(String(msg).slice(0, 300))
        if (list.length > 10) list.shift()
      } catch (e) { /* 收集器自己不能抛 */ }
    }
    window.addEventListener('error', (e) => {
      push((e.message || 'error') + (e.filename ? ' @ ' + e.filename + ':' + e.lineno : ''))
    })
    window.addEventListener('unhandledrejection', (e) => {
      const r = e.reason
      push('unhandledrejection: ' + (r && r.message ? r.message : r))
    })
    return { ok: true }
  })()`
}

/** 读走页面里收集到的错误（读完清空，避免同一批错误反复出现在每张快照里）。 */
export function drainErrorsScript(): string {
  return `(() => {
    const list = window.__clawbenchErrors
    if (!Array.isArray(list) || list.length === 0) return { errors: [] }
    const out = list.slice()
    list.length = 0
    return { errors: out }
  })()`
}

/** 把收集到的错误拼进快照文本（附在末尾，不影响快照本身的形状）。 */
export function appendErrorsToSnapshot(snapshotText: string, errors: string[]): string {
  if (!errors.length) return snapshotText
  return `${snapshotText}\npage_errors:\n${errors.map((e) => `  - ${e}`).join('\n')}`
}

/**
 * 悬浮：把鼠标「停」在元素上（mouseover / mouseenter / mousemove）。
 *
 * 桌面端现在走协议层的真实鼠标移动；这几个脚本只留给安卓（以及没有 CDP
 * 驱动的回退路径）：在页面里派发事件是唯一能做的事，但那只够让「悬停展开
 * 菜单」这类靠 JS 监听器显形的页面动一下，做不了真正的 :hover 样式。
 */
export function hoverScript(ref: string): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ' + ${JSON.stringify(ref)} }
    el.scrollIntoView({ block: 'center' })
    const r = el.getBoundingClientRect()
    const opts = { bubbles: true, cancelable: true, view: window, clientX: r.left + r.width / 2, clientY: r.top + r.height / 2 }
    el.dispatchEvent(new MouseEvent('mouseover', opts))
    el.dispatchEvent(new MouseEvent('mouseenter', opts))
    el.dispatchEvent(new MouseEvent('mousemove', opts))
    return { ok: true }
  })()`
}

/**
 * 下拉框：按值或按可见文字选中（多选时全选）。
 *
 * 与填输入框同理——直接改 `.value` 框架不认，所以后头要补 input/change。
 */
export function selectScript(ref: string, values: string[]): string {
  return `(() => {
    const el = document.querySelector('[${REF_ATTR}="' + ${JSON.stringify(ref)} + '"]')
    if (!el) return { ok: false, error: '找不到元素 ${ref}' }
    if (el.tagName.toLowerCase() !== 'select') return { ok: false, error: '这个元素不是下拉框' }
    const want = ${JSON.stringify(values)}
    const opts = Array.from(el.options)
    const picked = []
    for (const w of want) {
      const s = String(w)
      const hit = opts.find(o => o.value === s) ||
        opts.find(o => (o.textContent || '').trim() === s.trim()) ||
        opts.find(o => (o.textContent || '').toLowerCase().indexOf(s.toLowerCase()) >= 0)
      if (!hit) {
        return { ok: false, error: '下拉框里没有这一项：' + s + '（可选项：' + opts.map(o => (o.textContent || '').trim()).join(' / ') + '）' }
      }
      picked.push(hit)
    }
    if (!picked.length) return { ok: false, error: '没有给出要选的值' }
    if (!el.multiple) el.value = picked[0].value
    else for (const o of opts) o.selected = picked.indexOf(o) >= 0
    el.dispatchEvent(new Event('input', { bubbles: true }))
    el.dispatchEvent(new Event('change', { bubbles: true }))
    return { ok: true }
  })()`
}

/**
 * 按文字找元素：在快照里挑出「名字里含这段文字」的那个，给它一个新编号。
 *
 * 找到 0 个或 2 个以上都算失败并把候选列出来——「多个匹配就随便挑一个」
 * 是点错地方的开始。
 */
export function findScript(text: string): string {
  return `(() => {
    const q = ${JSON.stringify(text)}
    const want = q.toLowerCase()
    const nodes = Array.from(document.querySelectorAll(
      'a,button,input,select,textarea,[role="button"],[role="link"],[role="textbox"],[role="checkbox"],[role="combobox"],[contenteditable="true"]'
    ))
    const visible = (el) => {
      const r = el.getBoundingClientRect()
      const s = getComputedStyle(el)
      return (r.width > 0 || r.height > 0) && s.visibility !== 'hidden' && s.display !== 'none'
    }
    const nameOf = (el) => (el.getAttribute('aria-label') || el.textContent || el.getAttribute('placeholder') || el.value || '').trim()
    const all = nodes.filter(visible)
    const matches = all.filter(el => nameOf(el).toLowerCase().indexOf(want) >= 0)
    if (!matches.length) {
      const cands = all.map(nameOf).filter(Boolean).slice(0, 20)
      return { ok: false, error: '没找到包含「' + q + '」的元素' + (cands.length ? '，页面上有：' + cands.slice(0, 5).join(' / ') : '') }
    }
    if (matches.length > 1) {
      const names = matches.map(nameOf).filter(Boolean).slice(0, 10)
      return { ok: false, error: '找到 ' + matches.length + ' 个包含「' + q + '」的元素，请说得更具体些：' + names.join(' / ') }
    }
    const el = matches[0]
    el.setAttribute('${REF_ATTR}', 'f1')
    return { ok: true, ref: 'f1' }
  })()`
}

/** 等待的参数。 */
export interface WaitOptions {
  mode: string
  text: string
  selector: string
  /** 秒；>0 表示纯等一段时间。 */
  seconds: number
}

/**
 * 等待：文字出现 / 文字消失 / 某元素出现 / 等一段时间。
 *
 * 页面里轮询（每 100ms 看一眼），最多 30 秒。桌面端走协议层的版本更准（能
 * 等请求也停下来）；这个脚本版是安卓与回退路径用的。
 */
export function waitScript(opts: WaitOptions): string {
  const condition = opts.mode === 'textGone'
    ? `(document.body && document.body.innerText || '').indexOf(${JSON.stringify(opts.text)}) < 0`
    : opts.mode === 'selector'
      ? `!!document.querySelector(${JSON.stringify(opts.selector)})`
      : `(document.body && document.body.innerText || '').indexOf(${JSON.stringify(opts.text)}) >= 0`
  const label = opts.mode === 'textGone'
    ? `文字「${opts.text}」消失`
    : opts.mode === 'selector'
      ? `元素 ${opts.selector} 出现`
      : `文字「${opts.text}」出现`
  if (opts.mode === 'time' || opts.seconds > 0) {
    const ms = Math.max(0, Math.min(30000, opts.seconds * 1000))
    return `new Promise((resolve) => setTimeout(() => resolve({ ok: true }), ${ms}))`
  }
  return `new Promise((resolve) => {
    const t0 = Date.now()
    const tick = () => {
      let hit = false
      try { hit = ${condition} } catch (e) { hit = false }
      if (hit) return resolve({ ok: true })
      if (Date.now() - t0 > 30000) return resolve({ ok: false, error: '等了 30 秒还没等到：${label}' })
      setTimeout(tick, 100)
    }
    tick()
  })`
}
