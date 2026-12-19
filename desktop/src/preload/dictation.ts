/**
 * Preload for the cross-application dictation pill ONLY.
 *
 * The pill is a readout shown over another application's window: it renders a
 * phase and two labels, and reports that its listener is installed. It has no
 * path into the app's own bridge (no settings, no credentials, no clipboard).
 *
 * Sandboxed, so it can only require Electron builtins.
 */
import { contextBridge, ipcRenderer } from 'electron'

contextBridge.exposeInMainWorld('DictationHost', {
  /** Main pushes `{ phase, labels }` whenever the take changes state. */
  onState(cb: (state: unknown) => void): void {
    ipcRenderer.on('dictation:state', (_e, state) => cb(state))
  },
  /** Listener installed — ask for the state that is current right now. */
  ready(): void {
    ipcRenderer.send('dictation:ready')
  },
})
