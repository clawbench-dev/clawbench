import { ref } from 'vue'

/**
 * Text-encoding preference for file preview and the full-screen file viewer.
 *
 * The server does the decoding (it returns UTF-8 text plus the `encoding` it
 * used); this module only carries the user's choice:
 *
 * - a per-file override, remembered by path (the user picked GBK for THIS
 *   file, so reopening it keeps GBK);
 * - nothing stored means "auto" — the server detects it and reports back.
 *
 * The list of encodings is mirrored from `internal/filex/encoding.go`
 * (encodingTable). Keep the two in the same order and spelling; the value is
 * what goes on the wire.
 */

export interface EncodingOption {
  /** Value sent as `?encoding=` and returned in the response. */
  value: string
  /** Short label shown in the dropdown. */
  label: string
}

/** "auto" = let the server detect. Never stored per file (it IS the default). */
export const ENCODING_AUTO = 'auto'

export const ENCODING_OPTIONS: EncodingOption[] = [
  { value: ENCODING_AUTO, label: 'Auto' },
  { value: 'UTF-8', label: 'UTF-8' },
  { value: 'GBK', label: 'GBK' },
  { value: 'GB18030', label: 'GB18030' },
  { value: 'Big5', label: 'Big5' },
  { value: 'UTF-16LE', label: 'UTF-16 LE' },
  { value: 'UTF-16BE', label: 'UTF-16 BE' },
  { value: 'Shift_JIS', label: 'Shift_JIS' },
  { value: 'EUC-KR', label: 'EUC-KR' },
  { value: 'EUC-JP', label: 'EUC-JP' },
  { value: 'ISO-8859-1', label: 'ISO-8859-1' },
  { value: 'ISO-8859-2', label: 'ISO-8859-2' },
  { value: 'ISO-8859-5', label: 'ISO-8859-5' },
  { value: 'ISO-8859-6', label: 'ISO-8859-6' },
  { value: 'ISO-8859-7', label: 'ISO-8859-7' },
  { value: 'ISO-8859-8', label: 'ISO-8859-8' },
  { value: 'ISO-8859-9', label: 'ISO-8859-9' },
  { value: 'Windows-1250', label: 'Windows-1250' },
  { value: 'Windows-1251', label: 'Windows-1251' },
  { value: 'Windows-1252', label: 'Windows-1252' },
  { value: 'Windows-1253', label: 'Windows-1253' },
  { value: 'Windows-1254', label: 'Windows-1254' },
  { value: 'Windows-1255', label: 'Windows-1255' },
  { value: 'Windows-1256', label: 'Windows-1256' },
  { value: 'KOI8-R', label: 'KOI8-R' },
]

const STORAGE_KEY = 'clawbench-file-encoding-by-path'

/** path -> encoding label (canonical). Only explicit picks are stored. */
type EncodingMap = Record<string, string>

/**
 * The project a project-relative path belongs to. `README.md` exists in every
 * project, so a relative key must carry the project root or one project's
 * GBK pick would be applied to another project's file of the same name.
 * Absolute (project-external) paths are globally unique and need no prefix.
 */
let projectRoot = ''

/** Called by the store whenever the active project changes. */
export function setEncodingProjectRoot(root: string): void {
  projectRoot = root || ''
  encodingRevision.value += 1
}

/** Normalize a path for use as a key: forward slashes, no leading "./". */
function normalizeKey(path: string): string {
  return path.replace(/\\/g, '/').replace(/^\.\//, '')
}

function storageKey(path: string): string {
  const normalized = normalizeKey(path)
  const isAbs = normalized.startsWith('/') || /^[A-Za-z]:\//.test(normalized) || normalized.startsWith('//')
  if (isAbs || !projectRoot) return normalized
  return `${normalizeKey(projectRoot)}::${normalized}`
}

function loadMap(): EncodingMap {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return {}
    const parsed = JSON.parse(raw)
    return parsed && typeof parsed === 'object' ? parsed as EncodingMap : {}
  } catch {
    return {}
  }
}

let map: EncodingMap = loadMap()

/** Bumped whenever a pick changes, so views can react (a select bound to it). */
export const encodingRevision = ref(0)

function persist(): void {
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(map))
  } catch {
    // ignore quota / privacy-mode failures: the choice still applies this session
  }
}

/**
 * The encoding to request for `path`: the user's remembered pick, or "auto".
 * Accepts a project-relative or absolute path; both are stored as given.
 */
export function getPreferredEncoding(path: string | null | undefined): string {
  if (!path) return ENCODING_AUTO
  return map[storageKey(path)] || ENCODING_AUTO
}

/** Remember (or clear, when "auto") the encoding for one file. */
export function setPreferredEncoding(path: string, encoding: string): void {
  if (!path) return
  const key = storageKey(path)
  if (!encoding || encoding === ENCODING_AUTO) {
    delete map[key]
  } else {
    map[key] = encoding
  }
  persist()
  encodingRevision.value += 1
}

/** Drop a file's remembered encoding (used when a file is renamed/deleted). */
export function clearPreferredEncoding(path: string): void {
  if (!path) return
  const key = storageKey(path)
  if (!(key in map)) return
  delete map[key]
  persist()
  encodingRevision.value += 1
}

/** Test hook: reset the in-memory map from storage. */
export function reloadEncodingPreferences(): void {
  map = loadMap()
  encodingRevision.value += 1
}
