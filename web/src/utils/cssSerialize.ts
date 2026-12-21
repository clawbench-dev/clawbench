/**
 * CSS 内联与根变量读取 —— 导出 HTML 与「复制为图片」共用的一份实现。
 *
 * 这两件事都发生在「把当前 DOM 原样搬到另一个容器里」的场景：
 *   - `utils/exportMarkdownHtml.ts`：拼一个自包含的 .html 文档；
 *   - `utils/snapshotCapture.ts`：把一块 DOM 画成 PNG。
 * 两边都要求搬过去的样式表不带外部依赖，规则筛选口径必须一致，否则同一块内容
 * 在「导出文件」和「截图」里会长得不一样。所以收口在这里，两边都从这里取。
 *
 * 抽出来的原实现来自 exportMarkdownHtml.ts，行为未变（那边原有的测试继续钉住它）。
 */

/** Escape a string for safe use inside a RegExp. */
export function escapeRegExp(text: string): string {
    return text.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

/**
 * Is this selector one whose CSS rules matter for rendered markdown content?
 * Used as a fallback for selectors that cannot be tested against the DOM via
 * querySelectorAll (pseudo-class/element selectors throw SyntaxError).
 */
export function selectorReferencesContent(selector: string): boolean {
    const contentTokens = [
        '.markdown-body', '.markdown-content', '.katex', '.hljs', '.code-block',
        '.table-block', '.table-wrap', '.chat-file-path', '.chat-file-open-btn',
        '.chat-commit-hash', '.chat-commit-open-btn', '.lightbox', '.mermaid',
        '.mermaid-error', '.line-flash', '.copy-flash', '.char-flash',
        '.chat-audio-player', '.chat-audio-wrapper', '.chat-video-player',
        '.chat-video-wrapper', '.code-line', '.line-num', '.code-text',
        '.code-block-pre', '.toc-', '.export-lightbox',
        // Inline zoom: the figure's own classes are generic, but the state
        // markers only ever appear on a zoomed figure, and the toolbar buttons
        // are named after it. Without these the exported document would ship
        // the zoom SCRIPT but none of its styles.
        '.image-block-wrapper', '.image-block-',
    ]
    return contentTokens.some(tok => selector.includes(tok))
}

/**
 * Collect CSS rules that apply to the exported DOM.
 *
 * Instead of a hand-maintained selector whitelist (which drifts out of sync with
 * component CSS), test every rule's selector against the exported container: a
 * rule is included when `container.matches(sel) || container.querySelector(sel)`
 * finds a match. This is "what you see is what you get" — any rule that styles
 * an element present in the exported document is carried over, and app chrome
 * selectors (.app-container, .header, …) are naturally excluded because those
 * elements don't exist in the exported document.
 *
 * Selectors that cannot be evaluated against the container still need handling:
 * - dynamic state pseudo-classes (:hover/:active/:focus/…) DO NOT throw in
 *   matches()/querySelector() — they just resolve against the element's live
 *   state (false in a detached/static container). We strip the state pseudo
 *   from the selector and test the base selector so those interaction rules
 *   (hover underlines, copy-button hover states, table row hover…) are kept.
 * - pseudo-elements (::before/::after) DO throw in querySelector; those fall
 *   back to selectorReferencesContent().
 *
 * :root (static layout vars), the current theme's [data-theme="..."] variable
 * block, hljs selectors and content keyframes get special handling as before.
 */
export function serializeCss(container: HTMLElement, themeId: string): string {
    const rules: string[] = []

    // Anchor the theme id at a value boundary so a prefix theme (e.g. "nord")
    // does not also match its longer sibling ("nord-light").
    const currentThemeRe = new RegExp(`data-theme=['"]?${escapeRegExp(themeId)}(?=['"\\s\\]]|$)`)

    const isCurrentThemeBlock = (sel: string): boolean => currentThemeRe.test(sel)

    // Dynamic state pseudo-classes that don't throw in matches()/querySelector()
    // but would resolve false against a detached container are stripped below so
    // the base rule still matches the exported element.

    // Does a selector match the exported container (or any descendant)?
    const selectorHits = (sel: string): boolean => {
        try {
            if (container.matches(sel)) return true
            if (container.querySelector(sel)) return true
        } catch {
            // Pseudo-element selector (::before/::after) — cannot querySelector.
            return selectorReferencesContent(sel)
        }
        // html/body level: the container is not <html>/<body>, but selectors
        // like `html, body { ... }` or `html { ... }` must still apply to the
        // exported document. Match the leading html/body part manually.
        if (/^(:root|html|body)/.test(sel)) return true
        // Universal / element selectors that affect typography broadly.
        if (sel === '*' || sel === 'body *') return true
        // State pseudo-class rules (e.g. ".markdown-body a:hover"): strip the
        // pseudo and test the base selector against the container. A fresh
        // (non-global) regex avoids lastIndex bleed across rules. When the base
        // does not match (e.g. jsdom cannot match table rows inside detached
        // subtrees) fall back to the token heuristic — the original selector
        // still names content classes, so this keeps the rule without leaking
        // app chrome (.app-container:hover has no content token).
        const statePseudoRe = /:(hover|active|focus|focus-within|focus-visible|visited|checked)\b/
        const stateMatch = sel.match(statePseudoRe)
        if (stateMatch) {
            const base = sel.replace(statePseudoRe, '')
            try {
                if (container.matches(base) || container.querySelector(base)) return true
            } catch {
                // The remaining selector still has pseudo-elements — token fallback.
            }
            return selectorReferencesContent(sel)
        }
        return false
    }

    for (const sheet of Array.from(document.styleSheets)) {
        let cssRules: CSSRuleList
        try {
            cssRules = sheet.cssRules
        } catch {
            // Cross-origin stylesheet — skip (would need async fetch)
            continue
        }

        for (const rule of Array.from(cssRules)) {
            if (rule instanceof CSSStyleRule) {
                const sel = rule.selectorText
                if (
                    sel === ':root' ||
                    isCurrentThemeBlock(sel) ||
                    selectorHits(sel) ||
                    sel.includes('[data-hljs-theme') ||
                    sel.includes('.hljs')
                ) {
                    let text = rule.cssText

                    // hljs styles are loaded for both light + dark via
                    // [data-hljs-theme="light"/"dark"]. The exported doc is
                    // single-theme, so normalize the selector to the exported
                    // base attribute so the current theme's hljs colors apply.
                    text = text.replace(/\[data-hljs-theme=["']?light["']?\]/g, '[data-theme-base="light"]')
                    text = text.replace(/\[data-hljs-theme=["']?dark["']?\]/g, '[data-theme-base="dark"]')

                    rules.push(text)
                }
            } else if (rule instanceof CSSFontFaceRule) {
                // KaTeX fonts handled separately by buildKatexFontCss (data URI
                // embedding depends on which families the document actually uses).
                continue
            } else if (rule instanceof CSSKeyframesRule) {
                const name = rule.name
                // `line-flash` / `copy-flash` keyframes are NOT copied here: the
                // share chrome (share-chrome.css, inlined verbatim below) already
                // carries its own self-contained definitions, so re-serializing
                // them from the app stylesheets would duplicate them in the export.
                if (name.includes('char-flash') || name.includes('url-btn-spin') || name.includes('mermaid')) {
                    rules.push(rule.cssText)
                }
            } else if (rule instanceof CSSMediaRule) {
                // Include media rules that contain content-hitting rules.
                const innerRules: string[] = []
                for (const inner of Array.from(rule.cssRules)) {
                    if (inner instanceof CSSStyleRule) {
                        const sel = inner.selectorText
                        // Same two-tier test as the top-level branch: `selectorHits`
                        // cannot match a STATE selector (`.is-zooming` is only ever
                        // set at runtime, so nothing in the static export carries
                        // it), and the token fallback is what keeps those rules. The
                        // media branch used to lack the fallback, which silently
                        // dropped every `.is-zooming` rule — the exported document
                        // then shipped the zoom script but no styles for the states
                        // it toggles (invisible reset button, animated zoom steps).
                        if (selectorHits(sel) || sel.includes('.hljs') || selectorReferencesContent(sel)) {
                            let text = inner.cssText
                            text = text.replace(/\[data-hljs-theme=["']?light["']?\]/g, '[data-theme-base="light"]')
                            text = text.replace(/\[data-hljs-theme=["']?dark["']?\]/g, '[data-theme-base="dark"]')
                            innerRules.push(text)
                        }
                    } else if (inner instanceof CSSKeyframesRule) {
                        const name = inner.name
                        // `line-flash` / `copy-flash` come from the inlined
                        // share-chrome.css; only diff / spin / mermaid keyframes
                        // (which live solely in app stylesheets) are re-serialized.
                        if (name.includes('char-flash') || name.includes('diff-marker') || name.includes('url-btn-spin') || name.includes('mermaid')) {
                            innerRules.push(inner.cssText)
                        }
                    }
                }
                if (innerRules.length > 0) {
                    rules.push(`@media ${rule.conditionText} { ${innerRules.join(' ')} }`)
                }
            }
        }
    }

    return rules.join('\n')
}

/**
 * Read user-selected font stacks and the interface scale from the live <html>
 * inline style. fontConfig sets --font-ui / --font-mono on
 * documentElement.style and applyUIScale writes --ui-scale there, so none of
 * them are present in any stylesheet rule and would otherwise be lost in the
 * export.
 *
 * The scale matters for the same reason the fonts do: every length in the
 * exported document is expressed through `--dp` (= `1rem / 15`) and the root
 * font size is `calc(15px * var(--ui-scale))`, so without carrying the value
 * the export silently renders at 100% while the app the reader copied it from
 * was at 133%/150%. The stylesheet's own `--ui-scale: 1` default would win.
 *
 * Returns a CSS `:root { … }` block (empty when nothing is set).
 */
export function readInlineRootVars(): string {
    const root = document.documentElement
    let css = ''
    for (const prop of ['--font-ui', '--font-mono']) {
        const value = (root.style?.getPropertyValue(prop) || '').trim()
        if (!value) continue
        css += `${prop}: ${value};\n`
    }
    // Only when it differs from the default: at 100% the stylesheet already
    // says 1, and emitting it would add noise to every export.
    const scale = (root.style?.getPropertyValue('--ui-scale') || '').trim()
    const scaleNum = Number(scale)
    if (Number.isFinite(scaleNum) && scaleNum > 0 && scaleNum !== 1) {
        css += `--ui-scale: ${scale};\n`
    }
    return css ? `:root {\n${css}}` : ''
}
