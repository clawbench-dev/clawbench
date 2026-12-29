import { describe, expect, it } from 'vitest'
import { projectTagStyle } from '@/utils/projectTag'

describe('projectTagStyle', () => {
  it('is deterministic per project path', () => {
    expect(projectTagStyle('/work/a')).toEqual(projectTagStyle('/work/a'))
  })

  it('gives different projects different colours', () => {
    expect(projectTagStyle('/work/a').color).not.toBe(projectTagStyle('/work/b').color)
  })
})
