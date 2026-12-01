import { describe, expect, it, vi, beforeEach } from 'vitest'
import { appLog } from '@/utils/appLog'

// Reset module state between tests
vi.mock('@/utils/appLog', () => ({
  appLog: {
    d: vi.fn(),
    i: vi.fn(),
    w: vi.fn(),
    e: vi.fn(),
  },
}))

describe('useWakeLock', () => {
  let mockWakeLockRequest: ReturnType<typeof vi.fn>
  let mockSentinel: { release: ReturnType<typeof vi.fn>; released: boolean; onrelease: ((...args: any[]) => void) | null }

  beforeEach(() => {
    vi.resetModules()
    vi.clearAllMocks()
    mockWakeLockRequest = vi.fn()
    mockSentinel = {
      release: vi.fn(() => { mockSentinel.released = true }),
      released: false,
      onrelease: null,
    }
    mockWakeLockRequest.mockResolvedValue(mockSentinel)

    // Reset navigator.wakeLock
    Object.defineProperty(globalThis, 'navigator', {
      value: {
        wakeLock: {
          request: mockWakeLockRequest,
        },
      },
      writable: true,
      configurable: true,
    })

    // Reset ClawBenchNative
    ;(globalThis as any).ClawBenchNative = undefined

    // Reset document visibilityState
    Object.defineProperty(document, 'visibilityState', {
      value: 'visible',
      writable: true,
      configurable: true,
    })
  })

  async function importUseWakeLock() {
    const mod = await import('@/composables/useWakeLock')
    return mod.useWakeLock()
  }

  it('acquires wake lock via Web API', async () => {
    const { held, acquire } = await importUseWakeLock()
    await acquire()
    expect(mockWakeLockRequest).toHaveBeenCalledWith('screen')
    expect(held.value).toBe(true)
  })

  it('does not acquire again if already held', async () => {
    const { acquire } = await importUseWakeLock()
    await acquire()
    mockWakeLockRequest.mockClear()
    await acquire()
    // Second acquire should be a no-op (already held)
    expect(mockWakeLockRequest).not.toHaveBeenCalled()
  })

  it('releases wake lock', async () => {
    const { held, acquire, release } = await importUseWakeLock()
    await acquire()
    expect(held.value).toBe(true)
    release()
    expect(held.value).toBe(false)
    expect(mockSentinel.release).toHaveBeenCalled()
  })

  it('releases a request that resolves after the lock was released', async () => {
    // Otherwise the screen stays on until the page goes away: the late sentinel
    // is installed with no entry in `holders`, and every later release()
    // short-circuits on `holders.delete` returning false.
    let resolveFirst: (s: typeof mockSentinel) => void = () => {}
    mockWakeLockRequest.mockReturnValueOnce(new Promise((r) => { resolveFirst = r }))

    const { held, acquire, release } = await importUseWakeLock()
    void acquire('dialog')
    // The mode is closed before the browser answers the request.
    release('dialog')
    expect(held.value).toBe(false)

    const stale = { release: vi.fn(), released: false, onrelease: null }
    resolveFirst(stale)
    await vi.waitFor(() => expect(stale.release).toHaveBeenCalled())
    expect(held.value).toBe(false)

    // A later acquire must not be blocked by a phantom lock.
    const fresh = { release: vi.fn(), released: false, onrelease: null }
    mockWakeLockRequest.mockResolvedValueOnce(fresh)
    await acquire('dialog')
    expect(held.value).toBe(true)
    release('dialog')
    expect(fresh.release).toHaveBeenCalled()
    expect(held.value).toBe(false)
  })

  it('handles unsupported browser (no navigator.wakeLock)', async () => {
    Object.defineProperty(globalThis, 'navigator', {
      value: {},
      writable: true,
      configurable: true,
    })

    const { held, acquire, release } = await importUseWakeLock()
    await acquire()
    // Should not throw, held may be false if no Android bridge either
    expect(held.value).toBe(false)
    release()
    expect(held.value).toBe(false)
  })

  it('acquires via Android bridge when Web API unavailable', async () => {
    const mockSetKeepScreenOn = vi.fn()
    ;(globalThis as any).ClawBenchNative = { setKeepScreenOn: mockSetKeepScreenOn }

    // Remove Web Wake Lock API
    Object.defineProperty(globalThis, 'navigator', {
      value: {},
      writable: true,
      configurable: true,
    })

    const { held, acquire } = await importUseWakeLock()
    await acquire()
    expect(mockSetKeepScreenOn).toHaveBeenCalledWith(true)
    expect(held.value).toBe(true)
  })

  it('releases via Android bridge', async () => {
    const mockSetKeepScreenOn = vi.fn()
    ;(globalThis as any).ClawBenchNative = { setKeepScreenOn: mockSetKeepScreenOn }

    const { acquire, release } = await importUseWakeLock()
    await acquire()
    release()
    expect(mockSetKeepScreenOn).toHaveBeenCalledWith(false)
  })

  it('re-acquires on visibility change when shouldHold is true', async () => {
    const { acquire } = await importUseWakeLock()
    await acquire()
    mockWakeLockRequest.mockClear()

    // Simulate browser auto-release (webWakeLock = null, shouldHold still true)
    // Then simulate page becoming visible again
    Object.defineProperty(document, 'visibilityState', {
      value: 'hidden',
      writable: true,
      configurable: true,
    })
    document.dispatchEvent(new Event('visibilitychange'))

    Object.defineProperty(document, 'visibilityState', {
      value: 'visible',
      writable: true,
      configurable: true,
    })
    document.dispatchEvent(new Event('visibilitychange'))

    // Wait for async _doAcquire
    await vi.waitFor(() => {
      expect(mockWakeLockRequest).toHaveBeenCalled()
    })
  })

  it('handles Web API acquire failure gracefully', async () => {
    mockWakeLockRequest.mockRejectedValue(new Error('Not allowed'))

    const { held, acquire } = await importUseWakeLock()
    await acquire()
    // Should not throw; held stays false if no Android bridge
    expect(held.value).toBe(false)
  })

  it('logs a denied request as info instead of a failure', async () => {
    // The browser answers NotAllowedError whenever the page is hidden, the OS is
    // power saving, or the permission is blocked — expected, not broken.
    mockWakeLockRequest.mockRejectedValue(
      new DOMException('Wake Lock permission request denied', 'NotAllowedError'),
    )

    const { acquire } = await importUseWakeLock()
    await acquire()
    expect(appLog.i).toHaveBeenCalledWith('WakeLock', expect.stringContaining('denied'))
    expect(appLog.w).not.toHaveBeenCalled()
  })

  it('still warns on unexpected acquire failures', async () => {
    mockWakeLockRequest.mockRejectedValue(new Error('boom'))

    const { acquire } = await importUseWakeLock()
    await acquire()
    expect(appLog.w).toHaveBeenCalledWith('WakeLock', 'Web Wake Lock acquire failed:', expect.any(Error))
    expect(appLog.i).not.toHaveBeenCalledWith('WakeLock', expect.stringContaining('denied'))
  })

  it('explains a denial only once per page', async () => {
    mockWakeLockRequest.mockRejectedValue(new DOMException('denied', 'NotAllowedError'))

    const { acquire, release } = await importUseWakeLock()
    await acquire('first')
    release('first')
    await acquire('second')
    expect(appLog.i).toHaveBeenCalledTimes(1)
  })

  it('sets held to true when Web API succeeds even without Android bridge', async () => {
    const { held, acquire } = await importUseWakeLock()
    await acquire()
    expect(held.value).toBe(true)
  })

  it('keeps the lock while another reason still holds it', async () => {
    const { held, acquire, release } = await importUseWakeLock()
    // Two features at once: AI speech and a running meeting.
    await acquire('speech')
    await acquire('meeting')

    release('speech')
    // The meeting still needs the screen: nothing may be released yet.
    expect(held.value).toBe(true)
    expect(mockSentinel.release).not.toHaveBeenCalled()

    release('meeting')
    expect(held.value).toBe(false)
    expect(mockSentinel.release).toHaveBeenCalled()
  })

  it('ignores a release from a reason that never acquired', async () => {
    const { held, acquire, release } = await importUseWakeLock()
    await acquire('meeting')

    // A stale/unbalanced release must not turn off someone else's lock.
    release('speech')
    expect(held.value).toBe(true)
  })

  it('Web API release callback clears held when shouldHold is false', async () => {
    const { held, acquire } = await importUseWakeLock()
    await acquire()
    expect(held.value).toBe(true)

    // The sentinel's onrelease callback is set during acquire
    // Simulate the browser releasing the lock (e.g. tab hidden)
    // First, we need to release via our API so shouldHold = false
    // Then trigger the browser's onrelease
    const { release } = await importUseWakeLock()
    release()
    expect(held.value).toBe(false)
  })
})
