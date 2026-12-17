import { describe, expect, it } from 'vitest'
import { BLOCK_HIT_SLACK_PCT, blockAtPoint, blockBoxPercent, blockHasBox } from '../pdfBlockBox'

const VP = { width: 200, height: 100 }

describe('pdfBlockBox', () => {
  it('maps a block to percentages of the page (rotation 0)', () => {
    // x∈[20,60] of 200 → left 10%, width 20%; y∈[10,40] of 100 → top 60%, height 30%
    expect(blockBoxPercent({ x: 20, x2: 60, y: 10, y2: 40 }, VP, 0))
      .toEqual({ left: 10, top: 60, width: 20, height: 30 })
  })

  it('reports whether a block carries usable coordinates', () => {
    expect(blockHasBox({ x: 1, x2: 2, y: 3, y2: 4 })).toBe(true)
    expect(blockHasBox({})).toBe(false)
    expect(blockHasBox(null)).toBe(false)
    expect(blockHasBox({ x: 1, x2: 2, y: 3, y2: NaN })).toBe(false)
  })

  describe('blockAtPoint', () => {
    const blocks = [
      // 上半页的一段：y∈[70,90] → top 10%..30%
      { id: 'p1-0', x: 20, x2: 180, y: 70, y2: 90 },
      // 下半页的一段：y∈[10,30] → top 70%..90%
      { id: 'p1-1', x: 20, x2: 180, y: 10, y2: 30 },
    ]

    it('picks the paragraph the click landed in', () => {
      // 页面中心 (50%, 50%) 落在两段之间的空白里，但离第二段更近
      expect(blockAtPoint(blocks, VP, 0, 50, 20)?.id).toBe('p1-0')
      expect(blockAtPoint(blocks, VP, 0, 50, 80)?.id).toBe('p1-1')
    })

    it('still hits a paragraph when the click is just outside its box', () => {
      // 上段的底边在 30%：点到 31% 仍在留白里
      expect(blockAtPoint(blocks, VP, 0, 50, 31)?.id).toBe('p1-0')
    })

    it('returns null when the click is far from every paragraph', () => {
      // 50% 处距两段都有 20% 的距离，超出留白
      expect(blockAtPoint(blocks, VP, 0, 50, 50)).toBeNull()
      expect(BLOCK_HIT_SLACK_PCT).toBeLessThan(20)
    })

    it('returns null for a click outside the page or without blocks', () => {
      expect(blockAtPoint(blocks, VP, 0, -1, 20)).toBeNull()
      expect(blockAtPoint(blocks, VP, 0, 101, 20)).toBeNull()
      expect(blockAtPoint([], VP, 0, 50, 20)).toBeNull()
      expect(blockAtPoint(blocks, null, 0, 50, 20)).toBeNull()
    })

    it('skips blocks that have no coordinates (a recognized image page)', () => {
      const list = [{ id: 'p1-0' }]
      expect(blockAtPoint(list, VP, 0, 50, 50)).toBeNull()
    })

    it('prefers the smaller box when two overlap', () => {
      const list = [
        { id: 'big', x: 0, x2: 200, y: 0, y2: 100 },
        { id: 'small', x: 80, x2: 120, y: 40, y2: 60 },
      ]
      // 点在两者的重叠处（页面正中）→ 选小的那一块
      expect(blockAtPoint(list, VP, 0, 50, 50)?.id).toBe('small')
    })

    it('uses the page rotation when mapping the box', () => {
      // /Rotate 90：未旋转 200x100，显示 100x200。
      // left = (H - y2)/W = (100-90)/100 = 10%，top = (W - x2)/H = (200-180)/200 = 10%
      const rotated = [{ id: 'p1-0', x: 20, x2: 180, y: 70, y2: 90 }]
      expect(blockAtPoint(rotated, { width: 100, height: 200 }, 90, 15, 15)?.id).toBe('p1-0')
    })
  })
})
