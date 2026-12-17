import { beforeEach, describe, expect, it } from 'vitest'
import {
  dismissHelperModelReminder,
  isHelperModelReminderDismissed,
  resetHelperModelReminder,
  shouldRemindHelperModelUnconfigured,
} from '@/utils/helperModelReminder'

// 「还没配通用辅助模型」的提醒：没配就弹，用户这次选了「不再提醒」就不再弹。
describe('helper model reminder', () => {
  beforeEach(() => {
    resetHelperModelReminder()
  })

  it('reminds when the general model is unset', () => {
    expect(shouldRemindHelperModelUnconfigured({ helper_model: {} })).toBe(true)
    expect(shouldRemindHelperModelUnconfigured({})).toBe(true)
  })

  it('stays quiet once a general model is bound', () => {
    expect(
      shouldRemindHelperModelUnconfigured({ helper_model: { provider_id: 7 } }),
    ).toBe(false)
  })

  // 场景自己的配置不能替代通用辅助模型：通用那个是默认，别的场景没配时还要它。
  it('ignores per-scene entries when deciding whether to remind', () => {
    expect(
      shouldRemindHelperModelUnconfigured({
        helper_model: {
          tasks: { session_title: { provider_id: 9, model: 'm' } },
        },
      }),
    ).toBe(true)
  })

  it('stops reminding after the user says 不再提醒', () => {
    expect(shouldRemindHelperModelUnconfigured({ helper_model: {} })).toBe(true)

    dismissHelperModelReminder()

    expect(isHelperModelReminderDismissed()).toBe(true)
    expect(shouldRemindHelperModelUnconfigured({ helper_model: {} })).toBe(false)
  })
})
