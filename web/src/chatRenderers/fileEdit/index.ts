// fileEdit family — Edit / MultiEdit (shared diff view) and NotebookEdit.
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { detectLang, highlightLine } from '@/utils/diff.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import { mountHtmlOutput, mountHtmlInput, inputPath, str, toolContentHeaderHtml, renderStatusOutput } from '@/utils/toolRenderKit.ts'
import { FilePenLine } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Edit'],
    presentation: 'expand',
    icon: FilePenLine,
    category: 'file',
    title: () => localizedToolName('Edit'),
    mount: mountHtmlInput(renderEditDiff),
    mountOutput: mountHtmlOutput(renderStatusOutput),
  },
  {
    bindings: ['tool:MultiEdit'],
    presentation: 'expand',
    icon: FilePenLine,
    category: 'file',
    title: () => localizedToolName('MultiEdit'),
    mount: mountHtmlInput(renderEditDiff),
    mountOutput: mountHtmlOutput(renderStatusOutput),
  },
  {
    bindings: ['tool:NotebookEdit'],
    presentation: 'expand',
    icon: FilePenLine,
    category: 'file',
    title: () => localizedToolName('NotebookEdit'),
    mount: mountHtmlInput(renderNotebookEdit),
    mountOutput: mountHtmlOutput(renderStatusOutput),
  },
]

export default decls
