import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mkdtempSync, rmSync, readdirSync } from 'node:fs'
import { tmpdir } from 'node:os'
import path from 'node:path'

/**
 * The desktop drag-out: files are streamed to a temp dir, then handed to
 * Chromium's native drag (`webContents.startDrag`). These tests pin that a
 * failed path is skipped (not fatal), nothing is dragged when every path fails,
 * and the icon is never empty (macOS rejects an empty drag image).
 */

const { downloadFileByPathTo, icon } = vi.hoisted(() => ({
  downloadFileByPathTo: vi.fn(),
  icon: { isEmpty: () => false, resize: vi.fn() },
}))

vi.mock('electron', () => ({
  nativeImage: {
    createFromPath: vi.fn(() => icon),
    createFromDataURL: vi.fn(() => icon),
  },
}))

vi.mock('./download', () => ({ downloadFileByPathTo }))

import { startFileDragOut, dragIcon } from './dragOut'

describe('startFileDragOut', () => {
  let startDrag: ReturnType<typeof vi.fn<(item: { file: string; files: string[]; icon: unknown }) => void>>
  let webContents: Pick<Electron.WebContents, 'startDrag'>
  const created: string[] = []

  beforeEach(() => {
    downloadFileByPathTo.mockReset()
    icon.isEmpty = () => false
    startDrag = vi.fn()
    webContents = { startDrag } as unknown as Pick<Electron.WebContents, 'startDrag'>
  })

  afterEach(() => {
    for (const d of created.splice(0)) rmSync(d, { recursive: true, force: true })
  })

  it('does nothing for an empty path list', async () => {
    await expect(startFileDragOut(webContents, [])).resolves.toEqual([])
    expect(startDrag).not.toHaveBeenCalled()
  })

  it('streams every path and starts one native drag with the temp files', async () => {
    downloadFileByPathTo.mockImplementation(async (_p: string, dest: string) => {
      created.push(path.dirname(dest))
    })

    const files = await startFileDragOut(webContents, ['a.txt', 'dir/b.md'])

    expect(files).toHaveLength(2)
    expect(files.map(f => path.basename(f))).toEqual(['a.txt', 'b.md'])
    expect(startDrag).toHaveBeenCalledTimes(1)
    const item = startDrag.mock.calls[0][0] as { files: string[]; icon: unknown }
    expect(item.files).toEqual(files)
    expect(item.icon).toBeTruthy()
  })

  it('skips a path that fails to fetch and drags the rest', async () => {
    downloadFileByPathTo.mockImplementation(async (p: string, dest: string) => {
      created.push(path.dirname(dest))
      if (p === 'bad.txt') throw new Error('HTTP 404')
    })

    const files = await startFileDragOut(webContents, ['bad.txt', 'ok.txt'])

    expect(files.map(f => path.basename(f))).toEqual(['ok.txt'])
    expect(startDrag).toHaveBeenCalledTimes(1)
  })

  it('starts no drag when every path fails', async () => {
    downloadFileByPathTo.mockRejectedValue(new Error('HTTP 404'))

    await expect(startFileDragOut(webContents, ['a.txt'])).resolves.toEqual([])
    expect(startDrag).not.toHaveBeenCalled()
  })

  it('falls back to a 1x1 PNG icon when the packaged logo is missing', () => {
    ;(icon as { isEmpty: () => boolean }).isEmpty = () => true
    expect(dragIcon()).toBeTruthy()
  })
})
