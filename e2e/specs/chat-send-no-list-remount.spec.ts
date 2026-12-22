import { test, expect } from '../fixtures'
import { ChatPage } from '../pages/chat.page'

/**
 * Sending a message must patch the transcript, NOT rebuild it.
 *
 * Reported: "每次发新消息都会闪一下，上面部分的消息跑到下面又闪回去，有时滚动
 * 定位还会定错".
 *
 * Root cause: the v-for key of each row came from `msg.id`, so the moment the
 * optimistic `pending-xxx` bubble adopted its numeric DB id (and the streaming
 * placeholder adopted its own on stream_start) the key changed. Vue's keyed
 * patch replaced that node, and `ChatMessageList` tore down and rebuilt the
 * whole list container to avoid the stale-DOM-node artifact that shape could
 * leave behind in some WebView/compositor states. A fresh subtree has no
 * settled layout: async content re-lays-out and the scroll pin is applied
 * against a height that is still changing — that is the flicker, and the view
 * occasionally landing somewhere above the newest line.
 *
 * The fix (`utils/chatRowIdentity.ts`) gives each row one stable key for its
 * whole life, so id adoption patches in place and the container is never
 * rebuilt on a send. jsdom has no compositor, so only a real engine can prove
 * the DOM nodes survive — that is what this spec pins.
 */
test.describe('Chat send — transcript is patched in place, not rebuilt', () => {
  test.setTimeout(120_000)

  test('keeps the list container and every existing message node across send + reply', async ({ page }) => {
    const chat = new ChatPage(page)
    await page.goto('/')
    // The chat pane's collapsed state persists per profile; the rail only
    // exists while collapsed, so its presence IS the check.
    const rail = page.locator('[data-action="show-chat"]')
    if (await rail.isVisible().catch(() => false)) await rail.click()
    await expect(chat.textarea).toBeVisible({ timeout: 20000 })
    // Drain earlier work, then use a fresh session so other specs cannot pollute.
    await chat.waitForIdle(90000)
    await chat.createSessionWithAgent('acp-mock')

    // One prior turn so there is history above the message under measurement.
    await chat.sendAndAwaitACPReply('first turn before the measurement')

    // Pin the DOM nodes that exist BEFORE the measured send.
    const pinned = await page.evaluate(() => {
      const w = window as any
      w.__pinnedRows = Array.from(document.querySelectorAll('.chat-messages-list > .chat-message'))
      w.__pinnedList = document.querySelector('.chat-messages-list')
      return w.__pinnedRows.length
    })
    expect(pinned).toBeGreaterThan(0)

    await chat.sendAndAwaitACPReply('second turn under measurement')
    // Let the turn-end history reload settle (that path re-creates the row
    // objects from the DB snapshot; the keys must still match).
    await page.waitForTimeout(500)

    const result = await page.evaluate(() => {
      const w = window as any
      const rows: Element[] = w.__pinnedRows
      return {
        listSame: w.__pinnedList === document.querySelector('.chat-messages-list'),
        connected: rows.filter((el) => el.isConnected).length,
        insideList: rows.filter((el) => el.closest('.chat-messages-list') !== null).length,
        total: rows.length,
      }
    })
    expect(result.listSame, 'the list container must not be replaced on send').toBe(true)
    expect(result.connected, 'every pre-existing message node must survive the send').toBe(result.total)
    expect(result.insideList).toBe(result.total)

    // The new turn really landed (guards against passing by never sending).
    await expect(page.locator('.chat-message.assistant').last()).toContainText(/\S+/)
  })
})
