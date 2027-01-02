import { describe, expect, it, afterEach, vi } from 'vitest'
import { isNarrowScreen, resolveStatsPalette } from '@/components/stats/statsChart'
import { buildClocBarOption } from '@/components/stats/gitStatsChart'

function setInnerWidth(w: number) {
  Object.defineProperty(window, 'innerWidth', { configurable: true, value: w })
}

describe('statsChart shared helpers', () => {
  const origWidth = window.innerWidth
  afterEach(() => {
    setInnerWidth(origWidth)
    vi.restoreAllMocks()
  })

  it('treats a narrow viewport as narrow', () => {
    setInnerWidth(600)
    expect(isNarrowScreen()).toBe(true)
    setInnerWidth(1440)
    expect(isNarrowScreen()).toBe(false)
  })

  it('palette exposes two distinct surfaces', () => {
    const p = resolveStatsPalette()
    expect(p.surface).not.toBe(p.surfaceAlt)
  })

  it('cloc bar label masks the track using the secondary surface', () => {
    const opt = buildClocBarOption([{ name: 'Go', files: 1, code: 100, comment: 5, blank: 5 }]) as {
      series: { label: { backgroundColor?: string }; showBackground?: boolean }[]
    }
    const s = opt.series[0]
    expect(s.showBackground).toBe(true)
    expect(s.label.backgroundColor).toBe(resolveStatsPalette().surfaceAlt)
  })
})
