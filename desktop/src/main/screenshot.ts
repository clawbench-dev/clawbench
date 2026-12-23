/**
 * Desktop screenshot tool (Snipaste-style).
 *
 * Flow:
 *
 *   1. The global hotkey calls `takeScreenshot()`.
 *   2. The display under the cursor is captured through `desktopCapturer`.
 *   3. A borderless window covering that display shows the frozen picture and
 *      the standalone overlay document (`assets/screenshot.html`) lets the user
 *      select a region and annotate it.
 *   4. The overlay exports a PNG and asks this module to copy it, save it, or
 *      pin it on screen.
 *
 * The overlay and the pins are separate documents with their own minimal
 * preloads, so neither can reach the server credentials exposed to the main
 * window's bridge. Every IPC channel below therefore validates the sender: the
 * global hotkey may take a screenshot, but the overlay cannot, and the overlay's
 * copy/save/pin channels are closed to every other page.
 */
import {
  BrowserWindow,
  ClipboardItem,
  app,
  clipboard,
  desktopCapturer,
  dialog,
  globalShortcut,
  ipcMain,
  Menu,
  screen,
  shell,
  systemPreferences,
  type Display,
  type WebContents,
} from 'electron'
import fs from 'node:fs'
import path from 'node:path'
import { getStore } from './store'
import { record, recordError } from './clientLog'
import { resolveNativeLanguage, screenshotLabels, type ScreenshotLabels } from './labels'
import { getMainWindow, onMainWindowCreated } from './window'
import {
  DEFAULT_SCREENSHOT_HOTKEY,
  capturedDisplayPhysicalRect,
  decodePngDataUrl,
  parseProbedElements,
  parseProbedWindow,
  pickScreenSource,
  pinBoundsForSelection,
  screenshotFileName,
  toAccelerator,
  zoomedPinSize,
  type ScreenRect,
} from './screenshotPolicy'
import { probeWindowAt, probeWindowElements, remoteControlSupported } from './remoteControl'

const TAG = 'Screenshot'

interface OverlayState {
  win: BrowserWindow
  dataUrl: string
  display: Display
  /** The captured display in physical pixels — the space the probes speak. */
  displayRect: ScreenRect
  labels: ScreenshotLabels
  /** Cleared once the page reports `shown`, or when the window goes away. */
  showFallback?: NodeJS.Timeout
}

interface PinEntry {
  win: BrowserWindow
  dataUrl: string
  /** PNG bytes kept for the context menu's copy/save after pin:init drops dataUrl. */
  pngBytes?: Buffer
  /** Width / height, so a wheel zoom keeps the picture's proportions. */
  aspect: number
  opacity: number
}

let overlay: OverlayState | null = null
/** A capture is in flight (before the overlay exists); a second trigger waits. */
let capturing = false
/** Whether the global hotkey is armed (the switch on the client page). */
let screenshotEnabled = true
/** Hotkey as the user wrote it (`F1`), i.e. what the settings row shows. */
let activeHotkey = ''
/** What was actually registered, or '' when nothing is bound. */
let activeAccelerator = ''
/**
 * Set when the saved binding was taken and the default key was armed in its
 * place. The saved binding stays in the store and `activeHotkey` reports the
 * stand-in; this records that the two differ.
 */
let fallbackHotkey = ''
const pins = new Map<number, PinEntry>()
let pinDrag: { win: BrowserWindow; ox: number; oy: number; timer: NodeJS.Timeout } | null = null

/** The overlay / pin documents ship as resources (see electron-builder.yml). */
function assetPath(name: string): string {
  const packaged = process.resourcesPath ? path.join(process.resourcesPath, name) : ''
  if (packaged && fs.existsSync(packaged)) return packaged
  // Dev tree: `dist/main` → `desktop/assets`.
  return path.join(__dirname, '../../assets', name)
}

function preloadPath(name: 'screenshot' | 'pin'): string {
  return path.join(__dirname, `../preload/${name}.js`)
}

function isMainSender(sender: WebContents): boolean {
  const main = getMainWindow()
  return !!main && !main.isDestroyed() && sender === main.webContents
}

/**
 * The overlay's native window handle (an HWND on Windows), which the OS probe
 * takes back to skip the picker itself.
 *
 * `getNativeWindowHandle` returns a platform-sized integer buffer (4 or 8
 * bytes); reading it as a big-endian-over-zero value keeps both widths right.
 */
function overlayWindowHandle(win: BrowserWindow): number {
  try {
    const buf = win.getNativeWindowHandle()
    if (!buf || buf.length === 0) return 0
    if (buf.length >= 8) return Number(buf.readBigUInt64LE(0))
    return buf.readUInt32LE(0)
  } catch {
    return 0
  }
}

function isOverlaySender(sender: WebContents): boolean {
  return !!overlay && !overlay.win.isDestroyed() && sender === overlay.win.webContents
}

/** The pin whose page sent this message, or undefined for any other sender. */
function pinEntryFor(sender: WebContents): PinEntry | undefined {
  const win = BrowserWindow.fromWebContents(sender)
  if (!win || win.isDestroyed()) return undefined
  return pins.get(win.webContents.id)
}

/** Whether macOS has explicitly refused screen recording for this app. */
function screenPermissionDenied(): boolean {
  if (process.platform !== 'darwin') return false
  try {
    const status = systemPreferences.getMediaAccessStatus('screen')
    return status === 'denied' || status === 'restricted'
  } catch {
    return false
  }
}

/**
 * Capture the display under the cursor.
 *
 * The request is in PHYSICAL pixels: `bounds` is DIP, so multiplying by the
 * display's scale factor asks for one bitmap pixel per screen pixel. Deriving
 * it from `bounds` (not `size`) also keeps the capture's aspect ratio equal to
 * the picker window's, which is what makes the frozen picture line up 1:1.
 *
 * Electron does not promise the returned frame has that exact size, so the
 * picker derives its scale from the image's `naturalWidth`/`naturalHeight`
 * instead of assuming it: a different size changes the resolution, not the
 * crop.
 */
async function captureScreen(): Promise<{ dataUrl: string; display: Display } | null> {
  const display = screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
  const scale = display.scaleFactor || 1
  const expectedSize = {
    width: Math.max(1, Math.round(display.bounds.width * scale)),
    height: Math.max(1, Math.round(display.bounds.height * scale)),
  }
  const sources = await desktopCapturer.getSources({
    types: ['screen'],
    thumbnailSize: expectedSize,
    fetchWindowIcons: false,
  })
  const displayIndex = screen.getAllDisplays().findIndex((d) => d.id === display.id)
  const source = pickScreenSource(sources, display.id, displayIndex, expectedSize)
  // An empty thumbnail is how a denied permission and a Wayland compositor
  // that will not hand out a frame both surface; there is no exception to
  // catch, so this check is the only signal.
  if (!source || source.thumbnail.isEmpty()) return null
  const size = source.thumbnail.getSize()
  if (size.width > 0 && size.height > 0) {
    const wantAspect = expectedSize.width / expectedSize.height
    if (Math.abs(size.width / size.height - wantAspect) > wantAspect * 0.02) {
      // The picker still crops correctly (it scales x and y separately), but a
      // different shape almost always means the wrong monitor was captured.
      record(
        'W',
        TAG,
        `captured ${size.width}x${size.height} for a ${expectedSize.width}x${expectedSize.height} display`,
      )
    } else if (size.width < expectedSize.width * 0.98) {
      // Same shape but fewer pixels: the platform capped the capture, so the
      // picture is a lower-resolution copy of the screen (looks blurry).
      record(
        'W',
        TAG,
        `capture is ${size.width}x${size.height}, smaller than the ${expectedSize.width}x${expectedSize.height} display`,
      )
    }
  }
  return { dataUrl: source.thumbnail.toDataURL(), display }
}

/** Whether the session runs on Wayland, where a hidden window loses focus. */
function isWaylandSession(): boolean {
  return (
    process.platform === 'linux' &&
    (!!process.env.WAYLAND_DISPLAY || (process.env.XDG_SESSION_TYPE ?? '').toLowerCase() === 'wayland')
  )
}

/** Explain why nothing was captured, with the one action that can fix it. */
async function showCaptureFailure(): Promise<void> {
  const labels = screenshotLabels(resolveNativeLanguage())
  const isMac = process.platform === 'darwin'
  const isWayland = isWaylandSession()
  const detail = isMac
    ? labels.permissionMac
    : isWayland
      ? labels.permissionLinux
      : labels.permissionGeneric

  if (isMac) {
    const result = await dialog.showMessageBox({
      type: 'warning',
      title: labels.permissionTitle,
      message: labels.permissionTitle,
      detail,
      buttons: [labels.openSettings, labels.ok],
      defaultId: 0,
      cancelId: 1,
      noLink: true,
    })
    if (result.response === 0) {
      try {
        await shell.openExternal('x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture')
      } catch (e) {
        record('W', TAG, `opening screen-recording settings failed: ${String(e)}`)
      }
    }
    return
  }
  await dialog.showMessageBox({
    type: 'warning',
    title: labels.permissionTitle,
    message: labels.permissionTitle,
    detail,
    buttons: [labels.ok],
    noLink: true,
  })
}

/**
 * Capture now and open the region picker.
 *
 * A second trigger while the picker is up raises the existing one instead of
 * stacking windows: the overlay already shows the frame the user wanted.
 */
export async function takeScreenshot(): Promise<void> {
  if (overlay) {
    if (overlay.win.isDestroyed()) {
      overlay = null
    } else {
      // A hidden picker (screenshot:save hides it under the native save
      // dialog) must stay hidden: `focus()` would re-show the window and put
      // the frozen picture over the dialog the user is answering.
      if (!overlay.win.isVisible()) return
      overlay.win.focus()
      return
    }
  }
  // Enumeration is async, and the hotkey can fire again before the picker
  // exists. Without this guard a double press would run two captures and leak
  // the first overlay when the second overwrites `overlay`.
  if (capturing) return
  capturing = true
  try {
    if (screenPermissionDenied()) {
      await showCaptureFailure()
      return
    }
    const shot = await captureScreen()
    if (!shot) {
      await showCaptureFailure()
      return
    }
    await openOverlay(shot)
  } catch (e) {
    recordError(TAG, e)
    await showCaptureFailure()
  } finally {
    capturing = false
  }
}

async function openOverlay(shot: { dataUrl: string; display: Display }): Promise<void> {
  const b = shot.display.bounds
  const labels = screenshotLabels(resolveNativeLanguage())
  const win = new BrowserWindow({
    x: b.x,
    y: b.y,
    width: b.width,
    height: b.height,
    show: false,
    frame: false,
    transparent: false,
    // Shown only after the page has painted the picture (the page calls
    // `screenshot:shown`), so this is just the colour of the one frame before
    // that. White would flash on a dark desktop.
    backgroundColor: '#000000',
    hasShadow: false,
    // Resizable off macOS: some window managers refuse `setFullScreen` on a
    // non-resizable window, and the bounds fallback below would be ignored too.
    resizable: process.platform !== 'darwin',
    movable: false,
    minimizable: false,
    maximizable: false,
    // Windows/Linux: REAL fullscreen. An always-on-top window sized to the
    // display still loses its bottom strip to the taskbar (the shell keeps its
    // own bar above other topmost windows), which both hides the frozen
    // taskbar and leaves the picture squeezed into the work area — the user
    // sees the taskbar twice. Fullscreen is the one state the shell treats as
    // covering the taskbar.
    fullscreen: process.platform !== 'darwin',
    // `fullscreenable: false` is a GATE, not just a hidden button: it makes
    // `fullscreen: true` above a no-op. It stays false on macOS only (the
    // picker is a simple-fullscreen window there), true everywhere the picker
    // has to cover the taskbar.
    fullscreenable: process.platform === 'darwin' ? false : true,
    skipTaskbar: true,
    alwaysOnTop: true,
    roundedCorners: false,
    // The user clicks straight from another app into the overlay; without this
    // the first click is swallowed as a focus click.
    acceptFirstMouse: true,
    webPreferences: {
      preload: preloadPath('screenshot'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      partition: 'clawbench-screenshot',
      backgroundThrottling: false,
    },
  })
  win.setMenuBarVisibility(false)
  win.setAlwaysOnTop(true, 'screen-saver', 1)
  if (process.platform === 'darwin') {
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true })
    // A normal macOS window cannot cover the menu bar, which would leave the
    // top of the frozen picture hidden behind it. Simple fullscreen covers the
    // whole display without the Space-switch animation of real fullscreen.
    try {
      win.setSimpleFullScreen(true)
    } catch (e) {
      record('W', TAG, `simple fullscreen failed: ${String(e)}`)
    }
  }
  const displayRect = capturedDisplayPhysicalRect(shot.display.bounds, shot.display.scaleFactor || 1)
  const state: OverlayState = { win, dataUrl: shot.dataUrl, display: shot.display, displayRect, labels }
  overlay = state
  // The page announces `screenshot:shown` once the picture is painted. If that
  // never arrives (a broken document, an image that fails to decode) the user
  // would be left with an invisible full-screen window; showing it after a
  // short grace period at least exposes the failure instead of swallowing it.
  const showFallback = setTimeout(() => {
    if (win.isDestroyed() || win.isVisible()) return
    record('W', TAG, 'picker did not report `shown`; showing it anyway')
    win.show()
    win.focus()
  }, 1500)
  state.showFallback = showFallback
  // The picture is drawn at the window's CSS size, so a window that does not
  // match the display squashes it — that is what "two taskbars" and a soft
  // picture look like. No API promises the request survived the window manager,
  // so check once it has settled, re-ask, and record what actually happened.
  win.once('show', () => {
    setTimeout(() => {
      if (win.isDestroyed()) return
      const isFull = win.isFullScreen()
      if (process.platform !== 'darwin' && !isFull) {
        record('W', TAG, 'picker did not enter fullscreen; asking again')
        win.setFullScreen(true)
      }
      // A real fullscreen window reports its restored rect (not the display)
      // on some platforms, so comparing bounds there is all noise: only a
      // windowed picker can be misplaced and fixed by setBounds.
      if (isFull) return
      const actual = win.getBounds()
      if (actual.x !== b.x || actual.y !== b.y || actual.width !== b.width || actual.height !== b.height) {
        record(
          'W',
          TAG,
          `picker is ${actual.width}x${actual.height}@${actual.x},${actual.y}, display is ${b.width}x${b.height}@${b.x},${b.y}`,
        )
        win.setBounds(b)
      }
    }, 150)
  })
  win.on('closed', () => {
    clearTimeout(showFallback)
    if (overlay === state) overlay = null
  })
  try {
    await win.loadFile(assetPath('screenshot.html'))
  } catch (e) {
    record('E', TAG, `overlay failed to load: ${String(e)}`)
    closeOverlay()
  }
}

function closeOverlay(): void {
  const state = overlay
  overlay = null
  if (!state) return
  if (state.showFallback) clearTimeout(state.showFallback)
  if (state.win.isDestroyed()) return
  try {
    state.win.close()
  } catch (e) {
    record('W', TAG, `closing overlay failed: ${String(e)}`)
  }
}

function closeAllPins(): void {
  for (const entry of [...pins.values()]) {
    try {
      entry.win.close()
    } catch {
      /* already gone */
    }
  }
  pins.clear()
  stopPinDrag()
}

/**
 * Put the PNG on the system clipboard.
 *
 * Electron 44 replaced `clipboard.writeImage` with the W3C-style
 * `write([ClipboardItem])`; the Blob carries the encoded bytes unchanged.
 */
async function copyImage(dataUrl: string): Promise<boolean> {
  const buf = decodePngDataUrl(dataUrl)
  if (!buf) return false
  return copyPngBytes(buf)
}

/**
 * Put already-decoded PNG bytes on the clipboard (pin context menu). The pin's
 * entry keeps the bytes after `pin:init` drops its data URL.
 */
async function copyPngBytes(buf: Buffer): Promise<boolean> {
  try {
    // Copy into a plain Uint8Array: Node's Buffer is backed by ArrayBufferLike,
    // which the DOM Blob constructor's type does not accept.
    const bytes = new Uint8Array(buf.byteLength)
    bytes.set(buf)
    const blob = new Blob([bytes], { type: 'image/png' })
    await clipboard.write([new ClipboardItem({ 'image/png': blob })])
    return true
  } catch (e) {
    record('W', TAG, `clipboard write failed: ${String(e)}`)
    return false
  }
}

interface SaveResult {
  ok: boolean
  canceled?: boolean
  error?: string
}

/**
 * Ask where to save and write the PNG.
 *
 * The dialog starts in the last used directory (or `Pictures/ClawBench`), and
 * a missing `.png` extension is added rather than rejecting the name — the
 * filter says PNG, so a user who types "shot" means "shot.png".
 */
async function saveImage(dataUrl: string, parent?: BrowserWindow | null): Promise<SaveResult> {
  const buf = decodePngDataUrl(dataUrl)
  if (!buf) return { ok: false, error: 'invalid image' }
  return savePngBytes(buf, parent)
}

async function savePngBytes(buf: Buffer, parent?: BrowserWindow | null): Promise<SaveResult> {
  let dir = String(getStore().get('screenshotSaveDir') || '')
  if (!dir) {
    try {
      dir = path.join(app.getPath('pictures'), 'ClawBench')
    } catch {
      dir = app.getPath('home')
    }
  }
  try {
    await fs.promises.mkdir(dir, { recursive: true })
  } catch {
    /* the dialog still works; the user can pick another directory */
  }

  const options = {
    defaultPath: path.join(dir, screenshotFileName()),
    filters: [{ name: 'PNG', extensions: ['png'] }],
  }
  let result: Electron.SaveDialogReturnValue
  try {
    result = parent
      ? await dialog.showSaveDialog(parent, options)
      : await dialog.showSaveDialog(options)
  } catch (e) {
    recordError(TAG, e)
    return { ok: false, error: String(e) }
  }
  if (result.canceled || !result.filePath) return { ok: false, canceled: true }

  const file = /\.png$/i.test(result.filePath) ? result.filePath : `${result.filePath}.png`
  try {
    await fs.promises.writeFile(file, buf)
    getStore().set('screenshotSaveDir', path.dirname(file))
    return { ok: true }
  } catch (e) {
    recordError(TAG, e)
    return { ok: false, error: String(e) }
  }
}

/** Create an always-on-top picture window over the selection. */
async function createPin(
  dataUrl: string,
  sel: { x: number; y: number; w: number; h: number },
): Promise<boolean> {
  const buf = decodePngDataUrl(dataUrl)
  if (!buf) return false
  const display = overlay?.display ?? screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
  const bounds = pinBoundsForSelection(sel, display.bounds, display.workArea)

  const win = new BrowserWindow({
    ...bounds,
    show: false,
    frame: false,
    transparent: true,
    backgroundColor: '#00000000',
    hasShadow: true,
    resizable: false,
    movable: true,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    skipTaskbar: true,
    alwaysOnTop: true,
    roundedCorners: false,
    webPreferences: {
      preload: preloadPath('pin'),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      partition: 'clawbench-pin',
    },
  })
  win.setMenuBarVisibility(false)
  // The pin is a long-lived window: the screen-saver level would sit above
  // macOS secure input / lock prompts and full-screen video. `floating` keeps
  // it over ordinary windows without that.
  win.setAlwaysOnTop(true, process.platform === 'darwin' ? 'floating' : 'screen-saver', 1)
  if (process.platform === 'darwin') {
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: false })
  }

  const wcId = win.webContents.id
  const entry: PinEntry = {
    win,
    dataUrl,
    pngBytes: buf,
    aspect: bounds.width / Math.max(1, bounds.height),
    opacity: 1,
  }
  pins.set(wcId, entry)
  win.on('closed', () => {
    pins.delete(wcId)
    if (pinDrag?.win === win) stopPinDrag()
  })
  win.on('blur', () => {
    if (pinDrag?.win === win) stopPinDrag()
  })

  try {
    await win.loadFile(assetPath('pin.html'))
  } catch (e) {
    record('E', TAG, `pin failed to load: ${String(e)}`)
    pins.delete(wcId)
    try {
      win.destroy()
    } catch {
      /* already gone */
    }
    return false
  }
  // Inactive on purpose: pinning must not steal focus from whatever the user
  // was doing (a pin is an annotation on the desktop, not a task switch).
  win.showInactive()
  return true
}

function showPinMenu(entry: PinEntry): void {
  const labels = screenshotLabels(resolveNativeLanguage())
  const menu = Menu.buildFromTemplate([
    {
      label: labels.pinCopy,
      click: () => {
        if (entry.pngBytes) void copyPngBytes(entry.pngBytes)
      },
    },
    {
      label: labels.pinSave,
      click: () => {
        if (entry.pngBytes) void savePngBytes(entry.pngBytes, entry.win)
      },
    },
    { type: 'separator' },
    {
      label: labels.pinClose,
      click: () => {
        entry.win.close()
      },
    },
  ])
  menu.popup({ window: entry.win })
}

function zoomPin(entry: PinEntry, deltaY: number): void {
  const b = entry.win.getBounds()
  const display = screen.getDisplayMatching(b)
  const factor = deltaY < 0 ? 1.1 : 1 / 1.1
  const size = zoomedPinSize(b.width, factor, entry.aspect, display.workArea.width, display.workArea.height)
  const cx = b.x + b.width / 2
  const cy = b.y + b.height / 2
  const area = display.workArea
  // Keep the enlarged window on screen: zooming a pin near an edge must not
  // push part of it somewhere the user cannot reach.
  const x = Math.min(Math.max(Math.round(cx - size.width / 2), area.x), area.x + area.width - size.width)
  const y = Math.min(Math.max(Math.round(cy - size.height / 2), area.y), area.y + area.height - size.height)
  entry.win.setBounds({ x, y, width: size.width, height: size.height })
}

function setPinOpacity(entry: PinEntry, deltaY: number): void {
  entry.opacity = Math.min(1, Math.max(0.2, entry.opacity + (deltaY < 0 ? 0.05 : -0.05)))
  try {
    entry.win.setOpacity(entry.opacity)
  } catch (e) {
    // Linux window managers are not required to support opacity.
    record('W', TAG, `setOpacity failed: ${String(e)}`)
  }
}

/**
 * Follow the OS cursor while a pin is dragged.
 *
 * Same technique as the floating capsule: the cursor is authoritative, because
 * a fast drag would otherwise outrun the small window's own mousemove events.
 */
function startPinDrag(win: BrowserWindow, ox: number, oy: number): void {
  stopPinDrag()
  const startedAt = Date.now()
  // A release lost by the page (pointer capture dropped while the window is
  // moved under the cursor on Windows, and a showInactive window never gets
  // blur) would otherwise leave the pin glued to the cursor. A cursor that
  // stops moving for a moment is the signal that the drag is over.
  let lastPoint = screen.getCursorScreenPoint()
  let stillSince = Date.now()
  const timer = setInterval(() => {
    if (!pinDrag || pinDrag.win !== win || win.isDestroyed()) {
      stopPinDrag()
      return
    }
    // A lost release would otherwise drag the pin for the rest of the session.
    if (Date.now() - startedAt > 15_000) {
      record('W', TAG, 'pin drag timed out (release lost)')
      stopPinDrag()
      return
    }
    const p = screen.getCursorScreenPoint()
    if (p.x !== lastPoint.x || p.y !== lastPoint.y) {
      lastPoint = p
      stillSince = Date.now()
    } else if (Date.now() - stillSince > 600) {
      record('W', TAG, 'pin drag ended: cursor stopped moving (release lost)')
      stopPinDrag()
      return
    }
    win.setPosition(Math.round(p.x - ox), Math.round(p.y - oy), false)
  }, 16)
  pinDrag = { win, ox: Number.isFinite(ox) ? ox : 0, oy: Number.isFinite(oy) ? oy : 0, timer }
}

function stopPinDrag(): void {
  if (pinDrag?.timer) clearInterval(pinDrag.timer)
  pinDrag = null
}

/** Register one accelerator, replacing whatever was bound before. */
function tryRegisterHotkey(raw: string): { ok: boolean; error?: string } {
  const accelerator = toAccelerator(raw)
  if (!accelerator) return { ok: false, error: 'invalid' }

  if (activeAccelerator) {
    try {
      globalShortcut.unregister(activeAccelerator)
    } catch {
      /* not registered */
    }
    activeAccelerator = ''
  }
  let ok = false
  try {
    ok = globalShortcut.register(accelerator, () => {
      void takeScreenshot()
    })
  } catch (e) {
    record('W', TAG, `register ${accelerator} threw: ${String(e)}`)
    ok = false
  }
  if (!ok) return { ok: false, error: 'taken' }
  activeAccelerator = accelerator
  activeHotkey = raw
  fallbackHotkey = ''
  return { ok: true }
}

/**
 * Change the binding, restoring the previous one when the new one is refused.
 *
 * The restore matters: `tryRegisterHotkey` has already unregistered the old
 * accelerator by the time it learns the new one is taken, and a settings typo
 * must not leave the app with no screenshot hotkey at all.
 */
function setHotkey(raw: string): { ok: boolean; error?: string } {
  // While the switch is off the binding is still editable: persist it so the
  // next enable uses the new combination, but do not grab the global key.
  if (!screenshotEnabled) {
    if (!toAccelerator(raw)) return { ok: false, error: 'invalid' }
    activeHotkey = raw
    activeAccelerator = ''
    return { ok: true }
  }
  const previous = activeHotkey
  const result = tryRegisterHotkey(raw)
  // An invalid value was rejected before anything was unregistered, so the old
  // binding is still live. A "taken" result did unregister it and must restore.
  if (!result.ok && result.error !== 'invalid' && previous) {
    const restored = tryRegisterHotkey(previous)
    if (!restored.ok) record('E', TAG, `could not restore ${previous}: ${restored.error}`)
  }
  return result
}

/**
 * Arm or release the global hotkey.
 *
 * Disabling only releases the key; the screenshot feature itself stays
 * available from Settings → 立即截图. Enabling tries the stored binding, then
 * the default, so a binding that was taken while the switch was off does not
 * leave the user unable to turn the feature back on.
 */
type HotkeyResult = { ok: boolean; error?: string; fellBack?: boolean; hotkey?: string }

function setScreenshotEnabled(enabled: boolean): HotkeyResult {
  const next = enabled === true
  if (!next) {
    screenshotEnabled = false
    if (activeAccelerator) {
      try {
        globalShortcut.unregister(activeAccelerator)
      } catch {
        /* not registered */
      }
      activeAccelerator = ''
    }
    fallbackHotkey = ''
    activeHotkey = String(getStore().get('screenshotHotkey') || DEFAULT_SCREENSHOT_HOTKEY)
    getStore().set('screenshotHotkeyEnabled', false)
    return { ok: true }
  }

  const stored = String(getStore().get('screenshotHotkey') || DEFAULT_SCREENSHOT_HOTKEY)
  screenshotEnabled = true
  fallbackHotkey = ''
  // Arm the stored binding, or the default as a stand-in when it is taken: the
  // user's binding stays in the store (the combination may become free later),
  // `fellBack` tells the settings page to say so, and `activeHotkey` reports
  // what is actually bound.
  const result = stored === DEFAULT_SCREENSHOT_HOTKEY ? tryRegisterHotkey(stored) : armHotkey(stored)
  if (!result.ok) {
    // Do not claim the switch is on when no key could be bound.
    screenshotEnabled = false
    activeHotkey = stored
    activeAccelerator = ''
    fallbackHotkey = ''
    return result
  }
  getStore().set('screenshotHotkeyEnabled', true)
  return result
}

/** Wire the hotkey and IPC. Called once, after `app.whenReady()`. */
let registered = false
export function registerScreenshot(): void {
  if (registered) return
  registered = true
  registerScreenshotIpc()
  // A pin or the picker must not outlive the window they belong to: with no
  // tray icon they would be the only windows left, keeping the process alive
  // with nothing to click.
  onMainWindowCreated((win) => {
    win.on('closed', () => {
      closeOverlay()
      closeAllPins()
    })
  })

  const stored = String(getStore().get('screenshotHotkey') || DEFAULT_SCREENSHOT_HOTKEY)
  screenshotEnabled = getStore().get('screenshotHotkeyEnabled') !== false
  if (!screenshotEnabled) {
    activeHotkey = stored
    record('I', TAG, 'screenshot hotkey is switched off')
    return
  }
  const result = armHotkey(stored)
  if (!result.ok) record('E', TAG, `no screenshot hotkey could be registered: ${result.error}`)
}

/**
 * Arm the stored binding, falling back to the default key when it is taken.
 * The saved binding stays in the store and `fallbackHotkey` records that the
 * default is a live stand-in — shared by startup and the settings switch so
 * the two paths report the same thing.
 */
function armHotkey(stored: string): HotkeyResult {
  const direct: HotkeyResult = tryRegisterHotkey(stored)
  if (direct.ok || stored === DEFAULT_SCREENSHOT_HOTKEY) return direct
  record('W', TAG, `hotkey ${stored} unavailable (${direct.error}); falling back to ${DEFAULT_SCREENSHOT_HOTKEY}`)
  const fallback: HotkeyResult = tryRegisterHotkey(DEFAULT_SCREENSHOT_HOTKEY)
  if (!fallback.ok) return fallback
  fallbackHotkey = activeHotkey
  return { ...fallback, fellBack: true, hotkey: activeHotkey }
}

/** Release the global shortcut and every screenshot window (quit path). */
export function unregisterScreenshot(): void {
  if (activeAccelerator) {
    try {
      globalShortcut.unregister(activeAccelerator)
    } catch {
      /* already gone */
    }
  }
  activeAccelerator = ''
  closeOverlay()
  closeAllPins()
}

function registerScreenshotIpc(): void {
  ipcMain.handle('native:screenshot-hotkey-get', (e) => {
    if (!isMainSender(e.sender)) return { hotkey: '', registered: false, enabled: false }
    const stored = String(getStore().get('screenshotHotkey') || DEFAULT_SCREENSHOT_HOTKEY)
    return {
      hotkey: stored,
      // Registered when the user's own binding is the armed one (the fallback
      // F1 is only a live stand-in, not their setting).
      registered: !!activeAccelerator && activeHotkey === stored,
      enabled: screenshotEnabled,
      ...(fallbackHotkey ? { fallbackHotkey } : {}),
    }
  })

  ipcMain.handle('native:screenshot-hotkey-enabled-set', (e, enabled: unknown) => {
    if (!isMainSender(e.sender)) return { ok: false, error: 'forbidden' }
    return setScreenshotEnabled(enabled === true)
  })

  ipcMain.handle('native:screenshot-hotkey-set', (e, raw: unknown) => {
    if (!isMainSender(e.sender)) return { ok: false, error: 'forbidden' }
    const value = String(raw ?? '').trim()
    const result = setHotkey(value)
    if (result.ok) getStore().set('screenshotHotkey', value)
    return result
  })

  // ── Overlay document ────────────────────────────────────────────────────
  ipcMain.handle('screenshot:init', (e) => {
    if (!isOverlaySender(e.sender) || !overlay) return null
    const dataUrl = overlay.dataUrl
    // The page owns the copy from here on; do not keep a second full-screen
    // bitmap resident in the main process (a reload must not leak it either).
    overlay.dataUrl = ''
    return {
      dataUrl,
      labels: overlay.labels,
      display: overlay.displayRect,
      // Window picking needs the native helper; without it the overlay must
      // behave exactly as before (drag a region) instead of arming a picker
      // whose every probe fails.
      pick: remoteControlSupported(),
    }
  })

  ipcMain.on('screenshot:shown', (e) => {
    if (!isOverlaySender(e.sender) || !overlay) return
    if (overlay.showFallback) clearTimeout(overlay.showFallback)
    overlay.win.show()
    overlay.win.focus()
  })

  ipcMain.on('screenshot:cancel', (e) => {
    if (!isOverlaySender(e.sender)) return
    closeOverlay()
  })

  ipcMain.handle('screenshot:copy', async (e, dataUrl: unknown) => {
    if (!isOverlaySender(e.sender)) return { ok: false }
    const ok = await copyImage(String(dataUrl))
    if (ok) closeOverlay()
    return { ok }
  })

  // Window picking: the overlay covers the whole display, so the window under
  // the pointer can only be named by the OS. Both channels are overlay-only:
  // they answer what is on the desktop, which the main window has no business
  // asking. `x`/`y` are PHYSICAL screen pixels (the overlay converts its CSS
  // pixels first). Only the overlay's own window is excluded — the app's main
  // window is a window like any other and must stay pickable.
  ipcMain.handle('screenshot:probe-window', async (e, point: unknown) => {
    if (!isOverlaySender(e.sender) || !overlay) return { ok: false }
    const p = (point ?? {}) as Record<string, unknown>
    const x = typeof p.x === 'number' && Number.isFinite(p.x) ? p.x : 0
    const y = typeof p.y === 'number' && Number.isFinite(p.y) ? p.y : 0
    const reply = await probeWindowAt(x, y, overlayWindowHandle(overlay.win))
    return { ok: reply.ok, window: parseProbedWindow(reply.result) }
  })

  // The controls inside a window (UI Automation). A window with no accessible
  // controls answers ok with an empty list — the overlay then just keeps the
  // whole window selected.
  ipcMain.handle('screenshot:probe-elements', async (e, handle: unknown) => {
    if (!isOverlaySender(e.sender) || !overlay) return { ok: false, elements: [] }
    const h = typeof handle === 'number' && Number.isFinite(handle) ? handle : 0
    if (h <= 0) return { ok: false, elements: [] }
    const reply = await probeWindowElements(h)
    return { ok: reply.ok, elements: parseProbedElements(reply.result) }
  })

  // The eyedropper's colour value. Unlike the picture copy this must NOT close
  // the picker: the user is still reading colours off the frozen screen.
  ipcMain.handle('screenshot:copy-text', (e, text: unknown) => {
    if (!isOverlaySender(e.sender)) return { ok: false }
    clipboard.writeText(String(text ?? ''))
    return { ok: true }
  })

  ipcMain.handle('screenshot:save', async (e, dataUrl: unknown) => {
    if (!isOverlaySender(e.sender)) return { ok: false }
    const win = overlay?.win
    // macOS attaches the dialog to the picker as a sheet, so the picker must
    // stay visible. So must a Wayland picker: hiding the only visible window
    // leaves the app with no focused surface, and the compositor may then open
    // the dialog behind everything (or not focus it at all). Elsewhere the
    // dialog is a separate window that an always-on-top picker can cover, so
    // hide the picker and restore it if the user cancels.
    const keepPicker = process.platform === 'darwin' || isWaylandSession()
    const hideDuringDialog = !keepPicker && !!win && !win.isDestroyed()
    if (hideDuringDialog) win!.hide()
    const result = await saveImage(String(dataUrl), keepPicker ? win ?? null : null)
    if (result.ok) {
      closeOverlay()
    } else if (hideDuringDialog && win && !win.isDestroyed()) {
      win.show()
      win.focus()
    }
    return result
  })

  ipcMain.handle('screenshot:pin', async (e, payload: unknown) => {
    if (!isOverlaySender(e.sender) || !overlay) return { ok: false }
    const p = (payload ?? {}) as Record<string, unknown>
    const num = (v: unknown): number => (typeof v === 'number' && Number.isFinite(v) ? v : 0)
    const sel = { x: num(p.x), y: num(p.y), w: num(p.w), h: num(p.h) }
    if (sel.w < 1 || sel.h < 1) return { ok: false }
    const dataUrl = String(p.dataUrl ?? '')
    // Create the pin while the picker still owns the display: a failed pin must
    // leave the screenshot on screen rather than discarding it.
    const ok = await createPin(dataUrl, sel)
    if (ok) closeOverlay()
    else record('W', TAG, 'pin creation failed; picker left open')
    return { ok }
  })

  // ── Pinned picture windows ──────────────────────────────────────────────
  ipcMain.handle('pin:init', (e) => {
    const entry = pinEntryFor(e.sender)
    if (!entry) return null
    const dataUrl = entry.dataUrl
    // Keep the bytes for the context menu's copy/save; only the data-URL form
    // is dropped so a reloaded page cannot fetch the picture a second time.
    entry.dataUrl = ''
    return { dataUrl, labels: screenshotLabels(resolveNativeLanguage()) }
  })

  ipcMain.on('pin:close', (e) => {
    pinEntryFor(e.sender)?.win.close()
  })

  ipcMain.on('pin:context', (e) => {
    const entry = pinEntryFor(e.sender)
    if (entry) showPinMenu(entry)
  })

  ipcMain.on('pin:zoom', (e, delta: unknown) => {
    const entry = pinEntryFor(e.sender)
    if (entry && typeof delta === 'number' && Number.isFinite(delta)) zoomPin(entry, delta)
  })

  ipcMain.on('pin:opacity', (e, delta: unknown) => {
    const entry = pinEntryFor(e.sender)
    if (entry && typeof delta === 'number' && Number.isFinite(delta)) setPinOpacity(entry, delta)
  })

  ipcMain.on('pin:drag-start', (e, x: unknown, y: unknown) => {
    const entry = pinEntryFor(e.sender)
    if (!entry) return
    startPinDrag(entry.win, Number(x), Number(y))
  })

  ipcMain.on('pin:drag-end', (e) => {
    const entry = pinEntryFor(e.sender)
    if (entry && pinDrag?.win === entry.win) stopPinDrag()
  })
}

/** Test seams: module state is process-wide. */
export function _resetScreenshotForTest(): void {
  stopPinDrag()
  capturing = false
  if (overlay?.showFallback) clearTimeout(overlay.showFallback)
  overlay = null
  pins.clear()
  activeHotkey = ''
  activeAccelerator = ''
  fallbackHotkey = ''
  screenshotEnabled = true
  registered = false
}

/** Test seam: the hotkey the module believes is bound. */
export function _activeScreenshotHotkeyForTest(): {
  hotkey: string
  accelerator: string
  fallback?: string
} {
  return fallbackHotkey
    ? { hotkey: activeHotkey, accelerator: activeAccelerator, fallback: fallbackHotkey }
    : { hotkey: activeHotkey, accelerator: activeAccelerator }
}

/** Test seam: whether the global hotkey is armed. */
export function _screenshotHotkeyEnabledForTest(): boolean {
  return screenshotEnabled
}
