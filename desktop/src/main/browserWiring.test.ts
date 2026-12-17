import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Wiring guards for the in-app browser tab.
 *
 * `browser.ts`, `window.ts` and `index.ts` import `electron` at module scope, so
 * no unit test can load them (same convention as `certificateWiring.test.ts`).
 * The decisions themselves are covered by `browserPolicy.test.ts`; what is
 * pinned here is that they are actually wired — and that the three things that
 * make `<webview>` safe are all present.
 *
 * Failure modes this catches:
 *  - `webviewTag` not turned on: the tag is inert, the tab is blank forever;
 *  - `will-attach-webview` missing or not stripping `preload`: a webview a
 *    user-written app creates runs with whatever it asked for;
 *  - the partition rules installed on the default session instead of the
 *    browser partition: an app-created webview with a different partition
 *    bypasses them.
 */

const repoRoot = resolve(__dirname, '../../..')

function readRepoFile(rel: string): string {
  return readFileSync(resolve(repoRoot, rel), 'utf8')
}

const WINDOW = 'desktop/src/main/window.ts'
const INDEX = 'desktop/src/main/index.ts'
const BROWSER = 'desktop/src/main/browser.ts'

describe('the main window enables <webview>', () => {
  it('turns on webviewTag in the main window webPreferences', () => {
    const src = readRepoFile(WINDOW)
    const start = src.indexOf('minWidth: MIN_WINDOW_WIDTH')
    expect(start, 'main window options block not found').toBeGreaterThan(-1)
    const block = src.slice(start, start + 800)
    expect(block).toContain('webviewTag: true')
  })

  it('hangs the webview guard on the main window webContents', () => {
    const src = readRepoFile(WINDOW)
    expect(src).toContain("import { attachWebviewGuard } from './browser'")
    expect(src).toContain('attachWebviewGuard(mainWindow.webContents)')
  })
})

describe('the webview guard', () => {
  it('rewrites preferences unconditionally and strips the preload', () => {
    const src = readRepoFile(BROWSER)
    expect(src).toContain("contents.on('will-attach-webview'")
    expect(src).toContain('applyForcedGuestPreferences(')
    // The rewrite must not be conditional on the partition: the event cannot
    // tell our tab from one a user-written app created.
    const guard = src.slice(src.indexOf("contents.on('will-attach-webview'"))
    expect(guard).not.toContain('BROWSER_PARTITION')
  })

  it('refuses a webview pointed at a non-http(s) URL', () => {
    const src = readRepoFile(BROWSER)
    // `about:blank` is the one exception: a fresh tab has no page yet, so that
    // is what its tag is created with. The guard therefore calls the src
    // predicate, which allows it on top of http/https.
    expect(src).toContain('isAllowedBrowserSrc(src)')
    expect(src).toContain('event.preventDefault()')
  })
})

describe('the browser partition rules', () => {
  it('installs them on the browser partition, not the default session', () => {
    const src = readRepoFile(BROWSER)
    expect(src).toContain('session.fromPartition(BROWSER_PARTITION)')
    expect(src).toContain('setPermissionRequestHandler')
    expect(src).toContain('setPermissionCheckHandler')
    expect(src).toContain("ses.on('will-download'")
    expect(src).toContain('ses.webRequest.onBeforeRequest')
    expect(src).toContain('setWindowOpenHandler')
  })

  it('is called at startup, after ready', () => {
    const src = readRepoFile(INDEX)
    expect(src).toContain("import { installBrowserPartitionRules } from './browser'")
    expect(src).toContain('installBrowserPartitionRules()')
    // It must run after the main window is created: `session.fromPartition`
    // does not exist before `app.whenReady()`, and the window is created there.
    const installAt = src.indexOf('installBrowserPartitionRules()')
    const createAt = src.indexOf('createMainWindow()')
    expect(createAt).toBeGreaterThan(-1)
    expect(installAt).toBeGreaterThan(createAt)
  })
})
