import { reactive, ref } from 'vue'
import { apiGet, apiPatch, apiPost } from '@/utils/api'
import i18n, { STORAGE_KEY as LOCALE_KEY, setLocaleCookie } from '@/i18n'
import { useAgents } from '@/composables/useAgents'
import { getNative } from '@/utils/clawbenchNative'
import { syncServerLanguage, hasStoredLocaleChoice } from '@/utils/serverLanguage'
import { resolveThemeId, applyThemeAttributes, onSystemColorSchemeChange } from '@/utils/themeMeta'
import { applyFontConfig } from '@/utils/fontConfig'
import { resolveUIScale, computeAutoUIScale, currentScreenShortEdge, applyUIScale, readAppliedUIScale } from '@/utils/uiScale'
import { applyContentFontScales } from '@/utils/contentFontScale'
import { setLayoutScopeMode } from '@/utils/panelState'
import { setDefaultBlockWrap } from '@/utils/blockWrapPref'
import { applyServerLimits } from '@/stores/app.ts'
import { SETTINGS_KEY_PREFIX } from '@/utils/settingsStorage'
import { storageGet, storageSet } from '@/utils/safeStorage'
import { refreshServerFeatures, syncFeatureConfig } from '@/composables/useFeatureFlags'
import { useTerminalStatus } from '@/composables/useTerminalStatus'
import { useToast } from '@/composables/useToast'

const LOCAL_PREFIX = SETTINGS_KEY_PREFIX

// Guards the startup reconcile below. The locale side-effect clears it by
// syncing immediately, and the flag also stops a PATCH → loadConfig → PATCH
// loop (patchConfig re-reads the whole config).
let serverLanguageSynced = false

/**
 * Listen for the native host changing the floating-window flag on its own.
 *
 * The desktop tray menu and the capsule's context menu can both turn the
 * feature off; the web app only ever writes. Without this the settings switch
 * keeps showing "on" after the tray turned it off, and the next `loadConfig`
 * would push `true` straight back — resurrecting a capsule the user just
 * dismissed.
 *
 * Registered once, at module scope, because the event is dispatched on
 * `window` and the composable can be instantiated more than once.
 */
let floatingEnabledListenerReady = false
function ensureFloatingEnabledListener() {
  if (floatingEnabledListenerReady) return
  floatingEnabledListenerReady = true
  window.addEventListener('clawbench-floating-enabled-changed', ((e: CustomEvent) => {
    const enabled = e.detail
    if (typeof enabled !== 'boolean') return
    if (localConfig.floatingStatusWindow === enabled) return
    setLocalConfig('floatingStatusWindow', enabled)
  }) as EventListener)
}

/**
 * Listen for the close behaviour being remembered in the native dialog.
 *
 * The dialog's "remember my choice" writes the native store directly, so the
 * settings row would otherwise keep showing the previous option until a reload.
 * Registered once, like the floating-window listener above.
 */
/** One warning per page load when the shell could not register the hotkey. */
let screenshotHotkeyWarned = false

let closeActionListenerReady = false
function ensureCloseActionListener() {
  if (closeActionListenerReady) return
  closeActionListenerReady = true
  window.addEventListener('clawbench-close-action-changed', ((e: CustomEvent) => {
    const action = e.detail
    if (typeof action !== 'string') return
    if (localConfig.closeAction === action) return
    setLocalConfig('closeAction', action)
  }) as EventListener)
}

/** One-time migration: copy legacy localStorage keys to new prefixed keys. */
function migrateLegacyKeys() {
  const migrations: Record<string, { key: string; format: 'raw' | 'json' }> = {
    theme: { key: 'theme', format: 'raw' },
    locale: { key: LOCALE_KEY, format: 'raw' },
    autoSpeech: { key: 'clawbench-auto-speech', format: 'raw' },
    showHidden: { key: 'clawbenchShowHidden', format: 'json' },
    wordWrap: { key: 'clawbench-word-wrap', format: 'raw' },
    lineNumbers: { key: 'clawbench-line-numbers', format: 'raw' },
    stickyScroll: { key: 'clawbench-sticky-scroll', format: 'raw' },
    fileView: { key: 'clawbench-file-view', format: 'raw' },
    filePreviewMode: { key: 'clawbench-file-preview-mode', format: 'raw' },
    terminalFontSize: { key: 'clawbench-terminal-font-size', format: 'raw' },
    // Renamed from browserNotification: the switch is about system notifications
    // from the desktop shell / this browser, and "browser" misdescribed the
    // Electron case (where the notification comes from the main process). The
    // old prefixed key is the legacy source here, so an existing choice carries
    // over instead of silently resetting to the default.
    desktopNotification: { key: LOCAL_PREFIX + 'browserNotification', format: 'json' },
  }
  for (const [settingsKey, legacy] of Object.entries(migrations)) {
    const newKey = LOCAL_PREFIX + settingsKey
    // Only migrate if new key doesn't exist yet but legacy key does.
    // storageGet returns null when localStorage is missing/blocked, which also
    // skips the migration — the module loads fine and nothing is copied.
    if (storageGet(newKey) !== null) continue
    const value = storageGet(legacy.key)
    if (value === null) continue
    if (legacy.format === 'json') {
      storageSet(newKey, value) // already JSON
    } else {
      // Convert raw string to JSON for consistency
      const bool = value === 'true' || value === 'false'
      const num = Number(value)
      const parsed = bool ? value === 'true' : (!isNaN(num) && value !== '' ? num : value)
      storageSet(newKey, JSON.stringify(parsed))
    }
  }
}
// Run migration on module load
migrateLegacyKeys()

/**
 * Mapping from settings key → legacy localStorage key + write format.
 * Each entry tells setLocalConfig() how to also write to the key that
 * the actual feature reads from, so changes take effect immediately.
 */
const legacyKeys: Record<string, {
  key: string                    // legacy localStorage key
  format: 'raw' | 'json'        // raw = string value, json = JSON.stringify
  // eslint-disable-next-line @typescript-eslint/no-explicit-any -- contravariant: specific sideEffect types (string, boolean, number) must be assignable
  sideEffect?: (value: any) => void  // runtime side-effect for immediate effect
}> = {
  theme: {
    key: 'theme',
    format: 'raw',
    sideEffect(value: string) {
      const resolved = resolveThemeId(value)
      applyThemeAttributes(resolved)
      // Notify App.vue to sync its `theme` ref (used by provide/inject for chat rendering)
      window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: resolved }))
    },
  },
  locale: {
    key: LOCALE_KEY,  // 'clawbench-locale'
    format: 'raw',
    sideEffect(value: string) {
      // eslint-disable-next-line @typescript-eslint/no-explicit-any -- vue-i18n locale type mismatch
      i18n.global.locale.value = value as any
      setLocaleCookie(value)
      // Persist to native prefs so native UI (splash, login page) follows the
      // in-app language even before the locale cookie is readable on cold start.
      getNative()?.setLanguage?.(value)
      // Keep the server's copy in step so background-persisted text (the
      // auto-continue message) is written in the user's language.
      serverLanguageSynced = true
      void syncServerLanguage(value)
    },
  },
  autoSpeech: {
    key: 'clawbench-auto-speech',
    format: 'raw',
    sideEffect(value: boolean) {
      // Notify useAutoSpeech singleton to sync its `enabled` ref
      window.dispatchEvent(new CustomEvent('clawbench-autospeech-change', { detail: value }))
    },
  },
  showHidden: {
    key: 'clawbenchShowHidden',
    format: 'json',
    sideEffect(value: boolean) {
      // Notify App.vue to sync its `showHidden` ref
      window.dispatchEvent(new CustomEvent('clawbench-showhidden-change', { detail: value }))
    },
  },
  wordWrap: {
    key: 'clawbench-word-wrap',
    format: 'raw',
  },
  lineNumbers: {
    key: 'clawbench-line-numbers',
    format: 'raw',
  },
  stickyScroll: {
    key: 'clawbench-sticky-scroll',
    format: 'raw',
  },
  fileView: {
    key: 'clawbench-file-view',
    format: 'raw',
  },
  filePreviewMode: {
    key: 'clawbench-file-preview-mode',
    format: 'raw',
  },
  layoutMemory: {
    // No legacy key: this setting is new. The side effect is the whole point —
    // it switches every layout entry's storage location and bumps the epoch the
    // layout composables watch, so the change is live rather than
    // next-reload-only.
    key: '',
    format: 'raw',
    sideEffect(value) {
      setLayoutScopeMode(value === 'project' ? 'project' : 'global')
    },
  },
  tableWrap: {
    // No legacy key: this setting is new. The side effect re-applies the mode to
    // tables already on screen — static block caching means a re-render is not
    // guaranteed, so without it the switch would look like it did nothing.
    key: '',
    format: 'raw',
    sideEffect(value) {
      setDefaultBlockWrap(value === true)
    },
  },
  terminalFontSize: {
    key: 'clawbench-terminal-font-size',
    format: 'raw',
  },
  terminalTheme: {
    key: '',
    format: 'raw',
  },
  androidLogCapture: {
    key: '',
    format: 'raw',
  },
  swipeSession: {
    key: '',
    format: 'raw',
  },
  preventScreenLock: {
    key: '',
    format: 'raw',
  },
  floatingStatusWindow: {
    key: '',
    format: 'raw',
    sideEffect(value: boolean) {
      try {
        getNative()?.setFloatingWindowEnabled?.(!!value)
      } catch { /* not in app mode */ }
    },
  },
  /**
   * What the desktop shell's close button does ('ask' | 'tray' | 'exit').
   *
   * Mirrored into the native store rather than kept as a web preference: the
   * dialog that asks belongs to the main process, and it must agree with this
   * row. The read-back in `syncCloseActionToNative` covers the other direction
   * (a choice remembered in the dialog).
   */
  closeAction: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      try {
        getNative()?.setCloseAction?.(value)
      } catch { /* not in app mode */ }
    },
  },
  /**
   * Global screenshot hotkey (desktop shell).
   *
   * The shell owns the actual registration — a global shortcut must be bound in
   * the main process — so this row only writes. `syncScreenshotHotkeyToNative`
   * adopts the shell's value at startup, which also reverts a combination the
   * shell refused (taken by another program) instead of showing a binding that
   * does nothing.
   */
  screenshotHotkey: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      try {
        const pending = getNative()?.setScreenshotHotkey?.(String(value ?? ''))
        if (pending && typeof pending.then === 'function') {
          void pending
            .then((result) => {
              if (!result || result.ok !== false) return
              useToast().show(
                i18n.global.t(
                  result.error === 'invalid'
                    ? 'settings.items.screenshotHotkeyInvalid'
                    : 'settings.items.screenshotHotkeyTaken',
                ),
                { type: 'warning' },
              )
              // The shell kept the previous binding when the new one was
              // refused: show that one instead of the value that did not take.
              void adoptScreenshotHotkeyFromNative()
            })
            .catch(() => { /* older shell without the channel */ })
        }
      } catch { /* not in app mode */ }
    },
  },
  /**
   * Whether the global screenshot hotkey is armed (desktop shell).
   *
   * Off releases the key; there is no other way to start a capture, so the
   * whole feature is effectively off. The native side is the authority: it can
   * refuse to arm a taken combination, and the switch must then fall back to
   * off instead of claiming it works.
   */
  screenshotHotkeyEnabled: {
    key: '',
    format: 'raw',
    sideEffect(value: boolean) {
      try {
        const pending = getNative()?.setScreenshotHotkeyEnabled?.(!!value)
        if (pending && typeof pending.then === 'function') {
          void pending
            .then((result) => {
              if (!result) return
              if (result.fellBack) {
                // The saved combination was taken while the switch was off; the
                // shell armed the default instead and kept the saved binding,
                // so say what is actually bound rather than reset it silently.
                useToast().show(
                  i18n.global.t('settings.items.screenshotHotkeyFallback', {
                    hotkey: result.hotkey || 'F1',
                  }),
                  { type: 'info', icon: 'warning' },
                )
                void adoptScreenshotHotkeyFromNative()
                return
              }
              if (result.ok !== false) return
              useToast().show(
                i18n.global.t(
                  result.error === 'invalid'
                    ? 'settings.items.screenshotHotkeyInvalid'
                    : 'settings.items.screenshotHotkeyTaken',
                ),
                { type: 'warning' },
              )
              // Stay off: the shell could not bind the stored combination.
              // Adopt its real state rather than assuming — it may have kept a
              // working binding and only the switch is off.
              void adoptScreenshotHotkeyFromNative()
            })
            .catch(() => { /* older shell without the channel */ })
        }
      } catch { /* not in app mode */ }
    },
  },
  /**
   * 全局听写（桌面端，Windows）：在别的应用里按录音快捷键也能语音输入。
   *
   * The shell owns the OS-level key, so this row only writes. The refusal case
   * (another program already owns the combination) is surfaced as a toast
   * instead of silently leaving the switch on: the feature looks on but does
   * nothing outside ClawBench, which is the one state a user cannot diagnose.
   */
  crossAppVoice: {
    key: '',
    format: 'raw',
    sideEffect(value: boolean) {
      try {
        const pending = getNative()?.setCrossAppVoiceEnabled?.(!!value)
        if (pending && typeof pending.then === 'function') {
          void pending
            .then((result) => {
              if (!result || result.ok !== false) return
              if (result.error === 'unsupported') {
                useToast().show(
                  i18n.global.t('settings.items.crossAppVoiceUnsupported'),
                  { type: 'warning' },
                )
              }
            })
            .catch(() => { /* older shell without the channel */ })
        }
      } catch { /* not in app mode */ }
    },
  },
  liveUpdate: {
    key: '',
    format: 'raw',
    sideEffect(value: boolean) {
      try {
        const native = getNative()
        native?.setLiveUpdateEnabled?.(!!value)
        // Enabling the chip is only meaningful when the system will actually
        // promote it. If not, guide the user to the Live Updates permission
        // screen (falls back to the app notification settings on ROMs without
        // a promotion-specific screen).
        if (value && native?.canPostPromotedNotifications?.() === false) {
          native.openLiveUpdateSettings?.()
        }
      } catch { /* not in app mode */ }
    },
  },
  sortField: {
    key: '',
    format: 'raw',
    sideEffect(value: string | null) {
      window.dispatchEvent(new CustomEvent('clawbench-sort-change', { detail: { field: value } }))
      // Reset sortDir when sort is cleared
      if (value === null && localConfig.sortDir !== 'asc') {
        localConfig.sortDir = 'asc'
        try { localStorage.setItem(LOCAL_PREFIX + 'sortDir', JSON.stringify('asc')) } catch { /* ignore */ }
        window.dispatchEvent(new CustomEvent('clawbench-sort-change', { detail: { dir: 'asc' } }))
      }
    },
  },
  sortDir: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      window.dispatchEvent(new CustomEvent('clawbench-sort-change', { detail: { dir: value } }))
    },
  },
  uiScale: {
    key: '',
    format: 'raw',
    sideEffect() {
      // The stored value IS the applied factor. Reading localConfig (not the
      // argument) keeps every writer — the slider and the auto-fit button —
      // going through one code path.
      applyEffectiveUIScale()
    },
  },
  // Independent reading sizes for chat bodies / file previews. Both write the
  // same pair of CSS variables, so changing either also re-applies the other
  // and they can never drift apart.
  chatFontSize: {
    key: '',
    format: 'raw',
    sideEffect() {
      applyContentFontScales(localConfig.chatFontSize, localConfig.fileFontSize)
    },
  },
  fileFontSize: {
    key: '',
    format: 'raw',
    sideEffect() {
      applyContentFontScales(localConfig.chatFontSize, localConfig.fileFontSize)
    },
  },
  fontMono: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      applyFontConfig(document, value, localConfig.fontMonoFallback as string | undefined, localConfig.fontUi as string | undefined, localConfig.fontUiFallback as string | undefined)
      // Notify JS font consumers (xterm / CodeMirror / mermaid) to re-apply
      window.dispatchEvent(new CustomEvent('clawbench-font-change', { detail: { fontMono: value } }))
    },
  },
  fontUi: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      applyFontConfig(document, localConfig.fontMono as string | undefined, localConfig.fontMonoFallback as string | undefined, value, localConfig.fontUiFallback as string | undefined)
      window.dispatchEvent(new CustomEvent('clawbench-font-change', { detail: { fontUi: value } }))
    },
  },
  fontMonoFallback: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      applyFontConfig(document, localConfig.fontMono as string | undefined, value, localConfig.fontUi as string | undefined, localConfig.fontUiFallback as string | undefined)
      window.dispatchEvent(new CustomEvent('clawbench-font-change', { detail: { fontMonoFallback: value } }))
    },
  },
  fontUiFallback: {
    key: '',
    format: 'raw',
    sideEffect(value: string) {
      applyFontConfig(document, localConfig.fontMono as string | undefined, localConfig.fontMonoFallback as string | undefined, localConfig.fontUi as string | undefined, value)
      window.dispatchEvent(new CustomEvent('clawbench-font-change', { detail: { fontUiFallback: value } }))
    },
  },
}

/** Read initial value from prefixed key (falls back to legacy key, then default) */
function readLocalValue(settingsKey: string, defaultValue: LocalValue): LocalValue {
  // Try our own prefixed key first (canonical location after migration)
  try {
    const saved = localStorage.getItem(LOCAL_PREFIX + settingsKey)
    if (saved !== null) return JSON.parse(saved)
  } catch { /* ignore */ }
  // Fallback: try legacy key (for values not yet migrated)
  const legacy = legacyKeys[settingsKey]
  if (legacy?.key) {
    try {
      const saved = localStorage.getItem(legacy.key)
      if (saved !== null) {
        if (legacy.format === 'json') {
          return JSON.parse(saved)
        }
        // Raw format: may need type coercion
        if (defaultValue === true || defaultValue === false) {
          return saved === 'true'
        }
        if (typeof defaultValue === 'number') {
          const n = Number(saved)
          if (!isNaN(n)) return n
        }
        return saved
      }
    } catch { /* ignore */ }
  }
  return defaultValue
}

/**
 * Re-exported so callers (and their tests) have one entry point for the
 * settings surface. The implementation lives in `utils/uiScale.ts`, a leaf
 * module, because `useWideScreenLayout` needs it and importing that back from
 * here would break the ~20 components whose tests mock this module by hand.
 */
export { applyUIScale }

/**
 * The UI scale factor actually in effect: the stored value, clamped.
 *
 * The scale is a plain stored setting now. It used to be derived from the
 * screen height on every call (with an "auto scale" switch), which made the UI
 * jump whenever the applier ran; that computation lives in `autoFitUIScale`
 * and only runs when the user asks for it.
 */
export function getEffectiveUIScale(): number {
  return resolveUIScale(Number(localConfig.uiScale ?? 1))
}

/**
 * Compute the screen-appropriate factor ONCE and store it as the scale.
 *
 * This is the "auto fit" button. It runs on demand rather than at startup so
 * the result is a stable value the user can then tweak with the slider —
 * nothing recomputes behind their back. Goes through `setLocalConfig` so the
 * value is persisted and applied by the same side effect as the slider.
 *
 * Measures the screen's SHORT edge: a rotated 1080p monitor (1080×1920) must
 * fit to 100%, not to the 178% its height would give.
 *
 * Returns the factor so the caller can report it back to the user.
 */
export function autoFitUIScale(): number {
  const factor = computeAutoUIScale(currentScreenShortEdge())
  setLocalConfig('uiScale', factor)
  return factor
}

/**
 * Apply the effective scale.
 *
 * There is only one mechanism now. The Electron shell used to get
 * `webContents.setZoomFactor` instead of CSS zoom, which had the same
 * coordinate-space problem (and additionally suppressed every ResizeObserver
 * in the page, forcing a manual re-measure dance for the dock). Both paths are
 * gone: the root font size is the single knob, and it behaves identically in
 * every host.
 */
export function applyEffectiveUIScale(): void {
  applyUIScale(getEffectiveUIScale())
}

/**
 * Read the scale factor currently applied to the document.
 *
 * Thin re-export of the leaf-module implementation; new code that only needs
 * the value should import `readAppliedUIScale` from `@/utils/uiScale` directly
 * so it stays mockable in the many tests that stub this module by hand.
 */
export function getUIScale(): number {
  return readAppliedUIScale()
}

/**
 * Coordinate helpers moved to the leaf module `@/utils/viewportCoords` so
 * geometry-only call sites do not pull this module's i18n/API chain.
 * Re-exported here for the existing callers.
 */
export { toFixedCSS, getZoomedViewport } from '@/utils/viewportCoords'

/** A local (per-device) preference value. Arrays exist for list-shaped ones. */
type LocalValue = string | boolean | number | null | string[]

const localDefaults: Record<string, LocalValue> = {
  theme: 'auto',
  terminalTheme: 'auto',
  locale: 'zh',
  autoSpeech: false,
  // 朗读模式：'after' = 输出完毕后朗读（老模式，整篇回复先经 AI 摘要再合成），
  // 'during' = 输出过程中朗读（新模式，回复还在流式输出就按句切段直接读，不摘要）。
  // 本机设置：两种模式对延迟/流量的取舍取决于用户此刻在哪个设备上听，不该跨设备同步。
  speechMode: 'after',
  // Read replies with the phone's own speech engine instead of the server's
  // TTS. Per device on purpose: it depends on which engines that phone has
  // installed, and a tablet with a good Chinese voice should not change what a
  // desktop hears.
  systemSpeech: false,
  /**
   * 全局听写（桌面端，Windows）：在别的应用里按录音快捷键也能语音输入。
   *
   * Off by default: it takes over a key SYSTEM-WIDE, which is a bigger promise
   * than an in-app shortcut and should be opted into rather than discovered.
   */
  crossAppVoice: false,
  showHidden: false,
  wordWrap: true,
  // Markdown tables start wrapped unless the user turned the default off
  // (设置 → 外观 → 显示). Per-table toggles still override it.
  tableWrap: true,
  lineNumbers: false,
  stickyScroll: true,
  fileView: 'list',
  // Single-click preview is ON out of the box: the pane is the default way to
  // read a file without leaving the listing. A user who turned it off keeps
  // their stored `false`.
  filePreviewMode: true,
  // How many entries "expand all" may open at once (设置 → 文件 → 显示).
  // Above this the toolbar button is disabled instead of freezing the panel.
  fileTreeExpandLimit: 500,
  // Remote images inside an email body load by default (设置 → 邮件 → 邮件阅读).
  // On, a newsletter renders as its sender intended; off, every picture stays
  // blocked until the reader asks for it in that one message. Per device: it is
  // purely how this screen draws the mail, and a phone on mobile data may well
  // want the opposite answer from a desktop. Read by `MailReader.vue`.
  mailLoadRemoteImages: true,
  // How the layout (split ratios, collapses, dock/tab choices) is remembered:
  // one shared record for every project, or one per project. Default 'global'
  // keeps the pre-existing behaviour.
  layoutMemory: 'global',
  // Fold a run of tool calls into one "ran N operations" row (设置 → 聊天 → 消息).
  // On by default: a long turn otherwise becomes a wall of full-width pills.
  // Per device: it is purely how this screen draws a transcript.
  compactToolCalls: true,
  // Renderers the reader switched off (设计：每条渲染一个开关). Holds the
  // resolved bindings — `tool:acme/deploy`, `tool:acme/*` — and the store is
  // what the resolver consults, so switching one off falls back to the next
  // level (app → built-in → JSON). Empty = every declaration in force.
  //
  // Per device and never in config.yaml: which renderers a reader wants is how
  // this screen draws a transcript, not how the server behaves. The switches
  // live on the app detail page (`AppDetailSetting.vue`), not in the settings
  // panel, so this key has no row in settingsFieldMap.
  disabledRenderers: [],
  // Mobile / touch devices: whether pressing Enter on the keyboard submits the
  // message directly (设置 → 聊天 → 消息). Off by default so Enter inserts a
  // newline and users tap the send button (or press Ctrl/Cmd+Enter on an
  // external keyboard), matching mainstream mobile AI agent apps.
  mobileEnterToSend: false,
  // Which scope the wide-screen session list shows:
  //   'project' — the default: this project's sessions.
  //   'global'  — all projects' active sessions, flat, newest first.
  // A per-device display preference, kept across project switches.
  sessionGlobalScope: 'project',
  // Session list ordering (footer's sort menu): 'recent' | 'created' | 'manual'.
  // Sent to the server as `sort=`; shared by the project and global lists.
  sessionSortMode: 'recent',
  // Which projects the session SEARCH covers (issue #883):
  //   'project' — the default: the project the workspace cookie points at.
  //   'all'     — every project's sessions, rows carry a project tag.
  // A per-device display preference, remembered across openings.
  sessionSearchScope: 'project',
  // Hide sessions with no messages from the list (footer's sort menu).
  // Off by default: a freshly created session is still shown until it has
  // content, and hiding is an explicit choice.
  sessionHideEmpty: false,
  // Global list only: group sessions by project (this project first, the
  // others by most recent activity) before applying the chosen sort inside
  // each group. Sent as `group_by_project=1`; on by default, untick to get the
  // flat cross-project list back.
  sessionGroupByProject: true,
  terminalFontSize: 12,
  // Copy-on-select is ON by default, matching mainstream terminals (GNOME
  // Terminal / Windows Terminal / Termius). Only the PC floating-copy-bar
  // fallback is gated by it — the explicit copy chords always work.
  terminalCopyOnSelect: true,
  logCapture: false,
  swipeSession: false,
  preventScreenLock: true,
  sortField: null,
  sortDir: 'asc',
  // The applied UI scale. A plain stored value: the settings "auto fit" button
  // computes one from the screen on demand and writes it here (autoFitUIScale),
  // so nothing re-derives it at startup.
  uiScale: 1,
  // Reading-size factors for chat message bodies and file preview content.
  // Independent of `uiScale`: they multiply only the content typography tokens
  // (css/content.css), leaving controls and other pages on the global scale.
  chatFontSize: 1,
  fileFontSize: 1,
  recentFilesCount: 10,
  headerShortcutTips: true,
  // Default ON so existing users keep seeing the completion card. Only gates the
  // in-app card itself — the alert sound and system/IM push have their own switches.
  inAppNotification: true,
  notificationSound: true,
  // System notifications (设置 → 推送通知 → 桌面端通知).
  //
  // Covers both the Electron shell (native OS notification from the main
  // process) and the in-page Notification API in a plain browser. Named
  // "desktop" rather than "browser" because the Electron case is the one that
  // matters most and is not a browser notification at all.
  //
  // Independent of the server-side `push_mode`, which selects the MOBILE/IM
  // channel: a user on DingTalk push still wants their desktop to notify them
  // when they are sitting at it.
  desktopNotification: true,
  floatingStatusWindow: false,
  // What the close button does. 'ask' on a fresh install, matching the shell's
  // own default — the native store is the authority once it has answered.
  closeAction: 'ask',
  // Global screenshot hotkey. The shell registers it at startup and is the
  // authority; this is the first-run value shown before the shell answers.
  screenshotHotkey: 'F1',
  // Off releases the global key but leaves 立即截图 available.
  screenshotHotkeyEnabled: true,
  liveUpdate: true,
  fontMono: 'default',
  fontUi: 'default',
  fontMonoFallback: 'default',
  fontUiFallback: 'default',
  markdownCodeLinkPreview: true,
  // Panel opacity over a wallpaper / wave (0–1). A per-device display tweak
  // like blur/edgeFade/waveSpeed, so it lives here rather than in the server
  // config — each device can tune its own translucency.
  panelOpacity: 0.7,
  wallpaperBlur: 0,
  // Edge fade is ON by default: users who never touched the toggle (or never
  // migrated a legacy value) get the soft blended border out of the box.
  // Previously persisted `false` values are left untouched (no forced override).
  wallpaperEdgeFade: true,
  // Animated-wallpaper speed: 10–100 where 50 is 1x. Shared by every animated
  // style; each maps it into its own time-scale bounds (see
  // animatedWallpapers/types.ts speedRange). Local preference, like
  // blur/edgeFade — a per-device display tweak, not a shared visual decision.
  wallpaperWaveSpeed: 50,
  // ── Which wallpaper this device shows ──────────────────────────────────
  // The whole wallpaper *choice* lives here, per device: whether it is on,
  // which source, and (for the local source) which gallery image. The server
  // owns only what it cannot give up — the gallery files on disk and the Bing
  // daily fetch/cache — and never decides what this device displays. Two
  // devices on the same server can therefore show different wallpapers.
  //
  // The wallpaper is OFF by default: a fresh device (or one whose storage was
  // cleared) starts on the plain theme background, with no image or animation.
  // The mode stays 'wave' so that flipping the switch on shows the animated
  // wave straight away, without also having to pick a source.
  wallpaperEnabled: false,
  wallpaperMode: 'wave',
  // Which animated style the 'wave' mode renders. Kept as a separate preference
  // so the mode value stays a stable 4-way union and switching styles never
  // touches the source selection. Must name a registered style; an unknown value
  // resolves to the registry default (see resolveAnimatedStyleId).
  wallpaperAnimatedStyle: 'xmb',
  // Bare name of the selected gallery image, '' when nothing is selected. The
  // name may point at a file another device deleted; the app self-heals on a
  // 404 (see App.vue onWallpaperError) rather than trusting it forever.
  wallpaperLocalSelected: '',
  // New-meeting defaults. These seed the create form on THIS device; the
  // per-meeting value is still chosen on the create page and in the stage's
  // 会议管理 tab. Kept local because the answer depends on the machine (a phone
  // and a desktop should not have to share "keep key frames").
  meetingDefaultNotes: true,
  meetingDefaultShots: true,
  meetingDefaultAllowTalk: true,
  meetingDefaultAllowMemberScreen: true,
  // 传输模式与画质/延迟优先的新会议默认值（本机）。
  meetingDefaultTransport: 'tcp',
  meetingDefaultPriority: 'latency',
  // 会议画面质量 (设置 → 会议 → 画面质量). Per device, because the right ceiling
  // depends on the machine that has to encode the picture. The values are read
  // back by `utils/liveQualityPrefs`, which normalises them against the same
  // whitelists the panel's select options use — keep the two in step.
  //
  // Numeric ones are stored as STRINGS: the panel's select rows compare option
  // values with `===`, and every option value is a string, so a numeric default
  // would render an empty row on a device that never touched the setting.
  liveScreenResolution: '1920x1200',
  liveScreenFps: '30',
  liveScreenBitrate: '4',
  liveCameraResolution: '1280x720',
  liveCameraFps: '24',
  liveCameraBitrate: '2.5',
  liveAutoDowngrade: true,
  // ── Git history (设置 → Git 历史) ──
  // The list used to start with merges shown, absolute dates and the graph on
  // every time, because nothing persisted the three toggles. Defaults keep that
  // behaviour for anyone who never opens the page.
  gitHistoryHideMerges: false,
  gitHistoryShowGraph: true,
  gitHistoryTimeFormat: 'relative',
  // ── Statistics (设置 → 统计) ──
  // 'usage' / '24h' are what the panel opened on before it had settings.
  statsDefaultTab: 'usage',
  statsDefaultRange: '24h',
  statsRememberLast: false,
  // ── Tasks (设置 → 任务) ──
  tasksDefaultFilter: 'all',
}

// Build reactive local config from legacy localStorage + defaults
const localConfig = reactive<Record<string, LocalValue>>({})
for (const key of Object.keys(localDefaults)) {
  localConfig[key] = readLocalValue(key, localDefaults[key])
}
// Apply the layout-memory choice before anything reads a panel state. The
// project root is not known yet (App.vue pushes it once the workspace loads),
// so a 'project' mode cannot seed here — `setLayoutProjectRoot` does that when
// it arrives. Until then, project-scoped reads fall back to defaults, which is
// exactly the pre-load behaviour.
setLayoutScopeMode(localConfig.layoutMemory === 'project' ? 'project' : 'global')
// Publish the stored reading sizes before the app mounts so chat / file
// previews render at the right size on the first frame.
applyContentFontScales(localConfig.chatFontSize, localConfig.fileFontSize)
/**
 * Adopt the screenshot hotkey the shell actually registered.
 *
 * The shell can refuse a combination (another program owns it) and keeps the
 * previous binding. Without this read-back the settings row would keep showing
 * the refused value and the user would think the hotkey works. The adoption is
 * silent on purpose: the shell already applied these values, so echoing them
 * back would re-register the hotkey and could show a second failure toast.
 *
 * Module-level because the side effects in `legacyKeys` (which run from
 * `setLocalConfig`) need it too.
 */
async function adoptScreenshotHotkeyFromNative(): Promise<
  { hotkey: string; registered?: boolean; enabled?: boolean; fallbackHotkey?: string } | null
> {
  const native = getNative()
  if (typeof native?.getScreenshotHotkey !== 'function') return null
  try {
    const actual = await native.getScreenshotHotkey()
    if (!actual || typeof actual !== 'object') return null
    if (typeof actual.enabled === 'boolean' && actual.enabled !== localConfig.screenshotHotkeyEnabled) {
      setLocalConfig('screenshotHotkeyEnabled', actual.enabled, { sideEffect: false })
    }
    const hotkey = actual.hotkey
    if (typeof hotkey === 'string' && hotkey) {
      if (hotkey !== localConfig.screenshotHotkey) {
        setLocalConfig('screenshotHotkey', hotkey, { sideEffect: false })
      }
      // A working (or deliberately disabled, or default-armed) binding means
      // the next refusal is news again.
      if (actual.enabled === false || actual.registered !== false || actual.fallbackHotkey) screenshotHotkeyWarned = false
    }
    return actual
  } catch {
    return null
  }
}

/** Set a local config value, persisting to both prefixed and legacy localStorage keys. */
export function setLocalConfig(
  key: string,
  value: LocalValue,
  opts: { sideEffect?: boolean } = {},
) {
  localConfig[key] = value

  // Write to our own prefixed key (for persistence)
  try {
    localStorage.setItem(LOCAL_PREFIX + key, JSON.stringify(value))
  } catch { /* ignore */ }

  // Write to the legacy key that the actual feature reads from
  const legacy = legacyKeys[key]
  if (legacy?.key) {
    try {
      if (legacy.format === 'json') {
        localStorage.setItem(legacy.key, JSON.stringify(value))
      } else {
        localStorage.setItem(legacy.key, String(value))
      }
    } catch { /* ignore */ }
  }

  // Run side-effect for immediate runtime change. Adopting a value the native
  // host already applied passes `{ sideEffect: false }`: echoing it back would
  // re-register the hotkey (and could show a second failure toast).
  if (opts.sideEffect !== false && legacy?.sideEffect) {
    legacy.sideEffect(value)
  }
}

export { localConfig, serverConfig }

const serverConfig = ref<Record<string, unknown>>({})

/**
 * Server config defaults mirroring backend ApplyDefaults() in internal/model/defaults.go.
 * Used as fallback when the API hasn't loaded yet, so items always display meaningful values.
 */
const serverDefaults: Record<string, unknown> = {
  // Forge (GitHub/GitLab) notification toggles default ON — mirrors the
  // server-side ApplyDefaults so the UI shows the same state before load.
  // Forge master switch defaults ON — mirrors ApplyDefaults so the dock does not
  // flash the tab away before /api/config arrives (a missing value reads as
  // "not disabled", but an explicit default keeps the settings row in the right
  // position too).
  'forge.enabled': true,
  // Mail master switch defaults ON, mirroring ApplyDefaults so the dock does not
  // flash the tab away before /api/config arrives.
  'mail.enabled': true,
  'mail.notify': true,
  // Task scheduler / share-center master switches (功能编排). Same reasoning:
  // ON by default so nothing flickers off before the config lands, and so a
  // config written before these keys existed keeps the feature enabled.
  'tasks.enabled': true,
  'todo.enabled': true,
  // Completed-todo retention is opt-in (deleting is irreversible); the day
  // count mirrors the server default so flipping the switch has an effect.
  'todo.retention_enabled': false,
  'todo.retention_days': 30,
  'share.enabled': true,
  'kb.enabled': true,
  // Knowledge-base index tuning. Mirrors model.ApplyDefaults — the rows used to
  // have no UI at all, so these are the first values anyone sees.
  'kb.max_file_mb': 50,
  'kb.max_text_mb': 20,
  'kb.poll_interval': '2s',
  'kb.embed_batch_size': 16,
  // Task scheduler rules (设置 → 任务). Retention is opt-in, like the upload and
  // archive retention rows; both notifications default ON so a failure is not
  // silent.
  'tasks.retention_enabled': false,
  'tasks.retention_days': 30,
  'tasks.notify_on_success': true,
  'tasks.notify_on_failure': true,
  'tasks.timezone': '',
  // Share-center rules (设置 → 分享中心). All three content types are shareable
  // by default (that is what the feature has always done), downloads allowed,
  // links never expire until the user sets a lifetime.
  'share.allow_files': true,
  'share.allow_sessions': true,
  'share.allow_meetings': true,
  'share.allow_download': true,
  'share.link_ttl_days': 0,
  'share.show_project_name': true,
  // WebDAV share. Mirrors model.ApplyDefaults: an install that never wrote this
  // section must not offer a network drive (root stays empty, so nothing is
  // served even when the switch is on). Writes are allowed by default — a
  // mounted drive that cannot create or rename files reads as broken.
  // Without these the status row reads an absent key as off even after the
  // switch was turned on.
  'webdav.enabled': false,
  'webdav.root': '',
  'webdav.password': '',
  'webdav.read_only': false,
  'webdav.hide': ['.git', 'node_modules', '.env', '.ssh', 'config'],
  // Git history page size — the `git log -N` argument, hardcoded to 30 before
  // this page existed.
  'git_history.page_size': 30,
  // Sync tuning, same reason as above: without these the rows render 0 until
  // the config lands — and for body_prefetch 0 means "do not prefetch", so the
  // panel would briefly show a value the server is not using.
  'mail.sync_interval_minutes': 3,
  'mail.sync_window': 100,
  'mail.body_prefetch': 10,
  'forge.notify.opened': true,
  'forge.notify.closed': true,
  'forge.notify.merged': true,
  'forge.notify.reopened': true,
  'forge.notify.commented': true,
  'forge.notify.pipeline': true,
  'forge.insecure_tls': false,
  'chat.initial_messages': 20,
  'chat.page_size': 20,
  'chat.system_prompt_interval': 0,
  'chat.recommend_enabled': false,
  'chat.recommend_context_messages': 10,
  'chat.fork_context_budget': 100000,
  'chat.auto_continue_enabled': false,
  'chat.auto_continue_max_retries': 3,
  'chat.restart_resume_window_minutes': 60,
  'chat.auto_rename_enabled': true,
  'chat.compaction.enabled': true,
  'chat.compaction.reserve_tokens': 0,
  'chat.compaction.keep_recent_tokens': 0,
  // Empty = not configured. The literal "User" is a fallback applied where the
  // name is used, so an unconfigured install must not look configured here.
  'user.nickname': '',
  'user.profile': '',
  'chat.group_max_speeches': 100,
  'chat.recent_project_cards_max_count': 10,
  'chat.recent_project_cards_window_hours': 24,
  // Opt-in: agent processes inherit the user's shell startup exports.
  'shell_env.inherit': false,
  'session.max_count': 15,
  'session.deleted_retention_enabled': true,
  'session.deleted_retention_days': 7,
  'recent_projects.max_count': 10,
  'upload.max_size_mb': 100,
  'upload.max_files': 20,
  'upload.retention_enabled': false,
  'upload.retention_days': 30,
  'terminal.enabled': true,
  'terminal.idle_timeout': '10m',
  'terminal.max_sessions': 10,
  'terminal.buffer_lines': 2000,
  'default_agent': '',
  'tts.engine': 'edge',
  'tts.speed': 1.0,
  'tts.max_cache_files': 100,
  // Vendor TTS engines: documented defaults, mirroring model.ApplyDefaults so
  // switching engines lands on a usable form instead of blank fields.
  'tts.alibaba.base_url': 'https://dashscope.aliyuncs.com',
  'tts.alibaba.model': 'cosyvoice-v3-flash',
  'tts.alibaba.voice': 'longanyang',
  'tts.tencent.voice_type': 101001,
  'tts.volcano.resource_id': 'seed-tts-2.0',
  'tts.volcano.voice': 'zh_female_vv_uranus_bigtts',
  'tts.minimax.base_url': 'https://api.minimax.chat',
  'tts.minimax.model': 'speech-02-hd',
  'tts.minimax.voice': 'female-shaonv',
  // Empty = not configured. Voice input refuses to record rather than uploading
  // to a localhost Whisper the user never set up.
  'stt.provider': '',
  // Per-engine defaults, mirroring model.ApplyDefaults. Every engine keeps its
  // own credentials and options, so switching the engine never inherits (or
  // overwrites) another engine's values.
  'stt.vllm.base_url': 'http://localhost:8000/v1',
  'stt.vllm.api_key': '',
  'stt.vllm.model': 'openai/whisper-large-v3',
  'stt.vllm.language': 'zh',
  'stt.vllm.chunk_ms': 1000,
  'stt.vllm.final_recheck': false,
  'stt.doubao.api_key': '',
  'stt.doubao.resource_id': 'volc.seedasr.sauc.duration',
  'stt.doubao.enable_itn': true,
  'stt.doubao.enable_punc': true,
  'stt.doubao.enable_ddc': false,
  'stt.doubao.output_zh_variant': '',
  'stt.doubao.end_window_size': 800,
  'stt.doubao.streaming': false,
  'stt.alibaba.api_key': '',
  'stt.alibaba.base_url': 'https://dashscope.aliyuncs.com',
  'stt.alibaba.model': 'paraformer-realtime-v2',
  'stt.alibaba.file_model': 'qwen-audio-3.1-asr-flash',
  'stt.alibaba.language': 'zh',
  'stt.alibaba.enable_itn': true,
  'stt.alibaba.enable_punc': true,
  'stt.alibaba.enable_ddc': false,
  'stt.alibaba.end_window_size': 800,
  'stt.alibaba.streaming': false,
  'stt.tencent.secret_id': '',
  'stt.tencent.secret_key': '',
  'stt.tencent.app_id': '',
  'stt.tencent.model': '16k_zh',
  'stt.tencent.enable_itn': true,
  'stt.tencent.enable_ddc': false,
  'stt.tencent.end_window_size': 1000,
  // ON by default: realtime has no 60-second ceiling and returns text while the
  // user is still speaking. Off switches dictation to a WAV upload.
  'stt.tencent.streaming': true,
  'stt.shortcut_key': 'F9',
  // Mirrors model.ApplyDefaults: the preprocessing and gate switches default ON
  // (only an explicit false turns them off), and the free-dialog defaults are
  // the ones documented in the settings descriptions.
  'stt.mic_echo_cancel': true,
  'stt.mic_noise_suppress': true,
  'stt.mic_auto_gain': true,
  'stt.mic_band_filter': true,
  'stt.voice_gate': true,
  'stt.voice_gate_sensitivity': 'standard',
  'stt.trigger_words': '发送,好了,就这样',
  'stt.silence_send_seconds': 3,
  'stt.idle_exit_seconds': 60,
  'stt.barge_in': 'any',
  'stt.barge_in_words': '等等,停一下',
  'rag.base_url': 'http://localhost:11434',
  'rag.model': 'bge-m3',
  'rag.api_key': '',
  'rag.chunk_size': 512,
  'rag.chunk_overlap': 64,
  'rag.search_limit': 5,
  'rag.search_pool_size': 20,
  'summarize.tts_backend': 'simple',
  'summarize.auto_junk_ratio': 0.5,
  'helper_model.model': '',
  'helper_model.provider_id': 0,
  // Mirrors model.ApplyDefaults: the three switches default ON, the language
  // follows the transcript, and the cap matches the backend constant.
  // 参会称呼 is empty = not configured (an empty field, not a shared "User").
  'meeting.attendee_name': '',
  'meeting.auto_minutes': true,
  'meeting.proofread': true,
  'meeting.language': '',
  'meeting.file_excerpts': true,
  'meeting.minutes_max_tokens': 0,
  'meeting.agent_minutes': false,
  'meeting.agent_minutes_max_rounds': 0,
  'port_forward.allowed_ports': '1024-65535',
  // Mirrors the server default (h2) so the transport row shows a value before
  // /api/config lands instead of a blank select.
  'port_forward.transport': 'h2',
  'push_mode': 'native',
  // Mirrors model.Config: IM pushes are suppressed while a UI client is connected.
  'push_always': false,
  'file_search.display_limit': 100,
  'tls.cert_dir': '',
}

// ── Agent preference helpers ──────────────────────────────
// Agent model and thinking effort preferences are stored server-side
// in agent YAML files via PATCH /api/agents.

/** Patch an agent's preferred_model or preferred_thinking_effort on the server. */
export async function patchAgentPref(agentId: string, field: 'preferred_model' | 'preferred_thinking_effort' | 'preferred_mode' | 'transport', value: string): Promise<void> {
  await apiPatch('/api/agents', { id: agentId, [field]: value })
  // Also update the agent object in useAgents so the UI reflects immediately
  const { updateAgentField } = useAgents()
  const fieldMap: Record<string, string> = {
    preferred_model: 'preferredModel',
    preferred_thinking_effort: 'preferredThinkingEffort',
    preferred_mode: 'preferredMode',
    transport: 'transport',
  }
  updateAgentField(agentId, fieldMap[field] || field, value)
}

/**
 * Patch several agent fields in ONE request and re-read the list.
 *
 * Used by the avatar picker: the rendered image, its style and its seed must
 * land together, and the server clears provenance when an image arrives without
 * it. A field-by-field sequence would leave a window where the row pairs the
 * new image with the old style.
 */
export async function patchAgentFields(
  agentId: string,
  fields: Record<string, string | boolean | number | null | string[] | Record<string, unknown>>,
): Promise<void> {
  await apiPatch('/api/agents', { id: agentId, ...fields })
  await useAgents().loadAgents(true)
}

/**
 * Save the permanent DEFAULT for one agent-declared config option on a given
 * model (the session drawer's star button).
 *
 * Same `preferred_config_options` flat map as the settings page, plus
 * `preferred_config_options_model` so the server writes the entry for the
 * model this session runs instead of the agent's default model. The server
 * derives `preferredConfigOptions`/`defaultModelConfigOptions`, so re-fetch
 * the list rather than mirroring the payload locally.
 */
export async function patchAgentConfigOptionDefault(
  agentId: string,
  modelId: string,
  picks: Record<string, string>,
): Promise<void> {
  await apiPatch('/api/agents', {
    id: agentId,
    preferred_config_options: picks,
    preferred_config_options_model: modelId,
  })
  await useAgents().loadAgents(true)
}

/**
 * Patch an agent's settings-panel configurable field on the server.
 * Supports: name, specialty, custom_system_prompt, sort_order,
 * plus the original preferred_model/preferred_thinking_effort/transport.
 */
export async function patchAgentField(
  agentId: string,
  field: string,
  // Objects are allowed for structured fields (mcp_servers carries the checklist
  // object), arrays for list fields (skill_allow / skill_unpicked).
  // Everything else stays scalar, which is what the call sites rely on.
  value: string | boolean | number | null | Record<string, unknown> | string[] | Array<Record<string, unknown>>,
): Promise<void> {
  await apiPatch('/api/agents', { id: agentId, [field]: value })
  const { updateAgentField, loadAgents } = useAgents()
  // project_scope: the server derives the numeric projectId from the request
  // cookie, so the client cannot mirror the new value locally. Re-fetch the
  // list instead so projectId (and thus the switch's checked state) is
  // authoritative.
  if (field === 'project_scope') {
    await loadAgents(true)
    return
  }
  // acp_command: the transport is derived from this field, and the server also
  // re-derives capability flags and drops the old ACP connection, so mirroring
  // only the command locally could leave stale derived state behind. Re-fetch
  // instead.
  if (field === 'acp_command') {
    await loadAgents(true)
    return
  }
  // mcp_servers: the server normalizes the checklist (dedupe, drop legacy
  // fields), so mirroring the raw payload could leave the UI showing a list the
  // server did not store. Re-fetch to stay authoritative.
  if (field === 'mcp_servers') {
    await loadAgents(true)
    return
  }
  // preferred_config_options: the server stores it per model and the client only
  // sends a flat map, so the value shown (defaultModelConfigOptions) is derived
  // server-side. Mirroring the flat map locally would not match that shape.
  if (field === 'preferred_config_options') {
    await loadAgents(true)
    return
  }
  // tool_policy: same reason, and stronger — the server closes the capability
  // set over its implications (exec implies write implies read). Mirroring the
  // raw payload would leave the UI showing "exec only" while the agent can also
  // write, which is exactly the lie this editor exists to avoid.
  if (field === 'tool_policy') {
    await loadAgents(true)
    return
  }
  // skill_allow / skill_unpicked: the server canonicalizes and sorts the names,
  // so mirroring the payload could leave a tick the server did not store.
  // Re-fetch.
  if (field === 'skill_allow' || field === 'skill_unpicked') {
    await loadAgents(true)
    return
  }
  // delegation_models: the server trims, dedupes and rejects duplicates, so
  // mirroring the raw payload could show a list the server did not store.
  if (field === 'delegation_models') {
    await loadAgents(true)
    return
  }
  const fieldMap: Record<string, string> = {
    preferred_model: 'preferredModel',
    preferred_thinking_effort: 'preferredThinkingEffort',
    preferred_mode: 'preferredMode',
    transport: 'transport',
    custom_system_prompt: 'customSystemPrompt',
    avatar: 'avatar',
    avatar_style: 'avatarStyle',
    avatar_seed: 'avatarSeed',
    sort_order: 'sortOrder',
    auto_approve: 'autoApprove',
    disabled: 'disabled',
    mcp_servers: 'mcpServers',
    provider_id: 'providerId',
    // name, specialty map to themselves
  }
  updateAgentField(agentId, fieldMap[field] || field, value)
}

/** Read the preferred model ID for an agent from the server-side agent data. */
function getAgentModelPref(agentId: string): string | null {
  const { getAgent } = useAgents()
  const agent = getAgent(agentId)
  return agent?.preferredModel || null
}

/** Read the preferred thinking effort for an agent from the server-side agent data. */
function getAgentThinkingPref(agentId: string): string | null {
  const { getAgent } = useAgents()
  const agent = getAgent(agentId)
  return agent?.preferredThinkingEffort || null
}

/**
 * Extract the flat, hot-reloadable limits from the nested /api/config response
 * and mirror them into the global store.
 *
 * /api/config returns `{ session: { max_count }, chat: { page_size, ... },
 * upload: { max_size_mb, max_files }, recent_projects: { max_count } }`, while
 * the store fields (and /api/roots) use flat names. This bridges the two so a
 * settings PATCH applies without a page reload.
 */
// ── First-run appearance defaults ──────────────────────────────
//
// The factory theme is applied by the inline bootstrap in `index.html`, which
// runs before CSS loads (so the first paint is already correct) and is the
// durable, local authority: "this browser has never stored a theme" is what
// defines a fresh install. There is deliberately no server round-trip here —
// the previous design used `config.first_run`, but that flag is process-scoped
// and flips to false as soon as InitDB creates the database file, so a restart
// silently dropped the factory theme for every new install.

/** Apply a resolved theme to the document and notify listeners. */
function applyResolvedTheme(themeId: string): void {
  const resolved = resolveThemeId(themeId)
  applyThemeAttributes(resolved)
  window.dispatchEvent(new CustomEvent('clawbench-theme-change', { detail: resolved }))
}

/**
 * Apply the persisted theme at startup and return the resolved theme ID.
 *
 * Never persists. `localConfig.theme` may legitimately be `'auto'`, and writing
 * the *resolved* ID back would overwrite it with a concrete theme — pinning the
 * app to whatever the system scheme happened to be at first launch, so it
 * would never follow the system again (issue #458).
 *
 * Deliberately does not dispatch `clawbench-theme-change`: at mount time
 * App.vue's listener is not registered yet (it is installed later in
 * initializeApp), so the caller applies the native shell + diagrams itself.
 */
export function applyStoredTheme(): string {
  const resolved = resolveThemeId(String(localConfig.theme ?? 'auto'))
  applyThemeAttributes(resolved)
  return resolved
}

/**
 * Re-resolve the theme when the system light/dark preference changes.
 *
 * Only a stored `'auto'` follows the system — an explicit theme choice must
 * survive a scheme change. The current `data-theme` attribute is the
 * idempotency guard: the watcher also fires on resume events where nothing
 * actually changed (and it can fire before App.vue has mounted), so a no-op
 * re-apply must not be reported to listeners.
 */
export function syncThemeFromSystem(): void {
  if (String(localConfig.theme ?? 'auto') !== 'auto') return
  const resolved = resolveThemeId('auto')
  if (document.documentElement.getAttribute('data-theme') === resolved) return
  applyResolvedTheme('auto')
}

let stopSystemThemeWatcher: (() => void) | null = null

/**
 * Start following the system color scheme for the lifetime of the page.
 * Idempotent — a second call is a no-op (App.vue's listener registration can
 * run more than once across login).
 */
export function startSystemThemeWatcher(): void {
  if (stopSystemThemeWatcher) return
  stopSystemThemeWatcher = onSystemColorSchemeChange(syncThemeFromSystem)
}

export function syncServerLimits(data: Record<string, unknown>): void {
  const pick = (section: unknown, field: string): number | undefined => {
    if (section == null || typeof section !== 'object') return undefined
    const v = (section as Record<string, unknown>)[field]
    return typeof v === 'number' ? v : undefined
  }
  applyServerLimits({
    sessionMaxCount: pick(data.session, 'max_count'),
    recentProjectsMaxCount: pick(data.recent_projects, 'max_count'),
    chatInitialMessages: pick(data.chat, 'initial_messages'),
    chatPageSize: pick(data.chat, 'page_size'),
    uploadMaxSizeMB: pick(data.upload, 'max_size_mb'),
    uploadMaxFiles: pick(data.upload, 'max_files'),
  })
}

export function useSettingsConfig() {
  // The tray can turn the feature off behind the page's back — listen before
  // anything else so the settings row converges from the first render.
  ensureFloatingEnabledListener()
  ensureCloseActionListener()

  /** Sync push_mode from server config to Android native push state. */
  function syncPushModeToNative() {
    try {
      const pushMode = serverConfig.value.push_mode as string || 'native'
      getNative()?.setNativePushEnabled?.(pushMode === 'native')
    } catch { /* not in app mode */ }
  }

  /**
   * Reconcile the local floating-status-window preference with the native host.
   *
   * The host is the source of truth, not this switch: the desktop tray menu and
   * the capsule's own context menu can both turn the feature off, and the web
   * app has no other way to learn about it. Without the read-back the settings
   * row keeps claiming "on" while nothing is on screen.
   *
   * Ordering matters. Pushing unconditionally would be wrong in one specific
   * case: the feature is on but the user hid the capsule from the tray, so the
   * host reports `true` and a push of `true` would resurrect it. So an equal
   * value is left alone — only a genuine disagreement is reconciled, and there
   * the host wins.
   */
  function syncFloatingWindowToNative() {
    const native = getNative()
    try {
      const actual = native?.isFloatingWindowEnabled?.()
      const wanted = !!localConfig.floatingStatusWindow
      if (typeof actual === 'boolean') {
        if (actual !== wanted) setLocalConfig('floatingStatusWindow', actual)
        return
      }
      // Host without the read accessor (older build): push, as before.
      native?.setFloatingWindowEnabled?.(wanted)
    } catch { /* not in app mode */ }
  }

  /** Sync the local Live Updates chip preference to Android native. */
  function syncLiveUpdateToNative() {
    try {
      getNative()?.setLiveUpdateEnabled?.(!!localConfig.liveUpdate)
    } catch { /* not in app mode */ }
  }

  /**
   * Reconcile the close behaviour with the native host.
   *
   * The host is the source of truth: the dialog can remember a choice, and this
   * row only ever writes. Adopting the host's value (rather than pushing ours)
   * is what stops a stale localStorage value from silently undoing a remembered
   * "minimize to tray" on the next load.
   *
   * Hosts without the accessor (Android, browser) are left alone — the row is
   * not rendered there at all.
   */
  function syncCloseActionToNative() {
    try {
      const actual = getNative()?.getCloseAction?.()
      if (typeof actual !== 'string') return
      if (actual === localConfig.closeAction) return
      setLocalConfig('closeAction', actual)
    } catch { /* not in app mode */ }
  }

  /**
   * Reconcile the hotkey row with the shell at startup.
   *
   * When the shell has no binding yet (first run, older build), push ours
   * instead of adopting an empty value.
   */
  async function syncScreenshotHotkeyToNative() {
    const native = getNative()
    if (typeof native?.getScreenshotHotkey !== 'function') return
    const actual = await adoptScreenshotHotkeyFromNative()
    if (actual && typeof actual.hotkey === 'string' && actual.hotkey) {
      // A disabled switch is not a failed registration; only warn when the
      // user asked for the hotkey and the shell could not bind it.
      if (actual.enabled !== false && actual.registered === false) {
        // The shell armed the default key because the saved binding was taken.
        // It is working (just on a different key) and the saved binding stays
        // in the row, so this is a warning rather than an error.
        if (actual.fallbackHotkey) {
          useToast().show(
            i18n.global.t('settings.items.screenshotHotkeyFallback', { hotkey: actual.fallbackHotkey }),
            { type: 'info', icon: 'warning' },
          )
          return
        }
        if (!screenshotHotkeyWarned) {
          screenshotHotkeyWarned = true
          useToast().show(i18n.global.t('settings.items.screenshotHotkeyTaken'), {
            type: 'warning',
          })
        }
      }
      return
    }
    void native.setScreenshotHotkeyEnabled?.(!!localConfig.screenshotHotkeyEnabled)
    void native.setScreenshotHotkey?.(String(localConfig.screenshotHotkey ?? 'F1'))
  }

  async function loadConfig() {
    try {
      const data = await apiGet<Record<string, unknown>>('/api/config')
      serverConfig.value = data
      // Feed the 功能编排 switches to their single reader. This is the one place
      // the config lands, so it is also the one place they are refreshed — see
      // useFeatureFlags for why that module does not read serverConfig itself.
      syncFeatureConfig(data)
      // The six master switches answer from the server's plugin registry, not
      // from this snapshot (see useFeatureFlags). Refreshing it here — the one
      // place the config lands, including after every PATCH — is what makes a
      // flipped switch reach the entries without a reload. Not awaited: a slow
      // /api/features must not delay the settings page, and the flags read as
      // ON until it lands.
      void refreshServerFeatures()
      // Mirror hot-reloadable limits into the global store so client-side
      // pre-checks (session-limit guard, upload size/count) and the session
      // header reflect a settings change immediately instead of only after a
      // page reload (which re-runs loadProject → /api/roots).
      syncServerLimits(data)
      // Reconcile the server's UI language with this browser once per session.
      // Skipped when the locale side-effect already pushed a value (the user
      // changed the language this session), so a PATCH cannot loop back through
      // loadConfig into another PATCH. Also skipped when this browser has no
      // stored locale: that means the UI language is just a navigator.language
      // guess, and the server's `language` is global (push titles, AI session
      // auto-rename) — a fresh headless browser must not overwrite it.
      if (!serverLanguageSynced) {
        serverLanguageSynced = true
        const currentLocale = i18n.global.locale.value as string
        if (currentLocale && data.language !== currentLocale && hasStoredLocaleChoice()) {
          void syncServerLanguage(currentLocale)
        }
      }
    } catch {
      // Server may be unreachable — keep existing cached values
    }
    // Sync push_mode to Android native after server config loads
    syncPushModeToNative()
    // Sync floating status window preference to Android native
    syncFloatingWindowToNative()
    // Sync Live Updates chip preference to Android native
    syncLiveUpdateToNative()
    // Adopt the close behaviour the shell actually has stored
    syncCloseActionToNative()
    // Adopt (or push) the screenshot hotkey the shell actually registered
    void syncScreenshotHotkeyToNative()
    // Push the voice shortcut + the cross-app switch to the shell (Windows only
    // feature; the shell answers 'unsupported' elsewhere and does nothing).
    syncCrossAppVoiceToNative()
  }

  /**
   * Mirror the cross-app dictation settings into the desktop shell.
   *
   * The shell owns the OS-level key, so it needs both the switch and the
   * binding the user configured (`stt.shortcut_key`) — the two together decide
   * whether anything is bound at all. Pushing on every config load keeps a
   * shortcut changed here and a shortcut restored from another device in step.
   */
  function syncCrossAppVoiceToNative() {
    const native = getNative()
    if (typeof native?.setCrossAppVoiceEnabled !== 'function') return
    try {
      native.setCrossAppVoiceShortcut?.(String(getServerValue('stt.shortcut_key') ?? 'F9'))
      void native.setCrossAppVoiceEnabled?.(!!localConfig.crossAppVoice)
    } catch { /* not in app mode */ }
  }

  async function patchConfig(changes: Record<string, unknown>): Promise<{ needsRestart: boolean; changedColdFields: string[]; warnings: string[] }> {
    const result = await apiPatch<{ needs_restart?: boolean; changed_cold_fields?: string[]; warnings?: string[] }>('/api/config', changes)
    // Reload config from server to get accurate values (e.g. password fields
    // are masked server-side and must be re-fetched rather than using the
    // plaintext value the user just submitted).
    await loadConfig()
    // A feature switch can start or stop a server-side runtime (turning
    // terminal.enabled off tears the PTY manager down). The entries that gate
    // on the RUNTIME — the terminal dock tab and the file manager's
    // "open in terminal" menu item — read `terminalRuntimeEnabled`, not the
    // switch, so they would keep the pre-PATCH answer until a page reload.
    // Re-probe after every write; `loadConfig` refreshes the switch axis
    // (`/api/features`) and cannot answer this one.
    void useTerminalStatus().loadTerminalStatus()
    return {
      needsRestart: result.needs_restart ?? false,
      changedColdFields: result.changed_cold_fields ?? [],
      warnings: result.warnings ?? [],
    }
  }

  async function restartServer() {
    await apiPost('/api/config/restart', {})
  }

  /** Read a server config value by dot-path (e.g. "server.port") */
  function getServerValue(dotPath: string): unknown {
    const parts = dotPath.split('.')
    let current: unknown = serverConfig.value
    for (const p of parts) {
      if (current == null || typeof current !== 'object') return undefined
      current = (current as Record<string, unknown>)[p]
    }
    return current
  }

  /** Read a server config value by dot-path, falling back to built-in defaults */
  function getServerValueWithDefault(dotPath: string): unknown {
    const value = getServerValue(dotPath)
    if (value !== undefined) return value
    return serverDefaults[dotPath]
  }

  /** Write a server config value by dot-path and patch the server */
  async function setServerValue(dotPath: string, value: unknown): Promise<{ needsRestart: boolean; changedColdFields: string[]; warnings: string[] }> {
    const parts = dotPath.split('.')
    const changes: Record<string, unknown> = {}
    // Build nested object for patch (e.g. "server.port" → { server: { port: val } })
    let obj: Record<string, unknown> = changes
    for (let i = 0; i < parts.length - 1; i++) {
      obj[parts[i]] = {}
      obj = obj[parts[i]] as Record<string, unknown>
    }
    obj[parts[parts.length - 1]] = value

    // Save old value for rollback on failure
    const oldValue = getServerValue(dotPath)

    // Optimistic local cache update
    let current: Record<string, unknown> = serverConfig.value
    for (let i = 0; i < parts.length - 1; i++) {
      if (current[parts[i]] == null) current[parts[i]] = {}
      current = current[parts[i]] as Record<string, unknown>
    }
    current[parts[parts.length - 1]] = value

    try {
      return await patchConfig(changes)
    } catch (err: unknown) {
      // Rollback local cache on failure
      let rollbackTarget: unknown = serverConfig.value
      for (let i = 0; i < parts.length - 1; i++) {
        if (typeof rollbackTarget !== 'object' || rollbackTarget === null) break
        if ((rollbackTarget as Record<string, unknown>)[parts[i]] == null) break
        rollbackTarget = (rollbackTarget as Record<string, unknown>)[parts[i]]
      }
      if (rollbackTarget && typeof rollbackTarget === 'object') {
        (rollbackTarget as Record<string, unknown>)[parts[parts.length - 1]] = oldValue
      }
      throw err
    }
  }

  return {
    serverConfig,
    localConfig,
    loadConfig,
    patchConfig,
    restartServer,
    setLocalConfig,
    getServerValue,
    getServerValueWithDefault,
    setServerValue,
    patchAgentPref,
    patchAgentConfigOptionDefault,
    patchAgentField,
    getAgentModelPref,
    getAgentThinkingPref,
  }
}
