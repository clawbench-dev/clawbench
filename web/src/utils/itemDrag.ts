/**
 * Internal drag-and-drop payload for dragging ONE structured item out of a
 * hosted app into the chat (a todo row, a task row, …).
 *
 * The payload is deliberately not `attachDrag`'s: that one carries a file path
 * and ends up in the send's `filePaths`, where an empty path 404s the whole
 * send. An item has no path at all — it is a title, an optional subtitle, its
 * own text, and the pictures that belong to it, and all of it must arrive as
 * ONE attachment card.
 *
 * The payload is written by the APP itself (inside its sandboxed iframe, see
 * `clawbench.dragItem` in sdk/js/client.js) and read here by the host, so the
 * MIME string and the field names are a two-sided contract: keep them in sync
 * with sdk/js/client.js.
 */

import { buildAttachDragImage } from '@/utils/attachDrag'
import type { FileEntry } from '@/utils/fileAttachmentUtils'

export const ITEM_DRAG_MIME = 'application/x-clawbench-item'

/** What an app hands over when a row is dragged out. Every field is optional
 *  except that SOMETHING must be present: an empty card would be a lie. */
export interface ItemDragPayload {
  title?: string
  subtitle?: string
  text?: string
  /** Platform upload paths (`.clawbench/uploads/<hash>.png`), in app order. */
  images?: string[]
  /**
   * The app this item belongs to, used so clicking the card reopens it.
   *
   * The page MAY send it, but the platform overwrites it with the id of the
   * frame the drag came from (`useAppScopedItem`): a page must not be able to
   * make its card open another app.
   */
  appId?: string
}

/** Longest title/subtitle/text accepted from an app. Generous but bounded:
 *  a page can postMessage anything, and these end up in the prompt. */
const MAX_TITLE = 200
const MAX_SUBTITLE = 120
const MAX_TEXT = 8000
const MAX_IMAGES = 8

/** Same shape as the server's upload names (internal/handler: appUploadNameRE). */
const UPLOAD_PATH_RE = /^\.clawbench\/uploads\/[0-9a-f]{64}\.(?:png|jpe?g|gif|webp)$/

function clip(s: unknown, max: number): string {
  const v = typeof s === 'string' ? s.trim() : ''
  return v.length > max ? v.slice(0, max) : v
}

/**
 * Validate an app-supplied payload into a FileEntry, or null when it carries
 * nothing usable.
 *
 * The image paths are restricted to platform uploads, the same rule the
 * `chat.inject` capability applies: the card shows a thumbnail and a title, not
 * an inventory of what the app slipped in, so an app must not be able to point
 * a picture at an arbitrary project file.
 */
export function itemEntryFromPayload(raw: unknown): FileEntry | null {
  if (!raw || typeof raw !== 'object') return null
  const p = raw as ItemDragPayload
  const title = clip(p.title, MAX_TITLE)
  const subtitle = clip(p.subtitle, MAX_SUBTITLE)
  const text = clip(p.text, MAX_TEXT)
  const images: string[] = []
  if (Array.isArray(p.images)) {
    for (const img of p.images) {
      if (typeof img !== 'string' || !UPLOAD_PATH_RE.test(img)) continue
      if (images.includes(img)) continue
      images.push(img)
      if (images.length >= MAX_IMAGES) break
    }
  }
  if (!title && !text && images.length === 0) return null
  const appId = clip(p.appId, 64)
  return { path: '', kind: 'item', title, subtitle, text, images, ...(appId ? { appId } : {}) }
}

/**
 * Stamp the authoritative source app onto an item entry.
 *
 * Called by the container that owns the iframe, which is the only place that
 * KNOWS which app the drag came from. Whatever the page put in its payload is
 * replaced — otherwise "drag a todo into the chat" becomes "make any card open
 * any app".
 */
export function useAppScopedItem(entry: FileEntry | null, appId: string): FileEntry | null {
  if (!entry) return null
  if (!appId) {
    // No frame identity to stamp: drop any appId the page claimed rather than
    // leaving a link that points at an app this drag did not come from.
    const rest: FileEntry = { ...entry }
    delete rest.appId
    return rest
  }
  return { ...entry, appId }
}

/** Write an item payload into a drag event's dataTransfer (host-side sources). */
export function setItemDragData(dt: DataTransfer | null, entry: FileEntry): boolean {
  if (!dt) return false
  try {
    const payload: ItemDragPayload = {
      title: entry.title,
      subtitle: entry.subtitle,
      text: entry.text,
      images: entry.images,
    }
    dt.setData(ITEM_DRAG_MIME, JSON.stringify(payload))
    // A text/plain fallback keeps the drag meaningful over a plain text target.
    dt.setData('text/plain', entry.title || entry.text || '')
    return true
  } catch {
    // dataTransfer may be unavailable in synthetic events — ignore.
    return false
  }
}

// ── 跨文档交接：应用拖进来的条目 ─────────────────────────────────────────
//
// 为什么需要这一份：应用页面在 sandbox iframe 里，文档 origin 是 opaque，所以它
// 相对主页面是**跨源**的。浏览器对跨源拖拽的 dataTransfer 收得很紧——自定义 MIME
// 在读端可能读不到（连 dragover 的 types 里都可能没有），于是 `hasItemDragData`
// 判成"不是条目"，聊天区根本不 preventDefault，松手什么也不会发生。
//
// 所以真正的载荷走 postMessage 提前交过来（页面在 dragstart 里发，见
// sdk/js/client.js 的 dragItem），dataTransfer 只当同源时的快路径。落点两处都读：
// 先读 dataTransfer，读不到再用这里存下的那一份。
//
// 用 TTL 而不是"等 dragend 清"：dragend 在 iframe 里触发，父文档收不到它，等一个
// 永远不来的事件只会让上一条拖拽的载荷留在那儿，下一次拖别的东西时被误用。
const PENDING_TTL_MS = 10_000
let pendingItem: { entry: FileEntry; at: number } | null = null

/** Record the item a hosted app just started dragging (postMessage hand-off). */
export function setPendingItemDrag(entry: FileEntry | null): void {
  pendingItem = entry ? { entry, at: Date.now() } : null
}

/** Whether a hosted app is mid-drag with an item payload we already hold. */
export function hasPendingItemDrag(): boolean {
  if (!pendingItem) return false
  if (Date.now() - pendingItem.at > PENDING_TTL_MS) {
    pendingItem = null
    return false
  }
  return true
}

/** Consume the hand-off payload (drop happened). Null when there is none. */
export function takePendingItemDrag(): FileEntry | null {
  if (!hasPendingItemDrag() || !pendingItem) return null
  const entry = pendingItem.entry
  pendingItem = null
  return entry
}

/** Drop the hand-off without using it (drag cancelled, or another drag started). */
export function clearPendingItemDrag(): void {
  pendingItem = null
}

/** Whether a drag event carries an item payload. */
export function hasItemDragData(dt: DataTransfer | null | undefined): boolean {
  if (!dt) return false
  try {
    return !!dt.types?.includes?.(ITEM_DRAG_MIME)
  } catch {
    return false
  }
}

/** Read and validate an item payload, or null when this is not an item drag. */
export function readItemDragData(dt: DataTransfer | null | undefined): FileEntry | null {
  if (!dt) return null
  try {
    const raw = dt.getData(ITEM_DRAG_MIME)
    if (!raw) return null
    return itemEntryFromPayload(JSON.parse(raw))
  } catch {
    // malformed payload — treat as non-internal
    return null
  }
}

/**
 * Begin an item drag from a host-side source (an in-page list that wants the
 * same behaviour as an app row). Callers must call `cleanupDragGhost()` from
 * their `dragend`.
 */
export function startItemDrag(e: DragEvent, entry: FileEntry | null): boolean {
  if (!e.dataTransfer || !entry) return false
  if (!setItemDragData(e.dataTransfer, entry)) return false
  e.dataTransfer.effectAllowed = 'copy'
  e.dataTransfer.setDragImage(buildAttachDragImage(entry.title || entry.text || '', false), 14, 16)
  return true
}
