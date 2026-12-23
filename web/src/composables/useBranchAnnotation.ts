import { gt } from '@/composables/useLocale'
import { isShareMode } from '@/share/shareMode'
import { escapeHtml } from '@/utils/html.ts'
import { EXTERNAL_LINK_CLASS } from '@/utils/externalLinkNode.ts'
import { isAnnotationSkipped } from '@/utils/annotationScope.ts'

/**
 * SVG icon markup for the branch action button (GitBranch icon from lucide).
 * Same shape as COMMIT_OPEN_ICON_SVG / WORKTREE_ICON_SVG: an inline <svg> that
 * `markInlineSvgs` leaves alone because it sits inside a <button>.
 */
export const BRANCH_ICON_SVG = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" width="12" height="12"><line x1="6" y1="3" x2="6" y2="15"/><circle cx="18" cy="6" r="3"/><circle cx="6" cy="18" r="3"/><path d="M18 9a9 9 0 0 1-9 9"/></svg>'

/**
 * Generate the HTML for the branch action button that follows a branch chip.
 *
 * Every other annotation chip (file path, commit hash, worktree) has this
 * trailing button — it is what tells the reader the chip is actionable without
 * relying on the colour alone, and it is the tap target on touch screens. The
 * click layer (utils/branchChipClick.ts) treats the button and the chip alike.
 */
export function branchOpenButtonHtml(branch: string): string {
    return `<button class="chat-branch-open-btn" data-branch-name="${escapeHtml(branch)}" title="${escapeHtml(gt('git.branchView.chipTitle', { branch }))}">${BRANCH_ICON_SVG}</button>`
}

/**
 * Branch-name annotation.
 *
 * A string in rendered markdown that is EXACTLY the name of one of the
 * project's local branches becomes a clickable chip that opens 项目历史 on that
 * branch (read-only — the workspace is not switched).
 *
 * Two shapes have to be told apart, which is the whole difficulty of this
 * annotator:
 *
 *   - `feature/foo` looks like a relative file path. The file-path annotator
 *     runs first and claims it (in a `<code>` body it does so outright; in
 *     prose only strings with an extension / trailing slash match, so prose is
 *     usually left alone). A path chip whose text is a branch name is therefore
 *     marked with `data-branch-name`, and `verifyFilePaths` turns it into a
 *     branch chip when the path turns out not to exist — a branch name almost
 *     never does. When the path DOES exist on disk the path chip stays: the
 *     file is the more specific target.
 *   - `main`, `dev`: plain words. Matching is boundary-aware so `main` does not
 *     fire inside `main.go`, `domain` or `origin/main`.
 *
 * Runs with the other annotators in the markdown pipeline, so every surface
 * that annotates file paths (chat, tool detail, forge detail, task views, file
 * preview, meeting minutes) gets branch chips too.
 */

/** Cache: projectRoot → branch names (empty = not a repository / unavailable) */
const branchListCache = new Map<string, string[]>()

/** In-flight dedup: projectRoot → pending promise */
const pendingBranchFetches = new Map<string, Promise<string[]>>()

/**
 * Fetch the project's local branch names and cache them.
 * Returns the cached list when available.
 */
async function fetchBranchList(projectRoot: string): Promise<string[]> {
    // Anonymous share page: /api/git/branches is unreachable and branch chips
    // would be inert there anyway — skip the pointless 401.
    if (isShareMode()) return []

    const cached = branchListCache.get(projectRoot)
    if (cached) return cached

    const pending = pendingBranchFetches.get(projectRoot)
    if (pending) return pending

    const fetchPromise = (async () => {
        try {
            const resp = await fetch('/api/git/branches')
            if (!resp.ok) return []
            const data = await resp.json()
            // An older server does not understand `?ref=`, so opening the
            // history panel on a branch it cannot read would show the CURRENT
            // branch's commits under that branch's name. Annotate nothing
            // instead (same gate the branch picker uses).
            if (!data?.isGit || data.refView !== true) return []
            const names: string[] = (data.branches || [])
                .map((b: { name?: unknown }) => b?.name)
                .filter((n: unknown): n is string => typeof n === 'string' && n.length > 0)
            branchListCache.set(projectRoot, names)
            return names
        } catch {
            return []
        } finally {
            pendingBranchFetches.delete(projectRoot)
        }
    })()

    pendingBranchFetches.set(projectRoot, fetchPromise)
    return fetchPromise
}

/**
 * Pre-warm the branch list cache so `annotateBranchNamesIn` finds data
 * synchronously. A cache miss triggers a background fetch and returns the HTML
 * unannotated; the next render picks the chips up.
 */
export async function warmBranchCache(projectRoot: string): Promise<void> {
    if (!projectRoot) return
    await fetchBranchList(projectRoot)
}

/** Drop the cache (project switch). */
export function clearBranchCache(): void {
    branchListCache.clear()
}

/** Branch names already fetched for a project (empty when nothing is cached). */
export function getCachedBranchNames(projectRoot: string): string[] {
    return branchListCache.get(projectRoot) ?? []
}

// ── Matching ──

/**
 * Characters that continue a path / identifier token. A branch-name hit must
 * not touch one of these on either side, or `main` would fire inside
 * `main.go`, `origin/main`, `domain` and `feature/foobar`.
 */
const TOKEN_CHAR_RE = /[A-Za-z0-9_\-/.]/

/**
 * Whether the matched range sits on a token boundary.
 *
 * A trailing `.` is ambiguous: `把 feature/foo 合并了` vs `feature/foo.` (a
 * sentence end) vs `feature/foo.md` (a longer path). It ends the token only
 * when no token character follows it.
 */
export function isBranchBoundary(text: string, start: number, end: number): boolean {
    const before = start > 0 ? text[start - 1] : ''
    if (before && TOKEN_CHAR_RE.test(before)) return false
    const after = end < text.length ? text[end] : ''
    if (!after) return true
    if (after === '.') {
        const next = text[end + 1] ?? ''
        return !next || !TOKEN_CHAR_RE.test(next)
    }
    return !TOKEN_CHAR_RE.test(after)
}

interface BranchMatch {
    index: number
    length: number
    name: string
}

/**
 * Find every branch name in `text`, boundary-checked, longest wins on overlap
 * (`main` must not win a slice of `main-hotfix`).
 */
export function findBranchMatches(text: string, names: string[]): BranchMatch[] {
    const matches: BranchMatch[] = []
    for (const name of names) {
        if (!name) continue
        let pos = 0
        while ((pos = text.indexOf(name, pos)) !== -1) {
            const end = pos + name.length
            if (isBranchBoundary(text, pos, end)) {
                matches.push({ index: pos, length: name.length, name })
            }
            pos = end
        }
    }
    matches.sort((a, b) => a.index - b.index || b.length - a.length)
    const kept: BranchMatch[] = []
    let lastEnd = 0
    for (const m of matches) {
        if (m.index >= lastEnd) {
            kept.push(m)
            lastEnd = m.index + m.length
        }
    }
    return kept
}

// ── Annotation ──

/**
 * Annotate branch names inside an already-parsed Document, mutating it in place.
 *
 * Step 1 marks path chips whose text is a branch name so `verifyFilePaths` can
 * promote a verified-missing path into a branch chip (see the file header).
 * Step 2 wraps branch names in text nodes (including inside `<code>`).
 *
 * `applied` is false when there was nothing to do (no cached branch list, or
 * the project has no branches), so the string wrapper can return the original
 * HTML untouched instead of a re-serialized equivalent.
 */
export function annotateBranchNamesIn(
    doc: Document,
    { projectRoot }: { projectRoot: string },
): { detectedBranches: string[]; applied: boolean } {
    const names = branchListCache.get(projectRoot)
    if (!names) {
        // Cache miss — trigger a background fetch, annotate nothing this pass.
        fetchBranchList(projectRoot)
        return { detectedBranches: [], applied: false }
    }
    if (names.length === 0) return { detectedBranches: [], applied: false }

    const detectedBranches: string[] = []
    const nameSet = new Set(names)

    // ── Step 1: path chips that are really a branch name ──
    // The file-path annotator has already run, so these elements exist. The
    // attribute is the hand-off to verifyFilePaths: a missing path becomes the
    // branch chip, an existing one stays a path chip (the attribute is inert).
    for (const el of doc.querySelectorAll('.chat-file-path')) {
        if (el.tagName === 'A') continue
        if (isAnnotationSkipped(el)) continue
        if (el.getAttribute('data-branch-name')) continue
        const text = (el.textContent || '').trim()
        if (!nameSet.has(text)) continue
        el.setAttribute('data-branch-name', text)
    }

    // ── Step 2: text nodes (including inside <code>) ──
    const textNodes: Text[] = []
    const walker = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT, {
        acceptNode(node: Text) {
            const parent = node.parentElement
            if (!parent) return NodeFilter.FILTER_REJECT
            if (isAnnotationSkipped(parent)) return NodeFilter.FILTER_REJECT
            if (parent.tagName === 'A' || parent.closest('a')) return NodeFilter.FILTER_REJECT
            // External links are <span class="md-external-link"> (see
            // externalLinkNode.ts) — a branch name inside a URL is not a branch.
            if (parent.closest('.' + EXTERNAL_LINK_CLASS)) return NodeFilter.FILTER_REJECT
            // Already annotated by this annotator or an earlier one.
            if (parent.classList.contains('chat-branch-name')) return NodeFilter.FILTER_REJECT
            if (parent.closest('.chat-branch-open-btn')) return NodeFilter.FILTER_REJECT
            if (parent.classList.contains('chat-file-path')) return NodeFilter.FILTER_REJECT
            if (parent.classList.contains('chat-worktree-path')) return NodeFilter.FILTER_REJECT
            if (parent.classList.contains('chat-commit-hash') || parent.classList.contains('chat-commit-hash-pending')) return NodeFilter.FILTER_REJECT
            return NodeFilter.FILTER_ACCEPT
        },
    })
    while (walker.nextNode()) textNodes.push(walker.currentNode as Text)

    // Reverse order: DOM insertions do not invalidate the remaining positions.
    for (let i = textNodes.length - 1; i >= 0; i--) {
        const textNode = textNodes[i]
        const text = textNode.textContent || ''
        const matches = findBranchMatches(text, names)
        if (matches.length === 0) continue

        const parent = textNode.parentNode!
        const frag = doc.createDocumentFragment()
        let lastIndex = 0
        for (const m of matches) {
            if (m.index > lastIndex) {
                frag.appendChild(doc.createTextNode(text.slice(lastIndex, m.index)))
            }
            detectedBranches.push(m.name)
            const span = doc.createElement('span')
            span.className = 'chat-branch-name'
            span.setAttribute('data-branch-name', m.name)
            span.setAttribute('title', gt('git.branchView.chipTitle', { branch: m.name }))
            span.textContent = text.slice(m.index, m.index + m.length)
            frag.appendChild(span)
            // Action button after the chip — same affordance the path / commit /
            // worktree chips carry, and the tap target on touch screens.
            const btnContainer = doc.createElement('span')
            btnContainer.innerHTML = branchOpenButtonHtml(m.name)
            while (btnContainer.firstChild) frag.appendChild(btnContainer.firstChild)
            lastIndex = m.index + m.length
        }
        if (lastIndex < text.length) {
            frag.appendChild(doc.createTextNode(text.slice(lastIndex)))
        }
        parent.replaceChild(frag, textNode)
    }

    return { detectedBranches, applied: true }
}

/**
 * Annotate branch names in an HTML string — thin wrapper over the `In` form for
 * callers that hold HTML rather than a parsed Document.
 */
export function annotateBranchNames(
    html: string,
    options: { projectRoot: string },
): { html: string; detectedBranches: string[] } {
    if (!html) return { html: '', detectedBranches: [] }

    const doc = new DOMParser().parseFromString(html, 'text/html')
    const { detectedBranches, applied } = annotateBranchNamesIn(doc, options)
    if (!applied) return { html, detectedBranches }
    return { html: doc.body.innerHTML, detectedBranches }
}

/**
 * Composable for branch-name annotation in rendered HTML (v-html content).
 */
export function useBranchAnnotation() {
    return {
        annotateBranchNames,
        warmBranchCache,
        clearBranchCache,
    }
}
