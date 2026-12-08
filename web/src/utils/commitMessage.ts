import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer.ts'
import { escapeHtml } from '@/utils/html.ts'

/**
 * Render a commit message body as HTML.
 *
 * A commit body is written in Markdown by convention (`git commit -m` bodies
 * with `-  item` lists, `**why**`, fenced snippets, links), so showing it as
 * literal text made the one place the user opens to read the reasoning the one
 * place where the author's formatting was thrown away.
 *
 * Three deliberate choices, shared by every surface that shows a body (the
 * commit-detail card AND the history panel) so they cannot drift apart:
 *
 * 1. `skipEnhancements` — the annotation passes (file paths, commit hashes,
 *    worktrees, media rewriting) expect a host that then verifies them and are
 *    pointless here. Worse, annotating hashes inside a commit body would let a
 *    click open ANOTHER commit card on top of the current one.
 * 2. `wrapTables: false` — the surrounding cards already scroll; a second
 *    nested scroll container for a table would fight them.
 * 3. Sanitising stays ON (the default): a commit message is untrusted input —
 *    it can come from any contributor or any repo the user opens.
 *
 * Never throws: a renderer failure degrades to escaped plain text, because
 * "the message shows up ugly" beats "the card is empty".
 */
export function renderCommitMessageHtml(markdown: string): string {
    const source = markdown ?? ''
    if (!source.trim()) return ''

    const cached = cache.get(source)
    if (cached !== undefined) return cached

    let html: string
    try {
        html = renderMarkdownHtml(source, { skipEnhancements: true, wrapTables: false })
    } catch {
        html = `<p>${escapeHtml(source)}</p>`
    }

    remember(source, html)
    return html
}

// Rendering the same body on every reactive tick is wasted work: the history
// panel re-renders on selection changes and the card re-renders on status
// changes, both with an unchanged body. Bounded so a long-lived session cannot
// accumulate every commit message it ever displayed.
const MAX_ENTRIES = 50
const cache = new Map<string, string>()

function remember(key: string, html: string): void {
    if (cache.size >= MAX_ENTRIES && !cache.has(key)) {
        const oldest = cache.keys().next().value
        if (oldest !== undefined) cache.delete(oldest)
    }
    cache.set(key, html)
}

/** Drop the cache (project switch — the same SHA text can mean another repo). */
export function clearCommitMessageCache(): void {
    cache.clear()
}
