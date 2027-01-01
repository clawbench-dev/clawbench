import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'

// Mock dependencies before importing useGlobalEvents
const mockShowBrowserNotification = vi.fn()
vi.mock('@/composables/useNotification', () => ({
    showBrowserNotification: (...args: unknown[]) => mockShowBrowserNotification(...args),
}))

const mockPlayNotificationSound = vi.fn()
const mockPlayImmediateNotificationSound = vi.fn()
vi.mock('@/composables/useNotificationSound', () => ({
    playNotificationSound: () => mockPlayNotificationSound(),
    playImmediateNotificationSound: () => mockPlayImmediateNotificationSound(),
}))

// The in-app surface for meeting events. Mocked rather than driven through the
// real composable so the assertion is "the toast was raised", not "some module
// state changed" — the real one also arms an auto-dismiss timer.
const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
    useToast: () => ({ show: (...args: unknown[]) => mockToastShow(...args) }),
}))

vi.mock('@/composables/useLocale', () => ({
    gt: (key: string) => key, // Return key itself for test assertions
}))

// NOTE: forgeEventLabels is deliberately NOT mocked. An earlier version mocked
// eventKindLabel/unreadReasonLabel to echo their inputs, which made the title
// assertions structurally clean but blind to a real defect: "pipeline" had no
// KIND_LABEL_KEYS entry and rendered as the raw English token in a Chinese
// title. The mock accepted anything, so the test passed. Assert against the
// real helpers and the real i18n keys.
//
// STORAGE_KEY is part of the module's public surface — useSettingsConfig reads
// it at import time — so the mock must expose it alongside the default export.
vi.mock('@/i18n', () => ({
    STORAGE_KEY: 'clawbench-locale',
    default: {
        global: {
            t: (key: string) => key,
            locale: { value: 'zh' },
        },
    },
}))

// Mock the native bridge — the Web frontend must keep the Android device cursor
// in sync with the in-memory cursor so background push doesn't re-deliver
// terminal events the user already saw in the foreground.
const mockUpdateLastSeenEventId = vi.fn()
const mockDismissEventNotification = vi.fn()
// 安卓壳新增的「整个 App 还在前台吗」——默认没有这个方法（老壳 / 桌面壳），
// 需要它的用例自己改这个函数。
const mockIsAppInForeground = vi.fn<() => boolean | undefined>(() => undefined)
vi.mock('@/utils/clawbenchNative', () => ({
    getNative: () => ({
        updateLastSeenEventId: (...args: unknown[]) => mockUpdateLastSeenEventId(...args),
        dismissEventNotification: (...args: unknown[]) => mockDismissEventNotification(...args),
        isAppInForeground: () => mockIsAppInForeground(),
    }),
}))

// Mutable flag for app mode — use plain object since vi.mock is hoisted
const appModeState = { value: false }
// Electron shell flag. Both isAppMode and isDesktopApp are true in the desktop
// shell; only isAppMode is true on Android. The visibility handler must not
// disconnect the WS when isDesktopApp is set.
const desktopAppState = { value: false }
vi.mock('@/composables/useAppMode', () => ({
    useAppMode: () => ({
        isAppMode: { get value() { return appModeState.value }, set value(v: boolean) { appModeState.value = v } },
        isDesktopApp: { get value() { return desktopAppState.value }, set value(v: boolean) { desktopAppState.value = v } },
    }),
}))

// Capture the resume listeners registered by useGlobalEvents. On Android the
// native onResume bridge fires this unconditionally, whereas the Page
// Visibility API (visibilitychange) is NOT reliably delivered by the WebView —
// so the WS layer must recover from this signal, not only from visibilitychange.
const resumeListeners: Array<() => void> = []
vi.mock('@/composables/useAppForeground', () => ({
    useAppForeground: () => ({ appInForeground: { value: true } }),
    onAppResume: (cb: () => void) => {
        resumeListeners.push(cb)
        return () => {
            const i = resumeListeners.indexOf(cb)
            if (i !== -1) resumeListeners.splice(i, 1)
        }
    },
}))

function fireAppResume() {
    for (const cb of [...resumeListeners]) cb()
}


import {
    useGlobalEvents,
    getClientId,
    _seedLastSeenEventIdForTesting,
    _getLastSeenEventIdForTesting,
} from '@/composables/useGlobalEvents'
import {
    setHostedMeetingToken,
    setVisibleMeetingToken,
    _resetMeetingVisibilityForTest,
} from '@/utils/meetingVisibility'
import { appLog } from '@/utils/appLog'

// Mock WebSocket that captures constructor calls
let mockWsInstances: MockWebSocket[] = []

class MockWebSocket {
    static CONNECTING = 0
    static OPEN = 1
    static CLOSING = 2
    static CLOSED = 3

    url: string
    readyState: number = MockWebSocket.CONNECTING
    onopen: ((ev: Event) => void) | null = null
    onmessage: ((ev: MessageEvent) => void) | null = null
    onclose: ((ev: CloseEvent) => void) | null = null
    onerror: ((ev: Event) => void) | null = null
    sentMessages: string[] = []

    constructor(url: string) {
        this.url = url
        mockWsInstances.push(this)
    }

    send(data: string) {
        this.sentMessages.push(data)
    }

    close() {
        this.readyState = MockWebSocket.CLOSED
        this.onclose?.(new CloseEvent('close'))
    }

    // Simulate receiving a message from server
    receive(data: object) {
        this.onmessage?.(new MessageEvent('message', { data: JSON.stringify(data) }))
    }

    // Simulate connection open
    simulateOpen() {
        this.readyState = MockWebSocket.OPEN
        this.onopen?.(new Event('open'))
    }
}

function getLatestWs(): MockWebSocket {
    return mockWsInstances[mockWsInstances.length - 1]
}

// Unique ID counter to avoid cross-test dedup conflicts
let idCounter = 0
function nextId(): string {
    return `evt_test_${++idCounter}`
}

// Mirrors of the module's internal timings (useGlobalEvents.ts). Kept in sync
// by the assertions themselves: a timing change that breaks the intent of
// these tests should fail them, not silently pass.
const CHECK = 5000
const HANDSHAKE_TIMEOUT = 15000
const MESSAGE_STALE = 60000
const RECONNECT_BASE_DELAY = 2000
// Resume pacing (useGlobalEvents.ts RESUME_* constants).
const RESUME_CHECK = 1000
const RESUME_HANDSHAKE_TIMEOUT = 6000
const RESUME_BASE_DELAY = 500
// Foreground probe: one ping, one pong, this long.
const PROBE_TIMEOUT = 1500

describe('useGlobalEvents', () => {
    let originalWebSocket: typeof WebSocket
    let events: ReturnType<typeof useGlobalEvents>
    let events2: ReturnType<typeof useGlobalEvents>

    beforeEach(() => {
        mockWsInstances = []
        mockShowBrowserNotification.mockReset()
        mockPlayNotificationSound.mockReset()
        mockPlayImmediateNotificationSound.mockReset()
        mockUpdateLastSeenEventId.mockReset()
        mockDismissEventNotification.mockReset()
        mockIsAppInForeground.mockReset()
        mockIsAppInForeground.mockReturnValue(undefined)
        mockToastShow.mockReset()
        _resetMeetingVisibilityForTest()
        appModeState.value = false  // Default to browser mode
        desktopAppState.value = false  // Default to non-desktop (Android/web)
        originalWebSocket = globalThis.WebSocket
        globalThis.WebSocket = MockWebSocket as any
        events = useGlobalEvents()
        events2 = undefined as any
    })

    afterEach(() => {
        events.destroy()
        events2?.destroy()
        globalThis.WebSocket = originalWebSocket
        // Every heartbeat/watchdog case installs fake timers and only restored
        // them on its last line — an assertion failure mid-test left the whole
        // rest of the file running on a frozen clock. Restoring here makes that
        // impossible regardless of where a case dies.
        vi.useRealTimers()
        // Several cases below redefine `document.visibilityState` to 'hidden'
        // and the DOM offers no way to reset it. Without this every later case
        // sees a permanently hidden document, which silently disables every
        // "is the user looking at it" gate (the meeting notifications are the
        // first feature to depend on one, and they failed exactly here).
        // Deleting the own property restores jsdom's prototype getter.
        delete (document as unknown as Record<string, unknown>).visibilityState
    })

    function connectAndGetWs(): MockWebSocket {
        events.connect()
        const ws = getLatestWs()
        ws.simulateOpen()
        return ws
    }

    function connectAndGetWs2(ev: ReturnType<typeof useGlobalEvents>): MockWebSocket {
        ev.connect()
        const ws = getLatestWs()
        ws.simulateOpen()
        return ws
    }

    describe('event dedup', () => {
        it('should not dispatch duplicate events with same ID', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            const id = nextId()
            const eventData = { session_id: 's1', status: 'completed' }
            ws.receive({ type: 'event', id, event: 'session_update', data: eventData })
            ws.receive({ type: 'event', id, event: 'session_update', data: eventData })

            expect(handler).toHaveBeenCalledTimes(1)
        })

        it('should dispatch events with different IDs', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: {} })
            ws.receive({ type: 'event', id: nextId(), event: 'task_update', data: {} })

            expect(handler).toHaveBeenCalledTimes(2)
        })

        it('should dispatch events without ID (no dedup)', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', event: 'session_update', data: {} })
            ws.receive({ type: 'event', event: 'session_update', data: {} })

            expect(handler).toHaveBeenCalledTimes(2)
        })
    })

    describe('ping/pong', () => {
        it('should send pong when receiving ping', () => {
            const ws = connectAndGetWs()

            ws.receive({ type: 'ping' })

            expect(ws.sentMessages).toContainEqual(JSON.stringify({ type: 'pong' }))
        })
    })

    describe('heartbeat', () => {
        const CHECK = 5000
        const STALE = 60000

        it('reconnects when no message arrives within the stale window', () => {
            vi.useFakeTimers()
            const ws = connectAndGetWs()
            // Advance past the stale window with nothing delivered.
            vi.advanceTimersByTime(STALE + CHECK)
            // Should have force-disconnected and scheduled a reconnect.
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
            vi.useRealTimers()
        })

        it('does not disconnect while pings arrive regularly', () => {
            vi.useFakeTimers()
            const ws = connectAndGetWs()
            // Deliver pings at an interval below the stale window.
            for (let i = 0; i < 20; i++) {
                vi.advanceTimersByTime(CHECK)
                ws.receive({ type: 'ping' })
            }
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
            vi.useRealTimers()
        })

        it('resets staleness on each message (a single delayed message does not trip it)', () => {
            vi.useFakeTimers()
            const ws = connectAndGetWs()
            // Advance near the stale threshold then deliver a ping — the timer restarts.
            vi.advanceTimersByTime(STALE - 1000)
            ws.receive({ type: 'ping' })
            // Advancing past the original threshold must NOT disconnect now.
            vi.advanceTimersByTime(2000)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
            // But without further messages it eventually reconnects.
            vi.advanceTimersByTime(MESSAGE_STALE + CHECK)
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
            vi.useRealTimers()
        })

        it('treats real events as liveness — pings are not required', () => {
            // The server pings every 30s, but an active session pushes events far
            // more often. Both refresh the same timestamp, so a busy connection
            // never looks stale just because a ping was missed.
            vi.useFakeTimers()
            const ws = connectAndGetWs()
            for (let i = 0; i < 5; i++) {
                vi.advanceTimersByTime(CHECK)
                ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { status: 'running' } })
            }
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
            vi.useRealTimers()
        })
    })

    describe('event cursor', () => {
        it('收到终态事件时同步安卓设备游标，非终态不同步', () => {
            const ws = connectAndGetWs()

            // Terminal event (session completed) → native cursor must advance.
            const terminalId = nextId()
            ws.receive({ type: 'event', id: terminalId, event: 'session_update', data: { status: 'completed' } })
            expect(mockUpdateLastSeenEventId).toHaveBeenLastCalledWith(terminalId)

            // Non-terminal event → no native sync.
            mockUpdateLastSeenEventId.mockClear()
            const runningId = nextId()
            ws.receive({ type: 'event', id: runningId, event: 'session_update', data: { status: 'running' } })
            expect(mockUpdateLastSeenEventId).not.toHaveBeenCalled()
        })

        it('task 终态事件同样同步安卓设备游标', () => {
            const ws = connectAndGetWs()

            const taskId = nextId()
            ws.receive({ type: 'event', id: taskId, event: 'task_update', data: { status: 'failed' } })
            expect(mockUpdateLastSeenEventId).toHaveBeenLastCalledWith(taskId)
        })
    })

    describe('native notification dismissal on read', () => {
        it('session read dismisses the native notification', () => {
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'read' },
            })

            expect(mockDismissEventNotification).toHaveBeenCalledWith('', 's1')
        })

        it('task read dismisses the native notification by task id', () => {
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '7', status: 'read' },
            })

            expect(mockDismissEventNotification).toHaveBeenCalledWith('7', '')
        })

        it('does not dismiss for non-read statuses', () => {
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { session_id: 's1', status: 'completed' } })
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { session_id: 's1', status: 'running' } })
            ws.receive({ type: 'event', id: nextId(), event: 'task_update', data: { task_id: '7', status: 'failed' } })

            expect(mockDismissEventNotification).not.toHaveBeenCalled()
        })
    })

    describe('onEvent handler management', () => {
        it('should unsubscribe handler when returned function is called', () => {
            const handler = vi.fn()
            const unsub = events.onEvent(handler)
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: {} })
            expect(handler).toHaveBeenCalledTimes(1)

            unsub()
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: {} })
            expect(handler).toHaveBeenCalledTimes(1) // not called again
        })

        it('should dispatch to multiple handlers', () => {
            const handler1 = vi.fn()
            const handler2 = vi.fn()
            events.onEvent(handler1)
            events.onEvent(handler2)
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: {} })

            expect(handler1).toHaveBeenCalledTimes(1)
            expect(handler2).toHaveBeenCalledTimes(1)
        })
    })

    describe('event handler receives correct data', () => {
        it('should pass event name and data to handler', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            const data = { session_id: 's1', status: 'completed', has_new_messages: true }
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data })

            expect(handler).toHaveBeenCalledWith('session_update', data)
        })

        it('should handle task_update events', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            const data = { task_id: 't1', status: 'completed' }
            ws.receive({ type: 'event', id: nextId(), event: 'task_update', data })

            expect(handler).toHaveBeenCalledWith('task_update', data)
        })
    })

    describe('malformed messages', () => {
        it('should ignore non-JSON messages', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            ws.onmessage?.(new MessageEvent('message', { data: 'not json' }))

            expect(handler).not.toHaveBeenCalled()
        })

        it('should ignore messages with unknown type', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            ws.receive({ type: 'unknown_type' })

            expect(handler).not.toHaveBeenCalled()
        })
    })

    describe('connect/disconnect', () => {
        it('should create WebSocket on connect', () => {
            const beforeCount = mockWsInstances.length
            events.connect()
            expect(mockWsInstances.length).toBeGreaterThan(beforeCount)
        })

        it('should close WebSocket on disconnect', () => {
            const ws = connectAndGetWs()
            events.disconnect()
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
        })
    })

    // ISS-192: destroy() must clear handlers and state to prevent stale closures
    // from firing after SPA hot project switch.
    describe('destroy clears state', () => {
        it('should clear handlers on destroy so they do not fire on reconnect', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            events.destroy()

            // After destroy, re-init and connect
            events2 = useGlobalEvents()
            const ws = connectAndGetWs2(events2)

            // The old handler should NOT fire for new events
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: {} })
            expect(handler).not.toHaveBeenCalled()

            events2.destroy()
        })

        it('should clear processedEventIds on destroy', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            const id = nextId()
            ws.receive({ type: 'event', id, event: 'session_update', data: {} })
            expect(handler).toHaveBeenCalledTimes(1)

            events.destroy()

            // After destroy + re-init, same event ID should not be deduped
            events2 = useGlobalEvents()
            const handler2 = vi.fn()
            events2.onEvent(handler2)
            const ws2 = connectAndGetWs2(events2)
            ws2.receive({ type: 'event', id, event: 'session_update', data: {} })
            expect(handler2).toHaveBeenCalledTimes(1)

            events2.destroy()
        })
    })

    describe('visibility change', () => {
        it('should disconnect WebSocket on background in app mode', () => {
            appModeState.value = true  // App mode: disconnect on background
            // init() registers the visibility change handler
            events.init()
            const ws = connectAndGetWs()

            // Simulate going to background — should disconnect in app mode
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // WebSocket should be closed (app mode always disconnects on background)
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
        })

        it('should keep WebSocket alive on background in browser mode', () => {
            appModeState.value = false  // Browser mode: keep WS alive for notifications
            events.init()
            const ws = connectAndGetWs()

            // Simulate going to background
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // WebSocket should still be open (browser mode keeps WS alive)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
        })

        it('should keep WebSocket alive on background in the Electron desktop shell', () => {
            // Regression: the Electron shell reports isNativeApp() === true, so
            // isAppMode is true there too. If the visibility handler keyed only
            // on isAppMode it would drop the socket on minimize, and since
            // every notification is produced from a WS event, minimizing the
            // window would mean no notifications at all.
            appModeState.value = true
            desktopAppState.value = true
            events.init()
            const ws = connectAndGetWs()

            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // Socket must survive minimization (desktop is not Android).
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
        })

        it('should still disconnect on background on Android (no desktop flag)', () => {
            // Guard against over-correcting: the Android path must keep its
            // background-suspension behaviour.
            appModeState.value = true
            desktopAppState.value = false
            events.init()
            const ws = connectAndGetWs()

            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
        })

        it('keeps the socket when the app is still in front (Android browser page covers the WebView)', () => {
            // 安卓上浏览器是独立的一页（BrowserActivity）：打开它会让主界面走
            // onPause、visibilitychange 变 hidden，但整个 App 还在前台。照旧规则
            // 断连的代价：服务端清掉浏览器认领，AI 的 browser_* 命令再没人接。
            appModeState.value = true
            desktopAppState.value = false
            mockIsAppInForeground.mockReturnValue(true)
            events.init()
            const ws = connectAndGetWs()

            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            expect(ws.readyState).toBe(MockWebSocket.OPEN)
        })

        it('should reconnect on foreground after background', () => {
            appModeState.value = true  // App mode for disconnect behavior
            events.init()
            const ws = connectAndGetWs()

            // Go to background (disconnects)
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)

            // Come back to foreground
            Object.defineProperty(document, 'visibilityState', {
                value: 'visible',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // A new WebSocket should be created
            const newWs = getLatestWs()
            expect(newWs).not.toBe(ws)
        })

        it('should reset reconnect state atomically on foreground (no stale disabled)', () => {
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()

            // Go to background — disconnect + disable reconnect
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)

            // Simulate onclose firing after disconnect (normal behavior)
            // Before the fix, reconnect was disabled and the onclose handler
            // would not schedule reconnect. Now, on foreground we always reset.
            ws.onclose?.(new CloseEvent('close'))

            // Come back to foreground
            Object.defineProperty(document, 'visibilityState', {
                value: 'visible',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // A new WebSocket should be created — reconnect.reset() was called
            // atomically in the visible branch, so disabled state is cleared.
            const newWs = getLatestWs()
            expect(newWs).not.toBe(ws)

            // Verify reconnect is not disabled by simulating a failed connect:
            // if the new WS closes, shouldReconnect() should return true
            newWs.onclose?.(new CloseEvent('close'))
            // With the old code, reconnect was disabled and would never retry.
            // With the new code, reconnect.reset() in the visible branch
            // ensures the reconnect system is always ready on foreground.
            expect(events.wsStatus.value).not.toBe('disconnected') // should be 'reconnecting'
        })

        it('foreground always resets reconnect even if WS was already connected', () => {
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()

            // Go to background
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // Come back to foreground
            Object.defineProperty(document, 'visibilityState', {
                value: 'visible',
                writable: true,
                configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // A new WebSocket was created — verify reconnect is not stuck
            // in disabled state by checking that if the new WS fails,
            // reconnect.shouldReconnect() returns true (not disabled).
            const newWs = getLatestWs()
            expect(newWs).not.toBe(ws)
            // Simulate connection failure — onclose should schedule reconnect
            newWs.onclose?.(new CloseEvent('close'))
            // wsStatus should be 'reconnecting' (not stuck at 'disconnected'
            // with disabled=true as in the old code)
            expect(events.wsStatus.value).toBe('reconnecting')
        })
    })

    describe('diagnostic logging', () => {
        // These lines are the only thing a field report from a real device gives
        // us. They are asserted so a refactor cannot quietly drop the evidence
        // that took several rounds of "still stuck after background" to identify.
        it('records the close code and reason on ws.onclose', () => {
            const warn = vi.spyOn(appLog, 'w').mockImplementation(() => {})
            try {
                events.init()
                const ws = connectAndGetWs()
                ws.readyState = MockWebSocket.CLOSED
                // "replaced" is the exact reason internal/ws/manager.go sends when
                // another connection takes over this client_id.
                ws.onclose?.(new CloseEvent('close', {
                    code: 1000, reason: 'replaced', wasClean: true,
                }))

                const lines = warn.mock.calls.map(c => String(c[1]))
                expect(lines.some(l => l.includes('close code=1000 reason=replaced')
                    && l.includes('clean=true'))).toBe(true)
            } finally {
                warn.mockRestore()
            }
        })

        it('records the resume verdict and the socket it judged', () => {
            const info = vi.spyOn(appLog, 'i').mockImplementation(() => {})
            try {
                appModeState.value = true
                events.init()
                connectAndGetWs()

                fireAppResume()

                const lines = info.mock.calls.map(c => String(c[1]))
                // A live socket is asked, not rebuilt: the verdict line must show
                // both the probe decision and mobileApp=true.
                expect(lines.some(l => l.includes('resume: verdict=probe')
                    && l.includes('mobileApp=true'))).toBe(true)
            } finally {
                info.mockRestore()
            }
        })
    })

    // Reported symptom: on Android the app sometimes shows "连接断开，正在重连…"
    // and never recovers until the app is force-quit and relaunched. The
    // background branch (app mode) calls reconnect.disable(), which is STICKY —
    // only reset() clears it. reset() lived exclusively in the
    // `visibilitychange === 'visible'` branch, but Android WebView does not
    // reliably deliver visibilitychange (the repo already documents this and
    // added an unconditional native resume hook for exactly that reason).
    // When the visible event never arrives, the socket stays dead forever:
    // onclose/heartbeat all gate on shouldReconnect(), which is false while
    // disabled. Relaunching the app re-runs init() -> connect(), which is why
    // that "fixes" it. The WS layer must therefore also recover from the
    // reliable native resume signal.
    describe('app resume recovery (Android native bridge)', () => {
        it('reconnects on app resume when visibilitychange never fires', () => {
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()

            // Background: disconnect + sticky reconnect.disable()
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden', writable: true, configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)

            // Simulate the dropped onclose (WebView frozen while paused).
            ws.onclose?.(new CloseEvent('close'))

            // Return to foreground: the native onResume bridge fires, but NO
            // visibilitychange is delivered (the WebView never flipped to
            // hidden, so there is no transition to report).
            fireAppResume()

            const newWs = getLatestWs()
            expect(newWs).not.toBe(ws)
            newWs.simulateOpen()
            expect(events.wsStatus.value).toBe('connected')
        })

        it('clears the sticky reconnect-disable flag on app resume', () => {
            // The disabled flag is what makes the failure permanent. After a
            // resume the reconnect system must be armed again: a subsequent
            // socket failure has to schedule a retry (wsStatus -> reconnecting)
            // rather than sitting at 'disconnected' forever.
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()

            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden', writable: true, configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            // Resume with the socket already torn down (no visibilitychange).
            ws.onclose?.(new CloseEvent('close'))
            fireAppResume()

            const resumedWs = getLatestWs()
            expect(resumedWs).not.toBe(ws)
            // The resumed connection fails — reconnect must be armed.
            resumedWs.onclose?.(new CloseEvent('close'))
            expect(events.wsStatus.value).toBe('reconnecting')
        })

        it('does not churn the socket when already connected on resume', () => {
            // A resume while the socket is healthy (e.g. desktop browser, or a
            // brief background the OS did not actually kill) must not tear down
            // and rebuild a working connection — that would drop live stream
            // events and re-run the whole state sync for nothing.
            events.init()
            const ws = connectAndGetWs()
            expect(events.wsStatus.value).toBe('connected')

            fireAppResume()

            expect(getLatestWs()).toBe(ws)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
        })

        it('still emits clawbench-foreground on a light resume from the browser page', () => {
            // 「从浏览器页面回来」那次是轻量恢复：不重新拨号，但前台广播必须照发
            // ——别的 composable 靠它同步自己的状态（overlay 计时器、会话重开）。
            events.init()
            const ws = connectAndGetWs()
            expect(events.wsStatus.value).toBe('connected')

            let foregroundEvents = 0
            const onForeground = () => { foregroundEvents++ }
            window.addEventListener('clawbench-foreground', onForeground)
            try {
                // 轻量恢复：回调收到 { light: true }（测试里的 mock 把参数丢掉了，
                // 这里直接按真实签名调一次）。
                for (const cb of [...resumeListeners]) {
                    (cb as unknown as (info?: { light?: boolean }) => void)({ light: true })
                }
            } finally {
                window.removeEventListener('clawbench-foreground', onForeground)
            }

            expect(foregroundEvents).toBe(1)
            // 轻量恢复不该把还活着的 socket 换掉。
            expect(getLatestWs()).toBe(ws)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
        })

        it('light resume redials when the socket is silent instead of probing a dead one', () => {
            // The light branch asks the SAME classifier as every other resume
            // path. A socket that is OPEN locally but has gone silent is not
            // "alive" — probing it would cost PROBE_TIMEOUT_MS and then redial
            // anyway, and it would make the light path a second liveness
            // detector (see singleLivenessCheck.test.ts).
            vi.useFakeTimers()
            events.init()
            const ws = connectAndGetWs()
            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)

            for (const cb of [...resumeListeners]) {
                (cb as unknown as (info?: { light?: boolean }) => void)({ light: true })
            }

            // Redialled immediately — no probe was put on the wire.
            const rebuilt = getLatestWs()
            expect(rebuilt).not.toBe(ws)
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)
            vi.useRealTimers()
        })

        it('re-arms a socket that died while backgrounded in browser mode too', () => {
            // Browser/desktop: visibilitychange is reliable, but the native
            // resume signal is also a valid "we are back" cue. A socket that
            // died in the background must be revived on resume regardless.
            events.init()
            const ws = connectAndGetWs()
            ws.close() // server/network dropped it while away

            fireAppResume()

            const newWs = getLatestWs()
            expect(newWs).not.toBe(ws)
            newWs.simulateOpen()
            expect(events.wsStatus.value).toBe('connected')
        })

        it('stops reacting to resume after destroy', () => {
            events.init()
            connectAndGetWs()
            events.destroy()
            const countAfterDestroy = mockWsInstances.length

            fireAppResume()

            expect(mockWsInstances.length).toBe(countAfterDestroy)
        })
    })

    // A WebSocket can sit in CONNECTING forever: the handshake was started while
    // the app was being backgrounded (or the radio was still re-attaching), the
    // OS froze the page, and the network stack dropped it without firing either
    // onopen or onclose. Nothing else recovers from that state — the liveness
    // tick used to only inspect OPEN sockets and onclose never runs — so the
    // client stayed on "连接断开，正在重连…" until the app was force-quit and
    // relaunched. Reported exactly as "back from background, never reconnects,
    // only a restart fixes it".
    describe('stuck handshake (CONNECTING forever)', () => {
        it('abandons a handshake that neither opens nor closes, then retries', () => {
            vi.useFakeTimers()
            events.init()
            const stuck = getLatestWs()
            expect(stuck.readyState).toBe(MockWebSocket.CONNECTING)

            // Nothing happens before the handshake bound elapses.
            vi.advanceTimersByTime(HANDSHAKE_TIMEOUT - CHECK)
            expect(stuck.readyState).toBe(MockWebSocket.CONNECTING)
            expect(mockWsInstances).toHaveLength(1)

            // Past it, the stuck socket is dropped and a retry is scheduled.
            // (+ one extra tick: the bound is exclusive, so the tick that lands
            // exactly on it must not act.)
            vi.advanceTimersByTime(CHECK * 2)
            expect(stuck.readyState).toBe(MockWebSocket.CLOSED)

            // ...and the retry actually dials a new socket.
            vi.advanceTimersByTime(RECONNECT_BASE_DELAY)
            expect(mockWsInstances.length).toBeGreaterThan(1)
            expect(events.wsStatus.value).toBe('reconnecting')

            vi.useRealTimers()
        })

        it('leaves a handshake that opens in time alone', () => {
            vi.useFakeTimers()
            events.init()
            const ws = getLatestWs()
            vi.advanceTimersByTime(HANDSHAKE_TIMEOUT - CHECK)
            ws.simulateOpen()

            // The bound must not fire for a connection that opened.
            vi.advanceTimersByTime(HANDSHAKE_TIMEOUT * 2)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
            expect(mockWsInstances).toHaveLength(1)
            expect(events.wsStatus.value).toBe('connected')

            vi.useRealTimers()
        })

        it('does not schedule a competing retry when the socket closed on its own', () => {
            // onclose owns the retry in this case. If the liveness tick also
            // fired it would dial a second, competing connection for the same
            // client_id (which the server resolves by closing one of them).
            vi.useFakeTimers()
            events.init()
            const ws = getLatestWs()
            ws.close()
            const afterClose = mockWsInstances.length

            // The retry from onclose runs at baseDelay; the abandoned socket's
            // own handshake bound would have expired at HANDSHAKE_TIMEOUT.
            // Reaching that deadline must not have added a THIRD socket.
            vi.advanceTimersByTime(HANDSHAKE_TIMEOUT)
            expect(mockWsInstances.length).toBe(afterClose + 1)

            vi.useRealTimers()
        })

        it('restarts a stuck handshake immediately on resume instead of waiting for the next tick', () => {
            // The socket was dialled before the app went to the background and
            // is still CONNECTING on return. The timers were frozen while the
            // app was hidden (Android suspends the WebView), so the periodic
            // tick never ran during that time — advancing the wall clock WITHOUT
            // running timers is exactly that situation.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            const zombie = getLatestWs()
            expect(zombie.readyState).toBe(MockWebSocket.CONNECTING)

            vi.setSystemTime(Date.now() + HANDSHAKE_TIMEOUT * 10)
            expect(zombie.readyState).toBe(MockWebSocket.CONNECTING) // no tick ran

            fireAppResume()

            const fresh = getLatestWs()
            expect(fresh).not.toBe(zombie)
            expect(zombie.readyState).toBe(MockWebSocket.CLOSED)
            expect(fresh.readyState).toBe(MockWebSocket.CONNECTING)

            fresh.simulateOpen()
            expect(events.wsStatus.value).toBe('connected')

            vi.useRealTimers()
        })

        it('does not rebuild twice for one physical resume (double signal)', () => {
            // Android can deliver BOTH the native resume hook and a
            // visibilitychange for one resume, and those are two separate
            // listener chains (useAppForeground's dedupe does not cover this
            // pair). Rebuilding on the second call would close the socket the
            // first one just dialled, and repeated pairs could keep the
            // handshake from ever completing.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            const stale = connectAndGetWs()

            // First signal: the socket is dead (silent past the stale window),
            // so it is replaced.
            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)
            fireAppResume()
            const rebuilt = getLatestWs()
            expect(rebuilt).not.toBe(stale)
            expect(rebuilt.readyState).toBe(MockWebSocket.CONNECTING)

            // Second signal of the same resume, immediately after: the dial is
            // young, so it is left alone.
            Object.defineProperty(document, 'visibilityState', {
                value: 'visible', writable: true, configurable: true,
            })
            document.dispatchEvent(new Event('visibilitychange'))

            expect(getLatestWs()).toBe(rebuilt)
            expect(rebuilt.readyState).toBe(MockWebSocket.CONNECTING)

            vi.useRealTimers()
        })

        it('keeps a socket that answers the resume probe', () => {
            // The reported symptom: back from background, "断连" on every
            // resume. Rebuilding unconditionally tears down a live socket and
            // flips connected=false before the new handshake starts — a
            // disconnection the user sees even when nothing was wrong. A socket
            // that answers a round trip is alive; keep it.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()
            expect(events.wsStatus.value).toBe('connected')

            fireAppResume()

            // The probe is on the wire, the socket is untouched.
            expect(getLatestWs()).toBe(ws)
            expect(JSON.parse(ws.sentMessages[ws.sentMessages.length - 1])).toEqual({ type: 'ping' })

            ws.receive({ type: 'pong' })
            vi.advanceTimersByTime(PROBE_TIMEOUT * 2)

            expect(getLatestWs()).toBe(ws)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)
            expect(events.wsStatus.value).toBe('connected')

            vi.useRealTimers()
        })

        it('replaces a socket whose resume probe goes unanswered', () => {
            // The half-open case: OPEN locally, gone at the far end. The probe
            // is the only thing that can tell, and it must not cost a silence
            // window — the user is looking at the screen.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            const ws = connectAndGetWs()

            fireAppResume()
            expect(getLatestWs()).toBe(ws)

            vi.advanceTimersByTime(PROBE_TIMEOUT + 1)

            const rebuilt = getLatestWs()
            expect(rebuilt).not.toBe(ws)
            expect(ws.readyState).toBe(MockWebSocket.CLOSED)

            rebuilt.simulateOpen()
            expect(events.wsStatus.value).toBe('connected')

            vi.useRealTimers()
        })

        it('redials quickly when the resume rebuild keeps failing', () => {
            // The user is looking at the screen, so the retry ladder restarts at
            // a much shorter base delay than the normal 2s. A failed resume dial
            // must not leave the overlay up for seconds at a time.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            const stale = connectAndGetWs()

            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)
            fireAppResume()
            const first = getLatestWs()
            expect(first).not.toBe(stale)
            expect(first.readyState).toBe(MockWebSocket.CONNECTING)

            const before = mockWsInstances.length
            first.onclose?.(new CloseEvent('close'))
            vi.advanceTimersByTime(RESUME_BASE_DELAY)
            expect(mockWsInstances.length).toBe(before + 1)

            vi.useRealTimers()
        })

        it('uses a short handshake bound for the resume dial', () => {
            // A handshake started right after a resume is the one most likely to
            // hang (the radio is still re-attaching). Waiting the normal 15s for
            // it is the delay being complained about.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            connectAndGetWs()

            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)
            fireAppResume()
            const dialled = getLatestWs()
            expect(dialled.readyState).toBe(MockWebSocket.CONNECTING)

            vi.advanceTimersByTime(RESUME_HANDSHAKE_TIMEOUT + RESUME_CHECK)
            expect(dialled.readyState).toBe(MockWebSocket.CLOSED)

            vi.useRealTimers()
        })

        it('goes back to the normal cadence once the rebuilt socket opens', () => {
            // The tighter pacing is only for the resume window; a later
            // mid-session blip must use the ordinary handshake bound.
            vi.useFakeTimers()
            appModeState.value = true
            events.init()
            connectAndGetWs()

            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)
            fireAppResume()
            getLatestWs().simulateOpen()

            events.connect()
            const normal = getLatestWs()
            vi.advanceTimersByTime(RESUME_HANDSHAKE_TIMEOUT + RESUME_CHECK * 2)
            expect(normal.readyState).toBe(MockWebSocket.CONNECTING)

            vi.useRealTimers()
        })

        it('replaces a socket that is OPEN but silent past the stale window on resume', () => {
            // The half-open case: the client kept the socket across the freeze
            // while the server already dropped it. Timers were frozen too, so
            // only the resume path can notice — move the clock without ticking.
            vi.useFakeTimers()
            events.init()
            const ws = connectAndGetWs()

            vi.setSystemTime(Date.now() + MESSAGE_STALE * 2)
            expect(ws.readyState).toBe(MockWebSocket.OPEN)

            fireAppResume()

            expect(getLatestWs()).not.toBe(ws)

            vi.useRealTimers()
        })
    })

    describe('wsStatus computed', () => {
        it('returns "connected" when connected', () => {
            events.init()
            const ws = connectAndGetWs()
            expect(events.wsStatus.value).toBe('connected')
        })

        it('returns "disconnected" when not connected and not reconnecting', () => {
            expect(events.wsStatus.value).toBe('disconnected')
        })
    })

    describe('hasConnectedOnce', () => {
        it('is false before any connection', () => {
            expect(events.hasConnectedOnce.value).toBe(false)
        })

        it('becomes true after first successful connection', () => {
            connectAndGetWs()
            expect(events.hasConnectedOnce.value).toBe(true)
        })

        it('resets to false on destroy', () => {
            connectAndGetWs()
            expect(events.hasConnectedOnce.value).toBe(true)
            events.destroy()
            expect(events.hasConnectedOnce.value).toBe(false)
        })
    })

    describe('init and destroy', () => {
        it('init only runs once (idempotent)', () => {
            events.init()
            const count1 = mockWsInstances.length
            events.init()
            expect(mockWsInstances.length).toBe(count1)
        })

        it('destroy removes visibility change listener', () => {
            events.init()
            const ws = connectAndGetWs()

            events.destroy()

            // Visibility change should not trigger disconnect after destroy
            Object.defineProperty(document, 'visibilityState', {
                value: 'hidden',
                writable: true,
                configurable: true,
            })
            // This should not throw since the listener was removed
            document.dispatchEvent(new Event('visibilitychange'))
        })
    })

    describe('session_title_update event dispatch', () => {
        it('dispatches clawbench-session-title-update with the new title', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_title_update',
                data: { session_id: 's1', title: 'AI 标题', project_path: '/p' },
            })

            const evt = dispatchSpy.mock.calls
                .map((call: any[]) => call[0])
                .find((e: any) => e?.type === 'clawbench-session-title-update')
            expect(evt).toBeDefined()
            expect((evt as CustomEvent).detail).toMatchObject({ session_id: 's1', title: 'AI 标题' })
            dispatchSpy.mockRestore()
        })
    })

    describe('session_removed event dispatch', () => {
        // A session archived/destroyed on ANOTHER device ends up here. App.vue
        // relies on this dispatch to leave the session it has open, so if the
        // event is dropped the PC keeps rendering a ghost session.
        it('dispatches clawbench-session-removed with the session id and project', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_removed',
                data: { session_id: 's1', project_path: '/p' },
            })

            const evt = dispatchSpy.mock.calls
                .map((call: any[]) => call[0])
                .find((e: any) => e?.type === 'clawbench-session-removed')
            expect(evt).toBeDefined()
            expect((evt as CustomEvent).detail).toMatchObject({ session_id: 's1', project_path: '/p' })
            dispatchSpy.mockRestore()
        })

        // Replayed events are caught-up history, and this is the ONLY case where
        // they must still be acted on: a client that was offline when its open
        // session was removed never got the live event, and must not be left
        // showing it after reconnecting.
        it('dispatches clawbench-session-removed for replayed events too', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_removed',
                replayed: true,
                data: { session_id: 's2', project_path: '/p' },
            })

            const evt = dispatchSpy.mock.calls
                .map((call: any[]) => call[0])
                .find((e: any) => e?.type === 'clawbench-session-removed')
            expect(evt).toBeDefined()
            expect((evt as CustomEvent).detail).toMatchObject({ session_id: 's2' })
            dispatchSpy.mockRestore()
        })

        // The server's idle reaper reclaimed auto-created port mappings: the
        // window event makes usePortForward drop this device's local listeners.
        it('dispatches clawbench-port-mapping-reclaimed with the reclaimed local ports', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'port_mapping_reclaimed',
                data: { localPorts: [3000, 5173] },
            })

            const evt = dispatchSpy.mock.calls
                .map((call: any[]) => call[0])
                .find((e: any) => e?.type === 'clawbench-port-mapping-reclaimed')
            expect(evt).toBeDefined()
            expect((evt as CustomEvent).detail).toEqual({ localPorts: [3000, 5173] })
            dispatchSpy.mockRestore()
        })

        // The removal broadcast reaches the initiator too, so the payload names
        // it and App.vue drops the event for its own client. That comparison is
        // only possible if BOTH sides use the same id — the WS handshake and the
        // HTTP DELETE carry the value getClientId() returns.
        // The server names the session that takes over when a removal emptied
        // the project; the handler must pass it on, or the client has to decide
        // a replacement itself — which is what produced two sessions.
        it('carries replacement_session_id through to the dispatched detail', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            const ws = connectAndGetWs()

            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_removed',
                data: { session_id: 's3', project_path: '/p', replacement_session_id: 's-new' },
            })

            const evt = dispatchSpy.mock.calls
                .map((call: any[]) => call[0])
                .find((e: any) => e?.type === 'clawbench-session-removed')
            expect(evt).toBeDefined()
            expect((evt as CustomEvent).detail).toMatchObject({ session_id: 's3', replacement_session_id: 's-new' })
            dispatchSpy.mockRestore()
        })
    })

    describe('reconnect state refresh event', () => {
        it('does NOT dispatch clawbench-reconnect on the first connect (startup already loads state)', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')
            connectAndGetWs()

            expect(dispatchSpy).not.toHaveBeenCalledWith(
                expect.objectContaining({ type: 'clawbench-reconnect' })
            )
            dispatchSpy.mockRestore()
        })

        it('dispatches clawbench-reconnect on a reconnect (after a disconnect)', () => {
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            // First connection — no event
            connectAndGetWs()
            expect(dispatchSpy).not.toHaveBeenCalledWith(
                expect.objectContaining({ type: 'clawbench-reconnect' })
            )

            // Disconnect, then reconnect — the event fires
            events.disconnect()
            connectAndGetWs()
            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({ type: 'clawbench-reconnect' })
            )

            dispatchSpy.mockRestore()
        })
    })

    describe('processedEventIds eviction', () => {
        it('evicts old event IDs when exceeding MAX_PROCESSED_IDS', () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            // Send 101+ unique events to trigger eviction (MAX_PROCESSED_IDS = 100)
            for (let i = 0; i < 102; i++) {
                ws.receive({ type: 'event', id: `eviction_test_${i}`, event: 'session_update', data: {} })
            }

            expect(handler).toHaveBeenCalledTimes(102)
        })
    })

    describe('browser notification on WS events', () => {
        it('shows browser notification for session completed when page not focused', () => {
            // Simulate page in background
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed', session_title: 'My Task', response_preview: 'Done!' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.sessionCompleted',
                expect.objectContaining({
                    body: 'Done!',
                    tag: expect.stringContaining('clawbench-session_update-s1'),
                })
            )
            expect(mockPlayNotificationSound).toHaveBeenCalledTimes(1)
        })

        it('shows browser notification for session cancelled', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's2', status: 'cancelled' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
        })

        it('shows browser notification for card_pending with the card title', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's3', status: 'card_pending', card_id: 'card-req-1', card_title: '删除任务' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // 正文是卡片的标题（通知要说清是哪一张卡在等人）。
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.actionRequired',
                expect.objectContaining({ body: '删除任务' })
            )
        })

        it('shows browser notification for task completed', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '5', status: 'completed', session_title: 'Nightly build', response_preview: 'All tests pass' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.taskCompleted',
                expect.objectContaining({ body: 'All tests pass' })
            )
        })

        it('shows browser notification for task failed', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '6', status: 'failed' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
        })

        it('uses default i18n title when no session_title', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // title = SessionCompleted, body = SessionCompleted (no preview)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.sessionCompleted',
                expect.objectContaining({ body: 'chat.push.sessionCompleted' })
            )
        })

        it('uses default i18n title for task_update without session_title', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '5', status: 'completed' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // title = TaskCompleted, body = TaskCompleted (no preview)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.taskCompleted',
                expect.objectContaining({ body: 'chat.push.taskCompleted' })
            )
        })

        it('uses failed-specific i18n for task_update with status=failed', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '6', status: 'failed' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.taskFailed',
                expect.objectContaining({ body: 'chat.push.taskFailed' })
            )
        })

        it('uses default i18n body for card_pending without a card title', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's3', status: 'card_pending' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // title = ActionRequired, body = ActionRequired (no card title)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.actionRequired',
                expect.objectContaining({ body: 'chat.push.actionRequired' })
            )
        })

        it('truncates long response_preview to 200 code points (aligned with backend)', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const longPreview = 'A'.repeat(300)
            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed', response_preview: longPreview },
            })

            const body = mockShowBrowserNotification.mock.calls[0][1].body
            expect(body.length).toBeLessThan(300)
            expect(body.endsWith('…')).toBe(true)
        })

        it('truncates by Unicode code points not UTF-16 code units (emoji safety)', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            // Each emoji is 2 UTF-16 code units but 1 code point
            const emoji = '🎉'
            const longPreview = emoji.repeat(300) // 300 code points, 600 UTF-16 units
            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed', response_preview: longPreview },
            })

            const body = mockShowBrowserNotification.mock.calls[0][1].body
            // Should be 200 emoji + "…", NOT truncated at 200 UTF-16 units (100 emoji)
            const emojiCount = [...body.replace('…', '')].length
            expect(emojiCount).toBe(200)
        })

        it('does not show notification for non-terminal session statuses', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { status: 'running' } })
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { status: 'card_resolved' } })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('does not show notification for non-notifiable task statuses', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            // "running" IS a notifiable status now (triggers "task started" notification)
            // Only truly non-notifiable statuses like "paused" should be filtered
            ws.receive({ type: 'event', id: nextId(), event: 'task_update', data: { status: 'paused' } })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('shows browser notification for task started', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '7', status: 'running', session_title: 'Nightly build' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.taskStarted',
                expect.objectContaining({ body: 'Nightly build' })
            )
        })

        it('notification onClick dispatches clawbench-open-session for session_update', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed', project_path: '/proj' },
            })

            // Extract onClick callback from the notification call
            const onClick = mockShowBrowserNotification.mock.calls[0][1].onClick
            expect(onClick).toBeDefined()
            onClick()

            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({ type: 'clawbench-open-session' })
            )
            dispatchSpy.mockRestore()
        })

        it('card_pending for a workflow node carries the node target on the click', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: {
                    session_id: 'run-s1',
                    status: 'card_pending',
                    card_id: 'card-1',
                    card_title: '删除任务',
                    workflow_node: {
                        run_session_id: 'run-s1',
                        node_id: 'n1',
                        node_name: '起草',
                        exec_id: 'wfn-1',
                        session_id: 'node-s1',
                    },
                },
            })

            const onClick = mockShowBrowserNotification.mock.calls[0][1].onClick
            expect(onClick).toBeDefined()
            onClick()

            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({
                    type: 'clawbench-open-session',
                    detail: expect.objectContaining({
                        sessionId: 'run-s1',
                        workflowNode: expect.objectContaining({
                            runSessionId: 'run-s1',
                            nodeId: 'n1',
                            nodeName: '起草',
                            execId: 'wfn-1',
                        }),
                    }),
                })
            )
            dispatchSpy.mockRestore()
        })

        it('notification onClick dispatches clawbench-open-task for task_update', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '5', execution_id: 'e1', status: 'completed', project_path: '/proj' },
            })

            const onClick = mockShowBrowserNotification.mock.calls[0][1].onClick
            expect(onClick).toBeDefined()
            onClick()

            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({ type: 'clawbench-open-task' })
            )
            dispatchSpy.mockRestore()
        })
    })

    // ── forge_event browser notification ──
    //
    // Forge changes used to update the dock badge only; the IM robots were the
    // sole out-of-app surface. These pin the browser/system path.
    describe('browser notification for forge_event', () => {
        function forgeEventData(overrides: Record<string, unknown> = {}) {
            return {
                event: {
                    platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets',
                    item_type: 'pr', number: 42, event_type: 'merged',
                },
                item: {
                    type: 'pr', number: 42, title: 'Fix the thing',
                    url: 'https://github.com/acme/widgets/pull/42',
                },
                ...overrides,
            }
        }

        it('shows a notification composed from repo, kind, number and reason', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({ type: 'event', id: nextId(), event: 'forge_event', data: forgeEventData() })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // Real helpers + real i18n keys (the i18n mock echoes keys), so a
            // missing KIND_LABEL_KEYS entry surfaces as a raw token here.
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'acme/widgets · task.form.eventKindPr #42 · forge.overview.reason.merged',
                expect.objectContaining({
                    body: 'Fix the thing',
                    tag: expect.stringContaining('clawbench-forge_event-widgets'),
                })
            )
        })

        it('omits the item number for a pipeline (a "#0" reads as a broken reference)', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'forge_event',
                data: {
                    event: {
                        platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets',
                        item_type: 'pipeline', number: 0, event_type: 'pipeline_done',
                    },
                    item: { type: 'pipeline', number: 0, title: 'CI', url: 'https://github.com/acme/widgets/actions/runs/7' },
                },
            })

            const title = mockShowBrowserNotification.mock.calls[0][0]
            // "pipeline" must resolve to the repository-pipeline label, not leak
            // the raw wire token into a localized title.
            expect(title).toBe('acme/widgets · task.form.eventKindRepo · forge.overview.reason.pipeline_done')
            expect(title).not.toContain('#0')
            expect(title).not.toContain('pipeline ·')
        })

        it('falls back to the reason when the item carries no title', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'forge_event',
                data: {
                    event: { owner: 'acme', repo: 'widgets', item_type: 'issue', number: 1, event_type: 'commented' },
                    item: { type: 'issue', number: 1, url: 'https://github.com/acme/widgets/issues/1' },
                },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'acme/widgets · task.form.eventKindIssue #1 · forge.overview.reason.commented',
                expect.objectContaining({ body: 'forge.overview.reason.commented' })
            )
        })

        it('marks the nav payload as forge so the native shell can route the click', () => {
            // Regression: a forge notification carries no sessionId/taskId, so
            // the desktop shell's channel selection had nothing to match on and
            // dropped the click entirely. The explicit flag is what routes it to
            // clawbench-open-forge.
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({ type: 'event', id: nextId(), event: 'forge_event', data: forgeEventData() })

            const opts = mockShowBrowserNotification.mock.calls[0][1]
            expect(opts.nav.forge).toBe(true)
            // And it really has no session/task id — that is why the flag is needed.
            expect(opts.nav.sessionId).toBeUndefined()
            expect(opts.nav.taskId).toBeUndefined()
        })

        it('does not mark session/task notifications as forge', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed' },
            })

            const opts = mockShowBrowserNotification.mock.calls[0][1]
            expect(opts.nav.forge).toBe(false)
            expect(opts.nav.sessionId).toBe('s1')
        })

        it('carries the previewed message id so the click lands on that message', () => {
            // The server's preview walk skips text-less messages, so the newest
            // assistant row is not always the one the body describes. Without
            // this id the click opens the session at its bottom and the user has
            // to hunt for the answer they were notified about.
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's1', status: 'completed', message_id: 4242 },
            })

            expect(mockShowBrowserNotification.mock.calls[0][1].nav.messageId).toBe(4242)
        })

        it('carries the message id on task notifications too', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'task_update',
                data: { task_id: '7', execution_id: 'e1', status: 'completed', message_id: 99 },
            })

            const nav = mockShowBrowserNotification.mock.calls[0][1].nav
            expect(nav.taskId).toBe('7')
            expect(nav.messageId).toBe(99)
        })

        it('does not notify when the event identity is missing', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({ type: 'event', id: nextId(), event: 'forge_event', data: {} })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('notification onClick dispatches clawbench-open-forge with the project path and item target', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'forge_event',
                data: forgeEventData({
                    event: {
                        platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets',
                        item_type: 'pr', number: 42, event_type: 'merged',
                        project_path: '/home/u/proj-b',
                    },
                }),
            })

            const onClick = mockShowBrowserNotification.mock.calls[0][1].onClick
            expect(onClick).toBeDefined()
            onClick()

            // The panel is project-scoped, so the destination project must travel
            // with the event — without it the click opens the ACTIVE project's
            // panel, where this repository's row does not exist. The item target
            // makes the click land on the item itself, not just the tab.
            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({
                    type: 'clawbench-open-forge',
                    detail: {
                        projectPath: '/home/u/proj-b',
                        target: {
                            projectPath: '/home/u/proj-b',
                            type: 'pr',
                            number: 42,
                            runId: 0,
                            itemKey: 'pr/42',
                        },
                    },
                })
            )
            dispatchSpy.mockRestore()
        })

        it('builds a pipeline target from run_id (a pipeline has no number)', () => {
            // Regression: a pipeline event stores number 0 for every run, so
            // (item_type, number) cannot name one. run_id is the only identity,
            // and the read key must be "pipeline/run:<id>" — not "pipeline/0".
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'forge_event',
                data: forgeEventData({
                    event: {
                        platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets',
                        item_type: 'pipeline', number: 0, run_id: 555, event_type: 'pipeline_done',
                        project_path: '/home/u/proj-b',
                    },
                    // A real pipeline event carries number 0 on the item too —
                    // the syncer builds it that way. Keeping the fixture
                    // faithful matters: the title/target code falls back to
                    // item.number when ev.number is falsy, so a non-zero item
                    // number here would mask a pipeline being rendered as a
                    // numbered item.
                    item: { type: 'pipeline', number: 0, title: 'CI', url: 'https://ci/run/555' },
                }),
            })

            mockShowBrowserNotification.mock.calls[0][1].onClick()

            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({
                    type: 'clawbench-open-forge',
                    detail: expect.objectContaining({
                        target: expect.objectContaining({
                            type: 'pipeline',
                            number: 0,
                            runId: 555,
                            itemKey: 'pipeline/run:555',
                        }),
                    }),
                })
            )
            dispatchSpy.mockRestore()
        })

        it('dispatches clawbench-open-forge with an undefined project path when unattributed', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            const dispatchSpy = vi.spyOn(window, 'dispatchEvent')

            const ws = connectAndGetWs()
            // forgeEventData() has no project_path on the event.
            ws.receive({ type: 'event', id: nextId(), event: 'forge_event', data: forgeEventData() })

            mockShowBrowserNotification.mock.calls[0][1].onClick()

            // The listener falls back to the current project when it is absent.
            expect(dispatchSpy).toHaveBeenCalledWith(
                expect.objectContaining({
                    type: 'clawbench-open-forge',
                    detail: expect.objectContaining({ projectPath: undefined }),
                })
            )
            dispatchSpy.mockRestore()
        })

        it('does not notify for a replayed forge_event (caught-up history)', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'forge_event',
                replayed: true,
                data: forgeEventData(),
            })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        // #728: the replay-buffer branch passes skipReplay=true, but the flag it
        // compares against was never set for these frames, so every reconnect
        // replay reached the notification path — one chime per buffered
        // completion on each return to the foreground.
        it('does not notify or chime for any replayed event (session_update)', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                replayed: true,
                data: { session_id: 's1', status: 'completed', response_preview: 'Done!' },
            })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
            expect(mockPlayNotificationSound).not.toHaveBeenCalled()
        })

        // The mirror case: a LIVE frame is still announced. Recorded while the
        // page is hidden (that is when the OS notification is wanted).
        it('still notifies for a live event that follows a replayed one in the same socket', () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const ws = connectAndGetWs()
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                replayed: true,
                data: { session_id: 's1', status: 'completed' },
            })
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'session_update',
                data: { session_id: 's2', status: 'completed' },
            })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledWith(
                'chat.push.sessionCompleted',
                expect.objectContaining({ tag: expect.stringContaining('s2') })
            )
        })
    })

    // ── push_mode is not a gate ──
    //
    // The system-notification decision belongs to the local `desktopNotification`
    // setting (checked inside showBrowserNotification) and page focus. Gating it
    // here on the server-side push_mode made the switch unreachable for anyone
    // who had picked DingTalk/飞书, and silenced the desktop tab of users whose
    // push_mode was changed for their phone.
    describe('browser notification is independent of push_mode', () => {
        it('still notifies when push_mode is dingtalk', async () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const settings = await import('@/composables/useSettingsConfig')
            settings.serverConfig.value = { push_mode: 'dingtalk' }

            try {
                const ws = connectAndGetWs()
                ws.receive({
                    type: 'event',
                    id: nextId(),
                    event: 'session_update',
                    data: { session_id: 's1', status: 'completed', response_preview: 'Done!' },
                })

                expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            } finally {
                settings.serverConfig.value = {}
            }
        })

        it('still notifies when push_mode is disabled', async () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            const settings = await import('@/composables/useSettingsConfig')
            settings.serverConfig.value = { push_mode: 'disabled' }

            try {
                const ws = connectAndGetWs()
                ws.receive({
                    type: 'event',
                    id: nextId(),
                    event: 'task_update',
                    data: { task_id: '5', status: 'completed', response_preview: 'ok' },
                })

                expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            } finally {
                settings.serverConfig.value = {}
            }
        })
    })

    // ── fetchPendingEvents (断线补偿：pending 拉取的 user_message) ──
    // Phase 4: fetchPendingEvents must dispatch chat_stream user_message events
    // through the shared handlers (so useChatStream inserts the _remote bubble),
    // advance the in-memory last-seen cursor, dedup by event id across the WS +
    // pending dual channels, and never trigger browser notifications for
    // chat_stream. The cursor is session-only: it must NOT be read from or
    // written to localStorage.
    describe('fetchPendingEvents', () => {
        let originalFetch: typeof globalThis.fetch

        beforeEach(() => {
            originalFetch = globalThis.fetch
            // 默认模拟"同一运行周期内断线重连"：游标已在内存中，拉取游标之后
            // 的事件做补偿。游标存在性由服务端校验，前端 mock 不涉及。
            _seedLastSeenEventIdForTesting('evt_seen_old')
        })

        afterEach(() => {
            globalThis.fetch = originalFetch
            _seedLastSeenEventIdForTesting('')
        })

        /**
         * Mock fetch() for GET /api/ai/events/pending.
         * pending_events rows carry `event_type: 'chat_stream'` + a serialized
         * ServerMessage payload: `{type, id, event: 'chat_stream', data: ChatStreamData}`.
         */
        function mockPendingFetch(rows: Array<{ event_id: string; event_type?: string; payload?: unknown }>) {
            globalThis.fetch = vi.fn(async (input: RequestInfo | URL) => {
                expect(String(input)).toContain('/api/ai/events/pending')
                return {
                    ok: true,
                    json: async () => ({ events: rows }),
                } as Response
            }) as typeof fetch
        }

        /** Build a pending_events row for a chat_stream user_message. */
        function userMessageRow(eventId: string, msgId: number, opts: { content?: string; senderClientId?: string; queueId?: string } = {}) {
            return {
                event_id: eventId,
                event_type: 'chat_stream',
                payload: JSON.stringify({
                    type: 'event',
                    id: eventId,
                    event: 'chat_stream',
                    data: {
                        session_id: 's1',
                        event_type: 'user_message',
                        payload: {
                            messageId: msgId,
                            content: opts.content ?? 'hi',
                            ...(opts.senderClientId ? { senderClientId: opts.senderClientId } : {}),
                            ...(opts.queueId ? { queueId: opts.queueId } : {}),
                        },
                    },
                }),
            }
        }

        /** Build a pending_events row for a hosted app's notification. */
        function appNotificationRow(eventId: string, title = '导出完成') {
            return {
                event_id: eventId,
                event_type: 'app_notification',
                payload: JSON.stringify({
                    type: 'event',
                    id: eventId,
                    event: 'app_notification',
                    data: { eventId: 'app-1', title, body: '文件已就绪', eventType: 'export_done', projectId: 0 },
                }),
            }
        }

        it('dispatches chat_stream user_message to registered handlers', async () => {
            const handler = vi.fn()
            events.onEvent(handler)
            // Install the pending-events mock BEFORE opening the WS — onopen
            // fires fetchPendingEvents() (fire-and-forget), which must see the mock.
            mockPendingFetch([userMessageRow('evt_user_1', 42, { content: 'hi', senderClientId: 'other-device' })])
            connectAndGetWs()

            await vi.waitFor(() => expect(handler).toHaveBeenCalledTimes(1))
            expect(handler).toHaveBeenCalledWith('chat_stream', {
                session_id: 's1',
                event_type: 'user_message',
                payload: { messageId: 42, content: 'hi', senderClientId: 'other-device' },
            })
        })

        it('advances the in-memory cursor after dispatching user_message', async () => {
            const handler = vi.fn()
            events.onEvent(handler)
            mockPendingFetch([userMessageRow('evt_user_2', 43)])
            connectAndGetWs()

            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe('evt_user_2'))
        })

        it('同步安卓设备游标到最新事件位置（防止后台重复推送前台已看过的完成事件）', async () => {
            // The native bridge must be told where the in-memory cursor ended up
            // so the Android background service won't re-deliver terminal events
            // the user already saw while the app was in the foreground.
            const handler = vi.fn()
            events.onEvent(handler)
            mockPendingFetch([userMessageRow('evt_user_native', 46)])
            connectAndGetWs()

            await vi.waitFor(() => expect(mockUpdateLastSeenEventId).toHaveBeenCalledWith('evt_user_native'))
        })

        it('游标为空时（页面重开/APP 重启）同步安卓设备游标到最新，不重放历史事件', async () => {
            // Fresh page load: in-memory cursor is empty, so nothing is
            // dispatched and the cursor jumps to the newest event. The native
            // cursor must follow, otherwise the Android background service would
            // re-deliver the whole 24h backlog next time the app goes to
            // background.
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            events.onEvent(handler)

            mockPendingFetch([
                userMessageRow('evt_old_1', 1, { content: 'old' }),
                userMessageRow('evt_old_2', 2, { content: 'older' }),
                userMessageRow('evt_latest_native', 3, { content: 'newest' }),
            ])
            connectAndGetWs()

            await vi.waitFor(() => expect(mockUpdateLastSeenEventId).toHaveBeenCalledWith('evt_latest_native'))
            expect(handler).not.toHaveBeenCalled()
        })

        it('dedups pending events by event id (already processed via WS)', async () => {
            const handler = vi.fn()
            events.onEvent(handler)
            const id = nextId()
            // Pull contains the already-seen event PLUS a fresh one — the fresh
            // event proves fetchPendingEvents actually ran (dispatched + cursor
            // advanced), while the seen event must be skipped (no re-dispatch).
            mockPendingFetch([userMessageRow(id, 44), userMessageRow('evt_user_new', 45, { content: 'fresh' })])
            const ws = connectAndGetWs()

            // The same user_message event arrives over WS first (dedup mark added)
            ws.receive({
                type: 'event',
                id,
                event: 'chat_stream',
                data: { session_id: 's1', event_type: 'user_message', payload: { messageId: 44, content: 'hi' } },
            })
            expect(handler).toHaveBeenCalledTimes(1)

            // fetchPendingEvents (fired on WS open) returns the same event — must
            // be skipped — plus a fresh one that IS dispatched.
            await vi.waitFor(() => expect(handler).toHaveBeenCalledTimes(2))
            expect(handler).toHaveBeenLastCalledWith('chat_stream', {
                session_id: 's1',
                event_type: 'user_message',
                payload: { messageId: 45, content: 'fresh' },
            })
            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe('evt_user_new'))
        })

        it('does not show browser notification for chat_stream events', async () => {
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)

            mockPendingFetch([userMessageRow('evt_user_3', 45)])
            connectAndGetWs()

            // The event is processed (cursor advances), but chat_stream never
            // triggers a browser notification.
            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe('evt_user_3'))
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('断线期间 pending user_message 与流式 content 事件按到达顺序交错分发', async () => {
            // Scenario: device B was offline while device A sent a message. On
            // reconnect, fetchPendingEvents returns the missed user_message
            // (write-ahead stored while disconnected), while the live WS stream
            // for that same turn delivers stream_start/content events. Both
            // channels flow through the same shared handlers, so the reducer
            // (in useChatStream) sees them in arrival order and can build the
            // _remote bubble BEFORE the streaming content lands.
            const received: Array<{ event: string; data: any }> = []
            events.onEvent((event, data) => received.push({ event, data }))

            // The pending pull carries the user_message for the turn that
            // happened while offline.
            mockPendingFetch([userMessageRow('evt_pending_user', 200, { content: 'hi while offline', senderClientId: 'device-a', queueId: 'remote-q-1' })])
            const ws = connectAndGetWs()

            // Wait until the pending user_message was dispatched through the
            // handler (fetchPendingEvents is async, fired on WS open).
            await vi.waitFor(() => {
                expect(received.some((r) => r.event === 'chat_stream' &&
                    r.data?.event_type === 'user_message' &&
                    r.data?.payload?.messageId === 200)).toBe(true)
            })

            // Now the live streaming events for the same turn arrive over WS.
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'chat_stream',
                data: { session_id: 's1', event_type: 'stream_start', payload: { message_id: 201 } },
            })
            ws.receive({
                type: 'event',
                id: nextId(),
                event: 'chat_stream',
                data: { session_id: 's1', event_type: 'content', payload: { content: 'reply to your message' } },
            })

            await vi.waitFor(() => {
                expect(received.some((r) => r.event === 'chat_stream' && r.data?.event_type === 'content')).toBe(true)
            })

            // Ordering: the offline-compensated user_message arrives BEFORE the
            // live stream events — so a reducer that inserts the _remote bubble
            // first and then finds the streaming placeholder is never starved.
            const types = received.map((r) => `${r.event}:${r.data?.event_type}`)
            const umIdx = types.indexOf('chat_stream:user_message')
            const ssIdx = types.indexOf('chat_stream:stream_start')
            expect(umIdx).toBeGreaterThanOrEqual(0)
            expect(ssIdx).toBeGreaterThan(umIdx)

            // Cursor advanced past the pending user_message so it won't be
            // re-delivered on the next reconnect.
            expect(_getLastSeenEventIdForTesting()).toBe('evt_pending_user')
        })

        it('游标为空时（页面重开/APP 重启）不派发历史事件，仅推进游标到最新', async () => {
            // Fresh page load / app restart: the in-memory cursor is empty. The
            // server's pending_events table holds up to 24h of terminal events;
            // replaying them all would flood the client with dozens of stale
            // completion popups/notifications. Instead the cursor must advance
            // to the newest event and nothing must be dispatched.
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            events.onEvent(handler)

            mockPendingFetch([
                userMessageRow('evt_old_1', 1, { content: 'old' }),
                userMessageRow('evt_old_2', 2, { content: 'older' }),
                userMessageRow('evt_latest', 3, { content: 'newest' }),
            ])
            connectAndGetWs()

            // History must NOT be dispatched...
            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe('evt_latest'))
            expect(handler).not.toHaveBeenCalled()

            // ...and the cursor is now at the newest event so future reconnects
            // pull from here instead of replaying the whole history.
            expect(handler).toHaveBeenCalledTimes(0)
        })

        it('冷启动补发的应用通知只派发处理器，并标记为重放（不弹实时卡片）', async () => {
            // App notifications are the one kind replayed on a cold start (they
            // are reminders the user asked an app to leave). The handler still
            // runs, but the replay flag must be raised while it does: App.vue's
            // completion card treats a flagged event as caught-up history and
            // must not pop a live card for a backlog.
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            const flags: boolean[] = []
            events.onEvent((event, data) => {
                handler(event, data)
                flags.push(events.isReplayingEvents.value)
            })

            mockPendingFetch([appNotificationRow('evt_app_1')])
            connectAndGetWs()

            await vi.waitFor(() => expect(handler).toHaveBeenCalledTimes(1))
            expect(handler).toHaveBeenCalledWith('app_notification', expect.objectContaining({ title: '导出完成' }))
            expect(flags).toEqual([true])
            expect(events.isReplayingEvents.value).toBe(false)
            expect(_getLastSeenEventIdForTesting()).toBe('evt_app_1')
        })

        it('整批 pending 事件分发期间 isReplayingEvents 全程为 true，结束后复位', async () => {
            // 断线补偿批内每个事件都必须被标记为重放（App.vue 弹窗据此抑制），
            // 不能因为循环内提前复位导致批内后续事件丢失标记。
            _seedLastSeenEventIdForTesting('evt_seen')
            const seenFlags: boolean[] = []
            events.onEvent(() => seenFlags.push(events.isReplayingEvents.value))

            mockPendingFetch([
                userMessageRow('evt_b1', 1, { content: 'a' }),
                userMessageRow('evt_b2', 2, { content: 'b' }),
                userMessageRow('evt_b3', 3, { content: 'c' }),
            ])
            connectAndGetWs()

            await vi.waitFor(() => expect(seenFlags.length).toBe(3))
            // 批内每个事件分发时 isReplayingEvents 都为 true
            expect(seenFlags).toEqual([true, true, true])
            // 批结束后复位
            expect(events.isReplayingEvents.value).toBe(false)
        })

        it('pending 回放的 session_update completed 不弹浏览器通知（ISS-253）', async () => {
            // 断线期间（游标已存在）会话完成 → 重连后 fetchPendingEvents 拉回
            // 该终态事件。这是"用户没看到的历史完成"，即使页面在后台也绝不弹
            // 浏览器通知——与 WS replay 路径行为一致。
            vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
            vi.spyOn(document, 'hasFocus').mockReturnValue(false)
            _seedLastSeenEventIdForTesting('evt_seen_old')

            mockPendingFetch([{
                event_id: 'evt_pending_completed',
                event_type: 'session_update',
                payload: JSON.stringify({
                    type: 'event',
                    id: 'evt_pending_completed',
                    event: 'session_update',
                    data: { session_id: 's1', status: 'completed', project_path: '/p' },
                }),
            }])
            connectAndGetWs()

            // 事件被处理（游标推进）但不弹通知
            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe('evt_pending_completed'))
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
            vi.restoreAllMocks()
        })
    })

    // ── WS replay buffer（断线后服务器握手即重放缓冲事件）──
    // Bug：页面刷新后仍弹出历史会话完成通知。fetchPendingEvents 的空游标跳过
    // 只保护了 pending 拉取路径；服务器 WS 握手后的 replay buffer（events.go
    // GetBufferedEvents）把断线期间缓冲的 session_update completed 直接推送，
    // 前端未区分 replay 与 live，导致 completion popover 弹出历史通知。
    // 修复：后端给重放消息打 `replayed: true` 标记（events.go），前端按标记
    // 置 isReplayingEvents，消费者（App.vue completion handler / 浏览器通知）
    // 据此抑制。
    describe('WS replay buffer (handshake replay)', () => {
        let originalFetch: typeof globalThis.fetch

        beforeEach(() => {
            originalFetch = globalThis.fetch
            // No pending events — replay comes purely from the WS buffer.
            globalThis.fetch = vi.fn(async () => ({
                ok: true,
                json: async () => ({ events: [] }),
            }) as Response)
        })

        afterEach(() => {
            globalThis.fetch = originalFetch
            _seedLastSeenEventIdForTesting('')
        })

        function replayedEvent(id: string, event: string, data: object): object {
            // Mirrors the server's tagged replay (events.go sets Replayed=true).
            return { type: 'event', id, event, replayed: true, data }
        }

        it('页面刷新后 WS 握手重放的历史 completed 事件被标记为重放', async () => {
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe(''))

            // 服务器握手后重放断线期间缓冲的历史 completed 事件（带 replayed 标记）
            ws.receive(replayedEvent('evt_hist_completed', 'session_update', {
                session_id: 'old-sess', status: 'completed',
            }))

            // replay 期间：isReplayingEvents 必须为 true（App.vue 弹窗据此抑制）
            expect(events.isReplayingEvents.value).toBe(true)
            // 浏览器通知被抑制（replay 是历史事件，即使页面未聚焦也不弹）
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
            // 游标仍正常推进（终态事件路径不受影响）
            expect(_getLastSeenEventIdForTesting()).toBe('evt_hist_completed')

            // 下一条 live 消息到达：标志复位，不再抑制
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { status: 'running' } })
            expect(events.isReplayingEvents.value).toBe(false)
        })

        it('刷新后重放窗口内的多个历史 completed 事件全部抑制', async () => {
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe(''))

            // 多个历史事件在握手重放中批量到达（全部带 replayed 标记）
            ws.receive(replayedEvent('evt_h1', 'session_update', { session_id: 'a', status: 'completed' }))
            ws.receive(replayedEvent('evt_h2', 'session_update', { session_id: 'b', status: 'completed' }))
            ws.receive(replayedEvent('evt_h3', 'session_update', { session_id: 'c', status: 'completed' }))

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
            // 游标推进到最后一条历史事件
            expect(_getLastSeenEventIdForTesting()).toBe('evt_h3')
        })

        it('replay 结束后（下一条 live 消息）后续 live 事件正常通知', async () => {
            _seedLastSeenEventIdForTesting('')
            const handler = vi.fn()
            events.onEvent(handler)
            const ws = connectAndGetWs()

            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe(''))

            // 握手重放：历史 completed（抑制）
            ws.receive(replayedEvent('evt_hist', 'session_update', { session_id: 'old', status: 'completed' }))
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()

            // 之后的 live 事件：标志已复位，正常弹浏览器通知（页面未聚焦）
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { session_id: 'new', status: 'completed' } })
            expect(events.isReplayingEvents.value).toBe(false)
            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
        })

        it('页面刷新后不弹出历史完成通知（App.vue 弹窗依赖 isReplayingEvents）', async () => {
            // 模拟 App.vue 的 completion popover handler：replay 阶段必须抑制弹窗。
            _seedLastSeenEventIdForTesting('')
            const popoverPush = vi.fn()
            events.onEvent((event, data) => {
                if (!data || data.status !== 'completed') return
                if (event !== 'session_update' && event !== 'task_update') return
                if (events.isReplayingEvents.value) return // App.vue 同款抑制逻辑
                popoverPush(data)
            })
            const ws = connectAndGetWs()

            await vi.waitFor(() => expect(_getLastSeenEventIdForTesting()).toBe(''))

            // 握手重放历史 completed → 抑制
            ws.receive(replayedEvent('evt_hist', 'session_update', { session_id: 'old', status: 'completed' }))
            expect(popoverPush).not.toHaveBeenCalled()

            // 之后的 live completed → 正常弹窗
            ws.receive({ type: 'event', id: nextId(), event: 'session_update', data: { session_id: 'live', status: 'completed' } })
            expect(popoverPush).toHaveBeenCalledTimes(1)
        })

        it('断线期间在页面停留（游标已存在）→ 握手重放补发的 completed 也抑制弹窗', async () => {
            // 与"页面刷新"不同的场景：同一运行周期内 WS 断开又重连。
            // 游标已在内存（已看过 evt_seen），断线期间产生的新 completed 事件
            // 由服务器 replay buffer 在握手后补发——同样是"用户没看到的历史通知"，
            // 必须抑制，不能因为游标非空就当作 live 事件弹出。
            _seedLastSeenEventIdForTesting('evt_seen')
            const popoverPush = vi.fn()
            events.onEvent((event, data) => {
                if (!data || data.status !== 'completed') return
                if (event !== 'session_update' && event !== 'task_update') return
                if (events.isReplayingEvents.value) return
                popoverPush(data)
            })
            const ws = connectAndGetWs()

            // 无 pending 事件，fetchPendingEvents 不置 isReplayingEvents
            await vi.waitFor(() => expect(events.isReplayingEvents.value).toBe(false))

            // 服务器 replay buffer 在握手后把断线期间缓冲的 completed 推来（带标记）
            ws.receive(replayedEvent('evt_offline_completed', 'session_update', { session_id: 'offline', status: 'completed' }))
            // 带 replayed 标记 → 抑制弹窗
            expect(popoverPush).not.toHaveBeenCalled()
            expect(events.isReplayingEvents.value).toBe(true)
            expect(_getLastSeenEventIdForTesting()).toBe('evt_offline_completed')

            // 同一批次的下一条继续抑制
            ws.receive(replayedEvent('evt_offline2', 'session_update', { session_id: 'offline2', status: 'completed' }))
            expect(popoverPush).not.toHaveBeenCalled()
            expect(_getLastSeenEventIdForTesting()).toBe('evt_offline2')
        })
    })
    // ── Meeting events (live_event) ────────────────────────────────────────
    //
    // The gate is deliberately NOT the terminal-event one. A session completion
    // is suppressed whenever the page has focus; a meeting event must reach a
    // host who is using the app on ANOTHER tab, so it is gated on "am I the
    // host" + "is the meeting page the thing on screen" instead.
    describe('meeting events', () => {
        function receiveMeeting(ws: MockWebSocket, data: Record<string, unknown>) {
            ws.receive({ type: 'event', id: nextId(), event: 'live_event', data })
        }

        const controlRequest = {
            token: 'tok-1',
            event_type: 'control_request',
            title: 'Weekly sync',
            body: '张三 asked to control your screen',
            viewer_id: 'v3',
            viewer_name: '张三',
            project_path: '/proj',
        }

        it('raises a toast and an OS notification for the host', () => {
            setHostedMeetingToken('tok-1')
            const ws = connectAndGetWs()

            receiveMeeting(ws, controlRequest)

            expect(mockToastShow).toHaveBeenCalledTimes(1)
            expect(mockToastShow.mock.calls[0][0]).toContain('Weekly sync')
            expect(mockToastShow.mock.calls[0][0]).toContain('asked to control')
            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            // The native click needs the token: a meeting has no session/task
            // id, so without it the tap opens the app and stops.
            const opts = mockShowBrowserNotification.mock.calls[0][1] as { nav?: { meetingToken?: string } }
            expect(opts.nav?.meetingToken).toBe('tok-1')
            // Immediate, not deferred: a control request exists because the
            // host is NOT on the meeting page, so it must not wait for a return
            // to the foreground (#728 defers completion chimes only).
            expect(mockPlayImmediateNotificationSound).toHaveBeenCalledTimes(1)
            expect(mockPlayNotificationSound).not.toHaveBeenCalled()
        })

        it('stays silent while the host is looking at the meeting page', () => {
            setHostedMeetingToken('tok-1')
            setVisibleMeetingToken('tok-1')
            const ws = connectAndGetWs()

            receiveMeeting(ws, controlRequest)

            expect(mockToastShow).not.toHaveBeenCalled()
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('stays silent for a viewer (this client hosts a different meeting)', () => {
            setHostedMeetingToken('tok-other')
            const ws = connectAndGetWs()

            receiveMeeting(ws, controlRequest)

            expect(mockToastShow).not.toHaveBeenCalled()
            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('does not notify for a replayed event', () => {
            setHostedMeetingToken('tok-1')
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'live_event', data: controlRequest, replayed: true })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('keeps the sound for ambient events but still shows them', () => {
            setHostedMeetingToken('tok-1')
            const ws = connectAndGetWs()

            receiveMeeting(ws, {
                ...controlRequest,
                event_type: 'viewer_joined',
                body: '张三 joined the meeting',
            })

            expect(mockToastShow).toHaveBeenCalledTimes(1)
            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            expect(mockPlayNotificationSound).not.toHaveBeenCalled()
            expect(mockPlayImmediateNotificationSound).not.toHaveBeenCalled()
        })

        it('ignores a payload without a token or body', () => {
            setHostedMeetingToken('tok-1')
            const ws = connectAndGetWs()

            receiveMeeting(ws, { event_type: 'control_request', title: 'Weekly sync' })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })
    })

    // ── Mail events (mail_event) ───────────────────────────────────────────
    describe('mail events', () => {
        const mailEvent = {
            title: '季度报告',
            body: 'Bob · 本周数据',
            mail_message_id: 77,
            account_id: 2,
            count: 1,
        }

        it('shows an OS notification that opens the message', () => {
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'mail_event', data: mailEvent })

            expect(mockShowBrowserNotification).toHaveBeenCalledTimes(1)
            const [title, opts] = mockShowBrowserNotification.mock.calls[0] as [
                string,
                { body?: string; nav?: { mailMessageId?: number }; onClick?: () => void },
            ]
            expect(title).toBe('季度报告')
            expect(opts.body).toBe('Bob · 本周数据')
            // Mail has no session/task id, so the native shell needs its own
            // discriminator or the click is silently dropped.
            expect(opts.nav?.mailMessageId).toBe(77)

            const events: CustomEvent[] = []
            const listener = (e: Event) => events.push(e as CustomEvent)
            window.addEventListener('clawbench-open-mail', listener)
            opts.onClick?.()
            window.removeEventListener('clawbench-open-mail', listener)
            expect(events[0].detail.messageId).toBe(77)
        })

        it('does not notify for a replayed mail event', () => {
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'mail_event', data: mailEvent, replayed: true })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })

        it('ignores a payload without a title or message id', () => {
            const ws = connectAndGetWs()

            ws.receive({ type: 'event', id: nextId(), event: 'mail_event', data: { title: 'x' } })
            ws.receive({ type: 'event', id: nextId(), event: 'mail_event', data: { mail_message_id: 1 } })

            expect(mockShowBrowserNotification).not.toHaveBeenCalled()
        })
    })

})
