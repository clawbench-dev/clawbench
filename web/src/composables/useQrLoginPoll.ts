export interface QrPollLoopOptions<T> {
  /** Poll interval in ms (per loop). */
  interval: number
  /** Fetch the current login view; throws on HTTP/network error (with `status` when available). */
  fetch: () => Promise<T>
  /** Consecutive failed fetches tolerated before giving up (default 5). */
  maxFailures?: number
  /**
   * Called on a 4xx fetch error. Return true when the loop should stop
   * (session gone, expired, or adopted from saved config) — false retries.
   */
  onClientError?: (status: number, error: unknown) => Promise<boolean> | boolean
  /** Called after every successful fetch; return true to stop the loop. */
  onView: (view: T) => Promise<boolean> | boolean
  /** Called when the failure budget is exhausted. */
  onGiveUp: (failures: number) => void
}

export interface QrPollLoop {
  /** Run a poll loop; only the latest loop started is allowed to run. */
  run: <T>(options: QrPollLoopOptions<T>) => Promise<void>
  /** Cancel the current loop (wakes it from sleep). */
  stop: () => void
  /** Permanently cancel — no loop may start afterwards (call on unmount). */
  dispose: () => void
  readonly cancelled: boolean
}

/**
 * Cancellable polling loop for QR-code login panels: sleeps `interval`
 * between fetches, cancels an in-flight sleep on `stop()`, and drops stale
 * loops via a token so an old loop can never write into the panel again.
 */
export function createQrPollLoop(): QrPollLoop {
  let cancelled = false
  let loopToken = 0
  let cancelSleep: (() => void) | null = null

  function sleep(ms: number) {
    return new Promise<void>(resolve => {
      const timer = setTimeout(() => {
        cancelSleep = null
        resolve()
      }, ms)
      cancelSleep = () => {
        clearTimeout(timer)
        cancelSleep = null
        resolve()
      }
    })
  }

  function stop() {
    loopToken++
    cancelSleep?.()
  }

  async function run<T>(options: QrPollLoopOptions<T>) {
    const { interval, fetch, maxFailures = 5, onClientError, onView, onGiveUp } = options
    const mine = ++loopToken
    let failures = 0

    while (!cancelled && mine === loopToken) {
      await sleep(interval)
      if (cancelled || mine !== loopToken) return

      let view: T
      try {
        view = await fetch()
      } catch (e) {
        if (cancelled || mine !== loopToken) return
        const code = (e as Error & { status?: number }).status
        if (code !== undefined && code >= 400 && code < 500 && onClientError) {
          if (await onClientError(code, e)) return
          if (cancelled || mine !== loopToken) return
          continue
        }
        failures++
        if (failures >= maxFailures) {
          onGiveUp(failures)
          return
        }
        continue
      }
      if (cancelled || mine !== loopToken) return

      failures = 0
      if (await onView(view)) return
    }
  }

  return {
    run,
    stop,
    dispose() {
      cancelled = true
      stop()
    },
    get cancelled() {
      return cancelled
    },
  }
}
