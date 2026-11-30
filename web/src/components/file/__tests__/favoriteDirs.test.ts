/**
 * Favorite (bookmarked) directories — pure storage helpers.
 *
 * The menu itself is covered by FileManagerContent.favorite.test.ts; this file
 * pins the storage contract: paths round-trip verbatim, corrupt/absent/
 * unavailable storage never throws, and the label is the last path segment.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import {
  FAVORITE_DIRS_KEY,
  loadFavoriteDirs,
  saveFavoriteDirs,
  favoriteDirLabel,
} from '@/utils/fileManager'

describe('favorite directories storage', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  it('returns [] when nothing is stored', () => {
    expect(loadFavoriteDirs()).toEqual([])
  })

  it('round-trips the list verbatim (oldest first, original form)', () => {
    const list = ['src', 'E:\\Work\\Project']
    expect(saveFavoriteDirs(list)).toBe(list)
    expect(loadFavoriteDirs()).toEqual(list)
  })

  it('replaces the previous list rather than appending', () => {
    saveFavoriteDirs(['a', 'b'])
    saveFavoriteDirs(['c'])
    expect(loadFavoriteDirs()).toEqual(['c'])
  })

  it('saves an empty list (clearing every bookmark)', () => {
    saveFavoriteDirs(['a'])
    saveFavoriteDirs([])
    expect(loadFavoriteDirs()).toEqual([])
  })

  it('ignores corrupt / non-array storage instead of throwing', () => {
    localStorage.setItem(FAVORITE_DIRS_KEY, '{not json')
    expect(loadFavoriteDirs()).toEqual([])
    localStorage.setItem(FAVORITE_DIRS_KEY, '{"a":1}')
    expect(loadFavoriteDirs()).toEqual([])
    localStorage.setItem(FAVORITE_DIRS_KEY, '["ok", 3, null, ""]')
    expect(loadFavoriteDirs()).toEqual(['ok'])
  })
})

describe('favoriteDirLabel', () => {
  it('uses the last segment', () => {
    expect(favoriteDirLabel('src/components')).toBe('components')
    expect(favoriteDirLabel('src')).toBe('src')
  })

  it('handles trailing slashes, backslashes and roots', () => {
    expect(favoriteDirLabel('/home/u/proj/')).toBe('proj')
    expect(favoriteDirLabel('C:\\Users\\me')).toBe('me')
    expect(favoriteDirLabel('/')).toBe('/')
    expect(favoriteDirLabel('')).toBe('/')
    expect(favoriteDirLabel('E:/')).toBe('E:')
  })
})
