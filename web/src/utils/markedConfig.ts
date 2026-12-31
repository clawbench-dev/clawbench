import { marked, highlightCode } from '@/utils/globals.ts'
import type { Token, Tokens } from 'marked'
import { slugify } from '@/utils/toc.ts'
import { escapeHtml } from '@/utils/html.ts'
import { EXTERNAL_LINK_CLASS, cleanExternalHref, shouldRenderAsText } from '@/utils/externalLinkNode.ts'

/**
 * Heading ID deduplication counter.
 * Reset before each render pass to ensure duplicate headings within a single
 * document get unique IDs (e.g., two "## Introduction" → id="introduction" and id="introduction-2").
 * Cross-document persistence is fine because we reset before every renderMarkdown() call.
 */
export let headingIdCounts: Record<string, number> = {}

/** Reset heading ID counter — call before each marked.parse() */
export function resetHeadingIds(): void {
    headingIdCounts = {}
}

/** Position meta attached by the local source-line annotator. Line numbers are 0-based. */
interface TokenPositionMeta {
    position?: {
        /** Start position of every line spanned by the token (unused; kept for shape parity). */
        lines?: unknown[]
        /** Position at the beginning of the token. */
        start?: { offset?: number; line?: number; column?: number }
        /** Position at the end of the token (0-based line of the last row). */
        end?: { offset?: number; line?: number; column?: number }
    }
}

/**
 * Read the 1-based source line from a token annotated by our structural
 * annotator (the renderMarkdown lexer → annotateSourceLines pipeline). Returns
 * '' when the token has no position (callers using the plain marked.parse
 * path) so output stays byte-identical to the default renderer in that case.
 */
function sourceLineAttr(token: unknown): string {
    const line = (token as TokenPositionMeta | null)?.position?.start?.line
    return typeof line === 'number' && line >= 0 ? ` data-source-line="${line + 1}"` : ''
}

/**
 * Emit both the start and the inclusive end source line of a block token
 * (1-based). End is derived from the annotator's end position, which spans the
 * block's raw source including any closing fence — so a code fence / table's
 * last row is covered exactly. Falls back to start-only when no end is known.
 */
function sourceRangeAttr(token: unknown): string {
    const base = sourceLineAttr(token)
    if (!base) return ''
    const end = (token as TokenPositionMeta | null)?.position?.end?.line
    return typeof end === 'number' && end >= 0 ? `${base} data-source-end="${end + 1}"` : base
}

/**
 * Count newlines in a string (position advancement primitive). A token's raw
 * always contains exactly the newlines its source span covered, even when
 * inline content was normalized (e.g. table cells dropping `\|` escape
 * backslashes, list items expanding tabs to spaces) — so line numbers stay
 * exact regardless of character-level rewrites.
 */
function countNewlines(s: string): number {
    let n = 0
    for (let i = 0; i < s.length; i++) if (s[i] === '\n') n++
    return n
}

/** Inner value of a marked token (after the v18 single-object convention). */
type TokVal = Record<string, unknown>

/**
 * Structural source-line annotator (replaces marked-token-position).
 *
 * marked-token-position locates each token by verbatim-searching its raw text
 * in the source, and throws "Cannot find … in …" whenever marked normalizes a
 * token's raw (escaped `\|` → `|` inside table cells, tab → spaces inside list
 * items). That exception escapes marked.parse() and blanks the whole render.
 *
 * The only consumers of these positions are the block renderers emitting
 * data-source-line (scroll-to-source, TOC/quote linking) — a 1-based line
 * number computed from the row count. So instead of matching content, we walk
 * the block token tree and advance a running line counter by the newlines in
 * each token's raw. Rendered/text normalization never changes newline counts,
 * so every block's start line is exact, the annotator cannot throw, and crash
 * cases (tables with `\|`, tab-indented nested lists) now render with correct
 * line attributes.
 *
 * Only block tokens are annotated; inline tokens (which carry no renderer
 * position consumers and are the ones whose raw gets rewritten) are skipped —
 * this is what makes the walk total: block raw text is never normalized by
 * marked, so it is always present in the token tree as written.
 *
 * Nested structure walk order mirrors how rendered markup nests:
 *   list_item   tokens start at the item's own line
 *   blockquote  children start at the quote's own line
 * Multi-line items advance the counter so later items land on their own rows.
 */
function annotateSourceLines(tokens: Token[], startLine: number): void {
    let line = startLine
    for (const token of tokens) {
        ;(token as Token & TokenPositionMeta).position = {
            lines: [], // consumers only read start.line
            start: { offset: 0, line, column: 0 },
            end: { offset: 0, line: line + countNewlines(token.raw), column: 0 },
        }
        if (token.type === 'list') {
            let itemLine = line
            for (const item of (token as Tokens.List).items) {
                if (item.tokens) annotateSourceLines(item.tokens, itemLine)
                itemLine += countNewlines(item.raw)
            }
        } else if (token.type === 'blockquote') {
            annotateSourceLines((token as Tokens.Blockquote).tokens, line)
        }
        line += countNewlines(token.raw)
    }
}

/**
 * marked's stock <a> renderer, reproduced here so the `link` override can hand
 * local links back to it.
 *
 * Calling `this.parser.parseInline` + building the tag by hand would drift from
 * marked's own escaping (it runs href through `encodeURI` and percent-decodes),
 * so the behaviour for file links would quietly change. This mirrors marked
 * v18's implementation; the fallback keeps the text if the href cannot be
 * encoded, exactly as marked does.
 */
function defaultLinkRender(
    this: { parser: { parseInline(tokens: Token[]): string } },
    token?: Tokens.Link,
): string {
    const body = this.parser.parseInline((token?.tokens as Token[]) || [])
    const raw = String(token?.href ?? '')
    let href: string
    try {
        href = encodeURI(raw).replace(/%25/g, '%')
    } catch {
        return body
    }
    const titleAttr = token?.title ? ` title="${escapeHtml(String(token.title))}"` : ''
    return `<a href="${href}"${titleAttr}>${body}</a>`
}

/**
 * Configure marked's custom renderer.
 *
 * A processAllTokens hook annotates every block token with its source position
 * (via our local structural annotator — see annotateSourceLines), and the
 * block-level renderers below emit data-source-line="N" from that position.
 * Callers that bypass this hook (no position on tokens) get byte-identical
 * default output — verified against lib/marked.esm.js — so there is no visual
 * regression.
 *
 * Call once at app startup (from main.ts). Idempotent: repeat calls (tests,
 * HMR) must not double-wrap the hooks/renderers.
 */
let markedRendererConfigured = false
export function configureMarkedRenderer(): void {
    if (markedRendererConfigured) return
    markedRendererConfigured = true

    marked.use({
        // GFM strikethrough must use two tildes (~~text~~). marked's built-in
        // `del` tokenizer, however, accepts a single tilde too (its left
        // delimiter is /^(~~?)/), so ordinary prose like "版本 ~1.2~ 发布" or
        // "foo~bar~baz" is silently struck through. Return undefined for a lone
        // leading tilde to keep it literal; anything else delegates to marked's
        // default tokenizer (returning false lets marked fall through to it).
        tokenizer: {
            del(src: string) {
                if (src[0] === '~' && src[1] !== '~') return
                return false
            },
        },
        // Add a source position to every block token during marked.parse so
        // the block renderers can emit data-source-line (1-based source line).
        // Token positions survive protectMarkdown because it keeps the row
        // count identical to the source (code is restored multi-line; display
        // math placeholders are padded with newlines to span the same rows).
        // Unlike marked-token-position this never throws on normalized
        // content, so tables containing `\|` / nested tab lists render fine.
        hooks: {
            processAllTokens(tokens: Token[]): Token[] {
                annotateSourceLines(tokens, 0)
                return tokens
            },
        },
        renderer: {
            heading(...args: unknown[]): string {
                // v18: heading({ text, depth })  |  v4: heading(text, depth)
                const token = args[0]
                const isObj = token != null && typeof token === 'object'
                const text = isObj ? String((token as TokVal).text || '') : String(token || '')
                const depth = isObj ? (token as TokVal).depth : args[1]
                const baseId = slugify(text)
                // Deduplicate: first occurrence keeps base ID, subsequent get -2, -3, etc.
                const count = (headingIdCounts[baseId] || 0) + 1
                headingIdCounts[baseId] = count
                const id = count > 1 ? `${baseId}-${count}` : baseId
                // Render inline content from the token's parsed tokens (not a
                // re-parse of the raw text) so reference-style links and other
                // constructs resolve exactly like the default renderer.
                const tokens = isObj && Array.isArray((token as TokVal).tokens) ? (token as TokVal).tokens as Token[] : []
                const body = tokens.length ? this.parser.parseInline(tokens) : text
                return `<h${depth} id="${id}"${sourceLineAttr(token)}>${body}</h${depth}>`
            },
            code(...args: unknown[]): string {
                // v18: code({ text, lang })  |  v4: code(text, lang)
                const token = args[0]
                const isObj = token != null && typeof token === 'object'
                const code = isObj ? (String((token as TokVal).text || '')) : String(token || '')
                const lang = isObj ? (String((token as TokVal).lang || '')) : (String(args[1] || ''))
                const attr = sourceRangeAttr(token)
                if (lang === 'mermaid') {
                    return '<pre class="mermaid"' + attr + '>' + escapeHtml(code) + '</pre>'
                }
                if (lang === 'html-preview') {
                    // A lightweight HTML snippet the model wrote for the user to
                    // browse: kept as raw source here and swapped for a sandboxed
                    // iframe after DOMPurify (which would strip <iframe>) — see
                    // annotateHtmlPreviewBlocksIn.
                    return '<pre class="html-preview-block"' + attr + '><code class="language-html-preview">' + escapeHtml(code) + '</code></pre>'
                }
                const highlighted = highlightCode(code, lang || '')
                const langClass = lang ? ' class="language-' + lang + '"' : ''
                return '<pre' + attr + '><code' + langClass + '>' + highlighted + '</code></pre>'
            },
            paragraph(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                const body = this.parser.parseInline((token?.tokens as Token[]) || [])
                return `<p${sourceLineAttr(token)}>${body}</p>\n`
            },
            blockquote(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                const body = this.parser.parse((token?.tokens as Token[]) || [])
                return `<blockquote${sourceLineAttr(token)}>\n${body}</blockquote>\n`
            },
            hr(...args: unknown[]): string {
                return `<hr${sourceLineAttr(args[0])}>\n`
            },
            list(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                const ordered = !!token?.ordered
                const start = typeof token?.start === 'number' ? (token.start as number) : 1
                let body = ''
                for (const item of (token?.items as Tokens.ListItem[]) || []) {
                    body += this.listitem(item)
                }
                const type = ordered ? 'ol' : 'ul'
                const startAttr = ordered && start !== 1 ? ` start="${start}"` : ''
                return `<${type}${startAttr}${sourceLineAttr(token)}>\n${body}</${type}>\n`
            },
            listitem(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                const body = this.parser.parse((token?.tokens as Token[]) || [])
                return `<li>${body}</li>\n`
            },
            table(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                // Each row carries its OWN source line. The table element is the
                // nearest [data-source-line] ancestor of any cell, so without
                // this every selection inside a table resolved to the table's
                // first line — quoting any row reported the header row's number.
                // GFM fixes the row layout: header row on the table's start
                // line, then the delimiter row, then one line per data row.
                const start0 = (token as TokenPositionMeta | null)?.position?.start?.line
                const base = typeof start0 === 'number' && start0 >= 0 ? start0 : null
                // tablerow is typed for { text } only, so the line is stamped on
                // its returned opening tag. `replace` with a string pattern hits
                // the leading <tr> (tablerow always emits it first).
                const annotateRow = (tr: string, offset: number): string =>
                    base === null ? tr : tr.replace('<tr>', `<tr data-source-line="${base + offset}">`)

                let header = ''
                for (const cell of (token?.header as Tokens.TableCell[]) || []) {
                    header += this.tablecell(cell)
                }
                header = annotateRow(this.tablerow({ text: header }), 1)
                let body = ''
                let rowIdx = 0
                for (const row of (token?.rows as Tokens.TableCell[][]) || []) {
                    let cells = ''
                    for (const cell of row) {
                        cells += this.tablecell(cell)
                    }
                    // +3 = 1-based table start, then the delimiter row.
                    body += annotateRow(this.tablerow({ text: cells }), 3 + rowIdx)
                    rowIdx++
                }
                // Match marked v18 default byte-for-byte: thead cells are wrapped
                // in a <tr>, tbody has no leading newline.
                const tbody = body ? `<tbody>${body}</tbody>` : ''
                return `<table${sourceRangeAttr(token)}>\n<thead>\n${header}</thead>\n${tbody}</table>\n`
            },
            tablerow(...args: unknown[]): string {
                const text = (args[0] as { text?: string } | undefined)?.text ?? ''
                return `<tr>\n${text}</tr>\n`
            },
            tablecell(...args: unknown[]): string {
                const token = args[0] as TokVal | undefined
                const content = this.parser.parseInline((token?.tokens as Token[]) || [])
                const tag = token?.header ? 'th' : 'td'
                const alignAttr = typeof token?.align === 'string' ? ` align="${token.align}"` : ''
                return `<${tag}${alignAttr}>${content}</${tag}>\n`
            },
            /**
             * Render EXTERNAL links as selectable text instead of an <a>.
             *
             * Why: on Android a long-press on an <a> makes WebView start its own
             * link gesture, and the system context menu never appears — so the
             * URL cannot be copied with the ordinary long-press flow. As plain
             * text the characters are selectable like any other text.
             *
             * A tap therefore has to be handled by us, and it must not navigate
             * immediately: a stray tap while scrolling a chat message would yank
             * the user out to a browser. The click layer shows a confirmation
             * with the URL first (see utils/externalLinkClick.ts).
             *
             * ONLY external schemes are converted. Everything else keeps the
             * original <a>:
             *   - `#fragment` — in-page anchors, scrolled by the heading handler
             *   - relative paths — file links, resolved by the annotation layer
             *   - `file:` / other schemes — also resolved locally
             * Converting those would break file navigation, which relies on the
             * anchor's href and on `data-file-path` added later. Media URLs are
             * excluded too (see shouldRenderAsText) because the player
             * converters match on `<a href>`.
             */
            link(...args: unknown[]): string {
                const token = args[0] as Tokens.Link | undefined
                const href = String(token?.href ?? '')
                const body = this.parser.parseInline((token?.tokens as Token[]) || [])

                if (!shouldRenderAsText(href)) {
                    // Delegate to marked's own renderer for everything local.
                    return defaultLinkRender.call(this, token)
                }

                // Emitted as a string (marked renderers return HTML); the
                // attribute set is identical to createExternalLinkNode's, and
                // the href is normalised the same way (see cleanExternalHref).
                const titleAttr = token?.title ? ` title="${escapeHtml(String(token.title))}"` : ''
                const clean = cleanExternalHref(href) ?? href
                return `<span class="${EXTERNAL_LINK_CLASS}" data-href="${escapeHtml(clean)}"${titleAttr}`
                    + ` role="link" tabindex="0">${body}</span>`
            },
        },
    })
}
