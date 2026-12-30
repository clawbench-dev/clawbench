import { marked, katex, DOMPurify } from '@/utils/globals.ts'
import { escapeHtml } from '@/utils/html.ts'
import { injectTableRowAttrsIn } from '@/utils/tableRowExpand.ts'
import { annotateCodeBlockHeadersIn, annotateTableBlockHeadersIn } from '@/composables/useCodeBlockHeader.ts'
import { rewriteImageUrls, markInlineSvgs, convertAudioLinks, convertVideoLinks, getThumbWidth } from '@/utils/chatRenderUtils.ts'
import { downgradeNonImageEmbedsIn } from '@/utils/nonImageEmbed.ts'
import { parkUnresolvedImagesIn } from '@/utils/mediaSrc.ts'
import { annotateMediaBlocksIn } from '@/utils/mediaBlockFactory.ts'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout.ts'
import { annotateFilePathsIn } from '@/composables/useFilePathAnnotation.ts'
import { annotateCommitHashesIn } from '@/composables/useCommitHashAnnotation.ts'
import { annotateBranchNamesIn } from '@/composables/useBranchAnnotation.ts'
import { annotateWorktreePathsIn } from '@/composables/useWorktreeAnnotation.ts'
import { annotateLocalhostUrlsIn } from '@/composables/useLocalhostAnnotation.ts'
import { annotateBareUrlsIn } from '@/composables/useUrlAnnotation.ts'
import { annotateExternalLinkTargetsIn } from '@/composables/useExternalLinkAnnotation.ts'
import { annotateHtmlPreviewBlocksIn } from '@/utils/htmlPreviewBlock.ts'
import { store } from '@/stores/app.ts'
import { resetHeadingIds } from '@/utils/markedConfig.ts'
import { recordSlowOp } from '@/utils/jankMonitor.ts'

/**
 * Markdown渲染选项
 */
export interface MarkdownRenderOptions {
    /** 是否净化HTML（防XSS），默认true */
    sanitize?: boolean
    /** 是否包装表格（添加滚动容器），默认true */
    wrapTables?: boolean
    /** 跳过增强步骤（路径注解、媒体转换等），流式模式用。不影响KaTeX渲染 */
    skipEnhancements?: boolean
    /** 跳过KaTeX渲染，流式模式用（公式可能不完整）。默认false */
    skipKatex?: boolean
    /**
     * 单个换行渲染成 <br>（marked 的 breaks 选项）。默认 false（CommonMark 里
     * 单换行只是软换行）。确认卡正文这类 `字段：值\n字段：值` 的短行文本要逐行显示。
     */
    breaks?: boolean
    /** Label for web citation markers whose source URLs were not sent with the chat text. */
    webCitationLabel?: string
    /** 图片路径修复函数，MarkdownPreview 用 */
    fixImagePaths?: (html: string) => string
    /**
     * 本地图片先不发请求（流式模式专用）。
     *
     * 流式回合里本地路径还没被改写成 `/api/fs/raw/…`，此刻请求必然 404，而整块
     * 文本每个分片都会重渲染一次——于是一个不存在的文件会被反复请求、裂图先画出来
     * 再被占位卡替换。置为 true 时把目的地挪到 `data-local-src`（不再放进 `src`），
     * 由 `localMediaFallback.ts` 立刻渲染安静版占位卡；回合结束后走全量管线，
     * 真正的图片照常加载。判定与改写共用 `isLocalMediaSrc`（`utils/mediaSrc.ts`）。
     */
    unresolvedLocalImages?: boolean
}

const WEB_CITATION = /\uE200cite(?:\uE202turn\d+[a-z]+\d+)+\uE201/g

function renderWebCitations(doc: Document, label: string): void {
    const walker = doc.createTreeWalker(doc.body, NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
        if (!node.nodeValue?.includes('\uE200cite') || node.parentElement?.closest('code, pre, a, .katex')) continue
        // The turn IDs are opaque. Keep the citation visible without guessing a URL.
        node.nodeValue = node.nodeValue.replace(WEB_CITATION, () => `[${label}]`)
    }
}

/** renderMarkdown 返回的检测结果，供调用方做异步 verify */
export interface RenderResult {
    /** 渲染后的 HTML */
    html: string
    /** 检测到的文件路径列表（需 nextTick verifyFilePaths） */
    detectedPaths: string[]
    /** 检测到的 commit SHA 列表（需 nextTick verifyCommitHashes） */
    detectedSHAs: string[]
}

// ---------------------------------------------------------------------------
// Math block extraction: protect LaTeX from marked's emphasis parsing
// ---------------------------------------------------------------------------

/**
 * Math block extraction: protect LaTeX formulas from marked's emphasis parsing.
 *
 * marked.parse treats _ and * as emphasis delimiters. LaTeX subscripts (e.g. _{i})
 * get misinterpreted, especially when multiple _ appear in one formula block
 * (e.g. a^{0}_{i} + b^{0}_{j} → a^{0}<em>{i} + b^{0}</em>{j}).
 *
 * Solution: extract all math blocks before marked.parse, replace with NUL-delimited
 * placeholders that encode display/inline mode, then restore+render in renderKatexInString.
 *
 * Placeholder format:
 *   Display: \x00MATHD<n>\x00
 *   Inline:  \x00MATHI<n>\x00
 * (NUL bytes cannot appear in valid HTML/text content)
 *
 * Code span protection: markdown code spans (backtick-wrapped) and fenced code blocks
 * are extracted FIRST, before math, so that math-like content inside code
 * (e.g. `$a_{i}$` inside a backtick span) is never incorrectly extracted.
 */

// The protection pipeline lives in the shared module; import it here for the
// render pipeline and re-export for existing importers of `MathEntry` /
// `extractCodeAndMath` / `MATH_PH_RE` from this file (kept unchanged).
import { protectMarkdown, MATH_PH_RE, PAREN_MATH_RE, type MathEntry } from '@/utils/markdownProtect.ts'
export type { MathEntry } from '@/utils/markdownProtect.ts'
export { protectMarkdown as extractCodeAndMath, MATH_PH_RE }

// ---------------------------------------------------------------------------
// INLINE_MATH_RE — kept for backward compatibility (standalone renderKatexInString)
// ---------------------------------------------------------------------------

/**
 * Inline math $...$ 匹配正则。
 *
 * 不使用 lookbehind（Safari/iPadOS < 16.4 不支持，导致 bundle 解析失败白屏），
 * 用捕获组 `(^|[^$\d\\])` 保留前置字符并在回调中回填，语义与 `(?<![\$\d\\])` 等价。
 *
 * 前置排除：
 * - $: 避免匹配 $$$（连续美元符号）
 * - \d: 避免匹配价格如 "花费$5"（数字后的 $ 是货币符号）
 * - \\: 避免匹配转义 \$（转义美元应保持字面意思）
 *
 * 后置排除：`(?!\d)` 避免匹配如 "$5"（$ 后紧跟数字是价格）
 */
export const INLINE_MATH_RE = /(^|[^$\d\\])\$(?!\$)([^$\n]+?)\$(?!\d)/g

// ---------------------------------------------------------------------------
// renderKatexInString
// ---------------------------------------------------------------------------

/**
 * 在HTML字符串中渲染KaTeX数学公式（字符串级别，不操作DOM）
 *
 * 【重要】必须使用 katex.renderToString() 在字符串阶段渲染，
 * 不能使用 renderMathInElement() 在DOM阶段渲染。原因：
 * KaTeX 的 renderMathInElement() 会拆分DOM文本节点（把一个文本节点
 * 拆成多个子节点来插入 <span class="katex">），这与 Vue 的 v-html
 * 更新机制冲突——v-html 每次 innerHTML 整体替换，而 KaTeX 在
 * nextTick 中的 DOM 突变可能与 Vue 的 patch 周期交叉执行，导致
 * 虚拟DOM与实际DOM失去同步，引发响应式更新异常（如按钮不显示）。
 *
 * 相比之下，Mermaid 可以用 DOM 级渲染，因为它是整个节点替换
 * （<pre> → <div>+SVG），Vue 下次 innerHTML 覆盖后 Mermaid
 * 重新渲染即可，是幂等的，不会产生冲突。
 *
 * 渲染模式：
 * - 占位符模式（mathEntries 非空）：由 extractCodeAndMath 预提取，
 *   直接从 mathEntries 数组还原并渲染，不重新匹配定界符。
 * - 回退模式（mathEntries 为空/undefined）：兼容旧调用方，
 *   从 HTML 中匹配 $...$ / $$...$$ / \[...\] / \(...\) 定界符并渲染。
 *
 * 保护措施：
 * - <code>...</code> 内容不受 KaTeX 匹配影响（先提取占位，渲染后还原）
 * - \$ 转义序列保持字面意思，不被当成公式定界符
 */
export function renderKatexInString(html: string, mathEntries?: MathEntry[]): string {
    if (!html) return html

    // 0a. Nothing to do: no pre-extracted math and no math delimiter in sight.
    //
    // The legacy path (used when the caller did not pre-extract) also recognises
    // the bracket forms `\[…\]` and `\(…\)`, so the guard cannot key on `$`
    // alone — a document whose only formula is `\[x^2\]` would be skipped. Every
    // delimiter starts with either `$` or a backslash, which is what we test.
    //
    // The early return is exact, not an approximation: both later steps are pure
    // re-encoding — `<code>` blocks are swapped out and restored byte-for-byte,
    // and `\$` becomes an internal placeholder that is turned back into `$`.
    //
    // This is why the guard earns its keep: documents with no formulas at all
    // (most design notes, audit reports) still paid for both whole-string
    // regexes, and the code-restore loop below re-scanned the entire HTML once
    // per code span. On a 190 KB markdown file that worked out to 2.4 s of
    // main-thread time producing an identical string.
    const preExtracted = !!mathEntries && mathEntries.length > 0
    if (!preExtracted && !html.includes('$') && !html.includes('\\')) return html

    // 0b. Protect <code> blocks from KaTeX matching (inline code and code blocks)
    const CODE_PH_L = '\u200B\u200C'
    const CODE_PH_R = '\u200C\u200B'
    const codeBlocks: string[] = []
    let codeIdx = 0
    html = html.replace(/<code[\s>][^]*?<\/code>/gi, (match) => {
        const placeholder = `${CODE_PH_L}CODE${codeIdx}${CODE_PH_R}`
        codeBlocks.push(match)
        codeIdx++
        return placeholder
    })

    // 0c. Handle escaped \$ — replace with placeholder to prevent KaTeX matching
    const ESC_DOLLAR_PH = '\u200D\u200D'
    html = html.replace(/\\\$/g, ESC_DOLLAR_PH)

    if (mathEntries && mathEntries.length > 0) {
        // --- Placeholder path: math blocks were pre-extracted before marked.parse ---
        // mode ('D' or 'I') is intentionally captured but not used here —
        // displayMode info comes from mathEntries[idx].displayMode.
        html = html.replace(MATH_PH_RE, (_, _mode, idxStr) => {
            const idx = parseInt(idxStr, 10)
            const entry = mathEntries[idx]
            if (!entry) return _
            try {
                return katex.renderToString(entry.math, { displayMode: entry.displayMode, throwOnError: false })
            } catch {
                return escapeHtml(entry.math)
            }
        })
    } else {
        // --- Legacy path: no pre-extraction, match delimiters in HTML ---

        // Display math: $$...$$  和  \[...\]
        html = html.replace(/\$\$([\s\S]+?)\$\$/g, (_, math) => {
            try {
                return katex.renderToString(math.trim(), { displayMode: true, throwOnError: false })
            } catch {
                return escapeHtml(_)
            }
        })
        html = html.replace(/\\\[([\s\S]+?)\\\]/g, (_, math) => {
            try {
                return katex.renderToString(math.trim(), { displayMode: true, throwOnError: false })
            } catch {
                return escapeHtml(_)
            }
        })

        // Inline math: $...$  和  \(...\)
        html = html.replace(INLINE_MATH_RE, (whole, pre, math) => {
            try {
                return pre + katex.renderToString(math.trim(), { displayMode: false, throwOnError: false })
            } catch {
                return pre + escapeHtml(whole.slice(pre.length))
            }
        })
        html = html.replace(PAREN_MATH_RE, (_, math) => {
            try {
                return katex.renderToString(math.trim(), { displayMode: false, throwOnError: false })
            } catch {
                return escapeHtml(_)
            }
        })
    }

    // Restore escaped \$ — replace placeholder back to literal $
    html = html.replace(/\u200D\u200D/g, '$')

    // Restore <code> blocks.
    //
    // This used to loop over EVERY code block and run a whole-string replace per
    // block, i.e. one full scan of the HTML per span. A document with a few
    // thousand inline code spans therefore cost a few thousand passes over
    // megabytes of markup. The placeholders are unique markers, so a single
    // scan that swaps them in place is equivalent: it emits the original text
    // verbatim (dollar signs and `$&`-style sequences included, which is what
    // the old function-form replacement was for) without touching anything
    // else.
    //
    // The pattern spells out the two delimiters instead of using the
    // CODE_PH_L/CODE_PH_R constants: the left mark is ZWSP+ZWNJ and the right
    // is ZWNJ+ZWSP, so a character class pairs them the WRONG way round. A
    // class still matches here (both orders are one ZWNJ plus one ZWSP), but
    // the edges it accepts are wider than the ones the encoder produces — it
    // consumed the outer halves of the adjacent placeholders too, which left a
    // stray zero-width pair around every restored code block. Invisible on
    // screen, but it made the output differ from the input and would poison any
    // exact-string comparison downstream.
    if (codeBlocks.length > 0) {
        html = html.replace(/\u200B\u200CCODE(\d+)\u200C\u200B/g, (whole, idxStr) => {
            const block = codeBlocks[parseInt(idxStr, 10)]
            return block === undefined ? whole : block
        })
    }

    return html
}

/**
 * Strip NUL-delimited math placeholders from HTML, replacing them with
 * escaped raw math text. Used when skipKatex=true (streaming mode)
 * to avoid leaking NUL bytes or garbage text into the rendered output.
 */
function stripMathPlaceholders(html: string, mathEntries: MathEntry[]): string {
    return html.replace(MATH_PH_RE, (_, _mode, idxStr) => {
        const idx = parseInt(idxStr, 10)
        const entry = mathEntries[idx]
        if (!entry) return ''
        const delimiter = entry.displayMode ? '$$' : '$'
        return escapeHtml(delimiter + entry.math + delimiter)
    })
}

// ---------------------------------------------------------------------------
// DOMPurify config
// ---------------------------------------------------------------------------

const DOMPURIFY_ADD_TAGS = ['math', 'button']
// `columnalign` / `columnspacing` come from KaTeX's MathML matrix and cases
// output; without them the columns lose alignment.
const DOMPURIFY_ADD_ATTR = ['data-action', 'aria-label', 'title', 'data-file-path', 'data-fallback-path', 'data-line-start', 'data-line-end', 'data-line-ranges', 'data-commit-sha', 'data-worktree-path', 'data-branch-name', 'data-url', 'data-port', 'data-protocol', 'data-path', 'data-table-idx', 'data-row-idx', 'data-href', 'columnalign', 'columnspacing']
// Attributes whose values are never URLs. The URI policy would otherwise strip
// them: SVG `d` is path geometry, the two MathML ones are table layout.
const DOMPURIFY_ADD_URI_SAFE_ATTR = ['d', 'columnalign', 'columnspacing']
const DOMPURIFY_ALLOWED_URI_REGEXP = /^(?:(?:(?:f|ht)tps?|mailto|tel|callto|sms|cid|xmpp|file):|[^a-z]|[a-z+.-]+(?:[/?#][\s\S]*)?$)/i

// ---------------------------------------------------------------------------
// renderMarkdown
// ---------------------------------------------------------------------------

/**
 * 渲染Markdown内容为HTML（统一管线，所有调用方共用）
 *
 * 管线：extractCodeAndMath → marked.parse → [renderKatexInString | stripMathPlaceholders]
 *       → DOMPurify → fixImagePaths → table-wrap → injectTableRowAttrs
 *       → annotateCodeBlockHeaders → annotateTableBlockHeaders
 *       → annotateExternalLinkTargets
 *       → [rewriteImageUrls → convertAudioLinks → convertVideoLinks → annotateWorktreePaths
 *          → annotateFilePaths → annotateCommitHashes → annotateLocalhostUrls
 *          → markInlineSvgs → annotateMediaBlocks]
 *
 * 方括号内的步骤在 skipEnhancements=true 时跳过（流式模式用）。
 *
 * @param content Markdown内容
 * @param options 渲染选项
 * @returns 渲染结果（html + detectedPaths/detectedSHAs 供调用方 verify）
 */
export function renderMarkdown(
    content: string,
    options: MarkdownRenderOptions = {}
): RenderResult {
    const {
        sanitize = true,
        wrapTables = true,
        skipEnhancements = false,
        skipKatex,
        breaks = false,
        webCitationLabel,
        fixImagePaths,
        unresolvedLocalImages = false,
    } = options

    let detectedPaths: string[] = []
    let detectedSHAs: string[] = []

    // Every markdown surface funnels through here (chat blocks, thinking,
    // file preview, meeting minutes), so this is the one place that can say how
    // much of a stall was markdown parsing vs. everything else.
    const startedAt = performance.now()

    const source = content || ''
    // Leading blank lines are insignificant to markdown rendering (marked
    // skips them) but DO shift source line numbers. Keep them in the text fed
    // to marked so token positions (data-source-line) stay aligned with the
    // original file — the rendered↔raw sync uses file lines as its coordinate.
    const leadingBlank = source.match(/^(?:\r?\n)+/)?.[0] ?? ''
    const trimmed = source.slice(leadingBlank.length).trim()

    // 0. Extract code spans/blocks and math blocks BEFORE marked.parse
    //    to protect _ and * from emphasis parsing (issue #384)
    const { protected: protectedMarkdown, mathEntries } = protectMarkdown(leadingBlank + trimmed)

    // 1. Parse markdown (reset heading ID counter for deduplication)
    resetHeadingIds()
    let html = (breaks ? marked.parse(protectedMarkdown, { breaks: true }) : marked.parse(protectedMarkdown)) as string

    // 2. KaTeX rendering — restore math placeholders and render
    //    skipKatex=true: strip placeholders to escaped raw math (streaming, formulas incomplete)
    //    skipKatex omitted or false: render KaTeX (even with skipEnhancements)
    if (!skipKatex) {
        html = renderKatexInString(html, mathEntries)
    } else if (mathEntries.length > 0) {
        html = stripMathPlaceholders(html, mathEntries)
    }

    // 3. Sanitize HTML (XSS prevention)
    if (sanitize) {
        html = DOMPurify.sanitize(html, {
            ADD_TAGS: DOMPURIFY_ADD_TAGS,
            ADD_ATTR: [...DOMPURIFY_ADD_ATTR],
            ADD_URI_SAFE_ATTR: DOMPURIFY_ADD_URI_SAFE_ATTR,
            ALLOWED_URI_REGEXP: DOMPURIFY_ALLOWED_URI_REGEXP,
        })
    }

    // 4. Fix image paths (MarkdownPreview-specific)
    if (fixImagePaths) {
        html = fixImagePaths(html)
    }

    // 5. Wrap tables. `<table\b` (not `/g on literal `<table>`) so tables
    //    carrying a data-source-line attribute are still wrapped.
    if (wrapTables) {
        html = html.replace(/<table\b/g, '<div class="table-wrap"><table')
                   .replace(/<\/table>/g, '</table></div>')
    }

    // ── Shared-Document annotation ──
    //
    // Steps 6-8 and the path-annotation steps in 9 used to each parse the whole
    // HTML, mutate, and re-serialize (`body.innerHTML`) independently. Chained,
    // that was 5 parse+serialize round trips over identical markup — the
    // dominant main-thread cost in a Chrome trace of a heavy session (the path
    // annotators alone were ~70% of samples, producing multi-second 100%-busy
    // spans that froze the UI).
    //
    // They only differ in what they look for, so they now share a Document and
    // we serialize once per phase. Two phases are required, not one: the
    // enhancement steps in between (rewriteImageUrls / convertAudioLinks /
    // convertVideoLinks / markInlineSvgs) are regex operations over the HTML
    // STRING, so the markup must be serialized for them to run. Their order
    // relative to the DOM steps is load-bearing and is preserved exactly.
    //
    // 6-8 run for every render (including streaming): table row ids, then code
    // and table block headers. Order matters — table headers require the
    // table-wrap divs from step 5, and row attrs from step 6.
    //
    // External-link `target` stamping rides in this same phase (web mode only)
    // so it also covers streaming and file previews — the contexts that skip
    // the step-9 enhancement block. It must run AFTER DOMPurify (step 3), which
    // strips `target` unless explicitly allow-listed; annotating post-sanitize
    // keeps that attribute out of the sanitizer's allow-list entirely.
    {
        const doc = new DOMParser().parseFromString(html, 'text/html')
        if (webCitationLabel && html.includes('\uE200cite')) renderWebCitations(doc, webCitationLabel)
        // An image embed aimed at a non-image file (an .html page the AI just
        // rendered, a .pdf…) can never decode: the <img> fires `error` and the
        // fallback paints "failed to load". Downgrade it to a plain link here,
        // BEFORE rewriteImageUrls (step 9) turns every <img> into a block
        // figure. Runs in the streaming path too — the placeholder is equally
        // wrong mid-stream, and skipEnhancements would otherwise leave it.
        downgradeNonImageEmbedsIn(doc)
        // Streaming only: a local path cannot be served until the turn settles,
        // so requesting it would 404 on every chunk for a file that exists.
        // Park the destination and let localMediaFallback paint the quiet card
        // immediately (see mediaSrc.ts). Must run AFTER the downgrade above —
        // a `.html` embed is a link by now and no longer an image.
        if (unresolvedLocalImages) parkUnresolvedImagesIn(doc)
        injectTableRowAttrsIn(doc)
        // html-preview fences become sandboxed iframes here — AFTER DOMPurify
        // (it strips <iframe>) and BEFORE the code-block header annotation (the
        // raw <pre> must not be wrapped as an ordinary code block).
        // Streaming (unresolvedLocalImages) keeps the raw <pre>: the fence is
        // still growing and the frame would reload on every chunk. The settled
        // pass renders it once.
        annotateHtmlPreviewBlocksIn(doc, !unresolvedLocalImages)
        annotateCodeBlockHeadersIn(doc)
        annotateTableBlockHeadersIn(doc)
        annotateExternalLinkTargetsIn(doc)
        html = doc.body.innerHTML
    }

    // 9. Chat enhancements (all skipped during streaming)
    if (!skipEnhancements) {
        const projectRoot = store.state.projectRoot
        const homeDir = store.state.homeDir
        const { isWideScreen } = useWideScreenLayout()

        html = rewriteImageUrls(html, projectRoot, getThumbWidth(isWideScreen.value))
        html = convertAudioLinks(html, projectRoot)
        html = convertVideoLinks(html, projectRoot)

        // Second shared phase: the path/URL annotators over ONE Document.
        //
        // Order is preserved exactly as before: worktree BEFORE file paths, so
        // the file-path regex cannot partially match a worktree directory path.
        const annotateDoc = new DOMParser().parseFromString(html, 'text/html')

        // Bare URLs FIRST: wrapping a schemeless domain in <a> both makes it
        // clickable and takes it out of file-path detection (that annotator
        // skips text inside <a>). Without this, `github.com/foo/bar` renders a
        // dead `com/foo/bar` chip. Must run before annotateFilePaths, which is
        // what would otherwise claim the tail.
        annotateBareUrlsIn(annotateDoc)

        // The worktree step's own detected list is intentionally discarded —
        // the string version discarded it too. It is NOT recoverable from
        // annotateFilePaths: that step explicitly skips anything already marked
        // `chat-worktree-path` (see useFilePathAnnotation Step 1 / the text-node
        // walker), so these paths are annotated but never reported as detected.
        annotateWorktreePathsIn(annotateDoc, { projectRoot })

        const paths = annotateFilePathsIn(annotateDoc, { projectRoot, homeDir })
        detectedPaths = paths

        const shas = annotateCommitHashesIn(annotateDoc)
        detectedSHAs = shas

        // Branch names LAST of the reference annotators: a chip already claimed
        // by the path/commit pass keeps its meaning, and a path chip whose text
        // is a branch name is only handed over to the branch layer by
        // verifyFilePaths once the path turns out not to exist.
        annotateBranchNamesIn(annotateDoc, { projectRoot })

        annotateLocalhostUrlsIn(annotateDoc)

        html = annotateDoc.body.innerHTML

        // MUST run after all <a href>-anchored regex steps (audio/video links,
        // path/commit/localhost annotations). Marking inline <svg> (no new
        // wrapper span) keeps those regexes' structural matches intact; the
        // media-block figure step below is a DOM parse so it is unaffected.
        html = markInlineSvgs(html)

        // Unified media figure: lift every <img> / bare inline <svg> into the
        // bordered block figure with a header bar (same factory as file
        // previews). Mermaid is still a <pre> code block at this stage and is
        // armed separately by mermaid.ts after DOM rendering. Idempotent.
        //
        // Runs as its own phase: markInlineSvgs above is a regex over the HTML
        // string, so the markup has to be serialized before this DOM step.
        {
            const mediaDoc = new DOMParser().parseFromString(html, 'text/html')
            annotateMediaBlocksIn(mediaDoc)
            html = mediaDoc.body.innerHTML
        }
    }

    recordSlowOp('markdown', performance.now() - startedAt, `len=${source.length}${skipEnhancements ? '' : ' full'}`)
    return { html, detectedPaths, detectedSHAs }
}

/**
 * Convenience: render markdown to HTML string only (no detections).
 * For callers that don't need path/commit verification.
 */
export function renderMarkdownHtml(content: string, options: MarkdownRenderOptions = {}): string {
    return renderMarkdown(content, options).html
}

// Re-export for backward compatibility — dynamic import to avoid
// pulling mermaid into the initial chunk. Includes DOM existence check
// to skip the import entirely when no mermaid blocks are present.
export function renderMermaidInElement(
    el: HTMLElement,
    prefix: string = 'mermaid',
    specificBlocks?: NodeList
): Promise<void> {
    // Skip dynamic import if no mermaid blocks exist (avoids loading 608KB chunk)
    if (!specificBlocks && el.querySelectorAll('pre.mermaid:not([data-rendered])').length === 0) {
        return Promise.resolve()
    }
    return import('@/utils/mermaid.ts').then(m => m.renderMermaidInElement(el, prefix, specificBlocks))
}

/**
 * 组合式函数：Markdown渲染器
 */
export function useMarkdownRenderer() {
    return {
        renderMarkdown,
        renderMarkdownHtml,
        renderMermaidInElement,
    }
}
