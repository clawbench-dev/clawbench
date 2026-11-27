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
 * Matching uses `KeyboardEvent.code` for letters and digits (layout
 * independent, the same rule the old hard-coded F9 check relied on) and
 * `KeyboardEvent.key` for every other key. Symbols are deliberately not part
 * of the syntax: whether a key press produces `_` or `?` depends on the layout
 * and Shift, so a symbol binding would only match on the machine it was typed
 * on. This module stays a plain TS module (no Vue, no i18n) so the parsing can
 * be tested on its own.
 */
import { appLog } from '@/utils/appLog'

export const DEFAULT_VOICE_SHORTCUT = 'F9'

export interface VoiceShortcut {
  ctrl: boolean
  alt: boolean
  shift: boolean
  meta: boolean
  /** Normalised key: `key-m`, `digit-1`, `f9`, `space`, `escape`, … */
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

const NAMED_KEYS: Record<string, string> = {
  ' ': 'space',
  esc: 'escape',
  escape: 'escape',
  space: 'space',
  spacebar: 'space',
  enter: 'enter',
  return: 'enter',
  tab: 'tab',
  backspace: 'backspace',
  delete: 'delete',
  del: 'delete',
  insert: 'insert',
  ins: 'insert',
  home: 'home',
  end: 'end',
  pageup: 'pageup',
  pagedown: 'pagedown',
  up: 'arrowup',
  arrowup: 'arrowup',
  down: 'arrowdown',
  arrowdown: 'arrowdown',
  left: 'arrowleft',
  arrowleft: 'arrowleft',
  right: 'arrowright',
  arrowright: 'arrowright',
  '`': 'backquote',
}

/** `Ctrl+M` → `{ ctrl: true, …, key: 'key-m' }`; null if unusable. */
export function parseVoiceShortcut(raw: string | undefined | null): VoiceShortcut | null {
  const parts = (raw ?? '').split('+').map(p => p.trim()).filter(Boolean)
  if (parts.length === 0) return null
  const out: VoiceShortcut = { ctrl: false, alt: false, shift: false, meta: false, key: '' }
  for (const part of parts) {
    const lower = part.toLowerCase()
    const mod = MODIFIERS[lower]
    if (mod) {
      out[mod] = true
      continue
    }
    if (out.key) return null // two non-modifier keys
    // Named and function keys are case/space insensitive; letters and digits
    // must also be read from `code`, so a symbol token can never match.
    out.key = isPlainKey(lower) ? normaliseKey(lower) : ''
    if (!out.key) return null
  }
  if (!out.key) return null // modifiers only
  return out
}

/**
 * The tokens `key` can express: one letter, one digit, F1–F24, or a name from
 * `NAMED_KEYS` (including the space bar). Anything else — `+`, `_`, `?` — is
 * refused rather than bound to a character that only exists on one layout.
 */
function isPlainKey(lower: string): boolean {
  return /^[a-z0-9]$/.test(lower) || /^f([1-9]|1[0-9]|2[0-4])$/.test(lower) || lower in NAMED_KEYS
}

/** Both sides of the comparison go through this, so the strings match. */
function normaliseKey(input: string): string {
  const lower = input.toLowerCase()
  if (/^[a-z]$/.test(lower)) return `key-${lower}`
  if (/^[0-9]$/.test(lower)) return `digit-${lower}`
  return NAMED_KEYS[lower] ?? lower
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

function keyOf(e: KeyboardEvent): string {
  // Layout independence: `code` names the physical key, so Ctrl+M keeps
  // working on a non-QWERTY layout. Named and function keys are read from
  // `key` — `code` spells them `Space` / `NumpadEnter`, and jsdom does not
  // build `code` reliably, so `key` is the safer side for those.
  const code = e.code
  if (code && code.length === 4 && code.startsWith('Key')) return `key-${code.charAt(3).toLowerCase()}`
  if (code && code.length === 6 && code.startsWith('Digit')) return `digit-${code.charAt(5)}`
  if (e.key === ' ') return 'space' // the space bar has its own name on both sides
  return isPlainKey(e.key.toLowerCase()) ? normaliseKey(e.key) : ''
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
  return [...mods, displayKey(sc.key)].join('+')
}

function displayKey(key: string): string {
  if (key.length === 5 && key.startsWith('key-')) return key.charAt(4).toUpperCase()
  if (key.length === 7 && key.startsWith('digit-')) return key.charAt(6)
  return DISPLAY_KEYS[key] ?? key.toUpperCase()
}

const DISPLAY_KEYS: Record<string, string> = {
  backquote: '`',
  arrowup: '↑',
  arrowdown: '↓',
  arrowleft: '←',
  arrowright: '→',
  space: 'Space',
  escape: 'Esc',
  delete: 'Delete',
  enter: 'Enter',
  tab: 'Tab',
  backspace: 'Backspace',
  insert: 'Insert',
  home: 'Home',
  end: 'End',
  pageup: 'PageUp',
  pagedown: 'PageDown',
}
