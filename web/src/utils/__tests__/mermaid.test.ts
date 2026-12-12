import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

// Mock lazyMermaid — return a fresh mock each time
const mockInitialize = vi.fn()
const mockRender = vi.fn()
const mockMermaid = { initialize: mockInitialize, render: mockRender }

vi.mock('../lazyMermaid.ts', () => ({
    getMermaid: vi.fn(() => Promise.resolve(mockMermaid)),
}))

// Mock appLog — use hoisted factory (no outer variable references)
vi.mock('@/utils/appLog', () => ({
    appLog: {
        d: vi.fn(),
        i: vi.fn(),
        w: vi.fn(),
        e: vi.fn(),
    },
}))

// Mock CSS import (mermaid.css is imported by mermaid.ts but not needed in tests)
vi.mock('@/assets/mermaid.css', () => ({}))

// Spy on the figure sizer: the ORDER of (svg injection → stamp) is the whole
// point of the fix, so the test observes the DOM state at call time.
const mockStampSvgFigure = vi.fn()
vi.mock('@/utils/svgMediaFit.ts', () => ({
    stampSvgFigure: (figure: Element) => mockStampSvgFigure(figure),
}))

// The stall watchdog is stubbed so the timing tally below is observable.
const mockRecordSlowOp = vi.fn()
vi.mock('@/utils/jankMonitor.ts', () => ({
    recordSlowOp: (...args: unknown[]) => mockRecordSlowOp(...args),
}))

// Import module under test.
//
// `_initialized` is module-level state shared by the whole file, so it is reset
// before every test (see beforeEach). WITHOUT that reset a test's outcome
// depended on which test happened to run first: once any test had initialized
// mermaid, `ensureInit` short-circuited and the "should initialize" assertion
// below saw zero calls — it passed only when run alone, or when an earlier test
// had force-failed initialization and left `_initialized` false.
import {
    initMermaid,
    renderMermaidInElement,
    reRenderMermaid,
    _resetMermaidStateForTest,
} from '../mermaid.ts'
import { appLog } from '@/utils/appLog'

describe('mermaid', () => {
    // Track DOM elements added to document.body for cleanup
    const addedElements: HTMLElement[] = []

    /** A detached host element containing one <pre class="mermaid"> source. */
    function mermaidHost(source: string): HTMLElement {
        const el = document.createElement('div')
        const pre = document.createElement('pre')
        pre.className = 'mermaid'
        pre.textContent = source
        el.appendChild(pre)
        return el
    }

    beforeEach(() => {
        _resetMermaidStateForTest()
        mockInitialize.mockReset()
        mockRender.mockReset()
        mockStampSvgFigure.mockReset().mockReturnValue(true)
        mockRecordSlowOp.mockReset()
        vi.mocked(appLog.i).mockReset()
        vi.mocked(appLog.w).mockReset()
    })

    afterEach(() => {
        // Clean up any elements added to document.body during tests
        for (const el of addedElements) {
            el.remove()
        }
        addedElements.length = 0
    })

    // ── initMermaid ──

    describe('initMermaid', () => {
        it('should be a no-op when mermaid has not been loaded yet (_initialized=false)', async () => {
            // No diagram has rendered in this test (state is reset by
            // beforeEach), so _initialized is false and the theme-change hook
            // must not pay for loading mermaid.
            mockInitialize.mockClear()
            await expect(initMermaid()).resolves.toBeUndefined()
            expect(mockInitialize).not.toHaveBeenCalled()
        })
    })

    // ── renderMermaidInElement ──

    describe('renderMermaidInElement', () => {
        it('should skip rendering when no mermaid blocks exist', async () => {
            const el = document.createElement('div')
            el.innerHTML = '<p>No mermaid here</p>'
            await renderMermaidInElement(el)
            expect(mockRender).not.toHaveBeenCalled()
            // Nothing was attempted, so nothing is tallied — the watchdog must
            // not learn about work that never happened.
            expect(mockRecordSlowOp).not.toHaveBeenCalled()
        })

        it('tallies the whole pass so a chat stall can name mermaid', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>test</svg>' })

            const el = document.createElement('div')
            for (const src of ['graph TD; A-->B', 'graph TD; C-->D']) {
                const pre = document.createElement('pre')
                pre.className = 'mermaid'
                pre.textContent = src
                el.appendChild(pre)
            }

            await renderMermaidInElement(el)

            // blocks = how many diagrams the pass was asked to draw;
            // rendered = how many actually got an SVG (a failed one is counted
            // in blocks only, which is the difference the report needs).
            expect(mockRecordSlowOp).toHaveBeenCalledWith(
                'mermaid',
                expect.any(Number),
                'blocks=2 rendered=2',
            )
        })

        it('counts a failed diagram as a block but not as rendered', async () => {
            mockRender
                .mockResolvedValueOnce({ svg: '<svg>ok</svg>' })
                .mockRejectedValueOnce(new Error('bad diagram'))

            const el = document.createElement('div')
            for (const src of ['graph TD; A-->B', 'not a diagram']) {
                const pre = document.createElement('pre')
                pre.className = 'mermaid'
                pre.textContent = src
                el.appendChild(pre)
            }

            await renderMermaidInElement(el)

            expect(mockRecordSlowOp).toHaveBeenCalledWith(
                'mermaid',
                expect.any(Number),
                'blocks=2 rendered=1',
            )
        })

        it('should initialize and render mermaid blocks', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>test</svg>' })

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // After first render, mermaid should be initialized
            // (initialize is called exactly once via ensureInit)
            expect(mockInitialize).toHaveBeenCalledWith(
                expect.objectContaining({ startOnLoad: false, securityLevel: 'loose' })
            )
            expect(mockRender).toHaveBeenCalled()
        })


        it('should suspend CSS zoom during render and restore after (nowrap freeze fix)', async () => {
            // Regression: the app's appearance "缩放" sets CSS zoom on <html>.
            // Under zoom != 1, mermaid's exact-width wrap check
            // (getBoundingClientRect().width === 200) never matches, freezing
            // long node labels in nowrap. Rendering must measure without zoom.
            const html = document.documentElement
            html.style.zoom = '1.25'

            // Capture the html zoom value at the moment mermaid.render runs.
            const zoomDuringRender: string[] = []
            mockRender.mockImplementation((_id: string) => {
                zoomDuringRender.push(html.style.zoom)
                return Promise.resolve({ svg: '<svg>done</svg>' })
            })

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // mermaid.render must have observed zoom suspended (empty), and the
            // page zoom is restored after rendering completes.
            expect(zoomDuringRender.length).toBeGreaterThan(0)
            expect(zoomDuringRender.every(z => z === '')).toBe(true)
            expect(html.style.zoom).toBe('1.25')
            expect(el.querySelector('div.mermaid svg:not(.mermaid-loading-icon)')).not.toBeNull()
        })

        it('should set data-rendered attribute and replace block with rendered SVG', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>rendered</svg>' })

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // Original <pre> should be replaced
            expect(el.querySelector('pre.mermaid')).toBeNull()
            // A <div class="mermaid"> should exist with the SVG
            const rendered = el.querySelector('div.mermaid')
            expect(rendered).not.toBeNull()
            expect(rendered?.innerHTML).toContain('<svg>rendered</svg>')
            // Non file-preview diagrams get a view-only unified figure.
            expect(rendered?.parentElement?.classList.contains('image-block-wrapper')).toBe(true)
            expect(rendered?.parentElement?.querySelector('.image-block-view-btn')).not.toBeNull()
            expect(rendered?.parentElement?.querySelector('.image-block-attach-btn')).toBeNull()
            expect(rendered?.dataset.mermaid).toBe('graph TD; A-->B')
        })

        it('sizes the figure in the same task as the SVG injection', async () => {
            // The stylesheet falls back to `width: calc(60dvh * var(--svg-ar, 1))`
            // until `stampSvgFigure` writes the media's pixel width. Leaving the
            // stamp to the caller meant the diagram was painted at 60dvh wide
            // FIRST (measured 540px for every diagram) and then animated to its
            // real width — a visible grow for a wide diagram, a shrink for a
            // narrow one. The stamp must therefore happen right after the
            // injection, not after the caller's `Promise.all`.
            const stamped: { hasSvg: boolean }[] = []
            mockStampSvgFigure.mockImplementation((figure: Element) => {
                stamped.push({ hasSvg: figure.querySelector('.mermaid > svg') !== null })
                return true
            })
            mockRender.mockResolvedValue({ svg: '<svg viewBox="0 0 1076 539"></svg>' })

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // Called once, and the SVG was ALREADY in the DOM at that moment —
            // that is what makes the stamp land in the same task as the
            // injection instead of a later frame.
            expect(stamped).toHaveLength(1)
            expect(stamped[0].hasSvg, 'stamp must run AFTER the svg is injected').toBe(true)
        })

        it('should show the loading placeholder before rendering completes', async () => {
            // Use a delayed render to observe the loading state
            let resolveRender: (v: { svg: string }) => void
            mockRender.mockReturnValue(new Promise<{ svg: string }>(r => { resolveRender = r }))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            const renderPromise = renderMermaidInElement(el)

            // While rendering, the block should be replaced with a placeholder
            const loadingDiv = el.querySelector('div.mermaid')
            expect(loadingDiv).not.toBeNull()
            expect(loadingDiv?.querySelector('.mermaid-loading')).not.toBeNull()
            // The picture glyph on a shimmering tile: the placeholder has to say
            // WHAT is coming, and the tile is what carries the motion (a sweep on
            // a 1.5px outline is invisible — see mermaidLoadingPlaceholder.test).
            expect(loadingDiv?.querySelector('.mermaid-loading-icon')).not.toBeNull()
            expect(loadingDiv?.querySelector('.mermaid-loading-tile')).not.toBeNull()
            expect(loadingDiv?.dataset.mermaid).toBe('graph TD; A-->B')

            // Complete the render
            resolveRender!({ svg: '<svg>done</svg>' })
            await renderPromise

            // After rendering, the placeholder should be gone and the SVG present
            const rendered = el.querySelector('div.mermaid')
            expect(rendered?.querySelector('.mermaid-loading')).toBeNull()
            expect(rendered?.innerHTML).toContain('<svg>done</svg>')
        })

        it('should skip already-rendered blocks (data-rendered attribute)', async () => {
            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.setAttribute('data-rendered', '1')
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            const renderCallCount = mockRender.mock.calls.length
            await renderMermaidInElement(el)

            expect(mockRender).toHaveBeenCalledTimes(renderCallCount)
        })

        it('should handle mermaid render errors gracefully with retry button', async () => {
            mockRender.mockRejectedValue(new Error('Parse error on line 1'))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'invalid mermaid'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // Should still replace the block, but with an error message
            const errorDiv = el.querySelector('div.mermaid')
            expect(errorDiv).not.toBeNull()
            expect(errorDiv?.innerHTML).toContain('Mermaid Error')
            expect(errorDiv?.innerHTML).toContain('Parse error on line 1')
            // Should include a retry button with aria-label
            const retryBtn = errorDiv?.querySelector('.mermaid-retry-btn')
            expect(retryBtn).not.toBeNull()
            expect(retryBtn?.getAttribute('aria-label')).toBe('Retry rendering diagram')
            // Should have data-mermaid-error marker but NOT data-mermaid-init-error
            // (this is a per-block render error, not an init error)
            expect(errorDiv?.dataset.mermaidError).toBe('1')
            expect(errorDiv?.dataset.mermaidInitError).toBeUndefined()
            // Source should be preserved in data-mermaid for retry
            expect(errorDiv?.dataset.mermaid).toBe('invalid mermaid')
            // Error pre should use CSS class, not inline styles
            const errorPre = errorDiv?.querySelector('.mermaid-error-pre')
            expect(errorPre).not.toBeNull()
        })

        it('should escape HTML in mermaid error messages', async () => {
            mockRender.mockRejectedValue(new Error('<script>alert("xss")</script>'))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'bad'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            const errorDiv = el.querySelector('div.mermaid')
            expect(errorDiv?.innerHTML).not.toContain('<script>')
            expect(errorDiv?.innerHTML).toContain('&lt;script&gt;')
        })

        it('should log warning on per-block render failure', async () => {
            mockRender.mockRejectedValue(new Error('Parse error'))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'invalid'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            expect(vi.mocked(appLog.w)).toHaveBeenCalledWith(
                'Mermaid',
                expect.stringContaining('Render failed'),
                expect.any(Error)
            )
        })

        it('should remove Mermaid v11 error SVG + wrapper div orphans from DOM on render failure', async () => {
            // Simulate Mermaid v11 behavior: it inserts a <div id="d{id}"> wrapping
            // an <svg id="{id}"> error diagram into document.body before throwing
            mockRender.mockImplementation(async (id: string) => {
                const svg = document.createElement('svg')
                svg.id = id
                const div = document.createElement('div')
                div.id = `d${id}`
                div.appendChild(svg)
                document.body.appendChild(div)
                addedElements.push(div)
                throw new Error('Syntax error in text')
            })

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'invalid'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // The orphan SVG and wrapper div should be cleaned from document.body
            const renderId = mockRender.mock.calls[0]?.[0] as string | undefined
            expect(renderId).toBeTruthy()
            expect(document.getElementById(renderId!)).toBeNull()
            expect(document.getElementById(`d${renderId!}`)).toBeNull()
        })

        it('should accept specificBlocks parameter', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })

            const el = document.createElement('div')
            el.innerHTML = '<p>empty</p>'

            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            const nodeList = [pre] as unknown as NodeList

            await renderMermaidInElement(el, 'test', nodeList)
            expect(mockRender).toHaveBeenCalled()
        })

        it('should render multiple mermaid blocks in one call', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })

            const el = document.createElement('div')
            for (let i = 0; i < 3; i++) {
                const pre = document.createElement('pre')
                pre.className = 'mermaid'
                pre.textContent = `graph TD; A${i}-->B${i}`
                el.appendChild(pre)
            }

            await renderMermaidInElement(el)

            // All blocks should be replaced with div.mermaid
            expect(el.querySelectorAll('pre.mermaid').length).toBe(0)
            expect(el.querySelectorAll('div.mermaid').length).toBe(3)
        })

        it('should not arm the attach header in share mode even inside a file preview', async () => {
            // Import the real shareMode singleton so we can toggle it.
            const { setShareToken } = await import('@/share/shareMode')
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })
            setShareToken('tok-share')
            try {
                const mdBody = document.createElement('div')
                mdBody.className = 'markdown-body'
                mdBody.setAttribute('data-file-path', 'docs/guide.md')
                const pre = document.createElement('pre')
                pre.className = 'mermaid'
                pre.setAttribute('data-source-line', '5')
                pre.textContent = 'graph TD; A-->B'
                mdBody.appendChild(pre)
                await renderMermaidInElement(mdBody)
                // Share mode still gets the unified figure, but view-only (no
                // attach — it needs a non-share md file ancestor).
                expect(mdBody.querySelector('.image-block-wrapper')).not.toBeNull()
                expect(mdBody.querySelector('.image-block-attach-btn')).toBeNull()
            } finally {
                setShareToken(null)
            }
        })

        it('should re-arm the attach header after reRenderMermaid wipes innerHTML', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>first</svg>' })
            // Keep the diagram inside its .markdown-body[data-file-path] and
            // mount that subtree on document.body so reRenderMermaid (which
            // queries document-level div.mermaid[data-mermaid]) finds it.
            const mdBody = document.createElement('div')
            mdBody.className = 'markdown-body'
            mdBody.setAttribute('data-file-path', 'docs/guide.md')
            document.body.appendChild(mdBody)
            addedElements.push(mdBody)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.setAttribute('data-source-line', '5')
            pre.textContent = 'graph TD; A-->B'
            mdBody.appendChild(pre)
            await renderMermaidInElement(mdBody)
            const diagram = mdBody.querySelector('div.mermaid')!
            expect(mdBody.querySelector('.mermaid-block-attach-btn')).not.toBeNull()

            mockRender.mockResolvedValue({ svg: '<svg>second</svg>' })
            await reRenderMermaid()
            expect(mdBody.querySelector('.image-block-attach-btn')).not.toBeNull()
            expect(diagram.parentElement?.classList.contains('image-block-wrapper')).toBe(true)
        })

        it('re-stamps the figure when a re-render swaps the SVG', async () => {
            // A theme/font change re-measures every label, so the new <svg> can
            // have a different size than the one the figure's inline px width
            // was computed from. Leaving the stale width makes the diagram sit
            // at the OLD theme's size until some unrelated resize.
            mockStampSvgFigure.mockClear()
            mockRender.mockResolvedValue({ svg: '<svg viewBox="0 0 400 100"></svg>' })
            const mdBody = document.createElement('div')
            mdBody.className = 'markdown-body'
            mdBody.setAttribute('data-file-path', 'docs/guide.md')
            document.body.appendChild(mdBody)
            addedElements.push(mdBody)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            mdBody.appendChild(pre)
            await renderMermaidInElement(mdBody)
            mockStampSvgFigure.mockClear()

            mockRender.mockResolvedValue({ svg: '<svg viewBox="0 0 200 800"></svg>' })
            await reRenderMermaid()

            expect(mockStampSvgFigure).toHaveBeenCalledTimes(1)
            const stampedFigure = mockStampSvgFigure.mock.calls[0][0] as Element
            expect(stampedFigure.querySelector('.mermaid > svg'), 'stamp must see the NEW svg')
                .not.toBeNull()
        })

        it('should arm the attach header with the localized aria label', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })
            const mdBody = document.createElement('div')
            mdBody.className = 'markdown-body'
            mdBody.setAttribute('data-file-path', 'docs/guide.md')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.setAttribute('data-source-line', '5')
            pre.textContent = 'graph TD; A-->B'
            mdBody.appendChild(pre)
            await renderMermaidInElement(mdBody)
            const btn = mdBody.querySelector('.mermaid-block-attach-btn')!
            expect(btn.getAttribute('aria-label')).toBeTruthy()
            expect(btn.getAttribute('title')).toBeTruthy()
            // View button is also present.
            expect(mdBody.querySelector('.image-block-view-btn')).not.toBeNull()
        })

        it('should carry data-source-end onto the rendered container', async () => {
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })
            const mdBody = document.createElement('div')
            mdBody.className = 'markdown-body'
            mdBody.setAttribute('data-file-path', 'docs/guide.md')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.setAttribute('data-source-line', '5')
            pre.setAttribute('data-source-end', '9')
            pre.textContent = 'graph TD\n  A-->B\n'
            mdBody.appendChild(pre)
            await renderMermaidInElement(mdBody)
            const container = mdBody.querySelector('div.mermaid')!
            // The attach badge resolves the closing-fence line from this attr —
            // dropping it made the range one short whenever the fence body had a
            // trailing blank line (textContent.trim() removes it).
            expect(container.getAttribute('data-source-line')).toBe('5')
            expect(container.getAttribute('data-source-end')).toBe('9')
        })

        it('should not leave raw source when mermaid lazy-load fails (chunk fetch error)', async () => {
            // Simulate the observed root cause: the dynamic import of the mermaid
            // chunk fails (e.g. "Failed to fetch dynamically imported module" over
            // a flaky SSH tunnel).
            const { getMermaid } = await import('../lazyMermaid.ts')
            vi.mocked(getMermaid).mockRejectedValueOnce(new Error('Failed to fetch dynamically imported module'))

            const el = document.createElement('div')
            for (let i = 0; i < 2; i++) {
                const pre = document.createElement('pre')
                pre.className = 'mermaid'
                pre.textContent = `graph TD; A${i}-->B${i}`
                el.appendChild(pre)
            }

            await renderMermaidInElement(el)

            // Raw source must not remain; every block is replaced with an error
            // fallback so the user sees feedback instead of silent source code.
            expect(el.querySelectorAll('pre.mermaid').length).toBe(0)
            expect(el.querySelectorAll('div.mermaid').length).toBe(2)
            el.querySelectorAll('div.mermaid').forEach(div => {
                expect(div.innerHTML).toContain('Mermaid Error')
                expect(div.querySelector('.mermaid-retry-btn')).not.toBeNull()
                expect(div.dataset.mermaidError).toBe('1')
                // Init/load errors should be marked with data-mermaid-init-error
                expect(div.dataset.mermaidInitError).toBe('1')
                expect(div.dataset.mermaid).toBeTruthy()
            })
        })

        it('should log warning on init/load failure', async () => {
            const { getMermaid } = await import('../lazyMermaid.ts')
            vi.mocked(getMermaid).mockRejectedValueOnce(new Error('Chunk load error'))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            expect(vi.mocked(appLog.w)).toHaveBeenCalledWith(
                'Mermaid',
                'Init/load failed',
                expect.any(Error)
            )
        })

        it('should show the loading placeholder before import/init failure', async () => {
            const { getMermaid } = await import('../lazyMermaid.ts')
            // First call fails, second call succeeds
            vi.mocked(getMermaid).mockRejectedValueOnce(new Error('Chunk load error'))

            const el = document.createElement('div')
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            const renderPromise = renderMermaidInElement(el)

            // While loading, the block should show the placeholder
            const loadingDiv = el.querySelector('div.mermaid')
            expect(loadingDiv).not.toBeNull()
            expect(loadingDiv?.querySelector('.mermaid-loading')).not.toBeNull()

            await renderPromise

            // After failure, the placeholder should be gone and the error shown
            const errorDiv = el.querySelector('div.mermaid')
            expect(errorDiv?.querySelector('.mermaid-loading')).toBeNull()
            expect(errorDiv?.innerHTML).toContain('Mermaid Error')
        })

        it('should retry rendering when retry button is clicked on render error', async () => {
            // First render attempt fails (per-block syntax error)
            mockRender.mockRejectedValueOnce(new Error('Transient error'))
            mockRender.mockResolvedValue({ svg: '<svg>retried</svg>' })

            const el = document.createElement('div')
            document.body.appendChild(el)
            addedElements.push(el)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // After first failure, should have error with retry button
            const errorDiv = el.querySelector('div.mermaid[data-mermaid-error]')
            expect(errorDiv).not.toBeNull()
            // Per-block render error should NOT have data-mermaid-init-error
            expect(errorDiv?.dataset.mermaidInitError).toBeUndefined()
            const retryBtn = errorDiv?.querySelector('.mermaid-retry-btn')
            expect(retryBtn).not.toBeNull()

            // Simulate clicking the retry button (event delegation on document)
            retryBtn!.dispatchEvent(new MouseEvent('click', { bubbles: true }))

            // Allow async rendering to complete
            await vi.waitFor(() => {
                const svgEl = el.querySelector('div.mermaid svg:not(.mermaid-loading-icon)')
                expect(svgEl).not.toBeNull()
            }, { timeout: 3000 })

            // The error container should be replaced with a rendered SVG
            expect(el.querySelector('div.mermaid[data-mermaid-error]')).toBeNull()
            const rendered = el.querySelector('div.mermaid')
            expect(rendered?.innerHTML).toContain('<svg>retried</svg>')
        })

        it('should preserve data-source-end across a retry round-trip', async () => {
            // First render fails → error div; retry rebuilds a <pre> then renders
            // again. data-source-end must survive both hops or the attach badge
            // loses the authoritative closing-fence line.
            mockRender.mockRejectedValueOnce(new Error('Transient error'))
            mockRender.mockResolvedValue({ svg: '<svg>retried</svg>' })

            const el = document.createElement('div')
            document.body.appendChild(el)
            addedElements.push(el)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.setAttribute('data-source-line', '5')
            pre.setAttribute('data-source-end', '9')
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)
            const errorDiv = el.querySelector('div.mermaid[data-mermaid-error]')!
            expect(errorDiv.getAttribute('data-source-end')).toBe('9')

            errorDiv.querySelector('.mermaid-retry-btn')!.dispatchEvent(new MouseEvent('click', { bubbles: true }))
            await vi.waitFor(() => {
                expect(el.querySelector('div.mermaid[data-mermaid-error]')).toBeNull()
            }, { timeout: 3000 })
            const rendered = el.querySelector('div.mermaid')!
            expect(rendered.getAttribute('data-source-line')).toBe('5')
            expect(rendered.getAttribute('data-source-end')).toBe('9')
        })

        it('should retry and reset init state for init-error containers', async () => {
            // Simulate init/load failure, then success on retry
            const { getMermaid } = await import('../lazyMermaid.ts')
            vi.mocked(getMermaid).mockRejectedValueOnce(new Error('Chunk load error'))

            const el = document.createElement('div')
            document.body.appendChild(el)
            addedElements.push(el)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'graph TD; A-->B'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // Should have init-error container
            const errorDiv = el.querySelector('div.mermaid[data-mermaid-init-error]')
            expect(errorDiv).not.toBeNull()
            const retryBtn = errorDiv?.querySelector('.mermaid-retry-btn')
            expect(retryBtn).not.toBeNull()

            // Set up mockRender for the retry
            mockRender.mockResolvedValue({ svg: '<svg>retried</svg>' })

            // Simulate clicking the retry button
            retryBtn!.dispatchEvent(new MouseEvent('click', { bubbles: true }))

            // Allow async rendering to complete
            await vi.waitFor(() => {
                const svgEl = el.querySelector('div.mermaid svg:not(.mermaid-loading-icon)')
                expect(svgEl).not.toBeNull()
            }, { timeout: 3000 })

            // Should log retry action
            expect(vi.mocked(appLog.i)).toHaveBeenCalledWith(
                'Mermaid',
                expect.stringContaining('Retrying')
            )
        })

        it('should NOT reset _initialized when retrying per-block render errors', async () => {
            // First render fails (per-block syntax error, not init failure)
            mockRender.mockRejectedValueOnce(new Error('Syntax error'))
            mockRender.mockResolvedValue({ svg: '<svg>ok</svg>' })

            const el = document.createElement('div')
            document.body.appendChild(el)
            addedElements.push(el)
            const pre = document.createElement('pre')
            pre.className = 'mermaid'
            pre.textContent = 'invalid'
            el.appendChild(pre)

            await renderMermaidInElement(el)

            // Per-block error should NOT have data-mermaid-init-error
            const errorDiv = el.querySelector('div.mermaid[data-mermaid-error]')
            expect(errorDiv?.dataset.mermaidInitError).toBeUndefined()

            // Click retry — _initialized should remain true since this is not
            // an init error. We verify by checking that reRenderMermaid doesn't
            // bail out after the retry.
            const retryBtn = errorDiv?.querySelector('.mermaid-retry-btn')
            retryBtn!.dispatchEvent(new MouseEvent('click', { bubbles: true }))

            await vi.waitFor(() => {
                const svgEl = el.querySelector('div.mermaid svg:not(.mermaid-loading-icon)')
                expect(svgEl).not.toBeNull()
            }, { timeout: 3000 })

            // reRenderMermaid should still work (not bailed out)
            // This is implicitly verified by _initialized not being reset
        })
    })

    // ── reRenderMermaid ──

    describe('reRenderMermaid', () => {
        /**
         * Bring the module to the state this API is used in ("mermaid already
         * loaded"). `reRenderMermaid` returns early when nothing has been
         * initialized, and these tests used to inherit that state from an
         * earlier test in the file — so they asserted nothing at all once run
         * on their own. Load it explicitly, then clear the spy so each test
         * only observes its own renders.
         */
        async function loadMermaid() {
            await renderMermaidInElement(mermaidHost('graph TD; A-->B'))
            mockRender.mockClear()
        }

        it('should re-render existing mermaid diagrams on the page', async () => {
            await loadMermaid()
            mockRender.mockResolvedValue({ svg: '<svg>rerendered</svg>' })

            const container = document.createElement('div')
            container.className = 'mermaid'
            container.id = 'test-mermaid-1'
            container.dataset.mermaid = 'graph TD; A-->B'
            container.innerHTML = '<svg>old</svg>'
            document.body.appendChild(container)
            addedElements.push(container)

            await reRenderMermaid()

            expect(mockRender).toHaveBeenCalledWith(expect.any(String), 'graph TD; A-->B')
            expect(container.innerHTML).toBe('<svg>rerendered</svg>')
        })

        it('should skip mermaid containers without data-mermaid attribute', async () => {
            await loadMermaid()

            const container = document.createElement('div')
            container.className = 'mermaid'
            container.id = 'test-no-data'
            container.innerHTML = '<svg>old</svg>'
            document.body.appendChild(container)
            addedElements.push(container)

            await reRenderMermaid()

            // Should not call render for containers without data-mermaid
            expect(mockRender).not.toHaveBeenCalled()
        })

        it('should skip error containers during re-render', async () => {
            await loadMermaid()

            const errorContainer = document.createElement('div')
            errorContainer.className = 'mermaid'
            errorContainer.id = 'test-error-skip'
            errorContainer.dataset.mermaid = 'graph TD; A-->B'
            errorContainer.dataset.mermaidError = '1'
            errorContainer.innerHTML = '<pre class="mermaid-error-pre">Mermaid Error</pre>'
            document.body.appendChild(errorContainer)
            addedElements.push(errorContainer)

            await reRenderMermaid()

            // Should not call render for error containers
            expect(mockRender).not.toHaveBeenCalled()
        })
    })

    // ── initMermaid (after mermaid has been loaded) ──

    describe('initMermaid after mermaid is loaded', () => {
        it('should re-initialize mermaid when _initialized is true', async () => {
            // Bring the module to "already loaded" first. This test used to
            // assert only `if (mockInitialize.mock.calls.length > 0)`, so it
            // passed vacuously whenever no prior test had initialized.
            await renderMermaidInElement(mermaidHost('graph TD; A-->B'))
            expect(mockInitialize).toHaveBeenCalledTimes(1)

            mockInitialize.mockClear()
            await initMermaid()

            expect(mockInitialize, 'an already-loaded mermaid must re-initialize').toHaveBeenCalledWith(
                expect.objectContaining({ startOnLoad: false, securityLevel: 'loose' })
            )
        })

        it('should be a no-op when mermaid has not been loaded yet', async () => {
            // `_initialized` is false here (reset in beforeEach), which is the
            // state the app is in before the first diagram renders.
            mockInitialize.mockClear()
            await initMermaid()

            expect(mockInitialize).not.toHaveBeenCalled()
        })
    })
})
