<template>
  <Teleport :to="teleportTarget">
    <Transition name="dlg" @after-leave="onAfterLeave">
      <div v-if="dlg.state.value.visible" ref="overlayRef" class="dlg-overlay" :class="{ 'dlg-overlay--scoped': scoped }" :style="{ zIndex: 3000 }" tabindex="-1" @click.self="handleOverlayClick" @keydown.escape="handleCancel" @keydown.enter="handleKeyEnter">
        <div class="dlg-box">
          <div v-if="dlg.state.value.title" class="dlg-title">
            <span class="dlg-title-icon">
              <Info v-if="dlg.state.value.type === 'alert'" :size="16" />
              <MessageSquareText v-else :size="16" />
            </span>
            <span>{{ dlg.state.value.title }}</span>
          </div>
          <div class="dlg-msg">{{ dlg.state.value.message }}</div>
          <!-- One-line prompt (`singleLine`): a plain <input> for values that
               are never multi-line (a line number, a name). The textarea below
               stays the default because most prompts are free text (notes,
               descriptions) where wrapping is the point. -->
          <input
            v-if="dlg.state.value.type === 'prompt' && dlg.state.value.singleLine"
            :key="inputEpoch"
            ref="inputRef"
            v-model="inputVal"
            class="dlg-input"
            :placeholder="dlg.state.value.placeholder"
            @keydown.enter.prevent="handleConfirm"
            @beforeinput="onBeforeInput"
            @input="onInput"
          />
          <textarea
            v-else-if="dlg.state.value.type === 'prompt'"
            :key="inputEpoch"
            ref="inputRef"
            v-model="inputVal"
            class="dlg-input dlg-textarea"
            :placeholder="dlg.state.value.placeholder"
            rows="3"
            @keydown.enter="handleTextareaEnter"
            @beforeinput="onBeforeInput"
            @input="onInput"
          ></textarea>
          <!-- Per-call aside (e.g. /btw pointing at the slash-command form).
               Only rendered when the caller supplies one; this dialog is shared
               by every prompt in the app.

               Styled as a tinted strip rather than a bare line of text: the
               hint is advice, not part of the question, and running it in the
               same voice as the message made it read as another instruction. -->
          <div v-if="dlg.state.value.hint" class="dlg-hint">
            <Info :size="14" class="dlg-hint-icon" aria-hidden="true" />
            <span>{{ dlg.state.value.hint }}</span>
          </div>
          <div class="dlg-actions">
            <button
              v-if="dlg.state.value.type === 'prompt' && dlg.state.value.generateText"
              class="fbtn dlg-generate"
              :disabled="generating"
              @click="handleGenerate"
            >
              <LoadingIndicator v-if="generating" size="sm" inline class="dlg-generate-spin" />
              <Sparkles v-else :size="14" />
              {{ dlg.state.value.generateText }}
            </button>
            <button
              v-if="dlg.state.value.extraText && dlg.state.value.type !== 'alert'"
              class="fbtn fbtn-danger dlg-extra"
              :class="{ 'dlg-extra-primed': extraPrimed }"
              @click="handleExtraClick"
            >{{ extraPrimed ? (dlg.state.value.extraPrimedText || t('common.confirm')) : dlg.state.value.extraText }}</button>
            <button
              v-if="dlg.state.value.type !== 'alert'"
              class="fbtn dlg-cancel"
              @click="handleCancel"
            >{{ dlg.state.value.cancelText || t('common.cancel') }}</button>
            <button
              class="fbtn dlg-ok"
              :class="dlg.state.value.dangerous ? 'fbtn-danger' : 'fbtn-primary'"
              @click="handleConfirm"
            >{{ dlg.state.value.confirmText || (dlg.state.value.type === 'alert' ? t('common.ok') : t('common.confirm')) }}</button>
          </div>
        </div>
      </div>
    </Transition>
  </Teleport>
</template>

<script setup lang="ts">
import { computed, ref, watch, nextTick, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { Info, MessageSquareText, Sparkles } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { useDialog } from '@/composables/useDialog'
import '@/assets/modal-footer-btn.css'
import { registerBackHandler, PRIORITY_OVERLAY } from '@/composables/useBackHandler'
import { useSelectAllDeleteRecovery } from '@/composables/useSelectAllDeleteRecovery'
import { appLog } from '@/utils/appLog'
import { isOverlayScopeAttached } from '@/composables/overlayScope'

const { t } = useI18n()
const dlg = useDialog()
const inputVal = ref('')
const inputRef = ref<HTMLTextAreaElement | HTMLInputElement | null>(null)
const overlayRef = ref<HTMLElement | null>(null)
const extraPrimed = ref(false)
const generating = ref(false)
// The element the overlay is mounted into. `visible` turning false does NOT
// remove the overlay from the screen immediately — the leave transition keeps
// it mounted for its whole duration. Reading the target straight off the dialog
// state made that closing overlay follow `useDialog.resolve()`, which clears
// `scopeTarget` in the same tick as `visible` (and any caller clearing it
// early): the Teleport then re-parented the fading overlay into <body>, where
// the unscoped `position: fixed; inset: 0` rule covered the whole viewport for
// the length of the fade — the "confirm box flashes full-screen as it closes"
// bug. So freeze the target for as long as the overlay is on screen and drop
// it only after the leave has finished.
const liveTarget = computed(() => {
  const el = dlg.state.value.scopeTarget
  return isOverlayScopeAttached(el) ? el : null
})
const scopedTarget = ref<HTMLElement | null>(null)
watch(
  [() => dlg.state.value.visible, liveTarget],
  ([visible, el]) => {
    if (visible) scopedTarget.value = el
  },
  { immediate: true },
)
const scoped = computed(() => !!scopedTarget.value)
const teleportTarget = computed(() => scopedTarget.value ?? 'body')

function onAfterLeave() {
  // A new dialog opened while the old one was leaving reuses this element; its
  // own scope is already latched and must not be dropped here.
  if (!dlg.state.value.visible) scopedTarget.value = null
}
let unregisterBack: (() => void) | null = null

// Android WebView: deleting the whole selection (which `select()` below creates)
// kills the IME's InputConnection, so the field stops accepting input until the
// textarea is rebuilt. See the composable for the mechanism and the timing rules.
const { inputEpoch, onBeforeInput, onInput, reset: resetInputRecovery } = useSelectAllDeleteRecovery({
  getElement: () => inputRef.value,
})

watch(() => dlg.state.value.visible, async (v) => {
  if (!v) {
    // Drop any detection that never got its matching input event, so a stale
    // flag cannot make the next dialog's first keystroke rebuild the element.
    resetInputRecovery()
    if (unregisterBack) { unregisterBack(); unregisterBack = null }
    return
  }
  inputVal.value = dlg.state.value.value ?? ''
  extraPrimed.value = false
  generating.value = false
  await nextTick()
  if (dlg.state.value.type === 'prompt') {
    inputRef.value?.focus()
    inputRef.value?.select()
  } else {
    overlayRef.value?.focus()
  }
  unregisterBack = registerBackHandler({
    id: 'dialog-overlay',
    canGoBack: () => dlg.state.value.visible,
    goBack: () => handleCancel(),
    priority: PRIORITY_OVERLAY + 1,
  })
}, { immediate: true })

function handleConfirm() {
  if (dlg.state.value.type === 'prompt') {
    dlg.resolve(inputVal.value || null)
  } else if (dlg.state.value.type === 'confirm') {
    dlg.resolve(true)
  } else {
    dlg.resolve(true)
  }
}

function handleCancel() {
  if (unregisterBack) { unregisterBack(); unregisterBack = null }
  dlg.resolve(dlg.state.value.type === 'prompt' ? null : false)
}

function handleOverlayClick() {
  extraPrimed.value = false
  handleCancel()
}

function handleKeyEnter() {
  // Prompt type: let the input handle Enter itself
  if (dlg.state.value.type === 'prompt') return
  // Caller opted out (the terminal's destructive-command guard: the Enter that
  // opened this dialog must not double as the confirmation to run it).
  if (!dlg.state.value.confirmOnEnter) return
  // Confirm/alert: Enter triggers confirm
  handleConfirm()
}

/**
 * Enter inside a prompt's textarea.
 *
 * Default is submit, which is what every existing caller expects. When the
 * dialog opts into `enterInsertsNewline` (multi-line values: editing a queued
 * message's text), a bare Enter is left alone so the textarea inserts a newline,
 * and Ctrl/Cmd+Enter submits. Without this the default `prevent` made it
 * impossible to type a second line in ANY prompt.
 */
function handleTextareaEnter(e: KeyboardEvent) {
  if (dlg.state.value.enterInsertsNewline && !e.ctrlKey && !e.metaKey) return
  e.preventDefault()
  handleConfirm()
}

function handleExtraClick() {
  if (extraPrimed.value) {
    dlg.state.value.onExtraAction?.()
    dlg.resolve(null)
  } else {
    extraPrimed.value = true
  }
}

// Fill the input with a generated value. The caller owns error feedback (it
// has the toast); a null result simply leaves the field untouched. The dialog
// stays open and the value is NOT auto-saved — the user still confirms.
async function handleGenerate() {
  const gen = dlg.state.value.onGenerate
  if (!gen || generating.value) return
  generating.value = true
  try {
    const value = await gen()
    // The dialog may have been closed while the request was in flight; writing
    // the field then would leak into whatever dialog opens next.
    if (value && dlg.state.value.visible) inputVal.value = value
  } catch (err) {
    appLog.e('DialogOverlay', 'generate failed:', err)
  } finally {
    generating.value = false
  }
}

onBeforeUnmount(() => {
  if (unregisterBack) { unregisterBack(); unregisterBack = null }
})
</script>

<style>
.dlg-overlay {
  position: fixed;
  inset: 0;
  background: rgba(0, 0, 0, 0.45);
  display: flex;
  align-items: center;
  justify-content: center;
  z-index: var(--z-modal);
  padding: 0 var(--space-8);
  outline: none;
}

/* Scoped dialog: mounted inside its owning panel/column; the mask stays
   inside that element instead of covering the whole viewport. */
.dlg-overlay.dlg-overlay--scoped {
  position: absolute;
  inset: 0;
}

.dlg-box {
  background: var(--bg-secondary, #fff);
  border-radius: var(--radius-lg);
  padding: calc(18 * var(--dp)) var(--space-7) calc(14 * var(--dp));
  /* The generic confirm/prompt popup is a narrow-tier card; the token keeps it
     on the same two-tier scale as ModalDialog / BottomSheet (it draws its own
     shell, so it cannot take the `size` prop). */
  max-width: var(--modal-width-narrow);
  width: 100%;
  box-shadow: 0 calc(2 * var(--dp)) calc(10 * var(--dp)) rgba(0, 0, 0, 0.16), 0 calc(14 * var(--dp)) calc(44 * var(--dp)) rgba(0, 0, 0, 0.3);
  animation: dlg-in 0.2s cubic-bezier(0.34, 1.56, 0.64, 1);
}

.dlg-title {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-weight: var(--font-weight-semibold);
  font-size: var(--font-size-lg);
  color: var(--text-primary, #1a1a1a);
  margin-bottom: var(--space-4);
}

.dlg-title-icon {
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-sm);
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.dlg-msg {
  font-size: var(--font-size-md);
  color: var(--text-secondary, #555);
  line-height: var(--line-height-normal);
  margin-bottom: calc(14 * var(--dp));
  white-space: pre-line;
  overflow-wrap: break-word;
  max-height: 40vh;
  overflow-y: auto;
}

.dlg-input {
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color, #ddd);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-md);
  font-family: inherit;
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  outline: none;
  margin-bottom: calc(14 * var(--dp));
  transition: border-color var(--duration-base);
}

.dlg-textarea {
  resize: none;
  min-height: calc(84 * var(--dp));
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  overflow-wrap: break-word;
}

.dlg-input:focus {
  border-color: var(--accent-color, #0066cc);
}

.dlg-hint {
  display: flex;
  align-items: flex-start;
  gap: calc(7 * var(--dp));
  padding: calc(8 * var(--dp)) calc(10 * var(--dp));
  border-radius: var(--radius-sm);
  /* A tinted well, not a bordered box: the strip must read as "aside", so it is
     quieter than the input above it and never competes with the buttons. */
  background: var(--bg-tertiary, rgba(0, 0, 0, 0.04));
  color: var(--text-muted, var(--text-secondary, #666));
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  margin-top: calc(2 * var(--dp));
  margin-bottom: calc(12 * var(--dp));
  overflow-wrap: break-word;
}

/* The icon sits on the first line of text, not centred against a wrapped
   block — a three-line hint would leave it floating in the middle. */
.dlg-hint-icon {
  flex-shrink: 0;
  margin-top: calc(3 * var(--dp));
}

/* The hint replaces the input's own bottom margin as the gap to the buttons, so
   the two never double up. */
.dlg-input + .dlg-hint {
  margin-top: calc(-10 * var(--dp));
}

.dlg-actions {
  display: flex;
  flex-wrap: nowrap;
  gap: var(--space-4);
  justify-content: flex-end;
  /* Same rule as every footer bar: scroll when the actions do not fit, and
     fall back to the start on overflow so the leftmost action stays reachable. */
  justify-content: safe flex-end;
  overflow-x: auto;
  overflow-y: hidden;
}

/* Button visuals come from the shared .fbtn pill language
   (assets/modal-footer-btn.css): geometry, neutral/danger/primary variants and
   the dark-theme foreground lifts all live there. What stays here is only what
   is genuinely per-button for this dialog — the accent-outline treatment of the
   auxiliary "generate" action and the primed state of the two-step destructive
   "extra" action.

   Each rule is scoped under .dlg-actions so it outranks the single-class .fbtn
   (and .fbtn:hover / .fbtn-danger:hover) regardless of how the bundler orders
   the imported stylesheet against this block. */

/* Auto-generate sits opposite the confirm/cancel pair: margin-right:auto
   pushes it to the left of the right-aligned actions row without a modifier
   class (and without affecting dialogs that have no generate button). */
.dlg-actions .dlg-generate {
  display: inline-flex;
  align-items: center;
  margin-right: auto;
  background: transparent;
  border-color: color-mix(in srgb, var(--accent-color) 55%, transparent);
  color: var(--accent-color);
}

.dlg-actions .dlg-generate:hover {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
  border-color: var(--accent-color);
  color: var(--accent-color);
}

.dlg-actions .dlg-generate:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

/* In-flight spinner for the "generate" action. It is the shared
   LoadingIndicator, tinted with the button's own accent text colour (the icon
   it replaced used currentColor). */
.dlg-generate-spin {
  --li-color: currentColor;
}

/* Second click of the two-step destructive action: go solid so the primed
   state is unmistakable. Derived from the theme's own red token rather than a
   literal, so it stays in tune across all 36 themes (same recipe as the
   .fbtn-danger border, deepened). */
.dlg-actions .dlg-extra-primed,
.dlg-actions .dlg-extra-primed:hover {
  background: var(--color-red);
  border-color: color-mix(in srgb, var(--color-red) 72%, black);
  color: #fff;
}

.dlg-actions .dlg-extra-primed:hover {
  background: color-mix(in srgb, var(--color-red) 85%, black);
  border-color: color-mix(in srgb, var(--color-red) 55%, black);
}

/* The primed state is a SOLID red fill, so its label must stay white even on
   dark themes — where [data-theme-base="dark"] .fbtn-danger (and its :hover)
   would otherwise lift the colour to the 300-level pastel meant for the
   soft-tint rest state. Both states are pinned here: without the :hover member
   the dark rule ties on specificity with the shared :hover rule and the winner
   would depend on how the bundler orders the imported sheet. */
[data-theme-base="dark"] .dlg-actions .dlg-extra-primed,
[data-theme-base="dark"] .dlg-actions .dlg-extra-primed:hover {
  color: #fff;
}

[data-theme-base="dark"] .dlg-box {
  box-shadow: 0 calc(2 * var(--dp)) calc(10 * var(--dp)) rgba(0, 0, 0, 0.5), 0 calc(16 * var(--dp)) calc(48 * var(--dp)) rgba(0, 0, 0, 0.65);
}

.dlg-enter-active, .dlg-leave-active {
  transition: opacity var(--duration-slow) ease;
}

.dlg-enter-from, .dlg-leave-to {
  opacity: 0;
}

.dlg-enter-active .dlg-box {
  animation: dlg-in 0.2s cubic-bezier(0.34, 1.56, 0.64, 1);
}

.dlg-leave-active .dlg-box {
  animation: dlg-out 0.15s ease forwards;
}

@keyframes dlg-in {
  from { opacity: 0; transform: scale(0.9); }
  to { opacity: 1; transform: scale(1); }
}

@keyframes dlg-out {
  from { opacity: 1; transform: scale(1); }
  to { opacity: 0; transform: scale(0.9); }
}
</style>
