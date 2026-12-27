import Store from 'electron-store'
import type { ServerEntry } from './types'
import type { TransportPreference } from './transport'
import type { WindowBounds } from './windowGeometry'
import type { FloatingStats, Rect, ResolvedColors } from './floatingPolicy'
import type { CloseAction } from './closePolicy'
import { DEFAULT_SCREENSHOT_HOTKEY } from './screenshotPolicy'
import type { LocalStorageMirror } from './localStorageMirror'
import { DEFAULT_THEME_ID } from '../shared/theme'

export interface ServerListSchema {
  servers: ServerEntry[]
  serverUrl: string
  /**
   * Address of the server this build ships with (the "integrated" desktop
   * build), or '' when there is none.
   *
   * Kept OUT of `servers` on purpose: that list is the user's own rows — they
   * can rename and delete them — while this one is started and stopped by the
   * app. Listing it alongside them is what let "delete" remove a server the
   * app then re-created on the next launch, and what made its own address
   * reserve its own port.
   */
  embeddedServerUrl: string
  /**
   * safeStorage-encrypted password of the server above. Same treatment as the
   * per-row `passwordEncrypted`: it never leaves the main process.
   */
  embeddedServerPasswordEncrypted: string | null
  /**
   * Legacy single-slot password (pre per-server storage). Read-only: migrated
   * into the matching `servers[].passwordEncrypted` at startup and then
   * cleared. Kept in the schema so an existing install's value is not dropped
   * by the store's defaults merge.
   */
  sshPasswordEncrypted: string | null
  nativePushEnabled: boolean
  /**
   * Full theme ID (e.g. 'github-dark', 'nord'), never a collapsed
   * 'dark'/'light'. The login page resolves its colours from
   * `[data-theme="<id>"]` blocks and has no rule for a bare 'dark', so a
   * collapsed value leaves every colour variable undefined and the page renders
   * with transparent inputs and buttons.
   *
   * This default matters on a FRESH INSTALL: nothing has called setTheme yet,
   * so this value is what the first login page renders with.
   */
  theme: string
  // Language selected in the web UI, mirrored here so the native surfaces that
  // render OUTSIDE the web page (context-menu labels, the first-run login page)
  // follow the user's choice instead of the OS locale.
  language: string
  /**
   * Which tunnel transport the desktop shell uses ('ssh' | 'h2'). The settings
   * row in the port-forward panel writes this; `initTransportPreference()`
   * hydrates the tunnel module from it at startup, so the choice survives a
   * restart.
   *
   * Defaults to 'h2' — the HTTP/2 stream tunnel, which rides the main port
   * instead of needing the separate SSH port open. A stored value is
   * re-validated on read (a hand-edited or downgraded config could hold
   * anything, including the retired 'both'), and an unrecognized one falls back
   * to this default rather than reaching the transport dispatch.
   */
  tunnelTransport: TransportPreference
  /**
   * Per-origin mirror of the page's `localStorage` (`clawbench*` keys only).
   *
   * Every per-device preference (theme, wallpaper, UI scale, dock layout) lives
   * in Chromium's localStorage, which is a different store from this settings
   * file and keyed by origin — it has been lost before (a profile path change,
   * a copied profile, a crashed leveldb) and has started empty after a scheme
   * change. The preload restores missing keys from here at document start, and
   * the main process keeps the mirror current. A scheme change also copies the
   * old origin's slot to the new one. See localStorageMirror.ts.
   */
  localStorageMirror: LocalStorageMirror
  /**
   * Whether the one-time move to the HTTP/2 transport has run.
   *
   * The default changed for every install, including one that explicitly picked
   * SSH in an earlier build, so `initTransportPreference()` rewrites the stored
   * value once. Without this marker that rewrite would also undo an SSH choice
   * made *after* the migration, on every launch.
   */
  tunnelTransportMigratedToH2: boolean
  /**
   * Last main-window geometry, so the app reopens where the user left it.
   *
   * `null` on a fresh install. Deliberately NOT validated here — the store is
   * a dumb persistence layer, and the reachability check needs the live display
   * list (see windowGeometry.ts). A rect saved on a monitor that has since been
   * unplugged is therefore kept on disk but ignored at startup, so replugging
   * the monitor brings the old position back.
   */
  windowBounds: WindowBounds | null
  /** Whether the window was maximized at close (restored on next launch). */
  windowMaximized: boolean
  /**
   * Whether the always-on-top status capsule (and its tray icon) is on.
   *
   * Persisted rather than derived: the user switched it on deliberately, and it
   * must survive a restart without waiting for the web app to re-assert it.
   */
  floatingEnabled: boolean
  /** Where the user dragged the capsule, in DIPs. Clamped on read. */
  floatingBounds: Rect | null
  /**
   * Last counters seen, kept so a restart shows the previous state instead of
   * blinking 0/0/0 until the first overview lands.
   */
  floatingStats: FloatingStats | null
  /** Palette the web UI pushed through `setTheme`, for the capsule. */
  floatingColors: ResolvedColors | null
  /**
   * What the window's close button does: ask every time, hide to the tray, or
   * quit.
   *
   * Persisted because "remember my choice" is the whole point of the dialog —
   * re-deriving it would ask again on the next launch. The tray icon exists
   * whenever this is 'tray', independently of `floatingEnabled`: hiding the
   * window with no icon to click would strand the app with no way back.
   */
  closeAction: CloseAction
  /**
   * Certificates the user accepted for a self-signed server: `origin ->
   * fingerprint` (`https://host:port`, WebSocket schemes folded onto their
   * HTTP equivalent).
   *
   * The VALUE is the fingerprint, not a bare "trust this host": a server whose
   * certificate changed (reinstalled, rotated, or swapped by a man-in-the-
   * middle) no longer matches and prompts again. Entries are written by
   * `certificate.ts` on confirmation and cleared from Settings → Security.
   */
  trustedCertificates: Record<string, string>
  /**
   * Global screenshot hotkey, in the settings recorder's `+`-separated syntax
   * (`F1`, `Ctrl+Shift+A`). The shell registers it at startup; the settings row
   * writes through `setScreenshotHotkey`.
   */
  screenshotHotkey: string
  /**
   * Whether the global screenshot hotkey is armed. The feature itself stays
   * available from Settings → 立即截图; this switch only releases the global
   * key so it stops stealing F1 from other programs.
   */
  screenshotHotkeyEnabled: boolean
  /** Last directory a screenshot was saved to, so the dialog reopens there. */
  screenshotSaveDir: string
  /**
   * Stable per-install device ID the desktop reports on the connection
   * manager's device channel (`/api/connections/device/ws?local_id=…`). The
   * server registers/updates this desktop as a native bridge from the login
   * session cookie, so there is no pairing code or credential any more.
   * Generated on first use and kept so the server recognises the same device
   * across restarts; only the main process reads it.
   */
  deviceLocalId: string
}

const defaults: ServerListSchema = {
  servers: [],
  serverUrl: '',
  embeddedServerUrl: '',
  embeddedServerPasswordEncrypted: null,
  sshPasswordEncrypted: null,
  nativePushEnabled: true,
  theme: DEFAULT_THEME_ID,
  language: '',
  tunnelTransport: 'h2',
  localStorageMirror: {},
  tunnelTransportMigratedToH2: false,
  windowBounds: null,
  windowMaximized: false,
  floatingEnabled: false,
  floatingBounds: null,
  floatingStats: null,
  floatingColors: null,
  closeAction: 'ask',
  trustedCertificates: {},
  screenshotHotkey: DEFAULT_SCREENSHOT_HOTKEY,
  screenshotHotkeyEnabled: true,
  screenshotSaveDir: '',
  deviceLocalId: '',
}

let store: Store<ServerListSchema> | null = null

export function initStore(): Store<ServerListSchema> {
  if (!store) {
    store = new Store<ServerListSchema>({ name: 'clawbench', defaults })
  }
  return store
}

export function getStore(): Store<ServerListSchema> {
  if (!store) throw new Error('store not initialized — call initStore() first')
  return store
}
