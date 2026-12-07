import { ref, type Ref } from 'vue'
import { getCachedCommitInfo } from '@/composables/useCommitHashAnnotation.ts'

// Module-level pending SHA — set by chat click, consumed by Git history components
const pendingSha = ref<string | null>(null)

/**
 * The full pending request: which commit, and optionally which file in it.
 *
 * `pendingSha` alone cannot express "that commit, that file's diff", and it
 * also cannot re-trigger a watcher when the SAME commit is asked for again
 * (a ref set to its current value does not notify). A fresh object per request
 * solves both — the hosts watch this, not the SHA.
 */
const pendingNav = ref<{ sha: string; filePath: string } | null>(null)

// Module-level pending manage navigation — set by branch badge click, consumed by Git history components
const pendingManageView = ref(false)

/**
 * Set a pending commit navigation request.
 * Called from App.vue's handleNavigateToCommit.
 *
 * `filePath` is optional: with it the history host drills straight into that
 * file's diff instead of stopping at the commit's file list. That is what a
 * click on a file row in the commit-detail card asks for.
 */
export function setPendingCommitNavigation(sha: string, filePath = '') {
    pendingSha.value = sha
    pendingNav.value = { sha, filePath }
}

/**
 * Check if there's a pending commit navigation and consume it.
 * Returns the SHA or null.
 */
export function consumePendingCommitNavigation(): string | null {
    const sha = pendingSha.value
    pendingSha.value = null
    pendingNav.value = null
    return sha
}

/**
 * Consume the whole pending request (commit + optional file).
 *
 * This is what the history hosts use: one call gives them both halves, so a
 * file path can never be left behind for the next navigation to pick up.
 */
export function consumePendingCommitNav(): { sha: string; filePath: string } | null {
    const nav = pendingNav.value
    pendingNav.value = null
    pendingSha.value = null
    return nav
}

/**
 * Reset module-level state for testing.
 * @internal
 */
export function _resetPendingShaForTesting() {
    pendingSha.value = null
    pendingNav.value = null
    pendingManageView.value = false
}

/**
 * Set a pending manage-view navigation request.
 * Called from AppHeader's branch badge click.
 */
export function setPendingManageNavigation() {
    pendingManageView.value = true
}

/**
 * Check if there's a pending manage-view navigation and consume it.
 * Returns true if pending, false otherwise.
 */
export function consumePendingManageNavigation(): boolean {
    const pending = pendingManageView.value
    pendingManageView.value = false
    return pending
}

/**
 * The reactive pending SHA ref. GitHistory components can watch this
 * to handle navigation even when already mounted and active.
 */
export { pendingSha }

/**
 * The reactive pending request (commit + optional file). Hosts watch this so a
 * repeated request for the same commit still fires.
 */
export { pendingNav as pendingCommitNav }

/**
 * The reactive pending manage-view ref. GitHistory components can watch this
 * to handle navigation even when already mounted and active.
 */
export { pendingManageView }

/**
 * Shared commit navigation logic for GitHistory components.
 * Takes the component's reactive state and functions as parameters.
 */
export function useCommitNavigation(options: {
    commits: Ref<Record<string, unknown>[]>
    selectedSHA: Ref<string | null>
    currentView: Ref<string>
    loadCommitFiles: (sha: string) => Promise<void>
    loadProjectHistory?: () => Promise<void>
}) {
    const { commits, selectedSHA, currentView, loadCommitFiles, loadProjectHistory } = options

    /**
     * Fetch a single commit's info via verify-commits API.
     */
    async function fetchCommitInfo(sha: string): Promise<Record<string, unknown> | null> {
        try {
            const resp = await fetch('/api/git/verify-commits', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ shas: [sha] }),
            })
            if (!resp.ok) return null
            const data = await resp.json()
            const info = data.results?.[sha]
            return (info && info.sha) ? info : null
        } catch {
            return null
        }
    }

    /**
     * Navigate directly to a specific commit's files view.
     * Accepts short or full SHA. Resolves to full SHA for consistent state.
     * Ensures the commit info is in the commits array so breadcrumbs work.
     */
    async function navigateToCommit(sha: string) {
        // Resolve short SHA to full SHA and get commit info BEFORE switching view
        // to avoid showing an empty files view while the async fetch is in progress.
        let commitInfo = commits.value.find((c: Record<string, unknown>) => c.sha === sha || (typeof c.sha === 'string' && c.sha.startsWith(sha)))
        if (!commitInfo) {
            // Try annotation cache first
            const cached = getCachedCommitInfo(sha)
            if (cached && cached.sha) {
                commitInfo = cached
                commits.value.unshift(cached)
            } else {
                // Fetch commit info via API (returns full SHA)
                const fetched = await fetchCommitInfo(sha)
                if (fetched && fetched.sha) {
                    commitInfo = fetched
                    if (!commits.value.find((c: Record<string, unknown>) => c.sha === fetched.sha)) {
                        commits.value.unshift(fetched)
                    }
                }
            }
        }

        // Use the full SHA from commit info for consistent state
        const fullSha = (commitInfo?.sha as string) || sha
        selectedSHA.value = fullSha

        // Switch to files view only after commit info is resolved
        currentView.value = 'files'

        loadCommitFiles(fullSha as string).catch(() => {})
    }

    /**
     * Handle drill-back to commits list when arriving from a deep-linked commit.
     * Loads the full project history if the commits array only has the one commit.
     */
    function handleDrillBackToCommits() {
        if (commits.value.length <= 1 && loadProjectHistory) {
            loadProjectHistory()
        }
    }

    return {
        navigateToCommit,
        handleDrillBackToCommits,
        fetchCommitInfo,
    }
}
