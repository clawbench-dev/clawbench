/**
 * Platform-agnostic native bridge wrapper.
 *
 * The host app (Android WebView or Electron) injects a `window.ClawBenchNative`
 * object implementing this contract. All methods that read state are async so a
 * synchronous Android @JavascriptInterface and an asynchronous Electron
 * ipcRenderer.invoke both work under `await`.
 */
import i18n from '@/i18n'
import type { ForgeTarget } from '@/composables/useForgeNavigation'

/**
 * Outcome of binding a forward's local listener (Electron).
 *
 * `port` may differ from the requested one when it was already taken on this
 * machine — the caller must re-key the server registry to it, or the UI URL and
 * the server's key would point at a port nothing listens on.
 *
 * `reason` separates a local bind conflict (retryable on another port) from an
 * unreachable tunnel (not fixable by changing ports), so the two can show
 * different copy instead of one misleading "check the service" toast.
 */
export type AddForwardResult =
  | { ok: true; port: number }
  | { ok: false; reason: 'conflict' | 'unreachable' }

export type NativeHostPlatform = 'android' | 'electron' | 'harmonyos' | 'web'

export interface NativeCapabilities {
  serverManagement: boolean
  appearance: boolean
  keepScreenOn: boolean
  fileChooser: boolean
  nativeDownload: boolean
  nativeShare: boolean
  nativePush: boolean
  floatingStatus: boolean
  liveUpdate: boolean
  tunnel: boolean
  screenCapture: boolean
  mediaCapture?: boolean
  selectionMenu?: boolean
  clipboard?: boolean
  systemBrowser?: boolean
  volumeKeys?: boolean
  /**
   * 这台宿主能做局域网扫描（桌面 / 安卓 / 鸿蒙能，网页不能）。
   *
   * 老壳没有这一位：调用方用 supportsLanScan() 兜底（有方法就算能）。
   */
  lanScan?: boolean
  backgroundDelivery?: 'while-process-running'
}

/** 一张可扫描的网卡（与服务端/桌面/安卓/鸿蒙同一份 JSON 字段）。 */
export interface LanInterface {
  name: string
  ip: string
  cidr: string
  default: boolean
}

export interface LanScanPort {
  port: number
  /** http | https | other */
  protocol: string
}

export interface LanScanDevice {
  ip: string
  ports: LanScanPort[]
}

export interface LanScanResult {
  subnet: string
  scanned: number
  truncated: boolean
  elapsed_ms: number
  devices: LanScanDevice[]
}

/** Full bridge contract shared by Android and Electron. */
export interface ClawBenchNative {
  getHostPlatform?(): NativeHostPlatform
  getCapabilities?(): NativeCapabilities
  /**
   * 这台设备的显示名：桌面端是主机名（`os.hostname()`），安卓是机型
   * （`Build.MANUFACTURER + Build.MODEL`）。
   *
   * 给浏览器认领用：多台设备同时开着浏览器页签时，AI 与用户靠它分清是哪一台
   * （`browser_clients` 的清单里显示的就是它）。可选——老壳没有它时用
   * client_id 前 8 位兜底，列表里仍分得清。同步成员：认领是一次 POST，值必须
   * 当场就有。
   */
  getDeviceName?(): string
  /**
   * Injects one pointer/key event into the local desktop (remote control).
   *
   * Desktop only, and only when the input-injection module is installed: the
   * main process answers `false` otherwise, which the UI reports instead of
   * pretending the click landed.
   */
  remoteControl?(ev: {
    kind: 'move' | 'down' | 'up' | 'wheel' | 'key' | 'text'
    x?: number
    y?: number
    button?: number
    key?: string
    delta?: number
    text?: string
    modifiers?: string[]
  }): Promise<{ ok: boolean; supported: boolean } | boolean> | void
  /** Opens a share link in a dedicated client window (desktop only). */
  openShareLink?(url: string): Promise<boolean> | boolean
  /**
   * 内嵌浏览器的动作执行（桌面端，CDP）。
   *
   * 渲染层收到服务端的 `browser_command` 后把它交给主进程：点击是真实的输入
   * 事件、弹窗能收能答、请求能看到。四个成员都**可选**——老壳没有它们时前端
   * 回退到「页面里跑注入脚本」那条路（安卓端至今仍是那条路）。
   */
  browserAction?(req: { guestId: number; action: unknown }): Promise<{
    ok: boolean
    text: string
    error: string
    image?: string
  }>
  /** 连上某个浏览器页签的调试接口（幂等）。 */
  browserAttach?(guestId: number): Promise<boolean>
  /** 断开调试接口（一个页签同一时刻只能被一方连着）。 */
  browserDetach?(guestId: number): Promise<boolean>
  /** 页面上正等着的弹窗（没有则 null）。 */
  browserDialog?(guestId: number): Promise<{ type: string; message: string } | null>
  /**
   * 清除浏览数据：清掉浏览器分区的 Cookie / 本地存储 / 缓存（主进程做）。
   * 可选：老壳没有它时前端只清本机的历史。
   */
  browserClearData?(): Promise<boolean>
  /**
   * 浏览器的网络模式：'client' 直连 / 'server' 经服务端转发（主进程设浏览器
   * 分区的代理）。可选：老壳没有它时前端把模式开关禁用。
   */
  browserNetworkMode?(mode: 'client' | 'server'): Promise<boolean>
  /** Whether this client can inject input at all. */
  remoteControlSupported?(): Promise<boolean> | boolean
  /**
   * Arms the injector for one viewer. The main process refuses events until a
   * grant is active, so the renderer's check is not the only boundary.
   */
  remoteControlGrant?(viewerId: string): Promise<void> | void
  /** Disarms it. Called on revoke and whenever the share ends. */
  remoteControlRevoke?(): Promise<void> | void
  /**
   * Screen capture on Android (MediaProjection).
   *
   * The WebView has no `getDisplayMedia`, so the host owns the projection and
   * exposes it as a pull-based stream: `startScreenCapture` opens the consent
   * chain, the page polls `getScreenCaptureState` until it turns `running`, and
   * afterwards pulls one JPEG frame and one PCM chunk per native tick. All of
   * these are absent on Electron, which uses the capture IPC instead.
   */
  isScreenCaptureSupported?(): Promise<boolean> | boolean
  startScreenCapture?(optionsJson: string): Promise<string> | string
  stopScreenCapture?(): Promise<void> | void
  /** JSON: `{ state, error, width, height, systemAudio }`. */
  getScreenCaptureState?(): Promise<string> | string
  /** Newest captured frame as base64 JPEG, or "" when none is pending. */
  takeScreenFrame?(): Promise<string> | string
  /** Queued 48 kHz stereo 16-bit PCM as base64, or "" when empty. */
  takeSystemAudio?(): Promise<string> | string
  // Sync (preload / JS-interface local values)
  isNativeApp(): boolean
  /**
   * 安卓：整个 App 是不是还在前台（主界面被浏览器页面盖住也算在前台）。
   *
   * 前端「进后台就断 WebSocket」那条规则按它判断：安卓上浏览器是独立的一页
   * （BrowserActivity），打开它会让主界面走 onPause，但那不是用户离开了
   * ClawBench——网页只是被另一页盖住。照旧规则断连会让服务端清掉浏览器认领，
   * AI 的 browser_* 命令就没人接了。
   *
   * 可选：老壳没有它，按「主界面 onPause 就是进后台」的老规则处理。
   */
  isAppInForeground?(): boolean
  /**
   * True only in the Electron desktop shell (Android returns false/undefined).
   * Both hosts report isNativeApp() === true, so this is what distinguishes
   * "window minimized" (desktop, keeps running) from "app backgrounded"
   * (Android, may be suspended).
   */
  isDesktopApp?(): boolean
  /** Optional (Electron): report that notification-click listeners are registered. */
  rendererReady?(): void
  getLanguage(): string
  /**
   * Android system speech engine (the voice the phone already uses elsewhere).
   *
   * Exists only on Android: the desktop shell has no equivalent, and probing
   * for it is how the caller decides whether the "use system read-aloud"
   * setting can take effect. `ttsStatus` returns `ready` / `initializing` /
   * `unavailable`; the first call starts initialization and never blocks.
   *
   * `ttsSpeak` returns immediately — completion arrives as a
   * `clawbench-tts-state` window event carrying the same `utteranceId`, so a
   * caller that ignores the event will look like it never finishes.
   */
  ttsStatus?(): string
  ttsSpeak?(text: string, utteranceId: string): string
  ttsStop?(): void
  /** Persist the language selected in the Web frontend to native prefs so native UI (splash, login page) follows it. */
  setLanguage?(lang: string): void
  showServerDialog(): void
  openSession(sessionId: string): void
  setNativePushEnabled(enabled: boolean): void
  /**
   * Enable/disable the floating session status window.
   *
   * Both native hosts implement it: Android shows the bubble over the launcher,
   * the Electron shell shows an always-on-top capsule plus a tray icon. The
   * settings row therefore must NOT be `androidOnly` — see
   * `settingsFieldMap.ts`'s `floatingStatusWindow`.
   */
  setFloatingWindowEnabled(enabled: boolean): void
  /**
   * Whether the floating status window feature is ON.
   *
   * Optional because it is only needed to reconcile a switch that was flipped
   * from outside the settings page (the desktop tray menu can turn the feature
   * off). Absent ⇒ the caller keeps whatever it had.
   *
   * Distinct from "the capsule is visible": a user who hid the capsule still has
   * the feature on, and the tray is the way back.
   */
  isFloatingWindowEnabled?(): boolean
  /**
   * Tell the desktop shell that session state probably changed, so it can
   * refresh the floating capsule's counters before the next poll tick.
   *
   * Optional (Android drives its own refresh from the WebSocket, and older
   * desktop builds have no such channel). Must NOT be folded into
   * `nativeNotify`: that is gated by the desktop-notification setting and by
   * page focus, and the capsule's counters are a different concern from the
   * popup.
   */
  notifyFloatingActivity?(): void
  /** Enable/disable the Android 16 Live Updates status chip (Android; no-op on desktop). */
  setLiveUpdateEnabled(enabled: boolean): void
  /** Whether the system can currently promote Live Updates for this app (Android; false on desktop). */
  canPostPromotedNotifications?(): boolean
  /** Open the system screen to enable Live Updates for this app (Android; no-op on desktop). */
  openLiveUpdateSettings?(): void
  updateLastSeenEventId(id: string): void
  setKeepScreenOn(on: boolean): void
  log(level: string, tag: string, msg: string): void
  /** Dismiss the host splash overlay once the app is ready (Android and desktop). */
  dismissSplash(): void
  /**
   * Open the native text-selection menu for a double-tap (Android only).
   *
   * The frontend has already made the DOM selection; `text` is the same content
   * for the native Copy item. The rect is expressed as FRACTIONS of the viewport
   * (0..1), not pixels: the web layer measures in CSS px while the native layer
   * needs physical px, and only the native side knows the true ratio
   * (devicePixelRatio × the app's CSS zoom). Sending px anchored the menu in the
   * wrong place on real devices.
   *
   * Optional so an older APK (no bridge method) degrades to the in-page copy.
   */
  enableSelectionTranslation?(): void
  showSelectionMenu?(
    text: string,
    left: number, top: number, right: number, bottom: number,
  ): void
  /**
   * Abort a connection attempt from the host splash overlay's cancel button
   * (desktop only; absent on Android, whose splash cancels natively).
   */
  cancelSplash?(): void
  /**
   * Install the integrated ("all-in-one") desktop package for `version`.
   *
   * Desktop only, and only meaningful when the server reports it is managed by
   * its embedder (see useUpgrade's managedByEmbedder): such an install carries
   * its own server, so the only upgrade that keeps the two halves together is
   * the whole package. `downloads` is the platform-keyed URL map the server
   * returned in /api/upgrade/check; the shell picks its own platform and
   * reports the outcome after its own dialogs.
   *
   * Optional: older desktop builds have no such channel, and Android never
   * does. Absent ⇒ the caller must not offer the upgrade.
   *
   * The member name stays `installFusedUpdate` on purpose. It is a cross-version
   * bridge contract, not an internal identifier: a shell built before the rename
   * exposes only that name, and the web UI it loads is always the server's
   * (newest) build. Renaming the member would either strand those shells with no
   * in-app upgrade or force a protocol bump that reinstalls every client — the
   * same reason the JSON field is still `fused_downloads`.
   */
  installFusedUpdate?(
    version: string,
    downloads: Record<string, string[]>,
    checksums: Record<string, string>,
  ): Promise<{ ok: boolean; error: string }>
  /** Stop the host background service when no ports are enabled (Android; no-op on desktop). */
  stopBackgroundService(): void
  /** Forward hardware volume keys to the terminal (Android; no-op on desktop). */
  setVolumeKeyMode(enabled: boolean): void
  /** Update the terminal session count shown in the host notification (Android; no-op on desktop). */
  setTerminalSessionCount(count: number): void
  /** Chinese OEM with aggressive background management (Android; no-op on desktop). */
  isChineseOem(): boolean
  getOemName(): string
  isOemAutoStartPrompted(): boolean
  setOemAutoStartPrompted(): void
  openOemAutoStartSettings(): boolean
  openOemBatterySettings(): boolean

  /**
   * Desktop only: list the screens/windows that can be captured, for the live
   * share source picker. Returns a JSON array of `{ id, name, kind, thumbnail }`.
   * Android and the browser do not implement it — callers must treat absence as
   * "screen sharing unavailable".
   */
  listCaptureSources?(): Promise<string>
  /**
   * Desktop only: declare which source the NEXT getDisplayMedia call should
   * capture, and whether to include system audio. One-shot: the main process
   * clears it as soon as it is consumed, so a later getDisplayMedia from any
   * page cannot silently capture the screen.
   */
  setPendingCaptureSource?(sourceId: string, systemAudio: boolean): Promise<void>
  /**
   * Desktop only: whether the host can capture system (loopback) audio at all.
   * Windows only today; macOS/Linux return a reason instead.
   */
  getAudioCaptureSupport?(): Promise<string>
  /**
   * Desktop only: keep the renderer unthrottled while publishing. Without it a
   * minimized window throttles the encoder and the stream stalls.
   */
  setPublishingActive?(active: boolean): Promise<void>
  /**
   * Desktop only: change the global screenshot hotkey.
   *
   * The value uses the same `+`-separated syntax as the voice shortcut
   * (`F1`, `Ctrl+Shift+A`). `ok: false` means the combination was invalid or
   * already taken; the shell keeps its previous binding in that case.
   */
  setScreenshotHotkey?(hotkey: string): Promise<{ ok: boolean; error?: string }> | void
  /**
   * Desktop only: arm or release the global screenshot hotkey.
   *
   * Off releases the key (so it stops stealing F1 from other programs) but
   * leaves the manual 立即截图 action working. `ok: false` means the stored
   * binding could not be registered (invalid or taken).
   */
  setScreenshotHotkeyEnabled?(
    enabled: boolean,
  ): Promise<{ ok: boolean; error?: string; fellBack?: boolean; hotkey?: string }> | void
  /** Desktop only: the binding and whether the global key is currently armed. */
  getScreenshotHotkey?(): Promise<{
    hotkey: string
    registered: boolean
    enabled?: boolean
    /** Armed on the default key because the saved binding was taken. */
    fallbackHotkey?: string
  }> | { hotkey: string; registered: boolean; enabled?: boolean; fallbackHotkey?: string }
  /**
   * Desktop only (Windows): dictating into ANY application, not just this one.
   *
   * The shell registers the configured voice shortcut as an OS-level hotkey
   * while another window has focus, and types the transcript into whatever
   * window the user is in. Off leaves the in-app dictation untouched.
   */
  setCrossAppVoiceEnabled?(enabled: boolean): Promise<{ ok: boolean; error?: string; accelerator?: string }> | void
  /** The configured voice shortcut, so the OS-level binding follows it. */
  setCrossAppVoiceShortcut?(shortcut: string): Promise<{ ok: boolean; error?: string; accelerator?: string }> | void
  getCrossAppVoiceState?(): Promise<{
    enabled: boolean
    shortcut: string
    accelerator: string
    supported: boolean
  }> | { enabled: boolean; shortcut: string; accelerator: string; supported: boolean }
  /** The finished transcript, typed into the focused window of another app. */
  sendCrossAppVoiceText?(text: string): Promise<{ ok: boolean; error?: string }> | void
  /** Report what a cross-app take is doing, so the pill can show it. */
  setCrossAppVoicePhase?(phase: 'idle' | 'recording' | 'transcribing'): void
  /**
   * The OS-level voice hotkey was pressed. `start` begins a take, `stop` ends
   * it — the global key is a toggle, because the OS reports only the press.
   */
  onVoiceHotkey?(cb: (detail: { phase: 'start' | 'stop' }) => void): () => void
  /** The OS refused to bind the configured shortcut (taken by another program). */
  onVoiceGlobalFailed?(cb: (detail: { accelerator: string }) => void): () => void
  /**
   * Desktop only: a transparent, always-on-top window over the shared display,
   * so annotation is drawn on the real screen instead of a preview.
   *
   * `inkViaControl` says whether the audience gets strokes as control frames.
   * It is false on Linux, where the overlay is part of the captured picture —
   * broadcasting there would draw every stroke twice.
   */
  openAnnotateOverlay?(): Promise<{ opened: boolean; inkViaControl: boolean }>
  closeAnnotateOverlay?(): Promise<void> | void
  /** Stroke/laser frames from the overlay, already JSON-encoded. */
  onAnnotateInk?(cb: (msg: string) => void): () => void
  /** The overlay window went away (its own close button or Esc). */
  onAnnotateClosed?(cb: () => void): () => void
  /**
   * 留存画面 / 录制 pressed on the overlay's own toolbar.
   *
   * The meeting footer sits under a full-screen overlay, so while the
   * annotations are on screen those two buttons are out of reach — and closing
   * the surface erases the ink. These are the same two actions, on the surface.
   */
  onAnnotateShot?(cb: () => void): () => void
  onAnnotateRecord?(cb: () => void): () => void
  /**
   * Everything the overlay's toolbar needs from the meeting panel.
   *
   * The overlay renders its own toolbar and cannot see the recorder or the
   * key-frame switch, so the buttons it shows — and whether the record one says
   * 停止 — have to be pushed from here. One-way on purpose: the overlay never
   * holds meeting state, it only reports clicks.
   */
  setAnnotateToolbarState?(state: { recording: boolean; canShot: boolean; canRecord: boolean }): Promise<void> | void

  // Async reads (main-process / native state)
  getAppVersion(): Promise<string>
  /**
   * Android only, diagnostic: opens an AudioRecord directly and reports the
   * outcome ("ok recording=true", "init_failed state=-1", "SecurityException: …").
   * Used to tell "the OS refuses this app the microphone" apart from "WebView's
   * own audio stack failed" when getUserMedia throws NotReadableError.
   */
  probeMicrophone?(): Promise<string>
  getServerList(): Promise<string>
  /**
   * The server this build ships with (desktop "integrated" builds only).
   *
   * JSON `{ url, password, running }`, or the string `"null"` when this build
   * has no built-in server. Deliberately separate from {@link getServerList}:
   * that list is the user's own rows (renamable, deletable), while this server
   * is started and stopped by the shell.
   *
   * Optional: the Android and HarmonyOS shells have no such server.
   */
  getEmbeddedServer?(): Promise<string>
  /** Stop that server without quitting the app (desktop only). */
  stopEmbeddedServer?(): Promise<string>
  /** Start it again after a stop (desktop only). JSON `{ ok, url?, error? }`. */
  startEmbeddedServer?(): Promise<string>
  /** Stop then start the built-in server (desktop only). JSON `{ ok, url?, error? }`. */
  restartEmbeddedServer?(): Promise<string>
  /**
   * Whether the server at `url` answers. Desktop runs the probe in the main
   * process (no CORS, tolerates self-signed certs); the browser fallback probes
   * the address itself.
   */
  probeServerOnline?(url: string): Promise<boolean>
  getSavedServerConfig(): Promise<string>
  getServerUrl(): Promise<string>
  getPassword(): Promise<string>
  getForwardedPorts(): Promise<string>
  testPortReachable(localPort: number): Promise<boolean>
  isTunnelConnected(): Promise<boolean>
  getTunnelError(): Promise<string>
  getTunnelErrorType(): Promise<string>
  /**
   * The transport the host would dial: the server's `port_forward.transport`
   * once it has been read, else the host's local fallback preference.
   *
   * Not what the UI shows — the panel reads the server config directly, because
   * the server is what enforces the switch.
   */
  getTunnelTransport?(): Promise<string> | string
  /**
   * Write the host's local fallback transport preference ('ssh' | 'h2'). The
   * server's setting is authoritative; this only applies when the server cannot
   * be asked. Kept for hosts and older cached bundles.
   *
   * Desktop-only: the Android shell exposes the boolean
   * `setTunnelTransportH2Enabled` instead.
   */
  setTunnelTransport?(pref: 'ssh' | 'h2'): Promise<boolean> | boolean
  /**
   * 'ssh' | 'h2' — the transport that carried the last successful connect.
   * Distinct from the configured value, which is what a status display wants.
   */
  getActiveTunnelTransport?(): Promise<string> | string
  /**
   * The Android local h2 tunnel toggle's persisted state — the fallback used
   * when the server's transport cannot be read.
   *
   * The server's `port_forward.transport` is authoritative; this preference is
   * only consulted by the shell's transport decision when /api/ssh/info did not
   * answer. Kept bridged for that fallback and for older cached bundles.
   *
   * Optional: a host that predates the toggle lacks the method entirely, and
   * callers must treat its absence as "unknown", never as "off".
   */
  getTunnelTransportH2Enabled?(): Promise<boolean> | boolean
  /** Write the Android local h2 tunnel toggle (SharedPreferences). */
  setTunnelTransportH2Enabled?(enabled: boolean): Promise<void> | void
  getPendingNavigation(): Promise<string>
  /**
   * Take a share the shell imported before this page could accept it (cold
   * start), clearing it on the native side.
   *
   * Optional: only Android implements it. HarmonyOS delivers the result in the
   * `clawbench-share-imported` event instead, and a host without the method
   * simply has nothing pending to pull.
   */
  getPendingShareImport?(): Promise<string> | string
  /** HarmonyOS reports permission/delivery state separately from the server's push preference. */
  getNativePushStatus?(): Promise<string>
  readClipboardText?(): Promise<string> | string
  /**
   * Read the image on the system clipboard as base64 PNG, or "" when there is
   * none. Android and HarmonyOS: a WebView `paste` event may hand the page an empty
   * File for a content:// clipboard image, so the bytes come through here.
   */
  readClipboardImage?(): Promise<string> | string
  writeClipboardText?(text: string): Promise<void> | void
  /**
   * Put a PNG on the system clipboard (base64, no data-URI prefix).
   *
   * Desktop: the main process writes it with Electron's
   * `clipboard.write([ClipboardItem])`. Android: MainActivity writes a
   * content:// URI backed by the app's FileProvider (the only portable way to
   * put an image on Android's clipboard) and returns true/false. A `false`
   * return means the write failed — the caller must not claim success and
   * falls back to saving the file. HarmonyOS puts the decoded pixels on the
   * pasteboard and rejects on failure.
   * Optional — an older shell without it degrades to saving.
   */
  writeClipboardImage?(base64Png: string): Promise<boolean | void> | boolean | void
  /**
   * Forget every self-signed certificate the desktop shell remembered for a
   * server, so the next connection asks again. Resolves with how many entries
   * were dropped.
   *
   * Desktop-only: Android never persists its certificate answer (it re-asks on
   * every connection), so its bridge has no counterpart and the settings row is
   * hidden there.
   */
  forgetTrustedCerts?(): Promise<number>

  // Async writes / actions
  saveServer(url: string, password: string): Promise<void>
  /**
   * Save a server together with its optional display name (empty clears it).
   *
   * A distinct method name, not an overload of saveServer(): Android's WebView
   * bridge resolves @JavascriptInterface methods by name and overloads collide
   * there.
   *
   * Optional: an older host lacks it, and the caller then falls back to
   * saveServer() — the entry still persists, just without a name.
   */
  saveServerNamed?(url: string, password: string, name: string): Promise<void>
  removeServer(url: string): Promise<void>
  setSSHPassword(pwd: string): Promise<void>
  connectToServer(url: string, password: string): Promise<void>
  /**
   * Point the shell at a different address for the SAME server and reload.
   *
   * Used after generating a certificate: the server comes back over https and
   * the old http address is gone. A plain navigation would be classified as
   * external and opened in the system browser, and `connectToServer` would leave
   * the dead http entry in the server list next to the new one.
   *
   * Optional: an older shell lacks it, and the caller falls back to
   * `connectToServer`.
   */
  switchServerUrl?(url: string): Promise<void>
  /**
   * Bind a local forward. The result differs by host:
   *   - Electron: a structured result. `{ok:true, port}` carries the port
   *     ACTUALLY bound, which may differ from `localPort` when that port was
   *     already taken on this machine; `{ok:false, reason}` says why.
   *   - Android: `undefined` (a synchronous @JavascriptInterface `void` method),
   *     so a missing/false result must NOT be read as failure there — Android
   *     reports through the `clawbench-port-forward-result` CustomEvent.
   *
   * Legacy hosts may still return a bare boolean; the caller treats `false` as
   * a failure and anything else as success (with no port change).
   */
  addForwardedPort(
    localPort: number,
    targetPort: number,
    host: string,
  ): Promise<AddForwardResult | boolean | void> | AddForwardResult | boolean | void
  removeForwardedPort(localPort: number): Promise<void>
  /**
   * Publish a service running on THIS device on a loopback port of the server
   * (ssh -R). `serverPort` is the port bound on the server, `targetPort` the
   * local port to relay to.
   *
   * Optional: older hosts predate reverse forwarding, and the caller degrades to
   * showing the manual `ssh -R` command instead.
   */
  addReverseForwardedPort?(serverPort: number, targetPort: number, host: string): Promise<boolean | void> | void
  removeReverseForwardedPort?(serverPort: number): Promise<void>
  reconnectTunnel(): Promise<boolean>
  reconnectTunnelAsync(): Promise<void>
  /**
   * 局域网扫描：列本机可扫描的网卡（桌面 / 鸿蒙返回数组，安卓返回 JSON 字符串）。
   * 选填——老壳没有它，调用方按「这台宿主不能扫」处理。
   */
  listLanInterfaces?(): Promise<LanInterface[] | string> | LanInterface[] | string
  /**
   * 局域网扫描：扫一个网段。桌面 / 鸿蒙是 Promise 形态（直接给出结果对象）。
   * 选填，与 scanLanDevicesAsync 二选一。
   */
  scanLanDevices?(cidr: string): Promise<LanScanResult | string> | LanScanResult | string
  /**
   * 安卓的异步形态：立刻返回，扫完调 `window.__clawbenchLanScanResult(reqId, payload)`。
   * 扫一次最多 15 秒，不能阻塞 JavaBridge 线程（与 reconnectTunnelAsync 同一理由）。
   */
  scanLanDevicesAsync?(cidr: string, reqId: string): void
  /**
   * 连接管理：把本机登记为一个设备（一次性配对码来自服务端）。
   * 凭据只保存在宿主本地（桌面主进程 / 安卓私有偏好），渲染层拿不到。
   * 桌面端返回 Promise；安卓的 @JavascriptInterface 同步返回 JSON 字符串。
   * 选填——老壳没有它。
   */
  devicePair?(code: string, name: string): Promise<unknown> | unknown
  /**
   * 安卓的异步形态：立刻返回，配对结束后调
   * `window.__clawbenchDevicePairResult(reqId, payload)`。
   */
  devicePairAsync?(code: string, name: string, reqId: string): void
  deviceStatus?(): Promise<unknown> | unknown
  deviceUnpair?(): Promise<void> | void
  deviceReconnect?(): Promise<void> | void
  /** Download a project file (legacy, no progress). */
  downloadFile(path: string): Promise<void>
  /**
   * Download a project file with in-product progress. Hosts stream the response
   * and dispatch `clawbench-download-progress` CustomEvents (detail: {id,
   * received, total, done, error, cancelled}) so the progress bar can track
   * them. `downloadId` is echoed back unchanged; the renderer allocates it and
   * ignores stale ids.
   *
   * Optional: an older host lacks it, and the caller then falls back to
   * downloadFile() — the file still downloads, just without a progress bar.
   * It is a distinct method name rather than an overload of downloadFile()
   * because Android's WebView JavaScript bridge resolves @JavascriptInterface
   * methods by name and overloads collide there.
   */
  downloadFileWithProgress?(path: string, fileName: string, downloadId: number): void | Promise<void>
  /**
   * Cancel an in-flight download started by downloadFileWithProgress().
   * Optional: older hosts lack it, and the UI then only hides the bar.
   */
  cancelDownload?(id: number): Promise<void> | void
  downloadUrl(url: string, fileName: string): Promise<void>
  downloadBlob(base64: string, fileName: string): Promise<void>
  /**
   * Desktop only: stream project files into a temp dir and start a native OS
   * file drag (`webContents.startDrag`), so they can be dropped on the desktop
   * or into another app. `pathsJson` is a JSON array of project paths.
   * Optional — older shells lack it and the UI falls back to the browser
   * `DownloadURL` path.
   */
  dragFilesOut?(pathsJson: string): Promise<void>
  openInBrowser(port: number, protocol: string, host: string, path: string): Promise<void>
  openInSandbox(port: number, protocol: string, host: string, path: string): Promise<void>
  /**
   * 安卓端：打开「浏览器页面」（独立的一页），不带地址就是空标签。
   *
   * 可选：老版本安卓壳没有它——那时仍走主界面里盖网页的老路（浏览器面板
   * 还在，功能不丢）。
   */
  openBrowserPage?(): Promise<void>
  /**
   * 安卓端：原生浏览器页面（`BrowserActivity`）此刻活着吗。
   *
   * 认领（「这台设备开着浏览器页签」）的唯一判据。可选：老壳没有它——按
   * 「没开」处理，宁可等一次「请开页签」也不要让 AI 选中一台没有浏览器页的
   * 设备、每条命令都回 notReady。
   */
  isBrowserPageOpen?(): boolean
  startLogCapture(): Promise<void>
  stopLogCapture(): Promise<void>
  shareText(text: string): Promise<void>
  shareFile(path: string, mime: string): Promise<void>
  shareFiles(paths: string, mimes: string): Promise<void>
  /**
   * Open an http(s) URL outside the app (system browser / default handler).
   *
   * Optional: older hosts lack the method, and the caller falls back to an
   * anchor click — which the Electron and browser hosts handle fine, and which
   * is only broken on Android, so the Android shell must implement it.
   */
  openExternalUrl?(url: string): Promise<void>

  /** Optional (Electron/Android): clear the HTTP cache and hard-reload the page. Used after upgrades. */
  reloadApp?(): void | Promise<void>
  /** Optional (Electron): show a native OS notification. Click dispatches session/task navigation. */
  nativeNotify?(title: string, body: string, nav?: NotificationNav): Promise<void>
  /**
   * Optional (Electron/Android): dismiss the native OS notification for a
   * session or task once its subject is marked read.
   *
   * The notification only auto-cancels when the user taps IT; opening the app
   * and reading the message leaves a stale notification in the tray, whose tap
   * re-dispatches the deep link (duplicate open/load). The renderer calls this
   * when it observes a `status:"read"` event. A taskId cancels the task's
   * notification; otherwise the session's is cancelled. Optional: older hosts
   * lack it and the call is a safe no-op. Android implements it synchronously
   * (void), Electron asynchronously (Promise) — the caller fires and forgets.
   */
  dismissEventNotification?(taskId: string, sessionId: string): void | Promise<void>
  /** Optional (Electron/Android): sync native UI (status bar, splash, floating window) with the app theme. */
  setTheme?(themeId: string, bg?: string, text?: string, textSecondary?: string, accent?: string): void
  /** Optional (Android): get the persisted app theme ID. */
  getTheme?(): string
  /**
   * Optional (Electron): apply real native page zoom via
   * `webContents.setZoomFactor`. Used by the appearance "auto scale" feature
   * so the desktop shell zooms natively instead of via CSS zoom.
   *
   * Optional because Android and the plain browser have no equivalent — the
   * caller falls back to CSS zoom when this is absent.
   */
  setZoomFactor?(factor: number): void

  // ── Frameless window controls (Electron on Windows/Linux) ──
  /**
   * Whether this host draws its own window controls, i.e. the window has no
   * native frame. True only for the Electron shell on Windows/Linux; false on
   * macOS (native traffic lights), Android and the plain browser.
   *
   * Answered by the main process so the platform table lives in exactly one
   * place (`desktop/src/main/windowChrome.ts`). The renderer must not re-derive
   * it from the user agent: the UA is absent in the sandboxed preload, and a
   * second copy of the table would silently drift.
   */
  hasCustomWindowControls?(): boolean
  /** Minimize the window. Present exactly when `hasCustomWindowControls()` is true. */
  windowMinimize?(): void
  /** Toggle the window between maximized and restored. */
  windowToggleMaximize?(): void
  /** Close the window (quits the app, matching the native close button). */
  windowClose?(): void
  /** Current maximize state, for the button's initial glyph. */
  isWindowMaximized?(): Promise<boolean>
  /**
   * Optional (Electron on Windows/Linux): what the close button does.
   *
   * `'ask'` shows the native dialog every time, `'tray'` hides the window behind
   * the tray icon, `'exit'` quits. Read synchronously so the settings row can
   * render the current option during mount; the host pushes the authoritative
   * value back over the `clawbench-close-action-changed` CustomEvent when the
   * choice was remembered in the dialog.
   */
  getCloseAction?(): string
  setCloseAction?(action: string): void
}

/** Navigation target for a native notification click. */
export interface NotificationNav {
  sessionId?: string
  taskId?: string
  executionId?: string
  projectPath?: string
  /**
   * The chat_history id of the assistant message this notification is about.
   *
   * The session opens either way; this makes it scroll to that message and
   * highlight it. The server's preview walk skips messages that yield no text,
   * so the newest assistant row is not always the one the body describes.
   */
  messageId?: number
  /**
   * Set for forge (GitHub/GitLab) change notifications. They carry no
   * session/task id — only `projectPath` — so the native shell needs this
   * explicit discriminator to route the click to the forge tab.
   */
  forge?: boolean
  /**
   * Set for usage-meter notifications. Like forge they carry no session/task
   * id, so without this discriminator the native shell's sessionId/taskId
   * branches both miss and the click is silently dropped.
   */
  usageMeter?: boolean
  /**
   * Set for meeting notifications (remote-control request, someone joining, a
   * member sharing, the minutes finishing). A meeting has no session or task —
   * its share token IS its identity — so the native shell needs this
   * discriminator to route the click to the meeting tab.
   */
  meetingToken?: string
  /**
   * The cached mail message a mail-event notification should open. Like forge
   * and usage it carries no session/task id, so the native shell needs this
   * discriminator to route the click to the Mail tab's reader.
   */
  mailMessageId?: number
  /**
   * The forge item to open, so the click deep-links to the item rather than
   * only raising the tab. Carries the opaque read key because a pipeline's
   * number is always 0 (its identity is the run id).
   */
  forgeTarget?: ForgeTarget
}

const bridgeWindow = window as unknown as {
  ClawBenchNative?: ClawBenchNative
  ClawBenchHarmony?: ClawBenchNative
}

/** Get the injected bridge, or undefined when running as plain web. */
export function getNative(): ClawBenchNative | undefined {
  return bridgeWindow.ClawBenchHarmony ?? bridgeWindow.ClawBenchNative
}

export function getNativeHostPlatform(): NativeHostPlatform {
  try {
    if (window !== window.top || getNative()?.isNativeApp() !== true) return 'web'
    const native = getNative()!
    const platform = native.getHostPlatform?.()
    if (platform === 'harmonyos' || platform === 'android' || platform === 'electron') return platform
    return native.isDesktopApp?.() === true ? 'electron' : 'android'
  } catch {
    return 'web'
  }
}

/** True when running inside a native host app (top-level frame). */
export function isNativeApp(): boolean {
  try {
    if (window !== window.top) return false
    return getNative()?.isNativeApp() === true
  } catch {
    return false
  }
}

/**
 * True only in the Electron desktop shell. Android's bridge has no
 * isDesktopApp(), so the optional call safely resolves to false there — which
 * is the point: Android must keep its background-suspension behaviour.
 */
export function isDesktopApp(): boolean {
  try {
    if (window !== window.top) return false
    return getNative()?.isDesktopApp?.() === true
  } catch {
    return false
  }
}

/** Hardware volume arrows are opt-in outside the legacy Android host. */
export function supportsNativeVolumeKeys(): boolean {
  return getNativeHostPlatform() === 'android' ||
    (getNativeHostPlatform() === 'harmonyos' && getNative()?.getCapabilities?.().volumeKeys === true)
}

/**
 * Call a method on the bridge, resolving undefined when the bridge is missing.
 * Works for both synchronous (Android) and asynchronous (Electron) results.
 */
export async function callNative<T>(fn: (n: ClawBenchNative) => T | Promise<T>): Promise<T | undefined> {
  const native = getNative()
  if (!native) return undefined
  return await fn(native)
}

const RECONNECT_CALLBACK_NAME = '__clawbenchReconnectResult'

/**
 * Reconnect the SSH tunnel, resolving with success boolean.
 * - Electron: native.reconnectTunnelAsync returns a Promise.
 * - Android legacy: fire-and-forget + global callback (window.__clawbenchReconnectResult).
 * - Android old: blocking native.reconnectTunnel returns boolean.
 */
export function reconnectTunnel(): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    const native = getNative()
    if (!native) return resolve(false)

    if (native.reconnectTunnelAsync) {
      let result: unknown
      try {
        result = native.reconnectTunnelAsync()
      } catch {
        return resolve(false)
      }
      // Electron-style Promise
      if (result && typeof (result as Promise<boolean>).then === 'function') {
        ;(result as Promise<boolean>).then(resolve).catch(() => resolve(false))
        return
      }
      // Android-style global callback + safety timeout
      let settled = false
      const done = (success: boolean) => {
        if (settled) return
        settled = true
        delete (window as unknown as Record<string, unknown>)[RECONNECT_CALLBACK_NAME]
        resolve(success)
      }
      ;(window as unknown as Record<string, unknown>)[RECONNECT_CALLBACK_NAME] = (success: boolean) => done(success)
      setTimeout(() => done(false), 16000)
      return
    }

    if (native.reconnectTunnel) {
      Promise.resolve(native.reconnectTunnel()).then(resolve).catch(() => resolve(false))
      return
    }
    resolve(false)
  })
}

// ── 局域网扫描（端口映射面板的「局域网设备」段） ──────────────────────

/** 等安卓扫完的上限：客户端自己最多扫 15 秒，回传再留点余量。 */
const LAN_SCAN_TIMEOUT_MS = 25_000

/** 扫完一次的结果全局回调名（安卓 / 鸿蒙的异步形态用）。 */
const LAN_SCAN_CALLBACK_NAME = '__clawbenchLanScanResult'

let lanScanSeq = 0
const lanScanCallbacks = new Map<string, (payload: unknown) => void>()

function nextLanScanID(): string {
  const nonce = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
    ? crypto.randomUUID()
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`
  return `ls${nonce}-${++lanScanSeq}`
}

function dispatchLanScanResult(id: string, payload: unknown): void {
  lanScanCallbacks.get(id)?.(payload)
}

function registerLanScanDispatcher(): void {
  const w = window as unknown as Record<string, unknown>
  if (typeof w[LAN_SCAN_CALLBACK_NAME] !== 'function') {
    w[LAN_SCAN_CALLBACK_NAME] = dispatchLanScanResult
  }
}

/**
 * 这台宿主能不能做局域网扫描。
 *
 * 网页端不能（浏览器发不出裸 TCP、也读不到网卡），所以入口还在但置灰；
 * 老壳没有 lanScan 能力位时，有方法就算能。
 */
export function supportsLanScan(): boolean {
  const native = getNative()
  if (!native) return false
  const flag = native.getCapabilities?.().lanScan
  if (flag !== undefined) return flag === true
  return typeof native.scanLanDevices === 'function' || typeof native.scanLanDevicesAsync === 'function'
}

function normalizeInterfaces(raw: unknown): LanInterface[] {
  let value = raw
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value)
    } catch {
      return []
    }
  }
  // 安卓早期形态是 {"interfaces":[...]}；现在三端都直接给数组，两种都认。
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    const wrapped = (value as { interfaces?: unknown }).interfaces
    if (Array.isArray(wrapped)) value = wrapped
  }
  if (!Array.isArray(value)) return []
  return value.filter((item): item is LanInterface =>
    !!item && typeof item === 'object' && typeof (item as LanInterface).cidr === 'string')
}

/** 列本机可扫描的网卡；宿主不支持或读不到时返回空数组。 */
export async function listLanInterfaces(): Promise<LanInterface[]> {
  const native = getNative()
  if (!native?.listLanInterfaces) return []
  try {
    return normalizeInterfaces(await native.listLanInterfaces())
  } catch {
    return []
  }
}

/**
 * 把宿主交回的扫描结果解开。
 *
 * 安卓走 {"ok":true,"result":{...}} 信封（失败时 ok:false + error）；桌面与鸿蒙
 * 直接给结果对象（失败时 Promise 自己 reject）。三种都认。
 */
function unwrapScanResult(payload: unknown): LanScanResult {
  let value = payload
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value)
    } catch {
      throw new Error(i18n.global.t('nativeBridge.scanResultMalformed'))
    }
  }
  if (!value || typeof value !== 'object') throw new Error(i18n.global.t('nativeBridge.scanResultMalformed'))
  const obj = value as { ok?: boolean; error?: string; result?: unknown }
  if (obj.ok === false) throw new Error(obj.error || i18n.global.t('nativeBridge.scanFailed'))
  const inner = obj.ok === true && obj.result ? obj.result : obj
  const result = inner as LanScanResult
  if (!Array.isArray(result.devices)) throw new Error(i18n.global.t('nativeBridge.scanResultMalformed'))
  return result
}

/** 扫一个网段（空串 = 宿主自动选中的那张网卡）。 */
export function scanLanDevices(cidr: string): Promise<LanScanResult> {
  return new Promise<LanScanResult>((resolve, reject) => {
    const native = getNative()
    if (!native) {
      reject(new Error(i18n.global.t('nativeBridge.scanUnsupported')))
      return
    }
    if (typeof native.scanLanDevices === 'function') {
      let result: unknown
      try {
        result = native.scanLanDevices(cidr)
      } catch (e) {
        reject(e instanceof Error ? e : new Error(String(e)))
        return
      }
      if (result && typeof (result as Promise<unknown>).then === 'function') {
        ;(result as Promise<unknown>)
          .then((value) => {
            try {
              resolve(unwrapScanResult(value))
            } catch (e) {
              reject(e instanceof Error ? e : new Error(String(e)))
            }
          })
          .catch((e) => reject(e instanceof Error ? e : new Error(String(e))))
        return
      }
      try {
        resolve(unwrapScanResult(result))
      } catch (e) {
        reject(e instanceof Error ? e : new Error(String(e)))
      }
      return
    }
    if (typeof native.scanLanDevicesAsync === 'function') {
      const reqId = nextLanScanID()
      let settled = false
      registerLanScanDispatcher()
      const done = (payload: unknown) => {
        if (settled) return
        settled = true
        clearTimeout(timer)
        lanScanCallbacks.delete(reqId)
        try {
          resolve(unwrapScanResult(payload))
        } catch (e) {
          reject(e instanceof Error ? e : new Error(String(e)))
        }
      }
      lanScanCallbacks.set(reqId, done)
      const timer = setTimeout(() => {
        if (settled) return
        settled = true
        lanScanCallbacks.delete(reqId)
        reject(new Error(i18n.global.t('nativeBridge.scanTimeout')))
      }, LAN_SCAN_TIMEOUT_MS)
      try {
        native.scanLanDevicesAsync(cidr, reqId)
      } catch (e) {
        settled = true
        clearTimeout(timer)
        lanScanCallbacks.delete(reqId)
        reject(e instanceof Error ? e : new Error(String(e)))
      }
      return
    }
    reject(new Error(i18n.global.t('nativeBridge.scanUnsupported')))
  })
}

// ── 连接管理：把本机登记为设备 ──────────────────────────────────────
//
// 桌面端是 Promise 形态；安卓的 @JavascriptInterface 只能同步返回，所以它给
// JSON 字符串（配对成功 {"ok":true,"deviceId":"…"}、失败 {"ok":false,"error":"…"}）。
// 这里统一成同一套 Promise 接口，面板不关心宿主是哪一个。

/** 这台宿主能不能把本机登记为一个设备。网页端不能。 */
export function supportsDevicePairing(): boolean {
  const native = getNative()
  return !!native && (typeof native.devicePair === 'function' || typeof native.devicePairAsync === 'function')
}

/** 把宿主同步返回的 JSON 字符串 / 对象解开；已经是对象就原样返回。 */
function unwrapNativeJSON(value: unknown): unknown {
  if (typeof value !== 'string') return value
  try {
    return JSON.parse(value)
  } catch {
    return null
  }
}

/** 配对完成的全局回调名（安卓的异步形态用）。 */
const DEVICE_PAIR_CALLBACK_NAME = '__clawbenchDevicePairResult'

let devicePairSeq = 0
const devicePairCallbacks = new Map<string, (payload: unknown) => void>()

function nextDevicePairID(): string {
  const nonce = typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function'
    ? crypto.randomUUID()
    : `${Date.now()}-${Math.random().toString(36).slice(2)}`
  return `dp${nonce}-${++devicePairSeq}`
}

function dispatchDevicePairResult(id: string, payload: unknown): void {
  devicePairCallbacks.get(id)?.(payload)
}

function registerDevicePairDispatcher(): void {
  const w = window as unknown as Record<string, unknown>
  if (typeof w[DEVICE_PAIR_CALLBACK_NAME] !== 'function') {
    w[DEVICE_PAIR_CALLBACK_NAME] = dispatchDevicePairResult
  }
}

/** 用一次性配对码把本机登记为设备，返回稳定的设备 ID。 */
export async function pairNativeDevice(code: string, name: string): Promise<{ deviceId: string }> {
  const native = getNative()
  if (!native) throw new Error(i18n.global.t('nativeBridge.devicePairUnsupported'))
  let raw: unknown
  if (typeof native.devicePair === 'function') {
    raw = await native.devicePair(code, name)
  } else if (typeof native.devicePairAsync === 'function') {
    // 安卓的异步形态：配对是网络往返（最多 20 秒），不能在 JavaBridge 线程上等。
    raw = await new Promise<unknown>((resolve, reject) => {
      const reqId = nextDevicePairID()
      let settled = false
      registerDevicePairDispatcher()
      const timer = setTimeout(() => {
        if (settled) return
        settled = true
        devicePairCallbacks.delete(reqId)
        reject(new Error(i18n.global.t('nativeBridge.pairFailed')))
      }, 60000)
      devicePairCallbacks.set(reqId, (payload) => {
        if (settled) return
        settled = true
        clearTimeout(timer)
        devicePairCallbacks.delete(reqId)
        resolve(payload)
      })
      try {
        native.devicePairAsync!(code, name, reqId)
      } catch (e) {
        settled = true
        clearTimeout(timer)
        devicePairCallbacks.delete(reqId)
        reject(e instanceof Error ? e : new Error(String(e)))
      }
    })
  } else {
    throw new Error(i18n.global.t('nativeBridge.devicePairUnsupported'))
  }
  const parsed = unwrapNativeJSON(raw) as { ok?: boolean; deviceId?: string; error?: string } | null
  if (!parsed || typeof parsed !== 'object' || !parsed.deviceId) {
    throw new Error(parsed && typeof parsed.error === 'string' ? parsed.error : i18n.global.t('nativeBridge.pairFailed'))
  }
  if (parsed.ok === false) {
    throw new Error(parsed.error || i18n.global.t('nativeBridge.pairFailed'))
  }
  return { deviceId: parsed.deviceId }
}

/** 本机的设备配对状态；未配对返回 null。 */
export async function nativeDeviceStatus(): Promise<{ deviceId: string; connected: boolean } | null> {
  const native = getNative()
  if (!native?.deviceStatus) return null
  const raw = await native.deviceStatus()
  const parsed = unwrapNativeJSON(raw) as { deviceId?: string; connected?: boolean } | null
  if (!parsed || typeof parsed !== 'object' || typeof parsed.deviceId !== 'string' || !parsed.deviceId) {
    return null
  }
  return { deviceId: parsed.deviceId, connected: parsed.connected === true }
}

/** 解除本机配对（服务端那条设备记录仍需在 ClawBench 里撤销）。 */
export async function unpairNativeDevice(): Promise<void> {
  const native = getNative()
  if (!native?.deviceUnpair) return
  await native.deviceUnpair()
}

/** 重新连接设备命令通道（桌面端在服务器地址变化后需要）。 */
export async function reconnectNativeDevice(): Promise<void> {
  const native = getNative()
  if (!native?.deviceReconnect) return
  await native.deviceReconnect()
}
