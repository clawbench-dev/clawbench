import { ref } from 'vue'

/**
 * 跨页签停放一条「在浏览器页签里打开这个网址」的请求。
 *
 * 端口映射面板点「沙箱打开」时，浏览器页签可能还没挂载（它按需加载），
 * 也可能已经挂载着——两种都要能用：
 *
 *  - 没挂载：网址先停在这里，等面板挂载时取走（和 `useMailOpen` 同一个模式）；
 *  - 已挂载：面板 watch 着这里的值，一变化就导航。
 *
 * 所以这里是个响应式的 `pending`，面板两种路径都读它，不做「谁取走谁」的
 * 竞争：面板挂载时和值变化时都调 `takeBrowserRequest()`，谁先到谁拿走。
 *
 * `newTab`：网页里点了「在新窗口打开」的链接（`target="_blank"`）。这时要在
 * 新标签里开，而不是把当前标签顶掉——用户正在看的页面不该消失。
 */
export interface BrowserOpenRequest {
  url: string
  newTab: boolean
}

const pending = ref<BrowserOpenRequest | null>(null)

/** 停放一条待打开的网址。 */
export function parkBrowserUrl(url: string, newTab = false): void {
  if (!url) return
  pending.value = { url, newTab }
}

/** 取走停放的请求（只取一次）。 */
export function takeBrowserRequest(): BrowserOpenRequest | null {
  const req = pending.value
  pending.value = null
  return req
}

/** 面板用它 watch：值一变（或挂载时非空）就去取。 */
export function browserOpenSignal(): { pending: typeof pending } {
  return { pending }
}

/** 测试用：清掉停放的网址。 */
export function _resetBrowserOpenForTest(): void {
  pending.value = null
}
