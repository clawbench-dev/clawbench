import { computed, ref } from 'vue'
import { apiDelete, apiGet, apiPatch } from '@/utils/api'
import { appLog } from '@/utils/appLog'

const TAG = 'scheduled'

/** One future-dated message, as returned by /api/ai/scheduled. */
export interface ScheduledMessage {
  id: number
  sessionId: string
  sessionTitle?: string
  text: string
  files?: { path: string; isDir?: boolean; kind?: string }[]
  sendAt: string
  status: 'pending' | 'sent' | 'cancelled' | 'failed'
  error?: string
  createdAt?: string
  sentAt?: string
}

/**
 * Per-session state of the scheduled-message bar.
 *
 * Kept as a module singleton like the other chat composables: the bar, the
 * composer button and the drawer all read the same list, so a message scheduled
 * from the drawer or cancelled from the bar updates every surface at once.
 *
 * Refresh is driven by the nearest send time, not a fixed poll: the list is
 * empty most of the time, and a 10-second ticker just to notice "nothing
 * changed" would be pure noise. The timer is re-armed after every refresh, so a
 * delivery that the server has not picked up yet retries shortly after.
 */
const items = ref<ScheduledMessage[]>([])
const loading = ref(false)
const sessionId = ref('')

let timer: ReturnType<typeof setTimeout> | undefined
let requestSeq = 0

const pending = computed(() => items.value.filter(m => m.status === 'pending'))

function clearTimer() {
  if (timer !== undefined) {
    clearTimeout(timer)
    timer = undefined
  }
}

/** Arm the next refresh at the nearest send time (+ a short grace period). */
function armTimer() {
  clearTimer()
  // A hidden tab has no reason to poll: nothing is being rendered, and the
  // timer is re-armed by the visibility listener when the page comes back.
  if (typeof document !== 'undefined' && document.hidden) return
  const pendingItems = items.value.filter(m => m.status === 'pending')
  if (pendingItems.length === 0) return
  const next = Math.min(...pendingItems.map(m => new Date(m.sendAt).getTime()))
  // The grace period lets the server's scan (every 10s) finish before we ask
  // again. The 10-minute cap keeps a message scheduled for tonight from pinning
  // a timer for hours while still noticing entries created on another device.
  const delay = Math.min(Math.max(next - Date.now() + 3_000, 5_000), 10 * 60 * 1_000)
  timer = setTimeout(() => { void refresh(sessionId.value) }, delay)
}

/** Load the active session's entries. Safe to call repeatedly. */
async function refresh(sid: string) {
  if (!sid) {
    sessionId.value = ''
    items.value = []
    clearTimer()
    return
  }
  sessionId.value = sid
  const seq = ++requestSeq
  loading.value = true
  try {
    const data = await apiGet<{ items: ScheduledMessage[] }>(
      `/api/ai/scheduled?session_id=${encodeURIComponent(sid)}`,
    )
    if (seq !== requestSeq) return
    items.value = data.items ?? []
  } catch (err) {
    // A failed refresh must not blank the bar: the entries are still scheduled
    // on the server, and hiding them would look like they were lost.
    appLog.w(TAG, 'refresh failed', err)
  } finally {
    if (seq === requestSeq) {
      loading.value = false
      armTimer()
    }
  }
}

/** Cancel a waiting entry. Returns false when it was already sent/cancelled. */
async function cancel(id: number): Promise<boolean> {
  const sid = sessionId.value
  if (!sid) return false
  try {
    await apiDelete(`/api/ai/scheduled?session_id=${encodeURIComponent(sid)}&id=${id}`)
    await refresh(sid)
    return true
  } catch (err) {
    appLog.w(TAG, 'cancel failed', err)
    // 409 means it is no longer pending (already sent or cancelled). Refresh so
    // the bar shows the real state instead of a stale row.
    await refresh(sid)
    return false
  }
}

/** Move a waiting entry to a new time. */
async function reschedule(id: number, sendAtISO: string): Promise<boolean> {
  const sid = sessionId.value
  if (!sid) return false
  try {
    await apiPatch(`/api/ai/scheduled?session_id=${encodeURIComponent(sid)}&id=${id}`, { sendAt: sendAtISO })
    await refresh(sid)
    return true
  } catch (err) {
    appLog.w(TAG, 'reschedule failed', err)
    await refresh(sid)
    return false
  }
}

// Coming back to the page is exactly when the list can be stale (a message may
// have been delivered while the tab was hidden), so refresh on the transition
// instead of waiting for the next timer.
if (typeof document !== 'undefined') {
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden && sessionId.value) void refresh(sessionId.value)
  })
}

export function useScheduledMessages() {
  return { items, pending, loading, sessionId, refresh, cancel, reschedule }
}

/**
 * Test-only reset. The composable is a module singleton (that is the point —
 * every surface reads the same list), so without this a test would inherit the
 * previous one's items and armed timer.
 */
export function _resetScheduledMessagesForTest() {
  clearTimer()
  requestSeq++
  items.value = []
  loading.value = false
  sessionId.value = ''
}
