/**
 * Dragging files OUT of the app onto the OS desktop.
 *
 * One drag does both: the in-app drop (attach to chat / move into a folder)
 * reads the attach payload, and the SAME drag dropped on the OS desktop
 * downloads the file. Two transports, because the OSes differ:
 * - Windows / macOS (browser and Electron alike — same Chromium engine code):
 *   the non-standard `DownloadURL` data type. Chromium remembers
 *   `mime:filename:url` and downloads that URL to the drop target itself. Only
 *   ONE entry is supported (a single `download_metadata`), so a multi-file drag
 *   becomes one zip URL (`GET /api/file/archive?path=…`).
 * - Linux: Chromium ignores `DownloadURL` entirely. In the desktop shell the
 *   drag-out is therefore the explicit Alt gesture — the main process streams
 *   the files to a temp dir and starts a real native drag
 *   (`webContents.startDrag`). In a plain Linux browser there is no way out.
 */

import { buildLocalFileUrl } from '@/utils/download'

export const DOWNLOAD_URL_MIME = 'DownloadURL'

/** One item to drag out: its path (project-relative or absolute) and name. */
export interface DragOutFile {
  path: string
  name: string
  /** A directory can only be dragged out as a zip archive. */
  isDir?: boolean
}

/** A rough MIME guess for the DownloadURL prefix. The drop target rarely
 *  needs it, but Chromium uses it to synthesise a file name when the entry
 *  lacks one, so `application/octet-stream` is a safe default. */
export function guessMimeForName(name: string): string {
  const ext = (name.split('.').pop() || '').toLowerCase()
  switch (ext) {
    case 'png': return 'image/png'
    case 'jpg':
    case 'jpeg': return 'image/jpeg'
    case 'gif': return 'image/gif'
    case 'webp': return 'image/webp'
    case 'svg': return 'image/svg+xml'
    case 'pdf': return 'application/pdf'
    case 'txt':
    case 'md': return 'text/plain'
    case 'json': return 'application/json'
    case 'zip': return 'application/zip'
    default: return 'application/octet-stream'
  }
}

/**
 * How a file drag can reach the OS desktop in the current host.
 *
 * Chromium only honours the `DownloadURL` drag type on Windows and macOS — the
 * same rule applies in the browser and in the Electron shell (both are the same
 * engine code). So everywhere except a Linux desktop shell, one drag is both an
 * internal attach/move AND a drag-out.
 *
 * On a Linux desktop shell `DownloadURL` does nothing, so the drag-out is the
 * explicit Alt gesture: the main process streams the files and starts a real
 * native drag (that path is Electron's own and works on Linux too).
 *
 * `none` still leaves the normal internal attach/move drag in place.
 */
export type DragOutMode = 'downloadurl' | 'native' | 'none'

export function dragOutMode(opts: { isElectron: boolean; isLinux: boolean; altKey: boolean }): DragOutMode {
  if (opts.isElectron && opts.isLinux) return opts.altKey ? 'native' : 'none'
  return 'downloadurl'
}

/** Zip URL for a set of paths (the GET form of /api/file/archive). */
function buildArchiveUrl(files: DragOutFile[]): string {
  const params = files.map(f => `path=${encodeURIComponent(f.path)}`).join('&')
  return `${location.origin}/api/file/archive?${params}`
}

/**
 * The URL a browser should download when the drag lands on the desktop.
 *
 * One file → its raw download URL; several files → one zip of all of them (a
 * single DownloadURL entry can only name one resource). Directories are not
 * supported and return null, as does an empty list.
 */
export function buildDragOutUrl(files: DragOutFile[]): { url: string; name: string; mime: string } | null {
  if (!files.length || files.some(f => f.isDir)) return null
  if (files.length === 1) {
    const f = files[0]
    const rel = buildLocalFileUrl(f.path, { download: true })
    const url = rel.startsWith('http') ? rel : `${location.origin}${rel}`
    return { url, name: f.name, mime: guessMimeForName(f.name) }
  }
  return {
    url: buildArchiveUrl(files),
    name: `clawbench-${files.length}-files.zip`,
    mime: 'application/zip',
  }
}

/**
 * Write the `DownloadURL` entry onto a drag's dataTransfer.
 *
 * Value format is Chromium's own: `<mime>:<filename>:<url>`. A filename with a
 * colon would break the split, so colons are replaced. Returns false when the
 * event carries no dataTransfer (synthetic events) so the caller can skip.
 */
export function setDownloadUrlDragData(dt: DataTransfer | null | undefined, target: { url: string; name: string; mime: string } | null): boolean {
  if (!dt || !target) return false
  try {
    const safeName = target.name.replace(/:/g, '_')
    dt.setData(DOWNLOAD_URL_MIME, `${target.mime}:${safeName}:${target.url}`)
    return true
  } catch {
    return false
  }
}
