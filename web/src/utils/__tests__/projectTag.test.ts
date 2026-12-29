import { describe, expect, it } from 'vitest'
import { projectTagLabels, projectTagStyle } from '@/utils/projectTag'

describe('projectTagStyle', () => {
  it('is deterministic per project path', () => {
    expect(projectTagStyle('/work/a')).toEqual(projectTagStyle('/work/a'))
  })

  it('gives different projects different colours', () => {
    expect(projectTagStyle('/work/a').color).not.toBe(projectTagStyle('/work/b').color)
  })
})

describe('projectTagLabels', () => {
  it('uses just the project name when basenames are unique', () => {
    const labels = projectTagLabels([
      { projectPath: '/work/a', projectName: 'a', projectDisplayPath: '~/work/a' },
      { projectPath: '/work/b', projectName: 'b', projectDisplayPath: '~/work/b' },
    ])
    expect(labels.get('/work/a')).toBe('a')
    expect(labels.get('/work/b')).toBe('b')
  })

  it('appends the abbreviated path when two projects share a basename', () => {
    const labels = projectTagLabels([
      { projectPath: '/work/one/app', projectName: 'app', projectDisplayPath: '~/work/one/app' },
      { projectPath: '/work/two/app', projectName: 'app', projectDisplayPath: '~/work/two/app' },
    ])
    expect(labels.get('/work/one/app')).toBe('app · ~/work/one/app')
    expect(labels.get('/work/two/app')).toBe('app · ~/work/two/app')
  })
})
