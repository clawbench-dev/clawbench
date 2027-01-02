/**
 * 工作流节点产出的渲染与折叠判定（概览时间轴与快照页的「执行记录」共用一份）。
 *
 * 渲染复用聊天/任务页那套 renderMarkdownHtml，但跳过聊天增强（文件路径 chip、
 * 媒体块）——这里只是摘要卡片，不需要验证路径、也不需要嵌播放器。渲染结果按
 * 原文缓存：运行中状态一变就重渲染一次，run 对象整个换新，不缓存就会反复重跑
 * marked。
 */
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'

const RENDER_CACHE_LIMIT = 50
const outputHtmlCache = new Map<string, string>()

/** 产出原文 → 渲染后的 HTML（按原文缓存，最多留 RENDER_CACHE_LIMIT 条）。 */
export function outputHtml(text: string): string {
  const hit = outputHtmlCache.get(text)
  if (hit !== undefined) return hit
  const html = renderMarkdownHtml(text, { skipEnhancements: true })
  if (outputHtmlCache.size >= RENDER_CACHE_LIMIT) {
    const oldest = outputHtmlCache.keys().next().value
    if (oldest !== undefined) outputHtmlCache.delete(oldest)
  }
  outputHtmlCache.set(text, html)
  return html
}

/** 短输出（一两条结果）不折叠；超过几行或较长才给「展开」。 */
export function isLongOutput(text: string): boolean {
  return text.length > 240 || text.split('\n').length > 4
}
