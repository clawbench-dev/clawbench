import { describe, expect, it, vi } from 'vitest'
import { NODE_FOLLOW_SLIDE_MS, NODE_FOLLOW_SLIDE_PX, playNodeFollowSlideIn } from '@/components/workflow/nodeFollowMotion'

/**
 * 自动跳转到下一步时消息区从右滑入（不承载信息，跟随 reduced-motion；
 * 说明文字在 WorkflowStageHeader 里，照常出现）。
 */
describe('playNodeFollowSlideIn', () => {
  it('animates a short slide-in from the right', () => {
    const animate = vi.fn()
    playNodeFollowSlideIn({ animate } as unknown as Element, { prefersReducedMotion: () => false })
    expect(animate).toHaveBeenCalledTimes(1)
    const [frames, options] = animate.mock.calls[0]
    expect(frames[0]).toEqual({ opacity: 0, transform: `translateX(${NODE_FOLLOW_SLIDE_PX}px)` })
    expect(frames[1]).toEqual({ opacity: 1, transform: 'none' })
    expect(options).toEqual({ duration: NODE_FOLLOW_SLIDE_MS, easing: 'ease-out' })
  })

  it('does nothing under prefers-reduced-motion (the text hint carries the info)', () => {
    const animate = vi.fn()
    playNodeFollowSlideIn({ animate } as unknown as Element, { prefersReducedMotion: () => true })
    expect(animate).not.toHaveBeenCalled()
  })

  it('is a no-op without an element or when animate is unavailable', () => {
    expect(() => playNodeFollowSlideIn(null)).not.toThrow()
    expect(() => playNodeFollowSlideIn({} as unknown as Element, { prefersReducedMotion: () => false })).not.toThrow()
  })
})
