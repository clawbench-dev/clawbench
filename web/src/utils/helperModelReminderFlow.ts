/**
 * 「通用辅助模型还没配」的提醒对话框。
 *
 * 由 ProviderSetting 在保存成功之后调用：用户刚加完或改完一个模型提供商，
 * 通用辅助模型还空着，就提示一次。
 *
 * 出口：
 *   - 去配置   → 跳到「设置 → 智能体 → 辅助模型」那一页
 *   - 以后再说 → 关掉，下次在同样时机还会提醒
 *
 * 「不再提醒」不是这个对话框里的按钮：DialogOverlay 的第三个按钮是「危险
 * 动作先按一次、再按一次才生效」的二次确认控件（删会话那种），拿来当「不再
 * 提醒」会让人按两下还不知道发生了什么。常驻提示上给了那条链接
 * （见 helperModelReminder.ts / HelperModelSetting.vue），那里按一次就生效。
 *
 * 文案必须说清三件事（用户明确要求）：
 *   1. 通用辅助模型是什么（所有「小模型的活」的默认）
 *   2. 会影响哪些功能（全部场景的清单）
 *   3. 每个场景都能单独配 —— 不配的才用这个通用的
 */
import { type Ref } from 'vue'
import { useDialog } from '@/composables/useDialog'
import { shouldRemindHelperModelUnconfigured } from './helperModelReminder'

/**
 * Show the reminder if it is due, and wire the actions.
 *
 * navigateToHelperModel: what 「去配置」 does. It is injected rather than
 * imported so this module does not depend on the settings page's navigation
 * plumbing (which differs by host: the app shell routes differently from the
 * browser).
 *
 * Returns true when the dialog was shown.
 */
export function maybeRemindHelperModel(
  serverConfig: Ref<Record<string, unknown>>,
  t: (key: string, params?: Record<string, unknown>) => string,
  navigateToHelperModel: () => void,
): boolean {
  if (!shouldRemindHelperModelUnconfigured(serverConfig.value)) return false

  useDialog()
    .confirm(t('settings.items.helperModelReminderMessage'), {
      title: t('settings.items.helperModelReminderTitle'),
      confirmText: t('settings.items.helperModelReminderGo'),
      cancelText: t('settings.items.helperModelReminderLater'),
    })
    .then((ok) => {
      if (ok === true) navigateToHelperModel()
    })
  return true
}
