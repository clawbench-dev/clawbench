import { describe, expect, it } from 'vitest'
import {
  DEFAULT_SCREENSHOT_HOTKEY,
  capturedDisplayPhysicalRect,
  decodePngDataUrl,
  labelPosition,
  pagePointToScreen,
  parseProbedElements,
  parseProbedWindow,
  pickScreenSource,
  pinBoundsForSelection,
  screenRectToPage,
  screenshotFileName,
  smallestElementAt,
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
    expect(toAccelerator('Ctrl+Shift+ArrowLeft', 'win32')).toBe('Control+Shift+Left')
  })

  it('rejects what cannot be a usable global shortcut', () => {
    expect(toAccelerator('', 'win32')).toBeNull()
    expect(toAccelerator(null, 'win32')).toBeNull()
    expect(toAccelerator('Ctrl', 'win32')).toBeNull()
    expect(toAccelerator('Ctrl+A+B', 'win32')).toBeNull()
    expect(toAccelerator('Ctrl+Foo', 'win32')).toBeNull()
  })

  it('refuses a typing key, which would fire in every application', () => {
    // A global shortcut is registered system-wide: binding `A` would take a
    // screenshot every time the user types an "a" anywhere.
    expect(toAccelerator('A', 'win32')).toBeNull()
    expect(toAccelerator('7', 'win32')).toBeNull()
    expect(toAccelerator('Shift+A', 'win32')).toBeNull()
    expect(toAccelerator('Space', 'win32')).toBeNull()
    // A bare function key is the one allowed exception (F1 is the default),
    // and any real modifier makes a letter usable again.
    expect(toAccelerator('F9', 'win32')).toBe('F9')
    expect(toAccelerator('Shift+F9', 'win32')).toBe('Shift+F9')
    expect(toAccelerator('Alt+A', 'win32')).toBe('Alt+A')
  })
})

describe('pickScreenSource', () => {
  const source = (id: string, displayId: string, width = 1920, height = 1080) => ({
    id,
    display_id: displayId,
    thumbnail: { isEmpty: () => false, getSize: () => ({ width, height }) },
  })

  it('prefers the source whose display_id matches', () => {
    const sources = [source('screen:0:0', '1'), source('screen:1:0', '2')]
    expect(pickScreenSource(sources, 2, 0)?.id).toBe('screen:1:0')
  })

  it('falls back to the display position when display_id is empty', () => {
    const sources = [source('screen:0:0', ''), source('screen:1:0', '')]
    expect(pickScreenSource(sources, 99, 1)?.id).toBe('screen:1:0')
  })

  it('matches by frame size when display_id is empty and the order differs', () => {
    // The second source is the 2560-wide display even though it is listed
    // first; picking by position would capture the wrong monitor.
    const sources = [source('screen:0:0', '', 2560, 1440), source('screen:1:0', '', 1920, 1080)]
    const picked = pickScreenSource(sources, 99, 1, { width: 2560, height: 1440 })
    expect(picked?.id).toBe('screen:0:0')
  })

  it('tolerates a fractional-scale frame that is a few pixels off', () => {
    const sources = [source('screen:0:0', '', 2398, 1348), source('screen:1:0', '', 1920, 1080)]
    const picked = pickScreenSource(sources, 99, 1, { width: 2400, height: 1350 })
    expect(picked?.id).toBe('screen:0:0')
  })

  it('picks the proportional frame when a Wayland/high-DPI capture is 25% off the requested size', () => {
    // The cursor is on the 1280x720 display (second display, asked for at
    // 1.25x → 1600x900); the compositor returned 1280x720 for it. The other
    // source is the 1920x1080 monitor listed first. No candidate is within 2%,
    // and both are 16:9, so the old shape/index fallback picked the wrong one.
    const sources = [source('screen:0:0', '', 1920, 1080), source('screen:1:0', '', 1280, 720)]
    const picked = pickScreenSource(sources, 99, 1, { width: 1600, height: 900 })
    expect(picked?.id).toBe('screen:1:0')
  })

  it('picks the closest size even when position points at the other monitor', () => {
    // Expected 1280x720 (ratio 0.75); the first source is 1600x900 (ratio
    // 1.5, off by 1.5) and the second is 1920x1080 (ratio 2.5, off by 2.5).
    const sources = [source('screen:0:0', '', 1600, 900), source('screen:1:0', '', 1920, 1080)]
    const picked = pickScreenSource(sources, 99, 1, { width: 1280, height: 720 })
    expect(picked?.id).toBe('screen:0:0')
  })

  it('uses position as the tie-break when the closest frames are equally close', () => {
    const sources = [source('screen:0:0', '', 1920, 1080), source('screen:1:0', '', 1920, 1080)]
    expect(pickScreenSource(sources, 99, 1, { width: 1600, height: 900 })?.id).toBe('screen:1:0')
  })

  it('ignores empty thumbnails when ranking by size', () => {
    const empty = {
      id: 'screen:0:0',
      display_id: '',
      thumbnail: { isEmpty: () => true, getSize: () => ({ width: 0, height: 0 }) },
    }
    const real = source('screen:1:0', '', 1280, 720)
    const picked = pickScreenSource([empty, real], 99, 0, { width: 1600, height: 900 })
    expect(picked?.id).toBe('screen:1:0')
  })

  it('keeps the position when both screens have the same resolution', () => {
    const sources = [source('screen:0:0', ''), source('screen:1:0', '')]
    expect(pickScreenSource(sources, 99, 1, { width: 1920, height: 1080 })?.id).toBe('screen:1:0')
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


// ── window / control picking ───────────────────────────────────────────────

describe('parseProbedWindow', () => {
  const valid = {
    handle: 1234,
    title: 'Notepad',
    class: 'Notepad',
    pid: 99,
    rect: { left: 100, top: 100, width: 800, height: 600 },
  }

  it('reads a well-formed window reply', () => {
    expect(parseProbedWindow({ window: valid })).toEqual({
      handle: 1234,
      title: 'Notepad',
      class: 'Notepad',
      pid: 99,
      rect: { left: 100, top: 100, width: 800, height: 600 },
    })
  })

  it('returns null when there is no window (pointer over the desktop)', () => {
    expect(parseProbedWindow({})).toBeNull()
    expect(parseProbedWindow({ window: null })).toBeNull()
    expect(parseProbedWindow(null)).toBeNull()
    expect(parseProbedWindow(undefined)).toBeNull()
  })

  it('returns null when a field is missing or of the wrong type', () => {
    expect(parseProbedWindow({ window: { ...valid, handle: 0 } })).toBeNull()
    expect(parseProbedWindow({ window: { ...valid, handle: '1234' } })).toBeNull()
    expect(parseProbedWindow({ window: { ...valid, rect: { left: 0, top: 0, width: 0, height: 10 } } })).toBeNull()
    expect(parseProbedWindow({ window: { ...valid, rect: { left: 0, top: 0, width: '10', height: 10 } } })).toBeNull()
    expect(parseProbedWindow({ window: { ...valid, rect: null } })).toBeNull()
  })

  it('keeps empty strings for missing title and class', () => {
    const got = parseProbedWindow({ window: { handle: 5, rect: valid.rect } })
    expect(got).toMatchObject({ handle: 5, title: '', class: '', pid: 0 })
  })
})

describe('parseProbedElements', () => {
  it('reads controls and drops malformed entries', () => {
    const got = parseProbedElements({
      elements: [
        { name: 'OK', role: 'button', rect: { left: 10, top: 20, width: 60, height: 24 } },
        { name: 'Broken', rect: { left: 0, top: 0, width: 0, height: 0 } },
        'nonsense',
        { role: 'edit', rect: { left: 10, top: 50, width: 120, height: 22 } },
      ],
    })
    expect(got).toHaveLength(2)
    expect(got[0]).toEqual({
      name: 'OK',
      role: 'button',
      rect: { left: 10, top: 20, width: 60, height: 24 },
    })
    expect(got[1]).toMatchObject({ name: '', role: 'edit' })
  })

  it('returns an empty list when there are no elements', () => {
    expect(parseProbedElements({})).toEqual([])
    expect(parseProbedElements({ elements: 'nope' })).toEqual([])
    expect(parseProbedElements(null)).toEqual([])
  })
})

describe('capturedDisplayPhysicalRect', () => {
  it('scales DIP bounds to physical pixels', () => {
    expect(capturedDisplayPhysicalRect({ x: 0, y: 0, width: 1920, height: 1080 }, 1.5)).toEqual({
      left: 0,
      top: 0,
      width: 2880,
      height: 1620,
    })
  })

  it('keeps a secondary monitor offset', () => {
    expect(capturedDisplayPhysicalRect({ x: 1920, y: 0, width: 1280, height: 720 }, 2)).toEqual({
      left: 3840,
      top: 0,
      width: 2560,
      height: 1440,
    })
  })

  it('falls back to scale 1 when the factor is unusable', () => {
    expect(capturedDisplayPhysicalRect({ x: 0, y: 0, width: 800, height: 600 }, 0)).toEqual({
      left: 0,
      top: 0,
      width: 800,
      height: 600,
    })
  })
})

describe('screenRectToPage', () => {
  const display = { left: 0, top: 0, width: 2880, height: 1620 }

  it('converts a physical rect into CSS pixels of the page', () => {
    // 2880 physical px mapped onto a 1440 CSS px page: half scale.
    expect(
      screenRectToPage({ left: 288, top: 162, width: 1440, height: 810 }, display, 1440, 810),
    ).toEqual({ x: 144, y: 81, w: 720, h: 405 })
  })

  it('accounts for a display that does not start at the origin', () => {
    const second = { left: 3840, top: 0, width: 2560, height: 1440 }
    expect(screenRectToPage({ left: 3840, top: 0, width: 2560, height: 1440 }, second, 1280, 720)).toEqual({
      x: 0,
      y: 0,
      w: 1280,
      h: 720,
    })
  })

  it('clamps a window that overhangs the captured display', () => {
    const got = screenRectToPage({ left: 2400, top: -100, width: 1000, height: 400 }, display, 1440, 810)
    expect(got).not.toBeNull()
    expect(got!.x + got!.w).toBeLessThanOrEqual(1440)
    expect(got!.y).toBe(0)
  })

  it('returns null for a window entirely outside the display', () => {
    expect(screenRectToPage({ left: 10000, top: 0, width: 100, height: 100 }, display, 1440, 810)).toBeNull()
  })

  it('returns null for degenerate inputs', () => {
    expect(screenRectToPage({ left: 0, top: 0, width: 10, height: 10 }, { left: 0, top: 0, width: 0, height: 0 }, 100, 100)).toBeNull()
    expect(screenRectToPage({ left: 0, top: 0, width: 10, height: 10 }, display, 0, 100)).toBeNull()
  })
})

describe('pagePointToScreen', () => {
  const display = { left: 3840, top: 0, width: 2560, height: 1440 }

  it('maps the page centre to the display centre in physical pixels', () => {
    expect(pagePointToScreen(640, 360, display, 1280, 720)).toEqual({ x: 5120, y: 720 })
  })

  it('clamps points outside the page to the display edge', () => {
    expect(pagePointToScreen(-50, 9999, display, 1280, 720)).toEqual({ x: 3840, y: 1440 })
  })
})

describe('smallestElementAt', () => {
  const elements = [
    { name: 'row', role: 'listitem', rect: { left: 0, top: 0, width: 400, height: 40 } },
    { name: 'button', role: 'button', rect: { left: 10, top: 5, width: 80, height: 30 } },
    { name: 'label', role: 'text', rect: { left: 100, top: 10, width: 60, height: 20 } },
  ]

  it('picks the innermost control under the pointer', () => {
    expect(smallestElementAt(elements, 50, 20)).toBe(1)
    expect(smallestElementAt(elements, 120, 20)).toBe(2)
    expect(smallestElementAt(elements, 350, 20)).toBe(0)
  })

  it('returns -1 when nothing is under the pointer', () => {
    expect(smallestElementAt(elements, 500, 20)).toBe(-1)
    expect(smallestElementAt([], 10, 10)).toBe(-1)
  })

  it('treats the right and bottom edges as outside', () => {
    // The button ends at x=90; x=90 belongs to the row behind it.
    expect(smallestElementAt(elements, 90, 20)).toBe(0)
  })
})

describe('labelPosition', () => {
  it('sits above the box when there is room', () => {
    expect(labelPosition({ x: 100, y: 100, w: 300, h: 200 }, 120, 21, 1440, 810)).toEqual({
      left: 100,
      top: 73,
    })
  })

  it('drops below the box when there is no room above', () => {
    const got = labelPosition({ x: 100, y: 10, w: 300, h: 200 }, 120, 21, 1440, 810)
    expect(got.top).toBeGreaterThan(10 + 200)
  })

  it('clamps to the page horizontally and vertically', () => {
    const got = labelPosition({ x: 1400, y: 800, w: 300, h: 200 }, 120, 21, 1440, 810)
    expect(got.left + 120).toBeLessThanOrEqual(1440)
    expect(got.top + 21).toBeLessThanOrEqual(810)
  })
})
