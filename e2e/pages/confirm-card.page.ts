import { type Locator, type Page, expect } from '@playwright/test'

/**
 * Page object for the confirm card dialog.
 *
 * Since the interaction-card rework an ACP `session/request_permission` is no
 * longer rendered as an inline tool block in the message stream: the backend
 * turns it into a `confirm` card registered in `internal/cardreq`
 * (`internal/ai/acp_client.go` → RequestPermission), and the chat panel of the
 * session that asked pops it in a ModalDialog. The card is therefore NOT in the
 * message list — it lives in a teleported dialog plus a chip once dismissed.
 *
 * Selectors (single source is the components):
 * - `.card-dialog`           web/src/components/chat/CardDialogOverlay.vue:9
 * - `.confirm-card`          web/src/components/chat/ConfirmCard.vue:2
 * - `.confirm-card__detail`  web/src/components/chat/ConfirmCard.vue:3
 * - `.confirm-card__option`  web/src/components/chat/ConfirmCard.vue:16
 *                            (label = the agent's option name, e.g. "Allow Once";
 *                             rendered in the dialog's footer, not in the body)
 * - `.card-dialog__later`    web/src/components/chat/CardDialogOverlay.vue:17
 * - `.card-dialog-chip`      web/src/components/chat/CardDialogOverlay.vue:25
 */
export class ConfirmCardPage {
  readonly page: Page
  readonly card: Locator
  readonly detail: Locator
  readonly options: Locator
  readonly laterButton: Locator
  readonly chip: Locator

  constructor(page: Page) {
    this.page = page
    this.card = page.locator('.card-dialog .confirm-card')
    this.detail = page.locator('.card-dialog .confirm-card__detail')
    // The answer buttons are teleported into the dialog footer next to 稍后处理.
    this.options = page.locator('.modal-footer .confirm-card__option')
    this.laterButton = page.locator('.card-dialog__later')
    this.chip = page.locator('.card-dialog-chip')
  }

  /** One option button, by the label its agent gave it (e.g. "Allow Once"). */
  option(label: string): Locator {
    return this.options.filter({ hasText: label })
  }

  /** Wait until the dialog is on screen. */
  async waitForCard(timeout = 15000): Promise<void> {
    await expect(this.card).toBeVisible({ timeout })
  }

  /**
   * Click an option and return what the dialog sent to the server with the
   * server's status. The answer always goes to POST /api/cards/answer
   * (`useCardPending.answerPendingCard`) with
   * `{sessionId, cardId, answers: [{id: 'decision', selected: [<option id>]}]}`.
   */
  async choose(label: string): Promise<{ body: any; status: number }> {
    const [resp] = await Promise.all([
      this.page.waitForResponse(
        (r) => r.url().includes('/api/cards/answer') && r.request().method() === 'POST',
      ),
      this.option(label).click(),
    ])
    return { body: resp.request().postDataJSON(), status: resp.status() }
  }
}
