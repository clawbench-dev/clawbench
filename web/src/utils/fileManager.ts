/**
 * Pure utility functions extracted from FileManagerContent.vue.
 * These are independent of Vue reactivity and can be tested in isolation.
 */

import { reactive } from 'vue'
import { getFileType } from './fileType'
import { joinPath } from './path'

// ── View mode persistence ──

export type ViewMode = 'list' | 'grid'
export const VIEW_MODE_KEY = 'clawbench-file-view'

export function loadViewMode(): ViewMode {
  const stored = localStorage.getItem(VIEW_MODE_KEY)
  if (stored === 'list' || stored === 'grid') return stored
  return 'list'
}

export function saveViewMode(mode: ViewMode): void {
  localStorage.setItem(VIEW_MODE_KEY, mode)
}

// ── Favorites (folders and files) ──
//
// Paths the user jumps back to often, kept in localStorage (same place as the
// view mode): the list survives reloads and follows the device, not the project.
// A path is stored verbatim in the form the manager navigates by — project
// relative inside the project, absolute when browsing outside it — so a jump
// enters the exact same resolve/normalize path as the breadcrumb and the jump
// dialog. `type` only drives the menu icon (a file jump reveals the file in its
// folder; a folder jump opens it), never the path itself.

export type FavoriteType = 'file' | 'dir'

export interface FavoriteEntry {
  path: string
  type: FavoriteType
}

const FAVORITES_KEY = 'clawbench-file-favorites'
const MAX_FAVORITES = 50

/** Read the stored list; corrupt or missing data yields an empty list. */
export function loadFavorites(): FavoriteEntry[] {
  let raw: string | null
  try {
    raw = localStorage.getItem(FAVORITES_KEY)
  } catch {
    // Private-mode / storage-disabled browsers throw on access.
    return []
  }
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    const out: FavoriteEntry[] = []
    for (const item of parsed) {
      // Legacy shape: a bare path string was always a folder.
      if (typeof item === 'string') {
        if (item) out.push({ path: item, type: 'dir' })
        continue
      }
      if (!item || typeof item !== 'object') continue
      const path = (item as { path?: unknown }).path
      if (typeof path !== 'string' || !path) continue
      const type = (item as { type?: unknown }).type === 'file' ? 'file' : 'dir'
      out.push({ path, type })
    }
    return out
  } catch {
    return []
  }
}

/** Persist `entries` (oldest first) and return them, for `list = save(...)`. */
export function saveFavorites(entries: FavoriteEntry[]): FavoriteEntry[] {
  try {
    localStorage.setItem(FAVORITES_KEY, JSON.stringify(entries))
  } catch {
    // Storage full / disabled: the in-memory list still drives this session.
  }
  return entries
}

/**
 * Normalize a path for bookmark COMPARISON only, never for storage or
 * navigation: one separator style, no trailing slash, case-folded (Windows and
 * macOS file systems are case-insensitive by default, so `/Home` and `/home`
 * are the same folder there).
 */
export function favoriteKey(path: string): string {
  let p = (path || '').replace(/\\/g, '/')
  if (p.length > 1) p = p.replace(/\/+$/, '')
  return p.toLowerCase()
}

/** Display name for a bookmark: the last segment, "/" for a filesystem root. */
export function favoriteLabel(path: string): string {
  const p = (path || '').replace(/\\/g, '/').replace(/\/+$/, '')
  if (!p) return '/'
  const idx = p.lastIndexOf('/')
  return (idx >= 0 ? p.slice(idx + 1) : p) || '/'
}

export { FAVORITES_KEY, MAX_FAVORITES }

// ── Thumbnail URL generation ──

export function buildThumbUrl(currentDir: string, entryName: string, width = 200): string {
  const path = joinPath(currentDir, entryName)
  return `/api/fs/thumb?target=${encodeURIComponent(path)}&w=${width}`
}

// ── File type detection helpers ──

export function isImage(entry: { type: string; name: string }): boolean {
  return entry.type === 'image' || !!getFileType(entry.name).isImage
}

export function isAudio(entry: { type: string; name: string }): boolean {
  return !!getFileType(entry.name).isAudio
}

export function isVideo(entry: { type: string; name: string }): boolean {
  return !!getFileType(entry.name).isVideo
}

// ── Thumbnail eligibility ──
// Extensions the backend thumbnail API can decode. It registers png/jpeg/gif
// from the stdlib plus `golang.org/x/image/webp` (meeting key frames are WebP),
// so WebP belongs here even though the decoder is read-only. SVG, AVIF, BMP,
// TIFF and PDF have no decoder — requesting them is a guaranteed 404.

export const THUMBABLE_EXTS = new Set(['.png', '.jpg', '.jpeg', '.gif', '.webp'])

export function isThumbable(entry: { type: string; name: string }): boolean {
  // Blacklist rather than whitelist: any non-directory entry is eligible, so a
  // new backend entry type is not silently stripped of its thumbnail.
  if (entry.type === 'dir') return false
  const name = entry.name.toLowerCase()
  for (const ext of THUMBABLE_EXTS) {
    if (name.endsWith(ext)) return true
  }
  return false
}

/** Check if a file path is thumbable based on its extension (path-based variant of isThumbable). */
export function isThumbableExt(path: string): boolean {
  const lower = path.toLowerCase()
  for (const ext of THUMBABLE_EXTS) {
    if (lower.endsWith(ext)) return true
  }
  return false
}

// ── File size formatting ──

export function formatSize(size: number | null | undefined): string {
  if (size == null) return ''
  if (size < 1024) return size + ' B'
  if (size < 1024 * 1024) return (size / 1024).toFixed(1) + ' K'
  return (size / (1024 * 1024)).toFixed(1) + ' M'
}

/**
 * Build a numbered name for same-name conflict auto-resolution, matching the
 * backend upload auto-numbering (name_1.ext, name_2.ext, …) for ordinary names.
 * index must be >= 1. Unlike the backend, hidden files like ".env" are treated
 * as extensionless (".env_1") — an intentional, friendlier choice.
 */
export function numberedName(baseName: string, index: number): string {
  const lastDot = baseName.lastIndexOf('.')
  if (lastDot <= 0) {
    return `${baseName}_${index}`
  }
  const nameWithoutExt = baseName.slice(0, lastDot)
  const ext = baseName.slice(lastDot)
  return `${nameWithoutExt}_${index}${ext}`
}

// ── Multi-select state factory ──

export interface MultiSelectState {
  active: boolean
  selected: Set<string>
}

export function createMultiSelect() {
  const state = reactive<MultiSelectState>({
    active: false,
    selected: new Set<string>(),
  })

  function enterMultiSelect() {
    state.active = true
    state.selected.clear()
  }

  /**
   * Activate multi-select while preserving any existing selection.
   * Used by PC Ctrl/Cmd+click: entering multi-select from a single-selected
   * item must keep the previously selected files in the batch.
   */
  function enterMultiSelectKeepSelection() {
    state.active = true
  }

  function exitMultiSelect() {
    state.active = false
    state.selected.clear()
  }

  function toggleSelect(path: string) {
    if (state.selected.has(path)) {
      state.selected.delete(path)
    } else {
      state.selected.add(path)
    }
  }

  return { state, enterMultiSelect, enterMultiSelectKeepSelection, exitMultiSelect, toggleSelect }
}

// ── Clipboard state factory ──

export interface ClipboardEntry {
  name: string
  path: string
  type: string
}

export interface ClipboardState {
  entries: ClipboardEntry[]
  isCut: boolean
}

export function createClipboard() {
  const clipboard = reactive<ClipboardState>({ entries: [], isCut: false })

  function copy(entries: ClipboardEntry[]) {
    clipboard.entries = entries
    clipboard.isCut = false
  }

  function cut(entries: ClipboardEntry[]) {
    clipboard.entries = entries
    clipboard.isCut = true
  }

  function clear() {
    clipboard.entries = []
    clipboard.isCut = false
  }

  return { clipboard, copy, cut, clear }
}

// ── Click handler logic (pure function) ──

export interface ClickResult {
  action: 'navigate' | 'select' | 'toggle'
  path: string
}

export function resolveClickAction(
  multiSelectActive: boolean,
  itemType: string,
  path: string,
): ClickResult {
  if (multiSelectActive) {
    return { action: 'toggle', path }
  }
  if (itemType === 'dir') {
    return { action: 'navigate', path }
  }
  return { action: 'select', path }
}
