import { app, Menu, session, ipcMain } from 'electron'
import { getStore, initStore } from './store'
import { applySecureContextSwitch } from './secureContext'
import { installDisplayMediaHandler, registerCaptureHandlers } from './capture'
import { registerScreenshot, unregisterScreenshot } from './screenshot'
import { registerCrossAppVoice, unregisterCrossAppVoice } from './crossAppVoice'
import { stopRemoteControlHelper } from './remoteControl'
import { createMainWindow, getMainWindow } from './window'
import { registerBridge } from './bridge'
import { registerCertificateHandler } from './certificate'
import { installBrowserPartitionRules } from './browser'
import { registerBrowserDriverIpc } from './browserDriver'
import { handOffToPointedVersion } from './install'
import { applyInstanceProfile } from './instance'
import { flushFloatingBounds, hasAppTray, initFloating, openMainWindow } from './floating'
import { record, recordError, flushOnShutdown } from './clientLog'
import { APP_USER_MODEL_ID } from './identity'
import { embeddedServerLabels, resolveNativeLanguage } from './labels'
import { settleStartupGate } from './startupGate'
import {
  hasEmbeddedServerBinary,
  isEmbeddedServerUrl,
  setEmbeddedServerActive,
  startEmbeddedServer,
} from './localServer'

/**
 * One process per PROFILE, before anything else runs.
 *
 * The lock is keyed by the userData directory, so a copied installation gets
 * its own lock (and its own settings, cookies and client id) and runs beside
 * the original — see `instance.ts`. Launches of the SAME installation still
 * collapse into one process, which is what everything below assumes:
 *
 * - a second tray icon and a second floating capsule, both drawn from the same
 *   `floatingBounds` — drag one and the other stays behind, which is exactly how
 *   "two capsules out of nowhere" looks;
 * - two renderers holding the same `client_id`, so the server's subscription
 *   replacement keeps kicking one of them and chat streams break at random;
 * - two writers to the same `electron-store` file.
 *
 * It is easy to hit by accident: with the capsule feature on, closing the main
 * window leaves only a tray icon, so the app looks closed and the shortcut gets
 * clicked again.
 *
 * A second launch of the same installation quits instead, and the copy that
 * owns the lock brings its window forward — the same gesture the tray and the
 * capsule use.
 *
 * The profile must be resolved BEFORE the lock: the lock is keyed by userData,
 * so a copy that took the default path would collide with the original.
 */
applyInstanceProfile()
if (!app.requestSingleInstanceLock()) {
  // `quit()` before `ready` ends the process; the startup below never gets to
  // observe a ready app. The `before-quit` flush is a no-op with nothing open.
  app.quit()
} else {
  app.on('second-instance', () => openMainWindow())
}

/**
 * Last-resort safety net for the main process.
 *
 * Electron's default behaviour for an uncaught exception here is to show a
 * modal "A JavaScript error occurred in the main process" dialog. That blocks
 * the app on an error the user can do nothing about, and hides the real one.
 * The shell is long-lived and its network/SSH plumbing can fail at any time
 * (an ECONNRESET from a forwarded socket reaching a bare `pipe()` chain is the
 * case that prompted this), so a stray error must degrade rather than take the
 * app down.
 *
 * Per-operation handlers are still required — this only catches what they miss,
 * and must not be used to swallow errors deliberately. Registered at module
 * scope so a failure during startup is covered too.
 */
process.on('uncaughtException', (err) => {
  console.error('[main] uncaught exception:', err)
  recordError('Main', err)
})
process.on('unhandledRejection', (reason) => {
  console.error('[main] unhandled rejection:', reason)
  recordError('Main', reason)
})

// Secure-context promotion lives in secureContext.ts: the switch has to cover
// every saved server (a runtime switch cannot add to it) and a server that is
// not covered yet forces a relaunch on connect.
//
// The store must exist before the switch can read the server list, and the
// switch must run before `whenReady` — hence the early init.
initStore()
applySecureContextSwitch()

/**
 * Bring up the server this build ships with. A no-op in the normal build, where
 * the server lives on another machine and the login page asks for its address.
 *
 * `setEmbeddedServerActive` runs only after the server answered: everything
 * that consults it (the skipped login page, the skipped version gate) must not
 * assume success while startup can still fail and fall back to the login page.
 */
async function startEmbeddedServerIfPresent(): Promise<void> {
  // A thin client ships no `server/clawbench.exe`. Without this check the start
  // attempt below throws "the server binary is missing from this build" and the
  // catch shows the "built-in server failed to start" dialog — on EVERY launch,
  // even though a thin client never had a server to start.
  if (!hasEmbeddedServerBinary()) return
  try {
    const url = await startEmbeddedServer()
    setEmbeddedServerActive(true)
    record('I', 'LocalServer', `ready at ${url}`)
  } catch (err) {
    recordError('LocalServer', err)
    // The app was pointed at that server: stop pointing at it, or the window
    // would navigate to a dead address and raise a SECOND error dialog on top of
    // the one below. The login page still lists it as "not running" and a click
    // retries the start.
    if (isEmbeddedServerUrl(getStore().get('serverUrl'))) {
      getStore().set('serverUrl', '')
    }
    // First run of an embedded build with a broken payload: show the normal
    // login page so the app is still usable against another machine's server,
    // rather than dying on a splash that never lifts.
    const { dialog } = await import('electron')
    const labels = embeddedServerLabels(resolveNativeLanguage())
    await dialog.showMessageBox({
      type: 'error',
      title: labels.startFailedTitle,
      message: labels.startFailedMessage,
      detail: err instanceof Error ? err.message : String(err),
    })
  }
}

app.whenReady().then(async () => {
  // Self-upgrade handoff. `downloadAndInstall` unpacks the new version and
  // writes the `current` pointer, but a running process cannot replace its own
  // executable — so the switch happens HERE, on the next start: if the pointer
  // names a different installed version, start that one and quit this process.
  //
  // This used to be an npm launcher's job, but desktop distribution moved to
  // GitHub Releases (and npm publishing was removed), so users run the unpacked
  // binary directly. Without resolving the pointer here it would be written but
  // never read, and an upgrade would silently revert on the next cold start.
  //
  // Runs before any window exists: showing a window and then quitting would
  // flash a window on every upgrade launch.
  if (await handOffToPointedVersion(app.getVersion())) {
    app.exit(0)
    return
  }

  // Windows toast notifications are addressed by Application User Model ID, and
  // without an explicit one Electron falls back to the generic
  // `electron.app.Electron`. The consequences on Windows are that the
  // notification is attributed to "Electron" rather than ClawBench (or does not
  // appear at all, because Windows only shows toasts for an AUMID it can
  // resolve to an installed shortcut).
  //
  // Must be set before any Notification is constructed, hence at the top of the
  // ready handler rather than lazily. The value matches electron-builder's
  // `appId` (desktop/electron-builder.yml) so the toast, the Start Menu
  // shortcut and the version resource all agree on one identity. It is
  // duplicated here because electron-builder.yml is a build-time file that is
  // NOT shipped inside app.asar, so the runtime has no way to read it.
  //
  // Documented as win32-only, but verified safe to call on Linux/macOS (no-op,
  // does not throw) — so this needs no platform guard.
  app.setAppUserModelId(APP_USER_MODEL_ID)

  // No OS menu bar — the app is fully UI-driven.
  Menu.setApplicationMenu(null)
  registerBridge()
  // 内嵌浏览器的动作执行（CDP）：渲染层把动作交进来，主进程对那个 webview 的页面执行。
  registerBrowserDriverIpc()
  // Prompt (once per connection) when a server's TLS certificate cannot be
  // verified, instead of failing the navigation outright. Mirrors Android's
  // "Trust and continue" dialog; without this a self-hosted server with a
  // self-signed certificate was unreachable from the desktop shell.
  registerCertificateHandler()
  // The version-consistency gate runs as part of connecting (see window.ts and
  // bridge.ts), where the server URL is known. It used to run here on a 3s timer
  // as an OS dialog; that path is gone so the blocking overlay is the only
  // prompt.
  // Only the built-in server needs waiting for. A thin client has none, and a
  // integrated build whose saved target is another machine will open that machine
  // anyway — holding the window on the ring for a local server it is not going
  // to open would just delay a user who deliberately chose a remote one.
  const savedTarget = getStore().get('serverUrl')
  if (!hasEmbeddedServerBinary() || (savedTarget && !isEmbeddedServerUrl(savedTarget))) {
    settleStartupGate()
  }

  // Start the embedded server and raise the window together. The window shows
  // the loading ring immediately (see the startup gate in window.ts) and
  // navigates only after the server is ready and its cookie is planted —
  // awaiting the start first left the user with no window at all on a slow
  // first launch, which is what made a second click create one early.
  const serverStart = startEmbeddedServerIfPresent()
  createMainWindow()

  // Grant microphone/camera ('media') and screen capture ('display-capture') so
  // voice input and live screen sharing work in the desktop shell. These are two
  // distinct permission values: allowing only 'media' makes getDisplayMedia fail
  // with NotAllowedError even though getUserMedia succeeds. Everything else is
  // denied by default.
  const allowedPermissions = new Set(['media', 'display-capture'])
  session.defaultSession.setPermissionRequestHandler((_wc, permission, callback) => {
    callback(allowedPermissions.has(permission))
  })
  // Electron asks for BOTH handlers to be implemented: most web APIs run a
  // permission CHECK before making a request, and a missing check handler makes
  // that check fail — which shows up as `enumerateDevices()` returning devices
  // with empty labels, and as some capture paths never reaching the request.
  session.defaultSession.setPermissionCheckHandler((_wc, permission) => {
    return allowedPermissions.has(permission)
  })
  // The in-app browser tab (left dock's 「浏览器」) runs in its own storage
  // partition. Its rules are installed on that partition, not on one <webview>
  // tag: a webview a user-written app created with a different `partition`
  // attribute would otherwise bypass them. Everything is denied there — the
  // whitelist above belongs to the app, not to a web page.
  installBrowserPartitionRules()
  // Answer getDisplayMedia from the source the renderer declared. Installed
  // here (after ready) because the default session does not exist earlier.
  installDisplayMediaHandler()
  // Source listing / declaration / throttling IPC.
  registerCaptureHandlers(() => getMainWindow()?.webContents ?? null)
  // The Snipaste-style screenshot tool: global hotkey, picker overlay and
  // pinned pictures. Registered after the main window exists so the settings
  // row's IPC sender can be identified.
  registerScreenshot()
  // Dictating into ANY application (Windows): the OS-level voice hotkey plus
  // typing the transcript into the focused window. Registered next to the
  // screenshot hotkey because both are global keys owned by the main process.
  registerCrossAppVoice(ipcMain)

  // Permissions are in place, so the page can safely open the server the shell
  // actually started (and not the address a previous run left behind).
  await serverStart
  settleStartupGate()

  // The floating status capsule and its tray icon, when the user left the
  // feature switched on. After the main window so a capsule click during
  // startup already has something to reveal.
  initFloating()

  // Asked for the MAIN window, not for a window count: the floating capsule and
  // its tray are windows too, so "no windows" would never be true while they are
  // up and the dock click would do nothing.
  app.on('activate', () => { if (!getMainWindow()) createMainWindow() })
})

// A tray icon means the app is still reachable with no window on screen, so it
// keeps running until Quit is chosen from the tray — the usual Windows pattern
// for a background app. The icon comes either from the floating capsule or from
// "minimize to tray", so both cases are covered by the same question. Without a
// tray there is nothing to click, so closing every window still quits.
app.on('window-all-closed', () => {
  if (process.platform === 'darwin') return
  if (hasAppTray()) return
  app.quit()
})

// Last chance to ship buffered shell logs before the process goes away.
// `will-quit` is async-unfriendly (Electron does not await handlers), so the
// flush races the exit; the renderer relay has the same property. Worth doing
// because the entries most likely still buffered are the ones around whatever
// caused the quit.
//
// The built-in server is deliberately NOT stopped here: an integrated install
// keeps serving phones and browsers after the desktop closes, and the next
// launch adopts the same process (see localServer.ts). Stopping it is an
// explicit action — close dialog, tray menu, or the login page's server row.
app.on('will-quit', () => {
  flushFloatingBounds()
  // Release the global screenshot hotkey and any picker/pin windows.
  unregisterScreenshot()
  // Release the OS-level voice hotkey and the dictation pill.
  unregisterCrossAppVoice()
  // The input helper is a child process; leaving it behind would keep a process
  // that can drive the desktop alive after the app is gone.
  stopRemoteControlHelper()
  void flushOnShutdown()
})
