/**
 * Preload for a pinned picture window ONLY.
 *
 * The pin is a display-only surface: drag it, zoom it, adjust its opacity, ask
 * for the native context menu. It has no path into the app's own bridge.
 *
 * Sandboxed, so it can only require Electron builtins.
 */
import { contextBridge, ipcRenderer } from 'electron'

contextBridge.exposeInMainWorld('PinHost', {
  init: () =>
    ipcRenderer.invoke('pin:init') as Promise<{
      dataUrl: string
      labels: Record<string, string>
    } | null>,
  dragStart: (x: number, y: number) => {
    ipcRenderer.send('pin:drag-start', x, y)
  },
  dragEnd: () => {
    ipcRenderer.send('pin:drag-end')
  },
  close: () => {
    ipcRenderer.send('pin:close')
  },
  /** Right-click: the native menu is built in the main process. */
  context: () => {
    ipcRenderer.send('pin:context')
  },
  zoom: (deltaY: number) => {
    ipcRenderer.send('pin:zoom', deltaY)
  },
  opacity: (deltaY: number) => {
    ipcRenderer.send('pin:opacity', deltaY)
  },
})
