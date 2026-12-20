// Shared helpers for the built-in tool render declarations.
//
// WHY THIS FILE EXISTS (and why it is a LEAF):
// `web/src/chatRenderers/<family>/index.ts` modules are discovered by
// `import.meta.glob` inside `utils/renderModule.ts`, and `utils/renderToolDetail.ts`
// imports that registry. So a family module that imported `renderToolDetail.ts`
// would close a runtime cycle (renderToolDetail → renderModule → family →
// renderToolDetail). Everything a family needs therefore lives here, and this
// module imports only leaf utilities and composables — never the aggregator and
// never the renderer file itself.
//
// The functions are moved verbatim from `utils/renderToolDetail.ts`: same names,
// same branches, same strings. `utils/__tests__/renderGolden.test.ts` pins the
// resulting HTML byte for byte.

import { highlightCode } from './globals.ts'
import { escapeHtml } from './html.ts'
import { buildThumbUrl, isThumbExtension, THUMB_DEFAULT_WIDTH } from '@/utils/chatRenderUtils.ts'
import {
  resolveFilePath,
  fileOpenButtonHtml,
  verifyFilePaths,
} from '@/composables/useFilePathAnnotation.ts'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation.ts'
import type {
  ToolInputHtmlRenderer,
  ToolInputMount,
  ToolOutputHtmlRenderer,
  ToolOutputMount,
  ToolRenderCtx,
} from '@/utils/renderModuleTypes.ts'
import { localhostOpenButtonHtml, parseLocalhostUrl } from '@/composables/useLocalhostAnnotation.ts'
import { useAppMode } from '@/composables/useAppMode.ts'
import { isMacDesktopUA } from '@/composables/usePlatformDetect.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { renderMarkdown } from '@/composables/useMarkdownRenderer.ts'
import { EXTERNAL_LINK_CLASS, LOCALHOST_LINK_ATTR } from '@/utils/externalLinkNode.ts'
import { COPY_ICON_SVG } from '@/utils/copyButton.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'

// ────────────────────────────────────────────────────────────
// Shared SVG icons for tool content headers
// ────────────────────────────────────────────────────────────
// COPY_ICON_SVG comes from utils/copyButton.ts — the single source shared with
// components/common/CopyButton.vue and the code/table block headers.

export const WRAP_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M3 6h18"/><path d="M3 12h15a3 3 0 1 1 0 6h-3"/><path d="M18 15l-3 3 3 3"/><path d="M3 18h7"/></svg>'

// Settled-permission result glyphs. The approval/permission surface is unified
// on the shield glyph, so these are the REAL lucide ShieldCheck / ShieldX icons
// (the shield body with a check / cross), inlined here because this module
// builds an HTML string and cannot render a component. Paths copied verbatim
// from node_modules/lucide-vue-next/dist/esm/icons/shield-check.js and
// shield-x.js — do NOT hand-draw replacements, or the two surfaces drift apart.
export const PERMISSION_OK_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg>'
export const PERMISSION_DENY_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m14.5 9.5-5 5"/><path d="m9.5 9.5 5 5"/></svg>'

// Mode-switch body glyph. The approval/permission surface is unified on the
// shield, so the old 🔄 emoji (whose size/colour came from the font) is replaced
// by the same lucide ShieldAlert the rest of the permission UI uses. Path copied
// verbatim from node_modules/lucide-vue-next/dist/esm/icons/shield-alert.js.
export const MODE_SWITCH_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="M12 8v4"/><path d="M12 16h.01"/></svg>'

// ────────────────────────────────────────────────────────────
// Type helpers for tool input
// ────────────────────────────────────────────────────────────

/** Type for tool input JSON objects — values are unknown at rest, use str()/num()/bool() to narrow. */
export type ToolInput = Record<string, unknown>

/** Extract a string from unknown tool input value, defaulting to '' */
export function str(val: unknown, def = ''): string {
  return typeof val === 'string' ? val : def
}

/** Extract a number from unknown tool input value, defaulting to undefined */
export function num(val: unknown): number | undefined {
  return typeof val === 'number' ? val : undefined
}

/**
 * The sub-agent type an Agent-family / DeepThink call names in its input,
 * PascalCased ("explore" → "Explore"), or '' when the input carries none.
 * OpenCode 2.x names it in `agent` (v1/Claude use `subagent_type`), and some
 * backends pass it in `mode`.
 */
export function subagentTitle(input?: ToolInput): string {
  const raw = input?.subagent_type || input?.agent || input?.mode
  if (!raw) return ''
  const s = String(raw)
  return s.charAt(0).toUpperCase() + s.slice(1)
}

/**
 * Read the file path out of a tool input object, accepting both field names.
 *
 * Two conventions exist in the wild and both reach this renderer:
 *   - `file_path` — Claude / CodeBuddy / most ACP agents, and the shape every
 *     renderer here was originally written against;
 *   - `path` — the built-in agent's own tools (read/write/edit/glob/grep).
 *
 * Reading only `file_path` made every built-in-agent call render a header with
 * no path at all, and made the Read preview look up a language for an empty
 * string, so the whole detail view came up blank even though the data was
 * present. Accepting both keeps one renderer for both shapes.
 */
export function inputPath(input: ToolInput): string {
  return str(input.file_path) || str(input.path)
}

/**
 * Coerce a 1-based line number from tool input: accepts numbers and numeric
 * strings (some CLIs serialize JSON numbers as strings). Returns undefined for
 * non-numeric, fractional, negative, or zero values — matching the codebase's
 * convention that 0 means "no line" (fileOpenButtonHtml/extractLineInfo).
 */
export function lineNum(val: unknown): number | undefined {
  const n = typeof val === 'number' ? val : typeof val === 'string' && val.trim() !== '' ? Number(val) : NaN
  return Number.isInteger(n) && n >= 1 ? n : undefined
}

/**
 * Build a content header bar with copy + wrap toggle buttons.
 * Follows the same pattern as code-block/table-block headers in useCodeBlockHeader.
 * @param contentSelector CSS selector for the scrollable content element (to find text for copy)
 */
export function toolContentHeaderHtml(contentSelector: string): string {
  let html = '<div class="tool-content-header">'
  html += '<span class="tool-content-header-actions">'
  html += `<button class="tool-content-copy-btn" data-action="copy" data-content-selector="${contentSelector}" type="button" title="${escapeHtml(gt('common.copy'))}" aria-label="${escapeHtml(gt('common.copy'))}">${COPY_ICON_SVG}</button>`
  html += `<button class="tool-content-wrap-btn is-wrapped" data-action="wrap" data-content-selector="${contentSelector}" type="button" title="${escapeHtml(gt('toolDetailBlock.wrapOn'))}" aria-label="${escapeHtml(gt('toolDetailBlock.wrapOn'))}">${WRAP_ICON_SVG}</button>`
  html += '</span>'
  html += '</div>'
  return html
}

/**
 * Build a clickable file path header used by Read/Write/Edit views.
 * Optionally appends a `:start-end` line range suffix and passes it to the open
 * button so clicking jumps to that location (annotation-style path:80-100).
 */
export function filePathHeader(input: ToolInput, extraBadge = '', lineStart?: number, lineEnd?: number): string {
  const filePath = inputPath(input)
  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = resolveFilePath(filePath, projectRoot, homeDir)
  const displayPath = resolvedPath || filePath.replace(/^\.\//, '')
  const lineSuffix = lineStart ? `:${lineStart}${lineEnd ? `-${lineEnd}` : ''}` : ''

  let html = `<div class="tool-file-header" ${ANNOTATION_SKIP_ATTR}>`
  html += `<span class="tool-file-path">${escapeHtml(displayPath + lineSuffix)}</span>`
  if (resolvedPath) {
    html += fileOpenButtonHtml(resolvedPath, lineStart, lineEnd)
  }
  if (extraBadge) html += extraBadge
  html += '</div>'
  return html
}

/**
 * Served URL for a local image, mirroring the markdown pipeline's rules
 * (chatRenderUtils.resolveMediaSrc): a project-relative path uses the
 * `/api/fs/raw/<rel>` form, an absolute one the `?target=` form, which the same
 * endpoint resolves against the allowed roots — so screenshots outside the
 * project (`/tmp/...`) still load.
 */
export function localImageSrc(path: string): string {
  const normalized = path.replace(/\\/g, '/')
  if (/^(?:[a-zA-Z]:)?\//.test(normalized)) {
    return `/api/fs/raw/?target=${encodeURIComponent(normalized)}`
  }
  return `/api/fs/raw/${encodeImagePath(normalized)}`
}

/** Segment-encode a path so it survives both a URL path and a query value. */
export function encodeImagePath(path: string): string {
  return path.split('/').map(encodeURIComponent).join('/')
}

/**
 * Preview URL for the drawer. Raster formats go through the thumbnail endpoint
 * exactly like inline markdown images — a full-size phone screenshot is
 * megabytes, and the drawer only ever shows it a few hundred dp wide. Other
 * formats (svg/gif/webp) have no thumbnail path and keep the original.
 */
export function imagePreviewSrc(path: string): string {
  if (isThumbExtension(path)) return buildThumbUrl(encodeImagePath(path.replace(/\\/g, '/')), THUMB_DEFAULT_WIDTH)
  return localImageSrc(path)
}

/**
 * The shortcut hint shown in the free space left of the Submit button:
 * "Submit (Ctrl+Enter)" — the ACTION and the keys, not just the keys.
 *
 * The keys alone ("Ctrl+Enter") left the reader to infer what they do; the
 * action word is what makes the hint self-explanatory.
 *
 * Spelled out in words rather than as chord glyphs (⌃↵ / ⌘↵): the glyphs are
 * abstract — ⌃ and ⌘ are unlabeled shapes, and "↵" reads as "return line" as
 * easily as "submit". The words match the labels the shortcut help dialog
 * already uses, so the two surfaces agree.
 *
 * Both halves are localized (`tool.askUser.submitHint` renders as
 * "Submit ({key})" in English and as the equivalent Chinese sentence in zh),
 * so the hint follows the UI language like every other string on the card —
 * a hardcoded English "Submit" would sit next to a localized button label.
 *
 * Read from the shared platform axis rather than re-deriving "is this a Mac"
 * here: a local copy of that judgement is exactly what drifted when four
 * `isAndroidApp` copies existed. A plain string read (not a reactive one) is
 * enough — this renderer produces HTML strings and never re-runs on a platform
 * change mid-session.
 */
export function askSubmitChord(): string {
  return isMacDesktopUA ? 'Cmd+Enter' : 'Ctrl+Enter'
}

/** The full hint text: action word + keys, localized. */
export function askSubmitHint(): string {
  return gt('tool.askUser.submitHint', { key: askSubmitChord() })
}

/**
 * Whether a question can accept a free-text note of its own.
 *
 * An ordinary card sends the note as part of a chat message, so every question
 * gets a box. A LIVE elicitation has to put the note into the agent's
 * JSON-schema form instead: only a question with an "other" companion field
 * (`customKey`) or a free-text question (no options) has somewhere to put it.
 * A multiple-choice field without one would reject the text as an invalid
 * option, so it gets no box at all (see submitElicitation for the same rule).
 */
export function noteDeliverableFor(q: Record<string, unknown>, live: boolean): boolean {
  if (!live) return true
  if (!str(q.key)) return false
  const options = Array.isArray(q.options) ? q.options : []
  return !!str(q.customKey) || options.length === 0
}

/**
 * Classification of an AskUserQuestion tool input.
 *  - 'valid':     carries at least one renderable question (question text or
 *                 non-empty options), so the card is genuinely answerable.
 *  - 'malformed': carries input content but no renderable question — the model
 *                 emitted e.g. a leftover <clawbench-ask-question> XML fragment or a
 *                 junk questions array. Such a call can never be answered.
 *  - 'empty':     no input / no questions at all (slim block awaiting lazy
 *                 load, or a skeleton block whose input has not been written).
 */
export type AskQuestionInputKind = 'valid' | 'malformed' | 'empty'

export function classifyAskQuestionsInput(input: unknown): AskQuestionInputKind {
  if (!input || typeof input !== 'object' || Array.isArray(input)) return 'empty'
  const questions = (input as ToolInput).questions
  if (Array.isArray(questions)) {
    if (questions.length === 0) return 'empty'
    // Schema-valid container — but entries can still be junk ({}, no question
    // text and no options). Only genuinely renderable entries count; a non-empty
    // array where none is renderable is a malformed (unanswerable) question.
    const renderable = questions.some(q => {
      if (!q || typeof q !== 'object') return false
      const hasQuestion = typeof (q as ToolInput).question === 'string' && String((q as ToolInput).question).trim() !== ''
      const opts = (q as ToolInput).options
      const hasOptions = Array.isArray(opts) && opts.length > 0
      return hasQuestion || hasOptions
    })
    return renderable ? 'valid' : 'malformed'
  }
  // No usable questions array. If the input carries other raw content (e.g. an
  // ask XML fragment) or a wrongly-typed questions field it is schema-violating;
  // otherwise it is simply empty.
  const hasQuestionsProp = Object.prototype.hasOwnProperty.call(input, 'questions')
  return hasQuestionsProp || Object.keys(input).length > 0 ? 'malformed' : 'empty'
}

// ────────────────────────────────────────────────────────────
// Annotation accumulators
// ────────────────────────────────────────────────────────────

// Accumulated detected paths/SHAs from tool Markdown rendering.
// Separate accumulators for input and output to avoid cross-contamination
// when formatToolInput and formatToolOutput are called in sequence.
let _pendingInputPaths: string[] = []
let _pendingInputSHAs: string[] = []
let _pendingOutputPaths: string[] = []
let _pendingOutputSHAs: string[] = []

/** Record paths/SHAs a renderer's Markdown pass detected while rendering tool INPUT. */
export function collectInputAnnotations(paths: string[], shas: string[]): void {
  _pendingInputPaths.push(...paths)
  _pendingInputSHAs.push(...shas)
}

/** Record paths/SHAs detected while rendering tool OUTPUT. */
export function collectOutputAnnotations(paths: string[], shas: string[]): void {
  _pendingOutputPaths.push(...paths)
  _pendingOutputSHAs.push(...shas)
}

/** Drop everything accumulated for the input side (call before a fresh render). */
export function clearInputAnnotations(): void {
  _pendingInputPaths = []
  _pendingInputSHAs = []
}

/** Drop everything accumulated for the output side (call before a fresh render). */
export function clearOutputAnnotations(): void {
  _pendingOutputPaths = []
  _pendingOutputSHAs = []
}

/** Take (and clear) what the input side accumulated. */
export function drainInputAnnotations(): { paths: string[]; shas: string[] } {
  const drained = { paths: _pendingInputPaths, shas: _pendingInputSHAs }
  clearInputAnnotations()
  return drained
}

/** Take (and clear) what the output side accumulated. */
export function drainOutputAnnotations(): { paths: string[]; shas: string[] } {
  const drained = { paths: _pendingOutputPaths, shas: _pendingOutputSHAs }
  clearOutputAnnotations()
  return drained
}

/**
 * Run the shared annotation pass over a renderer's HTML and accumulate what it
 * found for the caller's later verification.
 *
 * Every renderer builds its own markup, and several of them contain paths,
 * ports and commit ids that used to render as dead text. Doing it here — once,
 * at the string entry points and inside the mount adapters — means a new tool
 * renderer inherits the behaviour without remembering to wire it up.
 *
 * The annotation pass is injected from utils/annotateToolHtml.ts by the
 * aggregator instead of imported here: loading the annotation pipeline pulls
 * the worktree/file-path modules at module-init time, and hosts/tests that
 * import the kit without loading the aggregator must not pay that side effect.
 */
type ToolHtmlAnnotator = (html: string) => {
  html: string
  detectedPaths: string[]
  detectedSHAs: string[]
}

let toolHtmlAnnotator: ToolHtmlAnnotator | null = null

/** Wire the shared annotation pass used by the string entry points and mounts. */
export function registerToolHtmlAnnotator(fn: ToolHtmlAnnotator): void {
  toolHtmlAnnotator = fn
}

export function annotateAndCollectHtml(html: string, scope: 'input' | 'output'): string {
  if (!html || !toolHtmlAnnotator) return html
  const { html: annotated, detectedPaths, detectedSHAs } = toolHtmlAnnotator(html)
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

// ────────────────────────────────────────────────────────────
// Output helpers shared across tool families
// ────────────────────────────────────────────────────────────

/**
 * Annotate localhost URLs in already-escaped text (e.g. tool output inside <pre>).
 * Unlike annotateLocalhostUrls() which operates on full HTML with block protection,
 * this works on plain escaped text — matching bare URLs and wrapping them
 * with <a> tags + open buttons.
 * Only runs in App mode (same gate as the main annotation composable).
 */
export function annotateLocalhostInEscapedText(text: string): string {
  const { isAppMode } = useAppMode()
  if (!isAppMode.value) return text

  // Match localhost URLs in escapeHtml'd text.
  // URL characters (letters, digits, :/.-?) are not changed by escapeHtml,
  // but & becomes &amp; in query strings, and = stays as-is.
  // Path group matches anything that isn't whitespace, quotes, or closing brackets.
  const re = /https?:\/\/(?:localhost|127\.0\.0\.1):(\d+)([/?#][^\s"'>)\]]*)?/gi
  return text.replace(re, (url) => {
    // Un-escape the URL for data attributes (escapeHtml turned & into &amp;, etc.)
    const rawUrl = url.replace(/&amp;/g, '&').replace(/&lt;/g, '<').replace(/&gt;/g, '>').replace(/&quot;/g, '"')
    const parsed = parseLocalhostUrl(rawUrl)
    if (!parsed) return url
    const { port, protocol, path } = parsed
    // Same text treatment as every other external link, plus the tunnel open
    // button (which is what actually reaches the forwarded port in App mode).
    const linkHtml = `<span class="${EXTERNAL_LINK_CLASS}" ${LOCALHOST_LINK_ATTR} data-href="${escapeHtml(rawUrl)}" role="link" tabindex="0">${url}</span>`
    return `${linkHtml}${localhostOpenButtonHtml(port, protocol, rawUrl, path)}`
  })
}

/**
 * Render input as JSON (the fallback for unregistered tools).
 * Includes content header with copy + wrap toggle.
 */
export function renderJsonFallback(input: unknown): string {
  if (!input || (typeof input === 'object' && !Array.isArray(input) && Object.keys(input as Record<string, unknown>).length === 0)) {
    try {
      const highlighted = highlightCode('{}', 'json')
      return `<div class="tool-json-body tool-content-wrap word-wrap">${toolContentHeaderHtml('.tool-json-body code')}<code>${highlighted}</code></div>`
    } catch {
      return '<div class="tool-json-body tool-content-wrap word-wrap"><code>{}</code></div>'
    }
  }
  try {
    const json = JSON.stringify(input, null, 2)
    const highlighted = highlightCode(json, 'json')
    return `<div class="tool-json-body tool-content-wrap word-wrap">${toolContentHeaderHtml('.tool-json-body code')}<code>${highlighted}</code></div>`
  } catch {
    return `<div class="tool-json-body tool-content-wrap word-wrap">${toolContentHeaderHtml('.tool-json-body code')}<code>${escapeHtml(JSON.stringify(input, null, 2))}</code></div>`
  }
}

/**
 * Render tool output as terminal-style output (Bash, Git, PowerShell, etc.).
 * Escapes HTML, annotates localhost URLs, wraps in terminal-styled <pre>.
 */
export function renderTerminalOutput(output: string): string {
  const escaped = escapeHtml(output)
  const annotated = annotateLocalhostInEscapedText(escaped)
  return `<div class="tool-output-content"><pre>${annotated}</pre></div>`
}

/**
 * Render tool output as syntax-highlighted code (Read output is file contents).
 * Detects language from the tool input's file_path when available.
 */
export function renderCodeOutput(output: string): string {
  const escaped = escapeHtml(output)
  const annotated = annotateLocalhostInEscapedText(escaped)
  return `<div class="tool-output-content"><pre>${annotated}</pre></div>`
}

/**
 * Render a simple success/error status message.
 * For tools that just return "ok" or short status strings.
 */
export function renderStatusOutput(output: string): string {
  const trimmed = output.trim()
  // Short status messages get a badge treatment
  if (trimmed.length <= 50) {
    const escaped = escapeHtml(trimmed)
    return `<div class="tool-output-status-msg"><span class="tool-output-ok-badge">${escaped}</span></div>`
  }
  // Longer output falls back to preformatted text
  return renderCodeOutput(output)
}

/**
 * Render tool output as Markdown (for Agent, SendMessage, Skill, etc.).
 * Uses .agent-call-prompt class to reuse the same Markdown styling as tool input.
 */
export function renderMarkdownOutput(output: string): string {
  const { html, detectedPaths, detectedSHAs } = renderMarkdown(output, { sanitize: true, wrapTables: false })
  collectOutputAnnotations(detectedPaths, detectedSHAs)
  return `<div class="agent-call-prompt">${html}</div>`
}

/**
 * Try to parse output as JSON and pretty-print with syntax highlighting.
 * If parsing fails, treat as plain text.
 * Note: localhost URL annotation is skipped for highlighted JSON because hljs
 * splits string values into <span> tokens, and regex-based annotation would
 * produce invalid HTML by inserting tags mid-span.
 */
export function renderSmartOutput(output: string): string {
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

// ────────────────────────────────────────────────────────────
// Mount adapters for the built-in HTML string renderers
// ────────────────────────────────────────────────────────────
//
// The unified contract is `mount(el, ctx)`. Built-in families still build
// their markup as an HTML string (pinned byte for byte by the golden fixture),
// so this adapter writes that exact string into the mount point and runs the
// shared annotation pass. The original function rides on `.html` for
// `formatToolInput` / `formatToolOutput` and the other string consumers (share
// page, diff drawer): reading the DOM back to recover a string would normalize
// attributes and change the frozen bytes.

/** Wrap a built-in input string renderer as a `mount(el, ctx)` body. */
export function mountHtmlInput(render: ToolInputHtmlRenderer): ToolInputMount {
  const mount = ((el: HTMLElement, ctx: ToolRenderCtx) => {
    clearInputAnnotations()
    const data = ctx.item.data
    const html = ctx.item.hasInput === false || !data || typeof data !== 'object'
      ? renderJsonFallback(data)
      : render(data, {
          done: ctx.item.done,
          status: ctx.item.status,
          output: ctx.item.output,
          askKey: ctx.item.askKey,
        })
    el.innerHTML = annotateAndCollectHtml(html, 'input')
  }) as ToolInputMount
  mount.html = render
  return mount
}

/** Wrap a built-in output string renderer as a `mountOutput(el, ctx)` body. */
export function mountHtmlOutput(render: ToolOutputHtmlRenderer): ToolOutputMount {
  const mount = ((el: HTMLElement, ctx: ToolRenderCtx) => {
    const output = ctx.item.output || ''
    if (!output) {
      el.innerHTML = ''
      return
    }
    clearOutputAnnotations()
    const html = render(output, { input: ctx.item.data })
    el.innerHTML = annotateAndCollectHtml(html, 'output')
  }) as ToolOutputMount
  mount.html = render
  return mount
}
