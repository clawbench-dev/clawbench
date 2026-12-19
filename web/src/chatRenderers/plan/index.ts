// plan family — plan-mode and worktree switching tools:
// EnterPlanMode / ExitPlanMode and EnterWorktree / LeaveWorktree.
//
// Moved verbatim out of utils/renderToolDetail.ts; the emitted HTML is pinned
// byte for byte by utils/__tests__/renderGolden.test.ts.

import type { RenderDecl } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { resolveFilePath, fileOpenButtonHtml } from '@/composables/useFilePathAnnotation.ts'
import { store } from '@/stores/app.ts'
import { str, MODE_SWITCH_ICON_SVG } from '@/utils/toolRenderKit.ts'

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

const decls: RenderDecl[] = [
  {
    bindings: ['tool:EnterPlanMode', 'tool:ExitPlanMode'],
    presentation: 'expand',
    renderInput: renderModeSwitch,
  },
  {
    bindings: ['tool:EnterWorktree', 'tool:LeaveWorktree'],
    presentation: 'expand',
    renderInput: renderWorktreeSwitch,
  },
]

export default decls
