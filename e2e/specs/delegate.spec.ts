import type { Locator } from '@playwright/test'
import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'
import { NavigationPage } from '../pages/navigation.page'
import { waitPastTouchGuard } from '../helpers/group'

test('standby breathes across the whole session row without moving its contents', async ({ page }, testInfo) => {
  const chat = new ChatPage(page)
  await page.emulateMedia({ reducedMotion: 'no-preference' })
  // Keep one lead idle with an open batch for an entire animation cycle.
  const lead = {
    id: 'standby-test', title: 'Check the release', agentId: 'acp-mock', backend: 'acp-mock',
    model: 'mock-pro', delegateGroup: 'Review', delegateStandby: true, updatedAt: new Date().toISOString(),
  }
  await page.route(/\/api\/ai\/sessions(?:\?.*)?$/, route => route.fulfill({ json: {
    sessions: [lead, { ...lead, id: 'paused-test', title: 'Review the changes', delegatePaused: true, delegateStandby: false }],
    hasMore: false, totalCount: 2,
  } }))
  const drawer = page.locator('.session-drawer-sheet:visible')
  const row = drawer.locator('[data-session-id="standby-test"]')
  const frame = row.locator(':scope > .delegate-standby-frame')
  const navigation = new NavigationPage(page)
  for (const width of [1280, 390]) {
    await page.setViewportSize({ width, height: 800 })
    await navigation.switchToChat()
    await chat.openSessionList()
    await expect(frame).toBeVisible()
    await expect(row.locator('.delegate-light, .session-running-line')).toHaveCount(0)
    await expect(drawer.locator('[data-session-id="paused-test"] .delegate-standby-frame')).toHaveCount(0)
    await expect(frame).toHaveCSS('pointer-events', 'none')
    const samples = await frame.evaluate(el => {
      const animation = el.getAnimations()[0]
      const duration = Number(animation.effect!.getTiming().duration)
      animation.pause()
      const parent = el.parentElement!
      const button = parent.querySelector('.session-more-btn')!
      return [0, duration / 2].map(time => {
        animation.currentTime = time
        const box = el.getBoundingClientRect()
        const outer = parent.getBoundingClientRect()
        const menu = button.getBoundingClientRect()
        return {
          opacity: Number(getComputedStyle(el).opacity),
          gap: Math.max(...(['top', 'left', 'bottom', 'right'] as const).map(side => Math.abs(box[side] - outer[side]))),
          menu: [menu.left, menu.top],
        }
      })
    })
    expect(samples[0].gap).toBeLessThanOrEqual(2)
    expect(samples[1].gap).toBeLessThanOrEqual(2)
    expect(samples[1].opacity - samples[0].opacity).toBeGreaterThan(0.4)
    expect(samples[1].menu).toEqual(samples[0].menu)
    await row.locator('.session-more-btn').click({ trial: true })
    const path = testInfo.outputPath(`standby-${width}.png`)
    await drawer.screenshot({ path })
    await testInfo.attach(`standby-${width}`, { path, contentType: 'image/png' })
    if (width === 1280) {
      await drawer.locator('.bs-header .modal-close-btn').click()
      await expect(drawer).toBeHidden()
    }
  }
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await expect(frame).toHaveCSS('animation-name', 'none')
  await expect(frame).toBeVisible()
})

async function expectAlignedFields(editor: Locator) {
  const rows = editor.locator('.delegate-agent-fields')
  await expect(rows).toHaveCount(2) // Lead and the new member.
  for (const row of await rows.all()) {
    const [agent, model] = await row.evaluate(el =>
      ['button.menu-select', '.delegate-model button'].map(selector => {
        const control = el.querySelector(selector)!
        const { top, bottom, left, right } = control.getBoundingClientRect()
        const { backgroundColor, borderRadius } = getComputedStyle(control)
        return { top, bottom, left, right, backgroundColor, borderRadius }
      }))
    expect(agent.bottom).toBeGreaterThan(agent.top)
    expect(agent.right).toBeLessThanOrEqual(model.left)
    expect(Math.abs(agent.top - model.top)).toBeLessThanOrEqual(1)
    expect(Math.abs(agent.bottom - model.bottom)).toBeLessThanOrEqual(1)
    expect(agent.backgroundColor).toBe(model.backgroundColor)
    expect(agent.borderRadius).toBe(model.borderRadius)
  }
}

test('delegate settings keep lead rules separate from the member brief, model and approval', async ({ page }) => {
  const chat = new ChatPage(page)
  const navigation = new NavigationPage(page)
  await page.setViewportSize({ width: 390, height: 844 })
  await navigation.switchToChat()
  await chat.openSessionList()
  await page.locator('.session-drawer-sheet [data-action="create"]').click()
  await page.locator('.agent-mode-slot [data-mode="delegate"]').click()
  await waitPastTouchGuard(page)
  const icon = page.locator('.bs-panel:has(.delegate-picker) .bs-header > svg.bs-header-icon.lucide-network')
  await expect(icon).toBeVisible()
  await expect(icon.locator('path[d]').first()).toBeAttached()
  await page.locator('.delegate-picker > .new-group').click()
  const editor = page.locator('.delegate-editor')
  const title = `Test delegation ${Date.now()}`
  await editor.locator('.delegate-field input').first().fill(title)
  const rules = editor.locator('.delegate-rules textarea')
  const policy = 'Assign verification to a different agent.\nReport only after it passes.'
  await expect(rules).toHaveValue('')
  await expect(rules).toHaveCSS('resize', 'none')
  await rules.fill('Separate implementation and verification.\n'.repeat(100))
  await editor.locator('.delegate-section button').first().click()
  await expectAlignedFields(editor)
  const member = editor.locator('.delegate-member')
  const brief = member.locator('.delegate-brief textarea')
  await expect(brief).toHaveValue('')
  const height = () => brief.evaluate((el: HTMLTextAreaElement) => el.offsetHeight)
  const rulesHeight = () => rules.evaluate((el: HTMLTextAreaElement) => el.offsetHeight)
  const initialHeight = await height()
  const dp = await page.evaluate(() => parseFloat(getComputedStyle(document.documentElement).fontSize) / 15)
  expect(Math.abs(initialHeight - 44 * dp)).toBeLessThanOrEqual(1)
  await expect(brief).toHaveCSS('resize', 'none')
  await brief.fill('Line one\nLine two\nLine three\nLine four')
  await expect.poll(height).toBeGreaterThan(initialHeight)
  const long = 'Review changes\n'.repeat(1000)
  await brief.fill(long)
  await expect(brief).toHaveValue(long)
  await expect(brief).toHaveCSS('overflow-y', 'auto')
  await expect.poll(() => brief.evaluate(el => {
    const css = getComputedStyle(el)
    return (el.clientHeight - parseFloat(css.paddingTop) - parseFloat(css.paddingBottom)) / parseFloat(css.lineHeight)
  })).toBeCloseTo(6, 0)
  const cappedHeight = await height()
  await expect.poll(rulesHeight).toBe(cappedHeight)
  await expect(rules).toHaveCSS('overflow-y', 'auto')
  expect(await rules.evaluate(el => el.scrollHeight > el.clientHeight)).toBe(true)

  // Edit in the middle of the scrolled text, away from both ends.
  const scroll = await brief.evaluate((el: HTMLTextAreaElement) => {
    const middle = el.value.length / 2
    el.setSelectionRange(middle, middle)
    el.scrollTop = (el.scrollHeight - el.clientHeight) / 2
    return el.scrollTop
  })
  expect(scroll).toBeGreaterThan(0)
  await brief.press('x')
  const after = await brief.evaluate((el: HTMLTextAreaElement) => ({ caret: el.selectionStart, scroll: el.scrollTop }))
  expect(after.caret).toBe(long.length / 2 + 1)
  expect(Math.abs(after.scroll - scroll)).toBeLessThan(cappedHeight / 2)

  await page.setViewportSize({ width: 390, height: 360 })
  await expect.poll(height).toBeLessThan(cappedHeight)
  expect(await height()).toBeGreaterThanOrEqual(initialHeight)
  await expect.poll(rulesHeight).toBe(await height())
  await page.setViewportSize({ width: 1280, height: 800 })
  await navigation.waitForLayoutSettled()
  await expectAlignedFields(editor)
  await expect.poll(height).toBe(cappedHeight)
  await rules.fill(policy)
  await expect.poll(rulesHeight).toBeLessThan(cappedHeight)
  await brief.fill('Verify the changes')
  await expect.poll(height).toBe(initialHeight)
  await expect(rules).toHaveValue(policy)
  await member.locator('.delegate-model button').click()
  const drawer = page.locator('.session-settings-sheet')
  await expect(drawer).toBeVisible()
  await waitPastTouchGuard(page)
  await drawer.locator('.model-item').filter({ hasText: 'Mock Fast' }).first().click()
  await drawer.locator('.model-tab').nth(2).click()
  const auto = drawer.locator('.auto-approve-toggle input')
  await expect(auto).toBeChecked()
  await drawer.locator('.auto-approve-toggle .toggle-slider').click()
  await expect(auto).not.toBeChecked()
  await drawer.locator('.bs-header .modal-close-btn').click()
  await expect(drawer).toBeHidden()
  const response = page.waitForResponse(r => r.url().endsWith('/api/delegate/groups') && r.request().method() === 'POST')
  await page.locator('.bs-panel').filter({ has: editor }).locator('.fbtn-primary').click()
  const result = await response
  expect(result.ok()).toBeTruthy()
  const group = await result.json()
  let leadId = ''
  try {
    expect(group.summaryLimit).toBe(300)
    expect(group.rules).toBe(policy)
    expect(group.members[0]).not.toHaveProperty('rules')
    expect(group.members[0]).toMatchObject({ model: 'mock-fast', autoApprove: false, brief: 'Verify the changes' })
    const source = page.locator('.delegate-pick-row').filter({ hasText: title })
    await source.locator('.copy-group').click()
    const copied = page.waitForResponse(r => r.url().endsWith(`/api/delegate/groups/${group.id}/copy`))
    await page.locator('.local-copy').click()
    const duplicate = await (await copied).json()
    try {
      expect(duplicate.rules).toBe(policy)
      expect(duplicate.members[0].id).not.toBe(group.members[0].id)
      await expect(source).toHaveCount(2)
      const sources = page.waitForResponse(r => r.url().endsWith('/api/delegate/groups/importable'))
      await page.locator('.import-groups').click()
      expect((await sources).ok()).toBeTruthy()
      await expect(page.locator('.import-item').filter({ hasText: title })).toHaveCount(0)
      await page.locator('.transfer-back').click()
    } finally {
      if (duplicate.id) await page.request.delete(`/api/delegate/groups/${duplicate.id}`)
    }
    const created = page.waitForResponse(r => r.url().endsWith('/api/delegate/sessions') && r.request().method() === 'POST')
    await page.locator('.delegate-pick-row .delegate-pick').filter({ has: page.getByText(title, { exact: true }) }).click()
    const lead = await (await created).json()
    leadId = lead.sessionId
    expect(leadId).toBeTruthy()
    expect(lead.title).not.toBe(title)
    const panel = page.locator('.delegate-panel')
    await expect(panel.locator('.delegate-title')).toHaveText(title)
    await panel.locator('.delegate-header').click()
    await expect(panel.locator('.delegate-summary')).toHaveText('Verify the changes')
    await page.setViewportSize({ width: 390, height: 844 })
    await navigation.switchToChat()
    await expect(panel.locator('.delegate-control')).toBeVisible()
    if (!await panel.locator('.delegate-roster').isVisible()) await panel.locator('.delegate-header').click()
    await panel.locator('.lucide-message-square-plus').click()
    await expect(panel.locator('.delegate-row')).toHaveCount(2)
    await panel.locator('.delegate-row').last().locator('.lucide-archive').click()
    await expect(panel.locator('.delegate-row')).toHaveCount(1)
    await panel.locator('.archive-toggle').click()
    await panel.locator('.lucide-archive-restore').click()
    await expect(panel.locator('.archive-toggle')).toHaveCount(0)
    await expect(panel.locator('.delegate-row')).toHaveCount(2)
    expect(await panel.evaluate(el => el.scrollWidth <= el.clientWidth)).toBe(true)
    for (const action of ['pause', 'resume']) {
      const updated = page.waitForResponse(r => r.url().endsWith(`/api/delegate/sessions/${leadId}/${action}`))
      await panel.locator('.delegate-control').click()
      expect(await (await updated).json()).toEqual({ paused: action === 'pause' })
      await expect(panel.locator('.delegate-metrics > svg')).toHaveCount(action === 'pause' ? 1 : 0)
    }
    await chat.openSessionList()
    const row = page.locator('.session-drawer-sheet:visible .session-row:visible').filter({ hasText: title })
    await expect(row.locator('.delegate-glyph')).toBeVisible()
    await expect(row.locator('.delegate-group')).toContainText(title)
  } finally {
    if (leadId) await page.request.delete(`/api/ai/session/archive?session_id=${leadId}&backend=acp-mock`)
    await page.request.delete(`/api/delegate/groups/${group.id}`)
  }
})
