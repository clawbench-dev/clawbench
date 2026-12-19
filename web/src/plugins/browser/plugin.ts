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
  unavailableReasonKey: 'settings.dockPlugins.unavailable.browser',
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
