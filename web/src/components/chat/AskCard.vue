<template>
  <div class="ask-card" :class="{ 'is-settled': settled, 'is-closed': closedState }">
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
          <span class="ask-option-mark" />
          <span class="ask-option-body">
            <span class="ask-option-label">{{ opt.label }}</span>
            <span v-if="opt.description" class="ask-option-desc">{{ opt.description }}</span>
          </span>
        </button>
      </div>
      <textarea
        v-model="notes[qi]"
        class="ask-note"
        rows="1"
        :disabled="!answerable"
        :placeholder="t('tool.askUser.supplementaryPlaceholder')"
      />
    </div>

    <div class="ask-actions">
      <span v-if="settled" class="ask-state">{{ t('tool.askUser.submitted') }}</span>
      <span v-else-if="state === 'expired'" class="ask-state">{{ t('tool.askUser.expired') }}</span>
      <span v-else-if="state === 'cancelled'" class="ask-state">{{ t('tool.askUser.cancelled') }}</span>
      <button
        v-else-if="readOnly"
        type="button"
        class="ask-submit fbtn fbtn-primary"
        disabled
      >{{ t('tool.askUser.submit') }}</button>
      <button
        v-else
        type="button"
        class="ask-submit fbtn fbtn-primary"
        :disabled="!ready || submitting || !!error"
        @click="submit"
      >{{ t('tool.askUser.submit') }}</button>
    </div>
    <div v-if="error" class="ask-error">{{ error }}</div>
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
 */
import { computed, reactive, ref } from 'vue'
import { useI18n } from 'vue-i18n'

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

const selected = reactive<Record<number, string[]>>({})
const notes = reactive<Record<number, string>>({})

// Seed the local state from whatever answers the card already carries.
questions.value.forEach((q, i) => {
  const a = initialAnswers.value[q.id]
  selected[i] = a ? [...(a.selected || [])] : []
  notes[i] = a?.custom || ''
})

const ready = computed(() =>
  questions.value.every((_, i) => (selected[i]?.length || 0) > 0 || (notes[i] || '').trim() !== ''),
)

function toggle(qi: number, label: string, multi: boolean | undefined): void {
  if (!answerable.value) return
  const cur = selected[qi] || []
  if (multi) {
    selected[qi] = cur.includes(label) ? cur.filter((l) => l !== label) : [...cur, label]
  } else {
    selected[qi] = cur.includes(label) ? [] : [label]
  }
}

async function submit(): Promise<void> {
  if (!ready.value || submitting.value) return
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
</script>

<style scoped>
.ask-card {
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: var(--radius-md, 10px);
  background: var(--bg-secondary, transparent);
  padding: var(--space-4, 12px);
  display: flex;
  flex-direction: column;
  gap: var(--space-3, 10px);
  min-width: 0;
}

.ask-q {
  display: flex;
  flex-direction: column;
  gap: var(--space-2, 6px);
  min-width: 0;
}

.ask-q-header {
  font-size: var(--font-size-xs, 0.75rem);
  color: var(--text-secondary, inherit);
  text-transform: uppercase;
  letter-spacing: 0.04em;
}

.ask-q-text {
  font-weight: 600;
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.ask-options {
  display: flex;
  flex-direction: column;
  gap: var(--space-2, 6px);
}

.ask-option {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2, 8px);
  width: 100%;
  text-align: left;
  padding: var(--space-2, 8px) var(--space-3, 10px);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: inherit;
  cursor: pointer;
  min-width: 0;
}

.ask-option:hover:not(:disabled) {
  border-color: var(--accent-color, #3b82f6);
}

.ask-option:disabled {
  cursor: default;
  opacity: 0.85;
}

.ask-option.selected {
  border-color: var(--accent-color, #3b82f6);
  background: color-mix(in srgb, var(--accent-color, #3b82f6) 12%, transparent);
}

.ask-option-mark {
  flex: 0 0 auto;
  width: 12px;
  height: 12px;
  margin-top: 3px;
  border-radius: 50%;
  border: 1.5px solid currentColor;
}

.ask-option.selected .ask-option-mark {
  background: var(--accent-color, #3b82f6);
  border-color: var(--accent-color, #3b82f6);
}

.ask-option-body {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.ask-option-label {
  font-weight: 500;
}

.ask-option-desc {
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

.ask-note {
  width: 100%;
  resize: vertical;
  min-height: 32px;
  padding: var(--space-2, 6px) var(--space-3, 8px);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.3));
  border-radius: var(--radius-sm, 6px);
  background: var(--bg-primary, transparent);
  color: inherit;
  font: inherit;
}

.ask-actions {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-2, 8px);
}

.ask-state {
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--text-secondary, inherit);
}

.ask-error {
  font-size: var(--font-size-sm, 0.875rem);
  color: var(--color-danger, #dc2626);
}
</style>
