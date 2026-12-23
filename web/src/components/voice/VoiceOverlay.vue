<template>
  <Teleport to="body">
    <!-- ── 光标模式：贴在输入框上方的迷你胶囊 ── -->
    <Transition name="voice-pop">
      <div
        v-if="pillVisible"
        ref="pillEl"
        class="voice-pill"
        :style="pillStyle"
        role="status"
      >
        <span v-if="voiceState === 'recording'" class="voice-dot" aria-hidden="true"></span>
        <span v-if="voiceState === 'recording'" class="voice-wave" aria-hidden="true">
          <i></i><i></i><i></i><i></i><i></i>
        </span>
        <LoadingIndicator v-else-if="voiceState === 'transcribing'" size="sm" inline />
        <!-- While recording: just the timer. Where the text is going is already
             on screen (it is being written into the field under this pill), so
             naming the field was pure noise. Once the words have landed the
             pill is gone — a "已写入" badge would only repeat what the field
             already shows. -->
        <span v-if="voiceState === 'recording'" class="voice-pill-hint">{{ elapsedText }}</span>
        <span v-else-if="voiceState === 'transcribing'" class="voice-pill-text">{{ t('chat.voice.transcribing') }}</span>
      </div>
    </Transition>

    <!-- ── 没有可写光标：底部胶囊横幅 ── -->
    <Transition name="voice-slide">
      <div
        v-if="capsuleVisible"
        class="voice-capsule"
        :style="capsuleStyle"
        role="status"
        aria-live="polite"
      >
        <span v-if="voiceState === 'recording'" class="voice-dot" aria-hidden="true"></span>
        <span v-else-if="voiceState === 'transcribing'" class="voice-wave" aria-hidden="true">
          <i></i><i></i><i></i><i></i><i></i>
        </span>
        <Mic v-else :size="15" class="voice-capsule-mic" />

        <div class="voice-capsule-body">
          <div ref="capTextEl" class="voice-capsule-text" :class="{ 'is-empty': !voiceText.trim() }">
            {{ voiceText.trim() ? voiceText : t('chat.voice.listening') }}
          </div>
          <div class="voice-capsule-sub">
            <template v-if="voiceState === 'recording'">
              {{ elapsedText }} · {{ t('chat.voice.releaseToStop', { key: shortcutLabel }) }} · {{ t('chat.voice.escToCancel') }}
            </template>
            <template v-else-if="voiceState === 'transcribing'">{{ t('chat.voice.transcribing') }}</template>
            <template v-else>{{ t('chat.voice.capsuleDoneHint') }}</template>
          </div>
        </div>

        <div v-if="capsuleDone" class="voice-capsule-actions">
          <CopyButton :text="voiceText" class="voice-cap-icon-btn" />
          <button class="voice-cap-btn primary" @click="draftToChat">{{ t('chat.voice.toChat') }}</button>
          <button class="voice-cap-x" :title="t('chat.voice.discard')" @click="discardDraft">
            <X :size="14" />
          </button>
        </div>
      </div>
    </Transition>

    <!-- ── 手机：输入框聚焦时的小圆钮 ──
         A div, not a <button>: a real button is focusable, so tapping it moves
         the caret out of the field and the keyboard closes (then reopens when
         the transcript is written — a visible flicker). A non-focusable
         element plus preventDefault on every "press" event keeps the field
         focused for the whole dictation, so the keyboard never moves. -->
    <Transition name="voice-pop">
      <div
        v-if="fabVisible"
        ref="fabEl"
        class="voice-fab"
        role="button"
        :style="fabStyle"
        :title="t('chat.voice.holdToTalk')"
        :aria-label="t('chat.voice.holdToTalk')"
        @pointerup="onFabUp"
        @pointercancel="onFabCancel"
      >
        <Mic :size="18" />
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
/**
 * VoiceOverlay — the global surface of voice input.
 *
 * Mounted once (App.vue). Three pieces, one rule: *wherever the caret is*.
 *
 *   - a field owns the caret → a small pill sits above that field, the
 *     transcript is written into it (useVoiceInput's `field` mode).
 *   - nothing writable owns the caret → the capsule banner collects the text
 *     and offers copy / send to chat / discard (the `buffer` mode).
 *   - touch devices → a mic button floats next to the focused field, because
 *     there is no keyboard shortcut to hold.
 *
 * The shortcut (设置 → 语音识别 → 录音快捷键, F9 by default) lives here rather
 * than in the chat composer: it has to work with focus anywhere in the app,
 * and only one place may own it.
 */
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Mic, X } from 'lucide-vue-next'
import CopyButton from '@/components/common/CopyButton.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useVoiceInput } from '@/composables/useVoiceInput'
import { usePlatformDetect } from '@/composables/usePlatformDetect'
import { useToast } from '@/composables/useToast'
import { createVoiceTarget, writeVoiceText } from '@/utils/voiceTarget'
import { formatVoiceShortcut, isShortcutCaptureActive, matchesVoiceShortcut } from '@/utils/voiceShortcut'
import { copyText } from '@/utils/clipboard'
import { getNative } from '@/utils/clawbenchNative'

const { t } = useI18n()
const toast = useToast()
const { isTouchPrimary } = usePlatformDetect()

const {
  state: voiceState,
  mode: voiceMode,
  inputText: voiceText,
  targetEl,
  draftPending,
  configured,
  startGlobal,
  startAt,
  startExternal,
  stop,
  cancel,
  discardDraft: discardVoiceDraft,
  shortcutKey,
  targetRect,
} = useVoiceInput()

/** The configured binding, as shown in the capsule subtitle. */
const shortcutLabel = computed(() => formatVoiceShortcut(shortcutKey()))

/* ── elapsed timer (only while recording) ─────────────────────────── */
const elapsed = ref(0)
let startedAt = 0
let ticker: ReturnType<typeof setInterval> | null = null

function startTicker() {
  stopTicker()
  startedAt = Date.now()
  elapsed.value = 0
  ticker = setInterval(() => { elapsed.value = Date.now() - startedAt }, 250)
}
function stopTicker() {
  if (ticker) { clearInterval(ticker); ticker = null }
}
const elapsedText = computed(() => {
  const s = Math.floor(elapsed.value / 1000)
  return `${String(Math.floor(s / 60)).padStart(2, '0')}:${String(s % 60).padStart(2, '0')}`
})

watch(voiceState, (s) => {
  if (s === 'recording') startTicker()
  else stopTicker()
})

/**
 * Keep the desktop shell's pill in step with what this take is doing.
 *
 * The pill lives over ANOTHER application's window, so the shell has to be told
 * — it cannot see our state. Only an external take reports: an in-app dictation
 * already has its own pill/capsule on screen, and a second indicator over
 * another window would be noise.
 */
watch([voiceState, voiceMode], ([s, m]) => {
  const phase = m === 'external' && (s === 'recording' || s === 'transcribing') ? s : 'idle'
  try {
    getNative()?.setCrossAppVoicePhase?.(phase)
  } catch { /* older shell without the channel */ }
})

/* ── mini pill (caret mode) ───────────────────────────────────────── */
const pillEl = ref<HTMLElement | null>(null)
const pillPos = ref({ top: 0, left: 0 })

// Only while a take is actually running (recording / transcribing). The pill
// used to linger with a "已写入" badge afterwards; that is gone, so an idle
// state with a target left over never shows anything.
const pillVisible = computed(() => !!targetEl.value && voiceState.value !== 'idle')
const pillStyle = computed(() => ({ top: `${pillPos.value.top}px`, left: `${pillPos.value.left}px` }))

/**
 * Sits just above the field — never over it. The user is watching the words
 * land in that box; a badge on top of the line being written defeats the
 * point. Falls below only when there is no room above.
 */
function placePill() {
  const el = targetEl.value
  if (!el || !el.isConnected) return
  // Keep the timer and stop button next to the line being dictated.
  //
  // Editors that know where the caret is (CodeMirror) report that line instead
  // of their whole box: a file editor fills the screen, and its top edge is
  // nowhere near the text being written.
  const r = targetRect() ?? el.getBoundingClientRect()
  const width = pillEl.value?.offsetWidth || 120
  const height = pillEl.value?.offsetHeight || 34
  const gap = 6
  let top = r.top - height - gap
  // No room above (or the anchor is taller than the viewport): sit below it,
  // but never past the bottom edge — an off-screen status badge is no badge.
  if (top < 8) top = Math.min(r.bottom + gap, window.innerHeight - height - 8)
  const left = Math.max(8, Math.min(r.left, window.innerWidth - width - 8))
  pillPos.value = { top, left }
}

/* ── capsule (no caret) ───────────────────────────────────────────── */
const capTextEl = ref<HTMLElement | null>(null)
const capsuleVisible = computed(() => voiceMode.value === 'buffer' && (voiceState.value !== 'idle' || draftPending.value))

/**
 * Follow the newest words while speaking: the transcript can be longer than
 * the two visible lines, and the end is the part the user is waiting for.
 * Once it is done, jump back to the top so it reads from the beginning.
 */
watch([voiceText, voiceState], () => {
  const el = capTextEl.value
  if (!el) return
  void nextTick(() => {
    el.scrollTop = voiceState.value === 'recording' ? el.scrollHeight : 0
  })
})
const capsuleDone = computed(() => draftPending.value && voiceState.value === 'idle')
const capsuleBottom = ref(16)

/**
 * Sits above whatever is pinned to the bottom of the current screen: the
 * bottom dock on a phone, the chat composer when that tab is open. Computed
 * from live layout rather than a fixed offset, because both of those are
 * conditional.
 */
function placeCapsule() {
  const vv = window.visualViewport
  const keyboard = vv ? Math.max(0, window.innerHeight - (vv.offsetTop + vv.height)) : 0
  const dock = document.querySelector('.bottom-dock-wrapper')?.getBoundingClientRect().height ?? 0
  const composer = document.querySelector('.chat-input-wrapper')?.getBoundingClientRect().height ?? 0
  capsuleBottom.value = keyboard + dock + composer + 16
}
const capsuleStyle = computed(() => ({ bottom: `${capsuleBottom.value}px` }))

/* ── actions on the finished transcript ───────────────────────────── */

/**
 * Drops the transcript into the chat composer at its caret.
 *
 * The composer is the only field we address by selector: it is the app's
 * primary writing surface, and "放到聊天框" must work even though focus is
 * nowhere near it. Every other field is reached through the caret itself.
 */
function draftToChat() {
  const el = document.querySelector<HTMLTextAreaElement>('[data-voice-chat-input]')
  const target = createVoiceTarget(el)
  if (!target) {
    // No composer on this screen: copying is the only honest fallback.
    copyText(voiceText.value)
    toast.show(t('chat.voice.copied'), { icon: 'success', type: 'success', duration: 2000 })
    return
  }
  writeVoiceText(target, voiceText.value)
  el?.focus()
  discardVoiceDraft()
  toast.show(t('chat.voice.toChatDone'), { icon: 'success', type: 'success', duration: 2500 })
}

function discardDraft() {
  discardVoiceDraft()
  toast.show(t('chat.voice.discarded'), { icon: 'delete', type: 'info', duration: 2000 })
}

/* ── touch: floating mic next to the focused field ────────────────── */
const focusEl = ref<HTMLElement | null>(null)
const fabEl = ref<HTMLElement | null>(null)
const fabPos = ref({ top: 0, right: 12 })
// Where the button was when the finger landed. The element unmounts as soon as
// recording starts, so the bounds are kept here for the slide-off check.
let fabRect: { left: number; right: number; top: number; bottom: number } | null = null

const fabVisible = computed(() => {
  // No recognition engine → no button. Pressing it could only ever produce
  // "go configure it"; F9 still gives that hint for discoverability.
  if (!configured.value) return false
  if (!isTouchPrimary.value || voiceState.value !== 'idle' || targetEl.value) return false
  const el = focusEl.value
  if (!el) return false
  return !!createVoiceTarget(el)
})
const fabStyle = computed(() => ({ top: `${fabPos.value.top}px`, right: `${fabPos.value.right}px` }))

/**
 * Sits just above the focused field, the same rule as the status pill.
 *
 * Deliberately NOT pinned to the keyboard's top edge: on the chat tab that
 * strip is the composer, and the button would land on the send button — a
 * tap meant for dictation would send the message instead.
 */
function placeFab() {
  const el = focusEl.value
  if (!el) return
  const vv = window.visualViewport
  const visibleBottom = vv ? vv.offsetTop + vv.height : window.innerHeight
  // Same anchor rule as the pill: clear the composer's toolbar, not just the field.
  const r = (el.closest('.chat-input-wrapper') ?? el).getBoundingClientRect()
  let top = r.top - 50
  // A field near the top of the screen has no room above it; keep the button
  // inside the visible area rather than off-screen.
  top = Math.max(8, Math.min(top, visibleBottom - 50))
  fabPos.value = { top, right: 12 }
}

/**
 * Focus can land on a node *inside* a writable surface — CodeMirror focuses a
 * contenteditable `.cm-content`, not the editor box. Resolving the target once
 * here keeps the mic anchored to the editor and stops the per-scroll
 * positioning pass from rebuilding a target (which reads the whole document).
 */
function focusAnchor(el: HTMLElement): HTMLElement {
  return createVoiceTarget(el)?.el ?? el
}

function onFocusIn(e: FocusEvent) {
  focusEl.value = focusAnchor(e.target as HTMLElement)
  placeFab()
}
function onFocusOut() {
  // activeElement is already the next element by the time this fires, but give
  // the browser a tick for the case where focus lands on a freshly mounted node.
  window.setTimeout(() => {
    const next = (document.activeElement as HTMLElement | null) ?? null
    focusEl.value = next ? focusAnchor(next) : null
    placeFab()
  }, 0)
}

function onFabDown() {
  // Focus is kept by the window-capture handler below (preventDefault before
  // the browser can move the caret); starting here would race it.
  fabRect = fabEl.value?.getBoundingClientRect() ?? null
  void startAt(focusEl.value)
  // The button unmounts the moment recording starts, so its own pointerup
  // never fires. Watch the window instead — otherwise lifting the finger
  // leaves the recorder running and nothing is ever written.
  window.addEventListener('pointerup', onFabUp, { once: true })
  window.addEventListener('pointercancel', onFabCancel, { once: true })
  window.addEventListener('pointermove', onFabMove, true)
}

/**
 * Sliding the finger off the button cancels the take.
 *
 * Touch pointers are implicitly captured by the element that received the
 * press, so `pointerleave` never fires; the position has to be compared by
 * hand. A small tolerance keeps a shaky finger from cancelling by accident.
 */
function onFabMove(e: PointerEvent) {
  if (!fabRect || voiceState.value !== 'recording') return
  const pad = 12
  const outside =
    e.clientX < fabRect.left - pad ||
    e.clientX > fabRect.right + pad ||
    e.clientY < fabRect.top - pad ||
    e.clientY > fabRect.bottom + pad
  if (!outside) return
  cleanupFabPointer()
  cancel()
}

function cleanupFabPointer() {
  window.removeEventListener('pointerup', onFabUp)
  window.removeEventListener('pointercancel', onFabCancel)
  window.removeEventListener('pointermove', onFabMove, true)
  fabRect = null
}

function onFabUp() {
  cleanupFabPointer()
  // Release ALWAYS ends the take, not just when the state already says
  // 'recording'. The microphone takes a moment to open, and a press released
  // inside that window used to leave a take that started after the finger was
  // gone — recording forever, with nothing left on screen to stop it. stop()
  // records the release, and begin() aborts as soon as the microphone arrives.
  void stop()
}
function onFabCancel() {
  cleanupFabPointer()
  cancel()
}

/* ── global shortcut ──────────────────────────────────────────────── */
function inTerminal(): boolean {
  const el = document.activeElement as HTMLElement | null
  return !!el?.closest?.('.xterm')
}

/**
 * The OS-level voice hotkey fired while ANOTHER application had focus.
 *
 * The desktop shell owns the global key and forwards each press here; the key
 * is a toggle there (the OS reports only the press, see
 * desktop/src/main/crossAppVoice.ts), so this decides from the live state
 * whether that press means start or stop. Doing it on this side is what keeps
 * the two from drifting: a take that failed to start, or a release that never
 * came, is visible here and nowhere else.
 */
function onCrossAppHotkey(e: Event) {
  const phase = (e as CustomEvent<{ phase?: string }>).detail?.phase
  // 'inApp' is the single press right after focus returned to ClawBench, where
  // the OS key was still bound and the page never saw the key itself. That one
  // is an ordinary in-app dictation (into the focused field).
  if (phase !== 'toggle' && phase !== 'inApp') return
  const running = voiceState.value === 'recording' || voiceState.value === 'transcribing'
  // Toggle in both cases. The shell's key has no release event at all, and even
  // the in-app one may lose its release (the OS captured the press): with a
  // start-only branch a take whose release never arrived could not be stopped
  // by pressing again — `begin()` refuses while a take is running.
  if (running) {
    void stop()
    return
  }
  if (phase === 'inApp') {
    if (isShortcutCaptureActive() || inTerminal()) return
    void startGlobal()
    return
  }
  void startExternal()
}

/** The shell could not bind the configured key (another program owns it). */
function onCrossAppGlobalFailed(e: Event) {
  const accelerator = (e as CustomEvent<{ accelerator?: string }>).detail?.accelerator ?? ''
  toast.show(t('chat.voice.globalShortcutTaken', { key: accelerator || shortcutLabel.value }), {
    icon: 'warning',
    type: 'error',
    duration: 6000,
  })
}

function onKeyDown(e: KeyboardEvent) {
  // The settings page is recording a new binding: those keys belong to it, and
  // its Esc must only cancel the recording, not a take.
  if (isShortcutCaptureActive()) return
  if (e.key === 'Escape' && (voiceState.value === 'recording' || voiceState.value === 'transcribing')) {
    // Capture phase: cancelling a dictation must not also close the dialog the
    // user happens to be typing in.
    e.preventDefault()
    e.stopPropagation()
    cancel()
    return
  }
  // The binding comes from 设置 → 语音识别 → 录音快捷键; F9 is only the default.
  if (!matchesVoiceShortcut(e, shortcutKey())) return
  // The terminal consumes function keys itself; F9 there belongs to the shell.
  if (inTerminal()) return
  e.preventDefault()
  if (e.repeat) return
  void startGlobal()
}

function onKeyUp(e: KeyboardEvent) {
  if (!matchesVoiceShortcut(e, shortcutKey()) || inTerminal()) return
  e.preventDefault()
  void stop()
}


/**
 * Losing the window ends the take, whatever the state says.
 *
 * The gesture that started it (a held key, a held finger) cannot be released
 * into a window that no longer has focus: its keyup/pointerup goes to the other
 * app, or never arrives. Guarding on `recording` left the gap where the
 * microphone is still opening — the release was dropped, the take started
 * afterwards, and nothing was left on screen to end it. Calling stop() when
 * nothing is running is harmless: it only records the release for a begin()
 * that is still waiting for the microphone, and the next begin() clears it.
 */
function onWindowBlur() {
  void stop()
}

/**
 * Same for a WebView that does not blur the window when the app goes to the
 * background (Android is the one that bites): a take must not keep the
 * microphone open in an app nobody is looking at.
 */
function onVisibilityChange() {
  if (document.hidden) void stop()
}

/* ── positioning plumbing ─────────────────────────────────────────── */
let raf = 0
function reposition() {
  if (raf) return
  raf = requestAnimationFrame(() => {
    raf = 0
    placePill()
    placeCapsule()
    placeFab()
  })
}

let followTimer: ReturnType<typeof setInterval> | null = null

watch(pillVisible, (on) => {
  if (on) {
    placePill()
    if (!followTimer) followTimer = setInterval(placePill, 300)
  } else if (followTimer) {
    clearInterval(followTimer)
    followTimer = null
  }
}, { flush: 'post' })
watch([capsuleVisible, capsuleDone], () => { placeCapsule() })
watch(fabVisible, (on) => { if (on) placeFab() })

/**
 * Our surfaces are chrome, not page content. Any popup/drawer that dismisses
 * on "click outside" (they listen on document, usually in the capture phase)
 * must not treat a press on the mic button or the capsule as outside — the
 * quote bar would vanish the moment dictation starts over its input.
 *
 * The listener runs on `window` capture, which is ahead of every document
 * listener. For the FAB the press is handled HERE (stopPropagation would
 * otherwise also swallow the element's own listener); for the capsule it only
 * hides the press — its buttons act on `click`, which is unaffected.
 */
function onWindowTouchStart(e: TouchEvent) {
  const el = e.target as HTMLElement | null
  // Belt and braces for WebViews that move the caret on the touch itself
  // rather than on the compatibility mouse events.
  if (el?.closest?.('.voice-fab')) e.preventDefault()
}

function onWindowPointerDown(e: PointerEvent) {
  const el = e.target as HTMLElement | null
  if (!el || typeof el.closest !== 'function') return
  if (el.closest('.voice-fab')) {
    e.preventDefault()
    e.stopPropagation()
    onFabDown()
    return
  }
  if (el.closest('.voice-capsule')) e.stopPropagation()
}

onMounted(() => {
  window.addEventListener('pointerdown', onWindowPointerDown, true)
  window.addEventListener('touchstart', onWindowTouchStart, { capture: true, passive: false })
  window.addEventListener('keydown', onKeyDown, true)
  window.addEventListener('keyup', onKeyUp, true)
  window.addEventListener('blur', onWindowBlur)
  document.addEventListener('visibilitychange', onVisibilityChange)
  window.addEventListener('resize', reposition)
  window.addEventListener('scroll', reposition, true)
  document.addEventListener('focusin', onFocusIn, true)
  document.addEventListener('focusout', onFocusOut, true)
  window.visualViewport?.addEventListener('resize', reposition)
  window.visualViewport?.addEventListener('scroll', reposition)
  // The desktop shell's OS-level voice hotkey (dictating into another app) and
  // its refusal to bind the configured key.
  window.addEventListener('clawbench-voice-hotkey', onCrossAppHotkey)
  window.addEventListener('clawbench-voice-global-failed', onCrossAppGlobalFailed)
  placeCapsule()
})

onBeforeUnmount(() => {
  window.removeEventListener('pointerdown', onWindowPointerDown, true)
  window.removeEventListener('touchstart', onWindowTouchStart, true)
  window.removeEventListener('keydown', onKeyDown, true)
  window.removeEventListener('keyup', onKeyUp, true)
  window.removeEventListener('blur', onWindowBlur)
  document.removeEventListener('visibilitychange', onVisibilityChange)
  window.removeEventListener('resize', reposition)
  window.removeEventListener('scroll', reposition, true)
  document.removeEventListener('focusin', onFocusIn, true)
  document.removeEventListener('focusout', onFocusOut, true)
  window.visualViewport?.removeEventListener('resize', reposition)
  window.visualViewport?.removeEventListener('scroll', reposition)
  window.removeEventListener('clawbench-voice-hotkey', onCrossAppHotkey)
  window.removeEventListener('clawbench-voice-global-failed', onCrossAppGlobalFailed)
  cleanupFabPointer()
  stopTicker()
  if (followTimer) { clearInterval(followTimer); followTimer = null }
  if (raf) cancelAnimationFrame(raf)
  // A dictation must not outlive the overlay (logout / project switch).
  cancel()
})

// Keep the "is there a target" check honest when the mode changes without a
// focus event (e.g. the field was removed mid-recording).
watch(voiceMode, () => { reposition() })
</script>

<style scoped>
/* The three surfaces share one elevated look: card background, hairline
   border, soft shadow. They sit above modals (3000) and below toasts
   (--z-toast), so a result toast is never hidden by them. */
.voice-pill,
.voice-capsule,
.voice-fab {
  position: fixed;
  z-index: calc(var(--z-toast) - 50);
  box-sizing: border-box;
  /* Lift the surface off the page in EVERY theme. A fixed background step
     (secondary → elevated) is invisible in the ~15 themes where those two are
     nearly the same colour, so the surface is mixed from the text colour
     instead: it darkens in light themes and lightens in dark ones, always
     moving away from whatever is behind it. */
  background: color-mix(in srgb, var(--text-primary) 8%, var(--bg-elevated, var(--bg-secondary)));
  border: 1px solid color-mix(in srgb, var(--text-primary) 18%, var(--border-color));
  box-shadow:
    0 1px 2px rgba(0, 0, 0, 0.16),
    0 10px 28px rgba(0, 0, 0, 0.22);
}

/* ── mini pill ── */
.voice-pill {
  display: flex;
  align-items: center;
  gap: calc(7 * var(--dp));
  max-width: min(calc(320 * var(--dp)), calc(100vw - 16 * var(--dp)));
  height: calc(34 * var(--dp));
  padding: 0 calc(11 * var(--dp));
  border-radius: var(--radius-full);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  pointer-events: none;
  white-space: nowrap;
}
.voice-pill-text {
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--text-primary);
}
.voice-pill-hint {
  color: var(--text-hint);
  font-variant-numeric: tabular-nums;
}

/* ── capsule banner ── */
.voice-capsule {
  left: 50%;
  transform: translateX(-50%);
  display: flex;
  align-items: center;
  gap: calc(10 * var(--dp));
  /* Hug the content: a short transcript should not leave a wide empty middle
     before the buttons. Long transcripts still cap out and scroll inside. */
  width: fit-content;
  max-width: min(calc(600 * var(--dp)), calc(100vw - 24 * var(--dp)));
  padding: calc(8 * var(--dp)) calc(10 * var(--dp)) calc(8 * var(--dp)) calc(13 * var(--dp));
  border-radius: var(--radius-lg);
}
.voice-capsule-body { flex: 0 1 auto; min-width: 0; }
.voice-capsule-text {
  font-size: var(--font-size-md);
  line-height: var(--line-height-snug);
  color: var(--text-primary);
  /* Two lines tall, then it scrolls: clamping (the old behaviour) hid every
     word after the second line, so the user could not see the transcript
     growing. */
  /* Exactly two line boxes: a rounded number leaked a sliver of line 3. */
  max-height: calc(2em * var(--line-height-snug));
  overflow-y: auto;
  overflow-wrap: break-word;
  scrollbar-width: none;
}
.voice-capsule-text::-webkit-scrollbar { display: none; }
.voice-capsule-text.is-empty { color: var(--text-muted); }
.voice-capsule-sub {
  margin-top: calc(2 * var(--dp));
  font-size: var(--font-size-2xs);
  color: var(--text-hint);
  font-variant-numeric: tabular-nums;
}
.voice-capsule-mic { color: var(--accent-color); flex: none; }
.voice-capsule-actions { display: flex; align-items: center; gap: calc(4 * var(--dp)); flex: none; }
.voice-cap-btn {
  height: calc(28 * var(--dp));
  padding: 0 calc(10 * var(--dp));
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-tertiary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  white-space: nowrap;
}
.voice-cap-btn:hover { color: var(--text-primary); border-color: color-mix(in srgb, var(--text-primary) 40%, var(--border-color)); }
.voice-cap-btn.primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}
.voice-cap-btn.primary:hover { background: var(--accent-hover, var(--accent-color)); }
.voice-cap-icon-btn,
.voice-cap-x {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  display: grid;
  place-items: center;
  /* A <button> keeps the UA's default face (a light rounded chip) unless it is
     cleared — in dark themes that reads as a broken white square. */
  background: transparent;
  border: none;
  padding: 0;
  border-radius: var(--radius-sm);
  color: var(--text-muted);
}
.voice-cap-icon-btn:hover,
.voice-cap-x:hover { background: var(--bg-hover); color: var(--text-primary); }

/* ── touch mic ── */
.voice-fab {
  width: calc(42 * var(--dp));
  height: calc(42 * var(--dp));
  display: grid;
  place-items: center;
  border-radius: 50%;
  /* Accent-tinted so it reads as a control, not as another panel: the mic is
     the one thing here the user is meant to press. */
  background: color-mix(in srgb, var(--accent-color) 16%, var(--bg-elevated, var(--bg-secondary)));
  border-color: color-mix(in srgb, var(--accent-color) 42%, var(--border-color));
  box-shadow:
    0 2px 4px rgba(0, 0, 0, 0.18),
    0 8px 22px rgba(0, 0, 0, 0.24),
    0 0 0 calc(3 * var(--dp)) color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
  /* The button is pressed and held; the browser must not treat that as a
     scroll gesture or synthesize a click on release. */
  touch-action: none;
  -webkit-tap-highlight-color: transparent;
}
.voice-fab:active { background: var(--bg-active); }

/* ── recording dot / wave ── */
.voice-dot {
  position: relative;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--color-red, #e5484d);
  flex: none;
}
.voice-dot::after {
  content: '';
  position: absolute;
  inset: calc(-4 * var(--dp));
  border-radius: 50%;
  background: var(--color-red, #e5484d);
  opacity: 0.25;
  animation: voice-pulse 1.4s ease-out infinite;
}
@keyframes voice-pulse {
  0% { transform: scale(0.6); opacity: 0.35; }
  70% { transform: scale(1.6); opacity: 0; }
  100% { opacity: 0; }
}

.voice-wave {
  display: flex;
  align-items: center;
  gap: calc(2.5 * var(--dp));
  height: calc(18 * var(--dp));
  flex: none;
}
.voice-wave i {
  width: calc(3 * var(--dp));
  height: calc(6 * var(--dp));
  border-radius: calc(2 * var(--dp));
  background: var(--accent-color);
  animation: voice-wave 1s ease-in-out infinite;
}
.voice-wave i:nth-child(1) { animation-delay: 0s; }
.voice-wave i:nth-child(2) { animation-delay: 0.12s; }
.voice-wave i:nth-child(3) { animation-delay: 0.24s; }
.voice-wave i:nth-child(4) { animation-delay: 0.36s; }
.voice-wave i:nth-child(5) { animation-delay: 0.18s; }
@keyframes voice-wave {
  0%, 100% { height: calc(5 * var(--dp)); opacity: 0.55; }
  50% { height: calc(16 * var(--dp)); opacity: 1; }
}

/* ── transitions ── */
.voice-pop-enter-active,
.voice-pop-leave-active { transition: opacity var(--duration-fast), transform var(--duration-fast); }
.voice-pop-enter-from,
.voice-pop-leave-to { opacity: 0; transform: translateY(calc(4 * var(--dp))); }

.voice-slide-enter-active,
.voice-slide-leave-active { transition: opacity var(--duration-base), transform var(--duration-base); }
.voice-slide-enter-from,
.voice-slide-leave-to {
  opacity: 0;
  /* Keep the centring translate — only the lift animates. */
  transform: translateX(-50%) translateY(calc(10 * var(--dp)));
}

@media (prefers-reduced-motion: reduce) {
  /* The wave and the pulsing dot are the only signal that audio is being
     captured, so they keep animating (same call as BusyBar). Only the
     entrance transforms are dropped. */
  .voice-pop-enter-from,
  .voice-pop-leave-to,
  .voice-slide-enter-from,
  .voice-slide-leave-to { transform: translateX(-50%); }
  .voice-pop-enter-from,
  .voice-pop-leave-to { transform: none; }
}
</style>
