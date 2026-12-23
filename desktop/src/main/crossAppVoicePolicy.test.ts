import { describe, expect, it } from 'vitest'
import {
  AUTO_REPEAT_GAP_MS,
  HOLD_SETTLE_MS,
  HOTKEY_PRESS_STATE_START,
  TYPING_CHUNK,
  admitHotkeyPress,
  pillBounds,
  resolveBinding,
  splitForTyping,
  toGlobalAccelerator,
} from './crossAppVoicePolicy'

/**
 * Decisions behind "dictate into any application".
 *
 * Every one of these is a place where a silent failure would look like "the
 * feature is broken" with nothing in the logs: a key that cannot be registered
 * globally, a binding armed while our own window has focus (the key would be
 * swallowed before the page saw it), or a transcript split in the middle of a
 * surrogate pair.
 */
describe('toGlobalAccelerator', () => {
  it('accepts the default F9 and the combos the settings recorder produces', () => {
    expect(toGlobalAccelerator('F9')).toBe('F9')
    expect(toGlobalAccelerator('Ctrl+M')).toBe('Control+M')
    expect(toGlobalAccelerator('Ctrl+Shift+Space')).toBe('Control+Shift+Space')
    expect(toGlobalAccelerator('Alt+F4')).toBe('Alt+F4')
    expect(toGlobalAccelerator('ctrl+alt+m')).toBe('Control+Alt+M')
  })

  it('maps Meta to the platform modifier', () => {
    expect(toGlobalAccelerator('Meta+M', 'darwin')).toBe('Command+M')
    expect(toGlobalAccelerator('Meta+M', 'win32')).toBe('Super+M')
  })

  it('refuses a bare or shift-only typing key — it would swallow that key everywhere', () => {
    expect(toGlobalAccelerator('M')).toBeNull()
    expect(toGlobalAccelerator('Shift+M')).toBeNull()
    expect(toGlobalAccelerator('Space')).toBeNull()
    expect(toGlobalAccelerator('Shift+Enter')).toBeNull()
  })

  it('accepts a bare function key, since F-keys are not typed', () => {
    expect(toGlobalAccelerator('F1')).toBe('F1')
    expect(toGlobalAccelerator('F12')).toBe('F12')
  })

  it('rejects anything Electron cannot register', () => {
    expect(toGlobalAccelerator('')).toBeNull()
    expect(toGlobalAccelerator(undefined)).toBeNull()
    expect(toGlobalAccelerator('Ctrl')).toBeNull()
    expect(toGlobalAccelerator('Ctrl+M+N')).toBeNull()
    expect(toGlobalAccelerator('Ctrl+Bogus')).toBeNull()
    expect(toGlobalAccelerator('F25')).toBeNull()
  })
})

describe('resolveBinding', () => {
  const base = {
    enabled: true,
    canInject: true,
    mainFocused: false,
    configured: 'F9',
  }

  it('binds globally while another application has focus', () => {
    expect(resolveBinding(base)).toEqual({ mode: 'global', accelerator: 'F9' })
  })

  it('leaves the key to the page while our own window has focus', () => {
    // An OS-level capture here would swallow the key before the page's own
    // listener saw it, breaking the in-app dictation it is meant to preserve.
    expect(resolveBinding({ ...base, mainFocused: true })).toEqual({ mode: 'inApp', accelerator: '' })
  })

  it('binds nothing when the feature is off', () => {
    expect(resolveBinding({ ...base, enabled: false })).toEqual({ mode: 'off', accelerator: '' })
  })

  it('binds nothing where input cannot be injected', () => {
    expect(resolveBinding({ ...base, canInject: false })).toEqual({ mode: 'off', accelerator: '' })
  })

  it('binds nothing for a shortcut that cannot be a global key', () => {
    expect(resolveBinding({ ...base, configured: 'M' })).toEqual({ mode: 'off', accelerator: '' })
  })
})

describe('splitForTyping', () => {
  it('leaves a short transcript alone', () => {
    expect(splitForTyping('你好')).toEqual(['你好'])
    expect(splitForTyping('')).toEqual([])
  })

  it('splits by chunk size without losing a character', () => {
    const text = 'a'.repeat(TYPING_CHUNK * 2 + 5)
    const chunks = splitForTyping(text)
    expect(chunks).toHaveLength(3)
    expect(chunks.join('')).toBe(text)
    expect(chunks.map(c => c.length)).toEqual([TYPING_CHUNK, TYPING_CHUNK, 5])
  })

  it('never cuts a surrogate pair in half', () => {
    // An emoji cut in half becomes two replacement characters in the target
    // field, which is a visibly corrupted transcript.
    const emoji = '😀'
    const text = emoji.repeat(3)
    const chunks = splitForTyping(text, 2)
    expect(chunks).toEqual([emoji + emoji, emoji])
    for (const chunk of chunks) expect(Array.from(chunk).join('')).toBe(chunk)
  })
})

describe('admitHotkeyPress', () => {
  /** Feed a raw press stream through the filter; returns how many were acted on. */
  function accepted(pressesAt: number[]): number[] {
    let state = HOTKEY_PRESS_STATE_START
    const out: number[] = []
    for (const at of pressesAt) {
      const verdict = admitHotkeyPress(state, at)
      state = verdict.state
      if (verdict.accept) out.push(at)
    }
    return out
  }

  it('acts on an ordinary press and on a later one after the take', () => {
    expect(accepted([0, 3000])).toEqual([0, 3000])
  })

  it('treats a held key as ONE press, not a burst', () => {
    // Windows: first repeat after the ~500 ms system repeat delay, then ~30/s
    // while the key stays down. Every one of those used to toggle the take —
    // start, stop, start, … — and each start opened a new microphone.
    const hold = [0]
    for (let t = 500; t <= 3000; t += 32) hold.push(t)
    expect(accepted(hold)).toEqual([0])
  })

  it('ignores the first repeat even when the delay is the longest the OS allows', () => {
    // The repeat delay is configurable (1000 ms at the top of Windows' range),
    // so the settle window has to outlast it, not just the repeat cadence.
    expect(HOLD_SETTLE_MS).toBeGreaterThan(1000)
    expect(accepted([0, 1000])).toEqual([0])
    // …and its repeat stream stays ignored too.
    expect(accepted([0, 1000, 1032, 1064])).toEqual([0])
  })

  it('recognises a repeat by its cadence even after the settle window', () => {
    const hold = [0]
    for (let t = 500; t <= 5000; t += 30) hold.push(t)
    expect(accepted(hold)).toEqual([0])
    // A fresh press after the key came up still works.
    expect(accepted([...hold, 6500])).toEqual([0, 6500])
  })

  it('refuses a second press that lands inside the settle window', () => {
    // Deliberate limitation: the OS gives no release event, so two taps closer
    // together than a repeat delay cannot be told from one held key.
    expect(accepted([0, 400])).toEqual([0])
    expect(HOLD_SETTLE_MS).toBeGreaterThan(AUTO_REPEAT_GAP_MS)
  })
})

describe('pillBounds', () => {
  const workArea = { x: 0, y: 0, width: 1920, height: 1040 }

  it('sits centred near the bottom of the work area', () => {
    const b = pillBounds(workArea, 260, 56)
    expect(b.width).toBe(260)
    expect(b.height).toBe(56)
    expect(b.x).toBe(Math.round((1920 - 260) / 2))
    expect(b.y).toBeLessThan(workArea.height)
    expect(b.y + b.height).toBeLessThanOrEqual(workArea.height)
  })

  it('stays inside a work area that is too short for the margin', () => {
    const b = pillBounds({ x: 0, y: 0, width: 800, height: 80 }, 260, 56)
    expect(b.y).toBeGreaterThanOrEqual(0)
    expect(b.y + b.height).toBeLessThanOrEqual(80)
  })

  it('follows a work area that does not start at the origin', () => {
    const b = pillBounds({ x: 1920, y: 0, width: 1920, height: 1040 }, 260, 56)
    expect(b.x).toBeGreaterThanOrEqual(1920)
    expect(b.x + b.width).toBeLessThanOrEqual(1920 + 1920)
  })
})
