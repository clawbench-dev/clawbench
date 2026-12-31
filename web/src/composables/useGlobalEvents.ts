import { ref, computed } from 'vue'
import { useReconnect } from './useReconnect'
import { useForgeUnread } from './useForgeUnread'
import { useAppMode } from './useAppMode'
import { useAppForeground, onAppResume } from './useAppForeground'
import { showBrowserNotification } from './useNotification'
import { playNotificationSound, playImmediateNotificationSound } from './useNotificationSound'
import { useToast, type ToastIconKey, type ToastType } from './useToast'
import { shouldNotifyMeeting } from '@/utils/meetingVisibility'
import { gt } from './useLocale'
import { stripMarkdownPreview } from '@/utils/format'
import { eventKindLabel, unreadReasonLabel } from '@/utils/forgeEventLabels'
import { forgeTargetItemKey } from '@/composables/useForge'
import type { ForgeTarget } from '@/composables/useForgeNavigation'
import { getNative } from '@/utils/clawbenchNative'
import { appLog } from '@/utils/appLog'

import { storageGet, storageSet } from '@/utils/safeStorage'

// Event types from server
export interface ServerEvent {
    type: string           // "event" | "ping"
    id?: string            // event ID for dedup
    event?: string         // "session_update" | "task_update"
    // True when the server replayed this event from the replay buffer right
    // after a WS reconnect (events.go GetBufferedEvents). Such events are
    // caught-up history, NOT live completions — consumers must suppress
    // completion popups / notifications for them.
    replayed?: boolean
    data?: {
        session_id?: string
        status?: string
        has_new_messages?: boolean
        task_id?: string
        execution_id?: string
        count?: number
        // Fields used for notification display
        session_title?: string
        response_preview?: string
        response_preview_plain?: string // Markdown-stripped preview for Android/browser notifications
        last_user_message?: string // plain-text preview of the most recent user message (completed only)
        last_user_has_files?: boolean // whether that user message carried attachments (completed only)
        agent_id?: string // agent that ran the session/execution (completed only)
        // chat_history id of the assistant message the preview was taken from.
        // Lets a notification click scroll to that message, not just the
        // session bottom (terminal statuses only; absent when none qualified).
        message_id?: number
        // The waiting card (card_pending / card_resolved): its id, the title
        // the notification shows, and the one-line detail under it.
        card_id?: string
        card_title?: string
        card_detail?: string
        // The workflow node a waiting card belongs to (card_pending only): the
        // card is registered on the run session, this names the node so a
        // notification click opens that node's view.
        workflow_node?: {
            run_session_id?: string
            node_id?: string
            node_name?: string
            exec_id?: string
            session_id?: string
        }
        project_path?: string
        // chat_stream events (e.g. user_message) carry a ChatStreamData body:
        // { session_id, event_type, payload }. These are optional and loose —
        // existing notification/status fields above remain untouched. The
        // actual shape is validated downstream in useChatStream's onEvent
        // handler (it casts to ChatStreamEventData and guards session_id).
        event_type?: string
        payload?: unknown
        // stream_seq: the event's place in its session's stream (server-side
        // ai.StreamEvent.StreamSeq). Contiguous unless something was lost; the
        // chat stream uses a gap to fetch history instead of rendering a reply
        // whose middle is silently absent.
        stream_seq?: number
        // forge_event body (ForgeEventDispatcher.HandleChange): the derived
        // change plus the item it belongs to. Optional/loose for the same
        // reason as above — only the forge branch reads them.
        event?: ForgeEventIdentity
        item?: ForgeItemIdentity
        // usage_meter_update body: the server renders the wording (it carries
        // numbers) and ships it ready to display, so there is no status enum to
        // translate on the client.
        title?: string
        body?: string
        actual?: number
        expected?: number
        quota?: number
        metric?: string
        // live_event body (ws.MeetingEventData): one thing that happened in a
        // running meeting. `title` (the meeting name) and `body` (one localized
        // sentence) are shared with the usage-meter shape above — the producer
        // renders them server-side for the same reason (no request in scope).
        token?: string
        viewer_id?: string
        viewer_name?: string
        // mail_event body (ws.MailEventData): new inbox mail arrived.
        // `title`/`body` are rendered server-side like the usage/meeting
        // shapes above; mail_message_id is the cached row the click opens.
        // `count` (unread total) reuses the field declared above.
        mail_message_id?: number
        account_id?: number
        // app_notification body (a hosted app wrote a notification): the app's
        // own title/body (reusing the fields above) plus the app-chosen dedup
        // key and event type. `projectPath` is resolved server-side so the
        // in-app card can mark a reminder that belongs to another project.
        eventId?: string
        eventType?: string
        projectId?: number
        projectPath?: string
        // port_mapping_reclaimed body: local ports of the auto mappings the
        // idle reaper just removed.
        localPorts?: number[]
    }
}

/** Identity of a derived forge change (snake_case on the wire). */
export interface ForgeEventIdentity {
    platform?: string
    host?: string
    owner?: string
    repo?: string
    /** "issue" | "pr" | "pipeline" */
    item_type?: string
    number?: number
    /**
     * The CI run id, for a pipeline event only (0 otherwise). A pipeline's
     * `number` is always 0, so this is the only value that names which run
     * changed — without it the frontend cannot deep-link to (or mark read) a
     * specific run.
     */
    run_id?: number
    /** "opened" | "closed" | "merged" | "reopened" | "commented" | "pipeline_done" */
    event_type?: string
    /**
     * Project that has this repository bound. The forge panel is project-scoped,
     * so a click must switch to this project before opening the tab — otherwise
     * it lands on a panel where the changed row does not exist.
     */
    project_path?: string
}

/** The issue/PR/pipeline a forge change happened on. */
export interface ForgeItemIdentity {
    type?: string
    number?: number
    title?: string
    url?: string
    state?: string
    author?: string
}

// Client message types
type ClientMessage =
    | { type: 'pong' }
    | { type: 'ping' }
    | { type: 'subscribe'; session_id: string }
    | { type: 'unsubscribe'; session_id: string }
    | { type: 'cancel'; session_id: string }
    // Declares interest in server-pushed system-resource metrics. The server
    // only samples while at least one client declares `metrics_enabled`, and at
    // the fastest interval any of them asked for.
    | { type: 'metrics_preference'; metrics_enabled: boolean; metrics_interval_ms?: number }

type EventHandler = (event: string, data: ServerEvent['data']) => void

// Module-level singleton state
const connected = ref(false)
// True once the WS connection has been established at least once.
// Used to suppress the reconnect overlay during initial page load.
const hasConnectedOnce = ref(false)
const handlers: EventHandler[] = []
const processedEventIds = new Set<string>()
const MAX_PROCESSED_IDS = 100
let ws: WebSocket | null = null
let heartbeatTimer: ReturnType<typeof setInterval> | null = null

// ── Liveness ────────────────────────────────────────────────────────────────
// `lastMessageAt` is the single liveness signal: refreshed by pings AND by real
// events, so "no message for a while" covers both a half-open socket (the far
// end is gone, the client cannot tell) and a frozen event loop that kept the
// TCP connection open.
//
// There used to be a SECOND, ping-only threshold (90s) checked alongside it. It
// could never fire: every ping also refreshed this timestamp, so "90s with no
// ping" was always preceded by "60s with no message at all". A redundant
// detector is not free — it is one more thing to keep in sync, and it made the
// liveness story look more complicated than it is. Removed.
const MESSAGE_STALE_MS = 60000
// How often liveness is re-evaluated. This is the granularity of both bounds
// below, so it is deliberately much shorter than either: a 15s tick on top of a
// 15s handshake bound would let a stuck handshake sit unnoticed for 30s. The
// check is a couple of comparisons, so a short tick costs nothing.
const HEARTBEAT_CHECK_INTERVAL_MS = 5000
// A healthy handshake takes well under a second, so this only ever fires for a
// socket that is genuinely stuck. Kept separate from MESSAGE_STALE_MS because
// the two measure different things: one is "the far end stopped talking", the
// other is "we never got to talking at all".
const HANDSHAKE_TIMEOUT_MS = 15000

// ── Foreground resume (Android / HarmonyOS) ─────────────────────────────────
// Coming back from the background is a different regime from a mid-session
// blip: the OS froze the page, the radio re-attaches, and the socket we left
// behind may already be dead at the far end while it still reads OPEN. Passive
// evidence (a 60s silence, a failed write, a 15s handshake bound) is what made
// "back from background" feel like "stuck on 正在重连".
//
// The previous answer was to rebuild unconditionally on every mobile resume.
// That repaired the dead-socket case, but it also tore down a perfectly live
// connection on every single resume — so the app flashed "连接断开" (and, on a
// slow re-attach, sat on the reconnect overlay) even when nothing was wrong.
//
// The socket is now ASKED instead of guessed: one `ping`, one `pong`, 1.5s
// (PROBE_TIMEOUT_MS below). A live socket is kept untouched; a dead one is
// dropped immediately — faster than any passive bound, and with no overlay for
// the common case. Dials made on resume still get the tighter ladder, because
// when the probe does fail the user is looking at the screen.
const RESUME_HANDSHAKE_TIMEOUT_MS = 6000
const RESUME_CHECK_INTERVAL_MS = 1000
const RESUME_RECONNECT_BASE_DELAY_MS = 500

let lastMessageAt = 0
// When the current socket began connecting — needed to time out a handshake that
// neither opens nor closes (see HANDSHAKE_TIMEOUT_MS). The bound itself is
// per-dial (a resume dial uses a tighter one), so it lives next to it.
let connectStartedAt = 0
let handshakeTimeoutMs = HANDSHAKE_TIMEOUT_MS
// True from the first resume dial until a socket actually opens. Keeps the
// tighter resume pacing across the redials that follow a failed resume dial
// (connect() is re-entered with no arguments from the retry ladder), and is
// cleared in onopen so a later mid-session blip goes back to the normal pace.
let resumePacing = false

// How long a foreground probe waits for its pong. Generous enough for a slow
// mobile round trip, short enough that a dead socket is replaced before the
// 5s overlay would even appear.
const PROBE_TIMEOUT_MS = 1500
// The probe in flight, if any. One at a time: Android reports a single physical
// resume through two listener chains, and stacking probes would only stack
// timers — the first verdict is the answer for that resume.
let pendingProbe: { timer: ReturnType<typeof setTimeout>; onDead: () => void } | null = null

// ── Diagnostics ─────────────────────────────────────────────────────────────
// `wsDirty` marks "we sent something on this socket and have not seen a single
// byte back since". A half-open socket is the shape Android leaves behind when
// the page was frozen: writes go into a dead TCP connection and appear to
// succeed. Recording it lets a close line say whether the socket was already
// useless before it closed.
let wsDirty = false

// Client ID — identifies this browser/device across sessions.
// Stored in localStorage so the server can track multiple tabs/devices independently.
const CLIENT_ID_KEY = 'clawbench_client_id'
let clientId = storageGet(CLIENT_ID_KEY)
if (!clientId) {
    // crypto.randomUUID() requires a secure context (HTTPS or localhost);
    // fallback to crypto.getRandomValues() for plain HTTP external access.
    clientId = crypto.randomUUID?.() ?? (() => {
        const bytes = crypto.getRandomValues(new Uint8Array(16))
        bytes[6] = (bytes[6] & 0x0f) | 0x40 // version 4
        bytes[8] = (bytes[8] & 0x3f) | 0x80 // variant 10
        const hex = Array.from(bytes, b => b.toString(16).padStart(2, '0')).join('')
        return `${hex.slice(0,8)}-${hex.slice(8,12)}-${hex.slice(12,16)}-${hex.slice(16,20)}-${hex.slice(20)}`
    })()
    storageSet(CLIENT_ID_KEY, clientId)
}

// Last-seen event cursor — tracks the newest terminal event already seen.
// Session-only (in-memory, deliberately NOT persisted): when the page/app is
// reloaded the cursor starts empty, so fetchPendingEvents() skips to the newest
// event and never replays stale completion notifications from a previous run.
// Within a live session the cursor advances on every terminal event, so an
// in-page WS reconnect still recovers events missed while disconnected.
let lastSeenEventId = ''

// True while a replayed event is being dispatched — either fetched via
// fetchPendingEvents() (the WS was down when it was originally broadcast) or
// replayed from the server's WS replay buffer right after a reconnect (the
// server tags those messages with `replayed: true`). Consumers use this to
// distinguish replayed background events from live foreground ones (e.g.
// suppress completion popups / mark-read).
const isReplayingEvents = ref(false)

// Mirror the in-memory cursor to the host app (Android native background
// service). The Android cursor is persisted separately in SharedPreferences and
// survives process kills, so keeping it in sync prevents the background service
// from re-delivering terminal events the user already saw in the foreground.
function syncNativeCursor(eventId: string) {
    try {
        getNative()?.updateLastSeenEventId(eventId)
    } catch {
        // Non-critical
    }
}

/**
 * Dismiss the host's native OS notification for a subject that was just read.
 *
 * The notification only auto-cancels on tap, so a user who opens the app and
 * reads the message leaves a stale notification that re-dispatches its deep
 * link when tapped later (the reported duplicate open/load). The server
 * broadcasts `status:"read"` when a session/task is marked read — from this or
 * any other client — which is the cue to clear it. Best-effort: the bridge
 * method is optional (older hosts) and a failure is non-critical.
 */
function dismissNativeNotification(taskId: string | undefined, sessionId: string | undefined) {
    try {
        const native = getNative()
        if (!native?.dismissEventNotification) return
        if (!taskId && !sessionId) return
        // The method is `void | Promise<void>` (Android sync, Electron invoke).
        // Swallow a rejection: ipcRenderer.invoke rejects if the handler throws,
        // and dismissal is best-effort — an unhandled rejection would surface
        // as noise. Mirrors useNotification.ts's nativeNotify handling.
        void Promise.resolve(native.dismissEventNotification(taskId ?? '', sessionId ?? '')).catch(() => {})
    } catch {
        // Non-critical
    }
}

/**
 * Tell the desktop shell that the session counters may have moved.
 *
 * The floating capsule is drawn by the main process, which has no WebSocket of
 * its own, so this is its only event-driven signal between poll ticks. Optional
 * on the bridge: Android drives its own refresh and older desktop builds have no
 * such channel, so an absent method is a no-op rather than an error.
 */
function notifyFloatingActivity() {
    try {
        getNative()?.notifyFloatingActivity?.()
    } catch {
        // Non-critical
    }
}

const { isAppMode, isDesktopApp } = useAppMode()

const reconnect = useReconnect({
    baseDelay: 2000,
    maxDelay: 15000,
    onReconnect: () => connect(),
})

function addProcessedId(id: string) {
    processedEventIds.add(id)
    // Evict oldest entries when set exceeds limit
    if (processedEventIds.size > MAX_PROCESSED_IDS) {
        const toRemove = processedEventIds.size - MAX_PROCESSED_IDS
        const iter = processedEventIds.values()
        for (let i = 0; i < toRemove; i++) {
            const val = iter.next().value
            if (val !== undefined) processedEventIds.delete(val)
        }
    }
}

function isDuplicate(id: string): boolean {
    return processedEventIds.has(id)
}

// Aligned with backend model.ResponsePreviewMaxRunes = 200
const PUSH_ALERT_MAX_CODE_POINTS = 200

/**
 * Truncate text for notification alert.
 * Max N Unicode code points + "…".
 * Uses [...str] to count code points (not UTF-16 code units).
 */
function truncateForPush(s: string): string {
    const chars = [...s]
    if (chars.length <= PUSH_ALERT_MAX_CODE_POINTS) return s
    return chars.slice(0, PUSH_ALERT_MAX_CODE_POINTS).join('') + '…'
}

/**
 * Get plain-text notification body from response preview data.
 * Prefers response_preview_plain (server-stripped), falls back to
 * stripMarkdownPreview on response_preview for older server versions.
 *
 * Exported because the in-app completion notification needs the exact same
 * "title + one plain line" body as the system notification — if the two
 * diverged, the same completion would read differently depending on whether
 * the page happened to be focused.
 */
export function plainPreview(data: ServerEvent['data']): string {
    if (!data) return ''
    if (data.response_preview_plain) return truncateForPush(data.response_preview_plain)
    if (data.response_preview) return stripMarkdownPreview(data.response_preview, PUSH_ALERT_MAX_CODE_POINTS)
    return ''
}

async function fetchPendingEvents() {
    try {
        const lastSeenId = lastSeenEventId
        const url = lastSeenId
            ? `/api/ai/events/pending?after=${encodeURIComponent(lastSeenId)}`
            : '/api/ai/events/pending'

        const resp = await fetch(url, { credentials: 'same-origin' })
        if (!resp.ok) return

        const data = await resp.json()
        const events: Array<{ event_id: string; event_type: string; payload: string }> = data.events || []
        if (events.length === 0) return

        // No cursor (fresh page load / app restart — the in-memory cursor is
        // empty): the client has never seen any event in this run, so there is
        // nothing to replay. The server's pending_events table keeps up to 24h
        // of terminal events (completed/cancelled/failed); replaying them all
        // would flood a fresh client with dozens of stale completion
        // popups/notifications. Instead, advance the cursor to the newest
        // event so future reconnects start from here.
        if (!lastSeenId) {
            const latest = events[events.length - 1]
            if (latest.event_id) {
                lastSeenEventId = latest.event_id
                // Also advance the native cursor so the Android background
                // service won't replay the 24h backlog after a restart.
                syncNativeCursor(latest.event_id)
            }
            // App notifications are the exception to "a fresh client gets no
            // replay": they are reminders the user asked an app to leave, and
            // `StoreNotification` already wrote them to the notification log, so
            // dropping them here means they never surface until the user opens
            // the notification center by hand. Dispatch ONLY the handlers (the
            // log store / in-page indicator) and deliberately NOT
            // `showEventBrowserNotification` — a cold start must not fire system
            // notifications for a backlog. The cursor above is still advanced so
            // the next `after=` does not pull this batch again.
            //
            // The replay flag is raised for the same reason: the handlers run,
            // but consumers that raise a LIVE popup (App.vue's completion card)
            // must stay quiet — this batch is a backlog, not something that just
            // happened.
            isReplayingEvents.value = true
            try {
                for (const event of events) {
                    const msg: ServerEvent = JSON.parse(event.payload)
                    if (msg?.event !== 'app_notification' || !msg.data) continue
                    for (const handler of handlers) {
                        handler(msg.event, msg.data)
                    }
                }
            } finally {
                isReplayingEvents.value = false
            }
            return
        }

        let latestId = lastSeenId
        // Flag replayed events so consumers can distinguish a background
        // completion that is being caught up (WS was down while it happened)
        // from a live event. Consumers like the chat completion path use this
        // to avoid auto-marking a session read for a completion the user never
        // saw happen — the unread badge must survive until the user opens it.
        isReplayingEvents.value = true
        try {
            for (const event of events) {
                const msg: ServerEvent = JSON.parse(event.payload)
                if (!msg.event || !msg.data) continue

                // Dedup check
                if (msg.id && isDuplicate(msg.id)) continue
                if (msg.id) addProcessedId(msg.id)

                // Dispatch to handlers
                for (const handler of handlers) {
                    handler(msg.event!, msg.data)
                }

                // Show browser notification. skipReplay=true: these events are
                // caught-up history (WS was down while they happened), never
                // live completions — the user didn't watch the session/task run,
                // so no notification. Mirrors the WS replay path below.
                showEventBrowserNotification(msg.event!, msg.data, true)

                if (msg.id) latestId = msg.id
            }
        } finally {
            isReplayingEvents.value = false
        }

        // Update cursor
        if (latestId !== lastSeenId) {
            lastSeenEventId = latestId
            syncNativeCursor(latestId)
        }
    } catch {
        // Non-critical
    }
}

function connect(opts?: { resumed?: boolean }) {
    // A retry scheduled a moment ago must not fire while this dial's handshake
    // is still in flight — it would tear down the connection it was meant to
    // establish. reset() is not usable here (it would zero the attempt count
    // and turn a failing ladder into a tight loop).
    reconnect.cancelPending()
    disconnect()

    // Resume pacing: a shorter handshake bound and a 1s liveness tick, for the
    // dial made on returning to the foreground AND for the redials that follow
    // it while they keep failing (the network stack is still re-attaching; a
    // 15s handshake bound per attempt is exactly the delay being complained
    // about). Cleared the moment a socket opens, so the normal cadence resumes.
    const resumed = opts?.resumed === true || resumePacing
    resumePacing = resumed
    handshakeTimeoutMs = resumed ? RESUME_HANDSHAKE_TIMEOUT_MS : HANDSHAKE_TIMEOUT_MS
    const checkInterval = resumed ? RESUME_CHECK_INTERVAL_MS : HEARTBEAT_CHECK_INTERVAL_MS

    const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const url = `${protocol}//${location.host}/api/ai/events/ws?client_id=${clientId}`
    const priorState = ws ? ws.readyState : 'none'
    appLog.i('GlobalEvents', `dial (resumed=${resumed} prev=${priorState}) ${url}`)
    wsDirty = false
    connectStartedAt = Date.now()
    // Start monitoring at dial time, not at open time. A socket that never opens
    // is exactly the case that needs watching, so the tick has to be running
    // while the handshake is still in flight. One timer covers every state.
    startHeartbeat(checkInterval)

    ws = new WebSocket(url)

    ws.onopen = () => {
        connected.value = true
        appLog.i('GlobalEvents', `open after ${Date.now() - connectStartedAt}ms`
            + ` (resumed=${resumed} prev=${priorState} isReconnect=${hasConnectedOnce.value})`)
        // True reconnect only if we've connected before — the app-startup first
        // connect already loads sessions/tasks/git, so dispatching here too
        // would duplicate those requests.
        const isReconnect = hasConnectedOnce.value
        hasConnectedOnce.value = true
        lastMessageAt = Date.now()
        // Back to the normal cadence: the resume-specific pacing was only for
        // the dials above. The tick interval is restored too — it was started
        // with the resume value at dial time, and leaving it at 1s would keep a
        // 1Hz timer running for the rest of the session.
        resumePacing = false
        handshakeTimeoutMs = HANDSHAKE_TIMEOUT_MS
        startHeartbeat(HEARTBEAT_CHECK_INTERVAL_MS)
        reconnect.reset()

        // Fetch missed events that occurred while offline
        fetchPendingEvents()

        // Notify other composables to refresh stale state
        // (sessions, tasks, git — WS-push state that may have changed
        // while disconnected beyond the 10s buffer window)
        if (isReconnect) {
            window.dispatchEvent(new CustomEvent('clawbench-reconnect'))
        }
    }

    ws.onmessage = (event) => {
        try {
            const msg: ServerEvent = JSON.parse(event.data)
            lastMessageAt = Date.now()

            if (msg.type === 'ping') {
                send({ type: 'pong' })
                return
            }

            if (msg.type === 'pong') {
                // Answer to the foreground probe (see probeAlive). The frame
                // carries nothing else; a pong is proof the socket is alive in
                // both directions, which is all the resume path needs.
                finishProbe()
                return
            }

            if (msg.type === 'event' && msg.event) {
                // Dedup check
                if (msg.id && isDuplicate(msg.id)) {
                    return
                }
                if (msg.id) {
                    addProcessedId(msg.id)
                }

                // Reset the per-message replay flag first so it never leaks from
                // the previous message (e.g. a replayed burst followed by a live
                // event must not have the live event suppressed).
                isReplayingEvents.value = false

                // Replay-buffer events (tagged `replayed: true` by the server
                // when it replays the buffered history right after a reconnect)
                // are caught-up history, not live completions — flag them so
                // consumers can suppress completion popups / notifications.
                if (msg.replayed) {
                    isReplayingEvents.value = true
                }

                // Dispatch to handlers
                for (const handler of handlers) {
                    handler(msg.event!, msg.data)
                }

                // Dismiss the host's native notification when the subject is
                // read. "read" is not a terminal/notifiable state, so it is not
                // handled by showEventBrowserNotification below — but it IS the
                // cue to clear a notification the user already acted on (the
                // reported stale-notification / duplicate deep-link defect).
                if ((msg.event === 'session_update' || msg.event === 'task_update')
                    && (msg.data as Record<string, unknown>)?.status === 'read') {
                    const d = msg.data as Record<string, unknown>
                    dismissNativeNotification(
                        d.task_id as string | undefined,
                        d.session_id as string | undefined,
                    )
                }

                // Dispatch chat_recommendation for the chat input bar to auto-fill / show a suggestion chip
                if (msg.event === 'chat_recommendation') {
                    window.dispatchEvent(new CustomEvent('clawbench-recommendation', { detail: msg.data }))
                }

                // A session title changed outside the rename flow (automatic AI
                // rename). The client that renamed learns the title from its own
                // response; this event exists so OTHER clients — and this one,
                // when it did not initiate the rename — converge. Dispatched as a
                // window event so App.vue can update the open chat header and
                // refresh a mounted session list.
                if (msg.event === 'session_title_update') {
                    window.dispatchEvent(new CustomEvent('clawbench-session-title-update', { detail: msg.data }))
                }

                // A session left the visible list (archived or destroyed) on
                // ANOTHER device. Replayed events are included on purpose: a
                // client that was offline when the session was removed still has
                // it open, and the replay buffer is the only notification it will
                // ever get. App.vue drops the row and, when the session it has
                // open is the one that vanished, leaves it.
                if (msg.event === 'session_removed') {
                    window.dispatchEvent(new CustomEvent('clawbench-session-removed', { detail: msg.data }))
                }

                // The server's idle reaper reclaimed auto-created port mappings
                // (idle 30 minutes). Dispatched as a window event so
                // usePortForward drops this device's local listeners and refreshes.
                // Replayed events are included: a client that was offline still
                // holds listeners the registry no longer knows about.
                if (msg.event === 'port_mapping_reclaimed') {
                    window.dispatchEvent(new CustomEvent('clawbench-port-mapping-reclaimed', { detail: msg.data }))
                }

                // Forge (GitHub/GitLab) change events: re-derive the unread
                // badge on LIVE events only. Replayed events are caught-up
                // history, so they must not inflate the badge after a reconnect.
                // The count is refetched (debounced) rather than incremented
                // locally so it stays correct after the tab has been opened.
                if (msg.event === 'forge_event' && !msg.replayed) {
                    useForgeUnread().onForgeEvent()
                }

                // Meeting events (remote-control request, someone joining, a
                // member starting to share, the minutes finishing). Deliberately
                // NOT routed through showEventBrowserNotification: its gate is
                // "is the page focused", while these must reach a host who is
                // using the app on another tab. See handleMeetingEvent.
                if (msg.event === 'live_event' && !msg.replayed) {
                    handleMeetingEvent(msg.data)
                }

                // Browser notification: when page is not focused, show browser
                // notification for terminal events (completed/cancelled/failed/
                // card_pending). Replayed events are caught-up history
                // and never notify.
                showEventBrowserNotification(msg.event!, msg.data, true)

                // The desktop floating capsule keeps its own copy of the session
                // counters (it polls /api/ai/sessions/overview from the main
                // process, with no WebSocket of its own). Tell it when something
                // here could have changed them, so it does not wait out its 15s
                // poll. Reported on the same conditions as the notification
                // above, but through a SEPARATE bridge call: showBrowserNotification
                // is gated by the desktop-notification setting and by page focus,
                // and the capsule must track the counters either way.
                if (!msg.replayed) notifyFloatingActivity()

                // Update last seen event cursor for offline recovery
                // Only update for terminal-state events that are persisted server-side
                if (msg.id) {
                    const status = (msg.data as Record<string, unknown>)?.status as string | undefined
                    const isTerminal = (msg.event === 'session_update' && (status === 'completed' || status === 'cancelled' || status === 'card_pending'))
                        || (msg.event === 'task_update' && (status === 'completed' || status === 'failed' || status === 'cancelled'))
                    if (isTerminal) {
                        lastSeenEventId = msg.id
                        // Keep the Android native cursor in sync so background
                        // push won't re-deliver an event already seen here.
                        syncNativeCursor(msg.id)
                    }
                }
            }
        } catch {
            // Ignore malformed messages
        }
    }

    ws.onclose = (event) => {
        // The CloseEvent is the single most valuable piece of evidence here and
        // used to be dropped on the floor (the handler took no argument). Code
        // 1006 = abnormal close with no close frame (typical mobile kill);
        // reason "replaced" = this client_id was taken over by another
        // connection — see internal/ws/manager.go Subscribe().
        appLog.w('GlobalEvents', `close code=${event.code} reason=${event.reason || '-'}`
            + ` clean=${event.wasClean} dirty=${wsDirty}`
            + ` lived=${Date.now() - connectStartedAt}ms`
            + ` sinceMsg=${lastMessageAt ? Date.now() - lastMessageAt : -1}ms`)
        connected.value = false
        stopHeartbeat()

        if (reconnect.shouldReconnect()) {
            reconnect.scheduleReconnect()
        } else {
            appLog.w('GlobalEvents', 'close: not scheduling a retry — reconnect is disabled')
        }
    }

    ws.onerror = () => {
        // onclose will fire after this. Logged anyway: an error with no
        // following close is the signature of a socket the network stack has
        // already abandoned, and that absence is only visible if the error
        // itself was recorded.
        appLog.w('GlobalEvents', `socket error (readyState=${ws?.readyState ?? 'none'})`)
    }
}

/**
 * Classify the current socket. `null` means healthy — anything else is a
 * reason to dial again.
 *
 * ── Why this is ONE function (do not split it up again) ─────────────────────
 * Deciding "is this connection usable" used to be spread over four places, each
 * asking a slightly different question:
 *
 *   1. the close handler            — "did it close?"
 *   2. a periodic tick (60s)        — "OPEN but no message?"
 *   3. a periodic tick (90s)        — "OPEN but no ping?"   (never fired)
 *   4. the foreground resume        — its own copy of all of the above
 *
 * Every one of them was written to plug a hole the others left, and each new
 * hole got a new detector instead of a better shared question. That is how the
 * "back from background, never reconnects, only a force-quit fixes it" bug
 * appeared: a fix on 2026-10-15 taught the resume path to leave a CONNECTING
 * socket alone (correct — do not tear down a healthy in-flight handshake), but
 * no existing detector covered a handshake that is stuck in CONNECTING forever,
 * so the one state that needed killing became the one state nothing looked at.
 *
 * So: adding a new "looks alive but is not" case means adding a branch HERE.
 * Do not hang a fifth timer or a second resume-path check off the side — that
 * is exactly the shape that produced the bug above. The test for whether this
 * refactor is still intact: `grep -n readyState useGlobalEvents.ts` should show
 * this function and `send()`, nothing else.
 *
 * ── The two clocks are not redundant ────────────────────────────────────────
 *
 *  - `handshake-timeout`: a socket stuck in CONNECTING. Mobile clients land
 *    here after returning from the background — the handshake was started while
 *    the OS had the page frozen, the network stack dropped it, and NEITHER
 *    onopen NOR onclose ever fires. A CONNECTING socket is not OPEN (so the
 *    silence check below never looks at it) and never closes (so no reconnect
 *    is scheduled). Left alone the client sits on "连接断开，正在重连…" until the
 *    app is force-quit and relaunched. A healthy handshake takes well under a
 *    second, so a generous bound is still short.
 *
 *  - `silent`: OPEN but no message for MESSAGE_STALE_MS. The server pings every
 *    30s, so silence means the other end is gone (half-open socket) or our own
 *    event loop was frozen while the TCP connection stayed open. This bound
 *    must stay above the ping interval, which is why it is its own constant
 *    rather than reusing HANDSHAKE_TIMEOUT_MS.
 *
 * They measure different things — "the far end stopped talking" versus "we
 * never got to talking at all" — so they cannot be merged into one number. A
 * ping-only threshold that was ALSO checked here (90s) was removed: every ping
 * refreshed the same timestamp the silence check reads, so it could never fire
 * first. One redundant detector is cheap to write and expensive to reason
 * about later.
 *
 * ── `verifyOpen` ────────────────────────────────────────────────────────────
 * The resume path passes it: an OPEN socket that passes the passive checks is
 * reported as `'probe'` instead of `null`, meaning "looks fine, but ask it
 * before believing it". Both the silence window and the server's 30s ping are
 * far too slow for a resume — the user is looking at the screen — and a frozen
 * page's socket is routinely dead at the far end while reading OPEN. The
 * round trip is the only answer that arrives in time. This is a verdict, not a
 * second policy: the two clocks above still decide everything else.
 */
type SocketFailure = 'absent' | 'handshake-timeout' | 'silent' | 'probe' | null

// Overloads so the tick's call site cannot see 'probe': it never asks for it,
// and `recycle()` has no meaning for it.
function socketFailure(now: number): Exclude<SocketFailure, 'probe'>
function socketFailure(now: number, verifyOpen: true): SocketFailure
function socketFailure(now: number, verifyOpen = false): SocketFailure {
    if (!ws) return 'absent'
    if (ws.readyState === WebSocket.CONNECTING) {
        return now - connectStartedAt > handshakeTimeoutMs ? 'handshake-timeout' : null
    }
    if (ws.readyState === WebSocket.OPEN) {
        if (now - lastMessageAt > MESSAGE_STALE_MS) return 'silent'
        return verifyOpen ? 'probe' : null
    }
    // CLOSING / CLOSED: the close handler owns the retry.
    return 'absent'
}

/**
 * Ask the socket whether it is alive. `onDead` runs when no pong arrives within
 * PROBE_TIMEOUT_MS; a live socket calls back with nothing to do.
 *
 * The ping goes through `send()`, which drops it unless the socket is OPEN — so
 * this never inspects socket state itself (see the classifier above). Only one
 * probe is tracked at a time: the two signals Android emits for one resume must
 * share one verdict, not stack timers.
 */
function probeAlive(onDead: () => void) {
    if (pendingProbe) {
        // Returning early here silently reuses the earlier verdict. If that
        // earlier probe was started in a different situation (e.g. before a
        // resume), the resume gets no probe of its own — worth seeing.
        appLog.i('GlobalEvents', 'probe skipped — one already in flight')
        return
    }
    appLog.i('GlobalEvents', `probe ping (readyState=${ws?.readyState ?? 'none'})`)
    const timer = setTimeout(() => {
        if (!pendingProbe) return
        pendingProbe = null
        onDead()
    }, PROBE_TIMEOUT_MS)
    pendingProbe = { timer, onDead }
    send({ type: 'ping' })
}

/** The pong arrived: the socket is alive, cancel the verdict timer. */
function finishProbe() {
    if (!pendingProbe) return
    appLog.i('GlobalEvents', 'probe pong — socket kept, no redial')
    clearTimeout(pendingProbe.timer)
    pendingProbe = null
}

function clearProbe() {
    if (!pendingProbe) return
    appLog.i('GlobalEvents', 'probe cancelled')
    clearTimeout(pendingProbe.timer)
    pendingProbe = null
}

/** Drop the current socket and schedule one retry, whatever killed it. */
function recycle(failure: Exclude<SocketFailure, null | 'probe'>) {
    appLog.w('GlobalEvents', `connection ${failure} — reconnecting`
        + ` (${failure === 'handshake-timeout'
            ? `connecting ${Date.now() - connectStartedAt}ms, bound ${handshakeTimeoutMs}ms`
            : `silent ${Date.now() - lastMessageAt}ms, bound ${MESSAGE_STALE_MS}ms`})`)
    // disconnect() detaches onclose, so the abandoned socket cannot schedule a
    // competing reconnect; the explicit schedule below owns the retry.
    disconnect()
    if (reconnect.shouldReconnect()) {
        reconnect.scheduleReconnect()
    } else {
        appLog.w('GlobalEvents', `recycle(${failure}): no retry scheduled — reconnect is disabled`)
    }
}

function disconnect() {
    stopHeartbeat()
    clearProbe()
    if (ws) {
        // Deliberately not logged here: disconnect() is called on every dial and
        // its callers log why they wanted the socket gone, which is the useful
        // half of the fact.
        ws.onclose = null // prevent reconnect
        ws.close()
        ws = null
    }
    connected.value = false
    wsDirty = false
}

function send(msg: ClientMessage) {
    if (ws && ws.readyState === WebSocket.OPEN) {
        if (msg.type === 'pong' || msg.type === 'ping') wsDirty = true
        ws.send(JSON.stringify(msg))
    } else {
        // Dropped silently before. A ping that never left (the foreground probe
        // goes through here) is exactly how a probe reports "dead" for the wrong
        // reason, so the drop has to be visible.
        appLog.w('GlobalEvents', `send ${msg.type} dropped — socket ${ws ? `readyState=${ws.readyState}` : 'absent'}`)
    }
}

function startHeartbeat(intervalMs: number = HEARTBEAT_CHECK_INTERVAL_MS) {
    stopHeartbeat()
    heartbeatTimer = setInterval(() => {
        const failure = socketFailure(Date.now())
        if (failure) recycle(failure)
    }, intervalMs)
}

function stopHeartbeat() {
    if (heartbeatTimer) {
        clearInterval(heartbeatTimer)
        heartbeatTimer = null
    }
}

/** How each meeting event is presented in-app: glyph, tone, and whether it is
 *  worth a sound. Joins and screen shares are ambient (a tone for every one of
 *  them would make a five-person meeting unlivable); a control request and a
 *  finished/failed summary are things the host must act on or look at. */
const MEETING_EVENT_PRESENTATION: Record<string, { icon: ToastIconKey; type: ToastType; sound: boolean }> = {
    control_request: { icon: 'hand', type: 'info', sound: true },
    viewer_joined: { icon: 'chat', type: 'info', sound: false },
    screen_share: { icon: 'eye', type: 'info', sound: false },
    minutes_ready: { icon: 'file', type: 'success', sound: true },
    minutes_failed: { icon: 'error', type: 'error', sound: true },
    transcript_ready: { icon: 'file', type: 'success', sound: true },
    transcript_failed: { icon: 'error', type: 'error', sound: true },
    revised_ready: { icon: 'file', type: 'success', sound: true },
    revised_failed: { icon: 'error', type: 'error', sound: true },
}

/**
 * Announce one meeting event to the host.
 *
 * Three gates, in order:
 *
 *   1. only the HOST is told. The server broadcasts to every client of the
 *      project — viewers' devices included — and a viewer has nothing to
 *      answer (their request is the one being announced);
 *   2. never while the meeting page is on screen: the participants dock already
 *      shows the request, so anything more is noise;
 *   3. a hidden document counts as "not looking at the meeting" (that is the
 *      page-visibility rule), which is exactly when the OS notification is
 *      wanted.
 *
 * Two surfaces, because neither alone covers the cases:
 *
 *   - the in-app toast is the only one that survives a FOCUSED window, which is
 *     precisely the situation this exists for (host using the app on another
 *     tab);
 *   - the OS notification is the only one that survives a backgrounded app.
 *     Its existing gates (page focus / window on screen / app foreground)
 *     suppress it whenever the app is already in front, so the two never
 *     double up in practice.
 */
function handleMeetingEvent(data: ServerEvent['data']): void {
    const token = data?.token || ''
    const body = data?.body || ''
    if (!token || !body) return
    if (!shouldNotifyMeeting(token)) return

    const eventType = data?.event_type || ''
    const presentation = MEETING_EVENT_PRESENTATION[eventType] ?? {
        icon: 'info' as ToastIconKey,
        type: 'info' as ToastType,
        sound: false,
    }
    const title = data?.title || gt('nav.meeting')
    const open = () => {
        window.dispatchEvent(new CustomEvent('clawbench-open-meeting', {
            detail: { token, projectPath: data?.project_path },
        }))
    }

    useToast().show(`${title} · ${body}`, {
        icon: presentation.icon,
        type: presentation.type,
        duration: 6000,
        onClick: open,
    })
    // Immediate, not deferred: this alert exists precisely because the host is
    // not looking at the meeting page (other tab / backgrounded app), so the
    // completion chime's "wait until visible" rule (#728) must not apply here.
    if (presentation.sound) playImmediateNotificationSound()

    showBrowserNotification(title, {
        body,
        tag: `clawbench-live-${token}`,
        onClick: open,
        nav: { meetingToken: token, projectPath: data?.project_path },
    })
}

/**
 * Push notification title/alert formatting.
 * Aligned with DingTalk templates (the canonical source of truth).
 *
 * session_update:
 *   completed:          title=SessionCompleted, alert=responsePreview || SessionCompleted
 *   cancelled:          title=SessionCancelled, alert=responsePreview || SessionCancelled
 *   card_pending:       title=ActionRequired,  alert=cardTitle || ActionRequired
 *
 * task_update:
 *   running:            title=TaskStarted,     alert=taskName
 *   completed:          title=TaskCompleted,   alert=responsePreview || TaskCompleted
 *   failed:             title=TaskFailed,      alert=responsePreview || TaskFailed
 *   cancelled:          title=TaskCancelled,   alert=responsePreview || TaskCancelled
 *
 * forge_event:
 *   title = "owner/repo 议题 #12 · 合并" (kind + item + reason)
 *   alert = the item title (the one field the event does not otherwise carry)
 */
/**
 * Show a browser notification for a terminal event.
 *
 * The system-notification decision is gated by the local `desktopNotification`
 * setting (inside showBrowserNotification) and by page focus — NOT by the
 * server-side `push_mode`. push_mode selects the mobile/IM channel; a user on
 * DingTalk push still wants their desktop tab to notify them. Gating on it here
 * also made the switch unreachable for anyone who had picked DingTalk/飞书.
 *
 * @param skipReplay when true, a replay-phase (caught-up history) event does
 *   NOT produce a notification — it is suppressed like a background event
 *   would be. Callers use this for events that arrive via fetchPendingEvents()
 *   or the WS replay buffer after a reconnect.
 */
function showEventBrowserNotification(event: string, data: ServerEvent['data'], skipReplay = false) {
    if (!data) return

    // A replay-phase event is caught-up history, not a live completion. Both
    // call sites pass skipReplay=true; whether THIS frame is a replay is
    // decided by the flag, which is set for the pending-event batch
    // (fetchPendingEvents) and for frames the server tags `replayed` (WS buffer
    // after a reconnect). A live frame arrives with the flag cleared, so it
    // still notifies.
    if (skipReplay && isReplayingEvents.value) return

    // Only show notification when page is not focused
    if (document.visibilityState === 'visible' && document.hasFocus()) return

    let title: string
    let alert_: string
    let onClick: (() => void) | undefined
    // The assistant message the notification is about, when the server could
    // identify it. Lets the click land on that message instead of the bottom of
    // the session — the preview walk skips text-less messages, so the newest
    // assistant row is not always the one the body describes.
    let messageId: number | undefined
    // The forge item this event is about, when it is a forge event with a
    // usable identity. Hoisted out of the branch so the notification payload
    // below (built after the branch) can carry it to the native shell.
    let forgeTarget: ForgeTarget | undefined

    if (event === 'session_update') {
        const status = data.status
        if (status !== 'completed' && status !== 'cancelled' && status !== 'card_pending') return

        // Default title/alert per status
        if (status === 'completed') {
            title = gt('chat.push.sessionCompleted')
            alert_ = plainPreview(data) || gt('chat.push.sessionCompleted')
        } else if (status === 'cancelled') {
            title = gt('chat.push.sessionCancelled')
            alert_ = plainPreview(data) || gt('chat.push.sessionCancelled')
        } else {
            // card_pending — a card is waiting for the user in that session
            title = gt('chat.push.actionRequired')
            alert_ = data.card_title || gt('chat.push.actionRequired')
        }

        // Click: navigate to the session
        const sessionId = data.session_id
        const projectPath = data.project_path
        messageId = data.message_id
        // A waiting card raised by a workflow node names that node: the click
        // lands on the node's view instead of the run overview.
        const wn = data.workflow_node
        const workflowNode = wn && wn.run_session_id && wn.node_id
            ? {
                runSessionId: wn.run_session_id,
                nodeId: wn.node_id,
                nodeName: wn.node_name || '',
                execId: wn.exec_id || '',
                sessionId: wn.session_id || '',
            }
            : undefined
        if (sessionId) {
            onClick = () => {
                window.dispatchEvent(new CustomEvent('clawbench-open-session', {
                    detail: { sessionId, projectPath, workflowNode },
                }))
            }
        }
    } else if (event === 'task_update') {
        const status = data.status
        if (status !== 'running' && status !== 'completed' && status !== 'failed' && status !== 'cancelled') return

        const sessionTitle = data.session_title || ''

        if (status === 'running') {
            title = gt('chat.push.taskStarted')
            alert_ = sessionTitle || gt('chat.push.taskStarted')
        } else if (status === 'completed') {
            title = gt('chat.push.taskCompleted')
            alert_ = plainPreview(data) || gt('chat.push.taskCompleted')
        } else if (status === 'failed') {
            title = gt('chat.push.taskFailed')
            alert_ = plainPreview(data) || gt('chat.push.taskFailed')
        } else {
            // cancelled
            title = gt('chat.push.taskCancelled')
            alert_ = plainPreview(data) || gt('chat.push.taskCancelled')
        }

        // Click: navigate to the task
        const taskId = data.task_id
        const executionId = data.execution_id
        const projectPath = data.project_path
        messageId = data.message_id
        if (taskId) {
            onClick = () => {
                window.dispatchEvent(new CustomEvent('clawbench-open-task', {
                    detail: { taskId, executionId, projectPath },
                }))
            }
        }
    } else if (event === 'forge_event') {
        const ev = data.event
        const item = data.item
        // Without an identity there is nothing meaningful to render (and no
        // reason to interrupt the user), so bail rather than emit a bare title.
        if (!ev?.event_type) return

        const slug = [ev.owner, ev.repo].filter(Boolean).join('/')
        const kind = eventKindLabel(ev.item_type || item?.type || '')
        const reason = unreadReasonLabel(ev.event_type)
        // A pipeline carries no item number (the syncer builds it with Number 0),
        // so the falsy check below already drops it — rendering "#0" would look
        // like a broken reference.
        const num = ev.number || item?.number
        const ref = num ? ` #${num}` : ''
        title = [slug, `${kind}${ref}`.trim(), reason].filter(Boolean).join(' · ')
        alert_ = item?.title || reason

        // Click: open THIS item's detail, switching projects first when the
        // change belongs to a repository bound by another project (the panel is
        // project-scoped, so the row only exists there).
        //
        // The target carries the opaque read key rather than (type, number): a
        // pipeline's number is always 0, so its identity is the run id
        // ("pipeline/run:<id>") — which the backend now sends as `run_id`
        // precisely so a pipeline click can land on the run that changed.
        const projectPath = ev.project_path
        const itemType = (ev.item_type || item?.type) as ForgeTarget['type'] | undefined
        const runId = ev.run_id || 0
        forgeTarget = itemType === 'issue' || itemType === 'pr' || itemType === 'pipeline'
            ? {
                projectPath,
                type: itemType,
                number: num || 0,
                runId,
                itemKey: forgeTargetItemKey(itemType, num || 0, runId),
            }
            : undefined
        onClick = () => {
            window.dispatchEvent(new CustomEvent('clawbench-open-forge', {
                detail: { projectPath, target: forgeTarget },
            }))
        }
    } else if (event === 'usage_meter_update') {
        // The wording is rendered server-side (it carries numbers such as
        // "used $9.20 vs $6.67 expected") and arrives in the payload; there is
        // no status enum to translate here. A missing title means a malformed
        // event, which must not produce an empty notification.
        title = String(data.title || '')
        alert_ = String(data.body || '')
        if (!title) return
        onClick = () => {
            window.dispatchEvent(new CustomEvent('clawbench-open-usage-meter'))
        }
    } else if (event === 'mail_event') {
        // New inbox mail. Same server-rendered wording as usage_meter: the
        // sync pass owns the subject/sender and localizes once, so there is
        // nothing to translate here.
        title = String(data.title || '')
        alert_ = String(data.body || '')
        const mailMessageId = data.mail_message_id
        if (!title || !mailMessageId) return
        onClick = () => {
            window.dispatchEvent(new CustomEvent('clawbench-open-mail', {
                detail: { messageId: mailMessageId },
            }))
        }
    } else if (event === 'app_notification') {
        // 应用写的一条提醒（/api/apps/_notify）。标题与正文都由应用给，平台原样
        // 显示——它不该替应用改写措辞。点它只会切到通知中心，因为应用没有
        // "某个会话/某封邮件"可跳。
        title = String(data.title || '')
        alert_ = String(data.body || '')
        if (!title) return
        onClick = () => {
            window.dispatchEvent(new CustomEvent('clawbench-open-notifications'))
        }
    } else {
        return
    }

    try {
        playNotificationSound()
        showBrowserNotification(title, {
            body: alert_,
            tag: `clawbench-${event}-${data.session_id || data.task_id || data.event?.repo || Date.now()}`,
            nav: {
                sessionId: data.session_id,
                taskId: data.task_id,
                executionId: data.execution_id,
                projectPath: data.project_path,
                // The assistant message this notification is about, so the
                // click can scroll to it rather than just opening the session.
                messageId,
                // Forge notifications carry no session/task id, so the native
                // shell needs an explicit discriminator — otherwise its
                // sessionId/taskId branches both miss and the click is dropped.
                forge: event === 'forge_event',
                // Same reason as `forge`: a usage event has no session/task id,
                // so the native shell needs its own discriminator or the click
                // is silently dropped.
                usageMeter: event === 'usage_meter_update',
                // Mail notifications carry only a cached mail_messages id.
                mailMessageId: event === 'mail_event' ? data.mail_message_id : undefined,
                // The item to open, so the desktop shell's click deep-links
                // instead of only raising the tab. Spread (not referenced) so
                // the object crosses the IPC boundary as plain data.
                ...(forgeTarget ? { forgeTarget } : {}),
            },
            onClick,
        })
    } catch {
        // Non-critical
    }
}

export function useGlobalEvents() {
    // WebSocket connection status: 'connected' | 'reconnecting' | 'disconnected'
    const wsStatus = computed(() => {
        if (connected.value) return 'connected'
        if (reconnect.reconnecting.value) return 'reconnecting'
        return 'disconnected'
    })

    function onEvent(handler: EventHandler) {
        handlers.push(handler)
        return () => {
            const idx = handlers.indexOf(handler)
            if (idx !== -1) handlers.splice(idx, 1)
        }
    }

    // Visibility change: disconnect WebSocket on background in app mode.
    // Mobile OS throttles/kills background connections, so keeping WS alive
    // is unreliable and wastes resources. The heartbeat monitor may keep
    // reconnecting a connection that the OS will just kill again.
    // In browser mode, keep WS alive on background so that browser
    // notifications can be shown for terminal events (completed/cancelled/
    // card_pending/failed). Desktop browsers keep WS alive in background.
    //
    // The Electron shell reports isNativeApp() === true (it is a native host),
    // but it must be treated like a desktop browser, NOT like Android: its
    // window is merely minimized and the process keeps running, so the socket
    // is never killed by an OS. Dropping it here would mean no event ever
    // reaches showBrowserNotification while minimized — i.e. no notifications
    // at all, defeating the whole purpose of the desktop shell. Hence the
    // isDesktopApp guard.
    //
    // Design principle: the foreground branch is self-contained — it resets
    // reconnect state and reconnects without depending on any timer that may
    // have been scheduled during the background ('hidden') branch. This
    // eliminates the old race where setTimeout(reset, 100) was frozen by
    // Android's pauseTimers() and fired unpredictably (or never) on resume.
    //
    // "Returning to foreground" must be driven by a RELIABLE signal. The
    // background branch disables reconnect, and `disabled` is STICKY — only
    // reset() clears it. Relying on `visibilitychange === 'visible'` alone
    // strands the client: Android's WebView does not reliably deliver
    // visibilitychange (the repo documents this and added an unconditional
    // native resume hook for exactly this reason — see useAppForeground), so
    // when the 'visible' event never arrives the socket stays dead forever
    // (onclose and the heartbeat both gate on shouldReconnect(), which is false
    // while disabled). The user then sees the "连接断开，正在重连…" overlay until
    // they force-quit and relaunch the app, which re-runs init() -> connect().
    // Both sources therefore funnel into resyncForeground().
    //
    // ── Why the mobile path asks instead of rebuilding ──────────────────────
    // On Android/HarmonyOS the OS freezes the page while paused. The socket we
    // come back to may be dead at the far end while still reading OPEN — but it
    // very often is not, and the previous "rebuild unconditionally on mobile"
    // answer tore down a live connection on every single resume. That is what
    // the user sees as "从后台切回前台就断连": `disconnect()` flips
    // connected=false before the new handshake even starts, so the header dot
    // and the resources panel report a disconnection that never happened, and
    // on a slow re-attach the reconnect overlay follows. A restart "fixed" it
    // only because a fresh page load suppresses the overlay until its first
    // connect.
    //
    // So: probe. A live socket answers within a round trip and is kept
    // untouched; a dead one is dropped after PROBE_TIMEOUT_MS — still much
    // faster than the 60s silence window or the server's 30s ping, both of
    // which are far too slow to stare at. The browser/Electron path asks the
    // same question for the same reason (their sockets survive a tab switch,
    // and rebuilding them would drop live stream events for nothing).
    //
    // `clawbench-foreground` is dispatched on EVERY foreground entry,
    // including one where the socket was kept: other composables re-sync their
    // own state from it (the overlay timer, the chat session reopen), and
    // skipping it was how a double resume signal used to leave the overlay
    // counting down against a socket that was never going to change.
    function resyncForeground(info?: { light?: boolean }) {
        const now = Date.now()
        // One question, the same one the liveness tick asks — plus, when the
        // passive signals all say "fine", one round trip to prove it. Asked
        // ONCE here, before the light branch: the light path needs the same
        // verdict ("OPEN and fresh" is exactly `probe`), and asking it here is
        // what keeps this function from reading `readyState` itself.
        const failure = socketFailure(now, true)
        // 从浏览器页面回来：连接一直活着（网页只是被另一页盖住），只做一次
        // 存活探测就够——重新拨号会白等一轮握手，用户感觉是「切回来卡一下」。
        // 但 `clawbench-foreground` 这条广播照发：它必须在**每次**进入前台时发，
        // 别的 composable 靠它同步自己的状态（overlay 计时器、会话重开），漏发
        // 就是之前那个「计时器对着一条不会变的 socket 倒数」的 bug。
        //
        // `failure === 'probe'` 而不是自己比 `readyState`：轻量恢复只对「开着
        // 且不静默」的连接生效；socket 已死 / 在静默 / 握手卡住都落到下面的
        // 完整路径去重拨。
        if (info?.light && failure === 'probe') {
            probeAlive(() => {
                appLog.w('GlobalEvents', 'resume(light): probe timed out — reconnecting')
                connect()
            })
            window.dispatchEvent(new CustomEvent('clawbench-foreground'))
            return
        }
        const mobileApp = isAppMode.value && !isDesktopApp.value
        // Always clear the sticky disabled flag (set by the background branch)
        // and any stale attempt count left by backgrounded reconnect attempts
        // the OS killed. Must run on every foreground entry.
        reconnect.reset(mobileApp ? { baseDelay: RESUME_RECONNECT_BASE_DELAY_MS } : undefined)

        // Logged BEFORE acting, and with the state it was judged on: the
        // decision (keep / probe / redial) is only meaningful next to whether
        // there was a socket at all and in what state.
        appLog.i('GlobalEvents', `resume: verdict=${failure ?? 'healthy'}`
            + ` mobileApp=${mobileApp} readyState=${ws?.readyState ?? 'none'}`
            + ` sinceMsg=${lastMessageAt ? now - lastMessageAt : -1}ms`
            + ` sinceDial=${connectStartedAt ? now - connectStartedAt : -1}ms`)
        if (failure === 'probe') {
            probeAlive(() => {
                appLog.w('GlobalEvents', 'resume: probe timed out — reconnecting')
                connect({ resumed: mobileApp })
            })
        } else if (failure) {
            appLog.w('GlobalEvents', `resume: ${failure} — reconnecting`)
            connect({ resumed: mobileApp })
        } else {
            appLog.i('GlobalEvents', 'resume: socket kept')
        }
        // Emit a custom event that other composables can listen to
        window.dispatchEvent(new CustomEvent('clawbench-foreground'))
    }

    function handleVisibilityChange() {
        if (document.visibilityState === 'visible') {
            appLog.i('GlobalEvents', 'visibilitychange → visible, resyncing')
            resyncForeground()
        } else {
            if (isAppMode.value && !isDesktopApp.value) {
                // 安卓上浏览器是**独立的一页**（BrowserActivity）：打开它会让主
                // 界面走 onPause，visibilitychange 跟着变 hidden，但那不是进后台
                // ——网页只是被另一页盖住，事件一条没丢。照旧规则断连的代价很
                // 实在：服务端把浏览器认领清掉（认领的生命周期就是这条连接），
                // AI 的 browser_* 命令再没人接，等 8 秒后报「没有在线的客户端」。
                // 所以断之前先问原生壳一句「整个 App 还在前台吗」。
                if (appStillInFront()) {
                    appLog.i('GlobalEvents', `visibilitychange → ${document.visibilityState},`
                        + ' but the app is still in front (browser page) — keeping the socket')
                    return
                }
                // App mode: disconnect WebSocket on background.
                // Disable reconnect to prevent the onclose handler from
                // scheduling reconnects while backgrounded (the OS will
                // just kill them again, wasting resources and battery).
                // This is the first invisible step of every stuck-reconnect
                // report — the matching foreground reset is the thing that has
                // to clear `disabled`, so the pair is logged on both ends.
                appLog.i('GlobalEvents', `visibilitychange → ${document.visibilityState},`
                    + ' app mode: disconnecting + disabling reconnect')
                disconnect()
                reconnect.disable()
                // No setTimeout(reset, 100) here — the foreground branch
                // handles the reset atomically. The old setTimeout approach
                // was fragile: Android pauseTimers() froze it, and even
                // without pauseTimers it created a 100ms window where
                // reconnect was disabled but no foreground event had fired.
            }
            // Browser mode (and the Electron shell): keep WS alive so
            // background/minimized notifications still arrive.
        }
    }

    /**
     * 整个 App 还在前台吗（主界面被浏览器页面盖住也算在前台）。
     *
     * 只有安卓壳有这个能力（`isAppInForeground`）；老壳、桌面壳、纯浏览器一律
     * 按「不是」处理，走原来的规则。
     */
    function appStillInFront(): boolean {
        try {
            return getNative()?.isAppInForeground?.() === true
        } catch {
            return false
        }
    }

    let initialized = false
    // Unsubscribe handle for the native resume hook; cleared in destroy().
    let removeResumeListener: (() => void) | null = null
    function init() {
        if (initialized) return
        initialized = true
        // Ensure the native foreground bridges are installed. Idempotent — the
        // composable installs them once per module instance.
        useAppForeground()
        document.addEventListener('visibilitychange', handleVisibilityChange)
        // Reliable resume signal (Android native onResume). On Android the
        // WebView may never deliver a 'visible' visibilitychange, so without
        // this the client could stay permanently disconnected after a resume.
        removeResumeListener = onAppResume(resyncForeground)
        // Initial connect
        connect()
    }

    function destroy() {
        document.removeEventListener('visibilitychange', handleVisibilityChange)
        removeResumeListener?.()
        removeResumeListener = null
        disconnect()
        // ISS-192: Clear handlers and state on destroy to prevent stale closures
        // from firing after SPA hot project switch.
        handlers.length = 0
        processedEventIds.clear()
        lastSeenEventId = ''
        lastMessageAt = 0
        connectStartedAt = 0
        // The resume pacing is per-connection state; a re-init must not inherit
        // it from whatever the previous instance was doing.
        resumePacing = false
        handshakeTimeoutMs = HANDSHAKE_TIMEOUT_MS
        clearProbe()
        hasConnectedOnce.value = false
        initialized = false
    }

    return {
        connected,
        hasConnectedOnce,
        wsStatus,
        isReplayingEvents,
        connect,
        disconnect,
        onEvent,
        sendWsMessage: send,
        init,
        destroy,
    }
}

// ── Test-only helpers ────────────────────────────────────────────────────────
// The last-seen cursor is intentionally session-only (in-memory). These hooks
// let tests seed/read it since localStorage is no longer the backing store.
/** Seed the in-memory last-seen cursor (simulates an established session). */
export function _seedLastSeenEventIdForTesting(id: string) {
    lastSeenEventId = id
}

/** Read the current in-memory last-seen cursor. */
export function _getLastSeenEventIdForTesting(): string {
    return lastSeenEventId
}

