/**
 * Favorites (bookmarked folders and files) — one shared list for every surface
 * that shows or edits it.
 *
 * The list lives in localStorage, but two independent panels render it (the
 * file manager's dialog and the recent-files view's empty state). A per-component
 * copy would go stale the moment the other panel stars something, so the state
 * is module-level and both read the same ref.
 *
 * `refresh()` re-reads storage: another tab can change the list, and a surface
 * that is about to show it should not display yesterday's copy.
 */
import { ref } from 'vue'
import i18n from '@/i18n'
import { useToast } from '@/composables/useToast'
import {
  loadFavorites,
  saveFavorites,
  favoriteKey,
  MAX_FAVORITES,
  type FavoriteEntry,
  type FavoriteType,
} from '@/utils/fileManager'

const favorites = ref<FavoriteEntry[]>([])

function refresh(): void {
  try {
    favorites.value = loadFavorites()
  } catch {
    // A storage layer that throws (private mode) keeps the in-memory list.
  }
}

function isFavorited(path: string): boolean {
  const key = favoriteKey(path)
  return favorites.value.some(e => favoriteKey(e.path) === key)
}

function addFavorite(path: string, type: FavoriteType): void {
  if (!path || isFavorited(path)) return
  // Oldest first; the UI reverses for display so the newest sits on top.
  // Past the cap exactly one (the oldest) is dropped, never a batch.
  const entry: FavoriteEntry = { path, type: type === 'file' ? 'file' : 'dir' }
  const next: FavoriteEntry[] = [...favorites.value, entry]
  if (next.length > MAX_FAVORITES) next.splice(0, next.length - MAX_FAVORITES)
  favorites.value = saveFavorites(next)
  // Confirmation lives here rather than at each call site: starring happens
  // from the row, the context menu and the dialog, and one of them would
  // otherwise stay silent.
  useToast().show(i18n.global.t('file.favorite.added'), { icon: 'star', type: 'success', duration: 1500 })
}

function removeFavorite(path: string): void {
  const key = favoriteKey(path)
  const next = favorites.value.filter(e => favoriteKey(e.path) !== key)
  if (next.length === favorites.value.length) return
  favorites.value = saveFavorites(next)
  // Same rule as adding: one toast for every entry point. Removing something
  // that was not bookmarked stays silent (nothing changed).
  useToast().show(i18n.global.t('file.favorite.removed'), { icon: 'star', type: 'info', duration: 1500 })
}

export function useFavorites() {
  return { favorites, refresh, isFavorited, addFavorite, removeFavorite }
}
