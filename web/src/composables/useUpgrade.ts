import { computed, reactive, ref, watch } from 'vue'
import { apiGet, apiPost } from '@/utils/api'
import { useGlobalEvents } from '@/composables/useGlobalEvents'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useDialog } from '@/composables/useDialog'
import { gt } from '@/composables/useLocale'
import { getNative } from '@/utils/clawbenchNative'
import { appLog } from '@/utils/appLog'
import { compareVersions } from '@/utils/version'
import { GITHUB_REPO_URL } from '@/utils/projectLinks'

const TAG = 'Upgrade'
const MAX_POLL_DURATION = 5 * 60 * 1000 // 5 minutes

/** How long the "upgrade complete" message is shown before auto-refreshing. */
const RELOAD_DELAY_MS = 1500
/** sessionStorage flag preventing duplicate refreshes after the first upgrade. */
const RELOAD_SESSION_KEY = 'clawbench-upgrade-reloaded'

const RELEASES_BASE_URL = `${GITHUB_REPO_URL}/releases/tag/`

/**
 * Normalize a version for comparison with the skip record: trim, and drop one
 * leading "v". The registry answers without the prefix while some callers
 * spell it with one, and a mismatch there would make a skipped version look
 * unskipped.
 */
function normalizeVersionString(version: string): string {
  return version.trim().replace(/^v/i, '')
}

export interface UpgradeState {
  phase: string
  current_version: string
  latest_version: string
  progress: number
  message: string
  backup_path: string
  /** Machine-readable failure id; empty for generic failures. */
  error_code: string
  error: string
  /**
   * Human-readable text shown when this release cannot be fully verified, or
   * empty when it verifies. Display only — see verification_issues.
   */
  verification_warning?: string
  /**
   * The stable identity of the same problems, as sorted issue codes. Echoed
   * back on start and compared by the service, because the message embeds the
   * registry base and error detail and so can differ between two fetches of an
   * identical situation.
   */
  verification_issues?: string
}

/**
 * True when the desktop app started this server. In that case the server is part
 * of the app package and the app's own updater replaces it; the server refuses
 * /api/upgrade/start and /api/config/restart, so the UI must not offer them —
 * a button that always fails reads as a bug, not as a policy.
 *
 * A plain ref rather than reactive state: the value only changes when the app is
 * replaced, which also reloads the page.
 */
export const managedByEmbedder = ref(false)

/** Failure id emitted when the install directory is not writable. */
export const ERR_INSTALL_DIR_NOT_WRITABLE = 'install_dir_not_writable'

/**
 * Failure id emitted when no usable path to the running binary could be found.
 * Typical cause: a package manager replaced the package while the service was
 * running, so the binary's recorded path no longer resolves. Restarting fixes
 * it.
 */
export const ERR_SELF_PATH_UNRESOLVED = 'self_path_unresolved'

/**
 * Failure id emitted when the version short-circuit could not restart the
 * service. The binary on disk is already the target version, but the running
 * process is still the old one, so a manual restart finishes the update.
 */
export const ERR_RESTART_FAILED = 'restart_failed'

/**
 * Failure id emitted when the release cannot be fully verified but the request
 * did not carry a confirmation matching the registry's current warning. Usually
 * the metadata changed between the check and the start, so re-running the check
 * and confirming again is the way forward.
 */
export const ERR_UNVERIFIED_NOT_CONFIRMED = 'unverified_not_confirmed'

const SKIP_KEY = 'clawbench-upgrade-skip'

/**
 * Version the user asked not to be prompted about again, as reported by the
 * server. Empty when nothing is recorded.
 *
 * This is the durable copy. `localStorage` is scoped to one origin on one
 * device: the same account opening the app through a different hostname (LAN
 * address vs public domain) starts with an empty store, and a WebView that
 * drops its storage on teardown starts empty on every launch — either way the
 * prompt came back even though the user had already skipped that version. The
 * server value is therefore authoritative; the local copy below stays as a
 * fallback for servers that predate the endpoint.
 */
const skippedVersion = ref('')

// Module-level singleton state (shared across all component instances)
const state = reactive<UpgradeState>({
  phase: '',
  current_version: '',
  latest_version: '',
  progress: 0,
  message: '',
  backup_path: '',
  error_code: '',
  error: '',
  verification_warning: '',
  verification_issues: '',
})

const checking = ref(false)
const hasUpgrade = ref(false)
const showProgressDialog = ref(false)

/**
 * All-in-one package URLs for the latest release, keyed by platform. Only
 * populated for an integrated install (a server managed by its desktop embedder),
 * where the only valid upgrade unit is the whole package — see
 * `installFusedUpdate` (the bridge member keeps its original name on purpose).
 */
const fusedDownloads = ref<Record<string, string[]>>({})

/** SHA256 by asset filename for the integrated package, from the same response. */
const fusedChecksums = ref<Record<string, string>>({})

/**
 * True while the desktop shell is downloading/installing the integrated
 * package. The shell shows its own dialogs; this only keeps the web UI from
 * offering the button again or closing mid-install.
 */
const installingIntegrated = ref(false)

// Install-directory writability, reported by /api/upgrade/check. Kept outside
// `state` because upgrade_update WS events (which overwrite state wholesale)
// do not carry these fields.
const installWritable = ref(true)
const installDir = ref('')

// Whether the server runs in a container, reported by /api/upgrade/check.
// Docker can self-upgrade (the writable layer accepts the new binary and the
// container restart policy brings it up), but a later rebuild from the
// unchanged image reverts it — so the UI shows an advisory hint recommending
// `docker pull`. Kept outside `state` for the same reason as installWritable.
const isDocker = ref(false)

// Non-empty when this release cannot be fully verified. Human-readable text,
// for display only. Reported by /api/upgrade/check and also carried by
// upgrade_update events; kept as a ref so the check response can set it.
const verificationWarning = ref('')

// The stable identity of the same problems, as sorted issue codes. This — not
// the message — is echoed back on start and compared by the service, because
// the message embeds the registry base and error detail and so can differ
// between two fetches of an identical situation.
const verificationIssues = ref('')

let wsUnsubscribe: (() => void) | null = null
let reconnectPollTimer: ReturnType<typeof setInterval> | null = null
let pollStartTime: number | null = null
let wsWatchRegistered = false
let completionWatchRegistered = false

function ensureWsListener() {
  if (wsUnsubscribe) return
  const { onEvent } = useGlobalEvents()
  wsUnsubscribe = onEvent((event: string, data: unknown) => {
    if (event !== 'upgrade_update') return
    const d = data as UpgradeState
    Object.assign(state, d)
    // Mirror the warning into its ref so both the check response and the WS
    // stream drive the same piece of UI state.
    verificationWarning.value = d.verification_warning ?? ''
    verificationIssues.value = d.verification_issues ?? ''
  })
}

/**
 * Register the completion→reload trigger exactly once. Both the WS event path
 * and the reconnect-polling path converge on `state.phase`, so a single watch
 * covers them (no double-firing — hardReloadAfterUpgrade is idempotent).
 */
function ensureCompletionWatch() {
  if (completionWatchRegistered) return
  completionWatchRegistered = true
  watch(() => state.phase, (phase, prev) => {
    if (prev !== 'completed' && phase === 'completed') {
      hardReloadAfterUpgrade()
    }
  })
}

/** Register WS connected/disconnected watch exactly once */
function ensureWsWatch() {
  if (wsWatchRegistered) return
  wsWatchRegistered = true
  const { connected } = useGlobalEvents()
  watch(connected, (now) => {
    if (!now && isInProgressInternal()) {
      // WS disconnected while upgrade is active — start polling
      startReconnectPolling()
    }
    if (now && reconnectPollTimer) {
      // WS reconnected — do one immediate check
      pollUpgradeStatus()
    }
  })
}

function isInProgressInternal(): boolean {
  const p = state.phase
  return !!p && p !== 'completed' && p !== 'failed'
}

/** Shared logic: fetch upgrade status and detect completion */
async function fetchStatus(): Promise<void> {
  try {
    const data = await apiGet<UpgradeState>('/api/upgrade/status')
    // New server returns empty phase — upgrade succeeded (the server never
    // sends "completed": the old process is killed while "restarting" and the
    // new process starts with an empty phase).
    const effectivePhase = !data.phase && isInProgressInternal() ? 'completed' : data.phase
    Object.assign(state, data, { phase: effectivePhase })
  } catch {
    // Server may be restarting — keep existing state
  }
}

/** Poll during reconnect: fetch status then stop when the upgrade settles. */
async function pollUpgradeStatus() {
  await fetchStatus()
  if (state.phase === 'completed' || state.phase === 'failed') {
    stopReconnectPolling()
  }
}

/** Start polling upgrade status after WS disconnect during upgrade.
 *  Stops automatically when upgrade completes, fails, or times out. */
function startReconnectPolling() {
  if (reconnectPollTimer) return
  pollStartTime = Date.now()
  reconnectPollTimer = setInterval(async () => {
    // Timeout guard — prevent infinite polling
    if (pollStartTime && Date.now() - pollStartTime > MAX_POLL_DURATION) {
      appLog.w(TAG, 'Polling timeout — upgrade may have failed')
      state.phase = 'failed'
      state.error = 'Upgrade verification timed out'
      stopReconnectPolling()
      return
    }
    await pollUpgradeStatus()
  }, 2000)
}

function stopReconnectPolling() {
  if (reconnectPollTimer) {
    clearInterval(reconnectPollTimer)
    reconnectPollTimer = null
  }
  pollStartTime = null
}

/**
 * Hard-refresh the page after an upgrade completes so the browser / WebView
 * drops any cached old-version assets (index.html is served with no-cache but
 * WebViews and Service Workers can still serve stale chunks).
 *
 * Only fires once per session — a sessionStorage flag (survives reloads but
 * resets when the tab closes) prevents duplicate refreshes. Native hosts
 * (Electron / Android) get a bridge call that clears their HTTP cache before
 * reloading; plain web falls back to clearing the Cache Storage API +
 * location.reload().
 */
function hardReloadAfterUpgrade(): void {
  // sessionStorage may throw in private/incognito browsing. When unavailable,
  // fall through — the completion watch fires only once per phase transition
  // (phase stays "completed"), so no duplicate reloads are scheduled.
  try {
    if (sessionStorage.getItem(RELOAD_SESSION_KEY)) return
    sessionStorage.setItem(RELOAD_SESSION_KEY, '1')
  } catch { /* flag unavailable — still proceed */ }
  appLog.i(TAG, 'Upgrade completed — scheduling hard reload')
  setTimeout(() => {
    if (getNative()?.reloadApp) {
      const res = getNative()?.reloadApp?.()
      if (res instanceof Promise) {
        res.catch((e) => appLog.w(TAG, 'reloadApp failed', e))
      }
      return
    }
    // Web fallback: drop Cache Storage entries (Service Worker leftovers) then reload.
    if (window.caches && window.caches.keys) {
      window.caches.keys()
        .then((keys) => Promise.all(keys.map((k) => window.caches.delete(k))))
        .catch(() => {})
        .finally(() => window.location.reload())
    } else {
      window.location.reload()
    }
  }, RELOAD_DELAY_MS)
}

export function useUpgrade() {
  const { serverConfig } = useSettingsConfig()

  ensureWsListener()
  ensureWsWatch()
  ensureCompletionWatch()

  /**
   * Check for available upgrade.
   *
   * Returns false when the check itself failed, which the caller must not
   * treat as "nothing to upgrade" — it means the verification warning is
   * unknown, so no upgrade may start.
   */
  async function checkUpgrade(): Promise<boolean> {
    checking.value = true
    try {
      const data = await apiGet<{
        current_version: string
        latest_version: string
        has_upgrade: boolean
        install_writable?: boolean
        install_dir?: string
        is_docker?: boolean
        verification_warning?: string
        verification_issues?: string
        skipped_version?: string
        managed?: boolean
        fused_downloads?: Record<string, string[]>
        fused_checksums?: Record<string, string>
      }>('/api/upgrade/check')
      // Absent on older servers — false (this server owns its own binary).
      managedByEmbedder.value = data.managed === true
      state.current_version = data.current_version
      state.latest_version = data.latest_version
      // Absent on older servers — default to empty (nothing skipped).
      skippedVersion.value = data.skipped_version ?? ''

      if (managedByEmbedder.value) {
        // A integrated install: the server cannot replace its own binary under the
        // app, so the upgrade is the WHOLE integrated package, installed by the
        // desktop shell. The server builds those URLs for the release it just
        // found (fused_downloads); if this platform publishes none, or the
        // shell predates the bridge, there is nothing to offer.
        fusedDownloads.value = data.fused_downloads ?? {}
        fusedChecksums.value = data.fused_checksums ?? {}
        // The map carries every desktop platform that publishes an integrated
        // package, so a non-empty map means one exists for some platform. Which
        // key applies is the shell's call — it knows its own OS/arch and reports
        // "no package for this platform" if the map lacks it. Requiring the
        // bridge too keeps an older shell (which has no way to install a
        // package) from being offered an upgrade it cannot do.
        hasUpgrade.value =
          data.has_upgrade &&
          Object.keys(fusedDownloads.value).length > 0 &&
          !!getNative()?.installFusedUpdate
        // Server-only concerns (install-directory writability, npm signature,
        // container advice) do not apply to a package install.
        installWritable.value = true
        installDir.value = ''
        isDocker.value = false
        verificationWarning.value = ''
        verificationIssues.value = ''
        return true
      }

      hasUpgrade.value = data.has_upgrade
      // Absent on older servers — default to writable so the UI is unchanged.
      installWritable.value = data.install_writable !== false
      installDir.value = data.install_dir ?? ''
      // Absent on older servers — default to false (no advisory).
      isDocker.value = data.is_docker === true
      // Absent on older servers — default to empty (no warning).
      verificationWarning.value = data.verification_warning ?? ''
      verificationIssues.value = data.verification_issues ?? ''
      return true
    } catch (e) {
      appLog.w(TAG, 'Check failed', e)
      hasUpgrade.value = false
      return false
    } finally {
      checking.value = false
    }
  }

  /**
   * Start the upgrade process and show progress dialog.
   *
   * When the release could not be fully verified, the user is asked to confirm
   * before anything is downloaded. The checks that produce that warning all run
   * on the registry metadata, so the decision can be made up front rather than
   * mid-download. A cancelled confirmation starts nothing.
   *
   * The warning the user accepted is sent back with the request. The service
   * compares it against what the registry reports and refuses a mismatch, so an
   * unverified install cannot proceed without a decision that matches the
   * metadata actually being installed.
   *
   * A tarball that fails its integrity hash is a separate matter handled by the
   * backend, which refuses to install it outright.
   */
  async function startUpgrade(): Promise<void> {
    // Re-check before every attempt, not just the first. After a failure the
    // dialog stays open on the failure screen; without this, a retry would
    // reuse whatever warning the previous attempt happened to leave behind —
    // possibly none, from the reset broadcast at the start of that attempt.
    // Re-checking means the user is always asked about the metadata in play.
    if (!(await checkUpgrade())) {
      // The issue fingerprint is unknown, so there is nothing to confirm against
      // and the upgrade must not start. checkUpgrade sets hasUpgrade=false on
      // failure, which hides the retry button, but a failed check says nothing
      // about whether an upgrade exists — restore the last known answer so a
      // transient blip does not strand the user. Guarded on latest_version
      // because that is only set by a successful check.
      if (state.latest_version) hasUpgrade.value = state.latest_version !== state.current_version
      state.error_code = ''
      // state.error only renders inside the failure block, which requires
      // phase === 'failed'. That holds when the dialog is the entry point, but
      // not when the startup prompt called us — there the overlay has already
      // closed itself, so without a dialog the user would see nothing at all.
      if (state.phase === 'failed') {
        state.error = gt('upgrade.checkFailedRetry')
      } else {
        state.error = ''
        await useDialog().alert(gt('upgrade.checkFailedRetry'), {
          title: gt('upgrade.checkFailedTitle'),
          scopeTarget: null,
        })
      }
      return
    }

    if (managedByEmbedder.value) {
      await startFusedUpgrade()
      return
    }

    if (!(await confirmUnverifiedUpgrade())) return

    showProgressDialog.value = true
    // Allow the auto-reload to fire again for this tab's next upgrade.
    sessionStorage.removeItem(RELOAD_SESSION_KEY)
    // Clear the previous attempt's failure so a stale error_code cannot
    // mislabel the new attempt before its first event arrives. The backend
    // always sends error_code, so this only covers the pre-event window.
    state.error = ''
    state.error_code = ''
    try {
      await apiPost('/api/upgrade/start', {
        verification_issues: verificationIssues.value,
      })
    } catch (e) {
      appLog.e(TAG, 'Start failed', e)
    }
  }

  /**
   * Install the integrated package through the desktop shell.
   *
   * The shell downloads the package, installs it side by side and asks about
   * restarting; its dialogs are the user-visible outcome, so this only keeps
   * the button state honest and surfaces a failure the shell could not show.
   */
  async function startFusedUpgrade(): Promise<void> {
    const native = getNative()
    if (!native?.installFusedUpdate) {
      hasUpgrade.value = false
      return
    }
    installingIntegrated.value = true
    state.phase = ''
    state.error = ''
    state.error_code = ''
    try {
      const res = await native.installFusedUpdate(
        state.latest_version,
        fusedDownloads.value,
        fusedChecksums.value,
      )
      if (res?.ok) {
        // The package is installed; the shell has already asked about the
        // restart (and may be restarting right now).
        hasUpgrade.value = false
      } else {
        state.phase = 'failed'
        state.error = res?.error || gt('upgrade.integratedInstallFailed')
      }
    } catch (e) {
      appLog.w(TAG, 'Fused package install failed', e)
      state.phase = 'failed'
      state.error = String((e as Error)?.message || e)
    } finally {
      installingIntegrated.value = false
    }
  }

  /**
   * Ask the user to confirm an upgrade whose release could not be fully
   * verified. Returns true when there is nothing to confirm, or when the user
   * explicitly accepts the risk.
   */
  async function confirmUnverifiedUpgrade(): Promise<boolean> {
    const warning = verificationWarning.value.trim()
    if (!warning) return true

    const dialog = useDialog()
    return await dialog.confirm(warning, {
      title: gt('upgrade.verificationConfirmTitle'),
      confirmText: gt('upgrade.verificationConfirmProceed'),
      cancelText: gt('upgrade.verificationConfirmCancel'),
      dangerous: true,
      scopeTarget: null,
    })
  }

  /** Clear show progress flag (called after dialog opens) */
  function clearShowProgressDialog(): void {
    showProgressDialog.value = false
  }

  /** Check if an upgrade prompt should be shown (startup check) */
  async function checkForUpgradePrompt(): Promise<string | null> {
    try {
      await checkUpgrade()
      if (!hasUpgrade.value) return null

      // "Skip this version" must survive a lost localStorage and a different
      // origin, so the server's record is consulted first; the local one only
      // covers servers that do not report it yet.
      if (isVersionSkipped(state.latest_version)) return null

      return state.latest_version
    } catch {
      return null
    }
  }

  /**
   * Skip this version (don't prompt again for it).
   *
   * Written locally first so the prompt stays suppressed even if the request
   * fails, then recorded on the server so every device and origin sees the
   * same decision.
   */
  function skipVersion(version: string): void {
    const normalized = normalizeVersionString(version)
    try {
      localStorage.setItem(SKIP_KEY, normalized)
    } catch (e) {
      appLog.w(TAG, 'Failed to persist skipped version locally', e)
    }
    skippedVersion.value = normalized
    appLog.i(TAG, `Skipped version ${normalized}`)
    void apiPost('/api/upgrade/skip', { version: normalized }).catch((e) => {
      appLog.w(TAG, 'Failed to persist skipped version on the server', e)
    })
  }

  /** Whether `version` is the one the user asked not to be prompted about. */
  function isVersionSkipped(version: string): boolean {
    const target = normalizeVersionString(version)
    if (!target) return false
    if (normalizeVersionString(skippedVersion.value) === target) return true
    let local = ''
    try {
      local = localStorage.getItem(SKIP_KEY) ?? ''
    } catch {
      // Storage unavailable — the server record above is all we have.
    }
    return normalizeVersionString(local) === target
  }

  /** GitHub release notes URL for the target (latest) version */
  const releaseNotesUrl = computed(() => {
    const latest = state.latest_version
    if (!latest) return ''
    const tag = `v${latest.replace(/^v/, '')}`
    return `${RELEASES_BASE_URL}${tag}`
  })

  /** Whether upgrade is in progress */
  const isInProgress = computed(() => {
    const p = state.phase
    return !!p && p !== 'completed' && p !== 'failed'
  })

  /** Whether server is restarting */
  const isRestarting = computed(() => state.phase === 'restarting')

  /** Whether upgrade completed successfully */
  const isCompleted = computed(() => state.phase === 'completed')

  /** Whether upgrade failed */
  const isFailed = computed(() => state.phase === 'failed')

  /** Verify upgrade succeeded by comparing server version after reconnect */
  async function verifyUpgrade(): Promise<boolean> {
    try {
      await fetchStatus()
      // Also check the server config version
      const { loadConfig } = useSettingsConfig()
      await loadConfig()
      const currentVer = (serverConfig.value?.version as string) ?? ''
      const latestVer = state.latest_version
      if (!currentVer || !latestVer) return false
      return compareVersions(currentVer, latestVer) >= 0
    } catch {
      return false
    }
  }

  return {
    state,
    checking,
    hasUpgrade,
    managedByEmbedder,
    fusedDownloads,
    fusedChecksums,
    installingIntegrated,
    releaseNotesUrl,
    showProgressDialog,
    installWritable,
    installDir,
    isDocker,
    verificationWarning,
    verificationIssues,
    skippedVersion,
    isInProgress,
    isRestarting,
    isCompleted,
    isFailed,
    checkUpgrade,
    startUpgrade,
    clearShowProgressDialog,
    fetchStatus,
    checkForUpgradePrompt,
    skipVersion,
    verifyUpgrade,
    hardReloadAfterUpgrade,
  }
}
