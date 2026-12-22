import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Wiring guards for carrying localStorage across an origin change (http → https
 * after a certificate was generated).
 *
 * `bridge.ts` and `preload/index.ts` import Electron, so the modules cannot be
 * loaded here. The failure mode is silent — the new origin simply starts empty
 * and every per-device preference looks reset — so the wiring is pinned at the
 * source, following the repo's convention (see `localServerWiring.test.ts`).
 * The pure decisions are covered by `originState.test.ts`.
 */

const repoRoot = resolve(__dirname, '../../..')

function readRepoFile(rel: string): string {
  return readFileSync(resolve(repoRoot, rel), 'utf8')
}

const BRIDGE = 'desktop/src/main/bridge.ts'
const PRELOAD = 'desktop/src/preload/index.ts'

describe('origin-state transfer wiring', () => {
  it('captures before navigating on both address-changing channels', () => {
    const src = readRepoFile(BRIDGE)
    // Both handlers that move the window to another origin must snapshot the
    // outgoing page first: after `loadURL` the old origin's storage is gone.
    const connect = src.match(/native:connect-to-server[\s\S]*?\n  \}\)\n/)
    expect(connect, 'connect-to-server handler not found').not.toBeNull()
    expect(connect![0]).toContain('await captureOriginState(')
    expect(connect![0].indexOf('captureOriginState')).toBeLessThan(connect![0].indexOf('w.loadURL(target)'))

    const switchUrl = src.match(/native:switch-server-url[\s\S]*?\n  \}\)\n/)
    expect(switchUrl, 'switch-server-url handler not found').not.toBeNull()
    expect(switchUrl![0]).toContain('await captureOriginState(')
    expect(switchUrl![0].indexOf('captureOriginState')).toBeLessThan(switchUrl![0].indexOf('loadURL(url)'))
  })

  it('only captures when the host is the same and the scheme changed', () => {
    const src = readRepoFile(BRIDGE)
    const fn = src.match(/async function captureOriginState[\s\S]*?\n\}\n/)
    expect(fn, 'captureOriginState not found').not.toBeNull()
    expect(fn![0]).toContain('shouldTransferOriginState(from, target)')
    expect(fn![0]).toContain("getStore().set('pendingOriginState'")
  })

  it('claims the snapshot from the preload with a synchronous IPC', () => {
    const src = readRepoFile(PRELOAD)
    expect(src).toContain("ipcRenderer.sendSync('native:take-origin-state'")
    // Must run before the page's own bootstrap scripts read localStorage: a
    // top-level statement in the preload is the only place that guarantees it.
    expect(src.indexOf('native:take-origin-state')).toBeLessThan(src.indexOf('exposeInMainWorld'))
    expect(src).toContain('window.localStorage.getItem(key) === null')
  })

  it('registers the channel the preload calls', () => {
    const src = readRepoFile(BRIDGE)
    expect(src).toContain("ipcMain.on('native:take-origin-state'")
    expect(src).toContain('consumePendingOriginState(')
  })
})
