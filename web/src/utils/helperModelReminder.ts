/**
 * 「还没配通用辅助模型」的提醒。
 *
 * 什么时候弹：用户刚添加或修改完一个模型提供商之后，通用辅助模型还空着。
 * 为什么在这个时机：刚配完服务商时用户就在这个上下文里（"我有模型了"），
 * 此时提醒他知道「还能给每个场景单独配」，而不是等他后期发现某个功能没反应。
 *
 * 频次：没配就弹，但用户点了「不再提醒」之后就不再弹 —— 改成页面上一条常驻
 * 提示（见 helperModelUnconfigured）。反复弹同一件事不是提醒，是骚扰。
 */
const DISMISS_KEY = 'clawbench.helperModelReminderDismissed'

/**
 * Whether the "通用辅助模型还没配" reminder was dismissed by the user.
 *
 * Stored per device (localStorage), not on the server: it is a UI preference
 * about one screen, and a server-side flag would need its own config key and
 * migration for something a browser can answer.
 */
export function isHelperModelReminderDismissed(): boolean {
  try {
    return localStorage.getItem(DISMISS_KEY) === '1'
  } catch {
    // Private mode / storage disabled: treat as "not dismissed", the reminder
    // is the safe default (it only appears when nothing is configured at all).
    return false
  }
}

/** Remember that the user asked not to be bothered again. */
export function dismissHelperModelReminder(): void {
  try {
    localStorage.setItem(DISMISS_KEY, '1')
  } catch {
    // Nothing to do: the reminder will simply show again next time.
  }
}

/** Test seam: clear the stored dismissal. */
export function resetHelperModelReminder(): void {
  try {
    localStorage.removeItem(DISMISS_KEY)
  } catch {
    // ignore
  }
}

/**
 * Whether the reminder should be shown now: 通用辅助模型 still unconfigured AND
 * the user has not dismissed it.
 */
export function shouldRemindHelperModelUnconfigured(
  serverConfig: Record<string, unknown> | undefined,
): boolean {
  const helperModel = serverConfig?.helper_model as { provider_id?: number } | undefined
  const configured = typeof helperModel?.provider_id === 'number' && helperModel.provider_id > 0
  return !configured && !isHelperModelReminderDismissed()
}
