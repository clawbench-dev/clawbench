import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'

/**
 * 「复制为截图」的出口：写剪贴板还是落盘。
 *
 * 四级分派必须各有测试，因为它决定用户拿到什么：
 *   原生桥 → 浏览器 ClipboardItem → 落盘 → 失败
 * 其中最容易被改坏的是「浏览器路径必须在点击的同一拍同步发起」：先 await 截图再
 * 调 clipboard.write 会丢用户激活，点了没反应。
 */

const { saveBlob, blobToBase64 } = vi.hoisted(() => ({
  saveBlob: vi.fn(),
  blobToBase64: vi.fn(async () => 'BASE64PNG'),
}))
vi.mock('@/utils/download', () => ({ saveBlob }))
vi.mock('@/utils/snapshotCapture', () => ({ blobToBase64 }))

const { getNative } = vi.hoisted(() => ({ getNative: vi.fn() }))
vi.mock('@/utils/clawbenchNative', () => ({ getNative }))

import { writeImageToClipboard } from '@/utils/imageClipboard.ts'

function pngBlob(): Blob {
  return new Blob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' })
}

beforeEach(() => {
  saveBlob.mockClear()
  blobToBase64.mockClear()
  getNative.mockReturnValue(undefined)
  // Default: insecure context (plain LAN http) — the browser clipboard is out.
  Object.defineProperty(window, 'isSecureContext', { configurable: true, value: false })
  delete (globalThis as { ClipboardItem?: unknown }).ClipboardItem
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: undefined })
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('writeImageToClipboard', () => {
  it('uses the native bridge when the shell implements it', async () => {
    const writeClipboardImage = vi.fn(async () => {})
    getNative.mockReturnValue({ writeClipboardImage })

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('copied')
    expect(writeClipboardImage).toHaveBeenCalledWith('BASE64PNG')
    expect(saveBlob).not.toHaveBeenCalled()
  })

  it('uses the browser clipboard in a secure context', async () => {
    Object.defineProperty(window, 'isSecureContext', { configurable: true, value: true })
    const write = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { write } })
    ;(globalThis as { ClipboardItem?: unknown }).ClipboardItem = class {
      constructor(public readonly items: Record<string, unknown>) {}
    }

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('copied')
    expect(write).toHaveBeenCalledTimes(1)
    expect(saveBlob).not.toHaveBeenCalled()
  })

  it('constructs the ClipboardItem SYNCHRONOUSLY, before the screenshot resolves', async () => {
    // The user-activation rule: `clipboard.write` must be called in the same
    // tick as the click, so the item is built from the still-pending promise.
    Object.defineProperty(window, 'isSecureContext', { configurable: true, value: true })
    const write = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { write } })
    const seen: unknown[] = []
    ;(globalThis as { ClipboardItem?: unknown }).ClipboardItem = class {
      constructor(items: Record<string, unknown>) {
        seen.push(items)
      }
    }

    let resolveBlob!: (b: Blob) => void
    const pending = new Promise<Blob>((res) => { resolveBlob = res })
    const resultPromise = writeImageToClipboard(pending, 'shot.png')

    // Before the screenshot finishes: the item is already handed to the API.
    expect(seen).toHaveLength(1)
    expect(write).toHaveBeenCalledTimes(1)
    expect(seen[0]).toHaveProperty('image/png')
    expect((seen[0] as Record<string, unknown>)['image/png']).toBeInstanceOf(Promise)

    resolveBlob(pngBlob())
    await expect(resultPromise).resolves.toBe('copied')
  })

  it('reports saved-insecure (not plain saved) when the origin cannot use the clipboard at all', async () => {
    // Plain http on a LAN address: `navigator.clipboard` does not exist. The
    // caller must show a "needs HTTPS" hint instead of a bare "saved", or the
    // user reads it as the feature being broken.
    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('saved-insecure')
    expect(saveBlob).toHaveBeenCalledTimes(1)
    expect(saveBlob.mock.calls[0][1]).toBe('shot.png')
  })

  it('falls back to plain saved when the native writer returns false', async () => {
    // Android's synchronous @JavascriptInterface bridge reports success through
    // a boolean. A false must not be read as "copied" — the toast would claim
    // the image is on the clipboard while nothing was written.
    const writeClipboardImage = vi.fn(() => false)
    getNative.mockReturnValue({ writeClipboardImage })

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('saved')
    expect(saveBlob).toHaveBeenCalledTimes(1)
  })

  it('falls back to plain saved when the native writer throws', async () => {
    const writeClipboardImage = vi.fn(async () => { throw new Error('denied') })
    getNative.mockReturnValue({ writeClipboardImage })

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    // The origin is fine — the write itself failed. Not a "needs HTTPS" case.
    expect(result).toBe('saved')
    expect(saveBlob).toHaveBeenCalledTimes(1)
  })

  it('falls back to saving when the browser clipboard write rejects', async () => {
    Object.defineProperty(window, 'isSecureContext', { configurable: true, value: true })
    const write = vi.fn(async () => { throw new Error('denied') })
    Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { write } })
    ;(globalThis as { ClipboardItem?: unknown }).ClipboardItem = class {
      constructor(_items: Record<string, unknown>) {}
    }

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('saved')
    expect(saveBlob).toHaveBeenCalledTimes(1)
  })

  it('uses the native downloadBlob to save on hosts without a clipboard writer', async () => {
    const downloadBlob = vi.fn(async () => {})
    getNative.mockReturnValue({ downloadBlob })

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('saved')
    expect(downloadBlob).toHaveBeenCalledWith('BASE64PNG', 'shot.png')
    expect(saveBlob).not.toHaveBeenCalled()
  })

  it('reports failure when the capture itself rejects (and saves nothing)', async () => {
    const result = await writeImageToClipboard(Promise.reject(new Error('too big')), 'shot.png')

    expect(result).toBe('failed')
    expect(saveBlob).not.toHaveBeenCalled()
  })

  it('reports failure when saving throws too', async () => {
    saveBlob.mockImplementation(() => { throw new Error('quota') })

    const result = await writeImageToClipboard(Promise.resolve(pngBlob()), 'shot.png')

    expect(result).toBe('failed')
  })
})
