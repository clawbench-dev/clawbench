import { test, expect } from '../fixtures'
import type { Page } from '@playwright/test'

/**
 * Guard: the left panel's window controls live in a title bar of their own.
 *
 * They used to be overlaid on whatever header the current view drew — a
 * translucent 52dp strip pinned to the panel's right edge — so every header
 * row had to reserve that width with `padding-right`, and any header that
 * forgot (or sized itself differently) had its own buttons painted over, or
 * the cluster sat at a height that no longer matched the page.
 *
 * They now sit in `PanelTitleBar`: a narrow row above the panel body holding
 * the tab's glyph, its centred name and the two controls. Because it is a row
 * of its own (not an overlay) the panel's header below owns its whole width and
 * cannot be covered — whatever the page, drill-down pages included.
 *
 * HOW THIS CATCHES IT. Geometry, not hit-testing or pixels: an overlay always
 * resolves `elementsFromPoint` to itself whether the fix is present or not, and
 * a translucent tint barely moves the pixels. What is unambiguous is that
 * (a) the bar ends at or above the panel body's top edge, (b) both controls sit
 * inside the bar's box, and (c) no interactive control in the panel body
 * intersects the controls' box.
 */

const CONTROLS = '.panel-window-controls'
const TITLE_BAR = '.panel-title-bar'

interface TitleBarGeometry {
  barHeight: number
  headerHeight: number
  barBottom: number
  bodyTop: number
  controlsInside: boolean
  controlsWidth: number
  visibleHeaderGlyphs: number
  overlapping: string[]
}

async function titleBarGeometry(page: Page): Promise<TitleBarGeometry | null> {
  return page.evaluate(() => {
    const bar = document.querySelector('.panel-title-bar')
    const controls = document.querySelector('.panel-window-controls')
    const body = document.querySelector('.col-left-body')
    if (!bar || !controls || !body) return null

    // Resolve `--header-height` in the page's own units (it scales with the UI
    // scale), so the comparison holds at every scale.
    const probe = document.createElement('div')
    probe.style.cssText = 'position:absolute;visibility:hidden;height:var(--header-height)'
    document.body.appendChild(probe)
    const headerHeight = probe.getBoundingClientRect().height
    probe.remove()

    const b = bar.getBoundingClientRect()
    const c = controls.getBoundingClientRect()
    const bodyBox = body.getBoundingClientRect()

    const overlapping: string[] = []
    const controlsIn = (r: DOMRect) => {
      const inside = (x: number, y: number) => x > c.left && x < c.right && y > c.top && y < c.bottom
      const sides: string[] = []
      if (inside(r.right, r.top) && inside(r.right, r.bottom)) sides.push('right')
      if (inside(r.left, r.top) && inside(r.left, r.bottom)) sides.push('left')
      if (inside(r.left, r.top) && inside(r.right, r.top)) sides.push('top')
      if (inside(r.left, r.bottom) && inside(r.right, r.bottom)) sides.push('bottom')
      return sides
    }
    for (const el of Array.from(
      document.querySelectorAll('.col-left .tab-panel button, .col-left .tab-panel a, .col-left .tab-panel input, .col-left .tab-panel select, .col-left .tab-panel textarea'),
    )) {
      const r = el.getBoundingClientRect()
      if (r.width === 0 || r.height === 0) continue
      const sides = controlsIn(r)
      if (sides.length === 0) continue
      const control = el as HTMLElement
      const label = (control.getAttribute('title') || control.getAttribute('aria-label') || control.textContent || '')
        .trim()
        .slice(0, 24)
      overlapping.push(
        `${control.tagName.toLowerCase()}.${control.className} [${label}] ${sides.join('+')} side inside controls`,
      )
    }

    // The header row repeats the tab's glyph? On wide screens the title bar
    // above already carries it, so the copy inside the active panel must be
    // hidden by the global rule (`css/components.css`).
    const active = document.querySelector('.col-left .tab-panel-active')
    const visibleHeaderGlyphs = active
      ? Array.from(active.querySelectorAll('.panel-header-icon, .host-app-heading-icon')).filter((el) => {
          const cs = getComputedStyle(el)
          const r = el.getBoundingClientRect()
          return cs.display !== 'none' && cs.visibility !== 'hidden' && r.width > 0 && r.height > 0
        }).length
      : 0

    return {
      barHeight: b.height,
      headerHeight,
      barBottom: b.bottom,
      bodyTop: bodyBox.top,
      controlsInside:
        c.top >= b.top - 0.5 && c.bottom <= b.bottom + 0.5 && c.left >= b.left - 0.5 && c.right <= b.right + 0.5,
      controlsWidth: c.width,
      visibleHeaderGlyphs,
      overlapping: Array.from(new Set(overlapping)),
    }
  })
}

/**
 * The title bar must exist, own its row, and not overlap the panel below.
 *
 * Runs the same three assertions on every screen the spec opens, so a page
 * that replaces the header (a drill-down) cannot regress differently from the
 * list it was opened from.
 */
async function expectTitleBarOwnRow(page: Page, where: string): Promise<void> {
  await expect
    .poll(
      async () => {
        const g = await titleBarGeometry(page)
        return g ? g.controlsWidth : 0
      },
      { message: `${where}: the title bar never rendered its controls`, timeout: 10000 },
    )
    .toBeGreaterThan(0)

  const g = (await titleBarGeometry(page))!
  expect(g.controlsInside, `${where}: 两个窗口控制必须位于页签栏里面`).toBe(true)
  expect(
    g.overlapping,
    `${where}: 面板内容里这些控件伸进了窗口控制的位置（页签栏应当独占一行，不再盖在页面上）`,
  ).toEqual([])
  expect(
    g.barBottom,
    `${where}: 页签栏的下边必须在面板内容区之上（它是一条独立的行，不是浮层）`,
  ).toBeLessThanOrEqual(g.bodyTop + 1)
  expect(g.barHeight, `${where}: 页签栏要比面板页头矮一截`).toBeLessThan(g.headerHeight)
  expect(
    g.visibleHeaderGlyphs,
    `${where}: 宽屏下页签栏已经显示了页签图标，面板头里的副本必须隐藏（否则同一个图标出现两次）`,
  ).toBe(0)
}

async function openDockTab(page: Page, tab: string): Promise<void> {
  const button = page.locator(`.dock-btn[data-tab="${tab}"]`).filter({ visible: true }).first()
  await expect(button).toBeVisible({ timeout: 15000 })
  if (await button.evaluate(el => el.classList.contains('active'))) {
    const other = page.locator('.dock-btn[data-tab="browse"]').filter({ visible: true }).first()
    if (!(await other.evaluate(el => el.classList.contains('active')))) {
      await other.click()
      await page.waitForTimeout(150)
    }
  }
  await button.click()
  await page.waitForTimeout(400)
}

test.describe('the panel title bar is a row of its own', () => {
  test('every dock tab', async ({ page }) => {
    await expect(page.locator('.dock-btn[data-tab="browse"]').filter({ visible: true }).first()).toBeVisible({
      timeout: 15000,
    })
    const tabs = await page.evaluate(() =>
      Array.from(document.querySelectorAll('.dock-btn[data-tab]'))
        .filter(b => b.getBoundingClientRect().width > 0)
        .map(b => b.getAttribute('data-tab') as string),
    )
    expect(tabs.length, 'the wide dock should expose its tabs').toBeGreaterThan(5)
    // The workflow editor + list draw their own right-aligned buttons (Run /
    // Save / New flow): the exact shape that was once painted over by the
    // window-control cluster. Pin the tab so a future dock-layout change cannot
    // silently drop the coverage with the loop still "passing".
    expect(tabs, 'workflow must be covered by this guard').toContain('workflow')

    for (const tab of tabs) {
      await openDockTab(page, tab)
      // `openDockTab` must have EXPANDED the pane (a click on a non-active tab
      // expands explicitly). If it did not, the guard below would measure
      // nothing and pass vacuously — fail loudly instead.
      await expectTitleBarOwnRow(page, `页签 ${tab}`)
    }
  })

  test('the bar carries the active tab name and its controls', async ({ page }) => {
    await openDockTab(page, 'browse')
    const bar = page.locator(TITLE_BAR)
    await expect(bar).toBeVisible({ timeout: 10000 })
    await expect(page.locator(CONTROLS)).toBeVisible()
    const text = await page.locator('.panel-title-bar__title').innerText()
    expect(text.trim().length, 'the bar must name the tab the user is on').toBeGreaterThan(0)
  })

  test('narrow layout shows the header glyph instead of the title bar', async ({ page }) => {
    // 手机的窄屏布局没有页签栏（`PanelTitleBar` 只在宽屏渲染），所以页签图标
    // 必须由面板头自己显示 —— 这是那个页签在窄屏上唯一的身份标记。
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(page.locator('.main-content')).not.toHaveClass(/wide-screen/)
    const button = page.locator('.bottom-dock-wrapper .dock-btn[data-tab="browse"]').filter({ visible: true }).first()
    await expect(button).toBeVisible({ timeout: 15000 })
    await button.click()
    await page.waitForTimeout(500)

    await expect(page.locator('.panel-title-bar')).toHaveCount(0)
    const glyph = page.locator('.col-left .tab-panel-active .panel-header-icon').filter({ visible: true }).first()
    await expect(glyph).toBeVisible({ timeout: 10000 })
    const display = await glyph.evaluate((el) => getComputedStyle(el).display)
    expect(display, '窄屏下面板头里的页签图标必须显示出来').not.toBe('none')
  })

  test('workflow canvas and list headers', async ({ page }) => {
    // Stub the workflow API so both headers render without a backend: the list
    // needs one card, the canvas needs one workflow to open.
    const graph = {
      version: 1,
      nodes: [
        {
          id: 'n1',
          type: 'agent',
          name: '执行',
          x: 120,
          y: 120,
          agentId: '',
          prompt: 'do it',
          confirm: { enabled: false, rejectTo: '', maxReworks: 2 },
        },
      ],
      edges: [],
    }
    await page.route('**/api/workflow**', (route) => {
      const path = new URL(route.request().url()).pathname
      const json = (body: unknown) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
      if (path === '/api/workflows') {
        return json({ workflows: [{ id: 'wf-e2e', name: 'E2E 流程', description: '', nodeCount: 1, edgeCount: 0, agents: [], updatedAt: '2026-12-09T09:00:00Z' }] })
      }
      if (path === '/api/workflows/wf-e2e') return json({ id: 'wf-e2e', name: 'E2E 流程', description: '', nodeCount: 1, edgeCount: 0, agents: [], updatedAt: '2026-12-09T09:00:00Z', graph })
      if (path === '/api/workflow-runs') return json({ runs: [] })
      return json({})
    })

    await openDockTab(page, 'workflow')
    await expect(page.locator('.wf-list-header')).toBeVisible({ timeout: 10000 })
    await expectTitleBarOwnRow(page, '工作流列表头')

    await page.locator('.workflow-card').first().click()
    await expect(page.locator('.wf-canvas-header')).toBeVisible({ timeout: 10000 })
    // The actual defect that stopped the P1 E2E: Run sat under the cluster and
    // the click landed on "Minimize panel".
    const run = page.locator('[data-action="workflow-run"]')
    await expect(run).toBeVisible()
    await run.click({ trial: true })
    await expectTitleBarOwnRow(page, '工作流画布头')
  })

  test('forge issue/PR drill-down header', async ({ page }) => {
    // Stub the forge API: the e2e project has no real binding, and the panel
    // only needs a bound repo plus one item to render its drill-down header.
    const binding = { platform: 'gitlab', host: 'gitlab.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    const item = {
      platform: 'gitlab',
      host: 'gitlab.com',
      owner: 'acme',
      repo: 'widgets',
      type: 'pr',
      number: 681,
      title: 'fix: forge header layout',
      body: 'Some body text.',
      state: 'open',
      author: 'taka',
      commentCount: 0,
      url: 'https://gitlab.com/acme/widgets/-/merge_requests/681',
      createdAt: '2026-11-17T09:00:00Z',
      updatedAt: '2026-11-17T10:00:00Z',
      slug: 'acme/widgets',
    }
    await page.route('**/api/forge/**', (route) => {
      const path = new URL(route.request().url()).pathname
      const json = (body: unknown) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) })
      if (path === '/api/forge/binding') return json({ binding })
      if (path === '/api/forge/unread') return json({ count: 0, items: [] })
      if (path === '/api/forge/unread-items') return json({ count: 0, items: [] })
      if (path === '/api/forge/items') return json({ items: [item], hasMore: false, nextPage: 1, binding })
      if (path === '/api/forge/item') return json({ item, binding })
      if (path === '/api/forge/comments') return json({ comments: [], hasMore: false, nextPage: 1 })
      if (path === '/api/forge/item-pipelines') return json({ pipelines: [], hasMore: false, nextPage: 1, binding })
      if (path === '/api/forge/read') return json({ count: 0 })
      return json({})
    })

    await openDockTab(page, 'forge')
    await page.evaluate(() => {
      window.dispatchEvent(
        new CustomEvent('clawbench-open-forge', {
          detail: { target: { type: 'pr', number: 681, runId: 0, itemKey: 'pr/681' } },
        }),
      )
    })
    await expect(page.locator('.forge-detail-header')).toBeVisible({ timeout: 10000 })
    await expectTitleBarOwnRow(page, 'GitLab 下钻页')
  })

  test('git commit drill-down header', async ({ page }) => {
    await openDockTab(page, 'history')
    // Pick a real commit, not the working-tree pseudo row: on a checkout with
    // uncommitted changes that row comes first (it renders no `.git-commit-sha`)
    // and clicking it opens the file list instead of a commit detail — the
    // detail header then never renders and the test failed for a reason that
    // has nothing to do with what it guards.
    const row = page.locator('.drilldown-item:has(.git-commit-sha)').filter({ visible: true }).first()
    await expect(row).toBeVisible({ timeout: 15000 })
    await row.click()
    // The commit detail replaces the commit-list header with the files pane's
    // `.drilldown-header` (the diff pane's own one stays in the DOM but hidden
    // until a file is picked, so a bare class locator matches two elements).
    await expect(page.locator('.ghs-files .drilldown-header')).toBeVisible({ timeout: 10000 })
    await expectTitleBarOwnRow(page, 'Git 提交详情')
  })
})
