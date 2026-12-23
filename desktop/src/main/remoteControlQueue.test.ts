import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

/**
 * The remote-control request queue.
 *
 * The helper speaks newline-delimited JSON and replies are correlated by
 * POSITION, which makes a stuck helper dangerous in two ways: every pointer
 * move (they arrive at IPC rate) leaves a promise and a queue entry behind
 * forever, and a request that silently leaves the queue would shift every later
 * reply onto the wrong event. The deadline below is what bounds both.
 */

const state = vi.hoisted(() => ({
  spawns: 0,
  killed: 0,
  writes: [] as string[],
  /** Handlers registered by the module on the current fake child. */
  listeners: {} as Record<string, Array<(arg?: unknown) => void>>,
  log: [] as string[],
}))

function makeProc() {
  const on = (key: string) => (ev: string, fn: (arg?: unknown) => void) => {
    ;(state.listeners[`${key}:${ev}`] ||= []).push(fn)
  }
  return {
    stdout: { setEncoding: () => {}, on: on('out') },
    stderr: { resume: () => {} },
    stdin: {
      on: () => {},
      write: (line: string) => {
        state.writes.push(line)
        return true
      },
      end: () => {},
    },
    on: on('proc'),
    kill: () => {
      state.killed += 1
      for (const fn of state.listeners['proc:exit'] ?? []) fn()
    },
  }
}

vi.mock('electron', () => ({
  app: { isPackaged: false, getAppPath: () => '/tmp/clawbench-test' },
  screen: { getAllDisplays: () => [] },
}))

vi.mock('node:child_process', () => {
  // Same function behind both keys: a CJS builtin is reached through either the
  // named import or the interop default depending on how it is loaded.
  const spawn = () => {
    state.spawns += 1
    state.listeners = {}
    return makeProc()
  }
  return { spawn, default: { spawn } }
})

vi.mock('node:fs', () => ({
  default: { existsSync: () => true },
  existsSync: () => true,
}))

vi.mock('./window', () => ({ getMainWindow: () => null }))
vi.mock('./capture', () => ({ currentCaptureDisplayId: () => '' }))
vi.mock('./clientLog', () => ({
  record: (_level: string, _tag: string, msg: string) => {
    state.log.push(msg)
  },
}))

import { applyRemoteControlEvent, probeWindowAt, probeWindowElements, stopRemoteControlHelper } from './remoteControl'

/** Deliver one reply line from the helper, as its stdout would. */
function reply(payload: string): void {
  for (const fn of state.listeners['out:data'] ?? []) fn(payload)
}

beforeEach(() => {
  stopRemoteControlHelper()
  state.spawns = 0
  state.killed = 0
  state.writes = []
  state.listeners = {}
  state.log = []
})

afterEach(() => {
  vi.useRealTimers()
})

describe('applyRemoteControlEvent', () => {
  it('resolves with the helper reply', async () => {
    const done = applyRemoteControlEvent({ kind: 'move', x: 0.5, y: 0.5 })
    reply('{"ok":true}\n')
    await expect(done).resolves.toBe(true)
    expect(state.writes).toHaveLength(1)
  })

  it('gives up on a helper that stops answering, instead of queueing forever', async () => {
    // Pointer moves arrive at IPC rate: without a deadline every one of them
    // would hold a promise and a queue slot for as long as the wedge lasts.
    vi.useFakeTimers()
    const done = applyRemoteControlEvent({ kind: 'move', x: 0.1, y: 0.1 })

    await vi.advanceTimersByTimeAsync(2000)

    await expect(done).resolves.toBe(false)
    expect(state.log.join()).toContain('did not answer')
    // The pipeline is dropped rather than half-kept: positional correlation
    // cannot survive a hole in the queue.
    expect(state.killed).toBe(1)

    // The next event gets a fresh helper instead of the wedged one.
    const next = applyRemoteControlEvent({ kind: 'move', x: 0.2, y: 0.2 })
    expect(state.spawns).toBe(2)
    reply('{"ok":true}\n')
    await expect(next).resolves.toBe(true)
  })

  it('fails every in-flight request when the helper is reset', async () => {
    vi.useFakeTimers()
    const first = applyRemoteControlEvent({ kind: 'move', x: 0.1, y: 0.1 })
    const second = applyRemoteControlEvent({ kind: 'move', x: 0.2, y: 0.2 })

    await vi.advanceTimersByTimeAsync(2000)

    // Both were waiting on the same wedged process; neither may hang.
    await expect(first).resolves.toBe(false)
    await expect(second).resolves.toBe(false)
  })

  it('does not hold a timer open after a normal reply', async () => {
    // A leaked timer per move would be its own (slower) leak.
    vi.useFakeTimers()
    const done = applyRemoteControlEvent({ kind: 'move', x: 0.5, y: 0.5 })
    reply('{"ok":true}\n')
    await expect(done).resolves.toBe(true)

    await vi.advanceTimersByTimeAsync(5000)
    expect(state.killed).toBe(0)
  })
})

// Desktop probing shares the same helper and the same request-order queue as
// remote control, so a reply that carries data must land on the right waiter
// and a stuck probe must not wedge the pointer pipeline either.

describe('desktop probes', () => {
  it('hands the result payload back with the reply', async () => {
    const done = probeWindowAt(150.4, 200.6, 4321)
    expect(state.writes).toHaveLength(1)
    expect(JSON.parse(state.writes[0])).toEqual({
      kind: 'probe-window',
      x: 150,
      y: 201,
      exclude_hwnd: 4321,
    })
    reply('{"ok":true,"result":{"window":{"handle":7,"title":"Notepad"}}}\n')
    await expect(done).resolves.toEqual({
      ok: true,
      result: { window: { handle: 7, title: 'Notepad' } },
    })
  })

  it('keeps request-order correlation across events and probes', async () => {
    // Positional correlation is what makes one reply belong to one waiter:
    // mixing a probe in must not shift the event replies.
    const move = applyRemoteControlEvent({ kind: 'move', x: 0.1, y: 0.1 })
    const probe = probeWindowElements(123)
    reply('{"ok":true}\n')
    reply('{"ok":true,"result":{"elements":[{"name":"OK","role":"button","rect":{"left":0,"top":0,"width":10,"height":10}}]}}\n')

    await expect(move).resolves.toBe(true)
    await expect(probe).resolves.toEqual({
      ok: true,
      result: { elements: [{ name: 'OK', role: 'button', rect: { left: 0, top: 0, width: 10, height: 10 } }] },
    })
  })

  it('reports a failed probe as ok:false without a result', async () => {
    const done = probeWindowAt(1, 2, 3)
    reply('{"error":"window probing is not supported on this platform"}\n')
    await expect(done).resolves.toEqual({ ok: false, result: undefined })
  })

  it('gives a probe its own longer deadline than a pointer event', async () => {
    // Walking a window's control tree is one cross-process call per property
    // and can legitimately take longer than moving the pointer.
    vi.useFakeTimers()
    const done = probeWindowElements(55)
    await vi.advanceTimersByTimeAsync(2500)
    // Still waiting past the 2s pointer deadline: the helper was not killed.
    expect(state.killed).toBe(0)
    await vi.advanceTimersByTimeAsync(2500)
    await expect(done).resolves.toEqual({ ok: false, result: undefined })
    expect(state.log.join()).toContain('did not answer')
  })

  it('drops a probe reply that arrives after its deadline fired', async () => {
    // The waiter is already settled and the helper was restarted: a late line
    // from the old process must not be routed to a new waiter.
    vi.useFakeTimers()
    const timedOut = probeWindowAt(1, 1, 1)
    await vi.advanceTimersByTimeAsync(6000)
    await expect(timedOut).resolves.toEqual({ ok: false, result: undefined })

    const fresh = probeWindowAt(2, 2, 2)
    reply('{"ok":true,"result":{"window":{"handle":2}}}\n')
    await expect(fresh).resolves.toEqual({ ok: true, result: { window: { handle: 2 } } })
  })
})
