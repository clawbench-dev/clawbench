/**
 * Pure decisions for the screenshot tool.
 *
 * The Electron plumbing lives in `screenshot.ts`; everything here can be
 * reasoned about (and tested) without a window, a display or a clipboard.
 *
 * The hotkey is stored in the same `+`-separated syntax the web settings
 * recorder produces (`F1`, `Ctrl+Shift+A`), NOT in Electron's accelerator
 * syntax. Keeping the stored form human-readable means the settings row can
 * round-trip the value, and the conversion to an accelerator happens in one
 * place — `toAccelerator` — where the platform-specific modifier names live.
 */

/** Default global hotkey. Matches Snipaste's F1, the reference for this tool. */
export const DEFAULT_SCREENSHOT_HOTKEY = 'F1'

/** The subset of `desktopCapturer`'s source we read. */
export interface ScreenSourceLike {
  id: string
  /** Empty when the platform does not name the display (Wayland, sometimes macOS). */
  display_id?: string
  thumbnail: {
    isEmpty(): boolean
    /** Pixel size of the captured frame; `0x0` for an empty thumbnail. */
    getSize(): { width: number; height: number }
  }
}

/** `F1`..`F24`: the only keys allowed to be a global shortcut on their own. */
const FUNCTION_KEY = /^F([1-9]|1[0-9]|2[0-4])$/

export interface RectLike {
  x: number
  y: number
  width: number
  height: number
}

/**
 * Convert the settings syntax (`Ctrl+Shift+A`) to an Electron accelerator.
 *
 * Returns null for anything Electron cannot register, so an unusable value is
 * rejected in the settings row instead of silently leaving the app with no
 * hotkey. `Meta` becomes `Command` on macOS and `Super` elsewhere; the settings
 * recorder writes `Meta` for both.
 */
export function toAccelerator(
  raw: string | null | undefined,
  platform: NodeJS.Platform = process.platform,
): string | null {
  const parts = String(raw ?? '')
    .split('+')
    .map((p) => p.trim())
    .filter(Boolean)
  if (parts.length === 0) return null

  const mods: string[] = []
  let key = ''
  for (const part of parts) {
    const lower = part.toLowerCase()
    if (lower === 'ctrl' || lower === 'control') {
      if (!mods.includes('Control')) mods.push('Control')
    } else if (lower === 'alt' || lower === 'option') {
      if (!mods.includes('Alt')) mods.push('Alt')
    } else if (lower === 'shift') {
      if (!mods.includes('Shift')) mods.push('Shift')
    } else if (lower === 'meta' || lower === 'cmd' || lower === 'command' || lower === 'win' || lower === 'windows' || lower === 'super') {
      const name = platform === 'darwin' ? 'Command' : 'Super'
      if (!mods.includes(name)) mods.push(name)
    } else {
      if (key) return null // two non-modifier keys
      key = normalizeKey(part)
      if (!key) return null
    }
  }
  if (!key) return null // modifiers only
  // A global shortcut is registered system-wide, so a typing combination would
  // swallow that key in every application: a bare (or Shift-only) letter/digit
  // must be refused, and a bare named key (Space, Enter…) is just as bad. A
  // bare function key is the one exception — F1 is the default.
  const hasStrongModifier = mods.some((m) => m !== 'Shift')
  if (!hasStrongModifier && !FUNCTION_KEY.test(key)) return null
  return [...mods, key].join('+')
}

/** Electron's names for the keys the settings recorder can produce. */
function normalizeKey(part: string): string {
  const lower = part.toLowerCase()
  if (/^f([1-9]|1[0-9]|2[0-4])$/.test(lower)) return lower.toUpperCase()
  if (/^[a-z]$/.test(lower)) return lower.toUpperCase()
  if (/^[0-9]$/.test(lower)) return lower
  const named: Record<string, string> = {
    space: 'Space',
    tab: 'Tab',
    enter: 'Enter',
    return: 'Enter',
    escape: 'Escape',
    esc: 'Escape',
    backspace: 'Backspace',
    delete: 'Delete',
    del: 'Delete',
    insert: 'Insert',
    home: 'Home',
    end: 'End',
    pageup: 'PageUp',
    pagedown: 'PageDown',
    up: 'Up',
    arrowup: 'Up',
    down: 'Down',
    arrowdown: 'Down',
    left: 'Left',
    arrowleft: 'Left',
    right: 'Right',
    arrowright: 'Right',
  }
  return named[lower] ?? ''
}

/**
 * Pick the capture source for the display under the cursor.
 *
 * `display_id` is the authoritative match, but some platforms (Wayland most
 * often) leave it empty, and the enumeration order is not documented to match
 * `screen.getAllDisplays()`. Index alone would then capture the other monitor
 * — showing the user a screen they are not looking at. The thumbnail is the
 * remaining evidence: every source is asked for the same pixel size, so the
 * one whose size matches the target display belongs to it. Only when the
 * screens have identical resolutions (or the thumbnail is empty) does the
 * position remain the tie-breaker.
 */
export function pickScreenSource<T extends ScreenSourceLike>(
  sources: T[],
  displayId: number,
  displayIndex: number,
  expectedSize?: { width: number; height: number },
): T | null {
  if (sources.length === 0) return null
  const byId = sources.find((s) => !!s.display_id && s.display_id === String(displayId))
  if (byId) return byId
  if (sources.length === 1) return sources[0]

  const atIndex = displayIndex >= 0 && displayIndex < sources.length ? sources[displayIndex] : undefined
  const preferIndex = (candidates: T[]): T => {
    if (atIndex && candidates.includes(atIndex)) return atIndex
    return candidates[0]
  }

  if (expectedSize) {
    // 2% (and 2px for small/rounding differences) covers ordinary rounding;
    // anything farther apart is ranked below instead of being rejected outright.
    const close = (a: number, b: number): boolean => b > 0 && Math.abs(a - b) <= Math.max(2, b * 0.02)
    const sameSize = sources.filter((s) => {
      const size = s.thumbnail.getSize()
      return close(size.width, expectedSize.width) && close(size.height, expectedSize.height)
    })
    if (sameSize.length > 0) return preferIndex(sameSize)

    // No close match. Wayland compositors (and high-DPI setups) can return a
    // frame 25%–50% off the size asked for, which is far beyond any fixed
    // tolerance — yet the closest shape is still the right monitor. A fixed
    // tolerance here would just fall through to position for the wrong reason.
    // Rank by relative size error summed over both axes; screens with the same
    // resolution tie, and only then does position break the tie.
    const sized = sources
      .map((s) => {
        const size = s.thumbnail.getSize()
        if (size.width <= 0 || size.height <= 0) return null
        const diff =
          Math.abs(size.width / expectedSize.width - 1) +
          Math.abs(size.height / expectedSize.height - 1)
        return { s, diff }
      })
      .filter((x): x is { s: T; diff: number } => x !== null)
    if (sized.length > 0) {
      const best = Math.min(...sized.map((x) => x.diff))
      // Rounding on both sides can leave near-ties within a fraction of a
      // percent; treat them as equal so position decides.
      const closest = sized.filter((x) => x.diff <= best + 0.001).map((x) => x.s)
      return preferIndex(closest)
    }

    // Every thumbnail is empty: keep the shape check as a last resort, then
    // fall through to position.
    const aspect = expectedSize.width / Math.max(1, expectedSize.height)
    const sameAspect = sources.filter((s) => {
      const size = s.thumbnail.getSize()
      if (size.width <= 0 || size.height <= 0) return false
      return Math.abs(size.width / size.height - aspect) <= aspect * 0.02
    })
    if (sameAspect.length > 0) return preferIndex(sameAspect)
  }

  return atIndex ?? sources[0]
}

/**
 * Default save name, in local time.
 *
 * `:` and `/` are illegal on Windows, so the time is dash-separated. Seconds
 * keep two quick saves from colliding.
 */
export function screenshotFileName(date: Date = new Date()): string {
  const p = (n: number): string => String(n).padStart(2, '0')
  return `ClawBench_${date.getFullYear()}-${p(date.getMonth() + 1)}-${p(date.getDate())}_${p(date.getHours())}-${p(date.getMinutes())}-${p(date.getSeconds())}.png`
}

/**
 * Decode the PNG data URL the overlay hands back.
 *
 * Only PNG is accepted: the page produces `canvas.toDataURL('image/png')`, and
 * a stricter prefix means a compromised page cannot smuggle an arbitrary file
 * (or a `file://` URL) through the clipboard/save channels.
 */
export function decodePngDataUrl(dataUrl: unknown): Buffer | null {
  if (typeof dataUrl !== 'string') return null
  const m = /^data:image\/png;base64,([A-Za-z0-9+/=\s]+)$/.exec(dataUrl)
  if (!m) return null
  try {
    return Buffer.from(m[1].replace(/\s+/g, ''), 'base64')
  } catch {
    return null
  }
}

/**
 * Where a pin should appear, given the selection in the overlay and the
 * display it was taken on.
 *
 * The pin is placed exactly over the selection when it fits. A selection that
 * covers more than the work area (a 4K region on a small screen) is scaled down
 * instead of spilling off-screen, which would leave part of it unreachable.
 */
export function pinBoundsForSelection(
  sel: { x: number; y: number; w: number; h: number },
  displayBounds: RectLike,
  workArea: RectLike,
): RectLike {
  let width = Math.max(1, Math.round(sel.w))
  let height = Math.max(1, Math.round(sel.h))
  const fit = Math.min(1, workArea.width / width, workArea.height / height)
  if (fit < 1) {
    width = Math.max(1, Math.round(width * fit))
    height = Math.max(1, Math.round(height * fit))
  }
  const wantX = Math.round(displayBounds.x + sel.x)
  const wantY = Math.round(displayBounds.y + sel.y)
  const x = Math.min(Math.max(wantX, workArea.x), workArea.x + workArea.width - width)
  const y = Math.min(Math.max(wantY, workArea.y), workArea.y + workArea.height - height)
  return { x, y, width, height }
}

/**
 * New size for a pin after a wheel step, preserving its aspect ratio.
 *
 * The ceiling is the work area: a pin larger than the screen cannot be moved
 * back into view, and the floor keeps it clickable at 40px wide.
 */
export function zoomedPinSize(
  currentWidth: number,
  factor: number,
  aspect: number,
  maxWidth: number,
  maxHeight: number,
): { width: number; height: number } {
  let width = Math.max(40, Math.round(currentWidth * factor))
  let height = Math.max(1, Math.round(width / aspect))
  if (height > maxHeight) {
    height = maxHeight
    width = Math.round(height * aspect)
  }
  if (width > maxWidth) {
    width = maxWidth
    height = Math.round(width / aspect)
  }
  return { width: Math.max(1, width), height: Math.max(1, height) }
}
