import { describe, expect, it } from 'vitest'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

/**
 * Auto-cruise is a ONE-SHOT switch: the backend turns it off when the run ends
 * (service.DisarmCruiseOnRunEnd), and it also turns off the auto-approve that
 * enabling it forced on. The user has to be told that up front, or the switch
 * reads as "stays on forever" and they are surprised when it goes off by
 * itself.
 *
 * The hints live in four places (single-chat chip/settings + both group
 * settings hints) and the enable toast is shared by both chips. vue-tsc and the
 * build do not check any of this, so it is asserted here.
 */
describe('auto-cruise copy announces the automatic turn-off', () => {
  // The phrase that carries the meaning, per locale.
  const ZH_AUTO_OFF = '自动关闭'
  const EN_AUTO_OFF = 'turns off'

  it('single-chat hint says the switch turns itself off', () => {
    expect(zh.chat.cruise.hint).toContain(ZH_AUTO_OFF)
    expect(en.chat.cruise.hint.toLowerCase()).toContain(EN_AUTO_OFF)
  })

  it('the enable toast says the switch turns itself off', () => {
    expect(zh.chat.cruise.enabled).toContain(ZH_AUTO_OFF)
    expect(en.chat.cruise.enabled.toLowerCase()).toContain(EN_AUTO_OFF)
  })

  it('both group hints say the switch turns itself off', () => {
    expect(zh.group.cruiseHintHost).toContain(ZH_AUTO_OFF)
    expect(zh.group.cruiseHintFree).toContain(ZH_AUTO_OFF)
    expect(en.group.cruiseHintHost.toLowerCase()).toContain(EN_AUTO_OFF)
    expect(en.group.cruiseHintFree.toLowerCase()).toContain(EN_AUTO_OFF)
  })
})
