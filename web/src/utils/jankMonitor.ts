/**
 * Main-thread stall watchdog.
 *
 * A freeze is invisible to ordinary logging: while the thread is blocked nothing
 * runs, so nothing is written, and once it recovers the only evidence — a hole
 * of tens of seconds — is gone. This module measures the hole from the outside
 * and, when one appears, dumps what the app was doing right before it.
 *
 * Two detectors, both silent unless something is actually wrong:
 *  - `PerformanceObserver('longtask')` (Chromium: desktop shell, Android
 *    WebView, Chrome/Edge) reports the duration and attribution of any task
 *    that ran long. Safari/Firefox do not implement it.
 *  - a 1s interval whose lateness is the fallback for those browsers: a tick
 *    that arrives seconds late means the thread was busy in between.
 *
 * The ring buffer is the useful half. `beginHeavyOp` / `endHeavyOp` wrap the
 * expensive routines, so a stall INSIDE one shows up as an unfinished op with
 * its elapsed time, and the marks before it say what led there. Nothing is
 * logged on the happy path — the buffer is memory only until a stall is
 * reported.
 */

import { appLog, diagLog, isLogCaptureEnabled } from '@/utils/appLog'

const TAG = 'Jank'

/** A stall at least this long is worth a line. Shorter tasks are normal. */
const REPORT_MS = 1000
/** Watchdog tick. The gap it measures is `tick interval + actual block`. */
const SAMPLE_MS = 1000
/** How many marks to keep. Enough for one turn's worth of work, bounded. */
const RING_MAX = 40
/** Two detectors can see the same stall; do not log it twice. */
const DEDUPE_MS = 2000
/** Marks included in a report — the tail is what matters. */
const MARKS_IN_REPORT = 8
/**
 * A completed routine at least this slow is tallied for the next report.
 *
 * The ring buffer alone cannot answer "where did 15 seconds go": it keeps only
 * the last few marks, so a stall made of twenty 700ms renders shows nothing.
 * The tally is per name (total ms + count) since the last report, which names
 * the culprit without flooding the ring.
 */
const SLOW_OP_MS = 40
/**
 * ...and at least this slow is also pushed into the ring buffer, so its
 * neighbours (what ran just before/after) are preserved. Kept well above
 * SLOW_OP_MS: every 100ms block of a big render would otherwise evict the
 * loadHistory/session-switch marks that say which session this was.
 */
const MARK_SLOW_OP_MS = 200
/**
 * A gap this large is not a busy thread: a main thread blocked for minutes
 * would almost certainly have been killed. It is a machine suspend, a closed
 * lid or a frozen renderer — worth telling apart so the report is not read as
 * "our JS blocked for ten minutes".
 */
const SUSPEND_MS = 5 * 60_000

interface Mark {
  /** `performance.now()` at the time of the mark. */
  at: number
  name: string
  detail?: string
  /** Duration, for completed operations. */
  ms?: number
}

const marks: Mark[] = []
const openOps = new Map<string, { at: number; detail?: string }>()
/**
 * Total time spent per expensive routine since the last report.
 *
 * Deliberately a plain Map (not reactive, not cleared on every mark): it is a
 * stopwatch for "how much of the blocked time was this", summed across a stall
 * that may contain dozens of calls.
 */
const slowTotals = new Map<string, { ms: number; n: number }>()

let installed = false
let tickHandle: ReturnType<typeof setInterval> | null = null
let observer: PerformanceObserver | null = null
let lastTickAt = 0
let lastReportAt = -Infinity

function now(): number {
  return typeof performance !== 'undefined' ? performance.now() : Date.now()
}

function push(mark: Mark): void {
  marks.push(mark)
  if (marks.length > RING_MAX) marks.splice(0, marks.length - RING_MAX)
}

/** Record a point event (a session switch, a reconnect) for the next report. */
export function jankMark(name: string, detail?: string): void {
  push({ at: now(), name, detail })
}

/** Record the start of an expensive routine. Always pair with `endHeavyOp`. */
export function beginHeavyOp(name: string, detail?: string): void {
  openOps.set(name, { at: now(), detail })
  push({ at: now(), name: `${name}:begin`, detail })
}

/**
 * Record the end of an expensive routine. Safe to call without a matching
 * begin (an early return that skipped it must not corrupt the map).
 */
export function endHeavyOp(name: string, detail?: string): void {
  const started = openOps.get(name)
  openOps.delete(name)
  const ms = started ? now() - started.at : undefined
  push({ at: now(), name: `${name}:end`, detail, ms })
  // A wrapped routine is also a candidate for the per-report tally: a stall
  // made of a few slow loadHistory/preview calls should name them too.
  if (ms !== undefined) tally(name, ms)
}

/** Add a completed routine's duration to the per-report tally. */
function tally(name: string, ms: number): void {
  if (!(ms >= SLOW_OP_MS)) return
  const cur = slowTotals.get(name)
  if (cur) {
    cur.ms += ms
    cur.n += 1
  } else {
    slowTotals.set(name, { ms, n: 1 })
  }
}

/**
 * Record how long a routine that runs many times per frame took.
 *
 * `beginHeavyOp`/`endHeavyOp` are wrong for these: the op is synchronous and
 * finishes inside the same task, so it is never "open" when a stall is
 * reported, and one ring entry per call would evict everything else. This
 * accumulates into a per-report tally instead ("markdown 23×15800ms"), and only
 * pushes a ring mark for the genuinely expensive calls.
 *
 * Cheap enough to wrap anything: a call under SLOW_OP_MS costs one comparison.
 */
export function recordSlowOp(name: string, ms: number, detail?: string): void {
  if (!(ms >= SLOW_OP_MS)) return
  tally(name, ms)
  if (ms >= MARK_SLOW_OP_MS) push({ at: now(), name, detail, ms })
}

function heapLine(): string {
  const mem = (performance as unknown as { memory?: { usedJSHeapSize: number } }).memory
  if (!mem || !mem.usedJSHeapSize) return ''
  return ` heap=${Math.round(mem.usedJSHeapSize / 1048576)}MB`
}

function domLine(): string {
  if (typeof document === 'undefined') return ''
  const count = document.getElementsByTagName('*').length
  return count ? ` dom=${count}` : ''
}

/**
 * One-line description of what the app was doing, for the log entry.
 *
 * Open operations come first (a stall inside one leaves it open, which is the
 * single strongest hint), then the tail of the ring buffer, then the cheap
 * global numbers that distinguish "a big computation" from "a huge DOM/GC".
 */
export function describeJank(at: number = now()): string {
  const parts: string[] = []

  const open = [...openOps.entries()].map(([name, op]) => {
    const elapsed = Math.round(at - op.at)
    return `${name} ${elapsed}ms${op.detail ? `{${op.detail}}` : ''}`
  })
  if (open.length) parts.push(`open: ${open.join(', ')}`)

  // Where the blocked time actually went, largest first. This is the only
  // signal that survives when a stall is a long series of medium-sized calls.
  if (slowTotals.size) {
    const slow = [...slowTotals.entries()]
      .sort((a, b) => b[1].ms - a[1].ms)
      .map(([name, t]) => `${name} ${t.n}×${Math.round(t.ms)}ms`)
    parts.push(`slow: ${slow.join(', ')}`)
  }

  const recent = marks.slice(-MARKS_IN_REPORT).map((m) => {
    const ago = Math.round(at - m.at)
    const dur = m.ms !== undefined ? ` ${Math.round(m.ms)}ms` : ''
    return `${m.name}${dur}${m.detail ? `{${m.detail}}` : ''} -${ago}ms`
  })
  if (recent.length) parts.push(`recent: ${recent.join(' <- ')}`)

  return `${parts.join(' | ')}${heapLine()}${domLine()}`.trim()
}

function report(kind: string, ms: number, extra?: string): void {
  const at = now()
  if (at - lastReportAt < DEDUPE_MS) return
  lastReportAt = at
  const text = `${kind} ${Math.round(ms)}ms${extra ? ` (${extra})` : ''} — ${describeJank(at)}`
  // The tally describes THIS report; the next stall starts from zero.
  slowTotals.clear()
  appLog.w(TAG, text)
  // `logCapture` is off by default, so appLog.w alone would never reach
  // {data-dir}/logs/client.log — the file a freeze report is read from later.
  // diagLog bypasses that gate; skip it when the relay is already on, or the
  // same line lands twice.
  if (!isLogCaptureEnabled()) diagLog(TAG, text, { immediate: true })
}

function onVisibilityChange(): void {
  // A hidden tab throttles timers, and a frozen/restored (bfcache) page skips
  // them entirely. Either would otherwise read as a multi-minute stall.
  lastTickAt = now()
}

/**
 * Install the detectors. Idempotent; call once after the app is mounted.
 *
 * Deliberately after mount: the initial bundle evaluation and first render are
 * a known one-off cost, and reporting them on every load would be the repeated
 * line the log policy forbids. A stall during normal use is what this is for.
 */
export function installJankMonitor(): void {
  if (installed) return
  installed = true
  if (typeof window === 'undefined') return

  lastTickAt = now()
  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibilityChange)
  }
  window.addEventListener('pageshow', onVisibilityChange)

  if (typeof PerformanceObserver !== 'undefined') {
    const types = (PerformanceObserver as unknown as { supportedEntryTypes?: string[] }).supportedEntryTypes
    if (types?.includes('longtask')) {
      try {
        observer = new PerformanceObserver((list) => {
          for (const entry of list.getEntries()) {
            if (entry.duration < REPORT_MS) continue
            // Delivery can lag well behind the task: the observer callback is
            // itself a task, so it only runs once the thread is free again. The
            // duration alone made the ring-buffer offsets look impossible (marks
            // recorded "2s ago" beside a 14s task) and hid whether one 14s block
            // or a burst of smaller ones happened. Report when it STARTED.
            const startedAgo = typeof entry.startTime === 'number' ? now() - entry.startTime : null
            report(
              'main-thread task',
              entry.duration,
              startedAgo === null ? entry.name : `${entry.name}, started ${Math.round(startedAgo)}ms ago`,
            )
          }
        })
        observer.observe({ entryTypes: ['longtask'] })
      } catch {
        // Observation unavailable — the interval below still covers us.
        observer = null
      }
    }
  }

  tickHandle = setInterval(() => {
    const at = now()
    const gap = at - lastTickAt
    lastTickAt = at
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    // The tick itself is SAMPLE_MS late in the normal case; anything past that
    // is time the thread spent not running this callback.
    if (gap >= REPORT_MS + SAMPLE_MS) {
      const blocked = gap - SAMPLE_MS
      const suspended = blocked >= SUSPEND_MS
      report(
        suspended ? 'timer gap' : 'main thread blocked',
        blocked,
        suspended ? 'suspend/resume?' : 'no timer tick',
      )
    }
  }, SAMPLE_MS)
}

/** Test hooks — do not use in production code. */
export function _resetJankMonitorForTest(): void {
  if (tickHandle !== null) clearInterval(tickHandle)
  tickHandle = null
  observer?.disconnect()
  observer = null
  installed = false
  marks.length = 0
  openOps.clear()
  slowTotals.clear()
  lastTickAt = 0
  lastReportAt = -Infinity
}

export function _markCountForTest(): number {
  return marks.length
}
