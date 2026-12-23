// fileSearch family — Grep (search view) and Glob (pattern view).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { highlightCode } from '@/utils/globals.ts'
import { escapeHtml } from '@/utils/html.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { ANNOTATION_SKIP_ATTR } from '@/utils/annotationScope.ts'
import { mountHtmlOutput, mountHtmlInput, str, renderCodeOutput } from '@/utils/toolRenderKit.ts'
import { Folder, Search } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Grep'],
    presentation: 'expand',
    icon: Search,
    category: 'search',
    title: () => localizedToolName('Grep'),
    mount: mountHtmlInput(renderGrepSearch),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:Glob'],
    presentation: 'expand',
    icon: Folder,
    category: 'search',
    title: () => localizedToolName('Glob'),
    mount: mountHtmlInput(renderGlobPattern),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
]

export default decls
