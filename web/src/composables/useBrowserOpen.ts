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
 * 所以这里是个响应式的 `pendingUrl`，面板两种路径都读它，不做「谁取走谁」的
 * 竞争：面板挂载时和值变化时都调 `takeBrowserUrl()`，谁先到谁拿走。
 */
const pendingUrl = ref<string | null>(null)

/** 停放一条待打开的网址。 */
export function parkBrowserUrl(url: string): void {
  if (!url) return
  pendingUrl.value = url
}

/** 取走停放的网址（只取一次）。 */
export function takeBrowserUrl(): string | null {
  const url = pendingUrl.value
  pendingUrl.value = null
  return url
}

/** 面板用它 watch：值一变（或挂载时非空）就去取。 */
export function browserOpenSignal(): { pending: typeof pendingUrl } {
  return { pending: pendingUrl }
}

/** 测试用：清掉停放的网址。 */
export function _resetBrowserOpenForTest(): void {
  pendingUrl.value = null
}
