import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Wiring guards for the localStorage mirror.
 *
 * Every per-device preference (theme, wallpaper, UI scale, dock layout) lives
 * in Chromium's localStorage, which is a different store from the shell's
 * settings file and has gone missing before — after a scheme change (a new
 * origin starts empty) and after a lost Chromium profile. The preload restores
 * missing keys from a per-origin mirror the main process keeps in
 * `clawbench.json`, and the main process keeps that mirror current.
 *
 * `preload/index.ts` and `bridge.ts` import Electron at module scope, so the
 * wiring is pinned at the source (same convention as `localServerWiring.test.ts`).
 */

const repoRoot = resolve(__dirname, '../../..')

function readRepoFile(rel: string): string {
  return readFileSync(resolve(repoRoot, rel), 'utf8')
}

const PRELOAD = 'desktop/src/preload/index.ts'
const BRIDGE = 'desktop/src/main/bridge.ts'
const STORE = 'desktop/src/main/store.ts'

describe('localStorage mirror wiring', () => {
  it('claims the mirror at document start, before the page reads localStorage', () => {
    const src = readRepoFile(PRELOAD)
    const at = src.indexOf("sendSync('native:take-local-storage-mirror'")
    expect(at).toBeGreaterThan(-1)
    // Must run before exposeInMainWorld: the page's bootstrap scripts read
    // localStorage as soon as they run.
    expect(at).toBeLessThan(src.indexOf('exposeInMainWorld'))
  })

  it('only fills missing keys — a value the page already has wins', () => {
    const src = readRepoFile(PRELOAD)
    expect(src).toContain('window.localStorage.getItem(key) === null')
    expect(src).toContain('window.localStorage.setItem(key, value)')
  })

  it('pushes the final state when the page goes away', () => {
    const src = readRepoFile(PRELOAD)
    expect(src).toContain("send('native:local-storage-mirror'")
    expect(src).toContain("MIRROR_KEY_PREFIX = 'clawbench'")
    expect(src).toContain("addEventListener('pagehide'")
  })

  it('the main process snapshots the page localStorage on a timer and on quit', () => {
    // The preload's world is isolated, so its hooks cannot see the page's
    // writes; the main process reads the real localStorage periodically.
    const src = readRepoFile(BRIDGE)
    expect(src).toContain('async function syncLocalStorageMirror')
    expect(src).toContain('setInterval(() => {')
    expect(src).toContain("app.on('before-quit'")
  })

  it('carries the old origin to the new one before navigating on both address-changing channels', () => {
    const src = readRepoFile(BRIDGE)
    // Both handlers that move the window to another origin must carry first:
    // after `loadURL` the old origin's localStorage is gone.
    const connect = src.match(/native:connect-to-server[\s\S]*?\n  \}\)\n/)
    expect(connect, 'connect-to-server handler not found').not.toBeNull()
    expect(connect![0]).toContain('await carryLocalStorageToOrigin(')
    expect(connect![0].indexOf('carryLocalStorageToOrigin')).toBeLessThan(connect![0].indexOf('w.loadURL(target)'))

    const switchUrl = src.match(/native:switch-server-url[\s\S]*?\n  \}\)\n/)
    expect(switchUrl, 'switch-server-url handler not found').not.toBeNull()
    expect(switchUrl![0]).toContain('await carryLocalStorageToOrigin(')
    expect(switchUrl![0].indexOf('carryLocalStorageToOrigin')).toBeLessThan(switchUrl![0].indexOf('loadURL(url)'))
  })

  it('registers the mirror channels in the bridge', () => {
    const src = readRepoFile(BRIDGE)
    expect(src).toContain("ipcMain.on('native:take-local-storage-mirror'")
    expect(src).toContain("ipcMain.on('native:local-storage-mirror'")
    expect(src).toContain("getStore().set('localStorageMirror'")
  })

  it('keeps the mirror in the shell settings file, not in localStorage', () => {
    // The whole point: the mirror survives a lost Chromium store.
    const src = readRepoFile(STORE)
    expect(src).toContain('localStorageMirror: LocalStorageMirror')
    expect(src).toContain('localStorageMirror: {},')
  })
})
