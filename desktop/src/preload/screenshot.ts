/**
 * Preload for the screenshot picker document ONLY.
 *
 * Kept separate from `index.js` for the same reason as the floating capsule:
 * the main window's bridge exposes server credentials, tunnel control and
 * download handles, and a full-screen document that paints whatever was on the
 * desktop must not be able to reach any of them. The picker needs exactly the
 * verbs below and nothing else.
 *
 * Sandboxed, so it can only require Electron builtins — no local imports.
 */
import { contextBridge, ipcRenderer } from 'electron'

contextBridge.exposeInMainWorld('ScreenshotHost', {
  /** The frozen picture, the overlay's own labels, and the captured display
   *  in physical pixels (the space the window probe speaks). */
  init: () =>
    ipcRenderer.invoke('screenshot:init') as Promise<{
      dataUrl: string
      labels: Record<string, string>
      display?: { left: number; top: number; width: number; height: number }
      /** Whether the OS window probe is available on this machine. */
      pick?: boolean
    } | null>,
  /** The picture is painted; main may show the window now (avoids a black flash). */
  shown: () => {
    ipcRenderer.send('screenshot:shown')
  },
  cancel: () => {
    ipcRenderer.send('screenshot:cancel')
  },
  copy: (dataUrl: string) =>
    ipcRenderer.invoke('screenshot:copy', dataUrl) as Promise<{ ok: boolean }>,
  save: (dataUrl: string) =>
    ipcRenderer.invoke('screenshot:save', dataUrl) as Promise<{
      ok: boolean
      canceled?: boolean
      error?: string
    }>,
  pin: (payload: { dataUrl: string; x: number; y: number; w: number; h: number }) =>
    ipcRenderer.invoke('screenshot:pin', payload) as Promise<{ ok: boolean }>,
  /** Copy a plain-text string (the eyedropper's colour value). */
  copyText: (text: string) =>
    ipcRenderer.invoke('screenshot:copy-text', text) as Promise<{ ok: boolean }>,
  /** The window under a screen point (physical pixels). */
  probeWindow: (x: number, y: number) =>
    ipcRenderer.invoke('screenshot:probe-window', { x, y }) as Promise<{
      ok: boolean
      window?: {
        handle: number
        title: string
        class: string
        pid: number
        rect: { left: number; top: number; width: number; height: number }
      } | null
    }>,
  /** The controls inside a window (UI Automation). */
  probeElements: (handle: number) =>
    ipcRenderer.invoke('screenshot:probe-elements', handle) as Promise<{
      ok: boolean
      elements?: Array<{
        name: string
        role: string
        rect: { left: number; top: number; width: number; height: number }
      }>
    }>,
})
