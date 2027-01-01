import { afterEach, describe, expect, it, vi } from 'vitest'
import { _resetBrowserOpenForTest, takeBrowserRequest } from '@/composables/useBrowserOpen'

/**
 * 浏览器页签只在能开网页的壳里出现（桌面壳的 <webview> 或安卓壳的原生网页
 * 视图），纯浏览器里整行显示 unavailableReasonKey 的原因，而不是整块消失。
 */

type NativeShape = {
  isDesktopApp?: () => boolean
  isNativeApp?: () => boolean
  getHostPlatform?: () => string
  browserShow?: unknown
}

function setNative(native: NativeShape | undefined): void {
  ;(window as unknown as { ClawBenchNative?: NativeShape }).ClawBenchNative = native
}

async function browserPlugin() {
  return (await import('@/plugins/browser/plugin')).default
}

describe('browser dock plugin availability', () => {
  afterEach(() => {
    setNative(undefined)
    delete (window as unknown as { ClawBenchHarmony?: NativeShape }).ClawBenchHarmony
    _resetBrowserOpenForTest()
    vi.clearAllMocks()
  })

  it('is available in the desktop shell', async () => {
    setNative({ isDesktopApp: () => true })
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(true)
  })

  it('is available in the Android shell when it has the browser bridge', async () => {
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {} })
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(true)
  })

  it('uses the same HarmonyOS bridge and capability as the browser panel', async () => {
    const host = window as unknown as { ClawBenchHarmony?: NativeShape }
    host.ClawBenchHarmony = { isNativeApp: () => true }
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(false)
    host.ClawBenchHarmony.browserShow = () => {}
    expect(plugin.available()).toBe(true)
    expect((await import('@/utils/androidBrowserBridge')).isAndroidBrowserHost()).toBe(true)
  })

  it('is NOT available in a plain browser (no native bridge)', async () => {
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(false)
    // 不可用时必须说明原因，不是整块隐藏（功能编排的规矩）。
    expect(plugin.unavailableReasonKey).toBe('settings.dockPlugins.unavailable.browser')
  })

  it('is NOT available in an old Android shell without browserShow', async () => {
    // 老版本安卓壳没有这个方法：页签不该出现（点开也是白屏）。
    setNative({ isNativeApp: () => true, isDesktopApp: () => false })
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(false)
  })

  it('treats a throwing bridge as unavailable instead of crashing', async () => {
    setNative({
      isDesktopApp: () => {
        throw new Error('bridge exploded')
      },
    })
    const plugin = await browserPlugin()
    expect(plugin.available()).toBe(false)
  })

  it('declares the server switch it hangs off', async () => {
    const plugin = await browserPlugin()
    expect(plugin.feature).toBe('browser.enabled')
    expect(plugin.capability).toBe('browser')
    expect(plugin.id).toBe('browser')
    expect(plugin.closable).toBe(true)
  })

  it('lazy-loads the panel component (not imported eagerly)', async () => {
    const plugin = await browserPlugin()
    const mod = await plugin.panel.load()
    expect(mod).toBeTruthy()
  })

  it('treats a throwing Android bridge as unavailable', async () => {
    setNative({
      isNativeApp: () => true,
      isDesktopApp: () => false,
      browserShow: () => {
        throw new Error('bridge exploded')
      },
    })
    const plugin = await browserPlugin()
    // browserShow 是属性而非调用：typeof 只读不调，所以这条路径仍可用。
    expect(plugin.available()).toBe(true)
  })
})

describe('browser entry on Android points at the native page', () => {
  afterEach(() => {
    setNative(undefined)
    vi.clearAllMocks()
  })

  it('declares an external surface on Android, so the built-in tab never shows', async () => {
    // 安卓有独立的原生浏览器页面：主界面里那套内置浏览器不该再出现
    // （用户的原话：永远不再看到内置的那个浏览器）。
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {} })
    const plugin = await browserPlugin()
    expect(plugin.externalSurface?.()).toBe(true)
  })

  it('does NOT declare one on the desktop shell (the tab IS the browser there)', async () => {
    setNative({ isDesktopApp: () => true })
    const plugin = await browserPlugin()
    expect(plugin.externalSurface?.()).toBe(false)
  })

  it('does NOT declare one on HarmonyOS, whose browser lives in the tab', async () => {
    // 鸿蒙同时提供完整桥和一个兼容旧前端的 ClawBenchNative；两者都有 browserShow，
    // 但没有 openBrowserPage——当成安卓就会页签消失、入口点了没反应。
    const harmony = {
      isNativeApp: () => true,
      isDesktopApp: () => false,
      getHostPlatform: () => 'harmonyos',
      browserShow: () => {},
    }
    const host = window as unknown as { ClawBenchHarmony?: NativeShape }
    setNative(harmony)
    host.ClawBenchHarmony = harmony
    try {
      const plugin = await browserPlugin()
      expect(plugin.available()).toBe(true)
      expect(plugin.externalSurface?.()).toBe(false)
    } finally {
      delete host.ClawBenchHarmony
    }
  })

  it('does not declare one in a plain browser', async () => {
    setNative(undefined)
    const plugin = await browserPlugin()
    expect(plugin.externalSurface?.()).toBe(false)
  })
})

describe('browser deeplink (port mapping → open in browser tab)', () => {
  const deeplink = async () => {
    const plugin = await browserPlugin()
    return plugin.deeplinks![0]
  }

  afterEach(() => {
    _resetBrowserOpenForTest()
  })

  it('parks the url and switches to the tab', async () => {
    const link = await deeplink()
    const switchTab = vi.fn()
    link.handler(
      { url: 'https://example.com', newTab: true },
      { tabBlocked: () => false, switchTab },
    )
    expect(switchTab).toHaveBeenCalledWith('browser')
    expect(takeBrowserRequest()).toEqual({ url: 'https://example.com', newTab: true })
  })

  it('defaults newTab to false when the detail omits it', async () => {
    const link = await deeplink()
    link.handler({ url: 'https://example.com' }, { tabBlocked: () => false, switchTab: vi.fn() })
    expect(takeBrowserRequest()).toEqual({ url: 'https://example.com', newTab: false })
  })

  it('ignores a detail without a url (and does not switch tabs)', async () => {
    const link = await deeplink()
    const switchTab = vi.fn()
    link.handler({}, { tabBlocked: () => false, switchTab })
    expect(switchTab).not.toHaveBeenCalled()
    expect(takeBrowserRequest()).toBeNull()
  })

  it('ignores a missing detail', async () => {
    const link = await deeplink()
    const switchTab = vi.fn()
    link.handler(undefined, { tabBlocked: () => false, switchTab })
    expect(switchTab).not.toHaveBeenCalled()
  })

  it('does not open anything when the tab is blocked', async () => {
    const link = await deeplink()
    const switchTab = vi.fn()
    link.handler(
      { url: 'https://example.com' },
      { tabBlocked: () => true, switchTab },
    )
    expect(switchTab).not.toHaveBeenCalled()
    expect(takeBrowserRequest()).toBeNull()
  })
})

describe('browser entry onClick on Android opens the native page', () => {
  type AndroidNative = NativeShape & { openBrowserPage?: () => unknown }

  afterEach(() => {
    setNative(undefined)
    vi.clearAllMocks()
  })

  it('calls openBrowserPage on Android instead of switching tabs', async () => {
    const openBrowserPage = vi.fn(() => Promise.resolve())
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {}, openBrowserPage } as AndroidNative)
    const plugin = await browserPlugin()
    plugin.onClick?.()
    expect(openBrowserPage).toHaveBeenCalledTimes(1)
  })

  it('does nothing on desktop', async () => {
    const openBrowserPage = vi.fn()
    setNative({ isDesktopApp: () => true, openBrowserPage } as AndroidNative)
    const plugin = await browserPlugin()
    plugin.onClick?.()
    expect(openBrowserPage).not.toHaveBeenCalled()
  })

  it('ignores old shells without openBrowserPage', async () => {
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {} })
    const plugin = await browserPlugin()
    expect(() => plugin.onClick?.()).not.toThrow()
  })

  it('swallows a rejecting or throwing openBrowserPage', async () => {
    const rejecting = vi.fn(() => Promise.reject(new Error('nope')))
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {}, openBrowserPage: rejecting } as AndroidNative)
    const plugin = await browserPlugin()
    plugin.onClick?.()
    await Promise.resolve()
    expect(rejecting).toHaveBeenCalled()

    const throwing = vi.fn(() => { throw new Error('sync boom') })
    setNative({ isNativeApp: () => true, isDesktopApp: () => false, browserShow: () => {}, openBrowserPage: throwing } as AndroidNative)
    expect(() => plugin.onClick?.()).not.toThrow()
  })
})
