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
  return { path: '', kind: 'item', title, subtitle, text, images }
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
