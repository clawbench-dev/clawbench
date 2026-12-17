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
 */
function snapshotInPage(maxElements: number, maxText: number): {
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
