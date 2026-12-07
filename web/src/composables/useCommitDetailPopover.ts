import { reactive } from 'vue'
import { useOverlayForm } from './useOverlayForm.ts'

/**
 * One changed file in a commit, as returned by /api/git/commit-detail.
 * `binary` means git reports no line counts ("-" for both).
 */
export interface CommitDetailFile {
    path: string
    type: string
    added: number
    deleted: number
    binary?: boolean
}

/** Payload of /api/git/commit-detail — everything the popover card shows. */
export interface CommitDetail {
    sha: string
    subject: string
    body: string
    author: string
    date: string
    refs: string[]
    parents: string[]
    isMerge: boolean
    files: CommitDetailFile[]
    totalFiles: number
    added: number
    deleted: number
}

export type CommitDetailStatus = 'loading' | 'ready' | 'error'

/**
 * Which shape the card opens in, decided at open time (see useOverlayForm):
 * a floating card on a wide/fine-pointer screen, a bottom drawer on touch or a
 * narrow viewport.
 */
export type CommitDetailForm = 'card' | 'sheet'

export interface CommitDetailPopoverState {
    visible: boolean
    /** The SHA exactly as written in the message — that is what the user clicked. */
    sha: string
    anchorEl: HTMLElement | null
    status: CommitDetailStatus
    detail: CommitDetail | null
    form: CommitDetailForm
}

/**
 * Module-level state: the card is mounted once (App.vue) and driven from
 * everywhere a commit chip can be clicked. Same shape as the other global
 * overlays (useCompletionPopover) — no per-message component instance.
 */
export const commitDetailState = reactive<CommitDetailPopoverState>({
    visible: false,
    sha: '',
    anchorEl: null,
    status: 'loading',
    detail: null,
    form: 'card',
})

/** Recently opened commits, so re-opening the same chip is instant. */
const MAX_CACHE = 50
const detailCache = new Map<string, CommitDetail>()

function cacheDetail(detail: CommitDetail): void {
    for (const key of [detail.sha, detail.sha.slice(0, 7)]) {
        if (detailCache.size >= MAX_CACHE && !detailCache.has(key)) {
            const oldest = detailCache.keys().next().value
            if (oldest !== undefined) detailCache.delete(oldest)
        }
        detailCache.set(key, detail)
    }
}

/**
 * Bumped on every open/close so a response for a card the user already
 * dismissed (or replaced by clicking another chip) never paints.
 */
let requestToken = 0

export function closeCommitDetailPopover(): void {
    requestToken++
    commitDetailState.visible = false
    commitDetailState.anchorEl = null
    commitDetailState.sha = ''
    commitDetailState.detail = null
    commitDetailState.status = 'loading'
    commitDetailState.form = 'card'
}

async function loadDetail(sha: string): Promise<void> {
    const token = ++requestToken
    if (detailCache.has(sha)) {
        const cached = detailCache.get(sha)!
        commitDetailState.detail = cached
        commitDetailState.status = 'ready'
        return
    }
    const detail = await fetchCommitDetail(sha)
    if (token !== requestToken) return
    commitDetailState.detail = detail
    commitDetailState.status = detail ? 'ready' : 'error'
}

/**
 * Load one commit's detail, from the cache when possible.
 *
 * The chat card and the history tab's meta panel both call this, so a commit
 * opened in one place costs nothing in the other. Returns null when the commit
 * cannot be read (deleted, or not in this project).
 */
export async function fetchCommitDetail(sha: string): Promise<CommitDetail | null> {
    const cached = detailCache.get(sha)
    if (cached) return cached
    try {
        const resp = await fetch(`/api/git/commit-detail?sha=${encodeURIComponent(sha)}`)
        if (!resp.ok) throw new Error(`commit-detail HTTP ${resp.status}`)
        const detail = (await resp.json()) as CommitDetail
        if (!detail?.sha) throw new Error('commit-detail: empty payload')
        cacheDetail(detail)
        return detail
    } catch {
        return null
    }
}

/**
 * Open the card anchored at `anchorEl` for `sha`.
 *
 * Positioning, dismissal and rendering live in CommitDetailPopover.vue; this
 * only sets what to show. A cached commit renders in the same tick (no
 * skeleton flash for a chip the user already opened).
 */
export function openCommitDetailPopover(anchorEl: HTMLElement, sha: string): void {
    commitDetailState.visible = true
    commitDetailState.anchorEl = anchorEl
    commitDetailState.sha = sha
    // Same decision the file quick-preview makes (useOverlayForm): a floating
    // card where there is room beside the chip, a drawer where there is not.
    commitDetailState.form = useOverlayForm().form()
    const cached = detailCache.get(sha)
    commitDetailState.detail = cached ?? null
    commitDetailState.status = cached ? 'ready' : 'loading'
    if (!cached) void loadDetail(sha)
}

/** Open for a different chip, or dismiss when the same chip is clicked again. */
export function toggleCommitDetailPopover(anchorEl: HTMLElement, sha: string): void {
    const same = commitDetailState.visible
        && commitDetailState.anchorEl === anchorEl
        && commitDetailState.sha === sha
    if (same) closeCommitDetailPopover()
    else openCommitDetailPopover(anchorEl, sha)
}

/** Drop the cache (project/worktree switch invalidates every SHA). */
export function clearCommitDetailCache(): void {
    detailCache.clear()
}

/**
 * Shared handler for a click inside rendered message HTML (v-html).
 *
 * Every surface that renders annotated markdown used to repeat "closest chip →
 * dispatch navigate-to-commit". The chip now opens the detail card, while the
 * small git button beside it keeps its old meaning (jump to the commit's files
 * in the history tab).
 *
 * Returns true when the click belonged to a commit annotation and the caller
 * should stop processing it.
 */
export function handleCommitAnnotationClick(event: MouseEvent): boolean {
    const target = event.target as HTMLElement | null
    const el = target?.closest<HTMLElement>('.chat-commit-hash, .chat-commit-open-btn')
    if (!el) return false
    event.preventDefault()
    event.stopPropagation()
    const sha = el.getAttribute('data-commit-sha')
    if (!sha) return true
    if (el.classList.contains('chat-commit-open-btn')) {
        closeCommitDetailPopover()
        window.dispatchEvent(new CustomEvent('navigate-to-commit', { detail: { sha } }))
        return true
    }
    toggleCommitDetailPopover(el, sha)
    return true
}

export function useCommitDetailPopover() {
    return {
        state: commitDetailState,
        close: closeCommitDetailPopover,
    }
}
