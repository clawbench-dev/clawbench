import { ref } from 'vue'

/**
 * Pending "show me this branch in 项目历史" request.
 *
 * A branch-name chip can be rendered by any markdown surface (chat, file
 * preview, task detail…), but only the history panel can act on it. The click
 * layer therefore stores the branch here and switches to the history tab; the
 * panel consumes the request on mount (first open) or through the watcher
 * (panel already mounted).
 *
 * A ref holding a plain string is enough: it is not re-requested for the same
 * branch while it is still pending (the consumer clears it), and a repeated
 * click sets an identical value — Vue does not notify for that, which is fine
 * because a consumed request has already been cleared to ''.
 */
const pendingBranch = ref('')

/** Ask the history panel to show `name` (read-only branch view). */
export function setPendingBranchNavigation(name: string): void {
    pendingBranch.value = name || ''
}

/** Take the pending request (clears it). Returns '' when there is none. */
export function consumePendingBranchNav(): string {
    const name = pendingBranch.value
    pendingBranch.value = ''
    return name
}

/** The reactive pending branch ref — the history panel watches this. */
export { pendingBranch }

/**
 * Reset module-level state for testing.
 * @internal
 */
export function _resetPendingBranchForTesting(): void {
    pendingBranch.value = ''
}
