/**
 * Free-dialog mode (shown as 连续对话 in the UI): the microphone stays open,
 * the user talks, and a turn is sent to the assistant when they say a trigger
 * word or simply stop talking. Once the reply has been read out, listening
 * resumes — and if the user starts speaking while it is still being generated
 * or read aloud, the turn is cut short.
 *
 * State machine:
 *
 *   idle ──start()──▶ listening ⇄ thinking ⇄ speaking ──stop()──▶ idle
 *
 *   listening  microphone open, streaming to the recogniser
 *   thinking   a turn was sent, waiting for the reply to finish
 *   speaking   the reply is being read aloud (auto-speech)
 *
 * "Cut in" covers the whole reply, not only the read-aloud: the interrupt
 * listener runs in BOTH thinking and speaking, because a long generation is
 * exactly when a user most wants to say "等等，不是这个意思" and the text is not
 * even on screen yet. What the interrupt does depends on what exists at that
 * moment — stop the playback if something is being read, otherwise cancel the
 * turn itself (`onInterrupt`).
 *
 * ONE microphone for the whole session: the capture graph is opened when the
 * mode starts and released when it stops. A phase change only swaps who reads
 * its frames — the dictation recogniser while listening, the interrupt
 * recogniser while the reply is in flight (generating or being read out),
 * nobody in between.
 *
 * Two reasons, both observed on a phone:
 *
 *   1. Closing the dictation capture and acquiring the interrupt one at the
 *      exact instant playback begins makes Android reconfigure the audio
 *      route (WebRTC switches the audio mode when a capture starts). The first
 *      few characters of the reply were swallowed on every read-aloud.
 *   2. Re-acquiring the device — getUserMedia, a fresh AudioContext, the
 *      worklet module — is what made "listen again once it stops talking" feel
 *      like a second of dead air. With the graph already running, resuming is
 *      one WebSocket handshake.
 *
 * Frames are still only handed to a consumer that is prepared to act on them,
 * which is what keeps the assistant from hearing itself: the leak is filtered
 * by never forwarding, not by closing the device.
 *
 * Why barge-in keeps the mic open instead of filtering the live signal:
 *   Echo cancellation removes most of the speaker's voice, but a Bluetooth
 *   headset with drifting latency or a loud speaker leaks fragments, and the
 *   leaked fragments are indistinguishable from the user (same voice band, same
 *   language). Reading the microphone only when we are prepared to act on what
 *   it hears — plus the `looksLikeOwnSpeech` comparison against the text being
 *   spoken — makes a false trigger harmless instead of destructive.
 *
 * The loop never sends on its own initiative: a turn is sent only when the
 * user's own words produce a trigger or a pause. Silence alone is not a message.
 */
import { computed, ref, watch } from 'vue'
import { appLog } from '@/utils/appLog'
import {
  VOICE_TUNING_DEFAULTS,
  extractTrigger,
  looksLikeOwnSpeech,
  matchesBargeInWord,
  readVoiceTuning,
  type VoiceTuning,
} from '@/utils/audioTuning'
import { acquireMic, classifyMicError, describeMicError } from '@/utils/micCapture'
import { PcmStreamer } from '@/utils/pcmCapture'
import { serverConfig } from '@/composables/useSettingsConfig'
import { useAutoSpeech } from '@/composables/useAutoSpeech'
import { playVoiceModeCue, unlockVoiceAudio } from '@/composables/useNotificationSound'
import { useWakeLock } from '@/composables/useWakeLock'
import { useToast } from '@/composables/useToast'
import { gt } from '@/composables/useLocale'

const TAG = 'FreeDialog'

export type FreeDialogPhase = 'idle' | 'listening' | 'thinking' | 'speaking'

/**
 * How long to wait after playback ends before the microphone is handed back to
 * dictation.
 *
 * The speaker keeps ringing for a moment after the last sample, and a
 * Bluetooth output adds its own latency on top. Arming immediately captures
 * the tail of the assistant's last syllable and — because it is genuinely the
 * user's microphone hearing a voice — feeds it straight back to the recogniser.
 *
 * This is the ONLY wait now: the capture itself stays open across the whole
 * session, so resuming costs one socket handshake instead of re-acquiring the
 * device. A few hundred milliseconds is enough for the tail; the old value was
 * tuned against a much slower path and made the mode feel deaf.
 */
const REOPEN_DELAY_MS = 250

/**
 * How long to wait before arming the interrupt listener for a turn this loop
 * just sent.
 *
 * The "took it" cue is still ringing when the turn starts and the microphone
 * hears it through the speaker. Arming immediately lets that cue be
 * transcribed: harmless in keyword mode, but under the default "any speech"
 * setting it would cancel the turn that was just sent — every single time.
 *
 * Short enough to stay well inside a normal generation, long enough for the
 * cue (≈160 ms) plus the recogniser's own chunking to be over.
 */
const BARGE_ARM_DELAY_MS = 500

/**
 * How long a recogniser handshake may take before the socket is abandoned.
 *
 * A handshake that never completes is a real failure mode on a phone: the
 * socket can sit in CONNECTING for half a minute while connections that are
 * already established keep working, because a NEW connection has to resolve the
 * host and get through the radio again. The reported symptom was 24-34 s of
 * "正在听…" with nothing behind it, then one "连接失败" and the whole
 * conversation gone.
 */
const CONNECT_TIMEOUT_MS = 4000

/**
 * Handshake attempts for the dictation recogniser (first try plus retries).
 *
 * One failed handshake used to end the mode. The transient causes — a dropped
 * SYN, a resolver hiccup, the OS holding a new socket while the screen is off —
 * are exactly what a retry fixes, and a try costs one round trip.
 */
const CONNECT_ATTEMPTS = 3

/** Gap before a retry, so a stale DNS answer is not reused. */
const CONNECT_RETRY_DELAY_MS = 400

/**
 * How long the capture may go without handing over a single frame before it is
 * torn down and re-acquired.
 *
 * Measured on FRAME FLOW, deliberately never on the level inside the frames.
 *
 * An earlier version judged the capture dead when its frames carried no signal
 * (below 0.0003 RMS, on the assumption that room tone is always at least
 * 0.0005). That assumption is false on a phone: with noise suppression and echo
 * cancellation engaged — the shipped defaults — Android hands over EXACT
 * digital silence whenever the user is not speaking. "Three seconds of zeros"
 * is therefore what a perfectly healthy microphone looks like in a quiet
 * moment, and the watchdog tore the capture down mid-conversation twice and
 * then left the mode with an error toast, about ten seconds after every start
 * and always right after the user's first sentence had been sent.
 *
 * Nothing inside the page can tell "the OS is gating a silent microphone" apart
 * from "the audio stack is stuck and delivering zeros" — both are frames of
 * zeros on a live track, and the recogniser cannot help because it receives the
 * same audio. Ending the mode over that is strictly worse than not detecting
 * it, so only the provable failure is handled here: a graph that stopped
 * producing frames at all (a suspended AudioContext, a capture that never
 * started, a device the OS took away).
 */
const DEAD_CAPTURE_MS = 3000

/**
 * How many re-acquisitions are allowed before the mode gives up.
 *
 * A capture that keeps stalling after two fresh `getUserMedia` + AudioContext
 * pairs is not going to come back from inside the page, and the loop must say
 * so instead of pretending to listen.
 *
 * Only reachable once the capture HAS produced at least one frame: a capture
 * that never produces one at all is left to the idle-exit timer, because "the
 * graph has not started yet" is not distinguishable from "it will never start"
 * at that point.
 */
const MAX_CAPTURE_RECOVERIES = 2

/** How often the capture is checked. */
const CAPTURE_WATCH_TICK_MS = 1000

/**
 * How many healthy ticks earn back one recovery attempt.
 *
 * Without this a capture that flaps (works, dies, works, dies) would re-acquire
 * forever, each time costing the user the moment it spends without a
 * microphone. A capture that has been delivering frames for this long is
 * treated as genuinely fixed.
 */
const HEALTHY_TICKS_BEFORE_RESET = 10

/**
 * How long a stretch of pure digital silence is worth a log line.
 *
 * Diagnostic only — nothing is torn down over this (see `DEAD_CAPTURE_MS`). The
 * two states look identical from inside the page, so the only honest thing to
 * do is leave a trace that makes the next report diagnosable.
 */
const DIGITAL_SILENCE_LOG_MS = 15000

// ── Module-level singleton ───────────────────────────────────────────────
// One loop per app instance, like useAutoSpeech: the mode is a property of the
// session being talked to, not of a component that may unmount.
const phase = ref<FreeDialogPhase>('idle')
/** Live transcript of what the microphone currently hears (shown to the user). */
const liveTranscript = ref('')
/** Set when the mode stopped itself because of a failure, so the UI can say why. */
const lastError = ref('')
/**
 * Whether speaking cuts the reply short (`stt.barge_in` is not 'off').
 *
 * Exposed for the status strip: "AI 正在思考…" and "…你可以开口打断" describe
 * very different affordances, and the user cannot see which one applies.
 */
const canInterrupt = ref(false)
/**
 * Audio captured in THIS conversation, in milliseconds; 0 until the mode starts.
 *
 * Shown to the user as 「本次语音 X」. Measured from the capture graph
 * (`PcmStreamer.capturedMs`) and not from a wall clock: the loop keeps one
 * microphone open across every turn, and what it costs — what the recogniser is
 * handed — is exactly the audio that graph produced. A wall clock would also
 * count the time a suspended context spends producing nothing at all.
 *
 * Two counters, because both of the obvious single ones are wrong:
 *   - `capturedFinished`: graphs already torn down. A re-acquisition opens a NEW
 *     graph whose own count starts at zero, so its share is added to the total
 *     instead of replacing it.
 *   - `capturedPublished`: the number on screen, refreshed at the edges
 *     (a graph starting or going away, the mode resetting).
 *
 * Why the figure is published per frame instead of computed on read: the
 * graph is a plain module variable, so a computed that reads `capturedMs()` is
 * memoised on its first access — a zero read before the microphone existed would
 * stick for the whole conversation, and it also cannot see the count grow (the
 * worklet's samples are not reactive). Publishing from the frame callback is
 * what keeps it current, and a label re-render every 100 ms frame is cheap.
 */
const capturedFinished = ref(0)
const capturedPublished = ref(0)
const capturedMs = computed(() => capturedPublished.value)

/** Refreshes the figure on screen — see `capturedMs`. */
function publishCaptured(): void {
  const next = capturedFinished.value + (streamer ? streamer.capturedMs() : 0)
  // Frames arrive every 100 ms; skipping an unchanged value keeps a render from
  // being scheduled for a label that would show the same thing.
  if (next !== capturedPublished.value) capturedPublished.value = next
}

let tuning: VoiceTuning = { ...VOICE_TUNING_DEFAULTS }
/** The session's capture graph — see "ONE microphone" in the header. */
let micStream: MediaStream | null = null
let streamer: PcmStreamer | null = null
/**
 * Where the current frames go, or null when nobody is reading them.
 *
 * This is the whole of the phase switch: listening points it at the dictation
 * socket, speaking at the interrupt one, and the gaps in between at nothing.
 */
let frameSink: ((frame: ArrayBuffer) => void) | null = null
/** An acquisition in flight, so two phase changes cannot open two devices. */
let capturePending: Promise<boolean> | null = null
/** Invalidates an acquisition that was still pending when the session moved on. */
let captureGen = 0
/** Recogniser socket of the dictation (listening) phase. */
let ws: WebSocket | null = null
/** Handshake watchdog for the dictation socket currently connecting. */
let dictationConnectTimer: ReturnType<typeof setTimeout> | null = null
/** Pending retry of a dictation handshake that failed. */
let dictationRetryTimer: ReturnType<typeof setTimeout> | null = null
/**
 * Set while the engine has been asked for its finished sentence and we are
 * waiting for the answer.
 *
 * The running transcript is a REVISION, not the final answer. A streaming
 * engine only finalizes a sentence once it has seen enough silence (Alibaba's
 * default is 800 ms), and the microphone gate stops feeding audio 600 ms after
 * the last loud frame — so the text in hand is missing its last few characters,
 * and closing the socket (what this used to do) discarded them for good.
 * Sending `end` makes the engine flush and answer with the finished sentence;
 * dictation mode has always done that, free-dialog did not.
 */
let finalizeWait: {
  /** Text to send if the engine never answers. */
  fallback: string
  /** Whether a trigger word still has to be stripped from the answer. */
  trigger: boolean
  timer: ReturnType<typeof setTimeout>
} | null = null
/** Text confirmed by the recogniser for the CURRENT utterance. */
let utterance = ''
/** The session the loop belongs to; a switch cancels the loop. */
let sessionId = ''
/** Called with the final text when a turn should be sent. */
let onSend: ((text: string) => void) | null = null
/**
 * Asks the owner to read out the reply of the turn that just ended, and
 * returns whether it started doing so.
 *
 * Auto-speech normally starts from the terminal `done` event. That event is
 * not guaranteed to arrive: the WebSocket reconnects (a mobile-network hiccup
 * is enough — the screen can stay on and the app stay in the foreground) and
 * the hub drops the frame with `reason=no_subscribers`. The turn then ends via
 * a different path (the session-state update or a history reload), and only
 * the loop knows the user is still waiting to HEAR this turn — so it re-asks
 * once the turn has settled with nothing playing instead of silently going
 * back to listening.
 */
let onSpeakPendingReply: (() => boolean) | null = null
/**
 * Whether the turn the loop is waiting for is still running.
 *
 * Supplied by the owner (the chat panel) because only it can see the stream.
 * `true` when a turn is in flight, `false` when it has settled. Used by the
 * poll above so a missed `loading` edge cannot strand the loop.
 */
let isTurnRunning: (() => boolean) | null = null
/** Cancels a turn that is still running when the user interrupts it. */
let onInterrupt: (() => void) | null = null
/** Whether a turn is currently in flight (set by the owner via `setThinking`). */
let turnInFlight = false
let silenceTimer: ReturnType<typeof setTimeout> | null = null
/** Fires when the microphone has produced no recognised words for too long. */
let idleExitTimer: ReturnType<typeof setTimeout> | null = null
let reopenTimer: ReturnType<typeof setTimeout> | null = null
/** Recogniser socket that watches for an interruption (thinking/speaking). */
let bargeWs: WebSocket | null = null
let bargeTriggered = false
/**
 * When the capture last handed over a frame (epoch ms); 0 until the first one.
 *
 * A capture that has not produced a single frame yet is judged by
 * `captureStartedAt` instead: "still starting up" and "never going to start"
 * are the same observation until enough time has passed.
 */
let lastFrameAt = 0
/** When the watchdog started observing the current capture graph (epoch ms). */
let captureStartedAt = 0
/**
 * Whether any frame since the last tick carried signal.
 *
 * Diagnostic only: a frame that carries no signal is NOT a fault (see
 * `DEAD_CAPTURE_MS`), it is what a healthy microphone delivers while nobody
 * talks. It is still worth knowing, because it is what tells "the OS is gating
 * a silent microphone" apart from "the audio stack is stuck" in a log.
 */
let heardSomething = false
/** When the current stretch of pure silence started (epoch ms); 0 when not in one. */
let silentSince = 0
/** Consecutive ticks that did carry signal, for the recovery budget. */
let healthyTicks = 0
/** Re-acquisitions used up in this session — see MAX_CAPTURE_RECOVERIES. */
let captureRecoveries = 0
/** Set while a re-acquisition is in flight, so ticks cannot stack them. */
let recoveringCapture = false
let captureWatchTimer: ReturnType<typeof setInterval> | null = null
/**
 * How long to wait for the engine's finished sentence after "end".
 *
 * Long enough for a flush (Alibaba answers in a few hundred milliseconds),
 * short enough that an engine which never answers costs a beat instead of the
 * whole turn — on expiry the text already in hand is sent.
 */
const FINALIZE_TIMEOUT_MS = 1000

/** Pending "arm the interrupt listener" timer — see `armBargeIn`. */
let bargeArmTimer: ReturnType<typeof setTimeout> | null = null
/**
 * Set when the user cut the running turn short instead of muting a playback.
 *
 * The truncated reply is never handed to TTS, so the panel's `spokenReplyIds`
 * knows nothing about it and the "the `done` was lost, read the pending reply"
 * fallback would read the abandoned half-answer out loud — immediately after
 * the user asked it to stop.
 */
let turnCancelledByUser = false
/**
 * Invalidation counter for the interrupt listener.
 *
 * `openBargeListener` awaits the capture, so two callers can be inside it at
 * once (the playback watcher and "opened while a turn was already running").
 * Clearing the socket refs before the await only stops the PREVIOUS listener;
 * without this counter the slower call would install its socket over the
 * faster one's and leak a recogniser session nothing can reach any more.
 */
let bargeGen = 0
/**
 * Invalidation counter for the dictation socket.
 *
 * `openListening` awaits the capture as well. A barge-in or a turn send that
 * lands during that await must win: without the counter the slower call would
 * install a dictation socket over a phase that has already moved on, and the
 * assistant's own reply would be transcribed as the user's next message.
 */
let listenGen = 0
/**
 * Grace window after a turn ends, while we wait to find out whether the reply
 * is going to be read aloud.
 *
 * `loading` turns false BEFORE playback starts. Arming dictation on that edge
 * would transcribe the first sentence of the reply; waiting forever would leave
 * the loop stuck whenever there is nothing to say (an empty reply, a TTS
 * failure, `auto-speech` on but the message having no speakable text). A short
 * window resolves both: playback starting cancels it, and if it fires with
 * nothing playing, listening resumes.
 *
 * `speakMessage` marks auto-speech busy synchronously, so this window is only
 * ever spent when nothing will be read out — it does not delay a normal reply.
 */
let settleTimer: ReturnType<typeof setTimeout> | null = null
const SETTLE_GRACE_MS = 600
/**
 * Watches for a turn that has ended without the loop being told.
 *
 * `loading` is the panel's turn boundary, but its FALLING EDGE is not
 * guaranteed: a mid-turn history sync can clear it while the reply is still
 * being generated, and the terminal handler then sets it false again — no edge,
 * no `setThinking(false)`, and the loop sits in 'thinking' with no playback and
 * no microphone. Polling the same fact costs one function call per second and
 * makes "the turn is over" a state we can observe instead of an event we must
 * receive.
 */
const TURN_END_POLL_MS = 1000
let turnPollTimer: ReturnType<typeof setInterval> | null = null
/** Generation guard: every stop() bumps this so late async work bails out. */
let gen = 0

const autoSpeech = useAutoSpeech()

/**
 * Keeps the display awake for the whole time the mode is on.
 *
 * This is not a comfort setting: the loop lives in the page, so the moment the
 * screen turns itself off the app goes to the background and Android takes the
 * microphone away — the dialog silently stops listening. A user who is
 * thinking out loud does not touch the screen, so without this the mode dies
 * after the system's screen timeout, which is exactly when they are relying on
 * it. Held unconditionally (not behind `preventScreenLock`) for that reason,
 * and released in `stop()` so leaving the mode restores the normal timeout.
 */
const wakeLock = useWakeLock()
const WAKE_LOCK_REASON = 'free-dialog'

/**
 * How long to wait before telling the user the screen will not stay awake.
 *
 * Long enough not to overwrite the "mode on" toast (the toast slot holds one
 * message), short enough to land before the system screen timeout.
 */
const WAKE_LOCK_WARNING_DELAY_MS = 2600
let wakeLockWarningTimer: ReturnType<typeof setTimeout> | null = null

/**
 * Says out loud that this host cannot hold the screen on.
 *
 * `navigator.wakeLock` is secure-context only and the native bridge exists only
 * in the app shells, so a phone opening the server over plain http has neither.
 * Without a word the user would believe the screen is pinned on and watch the
 * mode die at the system timeout.
 */
function warnIfScreenCannotStayAwake(): void {
  if (wakeLockWarningTimer !== null) return
  const myGen = gen
  wakeLockWarningTimer = setTimeout(() => {
    wakeLockWarningTimer = null
    if (myGen !== gen || phase.value === 'idle') return
    if (wakeLock.held.value) return
    useToast().show(gt('chat.voice.freeDialogNoWakeLock'), { icon: 'warning', type: 'info', duration: 6000 })
  }, WAKE_LOCK_WARNING_DELAY_MS)
}

function clearWakeLockWarningTimer() {
  if (wakeLockWarningTimer !== null) {
    clearTimeout(wakeLockWarningTimer)
    wakeLockWarningTimer = null
  }
}

function clearSilenceTimer() {
  if (silenceTimer !== null) {
    clearTimeout(silenceTimer)
    silenceTimer = null
  }
}

function clearIdleExitTimer() {
  if (idleExitTimer !== null) {
    clearTimeout(idleExitTimer)
    idleExitTimer = null
  }
}

function clearReopenTimer() {
  if (reopenTimer !== null) {
    clearTimeout(reopenTimer)
    reopenTimer = null
  }
}

function clearSettleTimer() {
  if (settleTimer !== null) {
    clearTimeout(settleTimer)
    settleTimer = null
  }
}

/** Stops the turn-end poll — see `TURN_END_POLL_MS`. */
function stopTurnPoll() {
  if (turnPollTimer !== null) {
    clearInterval(turnPollTimer)
    turnPollTimer = null
  }
}

/**
 * Starts the turn-end poll for this session.
 *
 * Inert until a turn is actually in flight, so it costs one guard read per
 * second while listening. Stopped in `stop()` together with everything else.
 */
function startTurnPoll() {
  stopTurnPoll()
  const myGen = gen
  turnPollTimer = setInterval(() => {
    if (myGen !== gen) return
    // Both phases a reply can be awaited in: 'thinking' (the loop sent the
    // turn) and 'speaking' (the mode was opened while a turn was already
    // running). `settleTurnEnd` bails out on its own while something plays.
    if (phase.value !== 'thinking' && phase.value !== 'speaking') return
    if (!turnInFlight) return
    if (!isTurnRunning) return
    if (isTurnRunning()) return
    appLog.w(TAG, 'turn is over but no terminal edge arrived; settling it')
    // Clear the flag BEFORE settling: if something is still playing, the settle
    // path bails out and `settleAfterPlayback` owns the read once that ends.
    // Leaving it set would re-log this line every second for the whole read.
    turnInFlight = false
    setFreeDialogThinking(false)
  }, TURN_END_POLL_MS)
}

/**
 * Asks the owner whether this turn's reply still needs reading out.
 *
 * Returns true when the owner started (or queued) playback.
 */
function askOwnerToSpeak(): boolean {
  if (!onSpeakPendingReply) return false
  if (!onSpeakPendingReply()) return false
  appLog.i(TAG, 'turn settled with no playback; asked the panel to read the reply')
  return true
}

function clearBargeArmTimer() {
  if (bargeArmTimer !== null) {
    clearTimeout(bargeArmTimer)
    bargeArmTimer = null
  }
}

/** Abandons a pending "wait for the finished sentence" without sending. */
function clearFinalizeWait() {
  if (finalizeWait) {
    clearTimeout(finalizeWait.timer)
    finalizeWait = null
  }
}

/** Stops the handshake watchdog and any pending retry of the dictation socket. */
function clearDictationConnectTimers() {
  if (dictationConnectTimer !== null) {
    clearTimeout(dictationConnectTimer)
    dictationConnectTimer = null
  }
  if (dictationRetryTimer !== null) {
    clearTimeout(dictationRetryTimer)
    dictationRetryTimer = null
  }
}

/**
 * One line of evidence for a recogniser socket that failed.
 *
 * The server cannot supply this: a handshake that never arrives leaves no
 * request in its log at all, so "连接失败" on screen used to be the only trace —
 * and it took a manual comparison of client and server logs to learn that. The
 * elapsed time separates "never connected" from "connected and died", and the
 * visibility is here because a hidden page is exactly when the browser is
 * allowed to stall a new socket.
 */
function describeSocketFailure(sock: WebSocket, detail: string, elapsedMs: number): string {
  const visibility = typeof document === 'undefined' ? 'n/a' : document.visibilityState
  return `after ${elapsedMs}ms (${detail}; readyState=${sock.readyState} visibility=${visibility})`
}

/** Closes the dictation recogniser, leaving the microphone alone. */
function closeDictationSocket() {
  listenGen += 1
  clearDictationConnectTimers()
  if (ws) {
    ws.onmessage = null
    ws.onopen = null
    ws.onerror = null
    ws.onclose = null
    try { ws.close() } catch { /* already closed */ }
    ws = null
  }
  frameSink = null
}

/** Closes the interrupt recogniser, leaving the microphone alone. */
function closeBargeSocket() {
  // A pending arm belongs to the listener being torn down: nothing should
  // reopen it behind the caller's back.
  clearBargeArmTimer()
  bargeGen += 1
  if (bargeWs) {
    bargeWs.onmessage = null
    bargeWs.onopen = null
    bargeWs.onerror = null
    bargeWs.onclose = null
    try { bargeWs.close() } catch { /* already closed */ }
    bargeWs = null
  }
}

/** Stops the capture watchdog and forgets what it had measured. */
function stopCaptureWatch() {
  if (captureWatchTimer !== null) {
    clearInterval(captureWatchTimer)
    captureWatchTimer = null
  }
  lastFrameAt = 0
  captureStartedAt = 0
  heardSomething = false
  silentSince = 0
}

/**
 * Watches for a capture that stopped producing frames.
 *
 * The failure this exists for: after an interrupt the graph can stall entirely
 * — the track stays `live`, the recogniser socket stays open, the UI keeps
 * showing "正在听…", but no frame ever arrives again (the original report was a
 * stuck Android capture whose every frame was digital zero; that state cannot
 * be told apart from ordinary quiet, see `DEAD_CAPTURE_MS` for what is and is
 * not treated as a fault).
 *
 * The check is on FRAME FLOW. A stretch of frames that all carry nothing is
 * logged once per stretch (`DIGITAL_SILENCE_LOG_MS`) but never acted on: with
 * noise suppression on, a healthy phone delivers exact zeros whenever the user
 * is not speaking, and the original level-based watchdog killed the mode ten
 * seconds into every conversation because of it.
 */
function startCaptureWatch() {
  stopCaptureWatch()
  captureStartedAt = Date.now()
  captureWatchTimer = setInterval(() => {
    if (phase.value === 'idle' || recoveringCapture) return
    if (heardSomething) {
      heardSomething = false
      silentSince = 0
      healthyTicks += 1
      if (healthyTicks >= HEALTHY_TICKS_BEFORE_RESET) captureRecoveries = 0
      return
    }
    healthyTicks = 0
    if (silentSince === 0) silentSince = Date.now()
    if (Date.now() - silentSince >= DIGITAL_SILENCE_LOG_MS) {
      silentSince = Date.now()
      // Not a fault — a breadcrumb. If the user reports "it stopped hearing
      // me", this line is what makes the report diagnosable.
      appLog.w(TAG, `capture has delivered only digital silence for ${DIGITAL_SILENCE_LOG_MS}ms (not recovering; silence is not a fault)`)
    }
    // Measured from the last frame, or from when this graph started when it has
    // never produced one: a graph that delivers nothing at all is just as
    // broken as one that used to deliver and stopped, and without the fallback
    // the first case would be observed once and then never again.
    const quietSince = lastFrameAt === 0 ? captureStartedAt : lastFrameAt
    if (Date.now() - quietSince >= DEAD_CAPTURE_MS) {
      recoverCapture(lastFrameAt === 0 ? 'never produced a frame' : 'stopped producing frames')
    }
  }, CAPTURE_WATCH_TICK_MS)
}

/**
 * Tears the capture down and opens a fresh one, then re-attaches the frames.
 *
 * Both halves are rebuilt on purpose: the two ways this fails are a device
 * whose track has gone dead and an AudioContext that stopped pulling audio
 * after the route changed, and only a new pair rules out both.
 */
function recoverCapture(reason: string): void {
  if (phase.value === 'idle' || recoveringCapture) return
  silentSince = 0
  healthyTicks = 0
  if (captureRecoveries >= MAX_CAPTURE_RECOVERIES) {
    // Two fresh captures in a row produced no frames at all: this page cannot
    // capture anything. Say so — silently listening to nothing is the exact
    // behaviour being fixed here.
    appLog.e(TAG, `capture ${reason} after ${captureRecoveries} re-acquisitions; leaving the mode`)
    stop({ notify: false })
    useToast().show(gt('chat.voice.micSilent'), { icon: 'warning', type: 'error', duration: 8000 })
    return
  }
  captureRecoveries += 1
  recoveringCapture = true
  const myGen = gen
  appLog.w(TAG, `capture ${reason} for ${DEAD_CAPTURE_MS}ms; re-acquiring the microphone (attempt ${captureRecoveries})`)
  closeCapture()
  void ensureCapture().then((ok) => {
    recoveringCapture = false
    // A stop (or a restart) while the device was being reopened owns the loop
    // now: re-attaching frames here would reopen a recogniser in a session the
    // user has already left.
    if (!ok || myGen !== gen || phase.value === 'idle') return
    // The sockets' sink pointed at the old graph; re-open the recogniser the
    // current phase uses, otherwise the fresh frames go nowhere.
    if (phase.value === 'listening') void openListening()
    else void openBargeListener()
  })
}

/** Releases the microphone and its capture graph. */
function closeCapture() {
  // Fold the graph's own count in as it goes away: after `stop()` the worklet
  // produces nothing more, so its contribution has to move into the total.
  if (streamer) capturedFinished.value += streamer.capturedMs()
  captureGen += 1
  capturePending = null
  frameSink = null
  stopCaptureWatch()
  streamer?.stop()
  streamer = null
  // The tracks are stopped BEFORE `micStream` is cleared, because clearing it is
  // the signal `capturedMs` recomputes on.
  micStream?.getTracks().forEach((t) => t.stop())
  micStream = null
  publishCaptured()
}

/** Ends the whole capture side: both recognisers and the device. */
function stopCapture() {
  clearIdleExitTimer()
  closeDictationSocket()
  closeBargeSocket()
  closeCapture()
}

/**
 * Whether this mode is the one that turned read-aloud on.
 *
 * Recorded so `stop()` can put the switch back: the user asked for a
 * conversation, not for a permanent change to a setting they had deliberately
 * left off. Cleared on every stop, so a later start re-reads the real state.
 */
let autoSpeechTurnedOnByUs = false

/**
 * Ends the mode and releases every resource. Safe to call from anywhere.
 *
 * `notify: false` suppresses the "dialog closed" toast. The failure paths have
 * already shown a more specific reason, and `startFreeDialog`'s own reset would
 * otherwise announce "closed" a millisecond before "opened".
 *
 * `silent: true` suppresses the closing cue as well, for that same internal
 * reset — the mode is about to start again and a "closed" beep would be a lie.
 */
export function stop(options: { notify?: boolean; silent?: boolean } = {}): void {
  const wasActive = phase.value !== 'idle'
  // Restore only if we are the ones who turned it on AND the user has not
  // turned it off in the meantime — re-enabling a switch they just disabled
  // would be worse than leaving the mode's change behind.
  const restoreSpeech = autoSpeechTurnedOnByUs && autoSpeech.enabled.value
  gen += 1
  clearSilenceTimer()
  clearIdleExitTimer()
  clearReopenTimer()
  clearSettleTimer()
  stopTurnPoll()
  clearWakeLockWarningTimer()
  // A pending finalize must not send into a mode the user has just left.
  clearFinalizeWait()
  stopCapture()
  wakeLock.release(WAKE_LOCK_REASON)
  utterance = ''
  liveTranscript.value = ''
  turnInFlight = false
  turnCancelledByUser = false
  canInterrupt.value = false
  captureRecoveries = 0
  recoveringCapture = false
  healthyTicks = 0
  phase.value = 'idle'
  autoSpeechTurnedOnByUs = false
  onInterrupt = null
  onSpeakPendingReply = null
  isTurnRunning = null
  if (restoreSpeech) autoSpeech.setEnabled(false, { silent: true })
  // The closing cue: the user asked to be told when the mode ends, and the
  // automatic exit (nothing heard for a while) is exactly the case where
  // nothing on screen will be noticed.
  if (wasActive && options.silent !== true) {
    appLog.i(TAG, `closed (read-aloud restored: ${restoreSpeech})`)
    playVoiceModeCue('exit')
  }
  if (options.notify !== false && wasActive) {
    useToast().show(
      gt(restoreSpeech ? 'chat.voice.freeDialogOffWithSpeech' : 'chat.voice.freeDialogOff'),
      { icon: 'mute', type: 'info', duration: 2000 },
    )
  }
}

/**
 * Arms the "a pause also sends" timer, restarting it whenever new words arrive.
 *
 * Driven by the TRANSCRIPT, not by the microphone level. A microphone in a
 * normal room never goes quiet — fan hum, a keyboard, a fridge two rooms away
 * all keep the RMS above zero — so a level-driven timer restarts on every
 * frame and the pause never fires. Recognition output only moves when something
 * was actually understood, which is the signal the setting is really about.
 */
function restartSilenceTimer() {
  clearSilenceTimer()
  if (tuning.silenceSendMs <= 0) return
  // The send decision is already made and the engine is finishing the
  // sentence; a later revision must not arm a second one.
  if (finalizeWait) return
  // Nothing to send yet: arming here would only burn a timer that expires into
  // an empty utterance.
  if (!utterance.trim()) return
  silenceTimer = setTimeout(() => {
    silenceTimer = null
    if (phase.value !== 'listening') return
    const text = utterance.trim()
    if (text) sendTurn(text)
  }, tuning.silenceSendMs)
}

/**
 * (Re)arms the "nothing heard for too long" timer.
 *
 * Unlike the pause timer this one does not send anything — it ends the session.
 * Armed when listening starts, pushed back by every recognised word, so it only
 * fires when the microphone has produced nothing at all for the configured span
 * (the user walked away, or left the mode on by accident).
 */
function restartIdleExitTimer() {
  clearIdleExitTimer()
  if (tuning.idleExitMs <= 0) return
  idleExitTimer = setTimeout(() => {
    idleExitTimer = null
    if (phase.value !== 'listening') return
    appLog.i(TAG, `no words for ${tuning.idleExitMs}ms, leaving continuous conversation`)
    stop({ notify: false })
    useToast().show(gt('chat.voice.freeDialogIdleExit'), { icon: 'mute', type: 'info', duration: 4000 })
  }, tuning.idleExitMs)
}

/**
 * Applies a new transcript, and re-arms the pause timer if it actually changed.
 *
 * Engines repeat the same cumulative partial while they chew on audio, so an
 * unconditional re-arm would push the deadline out on every repeat.
 */
function applyTranscript(next: string): void {
  if (next === utterance) return
  utterance = next
  liveTranscript.value = next
  // While the engine is finishing the sentence, a revision belongs to the
  // answer we asked for — it must not re-arm the pause timer.
  if (finalizeWait) return
  restartSilenceTimer()
  restartIdleExitTimer()
}

/**
 * Sends the current utterance as a turn.
 *
 * Unless the transcript is already final (`finalized`), this does NOT send
 * immediately: it first asks the recogniser for its finished sentence.
 *
 * The running transcript is a REVISION. A streaming engine only settles a
 * sentence after enough silence (Alibaba's default is 800 ms) while the
 * microphone gate stops feeding audio 600 ms after the last loud frame, so the
 * text in hand is missing its last few characters — closing the socket there
 * discarded them for good. `end` makes the engine flush and answer with the
 * finished sentence; dictation mode has always done that, this mode did not.
 *
 * `trigger` marks a send caused by the trigger word: the finished sentence
 * still ends with it, so it is stripped again once the answer is in.
 */
function sendTurn(text: string, opts: { trigger?: boolean; finalized?: boolean } = {}) {
  const clean = text.trim()
  if (!clean) return
  // Already waiting for the engine: a second partial must not start a second
  // send (and a second `end`).
  if (finalizeWait) return
  clearSilenceTimer()
  const trigger = opts.trigger === true
  const sock = ws
  if (opts.finalized || !sock || sock.readyState !== WebSocket.OPEN || phase.value !== 'listening') {
    commitTurn(clean, trigger)
    return
  }
  // Stop feeding audio before asking: what follows the end of the sentence
  // belongs to the next one.
  frameSink = null
  finalizeWait = {
    fallback: clean,
    trigger,
    timer: setTimeout(() => {
      if (!finalizeWait) return
      finalizeWait = null
      // The engine never answered. Send what we have rather than lose the turn.
      commitTurn(utterance.trim() || clean, trigger)
    }, FINALIZE_TIMEOUT_MS),
  }
  try {
    sock.send(JSON.stringify({ type: 'end' }))
  } catch {
    // The socket died under us: fall through to the timeout, which sends the
    // text already in hand.
  }
}

/**
 * Starts the turn with the text the recogniser has settled on.
 *
 * `trigger` re-strips the trigger word: the finished sentence includes it even
 * though the partial it was matched on had already had it removed.
 */
function commitTurn(text: string, trigger: boolean) {
  let clean = text.trim()
  if (trigger) {
    const { matched, text: rest } = extractTrigger(clean, tuning.triggerWords)
    if (matched) clean = rest.trim()
  }
  if (!clean) {
    // The revision retracted the words. Sending an empty turn would be a turn
    // the user never asked for; go back to listening instead.
    utterance = ''
    liveTranscript.value = ''
    closeDictationSocket()
    void openListening()
    return
  }
  utterance = ''
  liveTranscript.value = ''
  // Stop feeding dictation before the turn starts: the reply will be read
  // aloud, and frames left flowing into the recogniser would turn it into the
  // user's next message. The microphone itself stays open — closing it here is
  // what used to make the next playback start with a swallowed syllable.
  closeDictationSocket()
  phase.value = 'thinking'
  turnInFlight = true
  turnCancelledByUser = false
  // Interrupting is not limited to the read-aloud: arm the listener for the
  // generation window as well (after the "took it" cue has rung out).
  armBargeIn()
  // Audible "took it": in this mode the user is not looking at the screen, so
  // whether the sentence was actually sent needs a non-visual answer. Played
  // after the recogniser socket is closed, so the cue itself can never be
  // captured and transcribed as part of the next utterance.
  playVoiceModeCue('send')
  onSend?.(clean)
}

function wsUrl(path: string): string {
  const proto = window.location.protocol === 'https:' ? 'wss' : 'ws'
  return `${proto}://${window.location.host}${path}`
}

/**
 * Ensures the session's capture graph is running.
 *
 * Resolves true when frames are being produced (now or already). The device is
 * opened at most once per session; every later call is a no-op. Two concurrent
 * callers share one acquisition — a second `getUserMedia` here would leave a
 * second microphone track that nothing can reach.
 */
function ensureCapture(): Promise<boolean> {
  if (micStream && streamer) return Promise.resolve(true)
  if (capturePending) return capturePending
  const myGen = gen
  const myCaptureGen = ++captureGen
  const toast = useToast()
  const pending = (async () => {
    // Published the moment the device is granted, not at the end of this
    // function: `getUserMedia` and the wait for the graph to start can span more
    // than a tick, and anything reading `micStream` (the usage counter, and the
    // `stop()` that may land in between) has to see the real device.
    let stream: MediaStream
    try {
      const acquiring = acquireMic({ audio: { echoCancellation: tuning.echoCancellation, noiseSuppression: tuning.noiseSuppression, autoGainControl: tuning.autoGainControl } })
      acquiring.then((s) => { if (myCaptureGen === captureGen) micStream = s }, () => { /* reported below */ })
      stream = await acquiring
    } catch (e) {
      lastError.value = gt(classifyMicError(e) === 'denied' ? 'chat.voice.micDenied' : 'chat.voice.micUnavailable')
      toast.show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
      appLog.e(TAG, `getUserMedia failed ${describeMicError(e)}`)
      // The reason is already on screen; a second "dialog closed" toast would
      // overwrite it (the toast slot holds one message).
      stop({ notify: false })
      return false
    }
    if (myGen !== gen || myCaptureGen !== captureGen) {
      // The session moved on while the device was being acquired: closing it
      // here is the only chance, since the release ran before it existed.
      stream.getTracks().forEach((t) => t.stop())
      return false
    }

    // A track can end without us stopping it — another app grabs the microphone
    // (a call, a recorder) or a Bluetooth headset disconnects. The sockets stay
    // open and the phase stays 'listening' while nothing is captured, so the
    // mode looks alive but hears nothing. `stop()` on our side does not fire
    // this event, so it only ever means the device went away.
    const audioTrack = stream.getAudioTracks?.()[0]
    audioTrack?.addEventListener('ended', () => {
      if (myGen !== gen || phase.value === 'idle') return
      lastError.value = gt('chat.voice.micLost')
      useToast().show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
      // The reason is already on screen; "dialog closed" would replace it.
      stop({ notify: false })
    })

    const s = new PcmStreamer({
      stream,
      tuning,
      onFrame: (frame) => frameSink?.(frame),
      // The only evidence that the pipeline still runs, and whether what it
      // carries is signal or digital silence. Frames flow whether or not the
      // gate forwards them, so this measures the capture itself, not what the
      // recogniser happens to be receiving.
      //
      // `rms > 0` rather than a floor: on a phone with noise suppression on,
      // exact zeros are what a HEALTHY capture delivers between words, so the
      // only thing worth recording is "was there any signal at all".
      onLevel: (rms) => {
        lastFrameAt = Date.now()
        if (rms > 0) heardSomething = true
        // Every frame is captured audio, so this is where the figure on screen
        // moves. Refreshing only at the edges (a graph starting or closing) left
        // it stuck at the zero it was published with — the graph is at 0 ms the
        // moment it starts, and nothing else ever read it again.
        publishCaptured()
      },
    })
    streamer = s
    publishCaptured()
    startCaptureWatch()
    void s.start().catch((err) => {
      appLog.e(TAG, 'pcm capture failed', err)
      lastError.value = gt('chat.voice.micUnavailable')
      toast.show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
      stop({ notify: false })
    })
    return true
  })()
  capturePending = pending
  void pending.finally(() => {
    if (capturePending === pending) capturePending = null
  })
  return pending
}

/** Points the capture at the dictation recogniser. */
async function openListening(): Promise<void> {
  const myGen = gen
  const toast = useToast()
  // Defensive: a dictation socket from an earlier round must not survive (two
  // of them would each apply a transcript). The capture is deliberately NOT
  // touched — see "ONE microphone" in the header.
  closeDictationSocket()
  const myListenGen = listenGen
  closeBargeSocket()
  if (!(await ensureCapture())) return
  // A barge-in or a sent turn may have moved the phase on during the await.
  if (myGen !== gen || myListenGen !== listenGen) return

  // One recogniser socket family: the live socket plus its handshake
  // bookkeeping. A retry replaces the socket, so the attempt counter lives
  // here and every callback re-checks that it still owns `ws`.
  let attempts = 0
  let attemptStartedAt = 0

  const stillMine = (sock: WebSocket) => ws === sock && myGen === gen

  /**
   * Drops a socket whose handshake failed, then either starts the next attempt
   * or ends the mode with the one error the user can act on.
   *
   * Deliberately not `closeDictationSocket()`: that bumps `listenGen`, which
   * would invalidate this family's own retry. Only the failed socket is
   * dropped — the microphone and the phase stay as they are.
   */
  function handshakeFailed(sock: WebSocket, detail: string): void {
    if (!stillMine(sock)) return
    clearDictationConnectTimers()
    appLog.w(
      TAG,
      `dictation handshake failed ${describeSocketFailure(sock, detail, Date.now() - attemptStartedAt)} (attempt ${attempts}/${CONNECT_ATTEMPTS})`,
    )
    ws = null
    frameSink = null
    sock.onmessage = null
    sock.onopen = null
    sock.onerror = null
    sock.onclose = null
    try { sock.close() } catch { /* already closed */ }
    if (attempts >= CONNECT_ATTEMPTS) {
      lastError.value = gt('chat.voice.connectFailed')
      toast.show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
      stop({ notify: false })
      return
    }
    dictationRetryTimer = setTimeout(() => {
      dictationRetryTimer = null
      if (myGen !== gen || myListenGen !== listenGen) return
      connect()
    }, CONNECT_RETRY_DELAY_MS)
  }

  function connect(): void {
    attempts += 1
    attemptStartedAt = Date.now()
    const sock = new WebSocket(wsUrl('/api/stt/transcribe/ws'))
    ws = sock
    let opened = false
    // Without this the mode shows "正在听…" for as long as the handshake hangs,
    // and the browser's own timeout is what eventually reports a failure — tens
    // of seconds later, with no retry.
    dictationConnectTimer = setTimeout(() => {
      dictationConnectTimer = null
      handshakeFailed(sock, `no open event within ${CONNECT_TIMEOUT_MS}ms`)
    }, CONNECT_TIMEOUT_MS)
    sock.onmessage = (e) => {
      if (!stillMine(sock)) return
      try {
        const msg = JSON.parse(e.data as string) as { type?: string; text?: string; final?: string; message?: string }
        if (msg.type === 'partial') {
          // Cumulative transcript so far: replace, never append.
          applyTranscript(msg.text ?? '')
          checkTrigger()
        } else if (msg.type === 'text' && msg.text) {
          applyTranscript(utterance + msg.text)
          checkTrigger()
        } else if (msg.type === 'done') {
          const final = (msg.final ?? '').trim()
          const wait = finalizeWait
          if (wait) {
            // This is the answer to the `end` we sent: the finished sentence.
            // Use it (or the text in hand if the engine had nothing to add) and
            // do NOT run the trigger check again — the answer still ends with the
            // trigger word and would fire a second send.
            clearFinalizeWait()
            commitTurn(final || wait.fallback, wait.trigger)
            return
          }
          if (final) applyTranscript(final)
          checkTrigger({ finalized: true })
        } else if (msg.type === 'error') {
          lastError.value = msg.message || gt('chat.voice.transcribeFailed')
          toast.show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
          stop({ notify: false })
        }
      } catch { /* ignore malformed */ }
    }
    sock.onopen = () => {
      if (!stillMine(sock)) return
      opened = true
      clearDictationConnectTimers()
      sock.send(JSON.stringify({ type: 'start', sampleRate: 16000, channels: 1, bits: 16, context: '' }))
      // Audio withheld while nothing was reading it belongs to the previous
      // phase; flushing it here would hand the assistant's tail to the
      // recogniser as if the user had said it.
      streamer?.resetGate()
      frameSink = (frame) => {
        if (ws === sock && sock.readyState === WebSocket.OPEN) sock.send(frame)
      }
      appLog.i(TAG, 'dictation recogniser open (listening)')
    }
    sock.onerror = () => {
      if (!stillMine(sock)) return
      // Before the socket opened this is a failed handshake, which a retry can
      // still turn into a working session. After it opened, the audio already
      // streamed belongs to this engine session and cannot be replayed into a
      // new one, so that case still ends the mode.
      if (!opened) {
        handshakeFailed(sock, 'error before open')
        return
      }
      appLog.w(TAG, `dictation socket failed while listening ${describeSocketFailure(sock, 'error', Date.now() - attemptStartedAt)}`)
      lastError.value = gt('chat.voice.connectFailed')
      toast.show(lastError.value, { icon: 'warning', type: 'error', duration: 6000 })
      stop({ notify: false })
    }
    sock.onclose = (ev) => {
      if (!stillMine(sock)) return
      const code = (ev as CloseEvent | undefined)?.code ?? 0
      const clean = (ev as CloseEvent | undefined)?.wasClean === true
      if (!opened) {
        handshakeFailed(sock, `closed before open (code=${code} clean=${clean})`)
        return
      }
      // The engine closes the connection right after answering our `end`, and
      // that answer is the user's turn: leaving the mode here would drop it.
      if (finalizeWait) return
      if (phase.value === 'listening') {
        appLog.i(TAG, `dictation socket closed while listening (code=${code} clean=${clean})`)
        stop({ notify: false })
      }
    }
    appLog.i(
      TAG,
      attempts === 1
        ? 'dictation recogniser connecting (listening)'
        : `dictation recogniser retrying (attempt ${attempts}/${CONNECT_ATTEMPTS})`,
    )
  }

  connect()
  phase.value = 'listening'
  // The phase is the ONLY thing the UI shows ("正在听…"). A line at connect time
  // makes "it looked like it was listening but heard nothing" reconstructable
  // from the log even when the handshake never completes.
  // No pause timer here: the pause is measured from the first recognised word
  // (see restartSilenceTimer), and the utterance is empty until one arrives.
  // The idle-exit timer does start now — "nothing was ever heard" is exactly
  // the case it exists for.
  restartIdleExitTimer()
}

/**
 * Looks for a trigger word at the end of what has been recognised so far.
 *
 * Runs on EVERY recognition update, not on "done": the streaming relay only
 * emits `done` after the client sends `end`, and free-dialog mode never sends
 * `end` while it is listening (that would close the session). Waiting for
 * `done` means the trigger path never fires at all and the mode degenerates to
 * "send after a 3 second pause".
 *
 * Running on partials is safe because the match is anchored to the END of the
 * transcript: a revision that adds words after the trigger simply stops
 * matching until the user says it again.
 *
 * `finalized` says the transcript came from a `done`, so it is already the
 * engine's finished sentence and must not be sent back to the engine to be
 * finalized a second time.
 */
function checkTrigger(opts: { finalized?: boolean } = {}) {
  if (phase.value !== 'listening') return
  if (finalizeWait) return
  const text = utterance.trim()
  if (!text) return
  const { matched, text: rest } = extractTrigger(text, tuning.triggerWords)
  if (!matched) return
  if (rest) {
    sendTurn(rest, { trigger: true, finalized: opts.finalized === true })
    return
  }
  // A bare "发送" sends nothing — there was no content, and sending an empty
  // message would start a turn the user did not ask for. Clear it so the next
  // utterance does not carry the trigger word along.
  applyTranscript('')
}

/**
 * Arms the interrupt listener for a turn that has just started generating.
 *
 * Delayed rather than immediate: see `BARGE_ARM_DELAY_MS` for the cue that
 * would otherwise be transcribed as the user's speech. The timer re-checks the
 * phase because the turn can finish inside the window (an instant failure, a
 * cancelled turn, or playback taking over) — opening a recogniser then would
 * transcribe the reply as the user's next message.
 */
function armBargeIn() {
  clearBargeArmTimer()
  if (tuning.bargeIn === 'off') return
  const myGen = gen
  bargeArmTimer = setTimeout(() => {
    bargeArmTimer = null
    if (myGen !== gen) return
    if (phase.value !== 'thinking' || !turnInFlight) return
    void openBargeListener()
  }, BARGE_ARM_DELAY_MS)
}

/**
 * Points the capture at a recogniser that watches for an interruption.
 *
 * Recognition runs on the same socket protocol, but only the trigger decision
 * matters here — the transcript is discarded.
 *
 * Runs in BOTH phases of a reply: 'thinking' (generating, nothing to hear yet)
 * and 'speaking' (reading out). Playback starting re-opens it, which is what
 * gives the new window a fresh recogniser session — a transcript left over
 * from the generation phase would otherwise be able to fire again the instant
 * the read-aloud begins.
 */
async function openBargeListener(): Promise<void> {
  if (tuning.bargeIn === 'off') return
  // Idempotent: both the playback watcher and the "entered while a turn was
  // already running" path can land here, and two sockets would leak a
  // recogniser session nobody reads.
  closeBargeSocket()
  // A dictation socket that is still being opened must not land after this:
  // it would transcribe the reply as the user's next message.
  listenGen += 1
  const myGen = gen
  const myBargeGen = bargeGen
  bargeTriggered = false
  frameSink = null
  if (!(await ensureCapture())) return
  if (myGen !== gen || myBargeGen !== bargeGen) return
  if (phase.value !== 'speaking' && phase.value !== 'thinking') return
  const startedAt = Date.now()
  const sock = new WebSocket(wsUrl('/api/stt/transcribe/ws'))
  // Tracked at module scope: a local would leave the socket (and the engine
  // session behind it) open forever once playback ends.
  bargeWs = sock
  sock.onopen = () => {
    if (myGen !== gen || bargeWs !== sock) return
    sock.send(JSON.stringify({ type: 'start', sampleRate: 16000, channels: 1, bits: 16, context: '' }))
    streamer?.resetGate()
    frameSink = (frame) => {
      if (bargeWs === sock && sock.readyState === WebSocket.OPEN) sock.send(frame)
    }
  }
  sock.onmessage = (e) => {
    if (myGen !== gen || bargeTriggered) return
    try {
      const msg = JSON.parse(e.data as string) as { type?: string; text?: string; final?: string }
      const heard = (msg.final ?? msg.text ?? '').trim()
      if (!heard) return
      // The assistant's own voice leaking through the speakers is the main
      // false positive; anything that matches what is being read out is ignored.
      if (looksLikeOwnSpeech(heard, autoSpeech.speakingText.value)) return
      if (!matchesBargeInWord(heard, tuning)) return
      // Nothing is playing yet (the reply is still being generated) and there
      // is nobody to ask: leave the latch clear instead of going deaf for the
      // rest of the turn.
      if (!autoSpeech.isBusy() && !onInterrupt) return
      bargeTriggered = true
      appLog.i(TAG, `barge-in by "${heard}"`)
      if (autoSpeech.isBusy()) {
        // Something is being generated or read out: muting it IS the interrupt.
        autoSpeech.stopAudio()
      } else {
        // The turn is still running and has produced no speech yet, so there is
        // nothing to mute — the turn itself has to be cancelled.
        turnCancelledByUser = true
        onInterrupt?.()
      }
      // Confirm the cut-in landed. The user is not looking at the screen, and
      // "the reply went quiet" is indistinguishable from a network hiccup or a
      // TTS failure — without this they cannot tell whether they were heard.
      // Played strictly after the action, so it never overlaps the reply it
      // just stopped; and short enough (≈155 ms) to be over before dictation
      // reopens 250 ms later, which keeps it out of the next transcript.
      playVoiceModeCue('interrupt')
    } catch { /* ignore malformed */ }
  }
  sock.onclose = () => { /* the playback watcher owns the lifecycle */ }
  sock.onerror = () => {
    // Nothing to recover here — a listener that never connected only means the
    // user cannot cut in — but a handshake that fails silently is exactly what
    // made the dictation socket's failures undiagnosable.
    if (myGen !== gen || bargeWs !== sock) return
    appLog.w(TAG, `interrupt handshake failed ${describeSocketFailure(sock, 'error', Date.now() - startedAt)}`)
  }
  appLog.i(TAG, `interrupt recogniser open (${phase.value})`)
}

/** Applies the server settings and starts listening. */
export async function startFreeDialog(opts: {
  sessionId: string
  onSend: (text: string) => void
  /** A turn is already running in this session. */
  busy?: boolean
  /** Cancels that running turn when the user interrupts it. */
  onInterrupt?: () => void
  /**
   * Reads out the reply of a finished turn when no playback started, returning
   * whether it did. See `onSpeakPendingReply` for why the loop cannot rely on
   * the terminal `done` event alone.
   */
  onSpeakPendingReply?: () => boolean
  /**
   * Whether the turn the loop is waiting for is still running. Lets the loop
   * observe a turn end whose `loading` edge never reached it (see
   * `TURN_END_POLL_MS`); when omitted the poll is simply inert.
   */
  isTurnRunning?: () => boolean
}): Promise<void> {
  // Reset without announcing: "closed" followed immediately by "opened" is
  // noise, and the toast slot only holds one message anyway. The cue is
  // silenced too — the mode is about to start, not end.
  stop({ notify: false, silent: true })
  // The cues fire from speech recognition and turn events, never from a tap.
  // Unlock the audio context HERE, while the tap that started the mode is still
  // the current gesture: browsers that gate Web Audio on a gesture leave the
  // context suspended otherwise, and every cue in the session is silent.
  unlockVoiceAudio()
  // stop() released the lock, so take it again for this run.
  void wakeLock.acquire(WAKE_LOCK_REASON)
  warnIfScreenCannotStayAwake()
  sessionId = opts.sessionId
  onSend = opts.onSend
  onInterrupt = opts.onInterrupt ?? null
  onSpeakPendingReply = opts.onSpeakPendingReply ?? null
  isTurnRunning = opts.isTurnRunning ?? null
  startTurnPoll()
  lastError.value = ''
  // The usage figure belongs to one conversation, so it is cleared on entry to
  // the next one — NOT in `stop()`: the closing toast is shown from there and
  // reading zero on the way out is what tells the user nothing was captured.
  capturedFinished.value = 0
  publishCaptured()
  tuning = readVoiceTuning(serverConfig.value as Record<string, unknown>)
  canInterrupt.value = tuning.bargeIn !== 'off'
  // The loop is built around the reply being read out: it waits for playback
  // before reopening the microphone, and a spoken reply is what the user is
  // waiting on. Starting with read-aloud off leaves a mode that sends and
  // listens with no voice in between — not what "对话" means.
  //
  // Opened SILENTLY: the toast slot is a single one, so the "read-aloud on"
  // message and the "dialog on" message would overwrite each other and the user
  // would only ever see the second. One combined message is shown below.
  autoSpeechTurnedOnByUs = !autoSpeech.enabled.value
  if (autoSpeechTurnedOnByUs) autoSpeech.setEnabled(true, { silent: true })

  if (opts.busy) {
    // A turn is already running. Opening the dictation path now would treat
    // whatever the user says as the NEXT message — but they are still waiting
    // for this answer, so what they want is to be able to cut in.
    //
    // `turnInFlight` covers the other half: a PREVIOUS reply may still be
    // playing. When it ends, settleAfterPlayback() must see a turn in flight
    // and wait, otherwise the microphone reopens while this turn is still
    // running and the user's words get queued behind the answer they are
    // waiting for.
    turnInFlight = true
    if (tuning.bargeIn === 'off') {
      // They asked not to be interruptible: wait the turn out, then listen.
      phase.value = 'thinking'
    } else {
      phase.value = 'speaking'
      void openBargeListener()
    }
    useToast().show(
      gt(tuning.bargeIn === 'off' ? 'chat.voice.freeDialogOnWaitingQuiet' : 'chat.voice.freeDialogOnWaiting'),
      { icon: 'chat', type: 'info', duration: 2500 },
    )
    return
  }

  // The assistant may still be reading an EARLIER reply out loud. The mode is
  // usually opened the moment the user wants to talk, which is exactly while
  // that read is going.
  //
  // Starting the dictation path here has two consequences, and the second is
  // the one reported as "it stopped reading out answers":
  //   1. The microphone transcribes the assistant's own voice, and
  //   2. the user's next sentence becomes a turn while the old read is still
  //      playing, so that turn's answer is queued BEHIND it (auto-speech
  //      queues rather than preempts) and is only heard when the old read
  //      ends — or never, if the user leaves first (the queue belongs to the
  //      session being left and is cleared).
  //
  // Join as 'speaking' instead: the microphone is only used to cut in, and
  // listening starts on its own once the read finishes.
  if (autoSpeech.isBusy()) {
    phase.value = 'speaking'
    if (tuning.bargeIn !== 'off') void openBargeListener()
    useToast().show(
      gt(tuning.bargeIn === 'off' ? 'chat.voice.freeDialogOnWaitingQuiet' : 'chat.voice.freeDialogOnWaiting'),
      { icon: 'chat', type: 'info', duration: 2500 },
    )
    return
  }

  await openListening()
  // A failed start has already shown a more specific reason and stopped itself;
  // only announce a mode that actually reached the microphone.
  if (phase.value !== 'listening') return
  useToast().show(
    gt(autoSpeechTurnedOnByUs ? 'chat.voice.freeDialogOnWithSpeech' : 'chat.voice.freeDialogOn'),
    { icon: 'chat', type: 'info', duration: 2500 },
  )
}

/** Called by the owner when a turn it started has finished (or failed). */
export function setFreeDialogThinking(thinking: boolean): void {
  turnInFlight = thinking
  if (thinking) {
    if (phase.value === 'listening') {
      // A turn started from elsewhere: the sentence this loop was finalizing
      // would become a second, queued turn.
      clearFinalizeWait()
      closeDictationSocket()
      phase.value = 'thinking'
    }
    // A turn the loop did not send itself (started from the composer, or
    // already running when the mode opened) still gets the interrupt window.
    if (phase.value === 'thinking') armBargeIn()
    return
  }
  // The turn is over: a pending arm would open a listener for a reply that is
  // no longer being generated.
  clearBargeArmTimer()
  // Turn finished. Two ways out, and BOTH are needed:
  //   - playback starts (the watcher below flips the phase to 'speaking' and
  //     cancels this window), or
  //   - nothing is ever played (auto-speech off, the reply has no speakable
  //     text, TTS failed) and this window expires.
  // Without the window, "auto-speech on but nothing to say" leaves the phase in
  // 'thinking' forever: the button spins and the microphone never reopens.
  // Two phases can be waiting for a turn to end: 'thinking' (the usual one) and
  // 'speaking' (the mode was opened while a turn was already running, so there
  // was no 'thinking' edge to catch). Both need the SAME grace window: the TTS
  // POST is asynchronous, so reopening on the turn-end edge would transcribe
  // the first sentence of the reply as if the user had said it.
  if (phase.value !== 'thinking' && phase.value !== 'speaking') return
  // Playback already owns the microphone; its watcher resumes listening once it
  // ends, and cancels this window when it starts.
  if (autoSpeech.isBusy()) return
  clearSettleTimer()
  const myGen = gen
  settleTimer = setTimeout(() => {
    settleTimer = null
    if (myGen !== gen) return
    settleTurnEnd()
  }, SETTLE_GRACE_MS)
}

/**
 * Decides what follows "the turn is over and nothing is playing".
 *
 * Two answers matter:
 *   - the user cancelled this turn → never read the truncated reply;
 *   - the reply still needs reading → ask the owner, then keep the microphone
 *     closed while it is read.
 *
 * This is also reached from `settleAfterPlayback`, which is the ONLY path that
 * can notice "the turn ended while an older read was playing, that read has now
 * finished, and this turn's reply was never spoken" — the settle window is
 * cancelled whenever playback is in flight, so without the ask there the reply
 * would be skipped silently.
 */
function settleTurnEnd(): void {
  if (phase.value !== 'thinking' && phase.value !== 'speaking') return
  if (autoSpeech.isBusy()) return
  // The user cut this turn short: the half-written reply is exactly what they
  // wanted to stop, so it must not be read out now.
  if (turnCancelledByUser) {
    turnCancelledByUser = false
    appLog.i(TAG, 'turn was interrupted; not reading its truncated reply')
    resumeListening()
    return
  }
  // Nothing is being read out. Ask the owner whether this turn's reply still
  // needs speaking before going back to listening: the terminal `done` is the
  // only thing that normally starts TTS, and it is dropped whenever the
  // stream subscription is missing (a WS reconnect mid-turn is enough — the
  // screen stays on, the app stays in the foreground). The turn then ends via
  // a session-state update or a history reload, and the loop would otherwise
  // move on in silence.
  if (askOwnerToSpeak()) return
  appLog.i(TAG, 'turn settled with nothing playing and nothing to read; resuming dictation')
  resumeListening()
}

/** Hands the microphone back to dictation after the reply has been dealt with. */
function resumeListening(): void {
  clearReopenTimer()
  const myGen = gen
  reopenTimer = setTimeout(() => {
    reopenTimer = null
    if (myGen !== gen || phase.value === 'idle' || phase.value === 'listening') return
    // Re-check: a queued speaker may have started another read-aloud inside the
    // settling window. Opening the recogniser then would transcribe it.
    if (autoSpeech.isBusy()) return
    void openListening()
  }, REOPEN_DELAY_MS)
}

/**
 * Mirrors auto-speech's playback state into the dialog phase.
 *
 * Registered once at module scope: the composable is a singleton and the watcher
 * must exist even when no component has called `useFreeDialog()` yet.
 *
 * Two edges are watched on purpose. `state` says "audio is playing right now",
 * which is what starts and ends barge-in. `isBusy()` covers the window before
 * the first audio chunk and the cases where a cycle never reaches 'playing'
 * (a reply with nothing to say, a TTS failure) — without it the phase would
 * stay 'speaking' forever and the microphone would never reopen.
 */
watch(
  () => autoSpeech.state.value,
  (now, before) => {
    if (phase.value === 'idle') return
    const playing = now === 'playing'
    const wasPlaying = before === 'playing'
    if (playing && !wasPlaying) {
      // Playback started. Dictation must stop reading the microphone: it is
      // listening to the speakers, and the reply would come back as the user's
      // next message. The device itself stays open — reopening it here is what
      // used to swallow the first syllables of the reply on Android, and the
      // barge-in listener is about to read the same frames anyway.
      clearSettleTimer()
      if (phase.value === 'listening') {
        // Playback owns the microphone now; a pending finalize must not fire a
        // turn in the middle of it.
        clearFinalizeWait()
        closeDictationSocket()
      }
      phase.value = 'speaking'
      void openBargeListener()
    } else if (!playing && wasPlaying) {
      closeBargeSocket()
      if (phase.value === 'speaking') settleAfterPlayback()
    }
  },
)

watch(
  () => autoSpeech.isBusy(),
  (busy, wasBusy) => {
    // Playback is coming: cancel the "nothing to say" window opened when the
    // turn ended, otherwise it fires mid-read-aloud and reopens the mic.
    if (busy) {
      clearSettleTimer()
      return
    }
    if (!wasBusy) return
    closeBargeSocket()
    if (phase.value === 'speaking' || phase.value === 'thinking') settleAfterPlayback()
  },
)

/**
 * Decides what follows a finished read-aloud: another turn is in flight, so
 * wait; another SPEAKER is queued, so stay in 'speaking'; otherwise reopen the
 * microphone.
 *
 * The middle case is not theoretical: a group chat, or any run where several
 * replies are read in sequence, hands off between items with `state` going
 * playing → synthesizing. Without the `isBusy()` check the mic opens in the
 * middle of the second item and transcribes it.
 */
function settleAfterPlayback(): void {
  // A read that ended because the user interrupted it must not be restarted:
  // the reply is what they asked to stop.
  if (turnCancelledByUser) {
    turnCancelledByUser = false
    appLog.i(TAG, 'turn was interrupted; not reading its truncated reply')
    resumeListening()
    return
  }
  if (turnInFlight) {
    phase.value = 'thinking'
    return
  }
  if (autoSpeech.isBusy()) {
    phase.value = 'speaking'
    return
  }
  // The turn is over and the last read has finished. If THIS turn's reply was
  // never spoken (the settle window was cancelled while that read was in
  // flight), this is the only place that can notice — ask before reopening the
  // microphone, or the reply would be skipped silently.
  if (askOwnerToSpeak()) return
  resumeListening()
}

/** Reactive surface for the UI. */
export function useFreeDialog() {
  const enabled = computed(() => phase.value !== 'idle')
  return {
    phase,
    enabled,
    liveTranscript,
    lastError,
    canInterrupt,
    /** Audio captured (and sent to the recogniser) in this conversation, ms. */
    capturedMs,
    start: startFreeDialog,
    stop,
    setThinking: setFreeDialogThinking,
  }
}

/** Session the loop is bound to ('' when idle). */
export function freeDialogSessionId(): string {
  return phase.value === 'idle' ? '' : sessionId
}
