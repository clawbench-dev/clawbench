// bash family — Bash / PowerShell (terminal view) and Git (git command card).
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { highlightCode } from '@/utils/globals.ts'
import { escapeHtml } from '@/utils/html.ts'
import {
  str,
  num,
  toolContentHeaderHtml,
  renderTerminalOutput,
} from '@/utils/toolRenderKit.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:Bash', 'tool:PowerShell'],
    presentation: 'expand',
    renderInput: renderBashTerminal,
    renderOutput: renderTerminalOutput,
  },
  {
    bindings: ['tool:Git'],
    presentation: 'expand',
    renderInput: renderGit,
    renderOutput: renderTerminalOutput,
  },
]

export default decls
