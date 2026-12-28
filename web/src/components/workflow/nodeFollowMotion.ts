/**
 * 节点视图「自动跟随」的入场动效：下一步的节点会话换上来时，消息区从右侧
 * 12px 滑入并淡入（与阶段条从左到右的顺序一致，读作「往前走了一步」）。
 *
 * 用 WAAPI 直接动元素，不动组件结构：消息列表是同一份组件（带滚动位置、
 * 静态块缓存），换 key 重挂会把这些一起丢掉。不承载信息，所以跟随
 * `prefers-reduced-motion`（提示条照常出现，见 WorkflowStageHeader）。
 */

/** 滑入距离（px）与时长（与 `--duration-slow` 一致）。 */
export const NODE_FOLLOW_SLIDE_PX = 12
export const NODE_FOLLOW_SLIDE_MS = 200

export interface SlideInOptions {
  /** Live reduced-motion check (injectable for tests). */
  prefersReducedMotion?: () => boolean
}

function defaultReducedMotion(): boolean {
  return typeof window !== 'undefined'
    && typeof window.matchMedia === 'function'
    && window.matchMedia('(prefers-reduced-motion: reduce)').matches
}

/** 给消息容器播一次「从右滑入」。元素为空 / 减少动画时静默不做。 */
export function playNodeFollowSlideIn(el: Element | null | undefined, opts: SlideInOptions = {}): void {
  if (!el) return
  const reduced = opts.prefersReducedMotion ?? defaultReducedMotion
  if (reduced()) return
  const animate = (el as HTMLElement).animate
  if (typeof animate !== 'function') return
  animate.call(el, [
    { opacity: 0, transform: `translateX(${NODE_FOLLOW_SLIDE_PX}px)` },
    { opacity: 1, transform: 'none' },
  ], { duration: NODE_FOLLOW_SLIDE_MS, easing: 'ease-out' })
}
