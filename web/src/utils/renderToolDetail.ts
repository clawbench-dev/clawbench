// Custom rendering for tool_use block details in chat messages.
// All backends normalize tool names and input field names in their parsers,
// so we can assume canonical field names here: file_path, command, old_string, etc.
//
// The 40+ per-tool renderers used to live in this file. They are now declared by
// `web/src/chatRenderers/<family>/index.ts` (contract: utils/renderModuleTypes.ts,
// registry + directory discovery: utils/renderModule.ts) and only DISPATCHED
// here, so every module/component/test that imports from this file keeps working
// unchanged. What stays: the tool_use renderer table, the JSON fallback, the
// annotation pass, and the re-exports of the ask-card API (its DOM state machine
// lives with the question declaration in chatRenderers/question/state.ts).

import { gt } from '@/composables/useLocale'
import { COPY_ICON_SVG, copyWithFlash } from '@/utils/copyButton.ts'
import type {
  ToolBlockCtx,
  ToolInputHtmlRenderer,
  ToolOutputCtx,
  ToolOutputHtmlRenderer,
} from '@/utils/renderModuleTypes.ts'
import { annotateToolHtml } from '@/utils/annotateToolHtml.ts'
import { bareToolNameOfBinding, isAutoExpandTool, renderDecls, resolveToolDecl } from '@/utils/renderModule.ts'
import {
  WRAP_ICON_SVG,
  PERMISSION_OK_ICON_SVG,
  PERMISSION_DENY_ICON_SVG,
  type ToolInput,
  classifyAskQuestionsInput,
  renderJsonFallback,
  renderSmartOutput,
  annotateAndCollectHtml,
  clearInputAnnotations,
  clearOutputAnnotations,
  registerToolHtmlAnnotator,
} from '@/utils/toolRenderKit.ts'

// The kit's string/mount adapters run the shared annotation pass; register it
// when the aggregator loads (the same place that imported annotateToolHtml
// before the adapters moved into the kit).
registerToolHtmlAnnotator(annotateToolHtml)

export type { ToolBlockCtx, ToolOutputCtx }

/** Annotation verification lives in the leaf kit so hosts can call it directly. */
export { verifyToolOutputAnnotations } from '@/utils/toolRenderKit.ts'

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
// The built-in tools are registered below, straight from the render
// declarations in web/src/chatRenderers/* (see 「Built-in render declarations」),
// so a family module is the only place a built-in tool's rendering is written.
// The auto-expand set lives in utils/renderModule.ts next to the declarations.

export type ToolRenderer = ToolInputHtmlRenderer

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
// object lookup `TOOL_RENDERERS['constructor']` resolved to `Object` and was then
// called as a renderer. Same trap as utils/toolNames.ts:100-108.
//
// Built-in renderers are NOT copied into these tables: their declaration's
// `mount.html` is the single source and is looked up through `resolveToolDecl`.
// The maps below only hold overrides registered through the public API.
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

/** The built-in declaration's original HTML input renderer, or undefined. */
function builtInInputRenderer(toolName: string): ToolInputHtmlRenderer | undefined {
  return resolveToolDecl(toolName)?.mount?.html
}

/** The built-in declaration's original HTML output renderer, or undefined. */
function builtInOutputRenderer(toolName: string): ToolOutputHtmlRenderer | undefined {
  return resolveToolDecl(toolName)?.mountOutput?.html
}

/**
 * Format tool_use input for display in the expanded tool detail area.
 * Looks up the tool name in the renderer registry; falls back to JSON.
 */
export function formatToolInput(input: unknown, toolName?: string, blockCtx?: ToolBlockCtx): string {
  // Clear pending input annotations from any previous render
  clearInputAnnotations()
  let html: string
  const renderer = toolName
    ? (TOOL_RENDERERS.get(toolName.toLowerCase()) || builtInInputRenderer(toolName))
    : undefined
  if (renderer && input && typeof input === 'object') {
    html = renderer(input as ToolInput, blockCtx)
  } else {
    html = renderJsonFallback(input)
  }
  return annotateAndCollectHtml(html, 'input')
}

// Identify the platform formatter without importing it across a module that
// tests substitute: a host passing the platform formatter can mount the
// declaration's `mount` directly; an injected custom formatter keeps its
// existing string seam (wrapped as a mount by the host).
Object.assign(formatToolInput, { platformDeclarationFormatter: true })

// ── Tool output renderer lookup ──
//
// Built-in output renderers come from the family declarations
// (`mountOutput.html`); there is no separate output table to drift from it.

type ToolOutputRenderer = ToolOutputHtmlRenderer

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
  // Check for the declaration's output builder
  const renderer: ToolOutputRenderer | undefined = toolName ? builtInOutputRenderer(toolName) : undefined
  // Fallback: smart output (detect JSON vs plain text)
  const html = renderer ? renderer(output, { input }) : renderSmartOutput(output)
  return annotate ? annotateAndCollectHtml(html, 'output') : html
}

// ── Built-in render declarations → action handlers ──
//
// `renderDecls()` is everything discovered in web/src/chatRenderers/* — one
// directory per tool family, picked up by the glob in utils/renderModule.ts.
// Input/output rendering is read straight from each declaration's `mount` /
// `mountOutput` (and their `.html` adapters), so this loop only needs to wire
// the click action handlers.
for (const decl of renderDecls()) {
  for (const binding of decl.bindings) {
    const toolName = bareToolNameOfBinding(binding)
    if (!toolName) continue
    if (decl.onAction) registerToolActionHandler(toolName, decl.onAction)
  }
}

// ── Ask-card API (lives with the question declaration) ──
//
// The DOM state machine and click handler moved to
// chatRenderers/question/state.ts; re-exported here under the same names so
// every existing importer and test keeps working. The click handler reaches the
// action registry through the loop above (`onAction` on the declaration).
export {
  hasRenderableAskQuestions,
  restoreAskStateFromStore,
  restoreAskStatesInContainer,
  revertAskSubmission,
  updateAskSubmitState,
  handleAskSubmitShortcut,
  handleAskSupplementaryInput,
} from '@/chatRenderers/question/state.ts'
