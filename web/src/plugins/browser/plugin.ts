import { Globe } from 'lucide-vue-next'
import type { DockPlugin } from '@/composables/dockPluginTypes'

/**
 * 浏览器：左栏的一个页签，里面是一个 `<webview>`（Electron 的页面元素）。
 *
 * 它只在桌面客户端里能用：`<webview>` 要主窗口打开 `webviewTag` 开关，浏览器
 * 和安卓都没有这个东西。所以 `available()` 判 `isDesktopApp()` —— 不可用时
 * 页签消失，功能编排里那一行显示 `unavailableReasonKey` 的原因（按规矩：
 * 不整块隐藏，说清为什么）。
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
    // 动态 import 会让每个插件模块都拖进 clawbenchNative；这里只读一个同步
    // 谓词，它本身是纯函数。
    return isDesktopHost()
  },
  unavailableReasonKey: 'settings.dockPlugins.unavailable.browser',
  panel: {
    load: () => import('@/components/browser/BrowserPanel.vue'),
  },
} satisfies DockPlugin

/**
 * 这台机器上浏览器页签能不能用：只有 Electron 桌面壳有 `<webview>`。
 *
 * 与 `isDesktopApp()` 同一口径（`web/src/utils/clawbenchNative.ts`），但不 import
 * 它——那个模块会拖进整个原生桥，而这里只需要一个同步判断。判断本身仍是
 * 那一个来源：`getNative()?.isDesktopApp?.()`。
 */
function isDesktopHost(): boolean {
  try {
    const w = window as unknown as { ClawBenchNative?: { isDesktopApp?: () => boolean } }
    return w.ClawBenchNative?.isDesktopApp?.() === true
  } catch {
    return false
  }
}
