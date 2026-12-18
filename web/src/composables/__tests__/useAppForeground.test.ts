import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

describe('useAppForeground', () => {
  const originalSetAppForeground = (window as unknown as { __setAppForeground?: unknown }).__setAppForeground
  const originalAppResume = (window as unknown as { __clawbenchAppResume?: unknown }).__clawbenchAppResume
  const originalAddEventListener = document.addEventListener
  // Deterministic clock for the resume dedupe window. A real spy (not fake
  // timers) so the dynamically imported module sees it. Recreated per test
  // because afterEach restores all mocks.
  let nowSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    // Fresh module state for each test by resetting the global signal and
    // listeners.
    vi.resetModules()
    nowSpy = vi.spyOn(Date, 'now').mockReturnValue(1_000_000)
  })

  afterEach(() => {
    const w = window as unknown as { __setAppForeground?: unknown; __clawbenchAppResume?: unknown }
    if (originalSetAppForeground === undefined) {
      delete w.__setAppForeground
    } else {
      w.__setAppForeground = originalSetAppForeground
    }
    if (originalAppResume === undefined) {
      delete w.__clawbenchAppResume
    } else {
      w.__clawbenchAppResume = originalAppResume
    }
    document.addEventListener = originalAddEventListener
    vi.restoreAllMocks()
  })

  it('starts with app in the foreground', async () => {
    const { useAppForeground: useFG } = await import('../useAppForeground')
    const { appInForeground } = useFG()
    expect(appInForeground.value).toBe(true)
  })

  it('installs the native bridges UNCONDITIONALLY (no pre-existing function required)', async () => {
    // Regression: the bridges used to be installed behind
    // `if (typeof window.__setAppForeground === 'function')`. Since the native
    // host only ever CALLS the global (guarded by the same typeof check) and
    // never defines it, neither side ever created it — the bridge silently
    // never worked, so the Android foreground re-sync never ran. Nothing is
    // pre-seeded here on purpose: the composable must be the one to define them.
    const w = window as unknown as { __setAppForeground?: unknown; __clawbenchAppResume?: unknown }
    delete w.__setAppForeground
    delete w.__clawbenchAppResume

    const { useAppForeground: useFG } = await import('../useAppForeground')
    useFG()

    expect(typeof w.__setAppForeground).toBe('function')
    expect(typeof w.__clawbenchAppResume).toBe('function')
  })

  it('picks up the native host foreground signal (Android onPause/onResume bridge)', async () => {
    const { useAppForeground: useFG } = await import('../useAppForeground')
    const { appInForeground } = useFG()

    // The composable installs itself as the global handler, so the injected
    // function IS the bridge that Android MainActivity.onPause/onResume calls.
    const bridge = (window as unknown as { __setAppForeground: (fg: boolean) => void }).__setAppForeground
    expect(bridge).toBeTypeOf('function')

    // Simulate Android MainActivity.onPause() pushing background state.
    bridge(false)
    expect(appInForeground.value).toBe(false)

    // onResume pushes foreground state.
    bridge(true)
    expect(appInForeground.value).toBe(true)
  })

  it('falls back to document.visibilityState when no native bridge exists', async () => {
    // No native host: the composable installs its own bridges, but nothing
    // external calls them, so the Page Visibility API must drive the state.
    let visibilityHandler: (() => void) | null = null
    document.addEventListener = vi.fn((type: string, handler: EventListenerOrEventListenerObject) => {
      if (type === 'visibilitychange') visibilityHandler = handler as () => void
    }) as typeof document.addEventListener

    const { useAppForeground: useFG } = await import('../useAppForeground')
    const { appInForeground } = useFG()

    expect(appInForeground.value).toBe(true)

    // Simulate the page going hidden (e.g. desktop browser tab backgrounded).
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    visibilityHandler?.()
    expect(appInForeground.value).toBe(false)

    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    visibilityHandler?.()
    expect(appInForeground.value).toBe(true)
  })

  it('does NOT fire onAppResume when the app goes to the background', async () => {
    // Backgrounding must never run the resume work (re-sync / mark-read) — the
    // floating status window needs the unread badge to survive while the app is
    // away. Only the state flips.
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    const { appInForeground } = useFG()

    let resumes = 0
    onAppResume(() => { resumes++ })

    const bridge = (window as unknown as { __setAppForeground: (fg: boolean) => void }).__setAppForeground
    bridge(false)

    expect(resumes).toBe(0)
    expect(appInForeground.value).toBe(false)
  })

  it('fires onAppResume on every resume, even when the state never left the foreground', async () => {
    // Regression for the reported symptom: Android freezes the WebView while
    // paused, so the onPause JS call can be dropped entirely. The state is then
    // still `true` on return — a state-transition listener never fires and the
    // session is never re-synced. The resume signal must not be gated on a
    // transition.
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    const { appInForeground } = useFG()

    let resumes = 0
    onAppResume(() => { resumes++ })

    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume
    expect(resumeBridge).toBeTypeOf('function')

    // No preceding background notification at all — state is still true.
    expect(appInForeground.value).toBe(true)
    resumeBridge()
    expect(resumes).toBe(1)

    // A second genuine resume still fires (past the dedupe window).
    nowSpy.mockReturnValue(Date.now() + 5000)
    resumeBridge()
    expect(resumes).toBe(2)
  })

  it('fires onAppResume from a visibilitychange alone (the desktop/Electron path)', async () => {
    // Desktop browsers and the Electron shell have no native bridge, so the
    // Page Visibility API is their ONLY resume source. This must be pinned on
    // its own: a test that fires the native bridge first and merely asserts the
    // second signal was collapsed cannot tell "visibilitychange fires a resume"
    // from "visibilitychange does nothing at all" — the native call alone
    // already satisfies the count.
    let visibilityHandler: (() => void) | null = null
    document.addEventListener = vi.fn((type: string, handler: EventListenerOrEventListenerObject) => {
      if (type === 'visibilitychange') visibilityHandler = handler as () => void
    }) as typeof document.addEventListener

    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    const { appInForeground } = useFG()

    let resumes = 0
    onAppResume(() => { resumes++ })

    // No native bridge is invoked anywhere in this test.
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    expect(appInForeground.value).toBe(true)
    visibilityHandler?.()

    expect(resumes).toBe(1)
  })

  it('collapses a native resume immediately followed by a visibilitychange resume', async () => {
    // Android can produce both signals for one resume (the native hook, plus a
    // visibilitychange when the WebView did manage to flip to hidden). Firing
    // the re-sync twice would double the refresh work for no benefit.
    let visibilityHandler: (() => void) | null = null
    document.addEventListener = vi.fn((type: string, handler: EventListenerOrEventListenerObject) => {
      if (type === 'visibilitychange') visibilityHandler = handler as () => void
    }) as typeof document.addEventListener

    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    let resumes = 0
    onAppResume(() => { resumes++ })

    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume
    resumeBridge()
    visibilityHandler?.()

    expect(resumes).toBe(1)
  })

  it('reports afterHide for a resume that follows a real background round trip', async () => {
    // The chat session keys its rebuild on this: a resume behind a real hide
    // means the DOM may have gone stale while the page was away.
    let visibilityHandler: (() => void) | null = null
    document.addEventListener = vi.fn((type: string, handler: EventListenerOrEventListenerObject) => {
      if (type === 'visibilitychange') visibilityHandler = handler as () => void
    }) as typeof document.addEventListener

    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: boolean[] = []
    onAppResume(({ afterHide }) => { seen.push(afterHide) })

    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    visibilityHandler?.()
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    visibilityHandler?.()

    expect(seen).toEqual([true])
  })

  it('reports afterHide=false when nothing was ever hidden (a notification click on an open window)', async () => {
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: boolean[] = []
    onAppResume(({ afterHide }) => { seen.push(afterHide) })

    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume
    resumeBridge()
    expect(seen).toEqual([false])

    // Once reported, the flag is cleared — the next resume with nothing hidden
    // behind it must not claim a round trip it already reported.
    nowSpy.mockReturnValue(Date.now() + 5000)
    resumeBridge()
    expect(seen).toEqual([false, false])
  })

  it('does not lose a hide/show pair that fits inside the resume dedupe window', async () => {
    // The whole reason the flag lives in this composable instead of in a
    // consumer: a round trip faster than RESUME_DEDUPE_MS never fires a resume
    // of its own, so a consumer tracking visibility itself would get a different
    // answer depending on how fast the user switched away and back. The hide is
    // still reported on the next resume that does fire.
    let visibilityHandler: (() => void) | null = null
    document.addEventListener = vi.fn((type: string, handler: EventListenerOrEventListenerObject) => {
      if (type === 'visibilitychange') visibilityHandler = handler as () => void
    }) as typeof document.addEventListener

    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: boolean[] = []
    onAppResume(({ afterHide }) => { seen.push(afterHide) })

    // First resume: no hide behind it.
    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume
    resumeBridge()
    expect(seen).toEqual([false])

    // Hide + show immediately, all inside the 1s window: the resume itself is
    // suppressed, but the hide must survive.
    Object.defineProperty(document, 'visibilityState', { value: 'hidden', configurable: true })
    visibilityHandler?.()
    Object.defineProperty(document, 'visibilityState', { value: 'visible', configurable: true })
    nowSpy.mockReturnValue(Date.now() + 500)
    visibilityHandler?.()
    expect(seen).toEqual([false])

    // The next resume past the window carries the missed round trip.
    nowSpy.mockReturnValue(Date.now() + 5000)
    resumeBridge()
    expect(seen).toEqual([false, true])
  })

  it('treats the native background bridge as a real hide (Android WebView does not flip visibilityState)', async () => {
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: boolean[] = []
    onAppResume(({ afterHide }) => { seen.push(afterHide) })

    const bridge = (window as unknown as { __setAppForeground: (fg: boolean) => void }).__setAppForeground
    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume
    bridge(false)
    // onResume is the separate native hook — setAppForeground(true) only flips
    // the state and fires nothing.
    nowSpy.mockReturnValue(Date.now() + 5000)
    resumeBridge()
    expect(seen).toEqual([true])
  })

  it('passes light=true when the native host says it came back from the browser page', async () => {
    // 从浏览器页面回来：网页只是被另一页盖住、没被系统冻结，事件一条没丢。
    // 监听者据此只做轻量同步（刷未读 / 检查连接），不做整套重建。
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: Array<{ afterHide: boolean; light?: boolean }> = []
    onAppResume((info) => { seen.push(info) })

    const resumeBridge = (window as unknown as {
      __clawbenchAppResume: (info?: { light?: boolean }) => void
    }).__clawbenchAppResume
    resumeBridge({ light: true })

    expect(seen.length).toBe(1)
    expect(seen[0].light).toBe(true)
  })

  it('does NOT set light when the native host reports a plain resume', async () => {
    // 普通恢复（从别的 App / 后台回来）必须保持整套同步，不能误判成轻量。
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    const seen: Array<{ afterHide: boolean; light?: boolean }> = []
    onAppResume((info) => { seen.push(info) })

    const resumeBridge = (window as unknown as {
      __clawbenchAppResume: (info?: { light?: boolean }) => void
    }).__clawbenchAppResume
    resumeBridge()

    expect(seen.length).toBe(1)
    expect(seen[0].light).toBeUndefined()
  })

  it('unsubscribed resume listeners stop receiving notifications', async () => {
    const { useAppForeground: useFG, onAppResume } = await import('../useAppForeground')
    useFG()

    let resumes = 0
    const unsubscribe = onAppResume(() => { resumes++ })
    const resumeBridge = (window as unknown as { __clawbenchAppResume: () => void }).__clawbenchAppResume

    resumeBridge()
    expect(resumes).toBe(1)

    unsubscribe()
    nowSpy.mockReturnValue(Date.now() + 5000)
    resumeBridge()
    expect(resumes).toBe(1)
  })
})
