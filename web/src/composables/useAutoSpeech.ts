/**
 * useAutoSpeech
 *
 * Manages the auto-speech toggle state and audio playback for AI messages.
 * When enabled, AI replies are automatically summarized and read aloud via TTS.
 * Toggle state is persisted in localStorage.
 *
 * Uses module-level singleton state so all consumers share the same toggle/audio state.
 * Should only be instantiated once (in ChatPanel.vue) and provided via inject to children.
 *
 * State machine: idle → summarizing → synthesizing → playing → idle
 *   - Phase transitions are driven by EventSource SSE events from the backend.
 *   - Cache hits skip SSE entirely and play audio immediately.
 */

import { ref, watch } from 'vue'
import { useToast } from '@/composables/useToast.ts'
import { gt } from '@/composables/useLocale'
import i18n from '@/i18n'
import { localConfig, setLocalConfig } from '@/composables/useSettingsConfig'
import { buildLocalFileUrl } from '@/utils/download.ts'
import { useWakeLock } from '@/composables/useWakeLock'
import { MseAudioPlayer } from '@/composables/useMseAudio'
import { appLog } from '@/utils/appLog'
import { extractSpeakableText } from '@/utils/speakableText'
import { getNative } from '@/utils/clawbenchNative'
import { probeSystemSpeech, systemSpeechErrorKey } from '@/utils/systemSpeech'
import { currentSessionIdRef } from '@/composables/useSessionIdentity.ts'

// Re-exported so existing `@/composables/useAutoSpeech` importers keep working;
// the implementation lives in the leaf module to avoid dragging this file's
// module-level side effects (useToast/i18n) into text-only consumers.
export { extractSpeakableText }

/**
 * Extract speakable text from chat message blocks.
 * Includes both text blocks and AskUserQuestion tool_use blocks
 * (structured questions) so TTS can read the question and options.
 *
 * Implemented in `@/utils/speakableText` (a leaf module) and re-exported above
 * so text-only consumers do not pull in this file's module-level side effects.
 */

/** TTS lifecycle states — the single source of truth for UI rendering */
type SpeechState = 'idle' | 'summarizing' | 'synthesizing' | 'playing'

// --- Singleton state (shared across all instances) ---
const enabled = ref(false)
const state = ref<SpeechState>('idle')
const activeId = ref<string>('')
const playingSummary = ref<string>('')
/**
 * The text currently being read out, as handed to `_speak`.
 *
 * Exposed for free-dialog mode: while the assistant talks, the microphone keeps
 * hearing it, and "did the user say something, or is this the assistant's own
 * voice coming back" can only be answered by comparing against this string.
 * The summary is not enough — it is a compressed retelling, so it does not
 * contain the words actually spoken.
 */
const speakingText = ref<string>('')
const lastError = ref<string>('')
let abortController: AbortController | null = null
let currentEventSource: EventSource | null = null
let currentAudioEl: HTMLAudioElement | null = null
let currentWs: WebSocket | null = null
let mseAudio: MseAudioPlayer | null = null
let playbackEndTimer: ReturnType<typeof setInterval> | null = null
let playbackTimeupdateHandler: (() => void) | null = null
let playbackEndAudio: HTMLAudioElement | null = null
/** Set to true after MSE endOfStream() — signals that no more chunks will arrive */
let mseStreamEnded = false

/**
 * FIFO of auto-speech items waiting for the current playback to finish.
 *
 * A group chat can have several members speak in one run (and, in free mode,
 * concurrently). Each member turn finalizes on its own, so auto-speech is
 * triggered once per speaker — without a queue every new trigger would preempt
 * the previous one (`_speak` stops the current audio first) and only the LAST
 * speaker would ever be heard. Queuing makes them play one after another
 * ("轮流播放"). Manual playback (the read-aloud button) and an explicit stop
 * clear the queue, since those are deliberate user actions.
 */
let autoQueue: Array<{ id: string; text: string; speakerName?: string; skipSummary?: boolean }> = []

/**
 * 预热中的合成任务：key 是队列条目的身份，value 是「音频文件写好后的路径」。
 *
 * 「输出过程中朗读」的段是排队来的：上一段在念的时候，下一段的文字往往已经
 * 到了。此前要等上一段念完才发下一段的合成请求（POST /api/tts/generate），
 * 段与段之间空出一次合成的工夫（Edge TTS 实测 2~5 秒）——听感上就是每段之间
 * 都要顿一下。
 *
 * 现在队列里还有下一段时，先把它送去合成：轮到它时音频文件已经写好，直接播
 * 本地文件，接缝就只剩音频本身的长度。
 *
 * 只预热流式切出来的小段（skipSummary）：整篇朗读走摘要，提前合成会让「摘要
 * 已生成但播放被停掉」这类状态对不上，不值得。
 */
const prefetchedAudio = new Map<string, Promise<string | null>>()

/** 队列条目的预热身份：同一条回复的不同段落文本不同，按 id + 文本区分。 */
function prefetchKey(id: string, text: string): string {
  return id + '\u0000' + text
}

/**
 * 等一个流式合成任务把音频文件写完，返回路径（失败给 null）。
 *
 * 走 WS 而不是 POST 的「缓存命中」：任务进行中时输出文件已经存在（是半截），
 * 缓存命中判据只看「文件非空」，拿它判断「合成完了没有」会把半截音频当成
 * 成品播出去。WS 两条路都通 —— 任务还在跑就跟着收块（这里不播，只等结束），
 * 任务已经结束则由服务端从磁盘回一个 done。
 */
function waitStreamingSynthesis(jobId: string): Promise<string | null> {
  return new Promise((resolve) => {
    let settled = false
    // 预热没有播放兜底：超时就算没预热成，别把一条连接一直挂着。
    const timer = setTimeout(() => { ws.close(); finish(null) }, 60000)
    function finish(path: string | null) {
      if (settled) return
      settled = true
      clearTimeout(timer)
      resolve(path)
    }
    const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const ws = new WebSocket(`${protocol}//${location.host}/api/tts/audio/ws`)
    ws.binaryType = 'arraybuffer'
    ws.onopen = () => ws.send(JSON.stringify({ type: 'start', jobId }))
    ws.onmessage = (event) => {
      // 音频块直接忽略：文件由服务端边合成边写，这里只是等它写完。
      if (event.data instanceof ArrayBuffer) return
      try {
        const msg = JSON.parse(event.data)
        if (msg.type === 'done') {
          finish(typeof msg.audioPath === 'string' && msg.audioPath ? msg.audioPath : null)
          ws.close()
        } else if (msg.type === 'error') {
          finish(null)
          ws.close()
        }
      } catch { /* ignore malformed */ }
    }
    ws.onerror = () => finish(null)
    ws.onclose = () => finish(null)
  })
}

/**
 * 把队头那一段提前送去合成（不播放）。失败一律忽略 —— 轮到它时 `_speak`
 * 会自己再请求一次，预热只是省掉那段等待。
 */
function prefetchNext() {
  const next = autoQueue[0]
  if (!next || !next.skipSummary) return
  // 手机自带朗读只取文本、不合成，预热会白花一次云端合成。
  if (localConfig.systemSpeech === true) return
  const key = prefetchKey(next.id, next.text)
  if (prefetchedAudio.has(key)) return
  const body: Record<string, unknown> = {
    text: next.text,
    language: i18n.global.locale.value,
    skipSummary: true,
  }
  if (next.speakerName) body.speakerName = next.speakerName
  const job = fetch('/api/tts/generate', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
    .then((resp) => (resp.ok ? resp.json() : null))
    .then((data: Record<string, unknown> | null) => {
      if (!data) return null
      if (data.cached && data.audioPath) return String(data.audioPath)
      // 只有流式引擎（Edge）预热：其它引擎整段合成完才出文件，等了也一样。
      if (data.streaming && data.jobId) return waitStreamingSynthesis(String(data.jobId))
      return null
    })
    .catch(() => null)
  prefetchedAudio.set(key, job)
}

/**
 * 「输出过程中朗读」下被用户按停的消息 id（模块作用域，与其它朗读状态一致）。
 *
 * 点停止的是消息气泡上的按钮，喂段落的是面板 —— 两处必须看同一份记录，否则
 * 「停了又自己念」会立刻回来。
 */
const mutedStreamIds = new Set<string>()

/**
 * 「输出过程中朗读」正在读的消息 id（模块作用域，与其它朗读状态一致）。
 *
 * 朗读是按句排队来的：上一段念完、下一段还没合成好，中间有一段安静；模型在思考
 * 或调工具时更是整段没有文字。这些空档里播放器是闲的，但这条回复仍然在「边输出
 * 边读」——按钮必须一直亮着。只按「正在出声」点亮按钮，用户看到高亮消失就会以为
 * 朗读被关掉了（实际上它只是还没轮到下一句）。
 */
const streamingReadIds = ref<Set<string>>(new Set())

// --- Native (Android system speech engine) playback state ---

/**
 * The utterance id currently owned by the system engine, or ''.
 *
 * Native events are matched on this id rather than on a boolean: a stopped run
 * and a new one can overlap by a frame, and adopting the other run's "done"
 * would advance the queue twice.
 */
let nativeTtsId = ''
/** Called when the current native utterance finishes (or fails). */
let nativeTtsOnDone: (() => void) | null = null
/** Fires when the engine never reports "start" (init hang, page navigation). */
let nativeTtsStartTimer: ReturnType<typeof setTimeout> | null = null

function clearNativeTtsWatchdog() {
  if (nativeTtsStartTimer) {
    clearTimeout(nativeTtsStartTimer)
    nativeTtsStartTimer = null
  }
}

function reportError(message: string) {
  lastError.value = message
  toast.show(message, { icon: 'blocked', type: 'error', duration: 5000 })
}

/** Failure text with the native reason appended (e.g. "…（speak_failed）"). */
function nativeFailureText(reason?: string): string {
  if (!reason) return gt('autoSpeech.systemSpeechFailed')
  // The wrapper punctuation is part of the sentence, so it lives in the locale
  // tables rather than being hardcoded here (fullwidth parens in zh, ASCII in
  // en).
  return gt('autoSpeech.systemSpeechFailedWithReason', { reason })
}

// Registered once at module scope: the singleton state above is shared by every
// consumer, so a per-instance listener would double-advance the queue.
if (typeof window !== 'undefined') {
  window.addEventListener('clawbench-tts-state', (e: Event) => {
    const detail = (e as CustomEvent).detail as { id?: string; state?: string; message?: string } | undefined
    if (!detail?.id || detail.id !== nativeTtsId) return

    if (detail.state === 'start') {
      clearNativeTtsWatchdog()
      state.value = 'playing'
      return
    }
    if (detail.state === 'done' || detail.state === 'error') {
      const onDone = nativeTtsOnDone
      nativeTtsId = ''
      nativeTtsOnDone = null
      clearNativeTtsWatchdog()
      if (detail.state === 'error') {
        // Keep the engine's own reason visible: without it every failure reads
        // the same ("phone read-aloud failed") and cannot be diagnosed from
        // the screen — the user has no way to enable logs on our behalf.
        appLog.w(TAG, 'native tts error: ' + (detail.message || ''))
        reportError(nativeFailureText(detail.message))
      }
      onDone?.()
    }
  })
}

function clearPlaybackEndTimer() {
  if (playbackEndTimer) {
    clearInterval(playbackEndTimer)
    playbackEndTimer = null
  }
  if (playbackEndAudio && playbackTimeupdateHandler && typeof playbackEndAudio.removeEventListener === 'function') {
    playbackEndAudio.removeEventListener('timeupdate', playbackTimeupdateHandler)
  }
  playbackEndAudio = null
  playbackTimeupdateHandler = null
  mseStreamEnded = false
}

function startPlaybackEndTimer(audio: HTMLAudioElement, onEnd: () => void) {
  clearPlaybackEndTimer()
  playbackEndAudio = audio
  let lastCurrentTime = 0
  let stallCount = 0

  const handler = () => {
    if (state.value !== 'playing') return

    const dur = audio.duration
    const ct = audio.currentTime

    // Finite duration: standard detection — currentTime near duration
    if (dur > 0 && isFinite(dur) && ct >= dur - 0.5) {
      appLog.i(TAG, 'Fallback: detected playback end via duration check (ended event missed)')
      onEnd()
      return
    }

    // MSE with Infinity/NaN/0 duration: after endOfStream(), detect playback end
    // by checking if currentTime has stalled (not advancing for >2 consecutive checks)
    // while we've reached the end of the buffered range.
    // Also applies to non-MSE paths where duration is unavailable (0/NaN/Infinity)
    // and the audio has been playing for a while without advancing.
    if (mseStreamEnded || (dur === 0 || !isFinite(dur))) {
      const buffered = audio.buffered
      if (buffered && buffered.length > 0) {
        const bufferEnd = buffered.end(buffered.length - 1)
        // If currentTime is near or past the last buffered byte, start stall detection
        if (ct >= bufferEnd - 0.5) {
          if (ct === lastCurrentTime) {
            stallCount++
            if (stallCount >= 5) { // 5 × 500ms = 2.5s stall → playback finished
              appLog.i(TAG, 'Fallback: detected playback end via stall after MSE endOfStream (ended event missed)')
              onEnd()
              return
            }
          } else {
            stallCount = 0
          }
        }
      } else if (dur === 0 || !isFinite(dur)) {
        // No buffered info available — use pure stall detection:
        // if currentTime hasn't advanced for 2.5s and we've played something, we're done
        if (ct > 0 && ct === lastCurrentTime) {
          stallCount++
          if (stallCount >= 5) {
            appLog.i(TAG, 'Fallback: detected playback end via pure stall (ended event missed)')
            onEnd()
            return
          }
        } else {
          stallCount = 0
        }
      }
      lastCurrentTime = ct
    }
  }
  playbackTimeupdateHandler = handler
  audio.addEventListener('timeupdate', handler)
  playbackEndTimer = setInterval(handler, 500)
}

// Initialize from settings config (which handles legacy key migration)
enabled.value = !!localConfig.autoSpeech

// Module-level toast instance (shared, not per-component)
const toast = useToast()

// Wake lock singleton — acquired when output starts (if auto-speech on), released when TTS ends
const wakeLock = useWakeLock()

/** Track whether screen lock is currently suppressed for the output+speech cycle.
 *  Used to avoid releasing when we didn't acquire (e.g. auto-speech was off). */
let screenLockSuppressed = false

const TAG = 'AutoSpeech'

/**
 * Compares a message id against `activeId`.
 *
 * Message ids are `string | number` depending on where the row came from: the
 * DB snapshot hands out numbers, while the auto-speech paths
 * (`pickUnspokenReply`, the streaming placeholder) carry strings. `===` then
 * silently fails — which is exactly what "the read-aloud button never changes
 * state while the reply is being spoken" was: auto-read spoke id "81292" while
 * the message rendered id 81292, so `isActive` was false, the icon stayed
 * Volume2 and a click restarted the read instead of stopping it. Normalize on
 * both sides of every comparison.
 */
function sameMessageId(a: string | number | undefined | null, b: string | number | undefined | null): boolean {
  if (a == null || b == null) return false
  const left = String(a)
  const right = String(b)
  // '' is the "nothing is playing" sentinel, never a real id.
  return left !== '' && left === right
}

/**
 * Suppresses the change-listener's toast while `setEnabled` is the one writing.
 *
 * `saveState()` dispatches `clawbench-autospeech-change`, whose listener shows a
 * confirmation. That is right for the Settings page (where the event is the only
 * notification) and wrong here, where `setEnabled` already decides whether to
 * speak up — otherwise every toggle would queue two identical messages and only
 * the second would ever be visible.
 */
let suppressChangeToast = false

// Sync from Settings page changes
if (typeof window !== 'undefined') {
  window.addEventListener('clawbench-autospeech-change', (e: Event) => {
    const val = (e as CustomEvent).detail as boolean
    enabled.value = val
    if (suppressChangeToast) return
    toast.show(gt(val ? 'autoSpeech.enabled' : 'autoSpeech.disabled'), { icon: val ? 'sound' : 'mute', type: 'info', duration: 2000 })
  })
}

/**
 * Stops read-aloud when the user opens a different session.
 *
 * Playback is a module singleton with ONE queue, so leaving it running across a
 * session switch has two consequences, and the second is the one that gets
 * reported as a bug:
 *
 *   1. The conversation the user just left keeps talking while they are looking
 *      at another one.
 *   2. `isBusy()` is still true when the NEW session's turn finishes, so its
 *      reply is appended to the queue instead of being spoken. The user hears
 *      the old session, the one on screen stays silent, and the whole feature
 *      reads as "read-aloud stopped working".
 *
 * Registered at module scope rather than in ChatPanelContent: the panel is one
 * consumer, and a switch can happen while it is not mounted (a notification
 * deep link, the session drawer). The stop has to belong to whoever owns the
 * audio.
 *
 * The actual teardown lives inside `useAutoSpeech()`'s closure (it owns the
 * audio element, the sockets and the queue), so it is reached through this
 * hook, installed the first time the composable is instantiated.
 */
let stopForSessionSwitch: (() => void) | null = null

watch(currentSessionIdRef, () => {
  if (!stopForSessionSwitch) return
  // The QUEUE belongs to the session being left too, so it is cleared rather
  // than drained into the new one.
  stopForSessionSwitch()
})

export function useAutoSpeech() {
  // --- Persistence ---
  function saveState() {
    setLocalConfig('autoSpeech', enabled.value)
  }

  /**
   * Sets read-aloud on or off.
   *
   * `silent` suppresses the confirmation toast. Free-dialog mode uses it
   * because it shows one combined message instead: the toast is a single
   * slot, so two calls in the same tick overwrite each other and the user only
   * ever sees the last one.
   */
  function setEnabled(next: boolean, options: { silent?: boolean } = {}) {
    if (enabled.value === next) return
    enabled.value = next
    if (!next) stopAudio()
    // The change listener fires from inside saveState; it must not also toast.
    suppressChangeToast = true
    try {
      saveState()
    } finally {
      suppressChangeToast = false
    }
    if (options.silent) return
    toast.show(gt(next ? 'autoSpeech.enabled' : 'autoSpeech.disabled'), { icon: next ? 'sound' : 'mute', type: 'info', duration: 2000 })
  }

  function toggle(options: { silent?: boolean } = {}) {
    setEnabled(!enabled.value, options)
  }

  // --- Audio Playback ---

  /** True while a TTS generation/playback cycle is in flight (including the
   *  window between the POST and the first audio, when `state` is still idle). */
  function isBusy(): boolean {
    return state.value !== 'idle' || activeId.value !== ''
  }

  /** Append an auto-speech item and play it now when nothing is in flight. */
  function enqueueOrPlay(id: string | number, text: string, speakerName?: string, skipSummary?: boolean) {
    if (!text) return
    // Normalize here so the queue and `activeId` only ever hold strings; the
    // ids arrive as numbers from the DB snapshot and as strings from the
    // streaming paths (see `sameMessageId`).
    const key = String(id)
    if (isBusy()) {
      autoQueue.push({ id: key, text, speakerName, skipSummary })
      // 当前段已经在念：立刻把队头预热（先合成不播），轮到它时音频多半已经
      // 好了，段与段之间不再空出一次合成的工夫。
      prefetchNext()
      return
    }
    void _speak(key, text, speakerName, skipSummary)
  }

  /** Play the next queued item (if any). Called when a cycle ends. */
  function drainAutoQueue() {
    const next = autoQueue.shift()
    if (!next) return
    void _speak(next.id, next.text, next.speakerName, next.skipSummary)
    // 出队后新的队头还没预热过：趁这一段在念，把再下一段先送去合成。
    prefetchNext()
  }

  /**
   * Finish the current cycle and hand off to the next queued speaker.
   * The screen wake lock is kept across a hand-off (there is still output to
   * play) and released only when the queue drains.
   */
  function advancePlayback() {
    const hasMore = autoQueue.length > 0
    stopPlayback(!hasMore)
    if (hasMore) drainAutoQueue()
  }

  /** Handle audio.play() rejection uniformly. */
  function handlePlayError(err: unknown) {
    const errName = (err as Error)?.name
    if (errName === 'AbortError') return
    let message = gt('autoSpeech.generateFailedGeneric')
    if (errName === 'NotAllowedError') {
      message = gt('autoSpeech.autoplayBlocked')
    }
    reportError(message)
    // A failed speaker must not stall the rest of the run — advance the queue.
    advancePlayback()
  }

  /**
   * Stop the current audio/TTS cycle (does NOT touch the queue — callers that
   * mean "stop everything" go through the exported `stopAudio`).
   * @param releaseScreenLock If true, release the screen wake lock. Pass false
   *   when handing off to the next queued speaker, so the lock stays held.
   */
  function stopPlayback(releaseScreenLock = true) {
    abortController?.abort()
    abortController = null
    if (nativeTtsId) {
      getNative()?.ttsStop?.()
      nativeTtsId = ''
      nativeTtsOnDone = null
      clearNativeTtsWatchdog()
    }
    if (currentEventSource) {
      currentEventSource.close()
      currentEventSource = null
    }
    if (currentWs) {
      currentWs.close()
      currentWs = null
    }
    if (mseAudio) {
      mseAudio.cleanup()
      mseAudio = null
    }
    if (currentAudioEl) {
      currentAudioEl.pause()
      currentAudioEl.currentTime = 0
      currentAudioEl.onended = null
      currentAudioEl.onerror = null
      currentAudioEl = null
    }
    clearPlaybackEndTimer()
    activeId.value = ''
    playingSummary.value = ''
    speakingText.value = ''
    state.value = 'idle'
    // Release screen lock if suppressed for this output cycle
    if (releaseScreenLock && screenLockSuppressed) {
      wakeLock.release()
      screenLockSuppressed = false
    }
  }

  /**
   * 「输出过程中朗读」模式下用户喊停时，记住是哪些消息被停掉了。
   *
   * 与老模式的区别在这里：老模式读的是已经定稿的整篇回复，停掉就结束了；
   * 新模式的文字还在源源不断地来，如果只是清掉当前播放，下一个句子一到又会自己
   * 开口念 —— 用户按了「停止」却停不下来。所以按消息 id 记一笔，之后这条回复的
   * 段落一律跳过，直到用户重新开启朗读或这一轮结束。
   *
   * 集合在模块作用域（与其它朗读状态一致）：点停止的是消息气泡上的按钮，喂段落
   * 的是面板，两处必须看同一份记录。
   */
  /** 用户对某条消息按了停止：这条回复在流式朗读里不再出声。 */
  function muteStreamSpeech(id: string | number) {
    mutedStreamIds.add(String(id))
  }

  /** 这条消息是否已被用户停掉（流式朗读据此跳过它的段落）。 */
  function isStreamSpeechMuted(id: string | number): boolean {
    return mutedStreamIds.has(String(id))
  }

  /**
   * 标记这条回复进入「边输出边读」（按钮据此保持高亮）。
   *
   * 与「正在出声」是两件事：段落之间、模型思考/调工具的空档里播放器是闲的，但这条
   * 回复仍然在边输出边读。只按播放器状态点亮按钮，那些空档里高亮会熄灭，看起来像
   * 朗读被关掉了。
   */
  function markStreamingRead(id: string | number) {
    const key = String(id)
    if (!key || streamingReadIds.value.has(key)) return
    const next = new Set(streamingReadIds.value)
    next.add(key)
    streamingReadIds.value = next
  }

  /** 这条回复是否仍处于「边输出边读」（含段落之间的安静空档）。 */
  function isStreamingRead(id: string | number): boolean {
    const key = String(id)
    if (!key) return false
    return streamingReadIds.value.has(key) && !mutedStreamIds.has(key)
  }

  /** 这条回复读完了 / 这一轮结束：取消「边输出边读」标记。 */
  function clearStreamingRead(id?: string | number) {
    if (id == null) {
      if (streamingReadIds.value.size === 0) return
      streamingReadIds.value = new Set()
      return
    }
    const key = String(id)
    if (!streamingReadIds.value.has(key)) return
    const next = new Set(streamingReadIds.value)
    next.delete(key)
    streamingReadIds.value = next
  }

  /**
   * 新的一轮开始 / 用户重新开启朗读：解除静音。
   * 传 id 时只解除这一条 —— 用户对某条正在输出的回复再点一次朗读按钮，
   * 就是要重新念它，不能还留着上一轮的静音。
   */
  function clearStreamSpeechMute(id?: string | number) {
    if (id == null) {
      mutedStreamIds.clear()
      return
    }
    mutedStreamIds.delete(String(id))
  }

  /**
   * Stop playback AND clear any queued speakers. This is the deliberate
   * user-facing stop (read-aloud button acting as stop, toggling auto-speech
   * off): it must not be followed by "the next speaker" surprising the user.
   */
  function stopAudio(releaseScreenLock = true) {
    autoQueue = []
    prefetchedAudio.clear()
    // 停止是用户的明确动作：整条回复的「边输出边读」也就此结束。
    streamingReadIds.value = new Set()
    stopPlayback(releaseScreenLock)
  }

  // Let the module-level session watcher reach the teardown above. Assigned on
  // every instantiation (they all share the same closure state, so any one of
  // them is correct) — see `stopForSessionSwitch`.
  stopForSessionSwitch = () => stopAudio()

  // --- Internal: play audio from a path ---
  function playAudio(audioPath: string) {
    const audioUrl = buildLocalFileUrl(audioPath)
    const audio = new Audio(audioUrl)
    currentAudioEl = audio
    state.value = 'playing'

    audio.onended = () => {
      advancePlayback()
    }
    audio.onerror = () => {
      appLog.i(TAG, 'playAudio: onerror fired')
      reportError(gt('autoSpeech.playbackFailed'))
      advancePlayback()
    }

    // Fallback: detect playback end via polling if 'ended' event is missed
    startPlaybackEndTimer(audio, () => {
      advancePlayback()
    })

    audio.play().catch(handlePlayError)
  }

  // --- Internal: play streaming audio via WebSocket + MSE ---
  function playStreamingAudio(jobId: string) {
    // Check MSE support first — fall back to SSE if not available
    if (!MseAudioPlayer.isSupported()) {
      appLog.w(TAG, 'MSE not supported, falling back to SSE')
      connectSSE(jobId)
      return
    }

    const mse = new MseAudioPlayer()
    mseAudio = mse
    const audio = mse.init()
    currentAudioEl = audio
    state.value = 'synthesizing'

    audio.onended = () => {
      advancePlayback()
    }
    audio.onerror = () => {
      appLog.i(TAG, 'playStreamingAudio: onerror fired')
      reportError(gt('autoSpeech.playbackFailed'))
      advancePlayback()
    }

    // Fallback: some browsers (notably Android WebView) may not fire 'ended'
    // after MSE endOfStream(). Use timeupdate + polling to detect completion.
    startPlaybackEndTimer(audio, () => {
      advancePlayback()
    })

    // Build WebSocket URL
    const protocol = location.protocol === 'https:' ? 'wss:' : 'ws:'
    const wsUrl = `${protocol}//${location.host}/api/tts/audio/ws`
    const ws = new WebSocket(wsUrl)
    ws.binaryType = 'arraybuffer'
    currentWs = ws

    let firstChunkReceived = false
    // Set once a terminal frame (done/error) has been handled. A close that
    // arrives without one means the server dropped the connection before the
    // result was delivered (e.g. the terminal frame was lost, or the job
    // failed outside the normal path). Without this guard the UI would stay on
    // "synthesizing" forever, since `state` is only advanced by those frames.
    let terminalReceived = false

    ws.onopen = () => {
      ws.send(JSON.stringify({ type: 'start', jobId }))
    }

    ws.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        // Binary frame — MP3 chunk
        mse.appendChunk(event.data)
        if (!firstChunkReceived) {
          firstChunkReceived = true
          state.value = 'playing'
          audio.play().catch(handlePlayError)
        }
      } else {
        // Text frame — control message
        try {
          const msg = JSON.parse(event.data)
          if (msg.type === 'phase') {
            if (msg.phase === 'summarizing') state.value = 'summarizing'
            else if (msg.phase === 'synthesizing') state.value = 'synthesizing'
          } else if (msg.type === 'done') {
            terminalReceived = true
            if (msg.summary) playingSummary.value = msg.summary
            mseStreamEnded = true
            mse.endOfStream()
            ws.close()
          } else if (msg.type === 'error') {
            terminalReceived = true
            reportError(msg.message || gt('autoSpeech.synthesisFailed'))
            stopAudio()
            ws.close()
          }
        } catch { /* ignore malformed */ }
      }
    }

    ws.onerror = () => {
      terminalReceived = true
      reportError(gt('autoSpeech.generateFailedGeneric'))
      stopAudio()
    }

    ws.onclose = () => {
      if (currentWs === ws) currentWs = null
      // Closed without a terminal frame: surface an error and reset instead of
      // leaving the button stuck on "合成中". Skip when audio was already
      // streaming — the playback-end timer owns completion in that case.
      if (!terminalReceived && !firstChunkReceived) {
        appLog.w(TAG, 'TTS WebSocket closed before any result; resetting state')
        reportError(gt('autoSpeech.generateFailedGeneric'))
        stopAudio()
      }
    }
  }

  // --- Internal: connect to SSE for a non-streaming TTS job ---
  function connectSSE(jobId: string) {
    const controller = abortController
    const es = new EventSource(`/api/tts/stream/${jobId}`)
    currentEventSource = es

    let resultData: Record<string, unknown> | null = null

    es.addEventListener('phase', (e: MessageEvent) => {
      try {
        const event = JSON.parse(e.data)
        if (event.phase === 'summarizing') {
          state.value = 'summarizing'
        } else if (event.phase === 'synthesizing') {
          state.value = 'synthesizing'
        }
      } catch { /* ignore malformed data */ }
    })

    es.addEventListener('result', (e: MessageEvent) => {
      try {
        resultData = JSON.parse(e.data)
      } catch { /* ignore malformed data */ }
      es.close()
      currentEventSource = null
      handleResult(resultData)
    })

    es.onerror = () => {
      es.close()
      if (currentEventSource === es) {
        currentEventSource = null
      }
      if (resultData) {
        handleResult(resultData)
        return
      }
      if (controller?.signal.aborted) return
      reportError(gt('autoSpeech.generateFailedGeneric'))
      advancePlayback()
    }

    function handleResult(result: Record<string, unknown> | null) {
      if (!result) {
        reportError(gt('autoSpeech.noResult'))
        advancePlayback()
        return
      }

      if (result.synthesizeFailed) {
        reportError(result.synthesizeError ? gt('autoSpeech.synthesisFailedDetail', { error: result.synthesizeError }) : gt('autoSpeech.synthesisFailed'))
        advancePlayback()
        return
      }

      if (!result.audioPath) {
        reportError(gt('autoSpeech.noAudioFile'))
        advancePlayback()
        return
      }

      if (result.summarizeFailed) {
        toast.show(gt('autoSpeech.summaryFailed'), { icon: 'warning', type: 'error', duration: 3000 })
      }

      if (result.summary) {
        playingSummary.value = result.summary as string
      }

      playAudio(result.audioPath as string)
    }
  }

  /**
   * True when the user chose the phone voice.
   *
   * Whether the host can actually do it is checked inside — a missing bridge
   * must be reported, not treated as "use the server instead".
   */
  function shouldUseSystemSpeech(): boolean {
    return localConfig.systemSpeech === true
  }

  /**
   * Read the reply with the phone's own speech engine.
   *
   * The server is still asked for the condensed text (a full reply takes
   * minutes to read), but nothing is synthesized: `summarizeOnly` returns the
   * text the audio path would have spoken.
   *
   * Never falls back to server synthesis: the user picked this voice on
   * purpose, and switching to another voice behind their back makes it
   * impossible to tell which one actually spoke. On any failure it reports the
   * reason and ends the read.
   *
   * @returns always true (the request has been handled one way or another)
   */
  async function speakWithSystemSpeech(
    id: string,
    text: string,
    speakerName: string | undefined,
    signal: AbortSignal,
    skipSummary?: boolean,
  ): Promise<void> {
    const native = getNative()
    if (!native?.ttsSpeak) {
      reportError(nativeFailureText('no_bridge'))
      advancePlayback()
      return
    }

    // Check readiness on every read, not just when the option was chosen.
    // The flag is stored per device and survives app upgrades, so it can be on
    // for a phone whose engine no longer answers — without this check every
    // read would spend its whole watchdog window waiting and then fail with a
    // generic error.
    const probe = await probeSystemSpeech(8000)
    if (!probe.ok) {
      appLog.w(TAG, 'system speech unavailable at read time: ' + probe.reason)
      reportError(gt(systemSpeechErrorKey(probe.reason)))
      advancePlayback()
      return
    }

    state.value = 'summarizing'
    const body: Record<string, unknown> = {
      text,
      language: i18n.global.locale.value,
      summarizeOnly: true,
    }
    const msgId = parseInt(id, 10)
    if (!isNaN(msgId) && !skipSummary) body.messageId = msgId
    if (speakerName) body.speakerName = speakerName
    // 输出过程中朗读：跳过摘要，只让服务端做非 AI 清理（同上，不带 messageId）。
    if (skipSummary) body.skipSummary = true

    const resp = await fetch('/api/tts/generate', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
      signal,
    })
    if (!resp.ok) {
      let errorMsg = gt('autoSpeech.generateFailed', { status: resp.status })
      try {
        const errData = await resp.json()
        if (errData.error) errorMsg = gt('autoSpeech.generateFailedDetail', { error: errData.error })
      } catch { /* ignore parse error */ }
      throw new Error(errorMsg)
    }

    const data = await resp.json()
    const summary = typeof data.summary === 'string' ? data.summary : ''
    const spoken = typeof data.speakText === 'string' && data.speakText ? data.speakText : summary
    if (!spoken) throw new Error(gt('autoSpeech.noResult'))

    if (summary) playingSummary.value = summary
    // Free-dialog compares the microphone against what is actually being read.
    speakingText.value = spoken

    state.value = 'synthesizing'
    // The bridge hands back a STRING id, while message ids in the chat model
    // are `string | number`. Comparing the two with `!==` silently fails, and
    // every native event (start/done/error) is dropped — the read looks like it
    // never starts and only the watchdog fires. Normalize at the boundary.
    const utteranceId = String(id)
    const accepted = native.ttsSpeak(spoken, utteranceId)
    if (accepted !== 'ready' && accepted !== 'initializing') {
      // The engine went away after the probe, or refused the request. Do not
      // switch voices silently.
      reportError(nativeFailureText(accepted))
      advancePlayback()
      return
    }

    nativeTtsId = utteranceId
    nativeTtsOnDone = () => advancePlayback()
    // The engine promises exactly one terminal event, but that promise crosses
    // the WebView bridge — a navigation or a killed page can swallow it. This
    // only covers the window before "start"; after that the utterance may
    // legitimately run for minutes.
    nativeTtsStartTimer = setTimeout(() => {
      if (state.value !== 'synthesizing' || !nativeTtsId) return
      const onDone = nativeTtsOnDone
      nativeTtsId = ''
      nativeTtsOnDone = null
      nativeTtsStartTimer = null
      reportError(nativeFailureText('timeout'))
      onDone?.()
    }, 10000)
  }

  // --- Internal: generate and play TTS for text ---
  //
  // skipSummary 用于「输出过程中朗读」：每段文字都是流式切出来的小段，不做 AI
  // 摘要（服务端只用非 AI 清理）。两处随之改变：
  //   - 不传 messageId —— 带着它服务端会用数据库里的整篇「最终结论」覆盖掉这段
  //     文字（ttsApplyConclusion），边输出边读就变成了整篇重读，而且这轮还没落库；
  //   - 阶段文案不再是「摘要中」，但状态机保持原样（summarizing 只是「还没出声」）。
  async function _speak(id: string, text: string, speakerName?: string, skipSummary?: boolean) {
    if (!text) {
      // Nothing to speak for this item — hand off to the next queued speaker
      // rather than silently dropping the rest of the run.
      advancePlayback()
      return
    }

    stopPlayback(false)
    lastError.value = ''
    speakingText.value = text

    const controller = new AbortController()
    abortController = controller
    activeId.value = id

    try {
      if (shouldUseSystemSpeech()) {
        await speakWithSystemSpeech(id, text, speakerName, controller.signal, skipSummary)
        return
      }

      // Step 1: POST to create TTS job (or get cached result)
      //
      // 预热过就用预热的结果：队里下一段在上一段还在念时就已经送去合成了，
      // 这里直接播现成的音频文件，不再重新请求一次（也就不会再等一次合成）。
      const key = prefetchKey(id, text)
      const prefetched = prefetchedAudio.get(key)
      if (prefetched) {
        prefetchedAudio.delete(key)
        state.value = 'synthesizing'
        const audioPath = await prefetched
        if (audioPath) {
          // 等预热的时候用户可能按了停止：那就不再出声。
          if (controller.signal.aborted) return
          playAudio(audioPath)
          return
        }
        // 预热没成（失败/超时）：往下走正常路径，用户不会因为预热失败听不到。
      }

      const body: Record<string, unknown> = { text, language: i18n.global.locale.value }
      const msgId = parseInt(id, 10)
      if (!isNaN(msgId) && !skipSummary) body.messageId = msgId
      // Group chat: the backend prepends "<name>说：" to the SPOKEN audio only
      // (never to the summary) so concurrent speakers are distinguishable.
      if (speakerName) body.speakerName = speakerName
      if (skipSummary) body.skipSummary = true
      const resp = await fetch('/api/tts/generate', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
        signal: controller.signal,
      })

      if (!resp.ok) {
        let errorMsg = gt('autoSpeech.generateFailed', { status: resp.status })
        try {
          const errData = await resp.json()
          if (errData.error) errorMsg = gt('autoSpeech.generateFailedDetail', { error: errData.error })
        } catch { /* ignore parse error */ }
        throw new Error(errorMsg)
      }

      const data = await resp.json()

      // Cache hit — play audio immediately, no SSE needed
      if (data.cached && data.audioPath) {
        if (data.summary) {
          playingSummary.value = data.summary
        }
        playAudio(data.audioPath)
        return
      }

      // Cache miss — streaming path (Edge TTS) or SSE path (other engines)
      if (data.streaming && data.jobId) {
        state.value = 'summarizing'
        playStreamingAudio(data.jobId as string)
        return
      }

      // Non-streaming fallback
      state.value = 'summarizing'

      if (!data.jobId) throw new Error(gt('autoSpeech.noResult'))
      connectSSE(data.jobId as string)

    } catch (err: unknown) {
      const errName = (err as Error)?.name
      const errMsg = (err as Error)?.message
      if (errName === 'AbortError') return

      let message = gt('autoSpeech.generateFailedGeneric')
      if (errName === 'NotAllowedError') {
        message = gt('autoSpeech.autoplayBlocked')
      } else if (errMsg) {
        message = gt('autoSpeech.generateFailedDetail', { error: errMsg })
      }
      reportError(message)
      advancePlayback()
    } finally {
      if (abortController === controller) {
        abortController = null
      }
    }
  }

  /**
   * Auto-speech entry point: enqueue the item so it plays AFTER any speaker
   * already being read (a group run triggers this once per member). No-op when
   * auto-speech is disabled.
   *
   * skipSummary: 「输出过程中朗读」用 —— 读的是流式切出来的小段原文，不摘要。
   */
  function speakMessage(id: string | number, text: string, speakerName?: string, skipSummary?: boolean) {
    if (!enabled.value) return
    enqueueOrPlay(id, text, speakerName, skipSummary)
  }

  /**
   * 把一段文字排进朗读队列，不看自动朗读开关。
   *
   * 「输出过程中朗读」有两个入口：自动朗读开着时自动开始；关着时用户也可以
   * 在输出途中点朗读按钮手动开始。后者不能再被 enabled 挡掉，所以走这个入口。
   * 语义与自动朗读一致（排队、不抢占），因为都是同一轮回复里的小段。
   */
  function speakQueued(id: string | number, text: string, speakerName?: string, skipSummary?: boolean) {
    if (!text) return
    enqueueOrPlay(id, text, speakerName, skipSummary)
  }

  /** Manual playback (read-aloud button): a deliberate user action, so it
   *  preempts whatever is playing and clears any pending auto queue. */
  function speakText(id: string | number, text: string) {
    autoQueue = []
    prefetchedAudio.clear()
    void _speak(String(id), text)
  }

  function isActive(id: string | number): boolean {
    if (sameMessageId(activeId.value, id) && state.value !== 'idle') return true
    // 边输出边读的「在念」不止是正在出声：段落之间的空隙、模型思考/调工具那几秒
    // 播放器是空的，但这条回复仍在被朗读 —— 高亮不能跟着播放器一起熄灭。
    return isStreamingRead(id)
  }

  function getSummary(id: string | number): string {
    return sameMessageId(activeId.value, id) ? playingSummary.value : ''
  }

  function getPhaseLabel(id: string | number): string {
    if (!sameMessageId(activeId.value, id)) return ''
    switch (state.value) {
      case 'summarizing': return 'summarizing'
      case 'synthesizing': return 'synthesizing'
      case 'playing': return 'playing'
      default: return ''
    }
  }

  function isGeneratingText(id: string | number): boolean {
    return sameMessageId(activeId.value, id)
      && (state.value === 'summarizing' || state.value === 'synthesizing')
  }

  function isPlayingAudio(id: string | number): boolean {
    return sameMessageId(activeId.value, id) && state.value === 'playing'
  }

  // --- Screen Lock ---

  /**
   * Called when AI output starts.
   * Suppresses screen lock so the display stays on during
   * the entire output + TTS playback cycle.
   * Only activates if the preventScreenLock setting is enabled.
   */
  function onOutputStart() {
    if (!localConfig.preventScreenLock) return
    if (screenLockSuppressed) return
    wakeLock.acquire()
    screenLockSuppressed = true
  }

  /**
   * Called when output ends but auto-speech did not start TTS
   * (e.g. no speakable text). Releases the screen lock that was
   * suppressed at output start.
   */
  function onOutputEndNoSpeech() {
    // Keep the lock while a queued speaker is still pending: between two queued
    // items `state` is momentarily 'idle' (the hand-off in advancePlayback), and
    // releasing here would drop the lock mid-run.
    if (screenLockSuppressed && state.value === 'idle' && autoQueue.length === 0) {
      wakeLock.release()
      screenLockSuppressed = false
    }
  }

  return {
    enabled,
    state,
    speakingText,
    lastError,
    toggle,
    setEnabled,
    speakMessage,
    speakQueued,
    speakText,
    isBusy,
    stopAudio,
    isActive,
    getSummary,
    getPhaseLabel,
    isGeneratingText,
    isPlayingAudio,
    markStreamingRead,
    isStreamingRead,
    clearStreamingRead,
    muteStreamSpeech,
    isStreamSpeechMuted,
    clearStreamSpeechMute,
    onOutputStart,
    onOutputEndNoSpeech,
  }
}
