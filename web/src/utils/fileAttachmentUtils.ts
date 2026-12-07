/**
 * Pure functions extracted from FileAttachmentList.vue for testability.
 */

/** FileEntry represents a file, directory, external URL, quoted snippet, or an
 *  item dragged out of a hosted app.
 *
 * `kind` distinguishes four shapes:
 * - "file" (default): a local path;
 * - "url": an external address in `url`, never treated as a filesystem path by
 *   the backend;
 * - "quote": a quoted snippet — its payload is `text` + `note`, and `path` is
 *   only a human-readable label (empty for a quote taken from a chat message),
 *   so it is likewise never resolved as a path.
 * - "item": one structured thing dragged out of a hosted app (a todo, a task,
 *   a mail row) — `title` + `subtitle` + `text` + `images`. It has NO path at
 *   all, so it must never reach path resolution either. */
export interface FileEntry {
  path: string
  isDir?: boolean
  startLine?: number
  endLine?: number
  kind?: 'file' | 'url' | 'quote' | 'item'
  url?: string
  /** Quote-only: stable identity, used to edit the annotation after sending. */
  id?: string
  /** Quote-only: the quoted content, verbatim. */
  text?: string
  /** Quote-only: the user's annotation. */
  note?: string
  /** Quote-only: fence language (e.g. "go", "issue"). */
  language?: string
  /**
   * Quote-only: where the quote came from ('file' | 'url' | 'message' |
   * 'selection' | 'terminal'). Persisted so the detail drawer can label a sent
   * quote correctly after a reload — inference alone cannot distinguish a
   * terminal quote from a chat quote (both carry no url and no path).
   */
  sourceKind?: 'file' | 'url' | 'message' | 'selection' | 'terminal' | 'meeting' | 'mail'
  /**
   * Quote-only source locators: MACHINE-readable keys that both the jump handler
   * and the AI prompt use to find the origin. The human-readable name goes in
   * `path` (which is documented as a label, not a path).
   *
   * An OPEN key/value bag rather than one field per source. One field per source
   * meant every new source touched ~14 places (Go struct, Go classifier, Go
   * renderer, Go validator, this mirror, four TS converters, the type resolver,
   * the jump handler, …), and each one was a silent-drop hazard: `mailId` and
   * `sourceDir` shipped without a copy line in the normalizer, so their jump
   * targets were gone after a single render.
   *
   * Keys are the same vocabulary the prompt renders, so `locators.task === '12'`
   * on the wire is `task: 12` in the prompt. Known keys are listed in
   * `QUOTE_LOCATOR_KEYS` for autocomplete; unknown keys are carried through
   * untouched, which is what makes a new source need no change here at all.
   *
   * Persisted rather than re-derived because the quoted text carries no trace of
   * them: after a reload nothing else identifies which commit, task or message a
   * sent quote came from.
   */
  locators?: Record<string, string>
  /** Item-only: the display title ("把导出功能补上"). */
  title?: string
  /** Item-only: the app's one-line secondary label ("待办 · 未完成"). */
  subtitle?: string
  /**
   * Item-only: the pictures the item carries, in the app's order.
   *
   * A LIST because one item can legitimately own several pictures. The card
   * shows only the first (a card is one row tall), the AI is given all of them
   * — dropping the rest here would lose content the user thinks they attached.
   */
  images?: string[]
  /**
   * Item-only: the hosted app this item came from. Clicking the card opens it.
   *
   * Stamped by the platform, never by the page: an app must not be able to make
   * its card open a different app. Persisted with the message so a card from a
   * reloaded conversation still opens the right app.
   */
  appId?: string
}

/** Whether an entry is a structured item dragged out of a hosted app. */
export function isItemEntry(f: FileEntry): boolean {
  return f.kind === 'item'
}

/** Whether an entry is a quoted snippet rather than a file or URL. */
export function isQuoteEntry(f: FileEntry): boolean {
  return f.kind === 'quote'
}

/** Whether an entry is an external URL rather than a local path. */
export function isUrlEntry(f: FileEntry): boolean {
  return f.kind === 'url' && !!f.url
}

/**
 * Whether a URL is safe to bind to an anchor href.
 *
 * URL entries are persisted and re-rendered after a reload, so the address is
 * data rather than something the user just typed. Only http(s) is allowed:
 * `javascript:`/`data:` in an href would execute on click. Anything else is
 * rendered as inert text instead of a link.
 */
export function isSafeExternalUrl(url: string | undefined): boolean {
  if (!url) return false
  try {
    const parsed = new URL(url, window.location.origin)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:'
  } catch {
    return false
  }
}

/** Normalize a file entry to FileEntry format.
 *  Backend returns FileEntry[] (new) or string[] (legacy), local push uses [{path: "..."}]. */
export function normalizeFileEntry(f: string | FileEntry): FileEntry {
  if (typeof f === 'string') return { path: f, isDir: false }
  return {
    path: f.path || '',
    isDir: f.isDir ?? false,
    startLine: f.startLine,
    endLine: f.endLine,
    // Preserve URL attachments: dropping kind/url here would silently turn a
    // URL into a bogus local path.
    ...(f.kind ? { kind: f.kind } : {}),
    ...(f.url ? { url: f.url } : {}),
    // Quote payloads must survive too. This function runs on EVERY render and
    // dedupe pass, so dropping them here loses the quoted text and annotation
    // silently — the card would render blank and the AI would receive nothing.
    ...(f.id ? { id: f.id } : {}),
    ...(f.text !== undefined ? { text: f.text } : {}),
    ...(f.note !== undefined ? { note: f.note } : {}),
    ...(f.language ? { language: f.language } : {}),
    // The source kind decides how the drawer labels the quote. Dropping it here
    // (this runs on every render and dedupe pass) silently degrades a terminal
    // quote to a "chat message" label after a reload.
    ...(f.sourceKind ? { sourceKind: f.sourceKind } : {}),
    // Source locators, copied WHOLE. This used to enumerate each locator by
    // name, which is exactly how `mailId` and `sourceDir` were silently lost
    // when they were introduced — the card still rendered and still sent, and
    // only the jump target was gone. Copying the bag means a new locator key
    // survives without anyone remembering to add a line here.
    ...(f.locators ? { locators: { ...f.locators } } : {}),
    // Item payloads: dropping title/subtitle/images here would leave a card
    // that renders as an empty pill in the composer and sends nothing — the
    // same silent-loss shape as the quote fields above.
    ...(f.title ? { title: f.title } : {}),
    ...(f.subtitle ? { subtitle: f.subtitle } : {}),
    ...(f.images?.length ? { images: [...f.images] } : {}),
    ...(f.appId ? { appId: f.appId } : {}),
  }
}

/** Check if a path points to an uploaded file (in .clawbench/uploads/). */
export function isUploadPath(path: string): boolean {
  return path.startsWith('.clawbench/uploads/') || path.startsWith('.clawbench\\uploads\\')
}

/** Common image file extensions. */
const IMAGE_EXTENSIONS = ['.png', '.jpg', '.jpeg', '.gif', '.webp', '.svg', '.bmp', '.ico', '.tiff', '.tif', '.avif']

/** Check if a path points to an image file based on its extension. */
export function isImageFile(path: string | null | undefined): boolean {
  if (!path) return false
  const lower = path.toLowerCase()
  return IMAGE_EXTENSIONS.some(ext => lower.endsWith(ext))
}

/** Composite identity of an entry: a path can carry multiple independent
 *  line-range references, so dedupe/merge by (path, startLine ?? 0, endLine ?? 0). */
/**
 * Stable identity of an attachment entry, as used for dedupe and for deciding
 * whether two attachment lists describe the same thing.
 *
 * Exported because the queue editor has to answer "did the user change the
 * attachments?" and must use exactly the same notion of identity as the send
 * path — two different notions would report a change for a list the dedupe
 * considers identical (and vice versa).
 */
export function fileEntryKey(f: FileEntry): string {
  // URL entries dedupe by their address; local entries by path + line range.
  if (isUrlEntry(f)) return `url|${f.url}`
  // Quotes dedupe by their stable id. Two quotes of the SAME range with
  // different text/notes are genuinely different attachments and must both
  // survive, so path+range would be wrong here.
  if (isQuoteEntry(f)) return `quote|${f.id ?? ''}|${f.path}|${f.startLine ?? 0}|${f.endLine ?? 0}|${f.text ?? ''}`
  // Items have no path: two different todos may share a title, so identity is
  // the whole payload. Mirrors model.FileEntryIdentity (internal/model/chat.go).
  if (isItemEntry(f)) {
    // The source app is part of the identity: two apps may stage an item with
    // the same title, and clicking them must not both open the same app.
    return `item|${f.appId ?? ''}|${f.title ?? ''}|${f.subtitle ?? ''}|${f.text ?? ''}|${(f.images ?? []).join(',')}`
  }
  return `${f.path}|${f.startLine ?? 0}|${f.endLine ?? 0}`
}

/**
 * Deduplicate file entries by their composite key (path + line range).
 * Distinct line ranges of the same path are all kept; exact duplicates collapse.
 */
export function dedupeFiles(files: FileEntry[]): FileEntry[] {
  const result: FileEntry[] = []
  const seen = new Set<string>()
  for (const f of files) {
    const key = fileEntryKey(normalizeFileEntry(f))
    if (seen.has(key)) continue
    seen.add(key)
    result.push(normalizeFileEntry(f))
  }
  return result
}

/**
 * Build the attachment payload for a send from the two attachment sources.
 *
 * `uploaded` are in-flight uploads (path only); `attached` are context
 * attachments, which may carry line ranges OR be URL entries (kind='url').
 * Entries must be spread through unchanged — rebuilding them field-by-field
 * drops kind/url and turns a URL into a bogus local path that the backend
 * rejects with 404.
 *
 * Returns the deduped entry list plus the legacy filePaths channel.
 */
export function buildSendPayload(
  uploaded: FileEntry[],
  attached: FileEntry[],
): { allFiles: FileEntry[]; filePaths: string[] } {
  const uploadedEntries = uploaded.filter(f => f.path).map(f => ({ path: f.path, isDir: false }))
  const attachedEntries = attached.map(f => ({ ...f, isDir: f.isDir ?? false }))
  const allFiles = dedupeFiles([...uploadedEntries, ...attachedEntries])
  const { filePaths } = buildSendChannels(attachedEntries)
  return { allFiles, filePaths }
}

/**
 * Build the payload for retrying a previously sent user message.
 *
 * Retrying used to replay ONLY the message text, which silently dropped every
 * uploaded image/file: the message reached the backend as bare text and the
 * model had nothing to look at. The attachments are already persisted with the
 * message, so their paths are replayed as-is — the backend resolves them
 * without re-uploading, so no `_1` duplicate copy appears.
 *
 * Returns null when there is nothing to resend (no text and no attachments).
 * Text-less messages are the common case here — an image sent on its own — and
 * a truthiness check on the text alone used to skip them, making the retry
 * button appear to do nothing.
 */
export function buildRetryPayload(
  content: string | null | undefined,
  files: (string | FileEntry)[] | null | undefined,
): { text: string; allFiles: FileEntry[]; filePaths: string[] } | null {
  const replay = (files || []).map(f => normalizeFileEntry(f))
  const { allFiles, filePaths } = buildSendPayload([], replay)
  const text = content || ''
  if (!text && allFiles.length === 0) return null
  return { text, allFiles, filePaths }
}

/**
 * Split attachments into the two backend channels.
 *
 * The backend cross-deduplicates: a `Files` entry whose path is also in
 * `filePaths` is dropped (see internal/handler/chat.go), losing its line
 * range. So any path that carries a LINE-RANGE reference must go through
 * `entries` only — every entry for that path is moved there and the path is
 * excluded from `filePaths`. Paths attached only as whole files keep the
 * legacy `filePaths` channel.
 */
export function buildSendChannels(files: FileEntry[]): { filePaths: string[]; entries: FileEntry[] } {
  // URL entries are not filesystem paths: they always travel through the
  // entries channel so the backend sees kind/url and skips path resolution.
  const rangedPaths = new Set(files.filter(f => !isUrlEntry(f) && !isQuoteEntry(f) && f.startLine !== undefined).map(f => f.path))
  const entries: FileEntry[] = []
  const filePaths: string[] = []
  const seenFilePaths = new Set<string>()
  for (const f of files) {
    const norm = normalizeFileEntry(f)
    // Quotes must be routed to the entries channel BEFORE the filePaths
    // fallback below. A chat-message quote has path === '' and no line range,
    // so it would otherwise be pushed as an empty string into filePaths, and
    // the backend would reject the whole send resolving "" as a path.
    if (isQuoteEntry(norm)) {
      entries.push(norm)
      continue
    }
    // Same for items: they have no path at all, only a title and pictures, so
    // the legacy channel would carry "" — and the backend would 404 the send
    // looking for a file named nothing.
    if (isItemEntry(norm)) {
      entries.push(norm)
      continue
    }
    if (isUrlEntry(norm)) {
      entries.push(norm)
      continue
    }
    if (rangedPaths.has(norm.path)) {
      // A path that carries any line-range reference travels ENTIRELY through
      // the entries channel — never filePaths, or the backend's cross-dedup
      // would strip the ranged entries (internal/handler/chat.go).
      entries.push(norm)
      continue
    }
    if (!seenFilePaths.has(norm.path)) {
      seenFilePaths.add(norm.path)
      filePaths.push(norm.path)
    }
  }
  return { filePaths, entries }
}

/**
 * Extract the directory portion of a file's `webkitRelativePath`, including the
 * top-level folder (e.g. "src/utils/helper.ts" -> "src/utils", "src/helper.ts" -> "src").
 * Returns '' for files without a relative path (loose drag-drop or single-file picker),
 * which signals a flat upload. Path separators are normalized to '/'.
 */
export function folderRelPath(file: { webkitRelativePath?: string }): string {
  const rel = file?.webkitRelativePath || ''
  if (!rel) return ''
  const normalized = rel.replace(/\\/g, '/')
  const slashIdx = normalized.lastIndexOf('/')
  if (slashIdx <= 0) return ''
  return normalized.slice(0, slashIdx)
}

/** True if the file was picked/dropped as part of a directory (has a relative path). */
export function isDirUploadFile(file: { webkitRelativePath?: string }): boolean {
  return folderRelPath(file) !== ''
}
