import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { createSingleTabGuard } from '../useSingleTab'

// The guard decides who may run the app. Two tabs sharing one server-side
// WebSocket subscription slot repeatedly replace each other's connection, and
// every replacement triggers a full state resync — measured at 1,402 reconnects
// in 17 minutes and ~2,900 requests/minute, which is what made every page slow.
// These tests pin the election: exactly one of two tabs may proceed, and
// ownership is handed over when the owner goes away.
//
// Two tiers are exercised:
//   - Web Locks (the primary path; a fake LockManager is installed below, since
//     jsdom has no navigator.locks).
//   - BroadcastChannel (the fallback; the default in jsdom, so every test that
//     does NOT install the fake exercises it).

const TABS: Array<{ dispose: () => void }> = []

function makeGuard(tabId: string, timeoutMs = 120) {
  const g = createSingleTabGuard({ tabId, timeoutMs })
  TABS.push(g)
  return g
}

/**
 * Resolve true if `register`'s callback fires within `ms`, else false. The
 * timer is always cleared so a fast path does not leak a pending timeout into
 * the next test.
 */
function settlesWithin(register: (cb: () => void) => void, ms: number): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    let timer: ReturnType<typeof setTimeout>
    register(() => {
      clearTimeout(timer)
      resolve(true)
    })
    timer = setTimeout(() => resolve(false), ms)
  })
}

beforeEach(() => {
  TABS.length = 0
})

afterEach(() => {
  TABS.forEach(g => g.dispose())
  TABS.length = 0
})

describe('createSingleTabGuard', () => {
  it('lets a lone tab acquire ownership', async () => {
    const a = makeGuard('tab-a')
    await expect(a.acquire()).resolves.toBe(true)
  })

  it('blocks a second tab while the first owns it', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)
  })

  it('allows the second tab once the first releases', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    // The owner reloads/closes → releases → the waiting tab may now take over.
    // Wait for b to actually observe the release (its callback is the
    // observable signal) rather than sleeping for the broadcast to land.
    const sawRelease = settlesWithin(cb => b.whenOwnerReleases(cb), 300)
    a.release()
    await expect(sawRelease).resolves.toBe(true)
    const c = makeGuard('tab-c')
    expect(await c.acquire()).toBe(true)
  })

  it('does not treat its own messages as a competing owner', async () => {
    // A single tab must never block itself: its own claim broadcast is
    // delivered back to the channel and must be ignored by tab id.
    const a = makeGuard('tab-a', 200)
    expect(await a.acquire()).toBe(true)
    expect(await a.acquire()).toBe(true)
  })

  it('re-acquire clears a previous objection (bfcache restore after owner left)', async () => {
    // A tab restored from the back/forward cache re-runs acquire(). It must
    // start from a clean verdict: a `taken` observed before the owner went away
    // must not keep it blocked forever.
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    // Owner goes away. Wait until b has observed the release, then re-acquire
    // (simulating pageshow) → must now win.
    const sawRelease = settlesWithin(cb => b.whenOwnerReleases(cb), 300)
    a.release()
    await expect(sawRelease).resolves.toBe(true)

    expect(await b.acquire()).toBe(true)
  })

  it('re-acquire reuses the channel instead of leaking a second one', async () => {
    // Opening a second BroadcastChannel would leave the first subscribed, so
    // release/taken could be delivered twice.
    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(true)
    const first = b.__channelForTesting()
    expect(await b.acquire()).toBe(true)
    expect(b.__channelForTesting()).toBe(first)
  })

  it('notifies a blocked tab when the owner releases', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    const notified = new Promise<boolean>(resolve => {
      b.whenOwnerReleases(() => resolve(true))
      setTimeout(() => resolve(false), 300)
    })

    a.release()
    await expect(notified).resolves.toBe(true)
  })

  it('release is idempotent and safe on a non-owner', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)
    const ch = a.__channelForTesting() as BroadcastChannel
    const postSpy = vi.spyOn(ch, 'postMessage')
    a.release()
    a.release() // must not re-broadcast
    expect(postSpy.mock.calls.filter(([m]) => (m as { type?: string })?.type === 'release')).toHaveLength(1)
    postSpy.mockRestore()

    // A tab that never owned the slot posts nothing on release.
    expect(await a.acquire()).toBe(true)
    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)
    const bCh = b.__channelForTesting() as BroadcastChannel
    const bPost = vi.spyOn(bCh, 'postMessage')
    b.release()
    expect(bPost.mock.calls.some(([m]) => (m as { type?: string })?.type === 'release')).toBe(false)
    bPost.mockRestore()
  })

  it('dispose is safe to call twice and ignores later owner releases', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)
    const cb = vi.fn()
    b.whenOwnerReleases(cb)

    // Closing the channel drops the listener; release() on dispose clears it.
    const ch = b.__channelForTesting() as BroadcastChannel
    const closeSpy = vi.spyOn(ch, 'close')
    b.dispose()
    b.dispose()
    expect(closeSpy).toHaveBeenCalledTimes(1)
    expect(b.__channelForTesting()).toBeNull()

    a.release()
    // Deliberate zero-delay yield: this asserts the ABSENCE of a callback after
    // the channel is closed, so there is no observable condition to wait on.
    await new Promise(r => setTimeout(r, 0))
    expect(cb).not.toHaveBeenCalled()
  })

  // The native hosts are deliberately NOT exempt (issue #666). Exempting them
  // would hide the real defect — a WebView that is never destroyed keeps its
  // document, and therefore its lock, alive for the life of the process — and
  // replace "stuck on the blocking screen" with "two pages fight over one
  // client_id", which is the storm this guard exists to prevent. The Android
  // side releases the document on teardown instead.
  it('does not exempt the Android or HarmonyOS native host', async () => {
    const bridgeWindow = window as unknown as { ClawBenchNative?: unknown }
    const original = bridgeWindow.ClawBenchNative
    try {
      for (const platform of ['android', 'harmonyos']) {
        bridgeWindow.ClawBenchNative = {
          isNativeApp: () => true,
          getHostPlatform: () => platform,
        }
        const a = makeGuard(`native-${platform}-a`)
        expect(await a.acquire()).toBe(true)
        // A second context on the same host must still be blocked: that is the
        // whole point of keeping the guard on in a native shell.
        const b = makeGuard(`native-${platform}-b`)
        expect(await b.acquire()).toBe(false)
        a.release()
        expect(await b.acquire()).toBe(true)
        // Hand the slot back before the next platform runs, or its first
        // acquire would find this iteration's owner still holding it.
        b.release()
      }
    } finally {
      if (original === undefined) delete bridgeWindow.ClawBenchNative
      else bridgeWindow.ClawBenchNative = original
    }
  })
})

// ── Web Locks tier ──────────────────────────────────────────────────────────
//
// jsdom has no navigator.locks, so the tier is exercised against a fake that
// models the parts the guard depends on:
//   - exclusive locks held for as long as the granted callback's promise is
//     pending;
//   - `ifAvailable: true` invokes the callback with null when held;
//   - a queued request (no `ifAvailable`) is granted the moment the holder
//     releases, INCLUDING when the holder vanishes without running cleanup
//     (close/crash) — the property that makes a ghost owner impossible.

class FakeLockManager {
  private held = new Set<string>()
  private queues = new Map<string, Array<() => boolean>>()

  request(
    name: string,
    optionsOrCb: LockOptions | ((lock: Lock | null) => unknown),
    maybeCb?: (lock: Lock | null) => unknown,
  ): Promise<unknown> {
    const options = typeof optionsOrCb === 'function' ? {} : optionsOrCb
    const cb = typeof optionsOrCb === 'function' ? optionsOrCb : maybeCb!
    const ifAvailable = options.ifAvailable === true

    return new Promise((resolve, reject) => {
      const grant = (): boolean => {
        if (this.held.has(name)) return false
        this.held.add(name)
        Promise.resolve().then(() => {
          let result: unknown
          try {
            result = cb({ name, mode: 'exclusive' } as Lock)
          } catch (err) {
            this.release(name)
            reject(err)
            return
          }
          Promise.resolve(result).then(
            () => { this.release(name); resolve(undefined) },
            (err) => { this.release(name); reject(err) },
          )
        })
        return true
      }

      if (ifAvailable) {
        if (!grant()) {
          // Held: run the callback with null, asynchronously.
          Promise.resolve().then(() => cb(null)).then(
            () => resolve(undefined),
            reject,
          )
        }
        return
      }

      // Queued request: wait for the holder to release.
      if (!grant()) {
        const q = this.queues.get(name) ?? []
        q.push(grant)
        this.queues.set(name, q)
      }
    })
  }

  /** The holder went away without releasing (tab closed / crashed). */
  crash(name: string) {
    this.held.delete(name)
    this.drain(name)
  }

  private release(name: string) {
    this.held.delete(name)
    this.drain(name)
  }

  private drain(name: string) {
    const q = this.queues.get(name)
    while (q && q.length) {
      const next = q.shift()!
      if (next()) return
    }
  }
}

function installFakeLocks(): FakeLockManager {
  const fake = new FakeLockManager()
  Object.defineProperty(navigator, 'locks', {
    configurable: true,
    value: fake,
  })
  return fake
}

function removeFakeLocks() {
  // Leave jsdom's real state: no locks property at all.
  delete (navigator as Navigator & { locks?: unknown }).locks
}

describe('createSingleTabGuard — Web Locks tier', () => {
  let fake: FakeLockManager

  beforeEach(() => {
    fake = installFakeLocks()
  })

  afterEach(() => {
    removeFakeLocks()
  })

  it('lets a lone tab acquire ownership', async () => {
    const a = makeGuard('tab-a')
    await expect(a.acquire()).resolves.toBe(true)
  })

  it('blocks a second tab while the first owns it', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)
  })

  it('promotes a waiting tab the instant the owner releases', async () => {
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    const notified = settlesWithin(cb => b.whenOwnerReleases(cb), 300)

    a.release()
    await expect(notified).resolves.toBe(true)
  })

  it('recovers when the owner dies without releasing (no ghost owner)', async () => {
    // The core fix: a tab that closes/crashes/navigates away cannot leave the
    // lock held forever — the browser drops it, promoting the waiting tab. The
    // old BroadcastChannel protocol could pin the blocked tab until a manual
    // reload because a lost `release` was never re-checked.
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    const notified = settlesWithin(cb => b.whenOwnerReleases(cb), 300)

    // Owner vanishes: the browser reclaims its lock without any cleanup.
    fake.crash('clawbench-single-tab-v1')
    await expect(notified).resolves.toBe(true)
  })

  it('replays a release that landed before whenOwnerReleases was wired up', async () => {
    // main.ts calls acquire() and only afterwards registers the reload callback.
    // If the owner goes away inside that window the signal must not be lost.
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)

    const b = makeGuard('tab-b')
    expect(await b.acquire()).toBe(false)

    fake.crash('clawbench-single-tab-v1')
    // Wait until the release latch has been set (observed through a probe
    // callback), then register a fresh callback — the latched release must
    // still fire it.
    const probe = vi.fn()
    b.whenOwnerReleases(probe)
    await vi.waitFor(() => expect(probe).toHaveBeenCalled())

    const seen = settlesWithin(cb => b.whenOwnerReleases(cb), 100)
    await expect(seen).resolves.toBe(true)
  })

  it('re-acquires without misreading its own lock as contested', async () => {
    // A bfcache restore re-runs acquire() while the tab still holds the lock.
    // A fresh ifAvailable request would see our own lock as taken; the guard
    // must short-circuit instead.
    const a = makeGuard('tab-a')
    expect(await a.acquire()).toBe(true)
    expect(await a.acquire()).toBe(true)
  })

  it('falls back to the channel when Web Locks throws', async () => {
    // A broken LockManager must not block the user: acquire() falls through to
    // the BroadcastChannel tier, where a lone tab proceeds.
    Object.defineProperty(navigator, 'locks', {
      configurable: true,
      value: {
        request() { throw new Error('locks unavailable') },
      },
    })
    const a = makeGuard('tab-a')
    await expect(a.acquire()).resolves.toBe(true)
  })
})
