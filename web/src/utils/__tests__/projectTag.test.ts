import { describe, expect, it } from 'vitest'
import { projectTagStyle } from '@/utils/projectTag'

describe('projectTagStyle', () => {
  it('is deterministic per project path', () => {
    expect(projectTagStyle('/work/a')).toEqual(projectTagStyle('/work/a'))
  })

  it('gives different projects different colours', () => {
    expect(projectTagStyle('/work/a').color).not.toBe(projectTagStyle('/work/b').color)
  })

  it('tints the background for other projects', () => {
    const style = projectTagStyle('/work/a')
    // Tinted: the hex colour with an alpha suffix, not the solid colour.
    expect(style.background).toMatch(/^#[0-9a-f]{6}[0-9a-f]{2}$/i)
    expect(style.background.slice(0, 7)).toBe(style.color)
  })

  it('highlights the current project with a solid border', () => {
    const other = projectTagStyle('/work/a')
    const current = projectTagStyle('/work/a', true)
    expect(current.color).toBe(other.color)
    expect(current.background).toBe(other.background)
    expect(current.borderColor).toBe(other.color)
    expect(current.fontWeight).toBe('600')
  })
})
