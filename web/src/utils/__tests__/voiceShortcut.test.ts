import { describe, it, expect } from 'vitest'
import {
  formatVoiceShortcut,
  matchesVoiceShortcut,
  parseVoiceShortcut,
  shortcutFromEvent,
} from '../voiceShortcut'

/**
 * jsdom does not fill `code` from the constructor options reliably, so it is
 * pinned explicitly; the matcher reads it for letters and digits.
 */
function key(init: Partial<KeyboardEvent> & { key: string }): KeyboardEvent {
  const ev = new KeyboardEvent('keydown', init)
  const code = init.code as string | undefined
  if (code !== undefined) Object.defineProperty(ev, 'code', { configurable: true, get: () => code })
  return ev
}

describe('parseVoiceShortcut', () => {
  it('parses a bare function key', () => {
    expect(parseVoiceShortcut('F9')).toEqual({ ctrl: false, alt: false, shift: false, meta: false, key: 'F9' })
  })

  it('parses modifiers case-insensitively and letter keys layout-independently', () => {
    expect(parseVoiceShortcut('Ctrl+M')).toEqual({ ctrl: true, alt: false, shift: false, meta: false, key: 'M' })
    expect(parseVoiceShortcut('ctrl+shift+F5')).toEqual({ ctrl: true, alt: false, shift: true, meta: false, key: 'F5' })
    expect(parseVoiceShortcut('Alt+Space')?.key).toBe('Space')
  })

  it('treats platform aliases as Meta', () => {
    expect(parseVoiceShortcut('Cmd+M')?.meta).toBe(true)
    expect(parseVoiceShortcut('Win+M')?.meta).toBe(true)
  })

  it('rejects values that can never be a usable hold key', () => {
    expect(parseVoiceShortcut('')).toBeNull()
    expect(parseVoiceShortcut('Ctrl')).toBeNull() // modifiers only
    expect(parseVoiceShortcut('Ctrl+M+N')).toBeNull() // two keys plus a modifier
    // Symbols only exist on one layout, so they must not be bound.
    expect(parseVoiceShortcut('Ctrl++')).toBeNull()
    expect(parseVoiceShortcut('Ctrl+_')).toBeNull()
  })
})

describe('matchesVoiceShortcut', () => {
  // The old code only ever matched F9 and additionally refused to act unless
  // the configured value *was* F9, so with `Ctrl+M` both keys were dead.
  it('matches the configured key instead of the old hard-coded default', () => {
    const m = key({ code: 'KeyM', key: 'm', ctrlKey: true })
    expect(matchesVoiceShortcut(m, 'Ctrl+M')).toBe(true)
    expect(matchesVoiceShortcut(key({ code: 'F9', key: 'F9' }), 'Ctrl+M')).toBe(false)
  })

  it('still matches F9 when that is the configured value', () => {
    expect(matchesVoiceShortcut(key({ code: 'F9', key: 'F9' }), 'F9')).toBe(true)
  })

  it('requires the modifiers to match exactly', () => {
    const m = key({ code: 'KeyM', key: 'm', ctrlKey: true })
    expect(matchesVoiceShortcut(m, 'Ctrl+Shift+M')).toBe(false)
    expect(matchesVoiceShortcut(m, 'M')).toBe(false)
    expect(matchesVoiceShortcut(key({ code: 'F9', key: 'F9', shiftKey: true }), 'F9')).toBe(false)
  })

  it('matches named keys, including a chord with a modifier', () => {
    expect(matchesVoiceShortcut(key({ code: 'Space', key: ' ' }), 'Space')).toBe(true)
    expect(matchesVoiceShortcut(key({ code: 'Space', key: ' ', ctrlKey: true }), 'Ctrl+Space')).toBe(true)
    expect(matchesVoiceShortcut(key({ code: 'Space', key: ' ', ctrlKey: true }), 'Space')).toBe(false)
  })

  it('uses the physical key for letters (layout independent)', () => {
    // A non-QWERTY layout reports a different `key` for the same physical key.
    expect(matchesVoiceShortcut(key({ code: 'KeyM', key: 'п', ctrlKey: true }), 'Ctrl+M')).toBe(true)
  })

  it('falls back to F9 instead of silently disabling when the value is unusable', () => {
    // An invalid setting must not leave the user with no shortcut at all.
    expect(matchesVoiceShortcut(key({ code: 'F9', key: 'F9' }), 'Ctrl')).toBe(true)
  })
})

describe('formatVoiceShortcut', () => {
  it('renders the binding for people', () => {
    expect(formatVoiceShortcut('ctrl+m')).toBe('Ctrl+M')
    expect(formatVoiceShortcut('F9')).toBe('F9')
    expect(formatVoiceShortcut('Ctrl+Shift+Space')).toBe('Ctrl+Shift+Space')
    expect(formatVoiceShortcut('Meta+K')).toBe('Meta+K')
    expect(formatVoiceShortcut(undefined)).toBe('F9')
  })

  it('shows a raw unusable value as configured rather than pretending it is F9', () => {
    expect(formatVoiceShortcut('Ctrl')).toBe('Ctrl')
  })
})


describe('shortcutFromEvent', () => {
  // The settings page records the combination instead of asking for text; what
  // it saves has to be the same thing a hand-typed value would be.
  it('records the combination in the setting\'s own notation', () => {
    expect(shortcutFromEvent(key({ code: 'KeyM', key: 'm', ctrlKey: true }))).toBe('Ctrl+M')
    expect(shortcutFromEvent(key({ code: 'F9', key: 'F9' }))).toBe('F9')
    expect(shortcutFromEvent(key({ code: 'ArrowUp', key: 'ArrowUp', shiftKey: true }))).toBe('Shift+ArrowUp')
    expect(shortcutFromEvent(key({ code: 'Space', key: ' ', altKey: true }))).toBe('Alt+Space')
  })

  it('records nothing while only modifiers are held', () => {
    expect(shortcutFromEvent(key({ code: 'ControlLeft', key: 'Control', ctrlKey: true }))).toBeNull()
    expect(shortcutFromEvent(key({ code: 'ShiftLeft', key: 'Shift', shiftKey: true }))).toBeNull()
  })

  it('produces a value the matcher accepts back', () => {
    const pressed = key({ code: 'KeyM', key: 'm', ctrlKey: true, shiftKey: true })
    const saved = shortcutFromEvent(pressed)
    expect(saved).toBe('Ctrl+Shift+M')
    expect(matchesVoiceShortcut(pressed, saved)).toBe(true)
  })
})
