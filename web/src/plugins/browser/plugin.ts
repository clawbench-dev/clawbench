import { Globe } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'
import { parkBrowserUrl } from '@/composables/useBrowserOpen'
import { appLog } from '@/utils/appLog'
import { getNative } from '@/utils/clawbenchNative'

const TAG = 'BrowserPlugin'

/**
 * 浏览器：左栏的一个页签，里面是一块网页。
 *
 * 桌面端使用 Electron 的 `<webview>`，Android 和 HarmonyOS 使用原生网页视图。
 * 旧版移动客户端没有 browserShow，功能编排里显示 unavailableReasonKey 的原因。
 *
 * `feature: 'browser.enabled'` 把它接到服务端总开关：关掉之后 `/api/browser/*`
 * 一律 409，内置 MCP 的 `browser_*` 工具也调不动。
 */
export default {
  id: 'browser',
  order: 45,
  titleKey: 'nav.browser',
  descriptionKey: 'settings.dockPlugins.desc.browser',
  group: 'workspace',
  closable: true,
  feature: 'browser.enabled',
  capability: 'browser',
  icon: Globe,
  available: () => {
    try {
      const native = getNative()
      return native?.isDesktopApp?.() === true ||
        (native?.isNativeApp?.() === true && 'browserShow' in native && typeof native.browserShow === 'function')
    } catch {
      return false
    }
  },
  /**
   * 安卓上这个入口指向的是**另一页**（原生浏览器页面），主界面里那套内置浏览器
   * 不该再出现：用户的要求是「永远不再看到内置的那个浏览器」。宿主据此不把它
   * 当页签（左栏不画页签按钮、也不挂面板），但点入口仍然走 onClick 打开原生页。
   *
   * 桌面端没有这回事——那边左栏页签本身就是浏览器。
   */
  externalSurface: () => isAndroidHost(),
  unavailableReasonKey: 'settings.dockPlugins.unavailable.browser',
  /**
   * 安卓上点这个入口 = 打开「浏览器页面」（独立的一页），不是在主界面里盖
   * 一块网页——网页盖在所有浮层之上时，页面里任何弹层都挡不住它。
   *
   * 桌面端不动：那边是左栏里一个真页签（Electron 的 <webview>）。
   */
  onClick: () => {
    if (!isAndroidHost()) return
    const native = androidNative()
    if (typeof native?.openBrowserPage !== 'function') return
    try {
      void Promise.resolve(native.openBrowserPage()).catch(() => {})
    } catch {
      // 老壳没有这个方法：忽略，面板仍会按老路显示。
    }
  },
  panel: {
    load: () => import('@/components/browser/BrowserPanel.vue'),
  },
  deeplinks: [
    {
      event: 'clawbench-open-browser-tab',
      /**
       * 端口映射的「沙箱打开」：在浏览器页签里打开这个网址。
       *
       * 面板是按需加载的，所以网址先停起来（挂载后自己取），再切到页签。
       * 页签被隐藏/关掉时不动——那说明用户自己把它关了。
       */
      handler: (raw, ctx) => {
        const detail = raw as { url?: string; newTab?: boolean } | undefined
        if (!detail?.url) {
          appLog.w(TAG, 'clawbench-open-browser-tab: no url in detail, ignoring')
          return
        }
        if (ctx.tabBlocked('browser')) {
          appLog.i(TAG, 'clawbench-open-browser-tab: browser tab is blocked, ignoring')
          return
        }
        parkBrowserUrl(detail.url, detail.newTab === true)
        ctx.switchTab('browser')
      },
    },
  ],
} satisfies DockPlugin

/** 安卓原生桥（拿不到就是 undefined）。 */
function androidNative(): { openBrowserPage?: () => Promise<void> } | undefined {
  try {
    const w = window as unknown as { ClawBenchNative?: { openBrowserPage?: () => Promise<void> } }
    return w.ClawBenchNative
  } catch {
    return undefined
  }
}

function isAndroidHost(): boolean {
  try {
    const w = window as unknown as {
      ClawBenchNative?: { isNativeApp?: () => boolean; isDesktopApp?: () => boolean; browserShow?: unknown }
    }
    const native = w.ClawBenchNative
    if (!native) return false
    if (native.isNativeApp?.() !== true) return false
    if (native.isDesktopApp?.() === true) return false
    return typeof native.browserShow === 'function'
  } catch {
    return false
  }
}
