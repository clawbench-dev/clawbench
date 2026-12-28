import { getFileType } from './fileType'
import { normalizeSlashes, uncShareRoot, baseName } from './path'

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
  /** Size of the archive file itself, in bytes. */
  size?: number
  /** Modified time of the archive file itself (RFC3339). */
  modified?: string
  entries: ArchiveEntry[]
  truncated: boolean
}

/** Build the listing URL for an archive path (relative or absolute). */
export function buildArchiveListUrl(path: string): string {
  return `/api/file/archive/list?path=${encodeURIComponent(path)}`
}

/**
 * Whether the path names an archive FILE itself (its last segment is an
 * archive), as opposed to an entry inside one.
 *
 * An archive file is a regular file on disk: opening it shows the archive's
 * own details and browsing inside is an explicit action. The directory probe
 * (`/api/dir`) cannot tell the two apart — the backend lists the archive root
 * as a directory — so callers use this to skip that probe.
 */
export function isArchiveFilePath(path: string): boolean {
  if (!path) return false
  // A trailing separator means "look inside" — that is a directory target.
  if (/[\\/]$/.test(path)) return false
  return Boolean(getFileType(baseName(path)).isArchive)
}

/** Whether a path points inside an archive (including the archive itself). */
export function isArchiveVirtualPath(path: string): boolean {
  if (!path) return false
  return path.split(/[\\/]+/).filter(Boolean).some(seg => Boolean(getFileType(seg).isArchive))
}

/**
 * For a virtual archive path, the real directory the file watcher should watch
 * (the archive's parent directory). Non-archive paths are returned unchanged.
 * Handles project-relative paths, POSIX absolute paths, Windows drive paths
 * (`C:/data/a.zip/inner`) and UNC shares (`//server/share/a.zip/inner`) — the
 * share/drive root prefix is preserved, not collapsed.
 */
export function archiveWatchDir(path: string): string {
  if (!path) return path
  const normalized = normalizeSlashes(path)

  // UNC path: `//server/share` is the volume root and must survive. The
  // archive segment is searched in the path below the share, never in the
  // server/share names themselves.
  const unc = uncShareRoot(path)
  if (unc) {
    const remainder = normalized.slice(unc.length).replace(/^\/+/, '')
    const segs = remainder.split('/').filter(Boolean)
    const archiveIdx = segs.findIndex(seg => Boolean(getFileType(seg).isArchive))
    if (archiveIdx < 0) return path
    const parent = segs.slice(0, archiveIdx)
    return parent.length ? `${unc}/${parent.join('/')}` : unc
  }

  const segs = normalized.split('/').filter(Boolean)
  const archiveIdx = segs.findIndex(seg => Boolean(getFileType(seg).isArchive))
  if (archiveIdx < 0) return path
  const parent = segs.slice(0, archiveIdx)

  // Windows drive root (`C:/data/a.zip`) keeps its drive letter.
  const drive = /^[A-Za-z]:/.exec(normalized)
  if (drive) {
    const driveIdx = segs.findIndex(seg => /^[A-Za-z]:$/.test(seg))
    const below = segs.slice(0, archiveIdx).filter((_, i) => i !== driveIdx)
    return below.length ? `${drive[0]}/${below.join('/')}` : `${drive[0]}/`
  }
  if (normalized.startsWith('/')) return '/' + parent.join('/')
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
