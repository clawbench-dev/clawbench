import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  beginHeavyOp,
  describeJank,
  endHeavyOp,
  installJankMonitor,
  jankMark,
  recordSlowOp,
  _markCountForTest,
  _resetJankMonitorForTest,
} from '../jankMonitor'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
  diagLog: vi.fn(),
  isLogCaptureEnabled: vi.fn(() => true),
}))

import { appLog, diagLog, isLogCaptureEnabled } from '@/utils/appLog'

const appLogW = vi.mocked(appLog.w)
const diagLogMock = vi.mocked(diagLog)
const captureEnabled = vi.mocked(isLogCaptureEnabled)

function lastLog(): string {
  return String(appLogW.mock.calls.at(-1)?.[1] ?? '')
}

beforeEach(() => {
  _resetJankMonitorForTest()
  appLogW.mockClear()
  diagLogMock.mockClear()
  captureEnabled.mockReturnValue(true)
})

afterEach(() => {
  _resetJankMonitorForTest()
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  // The hidden-page case replaces the getter; jsdom has no API to restore it.
  Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'visible' })
})

describe('slow-op tally', () => {
  it('ignores a routine that is merely normal', () => {
    recordSlowOp('markdown', 10, 'len=100')

    expect(describeJank()).not.toContain('slow:')
    expect(_markCountForTest()).toBe(0)
  })

  it('sums repeated calls so a stall made of many renders is attributable', () => {
    recordSlowOp('markdown', 300, 'len=1000')
    recordSlowOp('markdown', 120, 'len=2000')
    recordSlowOp('streamFlush', 80, 'blocks=12')

    const text = describeJank()
    expect(text).toContain('slow: markdown 2×420ms, streamFlush 1×80ms')
  })

  it('orders the tally by total time, largest first', () => {
    recordSlowOp('previewRender', 90, 'a.md')
    recordSlowOp('markdown', 400, 'len=9000')

    expect(describeJank()).toContain('slow: markdown 1×400ms, previewRender 1×90ms')
  })

  it('puts only the expensive calls in the ring buffer', () => {
    recordSlowOp('markdown', 120)
    recordSlowOp('markdown', 260)

    // 120ms is tallied but not worth evicting a session-switch mark for.
    expect(_markCountForTest()).toBe(1)
    expect(describeJank()).toContain('markdown 260ms')
  })

  it('also tallies a wrapped heavy op', () => {
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)
    beginHeavyOp('previewRender', 'a.md')
    t = 500
    endHeavyOp('previewRender', 'len=20000')

    expect(describeJank()).toContain('slow: previewRender 1×500ms')
  })
})

describe('mark ring buffer', () => {
  it('reports an unfinished operation with its elapsed time', () => {
    const t0 = performance.now()
    beginHeavyOp('loadHistory', 'session=abc')

    const text = describeJank(t0 + 5000)

    expect(text).toContain('open: loadHistory')
    expect(text).toContain('session=abc')
    expect(text).toMatch(/open: loadHistory \d+ms/)
    expect(text).toContain('loadHistory:begin')
  })

  it('closes an operation with its duration and removes it from open', () => {
    beginHeavyOp('loadHistory', 'session=abc')
    endHeavyOp('loadHistory', 'msgs=42')

    const text = describeJank(performance.now() + 100)

    expect(text).not.toContain('open:')
    expect(text).toContain('loadHistory:end')
    expect(text).toContain('msgs=42')
  })

  it('tolerates an end without a begin (an early return must not corrupt it)', () => {
    expect(() => endHeavyOp('neverStarted')).not.toThrow()
    expect(describeJank()).toContain('neverStarted:end')
  })

  it('keeps only the most recent marks', () => {
    for (let i = 0; i < 50; i++) jankMark(`m${i}`)
    expect(_markCountForTest()).toBe(40)
    expect(describeJank()).toContain('m49')
  })
})

describe('watchdog', () => {
  it('says nothing while the thread keeps up', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)

    installJankMonitor()
    t = 1000
    vi.advanceTimersByTime(1000)
    t = 2000
    vi.advanceTimersByTime(1000)

    expect(appLogW).not.toHaveBeenCalled()
  })

  it('reports a tick that arrived a minute late', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)

    installJankMonitor()
    t = 1000
    vi.advanceTimersByTime(1000)
    // The thread was busy in between: the next tick arrives 61s of clock later.
    t = 62000
    vi.advanceTimersByTime(1000)

    expect(appLogW).toHaveBeenCalledTimes(1)
    expect(lastLog()).toContain('main thread blocked')
    // The tick itself is 1s late by design, so the reported block is gap - 1s.
    expect(lastLog()).toContain('60000ms')
  })

  it('labels a multi-minute gap as a suspend, not as our own work', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)

    installJankMonitor()
    t = 600000
    vi.advanceTimersByTime(1000)

    expect(lastLog()).toContain('timer gap')
    expect(lastLog()).toContain('suspend/resume?')
  })

  it('ignores a late tick while the page is hidden', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)
    Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => 'hidden' })

    installJankMonitor()
    t = 62000
    vi.advanceTimersByTime(1000)

    expect(appLogW).not.toHaveBeenCalled()
  })

  it('is idempotent (a second install does not double-report)', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)

    installJankMonitor()
    installJankMonitor()
    t = 62000
    vi.advanceTimersByTime(1000)

    expect(appLogW).toHaveBeenCalledTimes(1)
  })

  it('writes to client.log when the capture setting is off, and not when it is on', () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval', 'setTimeout', 'clearTimeout'] })
    let t = 0
    vi.spyOn(performance, 'now').mockImplementation(() => t)
    captureEnabled.mockReturnValue(false)

    installJankMonitor()
    t = 62000
    vi.advanceTimersByTime(1000)

    expect(diagLogMock).toHaveBeenCalledTimes(1)
  })
})

describe('long task observer', () => {
  class FakeObserver {
    static supportedEntryTypes = ['longtask']
    static instances: FakeObserver[] = []
    callback: (list: { getEntries: () => Array<{ duration: number; name: string; startTime?: number }> }) => void
    constructor(cb: FakeObserver['callback']) {
      this.callback = cb
      FakeObserver.instances.push(this)
    }
    observe() { /* nothing */ }
    disconnect() { /* nothing */ }
  }

  beforeEach(() => {
    FakeObserver.instances = []
    vi.stubGlobal('PerformanceObserver', FakeObserver)
  })

  it('reports a long task with its attribution', () => {
    installJankMonitor()
    FakeObserver.instances[0].callback({
      getEntries: () => [{ duration: 4200, name: 'self' }],
    })

    expect(appLogW).toHaveBeenCalledTimes(1)
    expect(lastLog()).toContain('main-thread task 4200ms')
    expect(lastLog()).toContain('self')
  })

  it('ignores tasks under the threshold', () => {
    installJankMonitor()
    FakeObserver.instances[0].callback({
      getEntries: () => [{ duration: 400, name: 'self' }],
    })

    expect(appLogW).not.toHaveBeenCalled()
  })

  it('does not log the same stall twice', () => {
    installJankMonitor()
    const list = {
      getEntries: () => [
        { duration: 4200, name: 'self' },
        { duration: 4000, name: 'self' },
      ],
    }
    FakeObserver.instances[0].callback(list)

    expect(appLogW).toHaveBeenCalledTimes(1)
  })

  it('reports how long ago the task started (delivery can lag far behind)', () => {
    installJankMonitor()
    const startTime = performance.now() - 2500
    FakeObserver.instances[0].callback({
      getEntries: () => [{ duration: 2000, name: 'self', startTime }],
    })

    expect(lastLog()).toMatch(/started 2\d{3}ms ago/)
  })

  it('consumes the slow-op tally with the report it belongs to', () => {
    recordSlowOp('markdown', 300)
    installJankMonitor()
    FakeObserver.instances[0].callback({
      getEntries: () => [{ duration: 4200, name: 'self' }],
    })

    expect(lastLog()).toContain('slow: markdown 1×300ms')
    // The next stall must not inherit this one's tally.
    expect(describeJank()).not.toContain('slow:')
  })
})
