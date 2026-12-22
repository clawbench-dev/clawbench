/**
 * Decisions for "dictate into ANY application" (desktop shell, Windows only).
 *
 * The voice shortcut (设置 → 语音识别 → 录音快捷键, F9 by default) used to be
 * a page-level listener: it only fired while the ClawBench window had focus, and
 * the transcript only went into a field inside the page. Dictating into another
 * program needs two things the page cannot do:
 *
 *   1. a GLOBAL hotkey, registered in the main process, and
 *   2. a way to type into whatever window the user is actually in.
 *
 * This module holds every decision that can be made without Electron, so the
 * behaviour is unit-tested where a silent failure would otherwise hide:
 *
 *   - which of the two bindings is armed right now (`resolveBinding`),
 *   - whether an OS-level hotkey can represent a given binding at all
 *     (`toGlobalAccelerator`), and
 *   - how a transcript is split into injectable chunks (`splitForTyping`).
 *
 * Kept free of electron imports on purpose — `crossAppVoice.ts` is the glue.
 */

/** What the main process actually bound. */
export interface CrossAppBinding {
  /**
   * `inApp`  — the page owns the shortcut (the ClawBench window has focus).
   * `global` — the OS owns it, so it fires from any application.
   * `off`    — nothing is bound (feature switched off, or this platform/host
   *            cannot inject input).
   */
  mode: 'inApp' | 'global' | 'off'
  /** Electron accelerator for the global binding, or '' when there is none. */
  accelerator: string
}

/** `F1`..`F24`: the only keys allowed to be a global shortcut on their own. */
const FUNCTION_KEY = /^F([1-9]|1[0-9]|2[0-4])$/

/**
 * Convert the settings syntax (`Ctrl+M`, `F9`) to an Electron accelerator.
 *
 * Returns null for anything Electron cannot register globally. Two rules make
 * that stricter than the page-level binding:
 *
 *   - a bare (or Shift-only) letter/digit/space would swallow that key in EVERY
 *     application, so it is refused; a bare function key is the exception,
 *     because F9 is the default and F-keys are not typed;
 *   - a binding the page accepts but the OS refuses must be reported, not
 *     silently dropped — the user would think dictation still works everywhere.
 *
 * `Meta` becomes `Command` on macOS and `Super` elsewhere, matching what the
 * screenshot hotkey does.
 */
export function toGlobalAccelerator(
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
    esc: 'Escape',
    escape: 'Escape',
    enter: 'Enter',
    return: 'Enter',
    tab: 'Tab',
    backspace: 'Backspace',
    delete: 'Delete',
    del: 'Delete',
    insert: 'Insert',
    ins: 'Insert',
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
 * Which binding is in effect right now.
 *
 * The page owns the shortcut while the ClawBench window has focus, so an
 * in-app dictation keeps its caret-level behaviour (write into the focused
 * field, status pill above it). The OS-level hotkey is armed for the rest of
 * the time: the user is typing in another application.
 *
 * `canInject` is false on every platform without an injector, and on a host
 * whose helper binary is missing — binding a global key there would record
 * audio with nowhere to put it.
 */
export function resolveBinding(input: {
  /** Whether the user switched the feature on. */
  enabled: boolean
  /** Whether this build can type into another application. */
  canInject: boolean
  /** Whether the ClawBench window currently owns the keyboard. */
  mainFocused: boolean
  /** The configured binding as written in 设置 → 语音识别 → 录音快捷键. */
  configured: string
  platform?: NodeJS.Platform
}): CrossAppBinding {
  if (!input.enabled || !input.canInject) return { mode: 'off', accelerator: '' }
  // With focus in our own window the page's listener is the one that fires; an
  // OS-level capture would swallow the key before the page ever saw it.
  if (input.mainFocused) return { mode: 'inApp', accelerator: '' }
  const accelerator = toGlobalAccelerator(input.configured, input.platform)
  if (!accelerator) return { mode: 'off', accelerator: '' }
  return { mode: 'global', accelerator }
}

/**
 * Chunk size for typing a transcript into another window.
 *
 * Each character is injected as a Unicode keystroke, and a long transcript sent
 * in one batch can outrun the target application's message loop (the text
 * arrives but the field drops characters under load). A few hundred characters
 * per batch keeps it reliable without adding a perceptible delay.
 */
export const TYPING_CHUNK = 200

/**
 * Split a transcript into injectable chunks.
 *
 * Never splits a surrogate pair: an emoji cut in half becomes two replacement
 * characters in the target field. Chunking is by code point, not by UTF-16
 * unit, for exactly that reason.
 */
export function splitForTyping(text: string, chunk: number = TYPING_CHUNK): string[] {
  const chars = Array.from(text)
  if (chars.length <= chunk) return text ? [text] : []
  const out: string[] = []
  for (let i = 0; i < chars.length; i += chunk) {
    out.push(chars.slice(i, i + chunk).join(''))
  }
  return out
}

// ── Held-key filtering ──────────────────────────────────────────────────────

/**
 * A press arriving this soon after the previous one is the OS key repeating,
 * not a new press: a held key repeats about 30 times a second.
 */
export const AUTO_REPEAT_GAP_MS = 150

/**
 * How long after an ACCEPTED press further presses are refused.
 *
 * The OS does not hand us key releases, and the first repeat of a held key
 * comes after the system's repeat delay (Windows: 250–1000 ms, 500 ms out of
 * the box) — a gap that looks exactly like a second, deliberate press. Any
 * repeat within that delay used to flip the take straight back off, and the
 * ~30 Hz stream behind it kept toggling until the page was opening a new
 * microphone dozens of times a second. Refusing presses for longer than the
 * longest repeat delay is what makes one press-or-hold one toggle.
 */
export const HOLD_SETTLE_MS = 1100

/** Time of the last raw press event and of the last press we acted on. */
export interface HotkeyPressState {
  lastEventAt: number
  lastAcceptedAt: number
}

/** Nothing seen yet: the first press is accepted immediately. */
export const HOTKEY_PRESS_STATE_START: HotkeyPressState = {
  lastEventAt: -Infinity,
  lastAcceptedAt: -Infinity,
}

/**
 * Decide whether a raw hotkey press is a new press or part of a held key.
 *
 * Returns the state to keep alongside the verdict. A refused press still
 * counts as an event, so the repeat stream (every ~30 ms) is recognised by its
 * own cadence and stays refused for as long as the key is held.
 */
export function admitHotkeyPress(
  state: HotkeyPressState,
  now: number,
): { accept: boolean; state: HotkeyPressState } {
  const repeating = now - state.lastEventAt < AUTO_REPEAT_GAP_MS
  const settling = now - state.lastAcceptedAt < HOLD_SETTLE_MS
  if (repeating || settling) {
    return { accept: false, state: { lastEventAt: now, lastAcceptedAt: state.lastAcceptedAt } }
  }
  return { accept: true, state: { lastEventAt: now, lastAcceptedAt: now } }
}

// ── Indicator pill geometry ─────────────────────────────────────────────────

/** The pill's window size, in DIP. Wide enough for the longest label. */
export const PILL_WIDTH = 260
export const PILL_HEIGHT = 56
/** Gap from the bottom edge of the work area, in DIP. */
const PILL_MARGIN = 96

/**
 * Where the pill sits on a display.
 *
 * Centred horizontally near the bottom of the WORK area (not the screen: the
 * work area excludes the taskbar, and a pill under the taskbar is a pill nobody
 * can see). Bottom-centre rather than top because the user's attention is on
 * the caret they are typing at, which is usually mid-screen, and a top-centre
 * pill would cover the title bar of the window they are working in.
 */
export function pillBounds(
  workArea: { x: number; y: number; width: number; height: number },
  width: number = PILL_WIDTH,
  height: number = PILL_HEIGHT,
): { x: number; y: number; width: number; height: number } {
  const x = Math.round(workArea.x + (workArea.width - width) / 2)
  const y = Math.round(workArea.y + workArea.height - height - PILL_MARGIN)
  // Clamp into the work area: a very short work area (a small display, or a
  // huge taskbar) would otherwise put the pill off-screen.
  return {
    x: Math.max(workArea.x, x),
    y: Math.max(workArea.y, Math.min(y, workArea.y + workArea.height - height)),
    width,
    height,
  }
}
