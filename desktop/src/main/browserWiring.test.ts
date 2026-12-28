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

/**
 * Wiring guards for the CDP driver (the "second half" of the browser tab).
 *
 * `browserDriver.ts` imports `electron` at module scope, so — same convention
 * as above — what is pinned here is the wiring: three names must agree
 * (preload channel, main handler, renderer contract) or the whole thing is a
 * call that silently does nothing.
 */
const DRIVER = 'desktop/src/main/browserDriver.ts'
const PRELOAD = 'desktop/src/preload/index.ts'
const CONTRACT = 'web/src/utils/clawbenchNative.ts'

describe('the CDP driver is wired end to end', () => {
  it('the driver registers its IPC handler at startup', () => {
    const index = readRepoFile(INDEX)
    expect(index).toContain("import { registerBrowserDriverIpc } from './browserDriver'")
    expect(index).toContain('registerBrowserDriverIpc()')
  })

  it('the preload exposes the same channel name the driver handles', () => {
    const preload = readRepoFile(PRELOAD)
    const driver = readRepoFile(DRIVER)
    expect(driver).toContain("ipcMain.handle('native:browser-action'")
    expect(preload).toContain("ipcRenderer.invoke('native:browser-action'")
    expect(driver).toContain("ipcMain.handle('native:browser-attach'")
    expect(preload).toContain("ipcRenderer.invoke('native:browser-attach'")
    expect(driver).toContain("ipcMain.handle('native:browser-detach'")
    expect(preload).toContain("ipcRenderer.invoke('native:browser-detach'")
    expect(driver).toContain("ipcMain.handle('native:browser-dialog'")
    expect(preload).toContain("ipcRenderer.invoke('native:browser-dialog'")
  })

  it('the renderer contract declares the optional members the preload exposes', () => {
    // Optional on purpose: an old shell (or Android) has none of them, and the
    // renderer falls back to running the injected scripts itself.
    const contract = readRepoFile(CONTRACT)
    expect(contract).toMatch(/browserAction\?\(/)
    expect(contract).toMatch(/browserAttach\?\(/)
    expect(contract).toMatch(/browserDetach\?\(/)
    expect(contract).toMatch(/browserDialog\?\(/)
  })

  it('the driver only ever attaches to a webview guest, never the main window', () => {
    const src = readRepoFile(DRIVER)
    // The renderer passes a webContents id; without this check a bug there
    // would let the renderer drive the app's own page with arbitrary CDP.
    expect(src).toContain("wc.getType() !== 'webview'")
  })

  it('a click refuses when another element covers the target', () => {
    const src = readRepoFile(DRIVER)
    expect(src).toContain('coveredBy')
    expect(src).toContain('elementFromPoint')
    // and says so in the error the model reads
    expect(src).toContain('挡住了')
  })

  it('a page dialog blocks other actions with a message that names browser_dialog', () => {
    const src = readRepoFile(DRIVER)
    expect(src).toContain('Page.javascriptDialogOpening')
    expect(src).toContain('Page.handleJavaScriptDialog')
    expect(src).toContain('browser_dialog')
  })

  it('Page.enable is sent on attach, or dialog events never arrive', () => {
    // Without Page.enable the protocol sends no Page.* events at all: the page
    // sits on a confirm() and our click hangs until the 30s timeout with no
    // explanation. Verified on a real Electron guest.
    const src = readRepoFile(DRIVER)
    expect(src).toContain("sendCommand('Page.enable')")
  })

  it('Network.enable is sent on attach, or the request list is always empty', () => {
    // Same failure mode as Page.enable: without Network.enable no Network.*
    // events arrive and browser_network_requests always answers "nothing
    // recorded yet", which reads like a page with no requests.
    const src = readRepoFile(DRIVER)
    expect(src).toContain("sendCommand('Network.enable')")
  })

  it('every Network.* event is forwarded to the recorder, and the body is fetched', () => {
    // Network.enable alone is not enough: drop one of these four lines and the
    // list quietly loses that kind of request (or the detail loses the body)
    // while the state machine's own tests stay green.
    const src = readRepoFile(DRIVER)
    expect(src).toContain("'Network.requestWillBeSent'")
    expect(src).toContain("'Network.responseReceived'")
    expect(src).toContain("'Network.loadingFinished'")
    expect(src).toContain("'Network.loadingFailed'")
    expect(src).toContain("send(id, 'Network.getResponseBody'")
  })

  it('a dialog raised mid-action ends the action instead of hanging', () => {
    // mouseReleased does not return until the dialog is answered, so the action
    // must be raced against the dialog event.
    const src = readRepoFile(DRIVER)
    expect(src).toContain('Promise.race')
    expect(src).toContain('onDialog')
  })

  it('never answers a dialog on the model behalf', () => {
    // `confirm("确定删除吗")` answered with accept:true is deciding for the
    // user. Only the explicit browser_dialog call may accept.
    const src = readRepoFile(DRIVER)
    const auto = src.match(/handleJavaScriptDialog'[^)]*accept: true[^)]*\)\s*\.then/g)
    expect(auto, 'a dialog must not be auto-accepted').toBeNull()
  })

  it('clicks and typing are real CDP input, not synthetic DOM events', () => {
    const src = readRepoFile(DRIVER)
    // Real mouse/keyboard input is what the page can tell apart from a script
    // (isTrusted). `clickPoint` and `pressKey` are the only click paths here.
    expect(src).toContain('Input.dispatchMouseEvent')
    expect(src).toContain('Input.insertText')
    expect(src).toContain('Input.dispatchKeyEvent')
    // No synthetic MouseEvent click anywhere: a script-dispatched click is
    // exactly what was replaced (and it cannot see that it was blocked).
    expect(src).not.toContain("new MouseEvent")
  })
})

/**
 * 「清除浏览数据」的接线：三个名字必须一致（preload 的通道名、主进程的
 * handler、渲染层的可选成员），否则按钮点了什么都不会发生。
 *
 * 还有一条不能破：**只清浏览器分区**，不许碰 `session.defaultSession`——那里
 * 是 ClawBench 自己的登录 Cookie，清掉等于把用户踢回登录页。
 */
describe('clearing browsing data is wired end to end', () => {
  it('the main process registers the channel the preload invokes', () => {
    const browser = readRepoFile(BROWSER)
    const preload = readRepoFile(PRELOAD)
    expect(browser).toContain("ipcMain.handle('native:browser-clear-data'")
    expect(preload).toContain("ipcRenderer.invoke('native:browser-clear-data'")
  })

  it('the renderer contract declares the optional member', () => {
    const contract = readRepoFile(CONTRACT)
    expect(contract).toMatch(/browserClearData\?\(\)/)
  })

  it('only clears the browser partition, never the app session', () => {
    const browser = readRepoFile(BROWSER)
    const start = browser.indexOf("ipcMain.handle('native:browser-clear-data'")
    expect(start).toBeGreaterThan(-1)
    const handler = browser.slice(start, start + 900)
    expect(handler).toContain('ses.clearStorageData')
    expect(handler).toContain('ses.clearCache')
    expect(handler).not.toContain('defaultSession')
  })
})
