// fileRead family — Read (preview) / Write (write preview) / LS (directory view).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolBlockCtx } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { detectLang, highlightLine } from '@/utils/diff.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import {
  mountHtmlOutput,
  mountHtmlInput,
  str,
  inputPath,
  lineNum,
  filePathHeader,
  toolContentHeaderHtml,
  renderCodeOutput,
  renderStatusOutput,
} from '@/utils/toolRenderKit.ts'
import { Eye, Folder, PenLine } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Read'],
    presentation: 'expand',
    icon: Eye,
    category: 'file',
    title: () => localizedToolName('Read'),
    mount: mountHtmlInput(renderReadPreview),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:Write'],
    presentation: 'expand',
    icon: PenLine,
    category: 'file',
    title: () => localizedToolName('Write'),
    mount: mountHtmlInput(renderWritePreview),
    mountOutput: mountHtmlOutput(renderStatusOutput),
  },
  {
    bindings: ['tool:LS'],
    presentation: 'expand',
    icon: Folder,
    category: 'file',
    title: () => localizedToolName('LS'),
    mount: mountHtmlInput(renderLSView),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
]

export default decls
