// PermissionApproval card — click handler.
//
// Moved verbatim out of utils/renderToolDetail.ts. The handler matches
// `.permission-btn`, `data-option-id` / `data-kind`, `.permission-approval-view`,
// `.permission-responded` and `.permission-auto-approved` in the markup emitted
// by ./index.ts (those names are part of the contract). It is exported as
// `handlePermissionApprovalAction` and wired through the family declaration's
// `onAction` (utils/renderToolDetail.ts registers every declaration's onAction).

import { isShareMode } from '@/share/shareMode'
import { getSessionId } from '@/composables/useSessionIdentity.ts'
import { gt } from '@/composables/useLocale'
import { appLog } from '@/utils/appLog'

const TAG = 'renderToolDetail'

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

/** Click handler for the PermissionApproval card (the declaration's onAction). */
export function handlePermissionApprovalAction(event: Event, _emit: (type: string, payload?: unknown, detail?: unknown) => void): boolean {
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
}
