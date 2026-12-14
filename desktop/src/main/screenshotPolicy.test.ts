import { describe, expect, it } from 'vitest'
import {
  DEFAULT_SCREENSHOT_HOTKEY,
  decodePngDataUrl,
  pickScreenSource,
  pinBoundsForSelection,
  screenshotFileName,
  toAccelerator,
  zoomedPinSize,
} from './screenshotPolicy'

/**
 * Pure decisions of the screenshot tool. The Electron plumbing is covered by
 * screenshot.test.ts; everything here is the part that can silently do the
 * wrong thing (a wrong accelerator leaves no hotkey, a wrong source captures
 * the other monitor, a wrong save name is rejected on Windows).
 */

describe('toAccelerator', () => {
  it('passes a plain function key through', () => {
    expect(toAccelerator('F1', 'win32')).toBe('F1')
    expect(toAccelerator(DEFAULT_SCREENSHOT_HOTKEY, 'linux')).toBe('F1')
  })

  it('maps the recorder’s modifier names to Electron’s', () => {
    expect(toAccelerator('Ctrl+Shift+A', 'win32')).toBe('Control+Shift+A')
    expect(toAccelerator('Alt+Shift+S', 'linux')).toBe('Alt+Shift+S')
  })

  it('maps Meta to Command on macOS and Super elsewhere', () => {
    expect(toAccelerator('Meta+S', 'darwin')).toBe('Command+S')
    expect(toAccelerator('Meta+S', 'win32')).toBe('Super+S')
    expect(toAccelerator('Cmd+S', 'darwin')).toBe('Command+S')
  })

  it('maps arrow key names to Electron’s short forms', () => {
    expect(toAccelerator('Ctrl+ArrowUp', 'win32')).toBe('Control+Up')
    expect(toAccelerator('Shift+ArrowLeft', 'win32')).toBe('Shift+Left')
  })

  it('rejects what cannot be a usable global shortcut', () => {
    expect(toAccelerator('', 'win32')).toBeNull()
    expect(toAccelerator(null, 'win32')).toBeNull()
    expect(toAccelerator('Ctrl', 'win32')).toBeNull()
    expect(toAccelerator('Ctrl+A+B', 'win32')).toBeNull()
    expect(toAccelerator('Ctrl+Foo', 'win32')).toBeNull()
  })
})

describe('pickScreenSource', () => {
  const source = (id: string, displayId: string) => ({
    id,
    display_id: displayId,
    thumbnail: { isEmpty: () => false },
  })

  it('prefers the source whose display_id matches', () => {
    const sources = [source('screen:0:0', '1'), source('screen:1:0', '2')]
    expect(pickScreenSource(sources, 2, 0)?.id).toBe('screen:1:0')
  })

  it('falls back to the display position when display_id is empty', () => {
    const sources = [source('screen:0:0', ''), source('screen:1:0', '')]
    expect(pickScreenSource(sources, 99, 1)?.id).toBe('screen:1:0')
  })

  it('uses the only source regardless of ids', () => {
    expect(pickScreenSource([source('screen:0:0', '')], 42, 3)?.id).toBe('screen:0:0')
  })

  it('returns null when nothing was enumerated', () => {
    expect(pickScreenSource([], 1, 0)).toBeNull()
  })
})

describe('screenshotFileName', () => {
  it('uses local time and a Windows-safe name', () => {
    const date = new Date(2026, 11, 14, 9, 5, 3)
    expect(screenshotFileName(date)).toBe('ClawBench_2026-12-14_09-05-03.png')
    expect(screenshotFileName(date)).not.toMatch(/[:/]/)
  })
})

describe('decodePngDataUrl', () => {
  // 1x1 transparent PNG.
  const png =
    'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=='

  it('decodes a PNG data URL', () => {
    const buf = decodePngDataUrl(png)
    expect(buf).toBeInstanceOf(Buffer)
    expect(buf!.subarray(1, 4).toString()).toBe('PNG')
  })

  it('refuses anything that is not a PNG data URL', () => {
    expect(decodePngDataUrl('data:image/jpeg;base64,AAAA')).toBeNull()
    expect(decodePngDataUrl('file:///etc/passwd')).toBeNull()
    expect(decodePngDataUrl(undefined)).toBeNull()
    expect(decodePngDataUrl('data:image/png;base64,%%%')).toBeNull()
  })
})

describe('pinBoundsForSelection', () => {
  const work = { x: 0, y: 0, width: 1920, height: 1080 }

  it('places the pin exactly over the selection', () => {
    expect(
      pinBoundsForSelection({ x: 100, y: 50, w: 300, h: 200 }, { x: 0, y: 0, width: 1920, height: 1080 }, work),
    ).toEqual({ x: 100, y: 50, width: 300, height: 200 })
  })

  it('accounts for a display that does not start at the origin', () => {
    expect(
      pinBoundsForSelection({ x: 10, y: 20, w: 100, h: 80 }, { x: 1920, y: -200, width: 1920, height: 1080 }, {
        x: 1920,
        y: -200,
        width: 1920,
        height: 1080,
      }),
    ).toEqual({ x: 1930, y: -180, width: 100, height: 80 })
  })

  it('scales a selection larger than the work area down to fit', () => {
    const b = pinBoundsForSelection(
      { x: 0, y: 0, w: 3840, h: 2160 },
      { x: 0, y: 0, width: 3840, height: 2160 },
      work,
    )
    expect(b.width).toBeLessThanOrEqual(work.width)
    expect(b.height).toBeLessThanOrEqual(work.height)
    expect(b.x).toBe(0)
    expect(b.y).toBe(0)
  })

  it('keeps a pin on screen when the selection is at the edge', () => {
    const b = pinBoundsForSelection(
      { x: 1900, y: 1000, w: 300, h: 200 },
      { x: 0, y: 0, width: 1920, height: 1080 },
      work,
    )
    expect(b.x + b.width).toBeLessThanOrEqual(work.width)
    expect(b.y + b.height).toBeLessThanOrEqual(work.height)
  })
})

describe('zoomedPinSize', () => {
  it('keeps the aspect ratio while growing', () => {
    expect(zoomedPinSize(300, 1.1, 1.5, 1920, 1080)).toEqual({ width: 330, height: 220 })
  })

  it('never shrinks below the clickable floor', () => {
    expect(zoomedPinSize(41, 0.5, 1, 1920, 1080).width).toBe(40)
  })

  it('stops at the work area', () => {
    const size = zoomedPinSize(1800, 2, 2, 1920, 1080)
    expect(size.width).toBeLessThanOrEqual(1920)
    expect(size.height).toBeLessThanOrEqual(1080)
  })
})
