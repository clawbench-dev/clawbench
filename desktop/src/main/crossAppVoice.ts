/**
 * Cross-application voice dictation (desktop shell, Windows).
 *
 * The voice shortcut already works everywhere INSIDE the app: `VoiceOverlay.vue`
 * listens for it on `window`, and the transcript lands at the caret of whatever
 * field is focused. Dictating into another program (Notepad, a browser, an IDE)
 * needs things the page cannot provide:
 *
 *   1. a GLOBAL hotkey, registered in the main process, and
 *   2. a way to type into whatever window the user is actually in.
 *
 * This module is the glue for both. Every decision lives in
 * `crossAppVoicePolicy.ts` (no electron import, unit-tested).
 *
 * HOW IT FITS TOGETHER
 * --------------------
 *   - The page reports the feature switch and the configured shortcut
 *     (`stt.shortcut_key`) over IPC. This module arms the OS-level key only
 *     while the ClawBench window does NOT have focus: with focus in our own
 *     window the page's own listener fires, and an OS capture would swallow the
 *     key before the page ever saw it.
 *   - The global key is a TOGGLE, not hold-to-dictate. Verified on Electron 44
 *     (X11 + xdotool): `globalShortcut` reports only the PRESS, and repeats it
 *     about 25 times a second while the key is held — there is no release
 *     event to hook. So each press is forwarded to the page as a `toggle`, and
 *     the page decides from its own state whether that means start or stop.
 *     Keeping the state on one side is what stops the two from drifting (a
 *     take that failed to start, a release that never came).
 *   - The page drives the EXISTING voice pipeline, so recognition stays where
 *     it is: same engine, same microphone tuning, same settings.
 *   - The page sends the finished transcript back
 *     (`native:cross-app-voice-text`) and this module types it into the focused
 *     window through the existing input-helper binary (the same `kind:"text"`
 *     path remote control uses, so no new binary ships).
 *   - A small always-on-top pill (its own window, never focusable) tells the
 *     user what is happening, because the page they would normally read it on
 *     is behind the application they are typing into.
 *
 * WHY THE TRANSCRIPT IS TYPED, NOT PASTED
 * ---------------------------------------
 * Pasting would mean overwriting the clipboard the user may be holding
 * something in, and restoring it is unreliable (rich formats cannot be round
 * tripped, and a slow target app reads the clipboard after we restored it).
 * Typing needs no clipboard, no permission, and appends at the caret instead of
 * replacing the selection.
 */
import { BrowserWindow, globalShortcut, screen, type WebContents } from 'electron'
import path from 'node:path'
import { getStore } from './store'
import { getMainWindow, onMainWindowCreated } from './window'
import { record } from './clientLog'
import { applyRemoteControlEvent, remoteControlSupported } from './remoteControl'
import { resolveNativeLanguage, crossAppVoiceLabels } from './labels'
import { isPublishingActive } from './capture'
import {
  resolveBinding,
  splitForTyping,
  toGlobalAccelerator,
  admitHotkeyPress,
  HOTKEY_PRESS_STATE_START,
  pillBounds,
  PILL_WIDTH,
  PILL_HEIGHT,
  type HotkeyPressState,
} from './crossAppVoicePolicy'

const TAG = 'CrossAppVoice'

/** Store key: whether the user switched the feature on. */
const STORE_ENABLED = 'crossAppVoiceEnabled'
/** Store key: the configured binding, mirrored from `stt.shortcut_key`. */
const STORE_SHORTCUT = 'crossAppVoiceShortcut'

let enabled = false
/** The configured binding as written in settings (`F9`, `Ctrl+M`, …). */
let configured = 'F9'
/** What is actually bound at OS level, or '' when nothing is. */
let activeAccelerator = ''
let registered = false
/** Main windows already wired to the focus listener (a window can be recreated). */
const wiredWindows = new WeakSet<object>()
/** The indicator pill, or null when hidden. */
let pill: BrowserWindow | null = null
/** Set once the pill document has loaded, so a state push is not sent into the void. */
let pillReady = false
/** What the pill currently shows. */
let pillPhase: 'idle' | 'recording' | 'transcribing' = 'idle'
/** Cadence of raw presses, so one held key counts as one toggle. */
let pressState: HotkeyPressState = HOTKEY_PRESS_STATE_START

/** The ClawBench window owns the keyboard right now. */
function mainFocused(): boolean {
  const w = getMainWindow()
  return !!w && !w.isDestroyed() && w.isFocused()
}

/** Release the OS-level key, if any. */
function releaseAccelerator(): void {
  if (!activeAccelerator) return
  try {
    globalShortcut.unregister(activeAccelerator)
  } catch {
    /* already gone */
  }
  activeAccelerator = ''
}

/** Tell the page something it cannot observe on its own. */
function notifyRenderer(channel: string, detail: unknown): void {
  const w = getMainWindow()
  if (!w || w.isDestroyed()) return
  w.webContents.send(channel, detail)
}

/** Re-evaluate what should be bound and bind it. Idempotent. */
function applyBinding(): void {
  const next = resolveBinding({
    enabled,
    canInject: remoteControlSupported(),
    mainFocused: mainFocused(),
    configured,
  })
  if (next.mode !== 'global') {
    releaseAccelerator()
    return
  }
  if (next.accelerator === activeAccelerator) return
  releaseAccelerator()
  let ok = false
  try {
    ok = globalShortcut.register(next.accelerator, onGlobalKeyDown)
  } catch (e) {
    record('W', TAG, `register ${next.accelerator} threw: ${String(e)}`)
  }
  if (!ok) {
    // Taken by another program (or refused by the OS). Say so — the shortcut
    // still works inside ClawBench, but not elsewhere, and a silent failure
    // would look like the feature is simply broken.
    record('W', TAG, `could not bind global shortcut ${next.accelerator} (taken?)`)
    notifyRenderer('clawbench-voice-global-failed', { accelerator: next.accelerator })
    return
  }
  activeAccelerator = next.accelerator
  record('I', TAG, `global shortcut bound: ${next.accelerator}`)
}

/**
 * The global key was pressed while another application had focus.
 *
 * Only the press is reported, and it repeats while held (see the module doc),
 * so this is a plain toggle request. The page owns the state and answers with
 * a start or a stop — it is the only side that knows whether a take is
 * running, and a repeat that arrives mid-take is simply ignored there.
 *
 * `phase: 'inApp'` is the one-press window right after the user comes back to
 * ClawBench: the OS key was still bound for that press, so the page would not
 * see it on its own.
 */
function onGlobalKeyDown(): void {
  if (!enabled) return
  // A held key repeats ~30 times a second and the OS reports no release, so
  // the raw press stream is filtered here (see admitHotkeyPress): one press or
  // hold is one toggle. Unfiltered, every repeat flipped the take back off and
  // the page opened a new microphone each time — that froze the machine.
  const verdict = admitHotkeyPress(pressState, Date.now())
  pressState = verdict.state
  if (!verdict.accept) return
  // Focus may have moved since the last evaluation (the user alt-tabbed back
  // into our window): re-check so an in-app press is not handled twice.
  if (mainFocused()) {
    applyBinding()
    // The OS key was still registered for this one press, so the page never saw
    // it — the same press would otherwise do nothing at all. Hand it to the
    // page as an in-app gesture instead of an external toggle.
    notifyRenderer('clawbench-voice-hotkey', { phase: 'inApp' })
    return
  }
  notifyRenderer('clawbench-voice-hotkey', { phase: 'toggle' })
}

/**
 * Type a transcript into the focused window.
 *
 * Chunked (see `splitForTyping`) because one enormous batch of Unicode
 * keystrokes can outrun the target application's message loop and silently drop
 * characters.
 */
export async function injectText(text: string): Promise<boolean> {
  if (!text) return true
  if (!remoteControlSupported()) return false
  for (const chunk of splitForTyping(text)) {
    const ok = await applyRemoteControlEvent({ kind: 'text', text: chunk })
    if (!ok) return false
  }
  return true
}

// ── Indicator pill ───────────────────────────────────────────────────────────

function pillHtmlPath(): string {
  return path.join(process.resourcesPath, 'dictation.html')
}

function pillPreloadPath(): string {
  return path.join(__dirname, '../preload/dictation.js')
}

/** Push the current phase (and the labels) into the pill document. */
function pushPill(): void {
  if (!pill || pill.isDestroyed() || !pillReady) return
  try {
    pill.webContents.send('dictation:state', {
      phase: pillPhase,
      labels: crossAppVoiceLabels(resolveNativeLanguage()),
    })
  } catch {
    /* destroyed mid-send */
  }
}

function ensurePill(): BrowserWindow | null {
  if (pill && !pill.isDestroyed()) return pill
  // The screen the user is working on, not the primary one: on a multi-monitor
  // setup the caret they are dictating at is usually on the display under the
  // pointer, and a pill on the other monitor is a pill nobody sees.
  const display = screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
  const bounds = pillBounds(display.workArea, PILL_WIDTH, PILL_HEIGHT)
  const win = new BrowserWindow({
    ...bounds,
    show: false,
    frame: false,
    transparent: true,
    backgroundColor: '#00000000',
    hasShadow: false,
    resizable: false,
    movable: false,
    minimizable: false,
    maximizable: false,
    fullscreenable: false,
    skipTaskbar: true,
    alwaysOnTop: true,
    // The whole point: the user is typing in ANOTHER window. A focusable pill
    // would steal the keyboard the moment it appeared, and the transcript
    // would land in the pill instead of the application.
    focusable: false,
    webPreferences: {
      preload: pillPreloadPath(),
      contextIsolation: true,
      nodeIntegration: false,
      sandbox: true,
      partition: 'clawbench-dictation',
    },
  })
  win.setMenuBarVisibility(false)
  win.setAlwaysOnTop(true, 'screen-saver', 1)
  // Never intercept a click: this is a readout, not a control.
  win.setIgnoreMouseEvents(true)
  if (process.platform === 'darwin') {
    win.setVisibleOnAllWorkspaces(true, { visibleOnFullScreen: true })
  }
  win.on('closed', () => {
    if (pill === win) {
      pill = null
      pillReady = false
    }
  })
  win.webContents.on('did-finish-load', () => {
    pillReady = true
    pushPill()
  })
  void win.loadFile(pillHtmlPath()).catch((err) => record('E', TAG, `pill failed to load: ${String(err)}`))
  pill = win
  return win
}

function showPill(phase: 'recording' | 'transcribing'): void {
  pillPhase = phase
  const win = ensurePill()
  if (!win || win.isDestroyed()) return
  // Re-place on every take: the user may have moved to another monitor since
  // the pill was last shown.
  const display = screen.getDisplayNearestPoint(screen.getCursorScreenPoint())
  try {
    win.setBounds(pillBounds(display.workArea, PILL_WIDTH, PILL_HEIGHT))
  } catch {
    /* window went away mid-call */
  }
  pushPill()
  if (!win.isVisible()) win.showInactive()
}

function hidePill(): void {
  pillPhase = 'idle'
  if (pill && !pill.isDestroyed()) {
    pushPill()
    pill.hide()
  }
}

/**
 * Keep the main window's timers running while a take is in progress.
 *
 * Chromium throttles timers in a hidden/minimized window, and the voice
 * pipeline leans on `setTimeout` for the tail wait before it flushes the last
 * syllable — throttled, that wait can stretch from 150 ms to a second and the
 * engine stops listening while the user is still speaking. Same reason the
 * screen share disables throttling; restored unless a share is running.
 */
function setTakeActive(active: boolean): void {
  const wc: WebContents | null = getMainWindow()?.webContents ?? null
  if (!wc) return
  try {
    wc.setBackgroundThrottling(!active && !isPublishingActive())
  } catch (e) {
    record('W', TAG, `setBackgroundThrottling failed: ${String(e)}`)
  }
}

/** Whether the IPC came from the app's own window. */
function isMainSender(sender: unknown): boolean {
  const main = getMainWindow()
  return !!main && !main.isDestroyed() && sender === main.webContents
}

/** Wire the focus listener on a (possibly new) main window. */
function wireWindow(win: Electron.BrowserWindow): void {
  if (wiredWindows.has(win)) return
  wiredWindows.add(win)
  // Focus decides which binding is armed, so both directions matter: leaving
  // our window arms the OS key, coming back releases it before the page can
  // receive the same key press.
  win.on('focus', () => applyBinding())
  win.on('blur', () => applyBinding())
  win.on('closed', () => {
    releaseAccelerator()
    hidePill()
  })
  applyBinding()
}

export function registerCrossAppVoice(ipcMain: Electron.IpcMain): void {
  if (registered) return
  registered = true

  try {
    enabled = getStore().get(STORE_ENABLED) === true
    configured = String(getStore().get(STORE_SHORTCUT) || 'F9')
  } catch {
    /* store unavailable — keep the defaults */
  }

  onMainWindowCreated(wireWindow)

  // The pill announces that its listener is installed. It can be shown before
  // the document has loaded (the first press creates the window), so this is
  // the handshake that makes the first push land instead of being dropped.
  ipcMain.on('dictation:ready', (e) => {
    if (!pill || pill.isDestroyed() || e.sender !== pill.webContents) return
    pillReady = true
    pushPill()
  })

  // The page tells us the feature switch.
  ipcMain.handle('native:cross-app-voice-enabled-set', (e, value: unknown) => {
    if (!isMainSender(e.sender)) return { ok: false, error: 'forbidden' }
    if (!remoteControlSupported()) return { ok: false, error: 'unsupported' }
    enabled = value === true
    try {
      getStore().set(STORE_ENABLED, enabled)
    } catch {
      /* store unavailable */
    }
    // A take in progress must not be left behind when the feature goes away.
    if (!enabled) {
      hidePill()
      notifyRenderer('clawbench-voice-hotkey', { phase: 'stop' })
    }
    applyBinding()
    return { ok: true, accelerator: activeAccelerator }
  })

  // The page tells us the configured binding (stt.shortcut_key).
  ipcMain.handle('native:cross-app-voice-shortcut-set', (e, raw: unknown) => {
    if (!isMainSender(e.sender)) return { ok: false, error: 'forbidden' }
    const value = String(raw ?? '').trim()
    if (!toGlobalAccelerator(value)) return { ok: false, error: 'invalid' }
    configured = value
    try {
      getStore().set(STORE_SHORTCUT, value)
    } catch {
      /* store unavailable */
    }
    applyBinding()
    return { ok: true, accelerator: activeAccelerator }
  })

  // Read-back so the settings row can show what is actually armed.
  ipcMain.handle('native:cross-app-voice-state-get', (e) => {
    if (!isMainSender(e.sender)) return { enabled: false, shortcut: '', accelerator: '', supported: false }
    return {
      enabled,
      shortcut: configured,
      accelerator: activeAccelerator,
      supported: remoteControlSupported(),
    }
  })

  // The page reports what a cross-app take is doing, so the pill can show it.
  ipcMain.on('native:cross-app-voice-phase', (e, phase: unknown) => {
    if (!isMainSender(e.sender)) return
    if (phase === 'recording' || phase === 'transcribing') {
      setTakeActive(true)
      showPill(phase)
      return
    }
    setTakeActive(false)
    hidePill()
  })

  // The finished transcript, typed into whatever window the user is in.
  ipcMain.handle('native:cross-app-voice-text', async (e, text: unknown) => {
    if (!isMainSender(e.sender)) return { ok: false, error: 'forbidden' }
    if (!enabled) return { ok: false, error: 'disabled' }
    if (typeof text !== 'string' || !text) return { ok: true }
    // The user may have alt-tabbed back into ClawBench while speaking. Typing
    // now would put the words into our own window (or into a field of ours the
    // user never aimed at), so refuse — the page falls back to the capsule.
    if (mainFocused()) {
      record('W', TAG, 'transcript not typed: the ClawBench window has focus')
      return { ok: false, error: 'focused' }
    }
    const ok = await injectText(text)
    if (!ok) record('W', TAG, 'typing the transcript into the focused window failed')
    return ok ? { ok: true } : { ok: false, error: 'inject-failed' }
  })

  record('I', TAG, `ready (enabled=${enabled}, shortcut=${configured}, supported=${remoteControlSupported()})`)
}

/** Release the OS-level key and the pill on quit. */
export function unregisterCrossAppVoice(): void {
  releaseAccelerator()
  hidePill()
}

/** Test seams. */
export function _bindingForTest(): { enabled: boolean; configured: string; accelerator: string } {
  return { enabled, configured, accelerator: activeAccelerator }
}

export function _resetCrossAppVoiceForTest(): void {
  enabled = false
  configured = 'F9'
  activeAccelerator = ''
  registered = false
  pill = null
  pillReady = false
  pillPhase = 'idle'
  pressState = HOTKEY_PRESS_STATE_START
}
