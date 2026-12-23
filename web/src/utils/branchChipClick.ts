import { setPendingBranchNavigation } from '@/composables/useBranchNavigation'

/**
 * Document-level click layer for branch-name chips.
 *
 * Why one global listener instead of a per-host handler: a branch chip is
 * rendered by every markdown surface (chat bubbles, tool detail, forge detail,
 * task prompt/execution, file preview, meeting minutes). The file-path and
 * commit-hash chips each had to be wired into a dozen hosts; one capture-phase
 * listener covers every present and future host.
 *
 * CAPTURE phase is load-bearing for the same reason as `inertPathClick.ts`:
 * the chip can sit inside a host element that has its own click handler, and
 * `stopPropagation()` keeps that handler from also acting on the click.
 */
export function installBranchChipClick(openBranch: (branch: string) => void): () => void {
    function handler(e: MouseEvent) {
        // A drag that selected text inside the chip still ends in a click on it.
        // dragClickGuard (installed before this layer — see App.vue) suppresses
        // those with preventDefault; honouring the flag keeps a text selection
        // from switching tabs.
        if (e.defaultPrevented) return
        // Primary button only; modified clicks keep their usual meaning.
        if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return

        const target = e.target as Element | null
        // The chip and its trailing icon button are both actionable targets —
        // same contract as the path / commit / worktree chips.
        const chip = target?.closest?.<HTMLElement>('.chat-branch-name[data-branch-name], .chat-branch-open-btn[data-branch-name]')
        if (!chip) return

        const branch = chip.getAttribute('data-branch-name')
        if (!branch) return

        e.preventDefault()
        e.stopPropagation()
        openBranch(branch)
    }

    document.addEventListener('click', handler, true)
    return () => document.removeEventListener('click', handler, true)
}

/**
 * Default opener: ask the history panel for that branch, then switch to it.
 *
 * The request is set BEFORE the tab switch so a history panel that mounts on
 * this switch finds it in `onMounted`.
 */
export function openBranchInHistory(branch: string, switchTab: (tab: string) => void): void {
    setPendingBranchNavigation(branch)
    switchTab('history')
}
