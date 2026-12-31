import { app, ipcMain, shell, clipboard, nativeTheme, ClipboardItem } from 'electron'
import { DEFAULT_THEME_ID, isDarkThemeId, normalizeThemeId } from '../shared/theme'
import path from 'node:path'
import os from 'node:os'
import fs from 'node:fs'
import { getStore, initStore } from './store'
import { needsSecureContextRelaunch } from './secureContext'
import { registerRemoteControlHandlers } from './remoteControl'
import { openShareWindow } from './shareWindow'
import {
  getPassword, savePassword, savePasswordFor, getPasswordFor, removePasswordFor,
  migratePasswords, getServersForRenderer, saveServerName,
} from './secrets'
import { getEmbeddedServerInfo, isEmbeddedServerUrl, restartEmbeddedServer, setEmbeddedServerActive, startEmbeddedServer, stopEmbeddedServer } from './localServer'
import { probeServerOnline } from './serverProbe'
import { embeddedServerLabels, resolveNativeLanguage } from './labels'
import { sameServerUrl } from './localServerPolicy'
import { addForwardedPort, removeForwardedPort as rmFwd, addReverseForwardedPort, removeReverseForwardedPort as rmReverseFwd,
  getForwardedPorts, isTunnelConnected, getTunnelError, getTunnelErrorType, testPortReachable, reconnectTunnel,
  getTransportPreference, getActiveTransport, initTransportPreference, persistTransportPreference } from './tunnel'
import {
  getMainWindow, createMainWindow, showLoginPage,
  showSplashFor, dismissSplash, cancelSplash,
  checkVersionGateFor, continueVersionGate, downloadVersionFromGate,
  minimizeMainWindow, toggleMaximizeMainWindow, closeMainWindow, isMainWindowMaximized,
} from './window'
import { downloadFileByPath, downloadFileByPathTo, downloadByUrl, downloadBlob, cancelDownload } from './download'
import { startFileDragOut } from './dragOut'
import { installIntegratedUpdate } from './integratedUpdate'
import { listLanInterfaces, scanLan } from './lanScan'
import { pairDevice, deviceStatus, unpairDevice, initDeviceChannel, onServerChanged as onDeviceServerChanged, restart as restartDeviceChannel } from './deviceChannel'
import { setKeepScreenOnImpl } from './powersave'
import { dispatchOpenSession, getPendingNavigationJson, showTerminalNotification, dismissTerminalNotification } from './notification'
import type { NotificationNav } from '../shared/types'
import { markRendererReady } from './navReady'
import { clearCacheAndReload } from './session'
import { record, recordError, startClientLog, stopClientLog } from './clientLog'
import { forgetTrustedCertificates } from './certificate'
import { applyZoomFactor } from './zoom'
import { classifyUrl } from './urlPolicy'
import { shouldUseFramelessWindow } from './windowChrome'
import { registerFloatingIpc, updateFloatingColors } from './floating'
import { getCloseAction, setCloseAction } from './closeFlow'
import { registerAnnotateIpc } from './annotateOverlay'
import {
  carryAcrossOrigin,
  mirrorFor,
  originOf,
  stringEntries,
  withMirrorEntry,
} from './localStorageMirror'

/**
 * Whether an IPC sender is allowed to read the system clipboard.
 *
 * Every `native:*` handler is reachable from every webContents this app owns,
 * and the preload is shared with the share window. The clipboard is the one
 * channel where a wrong answer leaks data the user never meant to publish, so
 * the sender is checked against the configured server origin — the same rule
 * classifyUrl already uses to decide "ours" versus "someone else's".
 *
 * A frame whose URL cannot be read (detached or still on about:blank) is
 * refused: guessing "probably ours" is how this kind of handle turns into a
 * silent exfiltration path.
 */
function isTrustedClipboardSender(frame: Electron.WebFrameMain | null): boolean {
  if (!frame) return false
  // A frame with no readable URL (detached, or still about:blank) is refused
  // outright: guessing "probably ours" is how this kind of handle turns into a
  // silent exfiltration path.
  let parsed: URL
  try {
    parsed = new URL(frame.url)
  } catch {
    return false
  }
  const serverUrl = getStore().get('serverUrl')
  if (serverUrl) return classifyUrl(frame.url, serverUrl) === 'internal'
  // No server configured yet (fresh install, the login page is up). Falling back
  // to "allow" here would hand every renderer in the app an unrestricted
  // clipboard read, so the loopback origins are recognised explicitly instead —
  // that is what the embedded server and the startup page actually run on.
  return parsed.hostname === '127.0.0.1' || parsed.hostname === 'localhost' || parsed.hostname === '::1'
}

/**
 * Read the page's `clawbench*` localStorage keys into the mirror for its
 * current origin.
 *
 * The preload runs in an isolated world, so its own write hooks never see the
 * page's writes; the main process is the only place that can read the real
 * thing. Best-effort: a page that is not ready, or a failed script, leaves the
 * mirror as it was.
 */
async function snapshotLocalStorage(wc: Electron.WebContents): Promise<void> {
  const origin = originOf(wc.getURL())
  if (!origin) return
  const raw: unknown = await wc.executeJavaScript(
    'JSON.stringify(Object.fromEntries(Object.entries(localStorage).filter(([k]) => k.startsWith("clawbench"))))',
  )
  const data = stringEntries(typeof raw === 'string' ? JSON.parse(raw) : raw)
  getStore().set('localStorageMirror', withMirrorEntry(getStore().get('localStorageMirror'), origin, data))
}

/** Snapshot the page's localStorage into the mirror (timer + quit + navigation). */
async function syncLocalStorageMirror(win: Electron.BrowserWindow | null): Promise<void> {
  try {
    const wc = win && !win.isDestroyed() ? win.webContents : null
    if (!wc || wc.isDestroyed()) return
    await snapshotLocalStorage(wc)
  } catch {
    // page not ready / navigation in flight — try again next tick
  }
}

/**
 * Before the window moves to a different origin on the same host (http →
 * https), carry the current origin's mirrored entries into the target origin's
 * slot: Chromium keys localStorage by origin, so the new address would
 * otherwise start empty.
 *
 * Best-effort: a page that is not ready or a failed script only means the new
 * origin starts empty, exactly as it did before.
 */
async function carryLocalStorageToOrigin(win: Electron.BrowserWindow | null, target: string): Promise<void> {
  try {
    const wc = win && !win.isDestroyed() ? win.webContents : null
    if (!wc || wc.isDestroyed()) return
    await snapshotLocalStorage(wc)
    const mirror = getStore().get('localStorageMirror')
    const next = carryAcrossOrigin(mirror, wc.getURL(), target)
    if (next !== mirror) getStore().set('localStorageMirror', next)
  } catch (err) {
    record('W', 'OriginState', `carry failed: ${(err as Error).message}`)
  }
}

export function registerBridge(): void {
  initStore()
  // Remote control IPC lives with the bridge because it is the same surface:
  // one `native:*` handler set registered once at startup.
  registerRemoteControlHandlers(ipcMain)
  // Annotation overlay: same surface as remote control — a desktop-only verb
  // set registered once at startup.
  registerAnnotateIpc()
  // Opens a share link in its own window so the viewer gets the desktop
  // capabilities (native capture, remote control) instead of the browser's.
  ipcMain.handle('native:open-share', (_e, url: string) => openShareWindow(url))
  // Absorb credentials written by older builds into the per-URL map before any
  // handler can read them. Idempotent.
  migratePasswords()
  // Hydrate the tunnel module from the persisted preference before any window
  // exists, so the first connect already uses the user's choice rather than the
  // SSH default.
  initTransportPreference()
  // Connection manager: open this desktop's automatic bridge channel (the
  // login session cookie registers it once the user is signed in).
  initDeviceChannel()

  // Keep the settings-file mirror of the page's localStorage current. The
  // preload's own hooks run in the isolated preload world and never see the
  // page's writes, so the main process polls the real thing.
  const mirrorTimer = setInterval(() => {
    void syncLocalStorageMirror(getMainWindow())
  }, 5000)
  mirrorTimer.unref?.()
  // Final push while the window is still alive: will-quit fires after the
  // windows are closed, but before-quit still has them.
  app.on('before-quit', () => {
    void syncLocalStorageMirror(getMainWindow())
  })

  ipcMain.on('native:get-language', (e) => {
    // Prefer the language the user picked in the web UI; fall back to the OS
    // locale on first run (before the web app has reported a preference).
    const stored = getStore().get('language')
    e.returnValue = stored || (app.getLocale().split(/[-_]/)[0] || 'en').toLowerCase()
  })
  // The machine's name (browser claim display name). `os.hostname()` is the
  // name the user already sees in their OS — no new concept for them to learn.
  ipcMain.on('native:get-device-name', (e) => {
    try { e.returnValue = os.hostname() || '' } catch { e.returnValue = '' }
  })
  ipcMain.on('native:set-language', (_e, lang: string) => {
    if (typeof lang === 'string' && lang) getStore().set('language', lang.toLowerCase())
  })
  ipcMain.handle('native:get-app-version', () => app.getVersion())
  // Passwords are resolved per server so the login page can prefill the right
  // one; the persisted entries keep only ciphertext (never sent to the renderer).
  ipcMain.handle('native:get-server-list', () => JSON.stringify(getServersForRenderer()))
  // The built-in server is NOT part of that list (see ServerListSchema), so the
  // login page and the in-app switcher ask for it separately. `"null"` in a
  // thin build, where there is no such server.
  ipcMain.handle('native:get-embedded-server', () => JSON.stringify(getEmbeddedServerInfo()))
  // Explicit stop for the background server (the login page's 本机服务 row).
  // Quitting the shell leaves it running on purpose, so the UI must be able to
  // end it without hunting for the process.
  ipcMain.handle('native:stop-embedded-server', async () => {
    await stopEmbeddedServer()
    return JSON.stringify({ ok: true })
  })
  // Start / restart for the in-app switcher's built-in server row. The login
  // page only needed stop; the switcher can bring a stopped server back and
  // restart a running one (e.g. after changing its config).
  ipcMain.handle('native:start-embedded-server', async () => {
    try {
      const url = await startEmbeddedServer()
      setEmbeddedServerActive(true)
      return JSON.stringify({ ok: true, url })
    } catch (err) {
      recordError('LocalServer', err)
      return JSON.stringify({ ok: false, error: embeddedServerLabels(resolveNativeLanguage()).startFailedMessage })
    }
  })
  ipcMain.handle('native:restart-embedded-server', async () => {
    try {
      const url = await restartEmbeddedServer()
      return JSON.stringify({ ok: true, url })
    } catch (err) {
      recordError('LocalServer', err)
      return JSON.stringify({ ok: false, error: embeddedServerLabels(resolveNativeLanguage()).startFailedMessage })
    }
  })
  // Online dot for the switcher: the renderer cannot probe other origins
  // itself (CORS + self-signed certificates), so the main process does it.
  ipcMain.handle('native:probe-server-online', (_e, url: string) => probeServerOnline(url))
  ipcMain.handle('native:get-saved-server-config', () => {
    const u = getStore().get('serverUrl')
    if (!u) return '{}'
    const url = new URL(u)
    return JSON.stringify({ protocol: url.protocol.replace(':', ''), host: url.hostname, port: url.port || '', password: getPasswordFor(u) })
  })
  ipcMain.handle('native:get-server-url', () => getStore().get('serverUrl'))
  ipcMain.handle('native:get-password', () => getPassword())

  ipcMain.handle('native:save-server', (_e, url: string, password: string) => {
    // Writes the credential onto this server's entry (creating it if absent).
    savePasswordFor(url, password)
  })
  // Save with the optional display name. A separate channel rather than an
  // optional third argument to native:save-server, so a newer renderer and an
  // older main process (or vice versa) fail loudly at the call site instead of
  // silently dropping the name.
  ipcMain.handle('native:save-server-named', (_e, url: string, password: string, name: string) => {
    savePasswordFor(url, password)
    // The built-in server has no user-editable row: a name would create one.
    if (!isEmbeddedServerUrl(url)) saveServerName(url, name)
  })
  ipcMain.handle('native:remove-server', (_e, url: string) => {
    // The built-in server is not the user's to remove: it is part of the
    // package, and dropping the row here would only make the app re-create it.
    if (isEmbeddedServerUrl(url)) return
    getStore().set('servers', getStore().get('servers').filter(s => s.url !== url))
    // Drop the credential with the entry, or re-adding the same URL would
    // silently inherit a password the user believed was deleted.
    removePasswordFor(url)
    // Removing the active server must also retire the pointer: otherwise the
    // next launch reconnects to a server the user just deleted.
    if (getStore().get('serverUrl') === url) {
      getStore().set('serverUrl', '')
      // …and the device channel must stop too: with an empty server URL the
      // "is this still the paired server?" check fails and the socket to the
      // deleted server is closed instead of lingering.
      onDeviceServerChanged('')
    }
  })
  ipcMain.handle('native:set-ssh-password', (_e, p: string) => savePassword(p))

  // The preload restores missing localStorage keys from the mirror at document
  // start. The mirror is keyed by origin (the page passes the address being
  // loaded; at document start the main process may not see it yet). See
  // localStorageMirror.ts.
  ipcMain.on('native:take-local-storage-mirror', (e, originArg: unknown) => {
    try {
      const origin = typeof originArg === 'string' && originArg ? originArg : originOf(e.sender.getURL())
      e.returnValue = JSON.stringify(mirrorFor(getStore().get('localStorageMirror'), origin))
    } catch {
      e.returnValue = '{}'
    }
  })
  // A page that goes away pushes its final keys so the mirror is current even
  // if the process dies before the periodic snapshot.
  ipcMain.on('native:local-storage-mirror', (_e, originArg: unknown, dataArg: unknown) => {
    try {
      const origin = typeof originArg === 'string' && originArg ? originArg : ''
      if (!origin) return
      const data = stringEntries(dataArg)
      getStore().set('localStorageMirror', withMirrorEntry(getStore().get('localStorageMirror'), origin, data))
    } catch {
      // best-effort mirror
    }
  })

  ipcMain.handle('native:connect-to-server', async (_e, url: string, password: string) => {
    // Coming back to the built-in server after it stopped: start it here rather
    // than answering with a dead row. The port may have moved since the row was
    // rendered, so the URL IT reports is the one to open.
    let target = url
    if (isEmbeddedServerUrl(url) && !getEmbeddedServerInfo()?.running) {
      try {
        target = await startEmbeddedServer()
        setEmbeddedServerActive(true)
      } catch (err) {
        recordError('LocalServer', err)
        throw new Error(embeddedServerLabels(resolveNativeLanguage()).startFailedMessage)
      }
    }
    getStore().set('serverUrl', target)
    // The device channel belongs to the server it was paired with: drop the
    // old server's socket and reconnect only when the new one matches.
    onDeviceServerChanged(target)
    // NOTE: the accepted certificate is deliberately NOT cleared here. It is
    // remembered per origin and bound to its fingerprint (see certificate.ts),
    // so reconnecting to the same server does not re-ask; a changed certificate
    // still does. Settings → Security has the explicit "forget" action.
    //
    // An empty value must CLEAR the slot for a user server: the login page calls
    // this when switching to a cookie-only server, and keeping the previous
    // server's password would let the tunnel and startup auto-login
    // authenticate with the wrong credential. The built-in server is the
    // exception — the login page may hand it an empty password precisely
    // because the app just started it and planted the real one.
    if (password || !isEmbeddedServerUrl(target)) savePasswordFor(target, password)
    // Ensure the connected server is in the saved list so the login page shows
    // it — the built-in server excluded: it has its own row and its own store
    // slot.
    if (!isEmbeddedServerUrl(target)) {
      const servers = getStore().get('servers')
      if (!servers.some(s => sameServerUrl(s.url, target))) {
        getStore().set('servers', [{ url: target }, ...servers])
      }
    }
    // Chromium reads the secure-context switch once, at startup, so a server
    // this process did not start with is still an insecure origin: capture
    // (screen, camera, microphone) would stay unavailable until a new process,
    // which surfaces as "meetings cannot start" with no way to fix it from the
    // UI. The URL is persisted above, so restarting now lands on this server
    // and the next process promotes it — at most once per server.
    if (needsSecureContextRelaunch(target)) {
      // Carry the old origin's mirrored entries to the new origin before the
      // relaunch: the page that is about to be replaced is the only place the
      // old origin's localStorage can still be read from.
      await carryLocalStorageToOrigin(getMainWindow(), target)
      record('I', 'SecureContext', `relaunching for ${target}`)
      app.relaunch()
      app.exit(0)
      return
    }
    const w = getMainWindow()
    if (w) {
      await carryLocalStorageToOrigin(w, target)
      // Raise the native loading overlay BEFORE navigating: the login page is
      // torn down by loadURL, and the server page renders nothing until its own
      // initialization resolves, so without this the window is blank for the
      // whole connect + boot period. Mirrors Android's connectToServer().
      showSplashFor(target)
      w.loadURL(target)
      // Check the desktop/server version consistency for this connection. On a
      // mismatch the gate replaces the loading overlay; every connect is checked
      // (the skip is not remembered), matching Android.
      checkVersionGateFor(target)
    } else { createMainWindow() }
  })

  // Same server, different address — used after a self-signed certificate turns
  // the listener into HTTPS. From that moment the old http URL is dead, so the
  // saved entry is REWRITTEN rather than duplicated (a second entry would show
  // an unreachable copy of the same machine forever). Rewriting in place also
  // carries the display name and the stored credential along, since those are
  // keyed by URL.
  ipcMain.handle('native:switch-server-url', async (_e, url: string) => {
    if (typeof url !== 'string' || !url) return
    const previous = getStore().get('serverUrl')
    if (previous === url) return
    // Carry the outgoing page's mirrored entries to the new origin BEFORE the
    // navigation: the old origin's localStorage is only readable until then.
    await carryLocalStorageToOrigin(getMainWindow(), url)
    getStore().set('serverUrl', url)
    onDeviceServerChanged(url)

    // The built-in server has no row to rewrite; only its recorded address
    // moves (a self-signed certificate turning the listener into HTTPS).
    if (isEmbeddedServerUrl(previous)) {
      if (sameServerUrl(getStore().get('embeddedServerUrl'), previous)) {
        getStore().set('embeddedServerUrl', url)
      }
    } else {
      const servers = getStore().get('servers')
      const idx = servers.findIndex(s => s.url === previous)
      if (idx >= 0) {
        const next = servers.slice()
        next[idx] = { ...next[idx], url }
        getStore().set('servers', next)
      } else if (!isEmbeddedServerUrl(url) && !servers.some(s => sameServerUrl(s.url, url))) {
        getStore().set('servers', [{ url }, ...servers])
      }
    }

    const w = getMainWindow()
    if (w) {
      showSplashFor(url)
      void w.loadURL(url)
      checkVersionGateFor(url)
    } else {
      createMainWindow()
    }
  })

  // The app calls this on every initialization exit path (see App.vue's
  // guardStartupWithSplash), so it is the single signal that the overlay is no
  // longer needed.
  ipcMain.on('native:dismiss-splash', () => dismissSplash())
  // The overlay page's cancel button. Navigates back to the login page.
  ipcMain.on('native:splash-cancel', () => cancelSplash())
  // Version-gate actions. "continue" proceeds on the current version;
  // "download" installs the server's version (the gate stays up on failure).
  ipcMain.on('native:version-continue', () => continueVersionGate())
  ipcMain.on('native:version-download', () => { void downloadVersionFromGate() })
  // Upgrading an integrated ("all-in-one") install: the server reports the
  // release's package URLs (they are built server-side, next to the release-asset
  // names), and this side downloads and installs the whole package. Invoke rather
  // than send so the caller can keep a spinner up for the whole download.
  //
  // The channel name matches the preload member, which is a cross-version bridge
  // contract and therefore keeps its original spelling (see clawbenchNative.ts).
  ipcMain.handle(
    'native:install-fused-update',
    (_e, version: string, downloads: Record<string, string[]>, checksums: Record<string, string>) =>
      installIntegratedUpdate(version, downloads, checksums, getMainWindow()),
  )

  ipcMain.handle('native:get-forwarded-ports', () => JSON.stringify(getForwardedPorts()))
  ipcMain.handle('native:test-port-reachable', (_e, p: number) => testPortReachable(p))
  ipcMain.handle('native:is-tunnel-connected', () => isTunnelConnected())
  ipcMain.handle('native:get-tunnel-error', () => getTunnelError())
  ipcMain.handle('native:get-tunnel-error-type', () => getTunnelErrorType())
  ipcMain.handle('native:get-tunnel-transport', () => getTransportPreference())
  // Which transport actually carried the last successful connect — distinct
  // from the configured preference, and what the panel shows to the user.
  ipcMain.handle('native:get-active-tunnel-transport', () => getActiveTransport())
  // The settings row's write path. The value is validated in the tunnel module
  // (not here) so the accepted set lives next to the transport dispatch it
  // feeds; an unrecognized value is rejected rather than stored.
  ipcMain.handle('native:set-tunnel-transport', (_e, pref: unknown) => persistTransportPreference(pref))
  ipcMain.handle('native:add-forwarded-port', (_e, l: number, t: number, h: string) => addForwardedPort(l, t, h))
  ipcMain.handle('native:remove-forwarded-port', (_e, l: number) => rmFwd(l))
  ipcMain.handle('native:add-reverse-forwarded-port', (_e, s: number, t: number, h: string) => addReverseForwardedPort(s, t, h))
  ipcMain.handle('native:remove-reverse-forwarded-port', (_e, s: number) => rmReverseFwd(s))
  ipcMain.handle('native:reconnect-tunnel', () => reconnectTunnel())
  // 局域网扫描（端口映射面板）：列网卡与探测都在主进程——渲染进程发不出裸 TCP。
  ipcMain.handle('native:list-lan-interfaces', () => listLanInterfaces())
  ipcMain.handle('native:scan-lan', (_e, cidr: unknown) => scanLan(typeof cidr === 'string' ? cidr : ''))
  // Connection manager device identity: the desktop is a bridge automatically
  // (login session + stable local_id). These IPC channels stay for the web
  // wrapper's shape: pair is a no-op returning the local id, status reports it.
  ipcMain.handle('native:device-pair', (_e, code: unknown, name: unknown) =>
    pairDevice(typeof code === 'string' ? code : '', typeof name === 'string' ? name : ''))
  ipcMain.handle('native:device-status', () => deviceStatus())
  ipcMain.handle('native:device-unpair', () => { unpairDevice() })
  ipcMain.handle('native:device-reconnect', () => { restartDeviceChannel() })
  ipcMain.handle('native:get-pending-navigation', () => getPendingNavigationJson())
  // Settings → Security: drop every remembered self-signed certificate, so the
  // next connection asks again. Resolves with how many entries were removed.
  ipcMain.handle('native:forget-trusted-certs', () => forgetTrustedCertificates())

  // Legacy: plain download, no progress events.
  ipcMain.handle('native:download-file', (_e, filePath: string) => downloadFileByPath(filePath))
  ipcMain.handle('native:download-file-with-progress', (_e, filePath: string, fileName: string, downloadId: number) =>
    downloadFileByPath(filePath, fileName, downloadId))
  ipcMain.handle('native:cancel-download', (_e, downloadId: number) => { cancelDownload(downloadId) })
  ipcMain.handle('native:download-url', (_e, url: string, fileName: string) => downloadByUrl(url, fileName))
  ipcMain.handle('native:download-blob', (_e, b64: string, fileName: string) => downloadBlob(b64, fileName))
  ipcMain.handle('native:open-in-browser', (_e, port: number, protocol: string, _host: string, p: string) => {
    shell.openExternal(`${protocol}://localhost:${port}${p || '/'}`)
  })
  // Open an http(s) URL in the default browser. The renderer routes the
  // settings "About" links (project homepage / issue tracker) through here.
  // The scheme is re-checked in the main process: `shell.openExternal` hands
  // the URL to the OS, so a renderer-side check alone would make any future
  // injection an arbitrary protocol-handler launcher. Only 'block' is refused
  // — an allow-list of origins here would silently swallow the link.
  ipcMain.handle('native:open-external-url', (_e, url: string) => {
    if (classifyUrl(url, getStore().get('serverUrl')) !== 'block') {
      void shell.openExternal(url)
    }
  })
  // A forwarded port used to open a bare BrowserWindow of its own. It now opens
  // in the left dock's 「浏览器」 tab: the user sees the same page, and the AI
  // can drive it (browser_* MCP tools) because that tab is the browser.
  ipcMain.handle('native:open-in-sandbox', (_e, port: number, protocol: string, _host: string, p: string) => {
    const url = `${protocol}://localhost:${port}${p || '/'}`
    const win = getMainWindow()
    if (win && !win.isDestroyed()) {
      win.webContents.send('clawbench-open-browser-tab', { url })
    }
  })

  // Read side of the clipboard, which the renderer cannot do on its own here:
  // the window's permission handler allows only media/display-capture, so
  // `navigator.clipboard.readText()` always rejects, and the execCommand('paste')
  // fallback is disabled outright in Electron. Before this channel existed the
  // web app's readClipboardText() therefore always failed on desktop — Shift+
  // Insert in the terminal did nothing (or reported a clipboard read failure).
  //
  // Resolved on the main process, which has no permission gate: the user already
  // granted this by pressing a paste chord in our own window, and the value never
  // leaves this app. Still sender-checked, because an IPC handle is reachable
  // from ANY webContents in the app (sandbox/share windows included) and raw
  // clipboard text is exactly what a hostile frame would want.
  ipcMain.handle('native:read-clipboard-text', (e) => {
    if (!isTrustedClipboardSender(e.senderFrame)) {
      throw new Error('clipboard read denied')
    }
    return clipboard.readText()
  })
  ipcMain.handle('native:share-text', (_e, text: string) => { clipboard.writeText(text); return Promise.resolve() })
  // Write side for images (「复制为截图」): the renderer hands over a base64 PNG
  // and the main process puts it on the clipboard. Electron 44 replaced
  // `clipboard.writeImage` with the W3C-style `write([ClipboardItem])`, the
  // same call the screenshot tool uses (main/screenshot.ts).
  ipcMain.handle('native:write-clipboard-image', async (e, base64Png: unknown) => {
    if (!isTrustedClipboardSender(e.senderFrame)) {
      throw new Error('clipboard write denied')
    }
    if (typeof base64Png !== 'string' || !base64Png) throw new Error('invalid image data')
    const bytes = new Uint8Array(Buffer.from(base64Png, 'base64'))
    const blob = new Blob([bytes], { type: 'image/png' })
    await clipboard.write([new ClipboardItem({ 'image/png': blob })])
  })
  ipcMain.handle('native:share-file', async (_e, filePath: string, _mime: string) => {
    const name = path.basename(filePath)
    const tmp = path.join(os.tmpdir(), `clawbench-share-${Date.now()}-${name}`)
    await downloadFileByPathTo(filePath, tmp)
    shell.openPath(tmp)
  })
  ipcMain.handle('native:share-files', async (_e, pathsJson: string) => {
    const paths: string[] = JSON.parse(pathsJson || '[]')
    if (paths.length === 0) return
    const tmpDir = fs.mkdtempSync(path.join(os.tmpdir(), 'clawbench-share-'))
    for (const p of paths) {
      try {
        await downloadFileByPathTo(p, path.join(tmpDir, path.basename(p)))
      } catch { /* skip unshareable */ }
    }
    shell.openPath(tmpDir)
  })
  // Drag files out to the OS desktop (Alt+drag in the file manager). The files
  // are streamed to a temp dir first, then handed to Chromium's native drag.
  ipcMain.handle('native:drag-files-out', async (e, pathsJson: string) => {
    const paths: string[] = JSON.parse(pathsJson || '[]')
    const wc = e.sender
    if (!wc || typeof wc.startDrag !== 'function') return
    await startFileDragOut(wc, paths)
  })
  ipcMain.handle('native:start-log-capture', () => {
    const w = getMainWindow()
    // Opens the local desktop.log, mirrors the renderer console into it, and
    // arms the HTTP relay to /api/client-log (source="electron").
    startClientLog(w ? w.webContents : null)
    return Promise.resolve()
  })
  ipcMain.handle('native:stop-log-capture', () => {
    const w = getMainWindow()
    stopClientLog(w ? w.webContents : null)
    return Promise.resolve()
  })
  // Post-upgrade reload: caches only. This used to wipe local storage too,
  // which reset every per-device preference (theme, wallpaper, fonts, panel
  // layout) on each server upgrade — see reloadPolicy.ts / issue #559.
  ipcMain.handle('native:reload-app', () => clearCacheAndReload('cache'))
  ipcMain.handle('native:notify', (_e, title: string, body: string, nav?: unknown) => {
    showTerminalNotification(title, body, nav as NotificationNav | undefined)
    return Promise.resolve()
  })
  // Dismiss a notification still in the OS tray once its subject is read.
  // Symmetric with Android's dismissEventNotification bridge method.
  ipcMain.handle('native:dismiss-notification', (_e, taskId?: string, sessionId?: string) => {
    dismissTerminalNotification(taskId, sessionId)
    return Promise.resolve()
  })

  // Native page zoom for the appearance "auto scale" feature. The renderer
  // computes the factor (it knows the preference and the screen height) and
  // asks the shell to apply it natively, so the desktop does not fall back to
  // CSS zoom. Sent, not invoked: the renderer has nothing to wait for.
  ipcMain.on('native:set-zoom-factor', (_e, factor: number) => {
    applyZoomFactor(getMainWindow(), Number(factor))
  })
  ipcMain.on('native:show-server-dialog', () => showLoginPage())
  // Whether the header should draw the window controls. Answered from the main
  // process so `windowChrome.ts` stays the single source of truth — the
  // renderer must not re-derive the platform table, and the preload (sandboxed,
  // so it cannot import our modules) must not either. Synchronous because the
  // cluster's presence is decided during render; an async answer would flash a
  // header that is missing its controls.
  ipcMain.on('native:window-has-custom-controls', (e) => {
    e.returnValue = shouldUseFramelessWindow(process.platform)
  })
  // Window controls for the frameless Windows/Linux header cluster. The window
  // is the authority on its own state, so maximize is a toggle and the resulting
  // state is pushed back over WINDOW_STATE_CHANNEL rather than assumed here.
  ipcMain.on('native:window-minimize', () => minimizeMainWindow())
  ipcMain.on('native:window-toggle-maximize', () => toggleMaximizeMainWindow())
  ipcMain.on('native:window-close', () => closeMainWindow())
  ipcMain.handle('native:window-is-maximized', () => isMainWindowMaximized())
  // What the close button does. Answered synchronously because the settings row
  // renders its current option during mount; the write is fire-and-forget and
  // the main process echoes the normalized value back over
  // `clawbench-close-action-changed` when it actually changed.
  ipcMain.on('native:get-close-action', (e) => { e.returnValue = getCloseAction() })
  ipcMain.on('native:set-close-action', (_e, action: unknown) => { setCloseAction(action) })
  ipcMain.on('native:open-session', (_e, id: string) => dispatchOpenSession(id))
  // The renderer signals that its notification-click listeners are registered.
  // Until then a clicked notification is stashed rather than sent into a page
  // that would drop it.
  ipcMain.on('native:renderer-ready', () => markRendererReady())
  ipcMain.on('native:set-push-enabled', (_e, enabled: boolean) => getStore().set('nativePushEnabled', enabled))
  ipcMain.on('native:update-last-seen', (_e, _id: string) => { /* desktop has no SharedPreferences */ })
  ipcMain.on('native:keep-screen-on', (_e, on: boolean) => setKeepScreenOnImpl(on))
  // Normalise on read: an older build may have persisted a collapsed
  // 'dark'/'light', which matches no [data-theme] rule and would leave the
  // login page with every colour variable undefined.
  ipcMain.on('native:get-theme', (e) => { e.returnValue = normalizeThemeId(getStore().get('theme')) })
  ipcMain.on('native:set-theme', (_e, theme: string, bg?: string | null, text?: string | null,
    textSecondary?: string | null, accent?: string | null) => {
    // Persist the full theme ID (e.g. 'github-dark', 'nord'), NOT a collapsed
    // 'dark'/'light'. The login page resolves colours from
    // [data-theme="<id>"] and has no rule for a bare 'dark', so collapsing here
    // made the login page fall back to its defaults and never match the main
    // UI. Android stores the raw ID for the same reason (ThemePalette).
    const id = theme || DEFAULT_THEME_ID
    getStore().set('theme', id)
    // nativeTheme only understands light/dark, so derive that from the ID while
    // keeping the full ID in the store.
    nativeTheme.themeSource = isDarkThemeId(id) ? 'dark' : 'light'
    // The four colour arguments exist because the Android floating capsule is
    // painted from the live theme. The desktop capsule consumes the same values,
    // so theming needs no new web-side call; each value is validated in
    // floatingPolicy before it can reach the capsule's stylesheet.
    updateFloatingColors({ bg, text, textSecondary, accent })
  })
  // Renderer-side appLog relayed through the native bridge. Android sends these
  // to logcat; the desktop shell has no such sink, so they go to desktop.log
  // (and the server relay while capture is on) instead of being dropped.
  ipcMain.on('native:log', (_e, level: string, tag: string, msg: string) => {
    const letter = (['D', 'I', 'W', 'E'].includes(level) ? level : 'I') as 'D' | 'I' | 'W' | 'E'
    record(letter, tag || 'Renderer', msg)
  })
  // The floating status capsule's own channels. Registered here so every native
  // IPC surface is installed from one place, in one order (see floating.ts).
  registerFloatingIpc()
}
