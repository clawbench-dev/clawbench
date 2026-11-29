import { beforeEach, describe, expect, it, vi } from 'vitest'

/**
 * 通知中心的深链：点一条应用通知横幅 → 切到通知中心。
 *
 * 这条路径唯一的失败方式是**静默**：`switchTab` 对隐藏/不可用的页签直接返回，
 * 用户点了横幅什么都没发生，只会以为通知坏了。所以这里钉的是"被挡住时要说话"。
 */
const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))
// 部分 mock：真模块里还有别的导出（STORAGE_KEY 等），整个替换掉会让面板/设置页
// 的懒加载在 import 阶段就炸。
vi.mock('@/i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/i18n')>()
  return { ...actual, default: { global: { t: (k: string) => k } } }
})

import plugin from '../plugin'

// 插件清单里的懒加载路径也是产品的一部分：写错一个相对路径，打开面板时才会 404。
// 这里把两个入口都载入一次，钉住"文件真的存在、模块能解析"。
const lazyEntries = [
  plugin.settingsPage.component,
  plugin.panel.load,
]

type Handler = (detail: unknown, ctx: Record<string, unknown>) => void

function handler(): Handler {
  const link = (plugin.deeplinks ?? []).find((d) => d.event === 'clawbench-open-notifications')
  expect(link).toBeDefined()
  return link!.handler as Handler
}

beforeEach(() => {
  toastShow.mockClear()
})

describe('notifications 插件资源', () => {
  it('设置页与面板都能真的载入', async () => {
    for (const load of lazyEntries) {
      const mod = await load()
      expect(mod).toBeTruthy()
    }
  })

  it('页签可关闭但不挂服务端功能开关', () => {
    expect(plugin.closable).toBe(true)
    // 隐藏它只移除入口，日志继续追加 —— 这个开关不能碰服务端。
    expect('feature' in plugin).toBe(false)
  })
})

describe('notifications 深链', () => {
  it('页签可达时切过去', () => {
    const switchTab = vi.fn()
    handler()(undefined, { switchTab, tabBlocked: () => false })

    expect(switchTab).toHaveBeenCalledWith('notifications')
    expect(toastShow).not.toHaveBeenCalled()
  })

  it('页签被隐藏时不假装切了，给一句提示', () => {
    const switchTab = vi.fn()
    handler()(undefined, { switchTab, tabBlocked: () => true })

    expect(switchTab).not.toHaveBeenCalled()
    expect(toastShow).toHaveBeenCalledTimes(1)
    expect(String(toastShow.mock.calls[0][0])).toBe('notifications.tabHidden')
  })

  it('宿主没提供 tabBlocked 时仍然要切（向后兼容）', () => {
    const switchTab = vi.fn()
    expect(() => handler()(undefined, { switchTab })).not.toThrow()
    expect(switchTab).toHaveBeenCalledWith('notifications')
  })
})
