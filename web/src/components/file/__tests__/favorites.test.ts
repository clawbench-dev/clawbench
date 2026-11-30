/**
 * Favorites (bookmarked folders and files) — pure storage helpers.
 *
 * The menu itself is covered by FileManagerContent.favorite.test.ts; this file
 * pins the storage contract: entries round-trip with their kind, corrupt or
 * unavailable storage never throws, and the label is the last path segment.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import {
  FAVORITES_KEY,
  loadFavorites,
  saveFavorites,
  favoriteKey,
  favoriteLabel,
} from '@/utils/fileManager'

describe('favorites storage', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('returns [] when nothing is stored', () => {
    expect(loadFavorites()).toEqual([])
  })

  it('round-trips paths with their kind (oldest first, original form)', () => {
    const list = [
      { path: 'src', type: 'dir' as const },
      { path: 'E:\\Work\\a.ts', type: 'file' as const },
    ]
    expect(saveFavorites(list)).toBe(list)
    expect(loadFavorites()).toEqual(list)
  })

  it('replaces the previous list rather than appending', () => {
    saveFavorites([{ path: 'a', type: 'dir' }])
    saveFavorites([{ path: 'b', type: 'file' }])
    expect(loadFavorites()).toEqual([{ path: 'b', type: 'file' }])
  })

  it('ignores corrupt / non-array storage instead of throwing', () => {
    localStorage.setItem(FAVORITES_KEY, '{not json')
    expect(loadFavorites()).toEqual([])
    localStorage.setItem(FAVORITES_KEY, '{"a":1}')
    expect(loadFavorites()).toEqual([])
    localStorage.setItem(FAVORITES_KEY, '[{"path":"ok","type":"file"},3,null,{"path":""},{"path":"x"}]')
    expect(loadFavorites()).toEqual([
      { path: 'ok', type: 'file' },
      // A missing/unknown kind falls back to the folder behaviour.
      { path: 'x', type: 'dir' },
    ])
  })

})

describe('favoriteKey', () => {
  it('folds case and trailing separators', () => {
    expect(favoriteKey('A/B/')).toBe('a/b')
    expect(favoriteKey('a\\b')).toBe('a/b')
    // A single-character root is left alone rather than becoming "".
    expect(favoriteKey('/')).toBe('/')
    expect(favoriteKey('')).toBe('')
  })
})

describe('favoriteLabel', () => {
  it('uses the last segment for folders and files alike', () => {
    expect(favoriteLabel('src/components')).toBe('components')
    expect(favoriteLabel('src/utils/path.ts')).toBe('path.ts')
  })

  it('handles trailing slashes, backslashes and roots', () => {
    expect(favoriteLabel('/home/u/proj/')).toBe('proj')
    expect(favoriteLabel('C:\\Users\\me\\a.md')).toBe('a.md')
    expect(favoriteLabel('/')).toBe('/')
    expect(favoriteLabel('')).toBe('/')
    expect(favoriteLabel('E:/')).toBe('E:')
  })
})
