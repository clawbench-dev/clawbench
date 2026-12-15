import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 自我提升插件：清单、懒加载入口、无角标。
 */
// `vi.hoisted` puts the ref above the hoisted `vi.mock` factory: a plain
// top-level `const` is still in the temporal dead zone when the factory runs.
vi.mock('@/plugins/selfimprove/store', () => ({
  startSelfImprovePolling: vi.fn(),
  stopSelfImprovePolling: vi.fn(),
}))

import plugin from '../plugin'

const lazyEntries: Array<[string, () => Promise<unknown>]> = [
  ['settingsPage', plugin.settingsPage.component as () => Promise<unknown>],
  ['panel', plugin.panel.load as () => Promise<unknown>],
]

beforeEach(() => {
  vi.clearAllMocks()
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
  it('审核队列已下线：没有待审角标', () => {
    // pending count is gone from the backend (the learner writes as it goes),
    // so the plugin must not declare a badge that could never show a number.
    expect(plugin.badge).toBeUndefined()
  })
})

describe('selfimprove 后台资源', () => {
  it('startBackground 返回清理函数', () => {
    const cleanup = plugin.startBackground?.()
    expect(typeof cleanup).toBe('function')
    cleanup?.()
  })
})
