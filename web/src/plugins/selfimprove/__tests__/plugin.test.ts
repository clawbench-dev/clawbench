import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 自我提升插件：清单、懒加载入口、角标。
 *
 * 角标的失败方式是「明明有待审却不出数字」或「显示一个过期的数字」——
 * 前者让人以为没有新建议，后者让人以为还有。所以这里钉的是两件事：
 * 待审为 0 时返回 null（页签安静待着），以及角标读的是响应式值而不是快照。
 */
// `vi.hoisted` puts the ref above the hoisted `vi.mock` factory: a plain
// top-level `const` is still in the temporal dead zone when the factory runs.
const { pending } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports -- hoisted factories cannot use top-level imports
  const { ref } = require('vue') as typeof import('vue')
  return { pending: ref(0) }
})

vi.mock('@/plugins/selfimprove/store', () => ({
  pending,
  startSelfImprovePolling: vi.fn(),
  stopSelfImprovePolling: vi.fn(),
}))

import plugin from '../plugin'

const lazyEntries: Array<[string, () => Promise<unknown>]> = [
  ['settingsPage', plugin.settingsPage.component as () => Promise<unknown>],
  ['panel', plugin.panel.load as () => Promise<unknown>],
]

beforeEach(() => {
  pending.value = 0
})

describe('selfimprove 插件资源', () => {
  it('设置页与面板都能真的载入', async () => {
    for (const [name, load] of lazyEntries) {
      const mod = await load()
      expect(mod, `${name} failed to load`).toBeTruthy()
    }
    // Compiling a whole .vue page is slow on a cold cache (the first run on a
    // loaded machine took ~4.5s here); the bound is for the import itself,
    // not for any behaviour.
  }, 30_000)

  it('排在知识库之后、会议之前', () => {
    expect(plugin.order).toBe(95)
    expect(plugin.id).toBe('selfimprove')
    expect(plugin.closable).toBe(true)
    // 挂 feature 但声明关掉时不隐藏：页签仍在，面板解释「未开启」并给出入口，
    // 设置里那个开关也才写得到服务端。
    expect(plugin.feature).toBe('self_improve.enabled')
    expect(plugin.keepVisibleWhenDisabled).toBe(true)
  })

  it('设置页是自定义页，分组在 dockModules', () => {
    expect(plugin.settingsPage.kind).toBe('custom')
    expect(plugin.settingsPage.group).toBe('dockModules')
    expect(plugin.settingsCategory).toBe('selfimprove')
  })
})

describe('selfimprove 角标', () => {
  it('待审为 0 时不显示角标', () => {
    expect(plugin.badge?.()).toBeNull()
  })

  it('有待审时显示计数，并随状态实时变化', () => {
    pending.value = 3
    expect(plugin.badge?.()).toEqual({ count: 3 })
    pending.value = 0
    expect(plugin.badge?.()).toBeNull()
  })
})

describe('selfimprove 后台资源', () => {
  it('startBackground 返回清理函数', () => {
    const cleanup = plugin.startBackground?.()
    expect(typeof cleanup).toBe('function')
    cleanup?.()
  })
})
