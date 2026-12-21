import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'
import { ConfirmCardPage } from '../pages/confirm-card.page'
import { restoreNonBlockingMode } from '../helpers/agent-mode'
import type { Page } from '@playwright/test'

/**
 * E2E tests for the ACP permission approval flow.
 *
 * Uses acp-mock agent (real ACP stdio protocol) which:
 * - Requests permissions ONLY when NOT in bypass-permissions mode
 * - Default mode is "Bypass Permissions" (no permission requests)
 * - Switching to Code/Plan mode triggers permission_request on next Prompt
 * - Provides 3 permission options: Allow Once (allow_once), Allow Always
 *   (allow_always), Deny (reject_once)
 *
 * What the request turns into: the backend converts `session/request_permission`
 * into a `confirm` card registered in `internal/cardreq`
 * (`internal/ai/acp_client.go` → RequestPermission). It does NOT appear in the
 * message stream — the chat dialog overlay pops it
 * (`web/src/components/chat/CardDialogOverlay.vue`), and the user answers with
 * POST /api/cards/answer. Closing the dialog is not a refusal (the card stays
 * pending behind a chip); only answering / expiring / cancelling ends it.
 *
 * Key behaviors tested:
 * 1. The confirm dialog appears in non-bypass mode with the agent's options
 * 2. Answering "Allow Once" posts /api/cards/answer and the turn continues
 * 3. The dialog shows the command/file even when the request omits rawInput
 * 4. /api/cards/answer rejects a foreign session and a malformed body
 *
 * SERIAL: Tests must run serially because the ACP mock agent is a single
 * subprocess. Concurrent Prompt requests on the same agent process can
 * cause the JSON-RPC stream to become corrupted.
 */
test.describe.serial('ACP Permission Approval', () => {
  test.setTimeout(120000)

  let chat: ChatPage
  let confirm: ConfirmCardPage

  // This spec deliberately switches the shared agent/session into Code mode,
  // where the mock blocks on a permission request. Cancel any parked turn and
  // restore the non-blocking mode so later specs are not affected
  // (see helpers/agent-mode.ts).
  test.afterAll(async () => {
    await restoreNonBlockingMode()
  })

  test.beforeEach(async ({ page }) => {
    chat = new ChatPage(page)
    confirm = new ConfirmCardPage(page)
  })

  /**
   * Helper: warm up ACP connection (bypass mode by default), then switch
   * to Code mode so that subsequent messages trigger permission requests.
   */
  async function warmUpAndSwitchToCodeMode(page: Page) {
    // Start from the non-blocking mode. The run shares one session across
    // specs, so a previous spec may have left it in Code/Plan — in which case
    // the warm-up message would block on a permission request forever.
    // Reload so the frontend re-reads the persisted mode (it sends its own
    // `modeId` on every chat POST).
    await restoreNonBlockingMode()
    await page.reload()
    await page.waitForLoadState('domcontentloaded')
    await expect(chat.textarea).toBeVisible({ timeout: 10000 })

    // First message warms up ACP connection (default mode is bypass-permissions)
    await chat.sendAndAwaitACPReply('hi')

    // Wait for ACP mode state to be available, then switch to Code mode
    await chat.waitForACPModeState()
    await chat.openModeMenu()
    await chat.selectMode('Code')

    // Wait for drawer to close (mode selection auto-closes it)
    await expect(chat.sessionSettingDrawer).not.toBeVisible({ timeout: 5000 })
  }

  test('should show the permission confirm dialog in non-bypass mode', async ({ page }) => {
    await warmUpAndSwitchToCodeMode(page)

    // Send another message — acp-mock will request permission in Code mode
    const countBefore = await chat.sendMessage('write a file')
    await chat.waitForReply(30000, countBefore)

    // The request is a confirm card in a dialog, not a block in the message
    // stream: nothing permission-shaped is rendered inside the bubbles.
    await confirm.waitForCard(15000)

    // The card offers every option the agent sent (Allow Once / Allow Always /
    // Deny — the server only adds a deny of its own when the agent gave none).
    await expect(confirm.options.first()).toBeVisible()
    expect(await confirm.options.count()).toBeGreaterThanOrEqual(2)

    // "Allow Once" is there and carries the allowing colour (ConfirmCard's
    // optionClass marks allow_once / allow_always with fbtn-primary).
    const allowOnce = confirm.option('Allow Once')
    await expect(allowOnce).toBeVisible()
    await expect(allowOnce).toHaveClass(/fbtn-primary/)
  })

  test('should approve permission and continue', async ({ page }) => {
    await warmUpAndSwitchToCodeMode(page)

    // Send a message — acp-mock will request permission
    const countBefore = await chat.sendMessage('do something')
    await chat.waitForReply(30000, countBefore)

    await confirm.waitForCard(15000)

    // Answer "Allow Once": the dialog posts the chosen option id back as the
    // single "decision" answer of the card.
    const answer = await confirm.choose('Allow Once')
    expect(answer.status).toBe(200)
    expect(answer.body.sessionId).toBeTruthy()
    // Permission card ids start with "perm_" (then a short member hash and
    // the agent's tool call id — see ai.permissionCardID).
    expect(String(answer.body.cardId)).toMatch(/^perm_/)
    expect(answer.body.answers).toEqual([{ id: 'decision', selected: ['allow_once'] }])

    // The card is settled: the dialog is closed and no chip is left (a pending
    // card would show the chip when the dialog is dismissed).
    await expect(confirm.card).toBeHidden({ timeout: 5000 })
    await expect(confirm.chip).toHaveCount(0)

    // The permission was approved, so the agent continues and emits the reply
    // it only sends after the request resolves.
    await expect(page.locator('.chat-message.assistant').nth(countBefore)).toContainText(
      /mock ACP agent/i,
      { timeout: 30000 },
    )
    await expect(chat.sendButton).toBeVisible({ timeout: 30000 })
  })

  /**
   * Cursor omits rawInput from session/request_permission even though it sent
   * it on the preceding tool_call (it encodes the target only in the request's
   * title). The approval card must still show WHAT the agent wants to do, so
   * the server recovers the input from the cached tool_call. The mock
   * reproduces that framing when the prompt carries its marker.
   */
  test('approval card shows the command/file when the permission request omits rawInput', async ({ page }) => {
    // Run this turn in a FRESH session rather than the one the earlier tests in
    // this serial file share: each of those leaves a parked permission turn on
    // the shared session, and the leftover streaming state can swallow this
    // turn's frames. A fresh session starts with an empty message list.
    await chat.createSessionWithAgent('acp-mock')
    await chat.sendAndAwaitACPReply('hi')
    await chat.waitForACPModeState()
    await chat.openModeMenu()
    await chat.selectMode('Code')
    await expect(chat.sessionSettingDrawer).not.toBeVisible({ timeout: 5000 })

    const countBefore = await chat.sendMessage('write a file [mock:omit-perm-rawinput]')
    await chat.waitForReply(30000, countBefore)

    await confirm.waitForCard(15000)

    // The card body must carry the requested target (recovered from the
    // tool_call's rawInput: {"file_path": "/project/main.go", ...}), not just
    // the bare tool name. There is no in-message summary to check any more —
    // the card is the single place this is shown.
    await expect(confirm.detail).toBeVisible({ timeout: 5000 })
    await expect(confirm.detail).toContainText('main.go')
  })

  test('card answer API should work directly', async ({ page }) => {
    // Restore the non-blocking mode: the previous test left the session in Code
    // mode, where the mock blocks on a permission request.
    await restoreNonBlockingMode()
    await page.reload()
    await page.waitForLoadState('domcontentloaded')
    await expect(chat.textarea).toBeVisible({ timeout: 10000 })

    // Warm up ACP connection
    await chat.sendAndAwaitACPReply('hi')

    // The endpoint the approval card used to answer through is gone. Unknown
    // paths fall through to the static catch-all (`/`), which refuses anything
    // but GET/HEAD — so this is a client error, never a 200 and never a 500.
    const legacy = await page.evaluate(async () => {
      const resp = await fetch('/api/ai/permission/respond', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sessionId: 'non-existent-session',
          toolCallId: 'non-existent-tool-call',
          optionId: 'allow_once',
          cancelled: false,
        }),
      })
      return { status: resp.status }
    })
    expect([404, 405]).toContain(legacy.status)

    // Answering a card of a session that is not in this project: the handler
    // checks project ownership before looking the card up, and an unknown
    // session resolves to no project — 404, and again never a 500.
    const unknownSession = await page.evaluate(async () => {
      const resp = await fetch('/api/cards/answer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sessionId: 'non-existent-session',
          cardId: 'perm_non-existent',
          answers: [{ id: 'decision', selected: ['allow_once'] }],
        }),
      })
      return { status: resp.status }
    })
    expect(unknownSession.status).toBe(404)

    // Missing required fields are refused before any lookup: 400.
    const missingFields = await page.evaluate(async () => {
      const resp = await fetch('/api/cards/answer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ sessionId: '', cardId: '', answers: [] }),
      })
      return { status: resp.status }
    })
    expect(missingFields.status).toBe(400)

    // A real session of this project, but a card nobody registered: 404 card
    // not found (the same answer as an unknown card of a foreign session).
    const knownSession = await page.evaluate(async () => {
      const resp = await fetch('/api/ai/sessions')
      const data = await resp.json()
      const id = (data.sessions || [])[0]?.id || ''
      if (!id) return { id: '', status: 0 }
      const answerResp = await fetch('/api/cards/answer', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          sessionId: id,
          cardId: 'perm_does_not_exist',
          answers: [{ id: 'decision', selected: ['allow_once'] }],
        }),
      })
      return { id, status: answerResp.status }
    })
    expect(knownSession.id).toBeTruthy()
    expect(knownSession.status).toBe(404)
  })
})
