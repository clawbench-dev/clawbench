<template>
  <div
    ref="cardRef"
    class="ask-card"
    :class="{ 'is-settled': settled, 'is-closed': closedState }"
    tabindex="-1"
    @keydown="onKeydown"
  >
    <!-- The header strip names the card and carries its outcome; the dialog
         host hides it (`headless`) because its own title bar already does. -->
    <div v-if="!headless" class="ask-head">
      <MessageSquarePlus :size="14" class="ask-head-icon" />
      <span class="ask-head-title">{{ t('tool.name.askUserQuestion') }}</span>
      <CheckCircle2 v-if="settled" :size="14" class="ask-head-done" />
    </div>

    <div class="ask-body">
      <div v-for="(q, qi) in questions" :key="q.id" class="ask-q">
        <div v-if="q.header" class="ask-q-header">{{ q.header }}</div>
        <div class="ask-q-text">{{ q.question }}</div>
        <div v-if="q.options && q.options.length" class="ask-options">
          <button
            v-for="opt in q.options || []"
            :key="opt.label"
            type="button"
            class="ask-option"
            :class="{ selected: (selected[qi] || []).includes(opt.label) }"
            :disabled="!answerable"
            :aria-pressed="(selected[qi] || []).includes(opt.label)"
            @click="toggle(qi, opt.label, q.multiSelect)"
          >
            <!-- The indicator is a CSS-drawn box (shape/geometry live in
                 web/css/components.css as .ask-option-indicator) — never a
                 glyph, whose size depends on the font. Single-select draws a
                 round radio, multi-select a square checkbox. -->
            <span
              class="ask-option-indicator"
              :class="q.multiSelect ? 'ask-option-indicator--checkbox' : 'ask-option-indicator--radio'"
            />
            <span class="ask-option-body">
              <span class="ask-option-label">{{ opt.label }}</span>
              <span v-if="opt.description" class="ask-option-desc">{{ opt.description }}</span>
            </span>
          </button>
        </div>
        <label class="ask-note-field">
          <span class="ask-note-label">{{ t('tool.askUser.supplementary') }}</span>
          <textarea
            :ref="(el) => setNoteRef(qi, el)"
            v-model="notes[qi]"
            class="ask-note"
            rows="1"
            :disabled="!answerable"
            :placeholder="t('tool.askUser.supplementaryPlaceholder')"
            @input="onNoteInput($event)"
          />
        </label>
      </div>

      <div v-if="settled || closedState" class="ask-actions">
        <span class="ask-state">{{ stateText }}</span>
      </div>
      <div v-else class="ask-actions">
        <!-- 快捷键提示放在按钮左侧的空白区：它说明的是整张卡的键盘动作，
             不是「提交」按钮的第二个标签。触屏（无物理键盘）由 CSS 隐藏。 -->
        <span class="ask-submit-hint">{{ submitHint }}</span>
        <button
          type="button"
          class="ask-submit fbtn fbtn-primary"
          :class="{ 'fbtn--lg': headless }"
          :disabled="readOnly || !ready || submitting || !!error"
          @click="submit"
        >{{ t('tool.askUser.submit') }}</button>
      </div>
      <div v-if="error" class="ask-error">{{ error }}</div>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * The built-in `ask` card: a question the model put to the user (or, later, a
 * blocking ACP form) drawn inline in the message stream.
 *
 * The component draws the WHOLE card. It is mounted by CardHost as a built-in
 * card module; the answer goes through `onAnswer` (POST /api/cards/answer) and
 * the settled state comes back either from the broadcast `card_update` event or
 * from the block's own `state` / `answers` filled in by history assembly.
 *
 * Visual language follows the old AskUserQuestion card it replaced: an orange
 * (`--color-orange`, the same "waiting for you" hue as the session row shield)
 * framed card with a tinted title strip, an accented question header, radio /
 * checkbox option rows and a labelled supplementary field.
 */
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { CheckCircle2, MessageSquarePlus } from 'lucide-vue-next'
import { isMacDesktopUA } from '@/composables/usePlatformDetect'
import '@/assets/modal-footer-btn.css'

export interface AskQuestionOption {
  label: string
  description?: string
}

export interface AskQuestion {
  id: string
  header?: string
  question: string
  multiSelect?: boolean
  options?: AskQuestionOption[]
}

export interface AskAnswer {
  id: string
  selected: string[]
  custom?: string
}

const props = defineProps<{
  questions?: AskQuestion[]
  state?: string
  answers?: AskAnswer[]
  readOnly?: boolean
  /** The host already shows a title bar (the dialog overlay): drop our strip. */
  headless?: boolean
  onAnswer?: (answers: AskAnswer[]) => Promise<void>
}>()

const { t } = useI18n()

const questions = computed<AskQuestion[]>(() => {
  const list = Array.isArray(props.questions) ? props.questions : []
  return list.map((q, i) => ({
    id: typeof q?.id === 'string' && q.id ? q.id : `q${i + 1}`,
    header: (q?.header as string) || '',
    question: String(q?.question || ''),
    multiSelect: !!q?.multiSelect,
    options: Array.isArray(q?.options)
      ? (q.options as AskQuestionOption[]).filter((o) => o && typeof o.label === 'string' && o.label !== '')
      : [],
  }))
})

const submitted = ref(false)
const submitting = ref(false)
const error = ref('')

/** Answers the card arrived with (history assembly or a live update). */
const initialAnswers = computed<Record<string, AskAnswer>>(() => {
  const map: Record<string, AskAnswer> = {}
  for (const a of Array.isArray(props.answers) ? props.answers : []) {
    if (a && typeof a.id === 'string') map[a.id] = a
  }
  return map
})

const settled = computed(() =>
  submitted.value || props.state === 'settled' || Object.keys(initialAnswers.value).length > 0,
)
const closedState = computed(() => props.state === 'expired' || props.state === 'cancelled')
const answerable = computed(() => !props.readOnly && !settled.value && !closedState.value)

/** The line the card ends on: answered, or why it was never answered. */
const stateText = computed(() => {
  if (settled.value) return t('tool.askUser.submitted')
  if (props.state === 'expired') return t('tool.askUser.expired')
  return t('tool.askUser.cancelled')
})

const selected = reactive<Record<number, string[]>>({})
const notes = reactive<Record<number, string>>({})
const cardRef = ref<HTMLElement | null>(null)

/** Note fields by question index, so each can be grown to fit its content. */
const noteEls = new Map<number, HTMLTextAreaElement>()
function setNoteRef(qi: number, el: unknown): void {
  if (el) noteEls.set(qi, el as HTMLTextAreaElement)
  else noteEls.delete(qi)
}

/**
 * Grow the note field to its content. The 4-line ceiling is the field's CSS
 * max-height (kept there so it can't drift from the padding/line-height), and
 * overflow-y: auto takes over past it. The field has no manual resize handle,
 * so its height always comes from the text.
 * Height is written in border-box terms, matching the field's box-sizing.
 */
function autoGrowNote(el: HTMLTextAreaElement | null | undefined): void {
  if (!el) return
  el.style.height = 'auto'
  // scrollHeight is 0 when there is no layout (detached / jsdom): nothing to
  // measure, so leave the CSS one-line floor in place instead of writing 0px.
  if (!el.scrollHeight) return
  const cs = getComputedStyle(el)
  const border = (parseFloat(cs.borderTopWidth) || 0) + (parseFloat(cs.borderBottomWidth) || 0)
  el.style.height = `${el.scrollHeight + border}px`
}

function onNoteInput(e: Event): void {
  autoGrowNote(e.target as HTMLTextAreaElement | null)
}

// Seed the local state from whatever answers the card already carries.
questions.value.forEach((q, i) => {
  const a = initialAnswers.value[q.id]
  selected[i] = a ? [...(a.selected || [])] : []
  notes[i] = a?.custom || ''
})

// A note seeded from a recorded answer may already be several lines long.
onMounted(() => nextTick(() => noteEls.forEach((el) => autoGrowNote(el))))

const ready = computed(() =>
  questions.value.every((_, i) => (selected[i]?.length || 0) > 0 || (notes[i] || '').trim() !== ''),
)

/**
 * The shortcut hint left of the Submit button: the ACTION plus the keys
 * ("提交（Ctrl+Enter）"). It is localized and spelled out in words, matching
 * the entry in the shortcut help panel — the same chord with no action word
 * leaves the reader to guess what it does.
 */
const submitHint = computed(() =>
  t('tool.askUser.submitHint', { key: isMacDesktopUA ? 'Cmd+Enter' : 'Ctrl+Enter' }),
)

/**
 * Ctrl/Cmd+Enter submits. The listener sits on the card root, so it fires only
 * for keys pressed while focus is inside THIS card — the message stream and the
 * tool detail drawer can show several answerable cards at once, and a page-wide
 * listener would have to guess which one was meant. (The dialog host answers
 * the chord at window level instead, because there focus sits on the overlay:
 * see CardDialogOverlay.)
 */
function onKeydown(e: KeyboardEvent): void {
  if (e.defaultPrevented) return
  if (e.key !== 'Enter' || !(e.ctrlKey || e.metaKey) || e.shiftKey || e.altKey) return
  if (e.isComposing) return
  // Swallow the chord even when the card is not ready to submit: without this
  // the key reaches the chat input behind the card and sends the message.
  e.preventDefault()
  void submit()
}

function toggle(qi: number, label: string, multi: boolean | undefined): void {
  if (!answerable.value) return
  const cur = selected[qi] || []
  if (multi) {
    selected[qi] = cur.includes(label) ? cur.filter((l) => l !== label) : [...cur, label]
  } else {
    selected[qi] = cur.includes(label) ? [] : [label]
  }
  keepFocusInCard()
}

/**
 * Safari does not focus a <button> on click, so after a mouse pick focus can
 * still sit on <body> and Ctrl/Cmd+Enter would never reach the card. Move focus
 * onto the card itself (which is focusable via `tabindex="-1"`), and only when
 * focus is nowhere inside it — keyboard users tabbing through the options keep
 * their place. Deliberately not the note field: that opens the soft keyboard.
 */
function keepFocusInCard(): void {
  const root = cardRef.value
  if (!root) return
  if (document.activeElement && root.contains(document.activeElement)) return
  root.focus({ preventScroll: true })
}

async function submit(): Promise<void> {
  if (!answerable.value || !ready.value || submitting.value) return
  const batch: AskAnswer[] = []
  questions.value.forEach((q, i) => {
    const sel = [...(selected[i] || [])]
    const custom = (notes[i] || '').trim()
    if (sel.length === 0 && !custom) return
    batch.push({ id: q.id, selected: sel, ...(custom ? { custom } : {}) })
  })
  if (batch.length === 0) return
  submitting.value = true
  error.value = ''
  try {
    await props.onAnswer?.(batch)
    submitted.value = true
  } catch (err) {
    const status = (err as { status?: number })?.status
    // 409: already settled / expired / cancelled — the card is over, say so.
    if (status === 409) {
      submitted.value = true
    } else {
      error.value = t('tool.askUser.answerFailed')
    }
  } finally {
    submitting.value = false
  }
}

// The dialog host answers the chord at window level (focus sits on its overlay,
// not inside the card), so it needs to reach this one submit path. Exposed
// rather than copied: the two paths must not drift, or the keyboard route would
// leave the card looking answerable after a successful submit.
defineExpose({ submit })
</script>

<style scoped>
/* ── Frame ──
   Same corner treatment as the other inline chat card (.scheduled-task-card):
   `--radius-sm`, accent-tinted border and background, `overflow: hidden` so the
   header strip's tint follows the rounded corners. */
.ask-card {
  /* Accent = the "waiting for you" orange (--color-orange, defined by all 36
     themes), NOT the generic --accent-color: this card is a pending item, and
     the session row shield / pending comet use the same hue. The text variant
     mixes 12% of the body colour in so the 12px title stays readable on light
     themes, where pure orange falls under 4.5:1. */
  --ask-accent: var(--color-orange, #d9730d);
  --ask-accent-text: color-mix(in srgb, var(--ask-accent) 88%, var(--text-primary, #1a1a1a));

  display: flex;
  flex-direction: column;
  min-width: 0;
  margin: var(--space-4) 0;
  border: 1px solid color-mix(in srgb, var(--ask-accent) 30%, var(--border-color, #dee2e6));
  border-radius: var(--radius-sm, 6px);
  background: color-mix(in srgb, var(--ask-accent) 5%, var(--bg-primary, #fff));
  overflow: hidden;
}

/* Expired / cancelled: nothing is waiting any more, so the card drops the
   accent and reads as a plain record. */
.ask-card.is-closed {
  --ask-accent: var(--text-muted, #999);
}

/* ── Header strip ── */
.ask-head {
  display: flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  padding: var(--space-2) var(--space-5);
  background: color-mix(in srgb, var(--ask-accent) 12%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--ask-accent) 15%, var(--border-color, #dee2e6));
  color: var(--ask-accent-text);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
}

.ask-head-icon {
  flex-shrink: 0;
  margin-right: var(--space-1);
  color: color-mix(in srgb, var(--ask-accent) 80%, transparent);
}

.ask-head-done {
  flex-shrink: 0;
  margin-left: auto;
  color: var(--color-green, #16a34a);
}

/* ── Body ── */
.ask-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
  padding: var(--space-5) var(--space-6);
  min-width: 0;
}

.ask-q {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  min-width: 0;
}

.ask-q-header {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--ask-accent-text);
}

.ask-q-text {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, inherit);
  line-height: var(--line-height-normal);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

/* ── Options ── */
.ask-options {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.ask-option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #dee2e6);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: inherit;
  text-align: left;
  cursor: pointer;
  transition: background var(--duration-base), border-color var(--duration-base);
}

@media (hover: hover) {
  .ask-option:hover:not(:disabled) {
    background: color-mix(in srgb, var(--ask-accent) 6%, var(--bg-secondary, transparent));
    border-color: color-mix(in srgb, var(--ask-accent) 30%, var(--border-color, #dee2e6));
  }
}

/* A settled / closed card can no longer be answered: the recorded pick keeps
   full contrast, the options that were not picked fade back. */
.ask-option:disabled {
  cursor: default;
}

.ask-option:disabled:not(.selected) {
  opacity: var(--opacity-soft);
}

.ask-option.selected {
  background: color-mix(in srgb, var(--ask-accent) 10%, var(--bg-secondary, transparent));
  border-color: var(--ask-accent);
}

/* Shape/geometry of the indicator is GLOBAL (web/css/components.css,
   .ask-option-indicator): only colour is theirs, consumed via currentColor. */
.ask-option-indicator {
  color: var(--text-muted, #999);
}

.ask-option.selected .ask-option-indicator {
  color: var(--ask-accent);
}

.ask-option-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}

.ask-option-label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, inherit);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.ask-option-desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, inherit);
  line-height: var(--line-height-snug);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

/* ── Supplementary note ──
   Wrapped in its own <label>, so the field is named by visible text rather
   than by its placeholder alone. */
.ask-note-field {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
  min-width: 0;
}

.ask-note-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary, inherit);
}

.ask-note {
  /* Local copy of the vertical padding so the min-height below stays in sync
     with it. */
  --ask-note-pad-y: calc(5 * var(--dp));
  box-sizing: border-box;
  width: 100%;
  padding: var(--ask-note-pad-y) var(--space-4);
  border: 1px solid var(--border-color, #dee2e6);
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: var(--text-primary, inherit);
  font-family: inherit;
  font-size: var(--font-size-sm);
  /* Integer line box, matching the other single-line controls: a unitless
     ratio rounds differently per line in WebView. */
  line-height: var(--input-line-height, 18px);
  min-height: calc(var(--input-line-height, 18px) + var(--ask-note-pad-y) * 2 + 2px);
  /* The field grows with its content (AskCard's autoGrowNote) up to four lines
     and scrolls past that — no manual drag handle. */
  max-height: calc(var(--input-line-height, 18px) * 4 + var(--ask-note-pad-y) * 2 + 2px);
  overflow-y: auto;
  outline: none;
  resize: none;
  transition: border-color var(--duration-base);
}

.ask-note::placeholder {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
}

.ask-note:focus {
  border-color: var(--ask-accent);
}

/* ── Outcome / action row ── */
.ask-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2);
}

.ask-state {
  font-size: var(--font-size-sm);
  color: var(--text-secondary, inherit);
}

/* The shortcut hint parks against the left edge of the right-aligned row. */
.ask-submit-hint {
  margin-right: auto;
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
}

/* No physical keyboard on touch-primary devices — the hint would be noise. */
@media (pointer: coarse) {
  .ask-submit-hint {
    display: none;
  }
}

/* The card is programmatically focusable (`tabindex="-1"`) so the Ctrl/Cmd+Enter
   shortcut survives a mouse pick; a focus ring for that would outline the whole
   card. Show one only for real keyboard focus. */
.ask-card:focus {
  outline: none;
}

.ask-card:focus-visible {
  outline: 2px solid color-mix(in srgb, var(--ask-accent) 60%, transparent);
  outline-offset: 2px;
}

/* Pill geometry and colours come from .fbtn (imported above); nothing to
   restate here. */

.ask-error {
  font-size: var(--font-size-sm);
  color: var(--color-red, #dc2626);
}
</style>
