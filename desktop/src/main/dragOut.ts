import { nativeImage } from 'electron'
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { downloadFileByPathTo } from './download'

/**
 * Drag project files OUT to the OS desktop / another app.
 *
 * A browser can do this with the non-standard `DownloadURL` drag type; the
 * desktop shell cannot (Electron does not wire that type), so the main process
 * streams each file to a temp dir and then hands the local paths to Chromium's
 * native file drag (`webContents.startDrag`). The temp copies are left for the
 * OS to pick up — the drop target copies or moves them itself.
 */

/** Drag image. Reuses the packaged app logo; falls back to a 1x1 PNG so a
 *  missing resource cannot make the whole drag a no-op (macOS rejects an empty
 *  icon). */
export function dragIcon(): Electron.NativeImage {
  try {
    const img = nativeImage.createFromPath(path.join(process.resourcesPath, 'logo.png'))
    if (!img.isEmpty()) return img.resize({ width: 32, height: 32 })
  } catch {
    /* icon missing */
  }
  return nativeImage.createFromDataURL(
    'data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==',
  )
}

/**
 * Fetch every path into a temp dir and start a native file drag.
 *
 * Returns the local paths handed to the OS (empty when nothing could be
 * fetched, in which case no drag is started). Individual failures are skipped
 * so one unreadable path does not cancel the rest.
 */
export async function startFileDragOut(
  webContents: Pick<Electron.WebContents, 'startDrag'>,
  paths: string[],
): Promise<string[]> {
  if (!paths.length) return []
  const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'clawbench-dragout-'))
  const files: string[] = []
  for (const p of paths) {
    try {
      const dest = path.join(tmpDir, path.basename(p))
      await downloadFileByPathTo(p, dest)
      files.push(dest)
    } catch {
      /* skip unshareable */
    }
  }
  if (!files.length) return []
  webContents.startDrag({ file: files[0], files, icon: dragIcon() })
  return files
}
