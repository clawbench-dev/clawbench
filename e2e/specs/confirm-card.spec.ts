import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'
import { ConfirmCardPage } from '../pages/confirm-card.page'
import { restoreNonBlockingMode } from '../helpers/agent-mode'
import type { Page } from '@playwright/test'

/**
 * E2E for the confirm card dialog itself — the surface that replaced the old
 * inline permission block. `acp-permission.spec.ts` covers the permission flow
 * (card appears, allow continues the turn); this file covers the two remaining
 * ways the dialog can be driven:
 *
 * 1. "Later" dismisses the dialog WITHOUT answering: the card stays pending
 *    (a chip reports how many cards wait), and the chip brings it back so it
 *    can still be answered afterwards. Closing is not refusing.
 * 2. "Deny" answers the card with the agent's reject option id verbatim.
 *
 * acp-mock turns a permission request into: Allow Once (allow_once), Allow
 * Always (allow_always), Deny (reject_once); it treats whichever option comes
 * back as an ordinary outcome and finishes its turn either way — so "deny"
 * cannot be asserted as a failed reply, only as the reject option reaching the
 * agent and the turn ending cleanly.
 *
 * SERIAL: the whole run shares one acp-mock subprocess and one session, and
 * this spec switches it into a permission-blocking mode.
 */
test.describe.serial('confirm card dialog', () => {
  test.setTimeout(120000)

  // This spec leaves the shared session in Code mode, where the mock blocks on
  // a permission request. Restore the non-blocking mode for later specs.
  test.afterAll(async () => {
    await restoreNonBlockingMode()
  })

  /** Warm up the ACP connection, switch to Code mode and wait for the card. */
  async function triggerPermissionCard(page: Page) {
    const chat = new ChatPage(page)
    const confirm = new ConfirmCardPage(page)

    // Cancel whatever a previous test parked and go back to the mode where the
    // mock does not ask for permission.
    await restoreNonBlockingMode()
    await page.reload()
    await page.waitForLoadState('domcontentloaded')
    await expect(chat.textarea).toBeVisible({ timeout: 10000 })

    // Warm up the ACP connection (default mode is bypass-permissions)
    await chat.sendAndAwaitACPReply('hi')
    await chat.waitForACPModeState()
    await chat.openModeMenu()
    await chat.selectMode('Code')
    await expect(chat.sessionSettingDrawer).not.toBeVisible({ timeout: 5000 })

    const countBefore = await chat.sendMessage('write a file')
    await chat.waitForReply(30000, countBefore)
    await confirm.waitForCard(15000)
    return { chat, confirm }
  }

  test('"Later" dismisses the dialog but keeps the card answerable behind a chip', async ({ page }) => {
    const { confirm } = await triggerPermissionCard(page)

    // Dismiss: the dialog hides (it is only v-show'n off) and the chip appears,
    // because the card is still waiting in the server's registry.
    await confirm.laterButton.click()
    await expect(confirm.card).toBeHidden({ timeout: 5000 })
    await expect(confirm.chip).toBeVisible({ timeout: 5000 })

    // The chip reopens the very same card.
    await confirm.chip.click()
    await confirm.waitForCard(5000)
    await expect(confirm.option('Allow Once')).toBeVisible()

    // Dismissing was not an answer, so the card can still be answered: a card
    // that had been settled by the dismissal would come back 409 here.
    const answer = await confirm.choose('Allow Once')
    expect(answer.status).toBe(200)
    expect(answer.body.answers).toEqual([{ id: 'decision', selected: ['allow_once'] }])

    // Settled now: dialog closed and no chip left (a still-pending card would
    // show the chip again).
    await expect(confirm.card).toBeHidden({ timeout: 5000 })
    await expect(confirm.chip).toHaveCount(0)
  })

  test('"Deny" answers the card with the reject option and the turn ends cleanly', async ({ page }) => {
    const { chat, confirm } = await triggerPermissionCard(page)

    // "Deny" is the agent's own reject option (reject_once) — its id goes back
    // to the agent unchanged, the same way the ACP outcome would.
    const answer = await confirm.choose('Deny')
    expect(answer.status).toBe(200)
    expect(answer.body.answers).toEqual([{ id: 'decision', selected: ['reject_once'] }])

    await expect(confirm.card).toBeHidden({ timeout: 5000 })
    await expect(confirm.chip).toHaveCount(0)

    // The mock finishes its turn after any outcome, so the turn must end with
    // the agent's reply and the send button back.
    await expect(chat.sendButton).toBeVisible({ timeout: 30000 })
  })
})
