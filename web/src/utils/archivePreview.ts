import { getFileType } from './fileType'

/** One file inside an archive (mirrors filex.ArchiveEntry). */
export interface ArchiveEntry {
  index: number
  name: string
  size: number
}

/** Response of GET /api/file/archive/list. */
export interface ArchiveListingResponse {
  name: string
  path: string
  format: string
  entries: ArchiveEntry[]
  truncated: boolean
}

/** Response of GET /api/file/archive/entry (JSON preview mode). */
export interface ArchiveEntryContentResponse {
  name: string
  path: string
  index: number
  size: number
  content: string
  isBinary: boolean
  truncated: boolean
}

/** Response of POST /api/file/archive/extract. */
export interface ArchiveExtractResponse {
  ok: boolean
  dest: string
  name: string
  files: number
  bytes: number
}

/** How an archive entry is previewed in the browser. */
export type ArchiveEntryPreviewKind = 'image' | 'audio' | 'video' | 'text'

/** Build the listing URL for an archive path (relative or absolute). */
export function buildArchiveListUrl(path: string): string {
  return `/api/file/archive/list?path=${encodeURIComponent(path)}`
}

/** Build the entry URL. `raw` returns the entry bytes; `download` forces an attachment. */
export function buildArchiveEntryUrl(
  path: string,
  index: number,
  opts: { raw?: boolean; download?: boolean } = {},
): string {
  const params = new URLSearchParams({ path, index: String(index) })
  if (opts.raw) params.set('raw', '1')
  if (opts.download) params.set('download', '1')
  return `/api/file/archive/entry?${params.toString()}`
}

/**
 * Classify how an entry can be previewed. Raster images and audio/video are
 * loaded from the raw endpoint; SVG and everything else go through the JSON
 * text endpoint (SVG is text and is never served inline for safety).
 */
export function archiveEntryPreviewKind(name: string): ArchiveEntryPreviewKind {
  const fileType = getFileType(name || '')
  const lower = (name || '').toLowerCase()
  if (fileType.isImage && !lower.endsWith('.svg')) return 'image'
  if (fileType.isAudio) return 'audio'
  if (fileType.isVideo) return 'video'
  return 'text'
}

/** Whether a path points inside an archive (including the archive itself). */
export function isArchiveVirtualPath(path: string): boolean {
  if (!path) return false
  return path.split(/[\\/]+/).filter(Boolean).some(seg => Boolean(getFileType(seg).isArchive))
}

/**
 * For a virtual archive path, the real directory the file watcher should watch
 * (the archive's parent directory). Non-archive paths are returned unchanged.
 */
export function archiveWatchDir(path: string): string {
  if (!path) return path
  const segments = path.split(/[\\/]+/).filter(Boolean)
  const idx = segments.findIndex(seg => Boolean(getFileType(seg).isArchive))
  if (idx < 0) return path
  const parent = segments.slice(0, idx)
  if (path.startsWith('/')) return '/' + parent.join('/')
  return parent.join('/')
}

/** Whether a path points to a file INSIDE an archive (not the archive itself). */
export function isInsideArchive(path: string): boolean {
  if (!path) return false
  const segments = path.split(/[\\/]+/).filter(Boolean)
  for (let i = 0; i < segments.length - 1; i++) {
    if (getFileType(segments[i]).isArchive) return true
  }
  return false
}
