import { ref } from 'vue'
import { appLog } from '@/utils/appLog'

// Module-level singleton — all consumers share the same state.
const appInForeground = ref(true)
let initialized = false

// Resume listeners. These fire on every entry into the foreground — including
// the case where the foreground STATE never changed because the background
// signal was lost (see notifyAppResume below). A consumer that must re-sync on
// return (e.g. reload the current session) cannot rely on a state transition,
// which is why this is a separate signal from the `appInForeground` ref.
export interface AppResumeInfo {
  /** True when the page actually went to the background since the previous
   *  resume. Consumers use it to tell a real hide/show round trip (whose DOM may
   *  have gone stale) from a no-op resume — a notification click on an open
   *  window — where the DOM is complete and re-syncing would only cost the
   *  reader their place (issue #580). */
  afterHide: boolean
  /**
   * 安卓端：这一次是「从浏览器页面回来」。
   *
   * 网页只是被另一页盖住、没被系统冻结，事件一条没丢——不需要整套重新同步
   * （重建会话、重连文件监视、探测连接）。只做轻量那几件（检查连接活着、刷
   * 未读），否则用户感觉是「切回来卡了一下」。
   */
  light?: boolean
}

const resumeListeners: Array<(info: AppResumeInfo) => void> = []
const pauseListeners: Array<() => void> = []

/**
 * Subscribe to app-background events. Fires on the reliable Android native
 * pause hook as well as a Page Visibility hide, so a consumer that must flush
 * state before the page can be frozen/reloaded (e.g. the chat reading position)
 * gets one call on either platform. Returns an unsubscribe function.
 */
export function onAppPause(cb: () => void): () => void {
  pauseListeners.push(cb)
  return () => {
    const idx = pauseListeners.indexOf(cb)
    if (idx !== -1) pauseListeners.splice(idx, 1)
  }
}

function firePause(): void {
  for (const cb of pauseListeners) {
    try {
      cb()
    } catch {
      // A listener error must never break the foreground signal chain.
    }
  }
}

/**
 * Subscribe to app-resume events. The callback fires every time the app enters
 * the foreground, with no dedup against the previous state. Returns an
 * unsubscribe function.
 *
 * The callback receives whether the page had really gone to the background
 * since the last resume. That flag cannot be recovered from `appInForeground`
 * on desktop: a hide/show pair inside RESUME_DEDUPE_MS never reaches a listener
 * at all, so a consumer tracking it itself would get a different answer
 * depending on timing.
 *
 * This is the correct signal for "re-sync the current session" work, because
 * the foreground state may never have flipped to background: Android WebView
 * freezes the page while paused, so the JS call that reports the background
 * transition can be dropped entirely. When that happens the state is still
 * `true` on return, a state-transition signal would never fire, and the session
 * would stay stale until the user manually switched away and back. The native
 * onResume hook (window.__clawbenchAppResume) fires unconditionally, so the
 * resume signal does too.
 *
 * Consumers read the current state from `appInForeground` when they need it;
 * there is deliberately no state-transition listener anymore (the one
 * consumer, the chat session re-sync, needs the unconditional signal).
 */
export function onAppResume(cb: (info: AppResumeInfo) => void): () => void {
  resumeListeners.push(cb)
  return () => {
    const idx = resumeListeners.indexOf(cb)
    if (idx !== -1) resumeListeners.splice(idx, 1)
  }
}

// Timestamp of the last fired resume. Used to collapse the redundant pair of
// signals Android can produce for one resume (the native bridge AND a
// visibilitychange, when the WebView did manage to flip to hidden). A genuine
// second resume within this window would re-run idempotent work only, so
// collapsing it is free; it also prevents a visible double refresh.
const RESUME_DEDUPE_MS = 1000
let lastResumeAt = 0

// Set when the page is known to have gone to the background since the last
// resume. Deliberately OUTSIDE the dedupe: the dedupe governs firing resumes,
// while a hide/show pair inside RESUME_DEDUPE_MS is still a real round trip and
// must be reported on the NEXT resume that does fire. Also set from the native
// pause hook, which is the reliable background signal on Android (the WebView
// often fails to flip document.visibilityState on onPause).
let hiddenSinceLastResume = false

function setForeground(fg: boolean) {
  if (!fg) hiddenSinceLastResume = true
  if (appInForeground.value !== fg) {
    appLog.i('AppForeground', `setAppForeground(${fg}) — ${appInForeground.value} → ${fg}`)
    appInForeground.value = fg
  } else {
    // Logged even when nothing changes: "the signal arrived but was a no-op" is
    // exactly what a lost-background-signal report looks like from inside, and
    // it is indistinguishable from "the signal never arrived" without this.
    appLog.i('AppForeground', `setAppForeground(${fg}) — no change (already ${fg})`)
  }
  // Always notify on a background signal, even when the state is already
  // false (Android may deliver visibilitychange then the native pause hook).
  if (!fg) firePause()
}

/** The page went to the background. Recorded even when the foreground state is
 *  already false, because the hide is what consumers act on at the next resume. */
function markHidden() {
  hiddenSinceLastResume = true
  setForeground(false)
}

function fireResume(light = false) {
  const now = Date.now()
  // Math.max guards against a backward wall-clock jump (NTP): a negative delta
  // would otherwise read as "within the dedupe window" and suppress resumes
  // until the clock caught up.
  const sinceLast = Math.max(0, now - lastResumeAt)
  if (sinceLast < RESUME_DEDUPE_MS) {
    // A suppressed resume is a real candidate cause for "came back and nothing
    // ran" (the two signals Android can emit for one resume are meant to
    // collapse, but a genuine second `onResume` this close together is dropped).
    appLog.i('AppForeground', `resume suppressed — ${sinceLast}ms since last (dedupe ${RESUME_DEDUPE_MS}ms)`)
    return
  }
  lastResumeAt = now
  // Claimed here, not by the listener: a suppressed resume must still reset the
  // flag, otherwise the next resume reports a stale hide that a consumer already
  // reacted to.
  const afterHide = hiddenSinceLastResume
  hiddenSinceLastResume = false
  appLog.i('AppForeground', `resume firing → ${resumeListeners.length} listener(s) (afterHide=${afterHide}, light=${light})`)
  for (const cb of resumeListeners) {
    try {
      cb(light ? { afterHide, light: true } : { afterHide })
    } catch {
      // A listener error must never break the resume signal chain.
    }
  }
}

/**
 * The app returned to the foreground. Authoritative and unconditional — the
 * native host calls this on every onResume, whether or not the matching
 * onPause notification ever reached JS.
 */
function notifyAppResume(info?: { light?: boolean }) {
  const light = info?.light === true
  appLog.i('AppForeground', `native resume hook called (light=${light})`)
  setForeground(true)
  fireResume(light)
}

/**
 * Reliable app foreground/background signal for the WebView frontend.
 *
 * Background signal sources (both are installed; they can fire for the same
 * physical resume, which is what RESUME_DEDUPE_MS collapses):
 * 1. Native host push: Android MainActivity.onPause calls the injected global
 *    `window.__setAppForeground(false)`, and onResume calls
 *    `window.__clawbenchAppResume()`. This is authoritative —
 *    document.visibilityState is unreliable in Android WebView (onPause() does
 *    not reliably flip it to 'hidden').
 * 2. The Page Visibility API: the only source on desktop browsers and in the
 *    Electron shell, which have no native bridge.
 *
 * The completion paths in the chat UI read the foreground STATE to decide
 * whether marking a just-completed session read is a genuine user action (app
 * is visible) or a background auto-refresh that must NOT clear the unread badge
 * — the floating status window shows unread sessions only while the app is in
 * the background. The RESUME signal drives the "re-sync the current session"
 * work on return.
 *
 * Both globals are installed unconditionally. They are function *hooks the
 * host calls*, so the host cannot be the one to define them: the previous
 * `if (typeof window.__setAppForeground === 'function')` guard meant neither
 * side ever created it (the host only ever calls it, guarded by the same
 * typeof check), so the bridge silently never worked and the foreground
 * re-sync never ran on Android. The host-side globals it *does* define itself
 * (e.g. __clawbenchBackHandled, JSErrorInjector) follow the same
 * install-then-call shape.
 */
export function useAppForeground() {
  if (!initialized) {
    initialized = true
    const w = window as unknown as {
      __setAppForeground?: (fg: boolean) => void
      __clawbenchAppResume?: (info?: { light?: boolean }) => void
    }
    w.__setAppForeground = setForeground
    w.__clawbenchAppResume = notifyAppResume
    // `visible` is treated as a resume (not merely a state change) so desktop
    // browsers and the Electron shell still re-sync on tab/window return.
    document.addEventListener('visibilitychange', () => {
      appLog.i('AppForeground', `visibilitychange → ${document.visibilityState}`)
      if (document.visibilityState === 'visible') notifyAppResume()
      else markHidden()
    })
    appLog.i('AppForeground', 'native hooks installed (__setAppForeground / __clawbenchAppResume)')
  }
  return { appInForeground }
}
