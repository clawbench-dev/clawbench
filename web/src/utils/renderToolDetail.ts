// Custom rendering for tool_use block details in chat messages.
// All backends normalize tool names and input field names in their parsers,
// so we can assume canonical field names here: file_path, command, old_string, etc.
//
// The 40+ per-tool renderers used to live in this file. They are now declared by
// `web/src/chatRenderers/<family>/index.ts` (contract: utils/renderModuleTypes.ts,
// registry + directory discovery: utils/renderModule.ts) and only DISPATCHED
// here, so every module/component/test that imports from this file keeps working
// unchanged. What stays: the tool_use renderer table itself, the JSON fallback,
// the annotation pass, and the ask-card / permission-card DOM state machines
// (they are shared by the chat list, the detail drawer and the diff drawer, and
// belong to no single tool).

import { highlightCode } from './globals.ts'
import { appLog } from '@/utils/appLog'

const TAG = 'renderToolDetail'
import { gt } from '@/composables/useLocale'
import { verifyFilePaths } from '@/composables/useFilePathAnnotation.ts'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation.ts'
import { isShareMode } from '@/share/shareMode'
import { getSessionId } from '@/composables/useSessionIdentity.ts'
import { COPY_ICON_SVG, copyWithFlash } from '@/utils/copyButton.ts'
import { getAskState, patchAskState } from '@/utils/askQuestionState.ts'
import { useToast } from '@/composables/useToast'
import { annotateToolHtml } from '@/utils/annotateToolHtml.ts'
import type { ToolBlockCtx, ToolOutputCtx } from '@/utils/renderModuleTypes.ts'
import { bareToolNameOfBinding, isAutoExpandTool, renderDecls } from '@/utils/renderModule.ts'
import {
  WRAP_ICON_SVG,
  PERMISSION_OK_ICON_SVG,
  PERMISSION_DENY_ICON_SVG,
  type ToolInput,
  classifyAskQuestionsInput,
  renderJsonFallback,
  renderCodeOutput,
  collectInputAnnotations,
  collectOutputAnnotations,
  clearInputAnnotations,
  clearOutputAnnotations,
  drainInputAnnotations,
  drainOutputAnnotations,
} from '@/utils/toolRenderKit.ts'

export type { ToolBlockCtx, ToolOutputCtx }

// ────────────────────────────────────────────────────────────
// Shared SVG icons for tool content headers
// ────────────────────────────────────────────────────────────
// COPY_ICON_SVG comes from utils/copyButton.ts — the single source shared with
// components/common/CopyButton.vue and the code/table block headers.
//
// The wrap / permission / mode-switch glyphs are inlined where the HTML string
// is built, so they live in utils/toolRenderKit.ts (the leaf module the render
// declarations share) and are re-exported here.

// Exported for reuse by ToolDetailDrawer.vue (avoid duplicating SVG constants)
export { COPY_ICON_SVG, WRAP_ICON_SVG, PERMISSION_OK_ICON_SVG, PERMISSION_DENY_ICON_SVG }

// The ask-question input classifier and its result kind are needed by the
// AskUserQuestion declaration too, so the implementation lives in the kit and is
// re-exported here under the same names.
export type { AskQuestionInputKind } from '@/utils/toolRenderKit.ts'
export { classifyAskQuestionsInput }

/**
 * True when a tool input carries at least one renderable AskUserQuestion question.
 * Kept as a convenience over classifyAskQuestionsInput for callers that only need
 * the boolean.
 */
export function hasRenderableAskQuestions(input: unknown): boolean {
  return classifyAskQuestionsInput(input) === 'valid'
}

// ────────────────────────────────────────────────────────────
// Tool registries (renderer + action handler + auto-expand)
// ────────────────────────────────────────────────────────────
// Three parallel registries for tool customization:
//   TOOL_RENDERERS       — specialized HTML rendering for tool detail area
//   TOOL_ACTION_HANDLERS — interactive click handling inside v-html content
//   TOOL_AUTO_EXPAND     — tools whose detail area should auto-expand
//
// All lookups are case-insensitive. New tools register once;
// no changes needed in generic components (ContentBlocks, ChatPanel).
//
// The built-in tools are registered further down, straight from the render
// declarations in web/src/chatRenderers/* (see 「Built-in render declarations」),
// so a family module is the only place a built-in tool's rendering is written.
// The auto-expand set lives in utils/renderModule.ts next to the declarations.

export type ToolRenderer = (input: ToolInput, blockCtx?: ToolBlockCtx) => string

export type ToolActionHandler = (
  event: Event,
  /**
   * Forward an event to the host component. `payload` is the event's primary
   * value; `detail` carries an optional secondary value — currently the ask
   * card key an answer came from, so a failed send can revert its submitted
   * flag (see revertAskSubmission).
   */
  emit: (type: string, payload?: unknown, detail?: unknown) => void
) => boolean

// Maps, not plain objects: the tool name comes from the agent, and with an
// object lookup `TOOL_RENDERERS['constructor']` resolves to `Object` and was then
// called as a renderer. Same trap as utils/toolNames.ts:100-108.
const TOOL_RENDERERS: Map<string, ToolRenderer> = new Map()
const TOOL_ACTION_HANDLERS: Map<string, ToolActionHandler> = new Map()

/**
 * Register a renderer for a tool type.
 * Tool names are matched case-insensitively.
 */
export function registerToolRenderer(toolName: string, renderer: ToolRenderer) {
  TOOL_RENDERERS.set(toolName.toLowerCase(), renderer)
}

/**
 * Register an action handler for a tool type.
 * Tool names are matched case-insensitively.
 */
export function registerToolActionHandler(toolName: string, handler: ToolActionHandler) {
  TOOL_ACTION_HANDLERS.set(toolName.toLowerCase(), handler)
}

/**
 * Dispatch a click event to the registered tool action handler.
 * Returns true if a handler consumed the event, false otherwise.
 */
export function handleToolAction(toolName: string, event: Event, emit: (type: string, payload?: unknown) => void): boolean {
  const handler = TOOL_ACTION_HANDLERS.get(toolName.toLowerCase())
  if (!handler) return false
  return handler(event, emit)
}

/**
 * Handle tool content header button clicks (copy + wrap toggle).
 * Works on the tool-content-wrap elements added by renderEditDiff,
 * renderWritePreview, renderReadPreview, and renderNotebookEdit.
 *
 * Call from ToolDetailDrawer's handleBodyClick before other handlers.
 * @returns true if the click was handled (caller should return early)
 */
export function handleToolContentHeaderClick(event: MouseEvent): boolean {
  const target = event.target as HTMLElement
  const btn = target.closest('.tool-content-copy-btn, .tool-content-wrap-btn') as HTMLElement | null
  if (!btn) return false

  event.preventDefault()
  event.stopPropagation()

  const wrapper = btn.closest('.tool-content-wrap') as HTMLElement | null
  if (!wrapper) return true

  const action = btn.getAttribute('data-action')

  if (action === 'copy') {
    // Find the content element to extract text from
    const contentSelector = btn.getAttribute('data-content-selector') || ''
    const contentEl = contentSelector ? wrapper.querySelector(contentSelector) : wrapper
    const text = contentEl?.textContent || ''
    // Shared path: guards re-entry, copies, and swaps the glyph for a check.
    copyWithFlash(btn, text)
  } else if (action === 'wrap') {
    wrapper.classList.toggle('word-wrap')
    btn.classList.toggle('is-wrapped')
    const isWrapped = wrapper.classList.contains('word-wrap')
    btn.setAttribute('title', isWrapped ? gt('toolDetailBlock.wrapOn') : gt('toolDetailBlock.wrapOff'))
    btn.setAttribute('aria-label', isWrapped ? gt('toolDetailBlock.wrapOn') : gt('toolDetailBlock.wrapOff'))
  }

  return true
}

/**
 * Check if a tool type should auto-expand its detail area
 * (bypass the normal click-to-expand toggle).
 */
export function shouldAutoExpandTool(toolName: string): boolean {
  return isAutoExpandTool(toolName)
}

/**
 * Format tool_use input for display in the expanded tool detail area.
 * Looks up the tool name in the renderer registry; falls back to JSON.
 */
export function formatToolInput(input: unknown, toolName?: string, blockCtx?: ToolBlockCtx): string {
  // Clear pending input annotations from any previous render
  clearInputAnnotations()
  let html: string
  const renderer = toolName ? TOOL_RENDERERS.get(toolName.toLowerCase()) : undefined
  if (renderer && input && typeof input === 'object') {
    html = renderer(input as ToolInput, blockCtx)
  } else {
    html = renderJsonFallback(input)
  }
  return annotateAndCollect(html, 'input')
}

// ── Tool output renderer registry ──

type ToolOutputRenderer = (output: string, ctx?: ToolOutputCtx) => string
const TOOL_OUTPUT_RENDERERS: Map<string, ToolOutputRenderer> = new Map()

/**
 * Register an output renderer for a tool type.
 * Tool names are matched case-insensitively.
 */
function registerToolOutputRenderer(toolName: string, renderer: ToolOutputRenderer) {
  TOOL_OUTPUT_RENDERERS.set(toolName.toLowerCase(), renderer)
}

/**
 * Run the shared annotation pass over a renderer's HTML and accumulate what it
 * found for the caller's later verification.
 *
 * Every renderer builds its own markup, and several of them (Bash commands,
 * Grep results, `ls` listings, the JSON fallback) contain paths, ports and
 * commit ids that used to render as dead text. Doing it here — once, at the
 * two public entry points — means a new tool renderer inherits the behaviour
 * without remembering to wire it up.
 */
function annotateAndCollect(html: string, scope: 'input' | 'output'): string {
  if (!html) return html
  const { html: annotated, detectedPaths, detectedSHAs } = annotateToolHtml(html)
  if (scope === 'input') {
    collectInputAnnotations(detectedPaths, detectedSHAs)
  } else {
    collectOutputAnnotations(detectedPaths, detectedSHAs)
  }
  return annotated
}

/**
 * After tool input/output HTML is inserted into the DOM, call this to verify
 * file path and commit hash annotations detected during rendering.
 * @param scope 'input' or 'output' — which accumulator to drain
 * @param containerEl the specific DOM element to scope verification to
 */
export function verifyToolOutputAnnotations(scope: 'input' | 'output', containerEl: HTMLElement): void {
  // Drain accumulators
  const { paths, shas } = scope === 'input' ? drainInputAnnotations() : drainOutputAnnotations()
  const uniquePaths = [...new Set(paths)]
  const uniqueSHAs = [...new Set(shas)]
  if (uniquePaths.length === 0 && uniqueSHAs.length === 0) return
  // nextTick so the HTML is in the DOM before we query
  import('vue').then(({ nextTick }) => {
    nextTick(() => {
      if (uniquePaths.length > 0) verifyFilePaths(uniquePaths, containerEl)
      if (uniqueSHAs.length > 0) verifyCommitHashes(uniqueSHAs, containerEl)
    })
  })
}

/**
 * Try to parse output as JSON and pretty-print with syntax highlighting.
 * If parsing fails, treat as plain text.
 * Note: localhost URL annotation is skipped for highlighted JSON because hljs
 * splits string values into <span> tokens, and regex-based annotation would
 * produce invalid HTML by inserting tags mid-span.
 */
function renderSmartOutput(output: string): string {
  const trimmed = output.trim()
  // Try JSON parse + pretty print with highlighting
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
    try {
      const parsed = JSON.parse(trimmed)
      const pretty = JSON.stringify(parsed, null, 2)
      const highlighted = highlightCode(pretty, 'json')
      return `<div class="tool-output-content"><pre>${highlighted}</pre></div>`
    } catch {
      // Not valid JSON, treat as plain text
    }
  }
  return renderCodeOutput(output)
}

/**
 * Format tool execution output for display in the expanded tool detail area.
 * Renders output text with appropriate styling based on tool type.
 * Uses the tool output renderer registry for type-specific formatting.
 * Falls back to smart output (JSON pretty-print or plain text) for unregistered tools.
 *
 * `annotate` opts into the reference-annotation pass. It defaults to TRUE, and
 * callers rendering a STILL-RUNNING tool must pass false: output grows token by
 * token, the host re-renders on every update, and the pass costs time
 * proportional to the text — five full-document walks (one per annotator) plus
 * a parse and a re-serialize, on a fragment that can reach the backend's 50 KB
 * output cap. Annotating a half-written output also produces chips for paths
 * the model has not finished writing.
 *
 * The default is `true` rather than `false` so a forgotten call site
 * over-annotates rather than silently losing the feature; every streaming call
 * site is pinned by a test.
 *
 * `input` is forwarded to the renderer (see ToolOutputCtx) — pass the tool's
 * input whenever it is known, or results that reference their request (the
 * ViewImage preview) cannot be rendered.
 */
export function formatToolOutput(output: string, toolName?: string, { annotate = true, input }: { annotate?: boolean; input?: ToolInput } = {}): string {
  if (!output) return ''
  // Clear pending output annotations from any previous render
  clearOutputAnnotations()
  // Check for a registered output renderer
  const renderer = toolName ? TOOL_OUTPUT_RENDERERS.get(toolName.toLowerCase()) : undefined
  // Fallback: smart output (detect JSON vs plain text)
  const html = renderer ? renderer(output, { input }) : renderSmartOutput(output)
  return annotate ? annotateAndCollect(html, 'output') : html
}

// ── Built-in render declarations → the registries above ──
//
// `renderDecls()` is everything discovered in web/src/chatRenderers/* — one
// directory per tool family, picked up by the glob in utils/renderModule.ts.
// Each declaration names its bindings and the code that draws them; this loop is
// the ONLY place that turns that into the per-tool tables above, so a new
// built-in tool needs no line here.
//
// A declaration covers one render function, not one family: a family whose tools
// have different shapes (Read shows file contents, Write shows a status badge)
// declares one entry per shape, each with its own bindings and output renderer.
for (const decl of renderDecls()) {
  for (const binding of decl.bindings) {
    const toolName = bareToolNameOfBinding(binding)
    if (!toolName) continue
    if (decl.renderInput) registerToolRenderer(toolName, decl.renderInput)
    if (decl.renderOutput) registerToolOutputRenderer(toolName, decl.renderOutput)
    if (decl.onAction) registerToolActionHandler(toolName, decl.onAction)
  }
}

// ── AskUserQuestion action handler ──

// Helper: fetch current session ID from the global singleton
function getCurrentSessionId(): string {
  return getSessionId()
}

// Helper: call the permission respond API
async function respondPermission(sessionId: string, toolCallId: string, optionId: string, cancelled: boolean): Promise<boolean> {
  // Anonymous share page: there is no session to respond to and the endpoint is
  // auth-protected. Guarding the single POST choke point covers every caller
  // (chat list, tool drawer, diff drawer) instead of three separate call sites.
  if (isShareMode()) return false

  try {
    const resp = await fetch('/api/ai/permission/respond', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId, toolCallId, optionId, cancelled }),
    })
    return resp.ok
  } catch (e) {
    appLog.e(TAG, 'permission respond failed:', e)
    return false
  }
}

/**
 * Call the elicitation respond API — the answer to a blocking ACP
 * `elicitation/create` (see submitElicitation).
 *
 * Three outcomes, because they need different recovery:
 *   ok    — the agent got the answer;
 *   gone  — the server no longer has the request (404: timed out, or the turn
 *           ended first), so the card must switch to the chat-message exit;
 *   error — transient (network / 5xx); the card stays live so a retry can
 *           still deliver the answer over the RPC.
 */
async function respondElicitation(
  sessionId: string,
  elicitationId: string,
  content: Record<string, unknown>,
): Promise<'ok' | 'gone' | 'error'> {
  if (isShareMode()) return 'error'

  try {
    const resp = await fetch('/api/ai/elicitation/respond', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sessionId, elicitationId, content }),
    })
    if (resp.ok) return 'ok'
    return resp.status === 404 ? 'gone' : 'error'
  } catch (e) {
    appLog.e(TAG, 'elicitation respond failed:', e)
    return 'error'
  }
}

/** The key identifying an ask card's answer state, from its container. */
function askKeyOf(view: Element): string {
  return (view as HTMLElement).dataset?.askKey || ''
}

/**
 * Every per-question supplementary-note field in the card, in DOM order.
 *
 * The card renders one box inside each question item, so a multi-question card
 * has several. Rendered as <textarea>s so a note can wrap onto several lines;
 * typed as HTMLTextAreaElement for the height control in
 * fitAskSupplementaryInput. Every call site only touches `value`/`disabled`,
 * which the two elements share.
 */
function askSupplementaryFields(view: Element): HTMLTextAreaElement[] {
  return [...view.querySelectorAll('.ask-supplementary-input')] as HTMLTextAreaElement[]
}

/** The note field belonging to one question item, if that question offers one. */
function askSupplementaryFieldOfItem(item: Element): HTMLTextAreaElement | null {
  return item.querySelector('.ask-supplementary-input') as HTMLTextAreaElement | null
}

/**
 * Grow the supplementary field to fit its content, capped at 6 lines.
 *
 * A textarea does not auto-grow on its own, and `rows="1"` would clip everything
 * past the first line. The height is driven by the element's own computed
 * line-height/padding so it stays correct when the type scale changes, and the
 * cap comes from CSS max-height — setting `height` to the measured scrollHeight
 * lets the browser clamp it and turn on the internal scrollbar past 6 lines.
 *
 * `scrollHeight === 0` means the element has no layout box (jsdom, or a card
 * inside a display:none panel). Bailing out leaves the CSS one-line height
 * intact; writing 0 would collapse the field.
 */
const ASK_SUPPLEMENTARY_MAX_LINES = 6

function fitAskSupplementaryInput(el: HTMLTextAreaElement | null): void {
  if (!el) return
  const scrollHeight = el.scrollHeight
  if (!scrollHeight) return
  const computed = getComputedStyle(el)
  const lineHeight = parseFloat(computed.lineHeight) || 18
  const paddingTop = parseFloat(computed.paddingTop) || 0
  const paddingBottom = parseFloat(computed.paddingBottom) || 0
  const maxHeight = lineHeight * ASK_SUPPLEMENTARY_MAX_LINES + paddingTop + paddingBottom
  // Reset first: with `height` still at the previous value, scrollHeight can
  // only ever grow — deleting a line would leave the box too tall.
  el.style.height = 'auto'
  el.style.height = Math.min(el.scrollHeight, maxHeight) + 'px'
}

/**
 * Read the current selection out of the DOM, keyed by question index.
 * Question index comes from `data-qi` (assigned by renderAskUserQuestion for
 * every option, in both single and merged cards), so the mapping is stable
 * regardless of how many questions the card holds.
 */
function readSelectedFromDom(view: Element): Record<string, string[]> {
  const out: Record<string, string[]> = {}
  const options = view.querySelectorAll('.ask-question-option.selected')
  for (const opt of options) {
    const el = opt as HTMLElement
    const qi = el.dataset.qi ?? '0'
    const label = el.dataset.label ?? ''
    if (!out[qi]) out[qi] = []
    out[qi].push(label)
  }
  return out
}

/**
 * Read the current note of every question out of the DOM, keyed by question
 * index (`data-qi`). Empty notes are omitted so the map only carries text that
 * is actually part of the answer.
 */
function readSupplementaryFromDom(view: Element): Record<string, string> {
  const out: Record<string, string> = {}
  for (const input of askSupplementaryFields(view)) {
    if (!input.value) continue
    out[input.dataset.qi ?? '0'] = input.value
  }
  return out
}

/**
 * Persist the card's current answer state into the module-level store.
 * Called after every user interaction with the card so a later re-render can
 * rebuild it (see askQuestionState.ts for why the state cannot stay in the DOM).
 */
function persistAskState(view: Element): void {
  const key = askKeyOf(view)
  if (!key) return
  patchAskState(key, {
    selected: readSelectedFromDom(view),
    supplementary: readSupplementaryFromDom(view),
  })
}

/**
 * Rebuild a freshly-rendered ask card from the stored answer state.
 *
 * The card body is produced by `v-html` from an HTML string, so any re-render
 * that changes that string (a loadHistory reload after switching tabs or
 * backgrounding the app, a merged-card branch flip, a list remount) replaces
 * the subtree — discarding the user's selection, note and submitted flag. This
 * runs after such an update and writes the stored state back into the DOM.
 *
 * A no-op when the card has no key or the user never touched it, so it is safe
 * (and cheap) to call on every update, including during streaming.
 */
export function restoreAskStateFromStore(view: Element): void {
  const key = askKeyOf(view)
  if (!key) return
  const state = getAskState(key)
  if (!state) return

  // 1. Selection — restore the `.selected` class. The indicator itself is a
  //    CSS-drawn box that reads that class, so there is no glyph to write and
  //    the same code covers both single- and multi-select cards.
  const options = view.querySelectorAll('.ask-question-option')
  for (const opt of options) {
    const el = opt as HTMLElement
    const labels = state.selected[el.dataset.qi ?? '0'] ?? []
    const isSelected = labels.includes(el.dataset.label ?? '')
    el.classList.toggle('selected', isSelected)
  }

  // 2. Supplementary text. Each note box belongs to one question (`data-qi`),
  //    and a restored multi-line note needs its height re-fitted — the freshly
  //    rendered one is rows="1".
  const noteInputs = askSupplementaryFields(view)
  for (const input of noteInputs) {
    const value = state.supplementary[input.dataset.qi ?? '0'] ?? ''
    if (input.value !== value) input.value = value
    fitAskSupplementaryInput(input)
  }

  // 3. Submitted — mirror the terminal look the handler applies on submit:
  //    badge class, non-interactive options, disabled input, disabled submit.
  if (state.submitted) {
    view.classList.add('ask-submitted')
    for (const opt of options) {
      const el = opt as HTMLElement
      el.style.pointerEvents = 'none'
      if (!el.classList.contains('selected')) el.style.opacity = 'var(--opacity-disabled)'
    }
    for (const input of noteInputs) {
      input.disabled = true
      input.style.opacity = 'var(--opacity-muted)'
    }
    const submitBtn = view.querySelector('.ask-question-submit') as HTMLButtonElement | null
    const recommendBtn = view.querySelector('.ask-question-recommend') as HTMLElement | null

    if (state.viaRecommend) {
      // The Recommend path never picks an option, so there is nothing to dim
      // and the Submit button is hidden rather than relabelled.
      if (submitBtn) {
        submitBtn.disabled = true
        submitBtn.style.display = 'none'
      }
      if (recommendBtn) {
        recommendBtn.textContent = gt('tool.askUser.recommended')
        recommendBtn.style.pointerEvents = 'none'
      }
      return
    }

    if (submitBtn) {
      submitBtn.disabled = true
      submitBtn.textContent = gt('tool.askUser.submitted')
    }
    if (recommendBtn) {
      recommendBtn.textContent = gt('tool.askUser.recommended')
      recommendBtn.style.pointerEvents = 'none'
    }
    return
  }

  // Not submitted — the store is the authority. A freshly rebuilt card is
  // already answerable, but a card that was submitted and then reverted (a
  // failed send) still carries the terminal DOM; makeAskViewAnswerable resets
  // it and recomputes whether the restored answer re-enables Submit (a note
  // alone is a valid answer).
  makeAskViewAnswerable(view)
}

/**
 * Restore every keyed ask card inside a `v-html` container.
 *
 * This is the entry point the components call from their update hook. It is
 * deliberately cheap for containers without an ask card — the hook fires on
 * every streaming frame, and the overwhelmingly common case is "no card, or a
 * card the user never touched".
 */
export function restoreAskStatesInContainer(container: Element): void {
  const views = container.querySelectorAll('.ask-question-view[data-ask-key]')
  for (const view of views) {
    restoreAskStateFromStore(view)
  }
}

/**
 * Reset a card's DOM back to the answerable state, undoing a submission.
 *
 * Submitting writes terminal state directly into the DOM (.ask-submitted, dead
 * pointer events, dimmed options, a disabled input, a "Submitted" label). When
 * that submission has to be undone — a failed send, or a rebuild against a
 * store that no longer says submitted — every one of those must be reversed,
 * otherwise the card looks and behaves answered even though it is not, and the
 * user has no way to retry.
 */
function makeAskViewAnswerable(view: Element): void {
  view.classList.remove('ask-submitted')

  for (const opt of view.querySelectorAll('.ask-question-option')) {
    const el = opt as HTMLElement
    el.style.pointerEvents = ''
    el.style.opacity = ''
  }

  for (const input of askSupplementaryFields(view)) {
    input.disabled = false
    input.style.opacity = ''
  }

  const submitBtn = view.querySelector('.ask-question-submit') as HTMLButtonElement | null
  if (submitBtn) {
    submitBtn.textContent = gt('tool.askUser.submit')
    // The Recommend path hides the Submit button instead of relabelling it —
    // restore visibility, or a reverted recommend card stays unanswerable.
    submitBtn.style.display = ''
  }

  const recommendBtn = view.querySelector('.ask-question-recommend') as HTMLElement | null
  if (recommendBtn) {
    recommendBtn.textContent = gt('tool.askUser.recommend')
    recommendBtn.style.pointerEvents = ''
  }

  // The user's answer is still in the DOM, so Submit is usually re-enabled.
  updateAskSubmitState(view)
}

/**
 * Undo the submitted flag after a FAILED send, keeping the user's work.
 *
 * The submitted flag is persisted (see the submit branch) so an answered card
 * stays answered across a reload. But when the reply never reached the backend
 * the user must be able to try again — and a persisted flag would otherwise
 * leave the card permanently marked submitted with no way back. This restores
 * it to answerable while preserving the selection and the note, so retrying is
 * a single tap.
 *
 * Clears BOTH the store and the live DOM. Clearing only the store left the
 * rendered card stuck in its submitted look with dead controls — the retry the
 * revert exists to enable was still impossible. Found by end-to-end testing.
 *
 * Every rendered instance of the card is released, because the chat list and
 * the tool-detail drawer can show the same card at the same time.
 *
 * A no-op for a card the user never touched.
 */
export function revertAskSubmission(key: string): void {
  if (!key) return
  const state = getAskState(key)
  if (!state?.submitted) return
  // `viaRecommend` is cleared for us — the store only keeps it while submitted
  // (see patchAskState), so no rebuild can re-apply the recommend styling.
  patchAskState(key, { submitted: false })

  // Match by dataset rather than a selector: the key contains '|' and ':', and
  // comparing values avoids any selector-escaping pitfalls.
  for (const view of document.querySelectorAll('.ask-question-view[data-ask-key]')) {
    if ((view as HTMLElement).dataset?.askKey === key) makeAskViewAnswerable(view)
  }
}

/**
 * Whether an ask card can be submitted at all: every question has an answer.
 *
 * One predicate, because two paths gate the same action: the Submit button's
 * `disabled` and the Ctrl/Cmd+Enter shortcut. They were written separately and
 * disagreed — the button demanded EVERY question, the shortcut accepted any one
 * — so a multi-question card could be submitted half-answered from the
 * keyboard, and `submitAskView` then marked it terminal, permanently locking the
 * remaining questions. The user got no error: the card just said "Submitted".
 *
 * "Answered" means the question has a selected option OR a non-empty note in
 * ITS OWN supplementary box. The note is a valid substitute answer (that is how
 * a free-text question is answered at all); because the box now lives inside
 * the question item, there is no ambiguity about which question it answers.
 *
 * A card with no questions (a malformed/empty card renders no actions row at
 * all) counts as answered, matching the historical button state; `submitAskView`
 * still refuses to send when there is no answer.
 */
function askViewReady(view: Element): boolean {
  const items = view.querySelectorAll('.ask-question-item')
  for (const item of items) {
    if (item.querySelector('.ask-question-option.selected')) continue
    if (!askSupplementaryFieldOfItem(item)?.value?.trim()) return false
  }
  return true
}

export function updateAskSubmitState(view: Element) {
  // Re-fit here too: this runs on every note input and on every restore, which
  // are the two moments a textarea's content can change behind a fixed height.
  for (const input of askSupplementaryFields(view)) fitAskSupplementaryInput(input)
  const submitBtn = view.querySelector('.ask-question-submit') as HTMLButtonElement | null
  if (submitBtn) {
    submitBtn.disabled = !askViewReady(view)
  }
}

registerToolActionHandler('AskUserQuestion', (event, emit) => {
  const target = event.target as HTMLElement

  // Option click
  const optionEl = target.closest('.ask-question-option') as HTMLElement | null
  if (optionEl) {
    event.stopPropagation()
    event.preventDefault()
    const view = optionEl.closest('.ask-question-view')
    // An answered elicitation card is a record: the pending request is gone, so
    // a click must not pretend a new selection can still be sent.
    if (view && (view as HTMLElement).dataset?.readonly === '1') return true
    if (view && !view.classList.contains('ask-submitted')) {
      const multiSelect = (optionEl.closest('.ask-question-item') as HTMLElement | null)?.dataset.multi === 'true'

      // Selection is expressed ONLY through the `.selected` class — the
      // indicator is a CSS-drawn box that reads it (see web/css/components.css).
      // Nothing to write into the DOM beyond the class.
      if (multiSelect) {
        optionEl.classList.toggle('selected')
      } else {
        // Single-select: clicking the already-selected option clears it (deselect),
        // otherwise it becomes the sole selection. This lets a user undo a mis-tap
        // without being forced to pick another option.
        const wasSelected = optionEl.classList.contains('selected')
        const siblings = optionEl.parentElement!.querySelectorAll('.ask-question-option')
        for (const s of siblings) {
          s.classList.remove('selected')
        }
        if (!wasSelected) {
          optionEl.classList.add('selected')
        }
      }

      updateAskSubmitState(view)
      persistAskState(view)
      // Move focus onto the card itself so Ctrl/Cmd+Enter works immediately
      // after a mouse pick. Without this the options (plain <div>s) leave focus
      // on <body> and the keydown never reaches the card container — the
      // shortcut silently did nothing until the user clicked into the note
      // field. Deliberately the CARD, not the note field: focusing the textarea
      // would open the soft keyboard on mobile and put the caret somewhere the
      // user did not ask for.
      focusAskView(view)
    }
    return true
  }

  // Recommend click
  const recommendBtn = target.closest('.ask-question-recommend') as HTMLElement | null
  if (recommendBtn) {
    event.stopPropagation()
    event.preventDefault()
    const view = recommendBtn.closest('.ask-question-view')
    if (view && !view.classList.contains('ask-submitted')) {
      // Mark as submitted
      view.classList.add('ask-submitted')
      const allOptions = view.querySelectorAll('.ask-question-option')
      for (const opt of allOptions) {
        ;(opt as HTMLElement).style.pointerEvents = 'none'
      }
      const submitBtn = view.querySelector('.ask-question-submit') as HTMLButtonElement | null
      if (submitBtn) {
        submitBtn.disabled = true
        submitBtn.style.display = 'none'
      }
      for (const input of askSupplementaryFields(view)) {
        input.disabled = true
        input.style.opacity = 'var(--opacity-muted)'
      }
      recommendBtn.textContent = gt('tool.askUser.recommended')
      recommendBtn.style.pointerEvents = 'none'

      // Record the terminal state before emitting, exactly as the Submit branch
      // does — otherwise a re-render silently resurrects the card as answerable
      // and the button label reverts to "Recommend". `viaRecommend` is what
      // lets a rebuild reproduce THIS terminal look rather than Submit's.
      //
      // No card key is sent with the emit: the prompt text ("Which one do you
      // recommend?") is not an answer to the card, so there is nothing to revert
      // if the send fails — the user can simply ask again.
      patchAskState(askKeyOf(view), { selected: readSelectedFromDom(view), submitted: true, viaRecommend: true })

      emit('send-message', gt('tool.askUser.recommendAsk'))
    }
    return true
  }

  // Submit click
  const submitBtn = target.closest('.ask-question-submit') as HTMLElement | null
  if (submitBtn) {
    event.stopPropagation()
    event.preventDefault()
    const view = submitBtn.closest('.ask-question-view')
    if (view) submitAskView(view, emit)
    return true
  }

  // Not an AskUserQuestion-specific click — fall through
  return false
})

/**
 * Move keyboard focus onto an ask card.
 *
 * The card is a `v-html` string, so its options are plain `<div>`s: clicking one
 * moves focus nowhere, leaving it on `<body>`. A keydown fired there bubbles
 * only up to `<body>` and never reaches the container the shortcut is bound to,
 * so Ctrl/Cmd+Enter after a mouse pick did nothing at all. The card carries
 * `tabindex="-1"` so it can receive that focus programmatically.
 *
 * Guarded by `preventScroll`: focusing an element scrolls it into view by
 * default, and the card is already on screen — the jump would be a visible
 * twitch in the message list.
 *
 * A no-op where focus cannot move (jsdom without a layout, or a card inside a
 * hidden panel), which is fine: the shortcut then behaves as it did before.
 */
function focusAskView(view: Element): void {
  const el = view as HTMLElement
  if (typeof el.focus !== 'function') return
  el.focus({ preventScroll: true })
}

/**
 * Put the card into its terminal ("submitted") look.
 *
 * Shared by the ordinary path and the elicitation path: both end with a card
 * that must not accept a second answer, and the DOM state (dead pointer events,
 * dimmed unselected options, disabled note, relabelled button) is identical.
 */
function markAskViewSubmitted(view: Element): void {
  view.classList.add('ask-submitted')
  const allOptions = view.querySelectorAll('.ask-question-option')
  for (const opt of allOptions) {
    ;(opt as HTMLElement).style.pointerEvents = 'none'
    if (!opt.classList.contains('selected')) {
      ;(opt as HTMLElement).style.opacity = 'var(--opacity-disabled)'
    }
  }
  for (const input of askSupplementaryFields(view)) {
    input.disabled = true
    input.style.opacity = 'var(--opacity-muted)'
  }
  const submitBtn = view.querySelector('.ask-question-submit') as HTMLButtonElement | null
  if (submitBtn) {
    submitBtn.textContent = gt('tool.askUser.submitted')
    submitBtn.disabled = true
  }
}

/**
 * Put the card into its terminal state AND record that in the answer store.
 *
 * One implementation for every exit of the card (chat message, live
 * elicitation): the terminal look and the persisted `submitted` flag must never
 * drift apart, and the store is what keeps a card from coming back answerable
 * after a re-render.
 *
 * Recorded BEFORE the send and deliberately NOT cleared on success: the card
 * must still render as submitted after a reload, and `restoreAskStateFromStore`
 * bails out entirely when no state exists — dropping it would resurrect the very
 * bug the store exists to prevent. Entries are swept when the session is
 * archived/destroyed (see useSessionManager). On a FAILED send the caller
 * reverts it (see revertAskSubmission), keeping the selection and note for a
 * retry.
 *
 * Returns the card key (empty when the card has no identity).
 */
function commitAskSubmission(view: Element): string {
  markAskViewSubmitted(view)
  const cardKey = askKeyOf(view)
  patchAskState(cardKey, {
    selected: readSelectedFromDom(view),
    supplementary: readSupplementaryFromDom(view),
    submitted: true,
  })
  return cardKey
}

/**
 * Answer a live ACP elicitation: turn the card's selection into the
 * `{property: answer}` object the agent's JSON-schema form expects and post it.
 *
 * Content is keyed by `data-key` (the schema property name) and valued by
 * `data-value` (the schema `const`), never by the visible label — the two only
 * coincide by convention.
 *
 * Each question has its own note box, so a note is always attributable: it
 * becomes the question's "other" value (`customKey`) when the form has one, or
 * the answer itself for a free-text question. A multiple-choice question
 * without a companion field gets no box at all (see noteDeliverableFor) — the
 * agent rejects free text there ("Invalid option for form field: …").
 *
 * When the server says the request is gone, the answer is NOT re-submitted as
 * a chat message: the turn that asked is usually still running, so the message
 * would land in the queue and later arrive as a user message nobody composed.
 * The card goes back to its answerable look and the user is told why.
 */
function submitElicitation(
  view: Element,
  elicitationId: string,
): boolean {
  const content: Record<string, unknown> = {}
  const items = view.querySelectorAll('.ask-question-item')
  for (const item of items) {
    const el = item as HTMLElement
    const key = el.dataset.key || ''
    if (!key) continue
    const values = [...item.querySelectorAll('.ask-question-option.selected')]
      .map(o => (o as HTMLElement).dataset.value ?? (o as HTMLElement).dataset.label ?? '')
      .filter(v => v !== '')
    if (values.length > 0) {
      content[key] = el.dataset.multi === 'true' ? values : values[values.length - 1]
    }

    const note = askSupplementaryFieldOfItem(el)?.value?.trim() || ''
    if (!note) continue
    const customKey = el.dataset.customKey || ''
    if (customKey) content[customKey] = note
    // A free-text question (a schema property with no options) has no companion
    // field — the note IS its answer. Without this the card would show an
    // enabled Submit that silently sends nothing.
    //
    // A multiple-choice question is the opposite case: the note is NOT one of
    // its options, and the agent rejects it outright. Never let it stand in for
    // a choice the user did not make — `askViewReady` already keeps Submit
    // locked, this is the wire-payload guard for the same rule.
    else if (content[key] === undefined && !el.querySelector('.ask-question-option')) {
      content[key] = note
    }
  }

  if (Object.keys(content).length === 0) return false

  const cardKey = commitAskSubmission(view)

  // The session id rides on the tool-detail container (same source the
  // PermissionApproval card uses); the global singleton is the fallback for
  // hosts that do not wrap the card in one.
  const toolDetail = view.closest('.tool-detail') as HTMLElement | null
  const sessionId = toolDetail?.dataset?.sessionId || getCurrentSessionId()

  void respondElicitation(sessionId, elicitationId, content).then(result => {
    if (result === 'ok') return
    // Undo the terminal look first, so the card never silently claims to be
    // answered when nothing was delivered.
    if (cardKey) revertAskSubmission(cardKey)
    else makeAskViewAnswerable(view)
    if (result !== 'gone') return
    // The request no longer exists, but the card still looked live: the agent
    // cancelled its own question (OpenCode times it out) or it was answered on
    // another client, and the agent has already moved on. Deliberately NOT
    // re-submitted as a chat message: the turn that asked is normally still
    // running, so the message would queue behind it and be delivered later as a
    // user message the user never wrote — the "extra queued message" reported
    // on OpenCode's blocking question. The selection stays on the reverted card;
    // the user decides whether to say it again themselves.
    useToast().show(gt('tool.askUser.expired'), { icon: 'warning', type: 'info' })
  })

  return true
}

/**
 * The question text that heads one answer block in the submitted message.
 *
 * Read back from the rendered card rather than from the tool input: this is the
 * same string the user just read, so the answer and the question cannot drift.
 * Whitespace is collapsed because a heading sits on one Markdown line, and a
 * multi-line question would break the bold run. Falls back to the short header
 * (a question with no body) and then to a localized "Question N".
 */
function askQuestionHeading(item: Element): string {
  const question = item.querySelector('.ask-question-text')?.textContent?.replace(/\s+/g, ' ').trim()
  if (question) return question
  const header = item.querySelector('.ask-question-header')?.textContent?.replace(/\s+/g, ' ').trim()
  if (header) return header
  return gt('tool.askUser.questionFallback')
}

/**
 * Submit an ask card: collect the answer, mark the card terminal, persist the
 * state and emit `send-message`.
 *
 * Extracted from the Submit click handler because the keyboard path
 * (Ctrl/Cmd+Enter, see `handleAskSubmitShortcut`) must run the SAME code. Two
 * copies would drift on exactly the part that is easy to forget — persisting
 * `submitted` — and a card that forgot it comes back answerable on the next
 * re-render, which is the bug the store exists to prevent.
 *
 * Returns true when the card is now terminal (just answered, or answered
 * earlier); false when it is not answerable (a question left unanswered with no
 * note) or there is nothing to send.
 *
 * The readiness gate is `askViewReady` — the SAME predicate that sets the Submit
 * button's `disabled`. Without it the keyboard path accepted a partially
 * answered card, submitted it, and locked the remaining questions for good.
 */
function submitAskView(view: Element, emit: (type: string, payload?: unknown, detail?: unknown) => void): boolean {
  if (view.classList.contains('ask-submitted')) return true
  if (!askViewReady(view)) return false

  // A LIVE elicitation is a BLOCKED agent, not a finished turn: its answer has
  // to travel back as the RPC result, not as a chat message (which would queue
  // behind the very turn it is meant to unblock). An elicitation that ALREADY
  // rendered as finished (the block carries done, so the request is known to be
  // gone) falls through to the ordinary chat-message path below — that is the
  // only way a late answer can still reach the agent. A card that rendered as
  // live never reaches this branch: its 404 is handled inside submitElicitation.
  const viewEl = view as HTMLElement
  const elicitationId = viewEl.dataset?.elicitationId || ''
  if (elicitationId && viewEl.dataset?.elicitationLive === '1') return submitElicitation(view, elicitationId)

  // One block per question, so the message reads as "this question → this
  // answer" instead of a flat pile of labels with no attribution. The question
  // text is read back from the card (the note is already part of that item).
  const blocks: string[] = []
  const items = view.querySelectorAll('.ask-question-item')
  for (const item of items) {
    const labels = [...item.querySelectorAll('.ask-question-option.selected')]
      .map(el => (el as HTMLElement).dataset.label || '')
      .filter(l => l !== '')
    const note = askSupplementaryFieldOfItem(item)?.value?.trim() || ''
    if (labels.length === 0 && !note) continue

    const lines = [`**${blocks.length + 1}. ${askQuestionHeading(item)}**`]
    if (labels.length > 0) {
      lines.push(`${gt('tool.askUser.answerPrefix')}${labels.join(gt('tool.askUser.answerJoin'))}`)
    }
    if (note) {
      // With a selection the note is extra context; without one it IS the answer.
      const prefix = labels.length > 0 ? gt('tool.askUser.supplementaryPrefix') : gt('tool.askUser.answerPrefix')
      lines.push(`${prefix}${note}`)
    }
    blocks.push(lines.join('\n'))
  }
  if (blocks.length === 0) return false

  // Mark as submitted
  const cardKey = commitAskSubmission(view)

  // The card key rides along so the caller can revert this submission if
  // the send fails (see revertAskSubmission). Sent only when the card has a
  // key, so every other send-message emit keeps its single-argument shape.
  const message = blocks.join('\n\n')
  if (cardKey) emit('send-message', message, cardKey)
  else emit('send-message', message)
  return true
}

/**
 * Ctrl/Cmd+Enter inside an ask card submits it (one-key submit).
 *
 * Scope is the card that owns the keystroke, not "the newest card on screen":
 * the chat list, the tool-detail drawer and the file-diff drawer can each render
 * ask cards, and several can be visible at once. Guessing would send the wrong
 * answer to the agent. Every host binds this on the container that already
 * carries `@click`/`@input` for the card, so the event only arrives when the
 * keystroke actually happened inside one.
 *
 * Returns true when the keystroke belonged to a card — the host must treat it as
 * consumed. A card that is not answerable yet (a question left unanswered, no
 * note) is still consumed: the disabled Submit button is the feedback, and
 * silently rewriting the note would be worse. That is why `preventDefault` runs
 * before the readiness check in `submitAskView`.
 */
export function handleAskSubmitShortcut(event: KeyboardEvent, emit: (type: string, payload?: unknown, detail?: unknown) => void): boolean {
  if (!(event.ctrlKey || event.metaKey) || event.shiftKey || event.altKey) return false
  if (event.key !== 'Enter') return false
  // An IME owns the keystroke while composing (candidate selection).
  if (event.isComposing) return false
  const target = event.target as HTMLElement | null
  const view = target?.closest?.('.ask-question-view') ?? null
  if (!view) return false
  event.preventDefault()
  submitAskView(view, emit)
  return true
}

/**
 * Handle typing in the supplementary-info field.
 *
 * Kept as an exported entry point (rather than inlined in the components)
 * because both the chat list and the tool-detail drawer render the same card
 * and must persist the note identically. Returns true when the event belonged
 * to an ask card, so callers can keep their own fallback logic.
 */
export function handleAskSupplementaryInput(event: Event): boolean {
  const target = event.target as HTMLElement | null
  if (!target || !target.classList?.contains('ask-supplementary-input')) return false
  const view = target.closest('.ask-question-view')
  if (!view) return false
  updateAskSubmitState(view)
  persistAskState(view)
  return true
}

// ── PermissionApproval action handler ──

registerToolActionHandler('PermissionApproval', (event, _emit) => {
  const target = event.target as HTMLElement

  // Button click
  const btn = target.closest('.permission-btn') as HTMLElement | null
  if (btn) {
    event.stopPropagation()
    event.preventDefault()

    const view = btn.closest('.permission-approval-view')
    if (!view || view.classList.contains('permission-responded') || view.classList.contains('permission-auto-approved')) {
      return true
    }

    const optionId = btn.dataset.optionId || ''
    const kind = btn.dataset.kind || ''
    const cancelled = kind === 'reject_once' || kind === 'reject_always'

    // Extract sessionId and toolCallId from the tool-detail container's data attributes
    const toolDetail = btn.closest('.tool-detail') as HTMLElement | null
    const sessionId = toolDetail?.dataset?.sessionId || getCurrentSessionId()
    const toolCallId = toolDetail?.dataset?.toolCallId || ''

    if (!toolCallId) {
      appLog.w(TAG, 'PermissionApproval: no toolCallId found')
      return true
    }

    // Mark as responded
    view.classList.add('permission-responded')
    const allBtns = view.querySelectorAll('.permission-btn')
    for (const b of allBtns) {
      // disable() leaves opacity to the shared .fbtn:disabled rule — no extra
      // inline dimming, so the chosen and dimmed pills share one visual language.
      ;(b as HTMLButtonElement).disabled = true
    }

    // Show feedback
    if (cancelled) {
      btn.textContent = gt('tool.permission.denied')
    } else {
      btn.textContent = gt('tool.permission.approved')
    }

    // Call the API
    respondPermission(sessionId, toolCallId, optionId, cancelled)

    return true
  }

  // Not a PermissionApproval-specific click — fall through
  return false
})