// permission family — the PermissionApproval card body + its click handler.
//
// The click handler (POST /api/ai/permission/respond, the double-response
// guard, the disabled-pill look) lives in ./action.ts and is attached to this
// declaration as `onAction`; it matches `.permission-btn`, `data-option-id` /
// `data-kind`, `.permission-approval-view`, `.permission-responded` and
// `.permission-auto-approved` in this markup, so those names are part of the
// contract. The rendered HTML is pinned byte for byte by
// utils/__tests__/renderGolden.test.ts.
//
// Moved verbatim out of utils/renderToolDetail.ts.

import type { RenderDecl, ToolBlockCtx, ToolSummaryBlock } from '@/utils/renderModuleTypes.ts'
import type { ToolInput } from '@/utils/toolRenderKit.ts'
import { escapeHtml } from '@/utils/html.ts'
import { gt } from '@/composables/useLocale'
import { teamMemberColorVar } from '@/utils/teamMemberColor.ts'
import { localizedToolName } from '@/utils/toolNames.ts'
import { tailPath } from '@/utils/path.ts'
import { ShieldAlert } from 'lucide-vue-next'
import {
  mountHtmlInput,
  str,
  PERMISSION_OK_ICON_SVG,
  PERMISSION_DENY_ICON_SVG,
} from '@/utils/toolRenderKit.ts'
import { handlePermissionApprovalAction } from './action.ts'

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
 * PermissionApproval input wraps the underlying tool request:
 * { toolName: 'Bash', toolInput: '{"command":"..."}', options: [...] }.
 * Summarize to the requested command / file / tool so the card strip shows
 * WHAT the agent wants to run instead of a junk fallback (permissionId etc).
 */
function permissionApprovalSummary(block: ToolSummaryBlock): string {
  const input = block.input
  if (!input || typeof input !== 'object' || Array.isArray(input)) return ''
  const raw = input.toolInput
  if (typeof raw === 'string' && raw) {
    try {
      const parsed = JSON.parse(raw)
      if (parsed && typeof parsed.command === 'string' && parsed.command) return parsed.command
      if (parsed && (typeof parsed.file_path === 'string' && parsed.file_path)) return tailPath(parsed.file_path)
    } catch { /* non-JSON — fall through */ }
  }
  if (typeof input.toolName === 'string' && input.toolName) return input.toolName
  return ''
}

const decls: RenderDecl[] = [
  {
    bindings: ['tool:PermissionApproval'],
    presentation: 'inline',
    autoExpand: true,
    icon: ShieldAlert,
    category: 'permission',
    title: () => localizedToolName('PermissionApproval'),
    summary: permissionApprovalSummary,
    mount: mountHtmlInput(renderPermissionApproval),
    onAction: handlePermissionApprovalAction,
  },
]

export default decls
