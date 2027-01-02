import { contextBridge, ipcRenderer } from 'electron'

const invoke = (channel: string, ...args: unknown[]) => ipcRenderer.invoke(channel, ...args)

/** Only the app's own keys are mirrored — a guest page's keys are not ours. */
const MIRROR_KEY_PREFIX = 'clawbench'

function isMirroredKey(key: string): boolean {
  return key.startsWith(MIRROR_KEY_PREFIX)
}

/** Send this origin's mirrored keys to the main process (best-effort). */
function pushLocalStorageMirror(): void {
  try {
    const data: Record<string, string> = {}
    for (let i = 0; i < window.localStorage.length; i++) {
      const key = window.localStorage.key(i)
      if (!key || !isMirroredKey(key)) continue
      const value = window.localStorage.getItem(key)
      if (value !== null) data[key] = value
    }
    ipcRenderer.send('native:local-storage-mirror', window.location.origin, data)
  } catch {
    // blocked storage or an old main process — nothing to mirror
  }
}

// Restore missing per-device preferences from the shell's mirror.
//
// Every preference (theme, wallpaper, fonts, UI scale, dock layout) lives in
// Chromium's localStorage, which is keyed by origin and has gone missing
// before: a scheme change (http → https after a certificate) starts a new
// origin empty, and a lost Chromium profile (path change, copied profile,
// crashed leveldb) empties the whole store while the shell's own settings file
// survives. The main process keeps a per-origin copy in `clawbench.json`; this
// runs at document start, BEFORE the page's own bootstrap scripts read
// anything, and only fills keys that are missing — a value the page already
// has always wins.
try {
  // The origin is passed explicitly: at document start the webContents URL is
  // not guaranteed to be readable from the main process yet, while
  // `location.origin` is always the address being loaded.
  const raw = ipcRenderer.sendSync('native:take-local-storage-mirror', window.location.origin)
  const snapshot = JSON.parse(String(raw || '{}')) as Record<string, unknown>
  for (const [key, value] of Object.entries(snapshot)) {
    if (typeof value !== 'string' || !isMirroredKey(key)) continue
    if (window.localStorage.getItem(key) === null) window.localStorage.setItem(key, value)
  }
} catch {
  // No mirror (the normal first run), blocked storage or an old main process:
  // nothing to restore.
}

// Push the final state when the page goes away. (`localStorage` is shared
// across the preload's isolated world and the page's world, so reading it here
// sees the page's keys — only the Storage *prototype* is per-world, which is
// why the live updates come from the main process's periodic snapshot instead
// of hooking setItem here.)
try {
  window.addEventListener('pagehide', () => pushLocalStorageMirror())
  window.addEventListener('beforeunload', () => pushLocalStorageMirror())
} catch {
  // localStorage is blocked — the app already degrades to defaults
}

// Notification clicks arrive from the main process over IPC. The renderer
// listens for window CustomEvents (App.vue), NOT for IPC — so forward each
// channel into a CustomEvent, mirroring what the Android shell does with
// `evaluateJavascript(window.dispatchEvent(new CustomEvent(...)))`. Without
// this bridge the main process's webContents.send() has no receiver and
// clicking a notification silently does nothing.
//
// The channel list is duplicated from shared/types.ts rather than imported:
// the main window uses Electron's default `sandbox: true`, and a sandboxed
// preload cannot require() local files ("module not found"). Importing it
// would throw at preload load time and take down the ENTIRE ClawBenchNative
// bridge, not just notifications. `notification.test.ts` guards the copy.
const NAV_CHANNELS = ['clawbench-open-session', 'clawbench-open-task', 'clawbench-open-forge', 'clawbench-open-usage-meter', 'clawbench-open-meeting', 'clawbench-open-mail', 'clawbench-open-browser-tab']

for (const channel of NAV_CHANNELS) {
  ipcRenderer.on(channel, (_e, detail: unknown) => {
    window.dispatchEvent(new CustomEvent(channel, { detail }))
  })
}

// Download progress is streamed from the main process (which owns the HTTP
// transfer) and forwarded as a CustomEvent, matching what the Android shell
// dispatches via `evaluateJavascript`. The renderer therefore has one progress
// event shape to handle regardless of host.
ipcRenderer.on('clawbench-download-progress', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-download-progress', { detail }))
})

// Maximize/restore state, pushed whenever the window's changes. Forwarded as a
// CustomEvent for the same reason as the channels above: the renderer listens
// to the window, not to IPC, so the two hosts stay interchangeable.
ipcRenderer.on('clawbench-window-state', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-window-state', { detail }))
})

// A forward's local listener drifted to a different port than the server
// registry knows about (a reconnect found the previous port taken). Forwarded
// as a CustomEvent so the renderer can re-key the server registry, matching the
// Android host's `clawbench-port-forward-result` handling.
ipcRenderer.on('clawbench-port-rebound', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-port-rebound', { detail }))
})

// The floating capsule's feature flag changed outside the settings row — the
// tray menu and the capsule's own context menu can both turn it off. Forwarded
// as a CustomEvent (the renderer listens to the window, not to IPC) so
// `useSettingsConfig` can write the authoritative value back into localConfig;
// without it the settings switch keeps claiming the capsule is on.
ipcRenderer.on('clawbench-floating-enabled-changed', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-floating-enabled-changed', { detail }))
})

// The close behaviour was remembered from the dialog ("remember my choice"),
// which the settings row has no other way of learning about. Same CustomEvent
// convention as above so the renderer never touches IPC directly.
ipcRenderer.on('clawbench-close-action-changed', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-close-action-changed', { detail }))
})

// The OS-level voice hotkey was pressed while another application had focus.
// `phase` is 'start' or 'stop' — the global key is a toggle (see
// main/crossAppVoice.ts), so the page drives the existing voice pipeline
// between the two.
ipcRenderer.on('clawbench-voice-hotkey', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-voice-hotkey', { detail }))
})

// The OS refused to bind the configured shortcut (another program owns it).
ipcRenderer.on('clawbench-voice-global-failed', (_e, detail: unknown) => {
  window.dispatchEvent(new CustomEvent('clawbench-voice-global-failed', { detail }))
})

contextBridge.exposeInMainWorld('ClawBenchNative', {
  // sync
  isNativeApp: () => true,
  // Distinguishes the desktop shell from the Android WebView. Both report
  // isNativeApp() === true, but only Android needs the background-tab
  // behaviour (drop the WebSocket when hidden). The desktop window is
  // minimized rather than backgrounded, and dropping the socket there means
  // no notification can ever arrive — the exact opposite of the point of the
  // desktop shell. See useAppMode / useGlobalEvents.
  isDesktopApp: () => true,
  // The machine's name, used to tell this device apart from the others when
  // several of them have the browser tab open. Optional in the page's bridge
  // interface: an older shell without it just shows the client id prefix.
  getDeviceName: () => {
    try { return ipcRenderer.sendSync('native:get-device-name') } catch { return '' }
  },
  // Tells the main process that the page's notification-click listeners are
  // registered. Until then a clicked notification is deferred instead of being
  // sent to a page that would drop it.
  rendererReady: () => { ipcRenderer.send('native:renderer-ready') },
  getLanguage: () => {
    try { return ipcRenderer.sendSync('native:get-language') } catch { return 'en' }
  },
  // Language chosen in the web UI. Native surfaces rendered outside the page
  // (context-menu labels, the first-run login page) read it back via
  // getLanguage(), so the shell follows the user's choice rather than the OS
  // locale. Optional in the shared interface, so a missing handler is safe.
  setLanguage: (lang: string) => { ipcRenderer.send('native:set-language', lang) },
  showServerDialog: () => { ipcRenderer.send('native:show-server-dialog') },
  openSession: (sessionId: string) => { ipcRenderer.send('native:open-session', sessionId) },
  setNativePushEnabled: (enabled: boolean) => { ipcRenderer.send('native:set-push-enabled', enabled) },
  updateLastSeenEventId: (id: string) => { ipcRenderer.send('native:update-last-seen', id) },
  setKeepScreenOn: (on: boolean) => { ipcRenderer.send('native:keep-screen-on', on) },

  // ── Live share (screen + audio capture) ──────────────────────────────────
  // Listing is async (it enumerates monitors/windows); declaring the source and
  // toggling throttling are fire-and-forget invokes so a failure cannot block
  // the renderer's start-up sequence.
  listCaptureSources: () => ipcRenderer.invoke('native:list-capture-sources') as Promise<string>,
  // Same server, new address (http → https after a certificate was generated).
  // A dedicated channel rather than connectToServer: the latter adds a second
  // server entry and clears the stored password for the new URL.
  switchServerUrl: (url: string) =>
    ipcRenderer.invoke('native:switch-server-url', url) as Promise<void>,
  setPendingCaptureSource: (sourceId: string, systemAudio: boolean) =>
    ipcRenderer.invoke('native:set-pending-capture-source', sourceId, systemAudio) as Promise<void>,
  getAudioCaptureSupport: () => ipcRenderer.invoke('native:get-audio-capture-support') as Promise<string>,
  // Remote control (desktop only; false when the input-injection module is not
  // installed — the renderer shows "not available" rather than a dead button).
  remoteControl: (ev: {
    kind: 'move' | 'down' | 'up' | 'wheel' | 'key' | 'text'
    x?: number
    y?: number
    button?: number
    key?: string
    delta?: number
    text?: string
    modifiers?: string[]
  }) => ipcRenderer.invoke('native:remote-control', ev) as Promise<{ ok: boolean; supported: boolean }>,
  openShareLink: (url: string) => ipcRenderer.invoke('native:open-share', url) as Promise<boolean>,
  remoteControlSupported: () => ipcRenderer.invoke('native:remote-control-supported') as Promise<boolean>,
  remoteControlGrant: (viewerId: string) =>
    ipcRenderer.invoke('native:remote-control-grant', viewerId) as Promise<void>,
  remoteControlRevoke: () => ipcRenderer.invoke('native:remote-control-revoke') as Promise<void>,
  setPublishingActive: (active: boolean) =>
    ipcRenderer.invoke('native:set-publishing-active', active) as Promise<void>,
  // ── Screenshot tool ──────────────────────────────────────────────────────
  // The global hotkey opens a full-screen picker; these three calls let the
  // settings row trigger one on demand and edit the binding. The picker itself
  // talks to a separate, minimal preload — nothing here is reachable from it.
  setScreenshotHotkey: (hotkey: string) =>
    ipcRenderer.invoke('native:screenshot-hotkey-set', hotkey) as Promise<{
      ok: boolean
      error?: string
    }>,
  getScreenshotHotkey: () =>
    ipcRenderer.invoke('native:screenshot-hotkey-get') as Promise<{
      hotkey: string
      registered: boolean
      enabled: boolean
      fallbackHotkey?: string
    }>,
  // ── Cross-application voice dictation (Windows) ──────────────────────────
  // The shell owns the OS-level hotkey and the typing into other windows; the
  // page only reports its settings and hands over the finished transcript.
  setCrossAppVoiceEnabled: (enabled: boolean) =>
    ipcRenderer.invoke('native:cross-app-voice-enabled-set', enabled) as Promise<{
      ok: boolean
      error?: string
      accelerator?: string
    }>,
  setCrossAppVoiceShortcut: (shortcut: string) =>
    ipcRenderer.invoke('native:cross-app-voice-shortcut-set', shortcut) as Promise<{
      ok: boolean
      error?: string
      accelerator?: string
    }>,
  getCrossAppVoiceState: () =>
    ipcRenderer.invoke('native:cross-app-voice-state-get') as Promise<{
      enabled: boolean
      shortcut: string
      accelerator: string
      supported: boolean
    }>,
  sendCrossAppVoiceText: (text: string) =>
    ipcRenderer.invoke('native:cross-app-voice-text', text) as Promise<{
      ok: boolean
      error?: string
    }>,
  // What a cross-app take is doing, so the pill over the other window can show
  // it (recording / transcribing / idle).
  setCrossAppVoicePhase: (phase: string) => {
    ipcRenderer.send('native:cross-app-voice-phase', phase)
  },
  /**
   * Arm or release the global screenshot hotkey. Off leaves the manual
   * 立即截图 action working; it only stops the app from owning the key.
   */
  setScreenshotHotkeyEnabled: (enabled: boolean) =>
    ipcRenderer.invoke('native:screenshot-hotkey-enabled-set', enabled) as Promise<{
      ok: boolean
      error?: string
      fellBack?: boolean
      hotkey?: string
    }>,
  // Annotation overlay: a transparent window over the shared display. The main
  // process decides whether strokes travel as control frames (see
  // main/annotateOverlay.ts) — the renderer only relays what it is given.
  openAnnotateOverlay: () =>
    ipcRenderer.invoke('native:annotate-open') as Promise<{ opened: boolean; inkViaControl: boolean }>,
  closeAnnotateOverlay: () => ipcRenderer.invoke('native:annotate-close') as Promise<void>,
  onAnnotateInk: (cb: (msg: string) => void) => {
    const handler = (_e: unknown, msg: string) => cb(msg)
    ipcRenderer.on('native:annotate-ink', handler)
    return () => ipcRenderer.removeListener('native:annotate-ink', handler)
  },
  onAnnotateClosed: (cb: () => void) => {
    const handler = () => cb()
    ipcRenderer.on('native:annotate-closed', handler)
    return () => ipcRenderer.removeListener('native:annotate-closed', handler)
  },
  // The overlay's own 留存画面 / 录制 buttons. The overlay cannot call into the
  // app renderer, so the click travels overlay → main → here → the meeting
  // panel, which owns both actions.
  onAnnotateShot: (cb: () => void) => {
    const handler = () => cb()
    ipcRenderer.on('native:annotate-shot', handler)
    return () => ipcRenderer.removeListener('native:annotate-shot', handler)
  },
  onAnnotateRecord: (cb: () => void) => {
    const handler = () => cb()
    ipcRenderer.on('native:annotate-record', handler)
    return () => ipcRenderer.removeListener('native:annotate-record', handler)
  },
  setAnnotateToolbarState: (state: { recording: boolean; canShot: boolean; canRecord: boolean }) =>
    ipcRenderer.send('native:annotate-toolbar', {
      recording: state.recording === true,
      canShot: state.canShot === true,
      canRecord: state.canRecord === true,
    }),
  log: (level: string, tag: string, msg: string) => { ipcRenderer.send('native:log', level, tag, msg) },

  // ── 内嵌浏览器的动作执行（走 CDP，在主进程里做） ────────────────────────
  //
  // 渲染层收到服务端的 browser_command 后，把动作交给主进程：点击是真实的输入
  // 事件（页面能看出是不是人点的）、弹窗能收能答、请求能看到。渲染层只负责
  // 取快照与把结果交回服务端，快照仍然在页面里跑（读 DOM 本来就是脚本的长处）。
  //
  // 三个都是可选成员：老壳没有它们，前端按 undefined 走回原来那条路。
  browserAction: (req: { guestId: number; action: unknown }) =>
    ipcRenderer.invoke('native:browser-action', req) as Promise<{
      ok: boolean
      text: string
      error: string
      image?: string
    }>,
  browserAttach: (guestId: number) =>
    ipcRenderer.invoke('native:browser-attach', guestId) as Promise<boolean>,
  browserDetach: (guestId: number) =>
    ipcRenderer.invoke('native:browser-detach', guestId) as Promise<boolean>,
  browserDialog: (guestId: number) =>
    ipcRenderer.invoke('native:browser-dialog', guestId) as Promise<{ type: string; message: string } | null>,
  // 「清除浏览数据」：清掉浏览器分区自己的 Cookie / 存储 / 缓存（主进程做，
  // 渲染层拿不到 session）。只清那个分区，不碰应用自己的登录态。
  browserClearData: () => ipcRenderer.invoke('native:browser-clear-data') as Promise<boolean>,
  // 浏览器的网络模式：'client' 直连 / 'server' 经服务端转发（主进程设分区代理）。
  browserNetworkMode: (mode: 'client' | 'server') =>
    ipcRenderer.invoke('native:browser-network-mode', { mode }) as Promise<boolean>,
  // The desktop shell DOES have a splash overlay (a native WebContentsView
  // floating above the app while it connects and boots — see main/splash.ts).
  // App.vue already calls this on every initialization exit path, so wiring it
  // to a real IPC is all the renderer side needs.
  dismissSplash: () => { ipcRenderer.send('native:dismiss-splash') },
  // Backs the overlay's cancel button, which the overlay page wires to
  // ClawBenchNative.cancelSplash() in splash mode.
  cancelSplash: () => { ipcRenderer.send('native:splash-cancel') },
  // Version-mismatch gate actions. The gate overlay (shown by the main process
  // when the desktop and server versions differ) calls these: "continue"
  // proceeds on the current version, "download" installs the server's version.
  versionContinue: () => { ipcRenderer.send('native:version-continue') },
  versionDownload: () => { ipcRenderer.send('native:version-download') },
  // Integrated ("all-in-one") install only: downloads and installs the whole
  // package for `version`, then asks about restarting. `downloads` is the
  // platform-keyed map the server returned in /api/upgrade/check.
  //
  // The member and channel names are the cross-version contract: shells built
  // before the integrated rename expose only these spellings, and the web UI
  // they load is always the server's newest build. Same reason as the
  // `fused_downloads` JSON field — do not rename them with the internal ones.
  // See clawbenchNative.ts.
  installFusedUpdate: (
    version: string,
    downloads: Record<string, string[]>,
    checksums: Record<string, string>,
  ) =>
    ipcRenderer.invoke('native:install-fused-update', version, downloads, checksums) as Promise<{
      ok: boolean
      error: string
    }>,
  stopBackgroundService: () => { /* desktop has no Android foreground service */ },
  setVolumeKeyMode: () => { /* desktop has no hardware volume keys */ },
  setTerminalSessionCount: () => { /* desktop has no status-bar terminal badge */ },
  isChineseOem: () => false,
  getOemName: () => '',
  isOemAutoStartPrompted: () => false,
  setOemAutoStartPrompted: () => {},
  openOemAutoStartSettings: () => false,
  openOemBatterySettings: () => false,

  // async reads
  getAppVersion: () => invoke('native:get-app-version'),
  getServerList: () => invoke('native:get-server-list'),
  /**
   * The server this build ships with (desktop "integrated" builds), or the
   * JSON string "null" in a build without one. Kept out of getServerList():
   * that list is the user's own rows, which they can rename and delete.
   */
  getEmbeddedServer: () => invoke('native:get-embedded-server'),
  /** Stop that server without quitting the app (it outlives a plain quit). */
  stopEmbeddedServer: () => invoke('native:stop-embedded-server'),
  /** Start it again after a stop (the switcher's 启动 button). */
  startEmbeddedServer: () => invoke('native:start-embedded-server'),
  /** Stop + start (the switcher's 重启 button). */
  restartEmbeddedServer: () => invoke('native:restart-embedded-server'),
  /** Main-process reachability probe for the switcher's online dot. */
  probeServerOnline: (url: string) => invoke('native:probe-server-online', url),
  getSavedServerConfig: () => invoke('native:get-saved-server-config'),
  getServerUrl: () => invoke('native:get-server-url'),
  getPassword: () => invoke('native:get-password'),
  getForwardedPorts: () => invoke('native:get-forwarded-ports'),
  testPortReachable: (p: number) => invoke('native:test-port-reachable', p),
  isTunnelConnected: () => invoke('native:is-tunnel-connected'),
  getTunnelError: () => invoke('native:get-tunnel-error'),
  getTunnelErrorType: () => invoke('native:get-tunnel-error-type'),
  /** The preference the main process is currently using. */
  getTunnelTransport: () => invoke('native:get-tunnel-transport'),
  /**
   * Write the tunnel transport preference ('ssh' | 'h2'). The main process
   * validates the value, persists it and applies it to the next connect; it
   * resolves true when accepted.
   *
   * Desktop-only: the Android shell has no equivalent method, because its
   * transport is a local SharedPreferences boolean
   * (`setTunnelTransportH2Enabled`).
   */
  setTunnelTransport: (pref: string) => invoke('native:set-tunnel-transport', pref),
  /** 'ssh' | 'h2' — the transport that carried the last successful connect. */
  getActiveTunnelTransport: () => invoke('native:get-active-tunnel-transport'),
  getPendingNavigation: () => invoke('native:get-pending-navigation'),
  /**
   * Drop every remembered self-signed certificate (Settings → Security).
   * Resolves with how many entries were removed; the next connection asks again.
   */
  forgetTrustedCerts: () => invoke('native:forget-trusted-certs'),

  // async writes
  saveServer: (u: string, p: string) => invoke('native:save-server', u, p),
  saveServerNamed: (u: string, p: string, n: string) => invoke('native:save-server-named', u, p, n),
  removeServer: (u: string) => invoke('native:remove-server', u),
  setSSHPassword: (p: string) => invoke('native:set-ssh-password', p),
  connectToServer: (u: string, p: string) => invoke('native:connect-to-server', u, p),
  addForwardedPort: (l: number, t: number, h: string) => invoke('native:add-forwarded-port', l, t, h),
  removeForwardedPort: (l: number) => invoke('native:remove-forwarded-port', l),
  addReverseForwardedPort: (s: number, t: number, h: string) => invoke('native:add-reverse-forwarded-port', s, t, h),
  removeReverseForwardedPort: (s: number) => invoke('native:remove-reverse-forwarded-port', s),
  reconnectTunnel: () => invoke('native:reconnect-tunnel'),
  reconnectTunnelAsync: () => invoke('native:reconnect-tunnel'),
  // 局域网扫描：列网卡（网段下拉）与扫一个网段。
  listLanInterfaces: () => invoke('native:list-lan-interfaces'),
  scanLanDevices: (cidr: string) => invoke('native:scan-lan', cidr),
  // 连接管理：把本机登记为设备（一次性配对码）、查状态、解除配对。
  devicePair: (code: string, name: string) => invoke('native:device-pair', code, name),
  deviceStatus: () => invoke('native:device-status'),
  deviceUnpair: () => invoke('native:device-unpair'),
  deviceReconnect: () => invoke('native:device-reconnect'),
  downloadFile: (path: string) => invoke('native:download-file', path),
  downloadFileWithProgress: (path: string, fileName: string, downloadId: number) =>
    invoke('native:download-file-with-progress', path, fileName, downloadId),
  cancelDownload: (id: number) => invoke('native:cancel-download', id),
  downloadUrl: (url: string, fileName: string) => invoke('native:download-url', url, fileName),
  downloadBlob: (b64: string, fileName: string) => invoke('native:download-blob', b64, fileName),
  openInBrowser: (port: number, protocol: string, host: string, path: string) => invoke('native:open-in-browser', port, protocol, host, path),
  openInSandbox: (port: number, protocol: string, host: string, path: string) => invoke('native:open-in-sandbox', port, protocol, host, path),
  startLogCapture: () => invoke('native:start-log-capture'),
  stopLogCapture: () => invoke('native:stop-log-capture'),
  shareText: (text: string) => invoke('native:share-text', text),
  // The renderer's own clipboard read is gated by the window permission handler
  // (only media/display-capture are allowed), so paste in the terminal has to go
  // through the main process. Without it Shift+Insert could never read anything.
  readClipboardText: () => invoke('native:read-clipboard-text') as Promise<string>,
  // Write side for images: 「复制为截图」 puts a PNG on the clipboard. Text goes
  // through shareText; an image needs the main process (ClipboardItem).
  writeClipboardImage: (base64Png: string) => invoke('native:write-clipboard-image', base64Png),
  shareFile: (path: string, mime: string) => invoke('native:share-file', path, mime),
  shareFiles: (paths: string, mimes: string) => invoke('native:share-files', paths, mimes),
  dragFilesOut: (pathsJson: string) => invoke('native:drag-files-out', pathsJson),
  openExternalUrl: (url: string) => invoke('native:open-external-url', url),
  nativeNotify: (title: string, body: string, nav?: unknown) => invoke('native:notify', title, body, nav),
  dismissEventNotification: (taskId: string, sessionId: string) => invoke('native:dismiss-notification', taskId, sessionId),
  reloadApp: () => invoke('native:reload-app'),
  setTheme: (theme: string, bg?: string, text?: string, textSecondary?: string, accent?: string) => {
    // The theme id drives the shell's own surfaces (login page, splash overlay);
    // the four colours are the capsule palette Android persists, and the desktop
    // capsule now paints from the same values (see main/floating.ts).
    ipcRenderer.send('native:set-theme', theme, bg ?? null, text ?? null, textSecondary ?? null, accent ?? null)
  },
  // ── Floating status capsule (desktop counterpart of the Android bubble) ──
  // Fire-and-forget: the capsule is display-only, and the page must never await a
  // window the user may have hidden.
  //
  // `setFloatingWindowEnabled` is the name the web app already calls for the
  // Android bubble (useSettingsConfig.ts's `floatingStatusWindow` side effect),
  // so it is exposed under that name here too. Without it the settings row is a
  // switch that does nothing on desktop — the exact "dead switch" the
  // `androidOnly` flag was introduced to prevent, except in reverse.
  setFloatingWindowEnabled: (enabled: boolean) => { ipcRenderer.send('native:floating-enabled', !!enabled) },
  /** Whether the FEATURE is on (not whether the capsule is currently visible). */
  isFloatingWindowEnabled: () => {
    try {
      return ipcRenderer.sendSync('native:floating-is-enabled') === true
    } catch {
      return false
    }
  },
  // Palette override for the capsule alone, for hosts that theme it separately
  // from the app-wide setTheme() call.
  setFloatingTheme: (colors: unknown) => { ipcRenderer.send('native:floating-theme', colors) },
  /**
   * Report that session state probably changed (a WS terminal event landed).
   *
   * Deliberately separate from `nativeNotify`: that call is gated by the
   * desktopNotification setting and by page focus, so routing the capsule's
   * refresh through it meant a user with notifications off never got an
   * event-driven update.
   */
  notifyFloatingActivity: () => { ipcRenderer.send('native:floating-activity') },
  // Dev/diagnostic hook: drives the capsule without a server. The poll owns these
  // numbers in normal use, and a poll response replaces whatever is set here.
  setFloatingStats: (stats: unknown) => { ipcRenderer.send('native:floating-stats', stats) },
  getTheme: () => { try { return ipcRenderer.sendSync('native:get-theme') } catch { return 'dark' } },
  // Native page zoom (appearance "auto scale"). Fire-and-forget: the main
  // process validates the factor and applies it to the window.
  setZoomFactor: (factor: number) => { ipcRenderer.send('native:set-zoom-factor', factor) },

  // ── Frameless window controls (Windows/Linux) ──
  // The window has no native frame there, so these are the only way to
  // minimize/maximize/close it. Answered by the main process rather than
  // derived here: the preload is sandboxed and cannot import windowChrome.ts,
  // and duplicating the platform table would let the two drift.
  hasCustomWindowControls: () => {
    try { return ipcRenderer.sendSync('native:window-has-custom-controls') === true } catch { return false }
  },
  windowMinimize: () => { ipcRenderer.send('native:window-minimize') },
  windowToggleMaximize: () => { ipcRenderer.send('native:window-toggle-maximize') },
  windowClose: () => { ipcRenderer.send('native:window-close') },
  isWindowMaximized: () => invoke('native:window-is-maximized'),
  // What the close button does ('ask' | 'tray' | 'exit'). Read synchronously so
  // the settings row can render the current option on mount; the write is
  // fire-and-forget, and the main process pushes the authoritative value back
  // over `clawbench-close-action-changed` when it changes.
  getCloseAction: () => {
    try { return ipcRenderer.sendSync('native:get-close-action') } catch { return 'ask' }
  },
  setCloseAction: (action: string) => { ipcRenderer.send('native:set-close-action', action) },
})
