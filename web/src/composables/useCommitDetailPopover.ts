import { reactive } from 'vue'
import { useOverlayForm } from './useOverlayForm.ts'
import { getLastOverlayScopeTarget, overlayScopeTargetOf } from '@/composables/overlayScope'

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
    /** Panel/column the triggering chip lives in; null = global. */
    scopeTarget?: HTMLElement | null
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
    scopeTarget: null,
})

/** Recently opened commits, so re-opening the same chip is instant. */
const MAX_CACHE = 50
const detailCache = new Map<string, CommitDetail>()

/**
 * Store a loaded commit under every key a chip might be written with.
 *
 * `requestedSha` is the text the user actually clicked (7, 8 or 12 hex chars —
 * git grows the abbreviation as needed), and the response only carries the full
 * SHA. Keying solely off the response meant a chip showing `a3d27613` never hit
 * the cache: the same commit was re-fetched on every open and a prefetch did
 * not help the click that followed it.
 */
function cacheDetail(detail: CommitDetail, requestedSha = ''): void {
    const keys = new Set([detail.sha, detail.sha.slice(0, 7), requestedSha])
    for (const key of keys) {
        if (!key) continue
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

/**
 * The chip currently wearing the loading class.
 *
 * The chip lives in rendered message HTML (v-html), so it cannot read reactive
 * state — the class is the only way to show "your click registered" at the
 * exact spot the user clicked, while the card is still fetching.
 */
let loadingAnchor: HTMLElement | null = null

/** Put the chip into (or out of) its loading state. */
function setAnchorLoading(el: HTMLElement | null, on: boolean): void {
    el?.classList.toggle('is-loading', on)
}

function clearAnchorLoading(): void {
    setAnchorLoading(loadingAnchor, false)
    loadingAnchor = null
}

export function closeCommitDetailPopover(): void {
    requestToken++
    clearAnchorLoading()
    commitDetailState.visible = false
    commitDetailState.anchorEl = null
    commitDetailState.sha = ''
    commitDetailState.detail = null
    commitDetailState.status = 'loading'
    commitDetailState.form = 'card'
    commitDetailState.scopeTarget = null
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
    clearAnchorLoading()
    if (token !== requestToken) return
    commitDetailState.detail = detail
    commitDetailState.status = detail ? 'ready' : 'error'
}

/**
 * Requests already on the wire, keyed by the SHA as written in the message.
 *
 * The card is prefetched on hover and then opened by the click, so both paths
 * ask for the same commit within milliseconds of each other. Without this they
 * would be two requests and the second one would land after the card had
 * already painted its skeleton.
 */
const inFlight = new Map<string, Promise<CommitDetail | null>>()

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
    const pending = inFlight.get(sha)
    if (pending) return pending

    const request = (async (): Promise<CommitDetail | null> => {
        try {
            const resp = await fetch(`/api/git/commit-detail?sha=${encodeURIComponent(sha)}`)
            if (!resp.ok) throw new Error(`commit-detail HTTP ${resp.status}`)
            const detail = (await resp.json()) as CommitDetail
            if (!detail?.sha) throw new Error('commit-detail: empty payload')
            cacheDetail(detail, sha)
            return detail
        } catch {
            return null
        }
    })()
    inFlight.set(sha, request)
    try {
        return await request
    } finally {
        inFlight.delete(sha)
    }
}

/**
 * Warm the cache for a commit the user is about to open.
 *
 * Called on hover (and on touch-down) of a hash chip: the detail endpoint runs
 * a few git commands, which is long enough to be noticed when it happens after
 * the click. A cached or already-requested SHA costs nothing, so this is safe
 * to call on every hover.
 */
export function prefetchCommitDetail(sha: string): void {
    if (!sha || detailCache.has(sha) || inFlight.has(sha)) return
    void fetchCommitDetail(sha)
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
    commitDetailState.scopeTarget = overlayScopeTargetOf(anchorEl) ?? getLastOverlayScopeTarget()
    commitDetailState.sha = sha
    // Same decision the file quick-preview makes (useOverlayForm): a floating
    // card where there is room beside the chip, a drawer where there is not.
    commitDetailState.form = useOverlayForm().form()
    const cached = detailCache.get(sha)
    commitDetailState.detail = cached ?? null
    commitDetailState.status = cached ? 'ready' : 'loading'
    // Feedback starts at the click, not when the response lands: the chip spins
    // while the card is fetching.
    clearAnchorLoading()
    if (!cached) {
        loadingAnchor = anchorEl
        setAnchorLoading(anchorEl, true)
        void loadDetail(sha)
    }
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
    inFlight.clear()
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
