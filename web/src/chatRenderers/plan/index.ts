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
import { mountHtmlInput, str, MODE_SWITCH_ICON_SVG } from '@/utils/toolRenderKit.ts'
import { CheckCircle2, Compass, FolderSync } from 'lucide-vue-next'
import { localizedToolName } from '@/utils/toolNames.ts'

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
    bindings: ['tool:EnterPlanMode'],
    presentation: 'expand',
    icon: Compass,
    category: 'plan',
    title: () => localizedToolName('EnterPlanMode'),
    mount: mountHtmlInput(renderModeSwitch),
  },
  {
    bindings: ['tool:ExitPlanMode'],
    presentation: 'expand',
    icon: CheckCircle2,
    category: 'plan',
    title: () => localizedToolName('ExitPlanMode'),
    mount: mountHtmlInput(renderModeSwitch),
  },
  {
    bindings: ['tool:EnterWorktree'],
    presentation: 'expand',
    icon: FolderSync,
    category: 'plan',
    title: () => localizedToolName('EnterWorktree'),
    mount: mountHtmlInput(renderWorktreeSwitch),
  },
  {
    bindings: ['tool:LeaveWorktree'],
    presentation: 'expand',
    icon: FolderSync,
    category: 'plan',
    title: () => localizedToolName('LeaveWorktree'),
    mount: mountHtmlInput(renderWorktreeSwitch),
  },
]

export default decls
