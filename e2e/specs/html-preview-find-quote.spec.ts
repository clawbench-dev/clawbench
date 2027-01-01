import { test, expect, type Page } from '../fixtures'
import { FileManagerPage } from '../pages/file-manager.page'
import { NavigationPage } from '../pages/navigation.page'

/**
 * Rendered HTML preview: in-document find (Ctrl+F) and text-selection quoting.
 *
 * The preview is a same-origin sandboxed iframe holding its own document, which
 * makes both features non-obvious:
 *
 *   - the host document's `selectionchange` never fires for a selection inside
 *     the frame, so the shared quote bar needs a bridge attached to the FRAME's
 *     document (utils/iframeSelectionQuote.ts);
 *   - the host's TreeWalker cannot reach the frame's text nodes and a host
 *     Range cannot wrap them, so find has to run inside that document
 *     (PreviewSearchBar's `iframe` prop + utils/documentSearch.ts).
 *
 * Both are asserted end-to-end here because neither is visible to the unit
 * suites in the form the user experiences it (real iframe navigation, real
 * keyboard shortcut routing through App.vue).
 */
const HTML_FILE = 'e2e-html-preview.html'
const HTML_BODY = 'clawbench preview needle alpha needle beta'

test.describe('HTML preview: find and quote', () => {
  let fm: FileManagerPage
  let nav: NavigationPage

  test.beforeEach(async ({ page }) => {
    fm = new FileManagerPage(page)
    nav = new NavigationPage(page)

    const fs = await import('node:fs')
    const path = await import('node:path')
    fs.writeFileSync(
      path.join(process.cwd(), HTML_FILE),
      // The target paragraph sits WELL below the fold. That matters for the
      // quote-bar position assertion: with the text near the top, the bar's
      // pinned-top fallback and its correct floating position would be
      // indistinguishable (the defect would pass).
      `<!doctype html><html><head><title>preview</title></head><body>
         <div style="height:900px">spacer</div>
         <h1>${HTML_BODY}</h1>
         <p id="second">another needle here</p>
       </body></html>`,
    )

    await nav.switchToFileManager()
    await fm.waitForContent(15000)
    // The listing was fetched when the page loaded (before this file existed),
    // so refresh before looking for it. The toolbar refresh button carries the
    // localized "Refresh" title (nav.refresh).
    await page.locator('.toolbar-btn[title="Refresh"], .toolbar-btn[title="刷新"]').first().click()
    await expect(fm.getFileItem(HTML_FILE)).toBeVisible({ timeout: 15000 })
  })

  test.afterEach(async () => {
    const fs = await import('node:fs')
    const path = await import('node:path')
    fs.rmSync(path.join(process.cwd(), HTML_FILE), { force: true })
  })

  /** Open the seeded HTML file and wait for the previewed document to load. */
  async function openHtmlPreview(page: Page) {
    await fm.openFile(HTML_FILE)
    await expect(page.locator('.file-overlay')).toBeVisible({ timeout: 10000 })

    const frame = page.frameLocator('iframe.html-preview-iframe')
    await expect(frame.locator('h1')).toContainText('clawbench preview', { timeout: 15000 })
    // Wait for the DOCUMENT to finish loading, not just for the <h1> to exist.
    // The pane is measured and sized while the document is still loading, and a
    // selection made in that window is measured against a frame that has not
    // been laid out yet — the bar then falls back to its pinned top position,
    // far from the text (the flake this spec used to hit on CI).
    await expect
      .poll(() => frame.locator('html').evaluate((el) => el.ownerDocument.readyState), { timeout: 15000 })
      .toBe('complete')
    return frame
  }

  test('Ctrl+F opens the inline find bar and highlights matches inside the preview document', async ({ page }) => {
    const frame = await openHtmlPreview(page)

    // Focus the left pane so App routes Ctrl+F to the file view rather than the
    // chat pane (wide-screen layout is focus-aware).
    await page.locator('iframe.html-preview-iframe').click()
    await page.keyboard.press('Control+f')

    const bar = page.locator('.search-bar.is-open')
    await expect(bar).toBeVisible({ timeout: 5000 })

    await bar.locator('input[name=search]').fill('needle')

    // The counter proves the walk ran over the FRAME's document (the host has
    // no such text), and the marks prove the wrapping landed there.
    await expect(bar.locator('.cm-search-match-info')).toHaveText('1/3', { timeout: 5000 })
    await expect(frame.locator('mark.md-search-match')).toHaveCount(3)

    // Navigating moves the active match: the second mark becomes active.
    await bar.locator('button[name=next]').click()
    await expect(bar.locator('.cm-search-match-info')).toHaveText('2/3')

    // Closing removes every mark and restores the document text.
    await bar.locator('button[name=close]').click()
    await expect(page.locator('.search-bar.is-open')).toHaveCount(0)
    await expect(frame.locator('mark.md-search-match')).toHaveCount(0)
    await expect(frame.locator('h1')).toContainText(HTML_BODY)
  })

  test('selecting text inside the preview floats the bar next to the selection', async ({ page }) => {
    const frame = await openHtmlPreview(page)

    // A real selection inside the frame's document — this is what the bridge
    // listens for; the host never sees it.
    const heading = frame.locator('h1')
    // Bring it into view first: `selectText` alone does not reliably scroll a
    // frame's document, and the position assertion below needs the text on
    // screen. (Playwright's toBeInViewport does not evaluate inside frames.)
    await heading.scrollIntoViewIfNeeded()
    await heading.selectText()

    const quoteBar = page.locator('.quote-question-bar')
    await expect(quoteBar).toBeVisible({ timeout: 5000 })

    // The bar must float at the selection, NOT at its pinned top position.
    // The selection rect is reported by the FRAME's viewport, so this is the
    // assertion that catches a missing frame→host coordinate mapping (the
    // reported defect: the menu appeared at the top of the page).
    const headingBox = await heading.boundingBox()
    const barBox = await quoteBar.boundingBox()
    expect(headingBox).not.toBeNull()
    expect(barBox).not.toBeNull()
    const headingCenterY = headingBox!.y + headingBox!.height / 2
    const barCenterY = barBox!.y + barBox!.height / 2
    // Within a couple of line heights of the text it belongs to.
    expect(Math.abs(barCenterY - headingCenterY)).toBeLessThan(80)
    // ...and NOT at the pinned-top position. Without the frame→host mapping the
    // bar sits near the viewport top, which this catches even though the
    // distance check above could pass for a selection near the top.
    expect(barBox!.y).toBeGreaterThan(headingBox!.y - 100)

    // The bar carries the selected text (the collapsed toolbar has no preview,
    // so assert on the staged quote through the expanded view).
    await quoteBar.locator('.quote-bar-action').filter({ hasText: /引用|Quote/ }).click()
    await expect(quoteBar).toBeVisible()

    // The card lands in the chat input as a quote referencing the HTML file.
    const quoteCard = page.locator('.chat-file-attachment.attachment-quote').first()
    await expect(quoteCard).toBeVisible({ timeout: 5000 })
    await expect(quoteCard).toContainText(HTML_FILE)
  })

  /**
   * Inspect mode: hover outlines the element inside the previewed document,
   * clicking opens the shared quote bar with an identity line, and 引用 stages
   * the element (not a text range) into the chat input.
   *
   * The box and label live in the FRAME's document — that is what makes them
   * follow the pointer without any coordinate mapping — so the assertions read
   * them through the frame locator. The bar is the host's normal quote bar, so
   * its identity line and actions are asserted in the host.
   */
  test('inspect mode outlines an element and quotes it', async ({ page }) => {
    const frame = await openHtmlPreview(page)

    // The header folds its tail into the More menu on a narrow window; the
    // toggle is late in the row, so both shapes must be handled.
    // ActionBar keeps folded buttons in the DOM (hidden), so visibility — not
    // presence — decides which shape is on screen.
    const inspectBtn = page.locator('[data-toolbar-id="inspectHtml"]:visible')
    if (await inspectBtn.count()) {
      await inspectBtn.first().click()
    } else {
      await page.locator('.file-header-bar [data-ab-more]').click()
      await page.locator('.ab-menu-item').filter({ hasText: /检查元素|Inspect element/ }).click()
    }

    const heading = frame.locator('h1')
    await heading.scrollIntoViewIfNeeded()
    await heading.hover()

    const box = frame.locator('[data-clawbench-inspect-box]')
    await expect(box).toBeVisible({ timeout: 5000 })
    await expect(frame.locator('[data-clawbench-inspect-label]')).toContainText('h1')

    // Clicking the element must not navigate/activate the page — it only locks
    // the selection and opens the bar.
    await heading.click()

    const quoteBar = page.locator('.quote-question-bar')
    await expect(quoteBar).toBeVisible({ timeout: 5000 })
    await expect(quoteBar.locator('.qq-context')).toContainText('h1')

    // The bar floats next to the element it belongs to, not at the pinned top.
    const headingBox = await heading.boundingBox()
    const barBox = await quoteBar.boundingBox()
    expect(headingBox).not.toBeNull()
    expect(barBox).not.toBeNull()
    expect(Math.abs((barBox!.y + barBox!.height / 2) - (headingBox!.y + headingBox!.height / 2))).toBeLessThan(120)

    // 选父级 climbs one level; the identity line follows, so the user can see
    // what the next 引用 will be about.
    await quoteBar.locator('.quote-bar-action').filter({ hasText: /选父级|Select parent/ }).click()
    await expect(quoteBar.locator('.qq-context')).toContainText('body')

    // Quote it: the element payload lands in the chat input as a quote card.
    await quoteBar.locator('.quote-bar-action').filter({ hasText: /引用|Quote/ }).click()
    const quoteCard = page.locator('.chat-file-attachment.attachment-quote').first()
    await expect(quoteCard).toBeVisible({ timeout: 5000 })
    await expect(quoteCard).toContainText(HTML_FILE)

    // The mode ended with the quote: no stray outline left in the preview.
    await expect(frame.locator('[data-clawbench-inspect-box]')).toHaveCount(0)
  })

  /**
   * The bar's position is expressed in HOST viewport coordinates, so a scroll
   * inside the PREVIEWED document moves the selected text out from under it.
   * The host document never sees that scroll (different document), so nothing
   * dismissed or re-placed the bar and it stayed where the text used to be —
   * measured: a 411px scroll of the preview left the bar 475px away from its
   * own text. That is also the shape of the intermittent CI failure this spec
   * kept hitting (475), so this pins the fix.
   */
  test('the bar follows the text when the previewed document scrolls', async ({ page }) => {
    const frame = await openHtmlPreview(page)
    const heading = frame.locator('h1')
    await heading.scrollIntoViewIfNeeded()
    await heading.selectText()

    const quoteBar = page.locator('.quote-question-bar')
    await expect(quoteBar).toBeVisible({ timeout: 5000 })
    const before = await heading.boundingBox()

    // Scroll the frame's document: the heading (and the selection on it) moves,
    // the bar must move with it. The document is already scrolled to its bottom
    // by `scrollIntoViewIfNeeded`, so the scroll has to go UP; 120px keeps the
    // heading on screen while still moving it by more than the tolerance below.
    await frame.locator('body').evaluate(() => window.scrollBy(0, -120))
    await expect
      .poll(async () => (await heading.boundingBox())?.y ?? -1, { timeout: 5000 })
      .toBeGreaterThan(before!.y + 100)

    await expect
      .poll(async () => {
        const h = await heading.boundingBox()
        const b = await quoteBar.boundingBox()
        if (!h || !b) return Number.POSITIVE_INFINITY
        return Math.abs(b.y + b.height / 2 - (h.y + h.height / 2))
      }, { timeout: 5000 })
      .toBeLessThan(80)
  })
})

/**
 * Refresh must re-run the previewed DOCUMENT, not just re-fetch the file.
 *
 * The preview renders from its URL, and the `?t=` cache-buster was derived from
 * the file's content alone. Clicking refresh while the bytes were unchanged
 * therefore produced an identical URL — no navigation, no repaint — and the
 * button looked dead. That is exactly the case it exists for: a page can change
 * appearance without its own source changing, because it references an external
 * stylesheet / script / image.
 *
 * Asserted on the iframe's `src`: it is the only observable that proves the
 * document was re-navigated rather than silently left alone (a visual assertion
 * would need the page to actually look different, which would not distinguish
 * "reloaded" from "already correct").
 */
test.describe('HTML preview: refresh', () => {
  test('refresh re-navigates the frame even when the file is unchanged', async ({ page }) => {
    const fm = new FileManagerPage(page)
    const nav = new NavigationPage(page)
    const fs = await import('node:fs')
    const path = await import('node:path')
    const file = 'e2e-html-refresh.html'
    fs.writeFileSync(
      path.join(process.cwd(), file),
      '<!doctype html><html><head><title>t</title></head><body><h1>static</h1></body></html>',
    )

    try {
      await nav.switchToFileManager()
      await fm.waitForContent(15000)
      await page.locator('.toolbar-btn[title="Refresh"], .toolbar-btn[title="刷新"]').first().click()
      await expect(fm.getFileItem(file)).toBeVisible({ timeout: 15000 })

      await fm.openFile(file)
      const iframe = page.locator('iframe.html-preview-iframe')
      await expect(page.frameLocator('iframe.html-preview-iframe').locator('h1'))
        .toHaveText('static', { timeout: 15000 })

      const before = await iframe.getAttribute('src')
      expect(before, 'the preview must load by URL, not srcdoc').toContain('?t=')

      // Nothing on disk changes between the two reads — that is the point.
      await page.locator('.header-actions button[title="Refresh"], .header-actions button[title="刷新"]')
        .first().click()

      await expect.poll(() => iframe.getAttribute('src'), { timeout: 10000 })
        .not.toBe(before)
      // Still the same document, just re-requested.
      expect(await iframe.getAttribute('src')).toContain(file)
    } finally {
      fs.rmSync(path.join(process.cwd(), file), { force: true })
    }
  })
})
