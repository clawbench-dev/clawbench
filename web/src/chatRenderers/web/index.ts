// web family — WebSearch (query view) and WebFetch (url fetch view).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'
import { EXTERNAL_LINK_CLASS, isExternalHref } from '@/utils/externalLinkNode.ts'
import { mountHtmlOutput, mountHtmlInput, str, num, renderCodeOutput } from '@/utils/toolRenderKit.ts'
import { Globe } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:WebSearch'],
    presentation: 'expand',
    icon: Globe,
    category: 'search',
    title: () => localizedToolName('WebSearch'),
    mount: mountHtmlInput(renderWebSearch),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
  {
    bindings: ['tool:WebFetch'],
    presentation: 'expand',
    icon: Globe,
    category: 'search',
    title: () => localizedToolName('WebFetch'),
    mount: mountHtmlInput(renderWebFetch),
    mountOutput: mountHtmlOutput(renderCodeOutput),
  },
]

export default decls
