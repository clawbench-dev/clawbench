/**
 * The hold-to-dictate shortcut, as configured in 设置 → 语音识别 → 录音快捷键.
 *
 * The setting was exposed and persisted but never consumed: the overlay only
 * ever listened for F9 and additionally refused to act unless the configured
 * value *was* F9, so any other value disabled the shortcut altogether (both
 * the new key and F9). Everything key-related therefore goes through this
 * module, so the listener, the recorder capsule and the shortcut tips all
 * agree on one binding.
 *
 * Syntax: `+`-separated tokens, case-insensitive, e.g. `F9`, `Ctrl+M`,
 * `Ctrl+Shift+A`. Modifiers: Ctrl / Alt / Shift / Meta (Cmd / Command / Win /
 * Super are aliases). A single bare modifier (`Ctrl`) is rejected — it can
 * never be a usable hold key. An unparsable value falls back to the default
 * rather than silently disabling the feature, because failing to listen is a
 * failure with no visible symptom.
 *
 * A binding stores the key itself — `M`, `1`, `F9`, `Space`, `Escape` — never
 * an internal encoding of it: the same name is what the user writes, what the
 * capsule prints, and what the key event is reduced to before comparing.
 * Letters and digits are read from `KeyboardEvent.code` so `Ctrl+M` still
 * works on a non-QWERTY layout; every other key comes from `KeyboardEvent.key`.
 * Symbols are deliberately not part of the syntax: whether a press produces
 * `_` or `?` depends on the layout and Shift, so such a binding would only
 * match on the machine it was typed on. This module stays a plain TS module
 * (no Vue, no i18n) so the parsing can be tested on its own.
 */
import { appLog } from '@/utils/appLog'

export const DEFAULT_VOICE_SHORTCUT = 'F9'

export interface VoiceShortcut {
  ctrl: boolean
  alt: boolean
  shift: boolean
  meta: boolean
  /** The key itself: `M`, `1`, `F9`, `Space`, `Escape`, `ArrowUp`, … */
  key: string
}

const MODIFIERS: Record<string, 'ctrl' | 'alt' | 'shift' | 'meta'> = {
  ctrl: 'ctrl',
  control: 'ctrl',
  alt: 'alt',
  option: 'alt',
  shift: 'shift',
  meta: 'meta',
  cmd: 'meta',
  command: 'meta',
  win: 'meta',
  windows: 'meta',
  super: 'meta',
}

/** Every spelling people (and browsers) use for a key, mapped to one name. */
const KEY_NAMES: Record<string, string> = {
  ' ': 'Space',
  space: 'Space',
  spacebar: 'Space',
  esc: 'Escape',
  escape: 'Escape',
  return: 'Enter',
  enter: 'Enter',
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
  up: 'ArrowUp',
  arrowup: 'ArrowUp',
  down: 'ArrowDown',
  arrowdown: 'ArrowDown',
  left: 'ArrowLeft',
  arrowleft: 'ArrowLeft',
  right: 'ArrowRight',
  arrowright: 'ArrowRight',
  '`': '`',
}

/**
 * The key a token names — `M`, `1`, `F9`, `Space` — or null when it names
 * nothing pressable. Used for both sides: the setting the user typed, and the
 * key the browser reports.
 */
function keyName(token: string): string | null {
  const lower = token.toLowerCase()
  if (lower in KEY_NAMES) return KEY_NAMES[lower]
  if (/^[a-z]$/.test(lower)) return lower.toUpperCase()
  if (/^[0-9]$/.test(lower)) return lower
  if (/^f([1-9]|1[0-9]|2[0-4])$/.test(lower)) return lower.toUpperCase()
  return null
}

/** `Ctrl+M` → `{ ctrl: true, …, key: 'M' }`; null if unusable. */
export function parseVoiceShortcut(raw: string | undefined | null): VoiceShortcut | null {
  const parts = (raw ?? '').split('+').map(p => p.trim()).filter(Boolean)
  if (parts.length === 0) return null
  const out: VoiceShortcut = { ctrl: false, alt: false, shift: false, meta: false, key: '' }
  for (const part of parts) {
    const mod = MODIFIERS[part.toLowerCase()]
    if (mod) {
      out[mod] = true
      continue
    }
    if (out.key) return null // two non-modifier keys
    const name = keyName(part)
    if (!name) return null
    out.key = name
  }
  if (!out.key) return null // modifiers only
  return out
}

/**
 * The setting a key press would produce — `Ctrl+M`, `F9`, `Ctrl+ArrowUp` —
 * or null while only modifiers are held (the main key has not been pressed
 * yet) or when the key cannot be bound. Used by the settings page, which
 * records the combination instead of asking the user to type it.
 */
export function shortcutFromEvent(e: KeyboardEvent): string | null {
  if (MODIFIERS[e.key.toLowerCase()]) return null
  const key = keyOf(e)
  if (!key) return null
  const mods: string[] = []
  if (e.ctrlKey) mods.push('Ctrl')
  if (e.altKey) mods.push('Alt')
  if (e.shiftKey) mods.push('Shift')
  if (e.metaKey) mods.push('Meta')
  return [...mods, key].join('+')
}

/**
 * True while the settings page is recording a new binding. The overlay skips
 * every key during that window: pressing Ctrl+M there to configure it must
 * not also start a dictation, and Esc must only cancel the recording.
 */
let captureActive = false

export function setShortcutCaptureActive(active: boolean): void {
  captureActive = active
}

export function isShortcutCaptureActive(): boolean {
  return captureActive
}

/** Whether a key event is exactly the configured binding (modifiers included). */
export function matchesVoiceShortcut(e: KeyboardEvent, raw: string | undefined | null): boolean {
  const sc = activeVoiceShortcut(raw)
  return (
    e.ctrlKey === sc.ctrl &&
    e.altKey === sc.alt &&
    e.shiftKey === sc.shift &&
    e.metaKey === sc.meta &&
    keyOf(e) === sc.key
  )
}

let warnedRaw: string | null = null

/** Like `parseVoiceShortcut`, but names a bad value once so it is not silent. */
function activeVoiceShortcut(raw: string | undefined | null): VoiceShortcut {
  const parsed = parseVoiceShortcut(raw)
  if (parsed) return parsed
  if (raw && warnedRaw !== raw) {
    warnedRaw = raw
    appLog.w('[voiceShortcut] invalid stt.shortcut_key, falling back to F9:', raw)
  }
  return parseVoiceShortcut(DEFAULT_VOICE_SHORTCUT) as VoiceShortcut
}

/** The key the event stands for, in the same spelling `parseVoiceShortcut` uses. */
function keyOf(e: KeyboardEvent): string | null {
  const code = e.code
  // `code` names the physical key, so the letter stays the same on any layout.
  if (code.length === 4 && code.startsWith('Key')) return code.charAt(3)
  if (code.length === 6 && code.startsWith('Digit')) return code.charAt(5)
  return keyName(e.key)
}

/**
 * How the binding is shown to people: `Ctrl+M`, `F9`, `Ctrl+Shift+Space`.
 * Falls back to the raw configuration when it does not parse — the tips must
 * say what the setting says, even when the setting is wrong.
 */
export function formatVoiceShortcut(raw: string | undefined | null): string {
  const sc = parseVoiceShortcut(raw)
  if (!sc) return raw?.trim() || DEFAULT_VOICE_SHORTCUT
  return formatParsed(sc)
}

function formatParsed(sc: VoiceShortcut): string {
  const mods: string[] = []
  if (sc.ctrl) mods.push('Ctrl')
  if (sc.alt) mods.push('Alt')
  if (sc.shift) mods.push('Shift')
  if (sc.meta) mods.push('Meta')
  return [...mods, DISPLAY_KEYS[sc.key] ?? sc.key].join('+')
}

/** Keys whose name is not how people write them. Everything else is itself. */
const DISPLAY_KEYS: Record<string, string> = {
  ArrowUp: '↑',
  ArrowDown: '↓',
  ArrowLeft: '←',
  ArrowRight: '→',
  Escape: 'Esc',
}
