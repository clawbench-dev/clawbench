/**
 * Native-surface label tables for the Electron main process.
 *
 * The desktop shell renders several strings OUTSIDE the web page — the
 * version-gate dialogs and the first-run login page — where the web app's
 * vue-i18n bundle is not reachable. They follow the language the user picked in
 * the web UI (mirrored into `store.language` by the `native:set-language`
 * bridge), falling back to the OS locale on first run, exactly like
 * `contextMenuLabels` already does for the right-click menu.
 *
 * Every resolver here is a PURE function of a raw locale string, so the wording
 * is unit-testable without booting Electron. `resolveNativeLanguage()` is the
 * one impure helper; it only reads the store.
 *
 * 主进程原生界面(版本门控对话框、首启登录页)的文案表。这些界面渲染在网页
 * 之外,取不到 web 端的 vue-i18n bundle,因此跟随用户在网页里选择的语言
 * (经 `native:set-language` 桥镜像进 `store.language`),首启回退系统语言——
 * 与右键菜单的 `contextMenuLabels` 同一套规则。解析函数都是 locale 字符串的
 * 纯函数,便于单测;仅 `resolveNativeLanguage()` 读 store。
 */
import { app } from 'electron'
import { getStore } from './store'
import type { CloseDialogLabels } from './closePolicy'

/** A resolved native language. Only the two locales the shell ships. */
export type NativeLanguage = 'zh' | 'en'

/**
 * Normalize a raw locale (e.g. `zh-CN`, `en_US`, `de`) to one of the two
 * shipped languages. Any `zh*` maps to Chinese; everything else — including an
 * empty string — falls back to English.
 */
export function normalizeNativeLanguage(locale: string): NativeLanguage {
  return locale.toLowerCase().startsWith('zh') ? 'zh' : 'en'
}

/**
 * The language the native surfaces should render in: the web UI's choice when
 * it has reported one, otherwise the OS locale.
 */
export function resolveNativeLanguage(): NativeLanguage {
  const stored = getStore().get('language')
  if (stored) return normalizeNativeLanguage(stored)
  return normalizeNativeLanguage(app.getLocale())
}

/** Labels for the version-gate dialogs in `versionGate.ts`. */
export interface VersionGateLabels {
  ok: string
  downloadFailedTitle: string
  downloadFailedMessage: string
  restartNow: string
  later: string
  versionReadyTitle: string
  /** `{version}` is the version that was installed. */
  versionReadyMessage: string
  versionReadyDetail: string
  restartFailedTitle: string
  restartFailedMessage: string
  /**
   * Shown instead of installing when this client ships its own server: replacing
   * it with the thin package would remove the server it carries.
   */
  integratedUpdateTitle: string
  integratedUpdateMessage: string
  /** Shown when a release has no integrated package for this platform. */
  integratedPackageMissing: string
}

/**
 * Resolve the version-gate dialog strings from a raw locale string.
 * Any locale starting with `zh` maps to Chinese; everything else to English.
 */
export function versionGateLabels(locale: string): VersionGateLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      ok: '确定',
      downloadFailedTitle: '下载失败',
      downloadFailedMessage: '下载或安装该版本失败，当前版本不受影响。',
      restartNow: '立即重启',
      later: '稍后',
      versionReadyTitle: '版本已就绪',
      versionReadyMessage: 'ClawBench 桌面版 {version} 已安装。',
      versionReadyDetail: '重启后生效。选择“稍后”也可在下次启动时自动使用该版本。',
      restartFailedTitle: '重启失败',
      restartFailedMessage: '无法启动该版本，请手动重启应用。',
      integratedUpdateTitle: '请安装新版整合包',
      integratedUpdateMessage: '当前客户端自带服务端，不能只替换客户端。请下载新版的整合包重新安装，客户端和服务端会一起更新。',
      integratedPackageMissing: '这个版本没有对应的整合包，无法在应用内升级。',
    }
  }
  return {
    ok: 'OK',
    downloadFailedTitle: 'Download Failed',
    downloadFailedMessage: 'Failed to download or install this version. Your current version is unaffected.',
    restartNow: 'Restart Now',
    later: 'Later',
    versionReadyTitle: 'Version Ready',
    versionReadyMessage: 'ClawBench Desktop {version} is installed.',
    versionReadyDetail: 'It takes effect after a restart. Choosing “Later” also picks it up automatically on the next launch.',
    restartFailedTitle: 'Restart Failed',
    restartFailedMessage: 'Could not launch this version. Please restart the app manually.',
    integratedUpdateTitle: 'Install the new package',
    integratedUpdateMessage: 'This client ships with its own server, so the client alone cannot be replaced. Download the new integrated package and reinstall: client and server then update together.',
    integratedPackageMissing: 'This release has no integrated package for your platform, so it cannot be installed from inside the app.',
  }
}

/** Labels for the TLS certificate prompt in `certificate.ts`. */
export interface CertificateLabels {
  title: string
  message: string
  /** The affirmative button: trust the certificate and continue. */
  trust: string
  /** The negative button: abandon the connection. */
  cancel: string
}

/**
 * Resolve the certificate-prompt strings from a raw locale string.
 *
 * Wording mirrors Android's `conn_ssl_title` / `conn_ssl_message` /
 * `conn_ssl_positive` / `conn_ssl_negative` so both platforms read identically.
 */
export function certificateLabels(locale: string): CertificateLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      title: 'SSL 证书验证失败',
      message: '服务器使用了自签名证书，连接可能不安全。\n\n仅当您信任该服务器时才继续。',
      trust: '信任并继续',
      cancel: '取消连接',
    }
  }
  return {
    title: 'SSL certificate verification failed',
    message: 'The server uses a self-signed certificate, the connection may not be secure.\n\nOnly continue if you trust this server.',
    trust: 'Trust and continue',
    cancel: 'Cancel connection',
  }
}

/** Labels for the "leave the page?" prompt raised by `will-prevent-unload`. */
export interface UnloadGuardLabels {
  title: string
  message: string
  detail: string
  /** The affirmative button: drop the guard and let the unload happen. */
  leave: string
  /** The negative button: stay on the page. */
  stay: string
}

/**
 * Resolve the unload-guard prompt's strings from a raw locale string.
 *
 * The wording is meeting-specific because the meeting guard is the only
 * renderer code that cancels `beforeunload` today; a second canceller would
 * need its own key rather than reusing this one.
 */
export function unloadGuardLabels(locale: string): UnloadGuardLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      title: '会议正在进行',
      message: '离开当前页面会立即结束会议。',
      detail: '观众会看到「会议已结束」，正在录制的最后一段与本次纪要也不会保留。',
      leave: '结束会议并离开',
      stay: '留在会议中',
    }
  }
  return {
    title: 'Meeting in progress',
    message: 'Leaving this page ends the meeting immediately.',
    detail: 'Viewers are told the meeting has ended, and the last recording segment and this meeting’s minutes are lost.',
    leave: 'End meeting and leave',
    stay: 'Stay in meeting',
  }
}

/** Labels for the built-in server surfaces (name in the server list, failures). */
export interface EmbeddedServerLabels {
  /** Display name of the embedded server in the server switcher. */
  name: string
  startFailedTitle: string
  startFailedMessage: string
  /** `{url}` is the address the app tried to open. */
  stoppedMessage: string
  stoppedTitle: string
}

/**
 * Labels for the "integrated" desktop build's own server.
 *
 * These render outside the web page (a native dialog and the native server
 * switcher), so they cannot come from vue-i18n — same rule as the other tables
 * here. The name is also stored on the server entry on first run, which is why
 * it lives here rather than in the caller.
 */
export function embeddedServerLabels(locale: string): EmbeddedServerLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      name: '本机',
      startFailedTitle: '本机服务启动失败',
      startFailedMessage: 'ClawBench 自带的本机服务没能启动。',
      stoppedTitle: '本机服务已停止',
      stoppedMessage: '本机服务（{url}）没有响应。',
    }
  }
  return {
    name: 'This device',
    startFailedTitle: 'Built-in server failed to start',
    startFailedMessage: 'The ClawBench server bundled with this app could not be started.',
    stoppedTitle: 'Built-in server stopped',
    stoppedMessage: 'The built-in server at {url} stopped responding.',
  }
}

/**
 * Labels for the "what should closing do?" dialog in `closeFlow.ts`.
 *
 * Wording follows the usual Windows pattern (minimise to tray / quit / cancel):
 * the tray path is named as "minimise to tray" because that is what the user
 * sees happen — the window disappears from the screen and the icon stays in the
 * notification area.
 */
export function closeDialogLabels(locale: string): CloseDialogLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      title: '关闭 ClawBench',
      message: '关闭窗口后要怎么做？',
      detail: '「最小化到托盘」会让 ClawBench 继续在后台运行，正在执行的任务不会中断；之后可以从任务栏右下角的托盘图标重新打开。直接退出时，本机服务仍会在后台运行，手机和其他设备还能继续连接。',
      tray: '最小化到托盘',
      exit: '退出程序',
      exitStop: '退出并停止本机服务',
      cancel: '取消',
      remember: '记住我的选择（可在设置中修改）',
      trayUnavailable: '无法创建托盘图标，窗口已保持打开。',
      ok: '知道了',
    }
  }
  return {
    title: 'Close ClawBench',
    message: 'What should closing the window do?',
    detail: '“Minimize to tray” keeps ClawBench running in the background, so nothing that is still running is interrupted. Reopen it from the tray icon at the bottom-right of the taskbar. If you quit, the built-in server keeps running so phones and other devices stay connected.',
    tray: 'Minimize to tray',
    exit: 'Quit the app',
    exitStop: 'Quit and stop the built-in server',
    cancel: 'Cancel',
    remember: 'Remember my choice (change it in Settings)',
    trayUnavailable: 'Could not create a tray icon, so the window was left open.',
    ok: 'OK',
  }
}

export interface FloatingCapsuleLabels {
  /**
   * Counter words. The number is rendered as a separate node (unlike Android's
   * `%1$d` strings) because the capsule bolds it independently.
   */
  running: string
  pending: string
  unread: string
  /** Shown when all three counters are zero. */
  idle: string
  openMain: string
  hideMain: string
  showFloating: string
  disableFloating: string
  resetPosition: string
  hide: string
  hideFloating: string
  quit: string
  /** Tray action that stops the bundled server without quitting the app. */
  stopServer: string
  /** Tooltip on the capsule body — the desktop stand-in for a long-press hint. */
  hint: string
}

/**
 * Resolve the floating status capsule's strings from a raw locale string.
 *
 * The three counter words follow Android's `floating_stat_running` /
 * `floating_stat_pending` / `floating_stat_unread` (Running / Pending / Unread,
 * 执行中 / 等你处理 / 未读) so both platforms label the same thing the same way.
 */
export function floatingCapsuleLabels(locale: string): FloatingCapsuleLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      running: '执行中',
      pending: '等你处理',
      unread: '未读',
      idle: '空闲',
      openMain: '打开主界面',
      hideMain: '隐藏主界面',
      showFloating: '显示悬浮窗',
      hideFloating: '隐藏悬浮窗',
      disableFloating: '关闭悬浮窗功能',
      resetPosition: '重置位置',
      hide: '隐藏悬浮窗',
      quit: '退出 ClawBench',
      stopServer: '停止本机服务',
      hint: '点击显示/隐藏主界面，右键更多操作',
    }
  }
  return {
    running: 'Running',
    pending: 'Pending',
    unread: 'Unread',
    idle: 'Idle',
    openMain: 'Open main window',
    hideMain: 'Hide main window',
    showFloating: 'Show floating window',
    hideFloating: 'Hide floating window',
    disableFloating: 'Turn off floating window',
    resetPosition: 'Reset position',
    hide: 'Hide floating window',
    quit: 'Quit ClawBench',
    stopServer: 'Stop the built-in server',
    hint: 'Click to show or hide the window, right-click for more',
  }
}

/**
 * Labels for the screenshot overlay and the pinned-image menu.
 *
 * The overlay is a standalone document rendered outside the web page, so it
 * gets its strings from here like the annotation overlay's toolbar does. The
 * keys double as the tool names shown in the toolbar's tooltips.
 */
export interface ScreenshotLabels {
  hint: string
  select: string
  rect: string
  ellipse: string
  arrow: string
  pen: string
  text: string
  number: string
  mosaic: string
  undo: string
  /** Label for the brush-width control and the wheel HUD. */
  brushSize: string
  /** Label shown instead of brushSize while the text tool is active. */
  fontSize: string
  copy: string
  save: string
  pin: string
  cancel: string
  copyFailed: string
  saveFailed: string
  pinFailed: string
  /** Toast shown after the eyedropper's colour value is copied. */
  colorCopied: string
  /** One-line key hint under the eyedropper's value. */
  colorHint: string
  nothingSelected: string
  permissionTitle: string
  permissionMac: string
  permissionLinux: string
  permissionGeneric: string
  openSettings: string
  ok: string
  pinCopy: string
  pinSave: string
  pinClose: string
  hotkeyTakenTitle: string
  hotkeyTakenMessage: string
  hotkeyInvalid: string
  /** Hint while the pointer is picking a window / a control inside it. */
  pickWindowHint: string
  pickElementHint: string
  /** Toolbar button that (re)starts element picking inside the picked window. */
  pickElement: string
  /** No window under the pointer (the desktop itself). */
  pickNothing: string
}

/** Resolve the screenshot strings from a raw locale string. */
export function screenshotLabels(locale: string): ScreenshotLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      hint: '拖动选择区域 · Enter 复制 · Esc 取消',
      select: '选择',
      rect: '矩形',
      ellipse: '椭圆',
      arrow: '箭头',
      pen: '画笔',
      text: '文字',
      number: '编号',
      mosaic: '马赛克',
      undo: '撤销',
      brushSize: '粗细',
      fontSize: '字号',
      copy: '复制',
      save: '保存',
      pin: '贴图',
      cancel: '取消',
      copyFailed: '复制失败',
      saveFailed: '保存失败',
      pinFailed: '贴图失败',
      colorCopied: '已复制颜色',
      colorHint: 'Shift 切换格式 · C 复制',
      nothingSelected: '请先框选区域',
      permissionTitle: '无法截屏',
      permissionMac: 'ClawBench 需要「屏幕录制」权限才能截屏。请在 系统设置 → 隐私与安全性 → 屏幕录制 中勾选 ClawBench，然后重试。',
      permissionLinux: '当前桌面环境不允许直接截屏（Wayland 需要系统授权）。请改用系统截图工具，或切换到 X11 会话。',
      permissionGeneric: '截屏失败，请检查系统的屏幕录制权限后重试。',
      openSettings: '打开系统设置',
      ok: '知道了',
      pinCopy: '复制',
      pinSave: '另存为…',
      pinClose: '关闭',
      hotkeyTakenTitle: '快捷键不可用',
      hotkeyTakenMessage: '这个组合已被其他程序占用，请换一个。',
      hotkeyInvalid: '这个快捷键无法使用，请换一个。',
      pickWindowHint: '移到窗口上单击选中 · Tab 选控件 · Esc 取消',
      pickElementHint: '单击选中控件 · Tab 换窗口 · Esc 取消',
      pickElement: '选控件',
      pickNothing: '这里没有窗口',
    }
  }
  return {
    hint: 'Drag to select · Enter to copy · Esc to cancel',
    select: 'Select',
    rect: 'Rectangle',
    ellipse: 'Ellipse',
    arrow: 'Arrow',
    pen: 'Pen',
    text: 'Text',
    number: 'Number',
    mosaic: 'Mosaic',
    undo: 'Undo',
    brushSize: 'Size',
    fontSize: 'Font size',
    copy: 'Copy',
    save: 'Save',
    pin: 'Pin',
    cancel: 'Cancel',
    copyFailed: 'Could not copy',
    saveFailed: 'Could not save',
    pinFailed: 'Could not pin',
    colorCopied: 'Colour copied',
    colorHint: 'Shift: format · C: copy',
    nothingSelected: 'Select an area first',
    permissionTitle: 'Cannot capture the screen',
    permissionMac: 'ClawBench needs Screen Recording permission to take screenshots. Enable ClawBench under System Settings → Privacy & Security → Screen Recording, then try again.',
    permissionLinux: 'This desktop does not allow direct screen capture (Wayland requires system approval). Use the system screenshot tool, or switch to an X11 session.',
    permissionGeneric: 'Screen capture failed. Check the system screen-recording permission and try again.',
    openSettings: 'Open System Settings',
    ok: 'OK',
    pinCopy: 'Copy',
    pinSave: 'Save As…',
    pinClose: 'Close',
    hotkeyTakenTitle: 'Shortcut unavailable',
    hotkeyTakenMessage: 'Another program already uses this combination. Choose another.',
    hotkeyInvalid: 'This shortcut cannot be used. Choose another.',
    pickWindowHint: 'Click a window to select it · Tab for controls · Esc to cancel',
    pickElementHint: 'Click a control to select it · Tab for another window · Esc to cancel',
    pickElement: 'Pick controls',
    pickNothing: 'No window here',
  }
}

/**
 * Labels for the cross-application dictation pill.
 *
 * The pill is a standalone document rendered outside the web page (and over
 * another application's window), so its strings come from here like the
 * annotation overlay's toolbar does.
 */
export interface CrossAppVoiceLabels {
  /** Recording in progress. */
  recording: string
  /** Recognition running after the user stopped the take. */
  transcribing: string
  /** Hint under the status while recording. */
  stopHint: string
}

export function crossAppVoiceLabels(locale: string): CrossAppVoiceLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      recording: '正在听写',
      transcribing: '识别中…',
      stopHint: '再按一次结束',
    }
  }
  return {
    recording: 'Dictating',
    transcribing: 'Transcribing…',
    stopHint: 'Press again to finish',
  }
}

/** Labels for the LAN scan (`lanScan.ts`). */
export interface LanScanLabels {
  noInterface: string
  /** `{cidr}` is the subnet the caller passed. */
  invalidSubnet: string
  /** `{cidr}` is the subnet the caller passed. */
  foreignSubnet: string
  busy: string
}

export function lanScanLabels(locale: string): LanScanLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      noInterface: '这台设备上没有可扫描的网卡',
      invalidSubnet: '网段格式不对（要写成 192.168.1.0/24 这样）：{cidr}',
      foreignSubnet: '网段 {cidr} 不是这台设备的网卡网段',
      busy: '已有局域网扫描正在进行，请稍后再试',
    }
  }
  return {
    noInterface: 'No scannable network interface on this device',
    invalidSubnet: 'Invalid subnet (expected something like 192.168.1.0/24): {cidr}',
    foreignSubnet: 'Subnet {cidr} is not one of this device\'s interface subnets',
    busy: 'A LAN scan is already running, try again later',
  }
}

/** Labels for the connection-manager device channel (`deviceChannel.ts`). */
export interface DeviceChannelLabels {
  pairRejected: string
  pairRateLimited: string
  pairServerError: string
}

export function deviceChannelLabels(locale: string): DeviceChannelLabels {
  if (normalizeNativeLanguage(locale) === 'zh') {
    return {
      pairRejected: '配对码无效或已过期',
      pairRateLimited: '配对尝试过于频繁，请稍后再试',
      pairServerError: '服务端暂时无法处理配对，请稍后再试',
    }
  }
  return {
    pairRejected: 'The pairing code is invalid or has expired',
    pairRateLimited: 'Too many pairing attempts; try again later',
    pairServerError: 'The server could not process the pairing right now; try again later',
  }
}
