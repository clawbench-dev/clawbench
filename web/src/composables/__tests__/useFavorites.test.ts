/**
 * Shared favorites state (composables/useFavorites).
 *
 * The storage helpers have their own tests (favorites.test.ts); this file pins
 * the behaviour the UI depends on: the list is module-level (two surfaces see
 * the same rows), the newest lands last for display-reversing callers, and
 * refresh() picks up changes another tab wrote to storage.
 */
import { describe, it, expect, beforeEach } from 'vitest'
import { useFavorites } from '@/composables/useFavorites'
import { useToast } from '@/composables/useToast'
import { FAVORITES_KEY } from '@/utils/fileManager'

describe('useFavorites (shared state)', () => {
  beforeEach(() => {
    localStorage.clear()
    useFavorites().refresh()
  })

  it('starts empty with no storage', () => {
    const { favorites } = useFavorites()
    expect(favorites.value).toEqual([])
  })

  it('appends with the given kind; two surfaces see the same ref', () => {
    const a = useFavorites()
    const b = useFavorites()
    a.addFavorite('docs', 'dir')
    b.addFavorite('src/a.ts', 'file')
    expect(b.favorites.value).toEqual([
      { path: 'docs', type: 'dir' },
      { path: 'src/a.ts', type: 'file' },
    ])
  })

  it('isFavorited folds case and separators, and rejects a second add', () => {
    const { addFavorite, isFavorited, favorites } = useFavorites()
    addFavorite('src/components', 'dir')
    expect(isFavorited('SRC/COMPONENTS/')).toBe(true)
    addFavorite('src/components', 'dir')
    expect(favorites.value).toHaveLength(1)
  })

  it('remove deletes by key and leaves an absent path untouched', () => {
    const { addFavorite, removeFavorite, favorites } = useFavorites()
    addFavorite('docs', 'dir')
    addFavorite('src/a.ts', 'file')
    removeFavorite('DOCS')
    expect(favorites.value).toEqual([{ path: 'src/a.ts', type: 'file' }])
    removeFavorite('never-added')
    expect(favorites.value).toEqual([{ path: 'src/a.ts', type: 'file' }])
  })

  it('refresh picks up rows written to storage after mount', () => {
    const { favorites } = useFavorites()
    expect(favorites.value).toEqual([])
    localStorage.setItem(FAVORITES_KEY, JSON.stringify([{ path: 'docs', type: 'dir' }]))
    useFavorites().refresh()
    expect(favorites.value).toEqual([{ path: 'docs', type: 'dir' }])
  })

  it('confirms both adding and removing with a toast', () => {
    const { addFavorite, removeFavorite } = useFavorites()
    const toast = useToast()
    toast.dismiss()

    addFavorite('docs', 'dir')
    expect(toast.visible.value).toBe(true)
    // Locale-dependent wording: assert it is a real message, not empty.
    expect(toast.message.value).not.toBe('')
    const addedMessage = toast.message.value

    toast.dismiss()
    removeFavorite('docs')
    expect(toast.visible.value).toBe(true)
    expect(toast.message.value).not.toBe('')
    expect(toast.message.value).not.toBe(addedMessage)
  })

  it('stays silent when removing something that is not bookmarked', () => {
    const toast = useToast()
    toast.dismiss()
    useFavorites().removeFavorite('never-added')
    expect(toast.visible.value).toBe(false)
  })

  it('does not toast when the same path is starred twice', () => {
    const { addFavorite } = useFavorites()
    const toast = useToast()
    addFavorite('docs', 'dir')
    toast.dismiss()

    addFavorite('docs', 'dir')
    expect(toast.visible.value).toBe(false)
  })

  it('caps the list, dropping exactly one (the oldest)', () => {
    const { addFavorite, favorites } = useFavorites()
    for (let i = 0; i < 50; i++) addFavorite(`/d${i}`, 'dir')
    addFavorite('latest', 'dir')
    expect(favorites.value).toHaveLength(50)
    expect(favorites.value[0]).toEqual({ path: '/d1', type: 'dir' })
    expect(favorites.value[49]).toEqual({ path: 'latest', type: 'dir' })
  })
})
