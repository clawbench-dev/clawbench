/**
 * Pure policy for the CDP browser driver (no `electron` import — unit-testable).
 *
 * The driver in `browserDriver.ts` owns the connection; everything here is a
 * decision: what the actions are, how an action maps to a CDP "plan", what a
 * dialog looks like to the model, and how a wait resolves.
 */

/** The actions the renderer may ask the main process to perform. */
export type BrowserAction =
  | { kind: 'navigate'; url: string }
  | { kind: 'back' }
  | { kind: 'reload' }
  | { kind: 'click'; ref: string }
  | { kind: 'type'; ref: string; text: string; submit?: boolean }
  | { kind: 'press'; key: string }
  | { kind: 'scroll'; direction: string; ref?: string }
  | { kind: 'hover'; ref: string }
  | { kind: 'select'; ref: string; values: string[] }
  | { kind: 'find'; text: string }
  | { kind: 'wait'; mode: 'text' | 'textGone' | 'time' | 'selector'; text?: string; time?: number; selector?: string }
  | { kind: 'dialog'; accept?: boolean; promptText?: string }
  /** browser_evaluate：渲染层拼好的脚本表达式（见 web/src/utils/browserScripts.ts 的 evaluateScript）。 */
  | { kind: 'evaluate'; expression: string }

/** What the renderer gets back for one action. */
export interface BrowserActionOutcome {
  ok: boolean
  text: string
  error: string
  image?: string
}

/**
 * Whether an action needs a live CDP attach before it can run.
 *
 * The cheap ones (the page is asked to do something, not the browser) come back
 * false — attaching has a cost (devtools cannot share the target) so we only do
 * it when the action needs the protocol.
 */
export function needsAttach(kind: BrowserAction['kind']): boolean {
  switch (kind) {
    case 'navigate':
    case 'back':
    case 'reload':
      return false
    default:
      return true
  }
}

/** A one-line description of a page dialog for the model. */
export function describeDialog(type: string, message: string): string {
  const kind = type === 'prompt' ? '输入框弹窗（prompt）' : type === 'confirm' ? '确认框（confirm）' : '提示框（alert）'
  return `${kind}：${message || '(没有文字)'}`
}

/** Turn a wait's parameters into the JS condition that resolves it, or null. */
export interface WaitDeps {
  evaluate: (expression: string) => Promise<unknown>
}

export interface WaitResult {
  ok: boolean
  text: string
  error: string
}

/**
 * Wait for text to appear / disappear, a selector to appear, or a time to pass.
 *
 * The wait runs INSIDE the page (a polling promise) — `Runtime.evaluate` with
 * `awaitPromise` is what the driver passes, so a wait sees the DOM as the page
 * does, not as the snapshot saw it.
 */
export async function waitForTarget(
  _id: number,
  action: Extract<BrowserAction, { kind: 'wait' }>,
  deps: WaitDeps,
): Promise<WaitResult> {
  if (action.mode === 'time') {
    const ms = Math.max(0, Math.min(30000, (action.time ?? 0) * 1000))
    await new Promise((r) => setTimeout(r, ms))
    return { ok: true, text: `等了 ${Math.round(ms / 1000)} 秒`, error: '' }
  }
  const deadline = 30000
  // JSON.stringify, not a hand-rolled quote escape: a text containing a
  // backslash or a newline (`a\b`, or a pasted multi-line string) produced an
  // expression that threw a SyntaxError, which the page then reported as
  // "waited 30s and never saw it" — a wait that can never succeed.
  const text = JSON.stringify(action.text ?? '')
  const selector = JSON.stringify(action.selector ?? '')
  const condition =
    action.mode === 'text'
      ? `(document.body && document.body.innerText || '').indexOf(${text}) >= 0`
      : action.mode === 'textGone'
        ? `(document.body && document.body.innerText || '').indexOf(${text}) < 0`
        : `!!document.querySelector(${selector})`
  const label =
    action.mode === 'text'
      ? `文字「${action.text ?? ''}」出现`
      : action.mode === 'textGone'
        ? `文字「${action.text ?? ''}」消失`
        : `元素 ${action.selector ?? ''} 出现`
  const expr = `new Promise((resolve) => {
    const t0 = Date.now()
    const tick = () => {
      let hit = false
      try { hit = ${condition} } catch (e) { hit = false }
      if (hit) return resolve('ok')
      if (Date.now() - t0 > ${deadline}) return resolve('timeout')
      setTimeout(tick, 100)
    }
    tick()
  })`
  const res = await deps.evaluate(expr)
  if (res === 'ok') return { ok: true, text: `已等到：${label}`, error: '' }
  return { ok: false, text: '', error: `等了 30 秒还没等到：${label}` }
}
