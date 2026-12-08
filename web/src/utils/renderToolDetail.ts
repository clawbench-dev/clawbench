// Custom rendering for tool_use block details in chat messages.
// All backends normalize tool names and input field names in their parsers,
// so we can assume canonical field names here: file_path, command, old_string, etc.

import { highlightCode } from './globals.ts'
import { escapeHtml } from './html.ts'
import { detectLang, highlightLine } from './diff.ts'
import { buildThumbUrl, isThumbExtension, THUMB_DEFAULT_WIDTH } from '@/utils/chatRenderUtils.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { localhostOpenButtonHtml, parseLocalhostUrl } from '@/composables/useLocalhostAnnotation.ts'
import { useAppMode } from '@/composables/useAppMode.ts'
import { isMacDesktopUA } from '@/composables/usePlatformDetect.ts'
import { appLog } from '@/utils/appLog'

const TAG = 'renderToolDetail'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { renderMarkdown } from '@/composables/useMarkdownRenderer.ts'
import { EXTERNAL_LINK_CLASS, LOCALHOST_LINK_ATTR, isExternalHref } from '@/utils/externalLinkNode.ts'
import { verifyFilePaths } from '@/composables/useFilePathAnnotation.ts'
import { verifyCommitHashes } from '@/composables/useCommitHashAnnotation.ts'
import { isShareMode } from '@/share/shareMode'
import { getSessionId } from '@/composables/useSessionIdentity.ts'
import { teamMemberColorVar } from './teamMemberColor.ts'
import { localizedToolName } from './toolNames.ts'
import { COPY_ICON_SVG, copyWithFlash } from '@/utils/copyButton.ts'
import { getAskState, patchAskState } from '@/utils/askQuestionState.ts'
import { useToast } from '@/composables/useToast'
import { annotateToolHtml } from '@/utils/annotateToolHtml.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'

// ────────────────────────────────────────────────────────────
// Shared SVG icons for tool content headers
// ────────────────────────────────────────────────────────────
// COPY_ICON_SVG comes from utils/copyButton.ts — the single source shared with
// components/common/CopyButton.vue and the code/table block headers.

const WRAP_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="14" height="14"><path d="M3 6h18"/><path d="M3 12h15a3 3 0 1 1 0 6h-3"/><path d="M18 15l-3 3 3 3"/><path d="M3 18h7"/></svg>'

// Settled-permission result glyphs. The approval/permission surface is unified
// on the shield glyph, so these are the REAL lucide ShieldCheck / ShieldX icons
// (the shield body with a check / cross), inlined here because this module
// builds an HTML string and cannot render a component. Paths copied verbatim
// from node_modules/lucide-vue-next/dist/esm/icons/shield-check.js and
// shield-x.js — do NOT hand-draw replacements, or the two surfaces drift apart.
const PERMISSION_OK_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m9 12 2 2 4-4"/></svg>'
const PERMISSION_DENY_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="m14.5 9.5-5 5"/><path d="m9.5 9.5 5 5"/></svg>'

// Exported for reuse by ToolDetailDrawer.vue (avoid duplicating SVG constants)
export { COPY_ICON_SVG, WRAP_ICON_SVG, PERMISSION_OK_ICON_SVG, PERMISSION_DENY_ICON_SVG }

// Mode-switch body glyph. The approval/permission surface is unified on the
// shield, so the old 🔄 emoji (whose size/colour came from the font) is replaced
// by the same lucide ShieldAlert the rest of the permission UI uses. Path copied
// verbatim from node_modules/lucide-vue-next/dist/esm/icons/shield-alert.js.
const MODE_SWITCH_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" width="14" height="14" aria-hidden="true"><path d="M20 13c0 5-3.5 7.5-7.66 8.95a1 1 0 0 1-.67-.01C7.5 20.5 4 18 4 13V6a1 1 0 0 1 1-1c2 0 4.5-1.2 6.24-2.72a1.17 1.17 0 0 1 1.52 0C14.51 3.81 17 5 19 5a1 1 0 0 1 1 1z"/><path d="M12 8v4"/><path d="M12 16h.01"/></svg>'

// ────────────────────────────────────────────────────────────
// Type helpers for tool input
// ────────────────────────────────────────────────────────────

/** Type for tool input JSON objects — values are unknown at rest, use str()/num()/bool() to narrow. */
type ToolInput = Record<string, unknown>

/** Extract a string from unknown tool input value, defaulting to '' */
function str(val: unknown, def = ''): string {
  return typeof val === 'string' ? val : def
}

/** Extract a number from unknown tool input value, defaulting to undefined */
function num(val: unknown): number | undefined {
  return typeof val === 'number' ? val : undefined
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
function inputPath(input: ToolInput): string {
  return str(input.file_path) || str(input.path)
}

/**
 * Coerce a 1-based line number from tool input: accepts numbers and numeric
 * strings (some CLIs serialize JSON numbers as strings). Returns undefined for
 * non-numeric, fractional, negative, or zero values — matching the codebase's
 * convention that 0 means "no line" (fileOpenButtonHtml/extractLineInfo).
 */
function lineNum(val: unknown): number | undefined {
  const n = typeof val === 'number' ? val : typeof val === 'string' && val.trim() !== '' ? Number(val) : NaN
  return Number.isInteger(n) && n >= 1 ? n : undefined
}

// ────────────────────────────────────────────────────────────
// Tool renderer functions
// ────────────────────────────────────────────────────────────

/**
 * Build a content header bar with copy + wrap toggle buttons.
 * Follows the same pattern as code-block/table-block headers in useCodeBlockHeader.
 * @param contentSelector CSS selector for the scrollable content element (to find text for copy)
 */
function toolContentHeaderHtml(contentSelector: string): string {
  let html = '<div class="tool-content-header">'
  html += '<span class="tool-content-header-actions">'
  html += `<button class="tool-content-copy-btn" data-action="copy" data-content-selector="${contentSelector}" type="button" title="${escapeHtml(gt('common.copy'))}" aria-label="${escapeHtml(gt('common.copy'))}">${COPY_ICON_SVG}</button>`
  html += `<button class="tool-content-wrap-btn is-wrapped" data-action="wrap" data-content-selector="${contentSelector}" type="button" title="${escapeHtml(gt('toolDetailBlock.wrapOn'))}" aria-label="${escapeHtml(gt('toolDetailBlock.wrapOn'))}">${WRAP_ICON_SVG}</button>`
  html += '</span>'
  html += '</div>'
  return html
}

/**
 * Render Edit tool input as a diff view.
 * Shows old_string lines in red, new_string lines in green.
 * No line numbers, no +/- prefix — color-only distinction.
 * File path is clickable to open the file.
 * Includes content header with copy + wrap toggle.
 */
function renderEditDiff(input: ToolInput): string {
  const filePath = inputPath(input)
  const oldStr = str(input.old_string)
  const newStr = str(input.new_string)
  const replaceAll = input.replace_all

  // Resolve file path for click-to-open
  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = resolveFilePath(filePath, projectRoot, homeDir)
  const displayPath = resolvedPath || filePath.replace(/^\.\//, '')

  // Detect language for syntax highlighting
  const lang = detectLang(filePath)

  // Build header
  let header = `<div class="tool-file-header" ${ANNOTATION_SKIP_ATTR}>`
  header += `<span class="tool-file-path">${escapeHtml(displayPath)}</span>`
  if (resolvedPath) {
    header += fileOpenButtonHtml(resolvedPath)
  }
  if (replaceAll) {
    header += '<span class="edit-diff-replace-all" title="' + escapeHtml(gt('tool.edit.replaceAllTitle')) + '">' + escapeHtml(gt('tool.edit.replaceAll')) + '</span>'
  }
  header += '</div>'

  // Build diff body (scroll wrapper + inner content). Diff lines are file
  // content, not references — annotating them would chip the code itself.
  let body = `<div class="edit-diff-scroll" ${ANNOTATION_SKIP_ATTR}><div class="edit-diff-body">`

  // Old lines (red)
  if (oldStr) {
    const oldLines = oldStr.split('\n')
    for (const line of oldLines) {
      body += `<div class="edit-diff-del">${highlightLine(line, lang)}</div>`
    }
  }

  // New lines (green)
  if (newStr) {
    const newLines = newStr.split('\n')
    for (const line of newLines) {
      body += `<div class="edit-diff-add">${highlightLine(line, lang)}</div>`
    }
  }

  body += '</div></div>'

  return `<div class="edit-diff-view tool-content-wrap word-wrap">${header}${toolContentHeaderHtml('.edit-diff-scroll')}${body}</div>`
}

/**
 * Render Bash tool input as a terminal-style view.
 * Shows description (if any) and command with $ prefix.
 */
function renderBashTerminal(input: ToolInput): string {
  const command = str(input.command)
  const description = str(input.description)
  const workdir = str(input.workdir) || str(input.dir_path)
  const timeout = num(input.timeout)
  const runInBackground = input.run_in_background || input.is_background

  let html = '<div class="bash-terminal-view tool-content-wrap word-wrap">'

  if (description) {
    html += `<div class="bash-terminal-desc">${escapeHtml(description)}</div>`
  }

  // Reuse the tool content header (copy + wrap toggle) shared with Edit/Read/Write/JSON views
  html += toolContentHeaderHtml('.bash-command')

  html += '<div class="bash-terminal-body">'
  html += '<span class="bash-prompt">$</span>'

  // Highlight command as bash, wrapped so copy targets only the command (not the $ prompt)
  if (command) {
    html += '<span class="bash-command">'
    try {
      html += highlightCode(command, 'bash')
    } catch {
      html += escapeHtml(command)
    }
    html += '</span>'
  }

  html += '</div>'

  // Tags row: workdir, timeout, background
  const tags: string[] = []
  if (workdir) tags.push(escapeHtml(workdir))
  if (timeout) tags.push(`timeout ${timeout}ms`)
  if (runInBackground) tags.push('background')
  if (tags.length > 0) {
    html += '<div class="bash-tags-row">'
    for (const tag of tags) {
      html += `<span class="grep-mode-tag">${tag}</span>`
    }
    html += '</div>'
  }

  html += '</div>'

  return html
}

/**
 * Build a clickable file path header used by Read/Write/Edit views.
 * Optionally appends a `:start-end` line range suffix and passes it to the open
 * button so clicking jumps to that location (annotation-style path:80-100).
 */
function filePathHeader(input: ToolInput, extraBadge = '', lineStart?: number, lineEnd?: number): string {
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
 * Render Read tool input as a file preview view.
 * Shows clickable file path + syntax-highlighted content preview.
 * Includes content header with copy + wrap toggle when content is present.
 */
function renderReadPreview(input: ToolInput, ctx?: ToolBlockCtx): string {
  const filePath = inputPath(input)
  const lang = detectLang(filePath)
  // Content comes from one of two places depending on the backend's contract:
  //   - `input.content` — Claude/CodeBuddy put the file body in the tool input
  //     (the read result IS the input);
  //   - `ctx.output` — the built-in agent returns the body as the tool's
  //     OUTPUT, with only the path in the input.
  //
  // Reading only the first left every built-in-agent read showing an empty
  // preview: the header said the right file, and the body was blank.
  const content = str(input.content) || str(ctx?.output)
  const hasContent = !!content

  const offset = lineNum(input.offset)
  const limit = lineNum(input.limit)
  const lineStart = offset
  const lineEnd = offset && limit ? offset + limit : undefined

  let html = '<div class="file-preview-view'
  if (hasContent) html += ' tool-content-wrap word-wrap'
  html += '">'
  html += filePathHeader(input, '', lineStart, lineEnd)

  // Content header (copy + wrap toggle) — only when there is content to copy
  if (hasContent) {
    html += toolContentHeaderHtml('.file-preview-body')
  }

  // Content preview body. This is the file's own SOURCE, not a reference to
  // it: annotating inside it would turn the code being read into chips.
  html += `<div class="file-preview-body" ${ANNOTATION_SKIP_ATTR}>`
  if (content) {
    const lines = content.split('\n')
    for (const line of lines) {
      html += `<div class="file-preview-line">${highlightLine(line, lang)}</div>`
    }
  }
  html += '</div></div>'

  return html
}

/**
 * Render Write tool input as a file write view.
 * Shows clickable file path + syntax-highlighted content to write.
 * Includes content header with copy + wrap toggle.
 */
function renderWritePreview(input: ToolInput): string {
  const filePath = inputPath(input)
  const lang = detectLang(filePath)

  let html = '<div class="file-write-view tool-content-wrap word-wrap">'
  html += filePathHeader(input, `<span class="file-write-badge">${gt('tool.write.badge')}</span>`)
  html += toolContentHeaderHtml('.file-write-body')

  // Same reasoning as the Read preview: this is file content, not references.
  html += `<div class="file-write-body" ${ANNOTATION_SKIP_ATTR}>`
  const content = str(input.content)
  if (content) {
    const lines = content.split('\n')
    for (const line of lines) {
      html += `<div class="file-write-line">${highlightLine(line, lang)}</div>`
    }
  }
  html += '</div></div>'

  return html
}

/**
 * Served URL for a local image, mirroring the markdown pipeline's rules
 * (chatRenderUtils.resolveMediaSrc): a project-relative path uses the
 * `/api/fs/raw/<rel>` form, an absolute one the `?target=` form, which the same
 * endpoint resolves against the allowed roots — so screenshots outside the
 * project (`/tmp/...`) still load.
 */
function localImageSrc(path: string): string {
  const normalized = path.replace(/\\/g, '/')
  if (/^(?:[a-zA-Z]:)?\//.test(normalized)) {
    return `/api/fs/raw/?target=${encodeURIComponent(normalized)}`
  }
  return `/api/fs/raw/${encodeImagePath(normalized)}`
}

/** Segment-encode a path so it survives both a URL path and a query value. */
function encodeImagePath(path: string): string {
  return path.split('/').map(encodeURIComponent).join('/')
}

/**
 * Preview URL for the drawer. Raster formats go through the thumbnail endpoint
 * exactly like inline markdown images — a full-size phone screenshot is
 * megabytes, and the drawer only ever shows it a few hundred dp wide. Other
 * formats (svg/gif/webp) have no thumbnail path and keep the original.
 */
function imagePreviewSrc(path: string): string {
  if (isThumbExtension(path)) return buildThumbUrl(encodeImagePath(path.replace(/\\/g, '/')), THUMB_DEFAULT_WIDTH)
  return localImageSrc(path)
}

/** ViewImage input keys that carry the image path, in priority order. */
const VIEW_IMAGE_PATH_KEYS = ['image_path', 'file_path', 'path', 'imagePath']

function viewImagePath(input: ToolInput): string {
  for (const key of VIEW_IMAGE_PATH_KEYS) {
    const value = str(input[key])
    if (value) return value
  }
  return ''
}

/**
 * Render the ViewImage (CodeBuddy) tool call: the file it was asked to look at
 * and the question it was asked about that file.
 *
 * The RESULT is not text at all — CodeBuddy returns the image as an
 * `[{type:"image_url",…}]` content block, which is why the picture lives in the
 * OUTPUT section (see renderViewImageOutput) while this view only describes what
 * was requested.
 */
function renderViewImage(input: ToolInput): string {
  const imagePath = viewImagePath(input)
  const query = str(input.query) || str(input.prompt)

  if (!imagePath && !query) return renderJsonFallback(input)

  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = imagePath ? resolveFilePath(imagePath, projectRoot, homeDir) : null
  const displayPath = resolvedPath || imagePath.replace(/^\.\//, '')

  let html = '<div class="image-view-view">'

  if (imagePath) {
    // Same header as Read/Write: path + open button (the file viewer is where
    // the image can be zoomed).
    html += `<div class="tool-file-header" ${ANNOTATION_SKIP_ATTR}>`
    html += `<span class="tool-file-path">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) html += fileOpenButtonHtml(resolvedPath)
    html += '</div>'
  }

  if (query) {
    html += '<div class="image-view-query">'
    html += `<span class="image-view-label">${escapeHtml(gt('tool.viewImage.query'))}</span>`
    html += `<div class="image-view-query-text">${escapeHtml(query)}</div>`
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Whether a tool output is an image content-block payload — either the JSON
 * array/object CodeBuddy returns or a bare data URL.
 *
 * The test must survive TRUNCATION: the payload is capped at 50 KB, so
 * `JSON.parse` fails on every real call and the closing brackets never arrive.
 */
function isImagePayload(text: string): boolean {
  if (/^data:image\//i.test(text)) return true
  if (!/^[[{]/.test(text)) return false
  return /"type"\s*:\s*"image(?:_url)?"/.test(text) || /"url"\s*:\s*"data:image\//i.test(text)
}

/**
 * The image as a complete data URL, or '' when the payload was clipped (the
 * normal case) or is not an image at all.
 *
 * `JSON.parse` is the completeness test: a truncated payload cannot parse, so a
 * successful parse means the whole base64 arrived (only images under the 50 KB
 * cap fit). A BARE data URL is deliberately not accepted — nothing about the
 * string says whether it was clipped, and a half-length base64 renders as a
 * broken image.
 */
function completeImageDataUrl(text: string): string {
  const trimmed = text.trim()
  if (!/^[[{]/.test(trimmed)) return ''
  try {
    const parsed = JSON.parse(trimmed)
    const blocks = Array.isArray(parsed) ? parsed : [parsed]
    for (const block of blocks) {
      if (!block || typeof block !== 'object') continue
      const b = block as ToolInput
      const url = str((b.image_url as ToolInput | undefined)?.url) || str(b.url)
      if (/^data:image\//i.test(url)) return url
    }
  } catch {
    // Clipped payload — no complete data URL.
  }
  return ''
}

/**
 * Render the ViewImage result — the picture itself, which is what the tool
 * actually returns.
 *
 * The payload is clipped at the backend's 50 KB output cap, so every real
 * screenshot arrives cut mid-base64 and cannot be decoded. The preview therefore
 * comes from the input's `image_path` (the same file the tool read); the data
 * URL is only used when it happens to be complete. Printing the clipped base64
 * — what the JSON fallback used to do — buries the answer under 50 KB of noise.
 *
 * Non-image output (an argument-validation error, "file not found") is the only
 * part the user can act on, so it is rendered as-is.
 */
function renderViewImageOutput(output: string, ctx?: ToolOutputCtx): string {
  const trimmed = output.trim()
  if (!trimmed) return ''
  if (!isImagePayload(trimmed)) return renderStatusOutput(trimmed)

  const imagePath = viewImagePath((ctx?.input || {}) as ToolInput)
  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = imagePath ? resolveFilePath(imagePath, projectRoot, homeDir) : null

  // A plain <img>, deliberately NOT the markdown `.lightbox-img` marker: the
  // lightbox only reacts to a click in touch mode (on desktop it needs its own
  // view button), while here a click routes through the tool action handler to
  // the file viewer on every platform.
  if (imagePath) {
    return '<div class="image-view-preview">'
      + `<img class="image-view-img" src="${escapeHtml(imagePreviewSrc(resolvedPath || imagePath))}"`
      + ` data-file-path="${escapeHtml(resolvedPath || imagePath)}" alt="" loading="lazy">`
      + '</div>'
  }

  const dataUrl = completeImageDataUrl(trimmed)
  if (dataUrl) {
    return `<div class="image-view-preview"><img class="image-view-img" src="${escapeHtml(dataUrl)}" alt=""></div>`
  }
  return ''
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

/**
 * True when a tool input carries at least one renderable AskUserQuestion question.
 * Kept as a convenience over classifyAskQuestionsInput for callers that only need
 * the boolean.
 */
export function hasRenderableAskQuestions(input: unknown): boolean {
  return classifyAskQuestionsInput(input) === 'valid'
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
function askSubmitChord(): string {
  return isMacDesktopUA ? 'Cmd+Enter' : 'Ctrl+Enter'
}

/** The full hint text: action word + keys, localized. */
function askSubmitHint(): string {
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
function noteDeliverableFor(q: Record<string, unknown>, live: boolean): boolean {
  if (!live) return true
  if (!str(q.key)) return false
  const options = Array.isArray(q.options) ? q.options : []
  return !!str(q.customKey) || options.length === 0
}

/**
 * Render AskUserQuestion tool input as an interactive question card.
 * Shows question header, question text, and selectable option buttons.
 * Clicking an option is handled by the AskUserQuestion action handler
 * registered at the bottom of this file.
 */
function renderAskUserQuestion(input: ToolInput, blockCtx?: ToolBlockCtx): string {
  const kind = classifyAskQuestionsInput(input)
  if (kind === 'malformed') {
    // Malformed-data notice — can never be answered.
    return `<div class="ask-question-view ask-invalid"><div class="ask-question-empty">${escapeHtml(gt('tool.askUser.invalidFormat'))}</div></div>`
  }
  if (kind === 'empty') {
    // Neutral empty placeholder — no input yet / no questions to show.
    return `<div class="ask-question-view"><div class="ask-question-empty">${escapeHtml(gt('tool.askUser.noQuestions'))}</div></div>`
  }
  const questions = input.questions as Array<Record<string, unknown>>

  // Identity for the answer-state store. A card without it is still fully
  // usable — it just cannot survive a re-render (the historical behaviour).
  const askKeyAttr = blockCtx?.askKey ? ` data-ask-key="${escapeHtml(blockCtx.askKey)}"` : ''

  // Live elicitation (ACP `elicitation/create`): the agent is BLOCKED until
  // this card is answered, so submitting must post the selection back instead
  // of sending a chat message (see submitElicitation). The id is the card's
  // handle on that pending request.
  const elicitationId = str(input.elicitationId)
  const elicitationAttr = elicitationId ? ` data-elicitation-id="${escapeHtml(elicitationId)}"` : ''
  // The pending request disappears in three ways: the user answered (success),
  // nobody answered within the 30-minute backstop (error), or the turn ended
  // first (interrupted). Only the answered one is a finished record; the other
  // two mean "未作答", and the card must stay clickable so a late answer can
  // still be submitted — as an ordinary chat message, since the RPC is gone
  // (see submitAskView).
  const elicitationDone = !!elicitationId && !!blockCtx?.done
  const answered = elicitationDone && blockCtx?.status === 'success'
  // Still blocking the agent: Submit must travel back as the RPC result.
  const live = !!elicitationId && !elicitationDone
  const liveAttr = live ? ' data-elicitation-live="1"' : ''
  const readOnly = answered
  const readOnlyAttr = readOnly ? ' data-readonly="1"' : ''

  // `tabindex="-1"` makes the card programmatically focusable (not tab-reachable,
  // so it does not add a stop to keyboard navigation). This is what lets the
  // Ctrl/Cmd+Enter shortcut work after a MOUSE selection: the options are
  // <div>s, so clicking one leaves focus on <body>, and a keydown fired there
  // never reaches the card container the shortcut is bound to. See focusAskView.
  let html = `<div class="ask-question-view"${askKeyAttr}${elicitationAttr}${liveAttr}${readOnlyAttr} tabindex="-1">`

  for (let qi = 0; qi < questions.length; qi++) {
    const q = questions[qi]
    const header = str(q.header)
    const question = str(q.question)
    const multiSelect = !!q.multiSelect
    const options = Array.isArray(q.options) ? q.options : []
    // `key` / `customKey` exist only on elicitation questions: the agent wants
    // answers keyed by JSON-schema property name, and the "type your own
    // answer" companion field has its own property.
    const fieldKey = str(q.key)
    const customKey = str(q.customKey)

    html += `<div class="ask-question-item" data-multi="${multiSelect}" data-qi="${qi}"`
    if (fieldKey) html += ` data-key="${escapeHtml(fieldKey)}"`
    if (customKey) html += ` data-custom-key="${escapeHtml(customKey)}"`
    html += '>'

    if (header) {
      html += `<div class="ask-question-header">${escapeHtml(header)}</div>`
    }
    if (question) {
      html += `<div class="ask-question-text">${escapeHtml(question)}</div>`
    }

    if (options.length > 0) {
      // Option labels are the VALUE the user is choosing, not references: a
      // chip inside one would swallow the click that selects the option (the
      // card handler routes every click in an option to selection).
      html += `<div class="ask-question-options" ${ANNOTATION_SKIP_ATTR}>`
      for (let oi = 0; oi < options.length; oi++) {
        const opt = options[oi]
        const label = typeof opt === 'string' ? opt : (opt.label || '')
        const desc = typeof opt === 'object' ? (opt.description || '') : ''
        // `value` is what the agent expects back (JSON-schema `const`); the
        // label is only what the user reads. They coincide for every backend
        // seen so far, but they are separate fields on the wire.
        const value = typeof opt === 'object' ? (str((opt as Record<string, unknown>).value) || label) : label
        html += `<div class="ask-question-option" data-qi="${qi}" data-oi="${oi}" data-label="${escapeHtml(label)}" data-value="${escapeHtml(value)}">`
        // The indicator is an EMPTY box drawn entirely in CSS (see
        // .ask-option-indicator in web/css/components.css) — never a glyph. A
        // glyph's size depends on the font, so no ◯/● (or ☐/☑) pair can be kept
        // size-matched across fonts; a fixed box is identical everywhere. State
        // is carried by the option's `.selected` class alone, so the markup for
        // the two states is byte-identical.
        const indicatorVariant = multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'
        html += `<span class="ask-option-indicator ${indicatorVariant}"></span>`
        html += '<div class="ask-option-content">'
        html += `<span class="ask-option-label">${escapeHtml(label)}</span>`
        if (desc) {
          html += `<span class="ask-option-desc">${escapeHtml(desc)}</span>`
        }
        html += '</div>'
        html += '</div>'
      }
      html += '</div>'
    }

    // Every question carries its own note box, directly under that question, so
    // a multi-question card never has to guess which question a note belongs to.
    // A live elicitation only offers it where the agent's form can accept it
    // (see noteDeliverableFor).
    if (!readOnly && noteDeliverableFor(q, live)) {
      html += '<div class="ask-question-supplementary">'
      html += `<label class="ask-supplementary-label">${escapeHtml(gt('tool.askUser.supplementary'))}</label>`
      // A textarea (not an input) so the note can run to several lines — a long
      // answer is unreadable in a single-line field. `rows="1"` + the auto-grow
      // in fitAskSupplementaryInput give the one-line look until the text wraps;
      // Enter inserts a newline (submission stays on the button), which is the
      // expectation a multiline box sets up. `data-qi` ties the box to its
      // question so the answer state and the submitted message can attribute it.
      html += `<textarea class="ask-supplementary-input" data-qi="${qi}" rows="1" placeholder="${escapeHtml(gt('tool.askUser.supplementaryPlaceholder'))}"></textarea>`
      html += '</div>'
    }

    html += '</div>'
  }

  // A read-only elicitation card (already answered) shows the questions as a
  // record: no note field and no buttons, since the pending request is gone.
  if (!readOnly) {
    html += '<div class="ask-question-actions">'
    // The chord hint sits in the empty space to the LEFT of the buttons (the row
    // is right-aligned, so `margin-right: auto` parks it against the far edge).
    // It is deliberately not inside the Submit button: it describes a keyboard
    // gesture for the whole card, not a second label on one button. Hidden on
    // touch-primary pointers by CSS (no physical keyboard there), which keeps
    // this a pure string renderer — no reactive platform read.
    html += `<kbd class="ask-submit-kbd">${escapeHtml(askSubmitHint())}</kbd>`
    // "Recommend" asks the AI for a suggestion by sending a chat message. That
    // is meaningless while the agent is blocked on this very request (the
    // message would queue behind the turn it is supposed to unblock), so a live
    // elicitation card offers only Submit. Once the request is gone (timed out /
    // turn ended) a chat message is exactly what Submit does anyway.
    if (!live) {
      html += `<button class="ask-question-recommend">${gt('tool.askUser.recommend')}</button>`
    }
    html += `<button class="ask-question-submit" disabled>${gt('tool.askUser.submit')}</button>`
    html += '</div>'
  }
  html += '</div>'

  return html
}

/**
 * Render Grep tool input as a search view.
 * Shows search pattern (highlighted) + search path + output_mode tag.
 */
function renderGrepSearch(input: ToolInput): string {
  const pattern = str(input.pattern)
  const path = str(input.path)
  const outputMode = str(input.output_mode)
  const globFilter = str(input.glob) || str(input.include_pattern) || str(input.include)
  const caseInsensitive = input['-i'] || input.ignoreCase || input.case_sensitive === false
  const contextLines = str(input.context)
  const afterLines = str(input['-A']) || str(input.after)
  const beforeLines = str(input['-B']) || str(input.before)

  let html = '<div class="grep-search-view">'

  // Pattern line
  html += '<div class="grep-pattern-row">'
  html += `<span class="grep-label">${escapeHtml(gt('tool.grep.pattern'))}</span>`
  try {
    html += `<span class="grep-pattern-text">${highlightCode(pattern, 'bash')}</span>`
  } catch {
    html += `<span class="grep-pattern-text">${escapeHtml(pattern)}</span>`
  }
  html += '</div>'

  // Path line
  if (path) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(path, projectRoot, homeDir)
    const displayPath = resolvedPath || path.replace(/^\.\//, '')
    html += `<div class="grep-path-row" ${ANNOTATION_SKIP_ATTR}>`
    html += `<span class="grep-label">${escapeHtml(gt('tool.grep.path'))}</span>`
    html += `<span class="grep-path-text">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
    html += '</div>'
  }

  // Tags row: output mode, case-insensitive, glob filter
  const tags: string[] = []
  if (outputMode) tags.push(escapeHtml(outputMode))
  if (caseInsensitive) tags.push('-i')
  if (globFilter) tags.push(escapeHtml(globFilter))
  if (contextLines) tags.push(`-C ${contextLines}`)
  if (afterLines && !contextLines) tags.push(`-A ${afterLines}`)
  if (beforeLines && !contextLines) tags.push(`-B ${beforeLines}`)
  if (tags.length > 0) {
    html += '<div class="grep-tags-row">'
    for (const tag of tags) {
      html += `<span class="grep-mode-tag">${tag}</span>`
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render Glob tool input as a file pattern view.
 * Shows glob pattern + search directory.
 */
function renderGlobPattern(input: ToolInput): string {
  const pattern = str(input.pattern)
  const path = str(input.path)
  const caseSensitive = input.case_sensitive

  let html = '<div class="glob-pattern-view">'

  // Pattern line
  html += '<div class="glob-pattern-row">'
  html += `<span class="glob-label">${escapeHtml(gt('tool.glob.pattern'))}</span>`
  html += `<span class="glob-pattern-text">${escapeHtml(pattern)}</span>`
  html += '</div>'

  // Path line
  if (path) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(path, projectRoot, homeDir)
    const displayPath = resolvedPath || path.replace(/^\.\//, '')
    html += `<div class="glob-path-row" ${ANNOTATION_SKIP_ATTR}>`
    html += `<span class="glob-label">${escapeHtml(gt('tool.glob.path'))}</span>`
    html += `<span class="glob-path-text">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
    html += '</div>'
  }

  // Case-sensitive tag
  if (caseSensitive === true || caseSensitive === false) {
    html += '<div class="glob-tags-row">'
    html += `<span class="grep-mode-tag">${caseSensitive ? 'case-sensitive' : 'case-insensitive'}</span>`
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render WebSearch tool input as a search query view.
 * Shows the search query text.
 */
function renderWebSearch(input: ToolInput): string {
  const query = str(input.query)
  const allowedDomains = Array.isArray(input.allowed_domains) ? input.allowed_domains as string[] : undefined
  const blockedDomains = Array.isArray(input.blocked_domains) ? input.blocked_domains as string[] : undefined
  const topic = str(input.topic)

  let html = '<div class="web-search-view">'
  html += '<div class="web-search-query">'
  html += '<span class="web-search-icon">🔍</span>'
  html += `<span class="web-search-text">${escapeHtml(query)}</span>`
  html += '</div>'

  // Tags row: topic, allowed/blocked domains
  const tags: string[] = []
  if (topic) tags.push(escapeHtml(topic))
  if (allowedDomains && allowedDomains.length > 0) tags.push(`${allowedDomains.length} allowed`)
  if (blockedDomains && blockedDomains.length > 0) tags.push(`${blockedDomains.length} blocked`)
  if (tags.length > 0) {
    html += '<div class="web-search-tags-row">'
    for (const tag of tags) {
      html += `<span class="grep-mode-tag">${tag}</span>`
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render WebFetch tool input as a URL fetch view.
 * Shows the URL (clickable) and optional prompt.
 */
function renderWebFetch(input: ToolInput): string {
  const url = str(input.url) || str(input.prompt)
  const format = str(input.format)
  const timeout = num(input.timeout)

  let html = '<div class="web-fetch-view">'

  // URL line
  if (url) {
    html += '<div class="web-fetch-url-row">'
    html += `<span class="web-fetch-label">${escapeHtml(gt('tool.webFetch.url'))}</span>`
    // Determine if it looks like a URL
    const isUrl = /^https?:\/\//i.test(url)
    if (isUrl && isExternalHref(url)) {
      // Same contract as markdown links: selectable text so Android's long-press
      // shows the system menu, with the tap handled by externalLinkClick. Keeping
      // an <a> here was one of the "some URLs are still links" cases.
      html += `<span class="web-fetch-link ${EXTERNAL_LINK_CLASS}" data-href="${escapeHtml(url)}" role="link" tabindex="0">${escapeHtml(url)}</span>`
    } else if (isUrl) {
      html += `<a class="web-fetch-link" href="${escapeHtml(url)}" target="_blank" rel="noopener noreferrer">${escapeHtml(url)}</a>`
    } else {
      html += `<span class="web-fetch-text">${escapeHtml(url)}</span>`
    }
    html += '</div>'
  }

  // Prompt (if present and different from url)
  const prompt = input.prompt && input.url ? str(input.prompt) : ''
  if (prompt) {
    html += `<div class="web-fetch-prompt">${escapeHtml(prompt)}</div>`
  }

  // Tags: format, timeout
  const tags: string[] = []
  if (format) tags.push(escapeHtml(format))
  if (timeout) tags.push(`timeout ${timeout}ms`)
  if (tags.length > 0) {
    html += '<div class="web-fetch-tags-row">'
    for (const tag of tags) {
      html += `<span class="grep-mode-tag">${tag}</span>`
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render Agent tool input as a sub-agent call view.
 * Shows agent type badge + description + full markdown-rendered prompt.
 */
function renderAgentCall(input: ToolInput): string {
  // Codex sub-agent lifecycle control frames (Start/Complete/Interact/Interrupt
  // subagent) carry { activityKind, agentPath, agentThreadId } instead of the
  // claude-style { subagent_type, description, prompt }. Without this branch the
  // detail view renders empty — only the title pill (name + summary) was shown.
  const activity = str(input.activityKind)
  if (activity) {
    return renderCodexAgentActivity(input, activity)
  }

  const description = str(input.description)
  const prompt = str(input.prompt)
  // OpenCode 2.x names the sub-agent in `agent` (v1/Claude use `subagent_type`).
  const subagentType = str(input.subagent_type) || str(input.mode) || str(input.agent)

  let html = '<div class="agent-call-view">'

  // Type badge + description
  html += '<div class="agent-call-header">'
  if (subagentType) {
    html += `<span class="agent-type-badge">${escapeHtml(subagentType)}</span>`
  }
  if (description) {
    html += `<span class="agent-call-desc">${escapeHtml(description)}</span>`
  }
  html += '</div>'

  // Prompt (full content, markdown rendered)
  if (prompt) {
    const { html: rendered, detectedPaths, detectedSHAs } = renderMarkdown(prompt, {
      sanitize: true,
      wrapTables: false,
    })
    _pendingInputPaths.push(...detectedPaths)
    _pendingInputSHAs.push(...detectedSHAs)
    html += `<div class="agent-call-prompt">${rendered}</div>`
  }

  html += '</div>'
  return html
}

/** Human-readable label for a codex sub-agent lifecycle activity kind. */
const CODEX_AGENT_ACTIVITY_LABELS: Record<string, string> = {
  started: 'started',
  interacted: 'interacted',
  interrupted: 'interrupted',
  completed: 'completed',
}

/**
 * Render a codex sub-agent lifecycle control frame (Start/Complete/Interact/
 * Interrupt subagent). These are ACP control frames, not ordinary delegation
 * calls: they carry { activityKind, agentPath, agentThreadId } and the sub-agent
 * runs in a separate thread whose content is not on the parent wire.
 */
function renderCodexAgentActivity(input: ToolInput, activity: string): string {
  const label = CODEX_AGENT_ACTIVITY_LABELS[activity] || activity
  const path = str(input.agentPath)
  const threadId = str(input.agentThreadId)
  const basename = path.split('/').filter(Boolean).pop() || path

  let html = '<div class="agent-call-view codex-agent-activity">'
  html += '<div class="agent-call-header">'
  html += `<span class="agent-type-badge codex-activity-badge">${escapeHtml(label)}</span>`
  if (basename) {
    html += `<span class="agent-call-desc">${escapeHtml(basename)}</span>`
  }
  html += '</div>'

  // The agent path is an opaque sub-agent identifier, not a file on disk, and
  // the thread id is a UUID — its hex segments look like abbreviated SHAs to
  // the commit annotator, which split one UUID into two pending chips.
  if (path) {
    html += `<div class="codex-agent-path" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">agent</span><code>${escapeHtml(path)}</code></div>`
  }
  if (threadId) {
    html += `<div class="codex-agent-thread" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">thread</span><code>${escapeHtml(threadId)}</code></div>`
  }

  html += '</div>'
  return html
}

/**
 * Render a codex collaboration `wait` tool input.
 * The parent thread blocks until a child agent's mailbox has activity
 * (or timeout); the tool itself carries no child reference.
 */
function renderWaitCall(input: ToolInput): string {
  const sender = str(input.senderThreadId)
  const status = str(input.status)
  const agentStates = input.agentsStates
  const hasAgents = typeof agentStates === 'object' && agentStates !== null && Object.keys(agentStates as Record<string, unknown>).length > 0

  let html = '<div class="wait-call-view">'
  html += '<div class="wait-call-header">'
  html += '<span class="wait-call-label">wait</span>'
  if (status) {
    html += `<span class="wait-call-status">${escapeHtml(status)}</span>`
  }
  html += '</div>'
  if (hasAgents) {
    html += '<div class="wait-call-agents">waiting for sub-agent</div>'
  }
  // Same as the codex lifecycle frames: a thread id is a UUID, and its hex
  // segments would otherwise be split into abbreviated-commit chips.
  if (sender) {
    html += `<div class="wait-call-sender" ${ANNOTATION_SKIP_ATTR}><span class="codex-agent-path-label">thread</span><code>${escapeHtml(sender)}</code></div>`
  }
  html += '</div>'
  return html
}

/**
 * Render Skill tool input as a skill call view.
 * Shows skill name + optional arguments (full content).
 */
function renderSkillCall(input: ToolInput): string {
  const skill = str(input.skill) || str(input.command)
  const args = input.args || input.arguments || ''

  let html = '<div class="skill-call-view">'

  // Skill name
  html += '<div class="skill-call-header">'
  html += '<span class="skill-call-icon">✨</span>'
  html += `<span class="skill-call-name">${escapeHtml(skill)}</span>`
  html += '</div>'

  // Arguments (if present, full content)
  if (args) {
    const argStr = typeof args === 'string' ? args : JSON.stringify(args, null, 2)
    html += `<div class="skill-call-args">${escapeHtml(argStr)}</div>`
  }

  html += '</div>'
  return html
}

/**
 * Render PermissionApproval tool input as an interactive permission card.
 * Shows tool name + description, permission options as buttons.
 * Clicking an option calls POST /api/ai/permission/respond.
 */
function renderPermissionApproval(input: ToolInput, blockCtx?: ToolBlockCtx): string {
  const options = Array.isArray(input.options) ? input.options as Array<Record<string, unknown>> : []
  const toolName = str(input.toolName)
  const toolInput = str(input.toolInput)
  const isAutoApproved = input.autoApproved === true
  const isDone = blockCtx?.done
  // Require explicit output to consider this genuinely responded.
  // done=true without output can happen when cleanup/timeout marks the block done
  // without a real user response — that's a "pending" state, not "approved".
  const hasRealResult = isDone && blockCtx?.output
  const isApproved = hasRealResult && blockCtx?.status !== 'error'

  let html = '<div class="permission-approval-view'

  // Only mark as responded when we have a real result from user action
  if (hasRealResult) {
    html += ' permission-responded'
  }
  if (isAutoApproved) {
    html += ' permission-auto-approved'
  }

  html += '">'

  // Agent Team attribution: when a team member asks for permission, the card
  // names it (with its colour) so concurrent members' approvals are
  // distinguishable. Absent for ordinary single-agent approvals.
  const teamMember = input.teamMember as { name?: unknown; color?: unknown } | undefined
  const memberName = teamMember ? str(teamMember.name) : ''
  if (memberName) {
    const color = str(teamMember?.color)
    const dot = color ? teamMemberColorVar(color) : 'var(--text-muted, #6c757d)'
    html += `<div class="permission-team-member"><span class="permission-team-member__dot" style="background:${dot}"></span>${escapeHtml(memberName)}</div>`
  }

  // Tool that is requesting permission. The card title ("Permission Request")
  // lives on the surrounding card header strip, not here — this body focuses
  // on WHICH tool and WHAT it wants to do.
  if (toolName) {
    html += `<div class="permission-tool-name">${escapeHtml(localizedToolName(toolName))}</div>`
  }

  // Requested action details. Each label sits on its own line above the content
  // so long/multi-line commands no longer force the left tag to stretch the
  // whole card height.
  if (toolInput) {
    try {
      const parsed = JSON.parse(toolInput) as Record<string, unknown>
      const filePath = str(parsed.file_path) || str(parsed.path)
      const command = str(parsed.command)
      if (filePath) {
        html += `<div class="permission-tool-detail"><span class="permission-detail-label">${escapeHtml(gt('tool.permission.file'))}</span><code>${escapeHtml(filePath)}</code></div>`
      }
      if (command) {
        html += `<div class="permission-tool-detail"><span class="permission-detail-label">${escapeHtml(gt('tool.permission.command'))}</span><code>${escapeHtml(command)}</code></div>`
      }
    } catch {
      // Not JSON, show as-is
      html += `<div class="permission-tool-detail"><code>${escapeHtml(toolInput.substring(0, 200))}</code></div>`
    }
  }

  // Option buttons / result. Buttons reuse the shared footer pill language
  // (.fbtn + fbtn-success / fbtn-danger); the .permission-btn class is kept so
  // the click-action handler still matches and guards against double responses.
  if (hasRealResult) {
    // Already responded — show result badge instead of buttons. The glyph is
    // what carries approved-vs-denied for a reader who cannot use hue (the two
    // tints are close, and the palette is theme-dependent).
    if (isApproved) {
      html += `<div class="permission-result permission-result-approved">${PERMISSION_OK_ICON_SVG}${escapeHtml(gt('tool.permission.approved'))}</div>`
    } else {
      html += `<div class="permission-result permission-result-denied">${PERMISSION_DENY_ICON_SVG}${escapeHtml(gt('tool.permission.denied'))}</div>`
    }
  } else if (isAutoApproved) {
    // Auto-approved but SSE result not yet arrived. Deliberately identical to
    // the approved badge (same tint, same glyph): the outcome the user sees is
    // "this was allowed", and a distinct look for the auto case read as a
    // different result rather than the same one.
    html += `<div class="permission-result permission-result-auto-approved">${PERMISSION_OK_ICON_SVG}${escapeHtml(gt('tool.permission.autoApproved'))}</div>`
  } else if (options.length > 0) {
    // Integrated button group: one bordered container, equal-width cells and
    // 1px dividers — instead of N separate pills with gaps between them.
    html += '<div class="permission-options permission-btn-group">'
    for (let i = 0; i < options.length; i++) {
      const opt = options[i]
      const label = str(opt.name)
      const kind = str(opt.kind)
      const optionId = str(opt.optionId)
      let btnClass = 'permission-btn fbtn'
      if (kind === 'allow_once' || kind === 'allow_always') {
        btnClass += ' permission-btn-allow fbtn-success'
      } else {
        btnClass += ' permission-btn-reject fbtn-danger'
      }
      html += `<button class="${btnClass}" data-option-id="${escapeHtml(String(optionId))}" data-kind="${escapeHtml(kind)}">${escapeHtml(label)}</button>`
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render LS tool input as a directory listing view.
 * Shows the directory path (clickable).
 */
function renderLSView(input: ToolInput): string {
  const path = str(input.path) || str(input.dir_path)

  let html = '<div class="ls-dir-view">'
  // The header already renders the directory as its own open-button pair.
  html += `<div class="ls-dir-header" ${ANNOTATION_SKIP_ATTR}>`
  html += `<span class="ls-dir-icon">📂</span>`

  if (path) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(path, projectRoot, homeDir)
    const displayPath = resolvedPath || path.replace(/^\.\//, '')
    html += `<span class="ls-dir-path">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
  } else {
    html += `<span class="ls-dir-path">${escapeHtml(gt('tool.ls.currentDir'))}</span>`
  }

  html += '</div></div>'
  return html
}

/**
 * Render TodoWrite tool input as a structured task list.
 * Shows todo items with their status.
 */
function renderTodoWrite(input: ToolInput): string {
  const todos = Array.isArray(input.todos) ? input.todos as Array<Record<string, unknown>> : []

  let html = '<div class="todo-write-view">'

  if (todos.length > 0) {
    html += '<div class="todo-write-list">'
    for (const todo of todos) {
      const content = str(todo.content)
      const status = str(todo.status)
      const isActive = status === 'in_progress'
      const isDone = status === 'completed'
      let icon = '○'
      let cls = 'todo-pending'
      if (isDone) { icon = '✓'; cls = 'todo-done' }
      else if (isActive) { icon = '►'; cls = 'todo-active' }
      html += `<div class="todo-item ${cls}">`
      html += `<span class="todo-icon">${icon}</span>`
      html += `<span class="todo-content">${escapeHtml(content)}</span>`
      html += '</div>'
    }
    html += '</div>'
  }

  html += '</div>'
  return html
}

/**
 * Render TodoRead tool input as a task read view.
 */
function renderTodoRead(_input: ToolInput): string {
  let html = '<div class="todo-read-view">'
  html += `<span class="todo-read-icon">📋</span>`
  html += `<span class="todo-read-label">${escapeHtml(gt('tool.todoRead.label'))}</span>`
  html += '</div>'
  return html
}

/**
 * Render a Task management tool input with a key-value summary.
 * Used for TaskCreate, TaskUpdate, TaskList, TaskGet, TaskStop, TaskOutput.
 */
function renderTaskTool(input: ToolInput): string {
  let html = '<div class="task-tool-view">'

  // Show the most relevant fields based on what's present
  const fields: { key: string; label: string; format?: 'code' | 'text' }[] = [
    { key: 'subject', label: gt('tool.task.subject') },
    { key: 'description', label: gt('tool.task.description') },
    { key: 'taskId', label: 'ID', format: 'code' },
    { key: 'task_id', label: 'ID', format: 'code' },
    { key: 'name', label: gt('tool.task.name') },
    { key: 'cron', label: gt('tool.task.cron'), format: 'code' },
    { key: 'prompt', label: gt('tool.task.prompt') },
    { key: 'agent', label: gt('tool.task.agent') },
    { key: 'agent_id', label: gt('tool.task.agent') },
    { key: 'status', label: gt('tool.task.status') },
    { key: 'owner', label: gt('tool.task.owner') },
    { key: 'activeForm', label: gt('tool.task.activeForm') },
  ]

  let hasContent = false
  for (const f of fields) {
    const val = input[f.key]
    if (val !== undefined && val !== null && val !== '') {
      hasContent = true
      const display = typeof val === 'string' ? val : JSON.stringify(val)
      const truncated = display.length > 200 ? display.substring(0, 200) + '…' : display
      html += '<div class="task-tool-field">'
      html += `<span class="task-field-label">${escapeHtml(f.label)}</span>`
      if (f.format === 'code') {
        html += `<code class="task-field-value">${escapeHtml(truncated)}</code>`
      } else {
        html += `<span class="task-field-value">${escapeHtml(truncated)}</span>`
      }
      html += '</div>'
    }
  }

  if (!hasContent) {
    html += `<div class="task-tool-empty">${escapeHtml(gt('tool.task.noDetails'))}</div>`
  }

  html += '</div>'
  return html
}

/**
 * Render mode switch tools (EnterPlanMode/ExitPlanMode) as a simple badge view.
 */
function renderModeSwitch(input: ToolInput): string {
  let html = '<div class="mode-switch-view">'
  html += `<span class="mode-switch-icon">${MODE_SWITCH_ICON_SVG}</span>`
  const mode = str(input.mode) || str(input.mode_id)
  if (mode) {
    html += `<span class="mode-switch-mode">${escapeHtml(mode)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render worktree switch tools (EnterWorktree/LeaveWorktree) as a path view.
 */
function renderWorktreeSwitch(input: ToolInput): string {
  const path = str(input.path) || str(input.worktree_path)
  let html = '<div class="worktree-switch-view">'
  html += `<span class="worktree-switch-icon">🌳</span>`
  if (path) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(path, projectRoot, homeDir)
    const displayPath = resolvedPath || path.replace(/^\.\//, '')
    html += `<span class="worktree-switch-path">${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
  }
  html += '</div>'
  return html
}

/**
 * Render SendMessage tool input as a message card.
 */
function renderSendMessage(input: ToolInput): string {
  const recipient = str(input.recipient)
  const content = str(input.content) || str(input.message)

  let html = '<div class="send-message-view">'
  html += '<div class="send-message-header">'
  html += '<span class="send-message-icon">💬</span>'
  if (recipient) {
    html += `<span class="send-message-recipient">${escapeHtml(gt('tool.sendMessage.to'))} ${escapeHtml(recipient)}</span>`
  }
  html += '</div>'
  if (content) {
    const truncated = content.length > 300 ? content.substring(0, 300) + '…' : content
    html += `<div class="send-message-content">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render ComputerUse tool input as a computer action view.
 */
function renderComputerUse(input: ToolInput): string {
  const action = str(input.action)
  const description = str(input.description) || str(input.text)

  let html = '<div class="computer-use-view">'
  html += '<div class="computer-use-header">'
  html += '<span class="computer-use-icon">🖥️</span>'
  if (action) {
    html += `<span class="computer-use-action">${escapeHtml(action)}</span>`
  }
  html += '</div>'
  if (description) {
    const truncated = description.length > 200 ? description.substring(0, 200) + '…' : description
    html += `<div class="computer-use-desc">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render team management tools (TeamCreate/TeamDelete) as a simple card.
 */
function renderTeamTool(input: ToolInput): string {
  const name = str(input.name) || str(input.team_name)

  let html = '<div class="team-tool-view">'
  html += '<span class="team-tool-icon">👥</span>'
  if (name) {
    html += `<span class="team-tool-name">${escapeHtml(name)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render chat reply tools (WeChatReply/WeComReply) as a message card.
 */
function renderChatReply(input: ToolInput): string {
  const message = str(input.message) || str(input.content)
  const recipient = str(input.recipient) || str(input.user)

  let html = '<div class="chat-reply-view">'
  html += '<div class="chat-reply-header">'
  html += '<span class="chat-reply-icon">💬</span>'
  if (recipient) {
    html += `<span class="chat-reply-recipient">${escapeHtml(recipient)}</span>`
  }
  html += '</div>'
  if (message) {
    const truncated = message.length > 300 ? message.substring(0, 300) + '…' : message
    html += `<div class="chat-reply-message">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render save_memory tool input as a key-value card.
 */
function renderSaveMemory(input: ToolInput): string {
  const key = str(input.key) || str(input.name)
  const value = str(input.value) || str(input.content)

  let html = '<div class="save-memory-view">'
  html += '<span class="save-memory-icon">💾</span>'
  if (key) {
    html += `<span class="save-memory-key">${escapeHtml(key)}</span>`
  }
  if (value) {
    const truncated = value.length > 200 ? value.substring(0, 200) + '…' : value
    html += `<div class="save-memory-value">${escapeHtml(truncated)}</div>`
  }
  html += '</div>'
  return html
}

/**
 * Render DeepThink tool input with agent-call layout.
 * Shows subagent_type badge + description + markdown-rendered prompt.
 * Falls back to topic/query for backward compatibility with older messages.
 */
function renderDeepThink(input: ToolInput): string {
  const description = str(input.description) || str(input.topic)
  const prompt = str(input.prompt) || str(input.query)
  const subagentType = str(input.subagent_type) || str(input.mode)

  let html = '<div class="deep-think-view">'

  if (!description && !prompt) {
    html += '<div class="deep-think-thinking">🧠 Thinking...</div>'
  } else {
    html += '<div class="agent-call-header">'
    if (subagentType) {
      html += `<span class="agent-type-badge">${escapeHtml(subagentType)}</span>`
    }
    if (description) {
      html += `<span class="agent-call-desc">${escapeHtml(description)}</span>`
    }
    html += '</div>'

    if (prompt) {
      const { html: rendered, detectedPaths, detectedSHAs } = renderMarkdown(prompt, { sanitize: true, wrapTables: false })
      _pendingInputPaths.push(...detectedPaths)
      _pendingInputSHAs.push(...detectedSHAs)
      html += `<div class="agent-call-prompt">${rendered}</div>`
    }
  }

  html += '</div>'
  return html
}

/**
 * Render DeepThink tool output — strips <task>/<task_result> XML wrappers
 * and renders the markdown content from the sub-agent.
 */
function renderDeepThinkOutput(output: string): string {
  const result = output
    .replace(/^<task_result[^>]*>\n?/, '')
    .replace(/\n?<\/task_result>$/, '')
    .replace(/^<task[^>]*>\n?/, '')
    .replace(/\n?<\/task>$/, '')
    .trim()
  const { html, detectedPaths, detectedSHAs } = renderMarkdown(result, { sanitize: true, wrapTables: false })
  _pendingOutputPaths.push(...detectedPaths)
  _pendingOutputSHAs.push(...detectedSHAs)
  return `<div class="agent-call-prompt">${html}</div>`
}

/**
 * Render StructuredOutput tool input as a schema preview.
 */
function renderStructuredOutput(input: ToolInput): string {
  const prompt = str(input.prompt) || str(input.instruction)

  let html = '<div class="structured-output-view">'
  html += '<span class="structured-output-icon">📋</span>'
  if (prompt) {
    const truncated = prompt.length > 200 ? prompt.substring(0, 200) + '…' : prompt
    html += `<span class="structured-output-prompt">${escapeHtml(truncated)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render SkillManage tool input as a skill management card.
 */
function renderSkillManage(input: ToolInput): string {
  const action = str(input.action) || str(input.operation)
  const skill = str(input.skill) || str(input.name)

  let html = '<div class="skill-manage-view">'
  html += '<span class="skill-manage-icon">⚡</span>'
  if (action) {
    html += `<span class="skill-manage-action">${escapeHtml(action)}</span>`
  }
  if (skill) {
    html += `<span class="skill-manage-name">${escapeHtml(skill)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render Monitor tool input as a monitor view.
 */
function renderMonitor(input: ToolInput): string {
  const command = str(input.command)
  const target = str(input.target)

  let html = '<div class="monitor-view">'
  html += '<span class="monitor-icon">📡</span>'
  if (target) {
    html += `<span class="monitor-target">${escapeHtml(target)}</span>`
  }
  if (command) {
    html += '<div class="monitor-command-body">'
    html += '<span class="bash-prompt">$</span>'
    try {
      html += highlightCode(command, 'bash')
    } catch {
      html += escapeHtml(command)
    }
    html += '</div>'
  }
  html += '</div>'
  return html
}

/**
 * Render ImageGen tool input as an image generation card.
 */
function renderImageGen(input: ToolInput): string {
  const prompt = str(input.prompt) || str(input.description)
  const size = str(input.size)

  let html = '<div class="image-gen-view">'
  html += '<span class="image-gen-icon">🎨</span>'
  if (prompt) {
    const truncated = prompt.length > 200 ? prompt.substring(0, 200) + '…' : prompt
    html += `<span class="image-gen-prompt">${escapeHtml(truncated)}</span>`
  }
  if (size) {
    html += `<span class="image-gen-size">${escapeHtml(size)}</span>`
  }
  html += '</div>'
  return html
}

/**
 * Render LSP tool input as a language service card.
 */
function renderLSP(input: ToolInput): string {
  const method = str(input.method)
  const filePath = str(input.file_path) || str(input.path)

  let html = '<div class="lsp-view">'
  html += '<span class="lsp-icon">🔮</span>'
  if (method) {
    html += `<span class="lsp-method">${escapeHtml(method)}</span>`
  }
  if (filePath) {
    const projectRoot = store.state.projectRoot || ''
    const homeDir = store.state.homeDir || ''
    const resolvedPath = resolveFilePath(filePath, projectRoot, homeDir)
    const displayPath = resolvedPath || filePath.replace(/^\.\//, '')
    html += `<span class="lsp-file-path" ${ANNOTATION_SKIP_ATTR}>${escapeHtml(displayPath)}</span>`
    if (resolvedPath) {
      html += fileOpenButtonHtml(resolvedPath)
    }
  }
  html += '</div>'
  return html
}

/**
 * Render Git tool input as a git command card.
 */
function renderGit(input: ToolInput): string {
  const command = str(input.command) || str(input.subcommand)
  const args = input.args || input.arguments || ''

  let html = '<div class="git-tool-view">'
  html += '<span class="git-tool-icon">🔀</span>'
  html += '<div class="git-tool-body">'
  html += '<span class="bash-prompt">$</span>'
  const fullCmd = `git ${command} ${typeof args === 'string' ? args : JSON.stringify(args)}`.trim()
  try {
    html += highlightCode(fullCmd, 'bash')
  } catch {
    html += escapeHtml(fullCmd)
  }
  html += '</div></div>'
  return html
}

/**
 * Render NotebookEdit tool input — same as Edit with cell context.
 * Includes content header with copy + wrap toggle.
 */
function renderNotebookEdit(input: ToolInput): string {
  // NotebookEdit has same diff structure as Edit plus cell info
  const filePath = str(input.file_path)
  const cellIndex = input.cell_index ?? input.cellIndex ?? ''
  const newStr = str(input.new_source) || str(input.new_string)

  const projectRoot = store.state.projectRoot || ''
  const homeDir = store.state.homeDir || ''
  const resolvedPath = resolveFilePath(filePath, projectRoot, homeDir)
  const displayPath = resolvedPath || filePath.replace(/^\.\//, '')
  const lang = detectLang(filePath)

  let html = '<div class="edit-diff-view tool-content-wrap word-wrap">'
  html += `<div class="tool-file-header" ${ANNOTATION_SKIP_ATTR}>`
  html += `<span class="tool-file-path">${escapeHtml(displayPath)}</span>`
  if (resolvedPath) {
    html += fileOpenButtonHtml(resolvedPath)
  }
  if (cellIndex !== '' && cellIndex !== undefined) {
    html += `<span class="edit-diff-replace-all">Cell ${escapeHtml(String(cellIndex))}</span>`
  }
  html += '</div>'

  if (newStr) {
    html += toolContentHeaderHtml('.edit-diff-scroll')
    html += '<div class="edit-diff-scroll"><div class="edit-diff-body">'
    const lines = newStr.split('\n')
    for (const line of lines) {
      html += `<div class="edit-diff-add">${highlightLine(line, lang)}</div>`
    }
    html += '</div></div>'
  }

  html += '</div>'
  return html
}

/**
 * Render input as JSON (the fallback for unregistered tools).
 * Includes content header with copy + wrap toggle.
 */
function renderJsonFallback(input: unknown): string {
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

/** Extra block-level context passed to tool renderers that need it (e.g. PermissionApproval). */
export interface ToolBlockCtx {
  done?: boolean
  status?: string
  output?: string
  /**
   * Stable identity of the ask card this input belongs to, written into the
   * rendered markup as `data-ask-key`. The card body is rendered through
   * `v-html`, so without a key there is no way to associate a freshly-rebuilt
   * card with the answer state the user already entered (see
   * askQuestionState.ts). Callers that render an AskUserQuestion card must
   * supply it; other tools ignore it.
   */
  askKey?: string
}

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

const TOOL_RENDERERS: Record<string, ToolRenderer> = {}
const TOOL_ACTION_HANDLERS: Record<string, ToolActionHandler> = {}
const TOOL_AUTO_EXPAND: Set<string> = new Set()

/**
 * Register a renderer for a tool type.
 * Tool names are matched case-insensitively.
 */
export function registerToolRenderer(toolName: string, renderer: ToolRenderer) {
  TOOL_RENDERERS[toolName.toLowerCase()] = renderer
}

/**
 * Register an action handler for a tool type.
 * Tool names are matched case-insensitively.
 */
export function registerToolActionHandler(toolName: string, handler: ToolActionHandler) {
  TOOL_ACTION_HANDLERS[toolName.toLowerCase()] = handler
}

/**
 * Dispatch a click event to the registered tool action handler.
 * Returns true if a handler consumed the event, false otherwise.
 */
export function handleToolAction(toolName: string, event: Event, emit: (type: string, payload?: unknown) => void): boolean {
  const handler = TOOL_ACTION_HANDLERS[toolName.toLowerCase()]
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
  return TOOL_AUTO_EXPAND.has(toolName.toLowerCase())
}

/**
 * Format tool_use input for display in the expanded tool detail area.
 * Looks up the tool name in the renderer registry; falls back to JSON.
 */
export function formatToolInput(input: unknown, toolName?: string, blockCtx?: ToolBlockCtx): string {
  // Clear pending input annotations from any previous render
  _pendingInputPaths = []
  _pendingInputSHAs = []
  let html: string
  const renderer = toolName ? TOOL_RENDERERS[toolName.toLowerCase()] : undefined
  if (renderer && input && typeof input === 'object') {
    html = renderer(input as ToolInput, blockCtx)
  } else {
    html = renderJsonFallback(input)
  }
  return annotateAndCollect(html, 'input')
}

// ── Tool result output formatting ──

/**
 * Annotate localhost URLs in already-escaped text (e.g. tool output inside <pre>).
 * Unlike annotateLocalhostUrls() which operates on full HTML with block protection,
 * this works on plain escaped text — matching bare URLs and wrapping them
 * with <a> tags + open buttons.
 * Only runs in App mode (same gate as the main annotation composable).
 */
function annotateLocalhostInEscapedText(text: string): string {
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

// ── Tool output renderer registry ──

/**
 * Extra context for output renderers.
 *
 * `input` exists because some results only make sense next to their request:
 * ViewImage's result is a (clipped) image payload whose preview has to be
 * loaded from the input's `image_path`. Callers that have the tool input must
 * pass it; renderers that don't need it ignore the argument.
 */
export interface ToolOutputCtx {
  input?: ToolInput
}

type ToolOutputRenderer = (output: string, ctx?: ToolOutputCtx) => string
const TOOL_OUTPUT_RENDERERS: Record<string, ToolOutputRenderer> = {}

/**
 * Register an output renderer for a tool type.
 * Tool names are matched case-insensitively.
 */
function registerToolOutputRenderer(toolName: string, renderer: ToolOutputRenderer) {
  TOOL_OUTPUT_RENDERERS[toolName.toLowerCase()] = renderer
}

/**
 * Render tool output as terminal-style output (Bash, Git, PowerShell, etc.).
 * Escapes HTML, annotates localhost URLs, wraps in terminal-styled <pre>.
 */
function renderTerminalOutput(output: string): string {
  const escaped = escapeHtml(output)
  const annotated = annotateLocalhostInEscapedText(escaped)
  return `<div class="tool-output-content"><pre>${annotated}</pre></div>`
}

/**
 * Render tool output as syntax-highlighted code (Read output is file contents).
 * Detects language from the tool input's file_path when available.
 */
function renderCodeOutput(output: string): string {
  const escaped = escapeHtml(output)
  const annotated = annotateLocalhostInEscapedText(escaped)
  return `<div class="tool-output-content"><pre>${annotated}</pre></div>`
}

// Accumulated detected paths/SHAs from tool Markdown rendering.
// Separate accumulators for input and output to avoid cross-contamination
// when formatToolInput and formatToolOutput are called in sequence.
let _pendingInputPaths: string[] = []
let _pendingInputSHAs: string[] = []
let _pendingOutputPaths: string[] = []
let _pendingOutputSHAs: string[] = []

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
    _pendingInputPaths.push(...detectedPaths)
    _pendingInputSHAs.push(...detectedSHAs)
  } else {
    _pendingOutputPaths.push(...detectedPaths)
    _pendingOutputSHAs.push(...detectedSHAs)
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
  const paths = scope === 'input' ? _pendingInputPaths : _pendingOutputPaths
  const shas = scope === 'input' ? _pendingInputSHAs : _pendingOutputSHAs
  // Drain accumulators
  if (scope === 'input') {
    _pendingInputPaths = []
    _pendingInputSHAs = []
  } else {
    _pendingOutputPaths = []
    _pendingOutputSHAs = []
  }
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
 * Render tool output as Markdown (for Agent, SendMessage, Skill, etc.).
 * Uses .agent-call-prompt class to reuse the same Markdown styling as tool input.
 */
function renderMarkdownOutput(output: string): string {
  const { html, detectedPaths, detectedSHAs } = renderMarkdown(output, { sanitize: true, wrapTables: false })
  _pendingOutputPaths.push(...detectedPaths)
  _pendingOutputSHAs.push(...detectedSHAs)
  return `<div class="agent-call-prompt">${html}</div>`
}

/**
 * Render a simple success/error status message.
 * For tools that just return "ok" or short status strings.
 */
function renderStatusOutput(output: string): string {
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
  _pendingOutputPaths = []
  _pendingOutputSHAs = []
  // Check for a registered output renderer
  const renderer = toolName ? TOOL_OUTPUT_RENDERERS[toolName.toLowerCase()] : undefined
  // Fallback: smart output (detect JSON vs plain text)
  const html = renderer ? renderer(output, { input }) : renderSmartOutput(output)
  return annotate ? annotateAndCollect(html, 'output') : html
}

// ── Tool output registrations ──

// Terminal-style output (command output)
registerToolOutputRenderer('bash', renderTerminalOutput)
registerToolOutputRenderer('git', renderTerminalOutput)
registerToolOutputRenderer('powershell', renderTerminalOutput)

// Code/file content output
registerToolOutputRenderer('read', renderCodeOutput)

// Status-style output (success/error messages)
registerToolOutputRenderer('write', renderStatusOutput)
registerToolOutputRenderer('edit', renderStatusOutput)
registerToolOutputRenderer('multiedit', renderStatusOutput)
registerToolOutputRenderer('notebookedit', renderStatusOutput)

// Formatted list output
registerToolOutputRenderer('grep', renderCodeOutput)
registerToolOutputRenderer('glob', renderCodeOutput)
registerToolOutputRenderer('ls', renderCodeOutput)

// Web output
registerToolOutputRenderer('websearch', renderCodeOutput)
registerToolOutputRenderer('webfetch', renderCodeOutput)

// Agent/communication output — Markdown rendered
registerToolOutputRenderer('agent', renderMarkdownOutput)
registerToolOutputRenderer('sendmessage', renderMarkdownOutput)

// Search/indexing tools
registerToolOutputRenderer('lsp', renderCodeOutput)
registerToolOutputRenderer('monitor', renderCodeOutput)

// Skill/task output — Markdown rendered
registerToolOutputRenderer('skill', renderMarkdownOutput)
registerToolOutputRenderer('skillmanage', renderMarkdownOutput)
registerToolOutputRenderer('todowrite', renderStatusOutput)
registerToolOutputRenderer('todoread', renderCodeOutput)
registerToolOutputRenderer('deepthink', renderDeepThinkOutput)

// ViewImage's output is the image payload itself (see renderViewImageOutput)
registerToolOutputRenderer('viewimage', renderViewImageOutput)

// ── Tool registrations ──

// Core file/code tools
registerToolRenderer('Edit', renderEditDiff)
registerToolRenderer('Bash', renderBashTerminal)
registerToolRenderer('Read', renderReadPreview)
registerToolRenderer('Write', renderWritePreview)
registerToolRenderer('NotebookEdit', renderNotebookEdit)
registerToolRenderer('MultiEdit', renderEditDiff)       // same diff view as Edit

// Search tools
registerToolRenderer('Grep', renderGrepSearch)
registerToolRenderer('Glob', renderGlobPattern)
registerToolRenderer('LS', renderLSView)

// Web tools
registerToolRenderer('WebSearch', renderWebSearch)
registerToolRenderer('WebFetch', renderWebFetch)

// Agent/communication tools
registerToolRenderer('Agent', renderAgentCall)
registerToolRenderer('wait', renderWaitCall)         // codex collaboration wait (parent blocks on child mailbox)
registerToolRenderer('SendMessage', renderSendMessage)
registerToolRenderer('ComputerUse', renderComputerUse)
registerToolRenderer('TeamCreate', renderTeamTool)
registerToolRenderer('TeamDelete', renderTeamTool)

// Skill/task tools
registerToolRenderer('Skill', renderSkillCall)
registerToolRenderer('SkillManage', renderSkillManage)
registerToolRenderer('TodoWrite', renderTodoWrite)
registerToolRenderer('TodoRead', renderTodoRead)
registerToolRenderer('Task', renderAgentCall)       // ACP generic Task → same as Agent
registerToolRenderer('TaskCreate', renderTaskTool)
registerToolRenderer('TaskUpdate', renderTaskTool)
registerToolRenderer('TaskList', renderTaskTool)
registerToolRenderer('TaskGet', renderTaskTool)
registerToolRenderer('TaskStop', renderTaskTool)
registerToolRenderer('TaskOutput', renderTaskTool)

// Mode/worktree tools
registerToolRenderer('EnterPlanMode', renderModeSwitch)
registerToolRenderer('ExitPlanMode', renderModeSwitch)
registerToolRenderer('EnterWorktree', renderWorktreeSwitch)
registerToolRenderer('LeaveWorktree', renderWorktreeSwitch)

// Chat reply tools
registerToolRenderer('WeChatReply', renderChatReply)
registerToolRenderer('WeComReply', renderChatReply)

// Specialized tools
registerToolRenderer('AskUserQuestion', renderAskUserQuestion)
registerToolRenderer('PermissionApproval', renderPermissionApproval)
registerToolRenderer('save_memory', renderSaveMemory)
registerToolRenderer('DeepThink', renderDeepThink)
registerToolRenderer('StructuredOutput', renderStructuredOutput)
registerToolRenderer('ImageGen', renderImageGen)
registerToolRenderer('Monitor', renderMonitor)
registerToolRenderer('LSP', renderLSP)
registerToolRenderer('Git', renderGit)
registerToolRenderer('ViewImage', renderViewImage)

// Terminal alias
registerToolRenderer('PowerShell', renderBashTerminal)

TOOL_AUTO_EXPAND.add('askuserquestion')
TOOL_AUTO_EXPAND.add('permissionapproval')

// ── ViewImage action handler ──

// Clicking the preview opens the same file the header's open button does, so
// the image can be zoomed in the file viewer. The path rides on the <img>
// because the drawer body is rebuilt from an HTML string (no component refs).
registerToolActionHandler('ViewImage', (event, emit) => {
  const img = (event.target as HTMLElement).closest('.image-view-img') as HTMLElement | null
  if (!img) return false
  const filePath = img.getAttribute('data-file-path')
  if (filePath) emit('file-open', { path: filePath })
  return true
})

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
