<template>
  <PopupMenu
    :show="show"
    :target-element="targetElement"
    :max-width="300"
    :min-width="260"
    :max-height="420"
    :menu-items-count="6"
    :close-on-click="false"
    @update:show="emit('update:show', $event)"
  >
    <div class="schedule-menu">
      <div class="schedule-menu-title">{{ t('chat.schedule.title') }}</div>

      <!-- Two ways to say "when", never both at once: a delay ("30 分钟后") is
           what people usually mean, an absolute time is for "今晚 8 点". Mixing
           them in one form would leave the user unsure which one wins. -->
      <div class="schedule-tabs" role="tablist">
        <button
          type="button"
          role="tab"
          class="schedule-tab"
          :class="{ active: mode === 'relative' }"
          :aria-selected="mode === 'relative'"
          @click="mode = 'relative'"
        >
          {{ t('chat.schedule.modeRelative') }}
        </button>
        <button
          type="button"
          role="tab"
          class="schedule-tab"
          :class="{ active: mode === 'absolute' }"
          :aria-selected="mode === 'absolute'"
          @click="switchToAbsolute"
        >
          {{ t('chat.schedule.modeAbsolute') }}
        </button>
      </div>

      <div v-if="mode === 'relative'" class="schedule-relative">
        <!-- Digits only, by construction: `inputmode=numeric` gives the phone a
             number pad, and the handler strips anything that is not a digit
             (type=number would still accept e / + / -). -->
        <input
          ref="amountRef"
          :value="amount"
          type="text"
          inputmode="numeric"
          pattern="[0-9]*"
          autocomplete="off"
          class="schedule-amount"
          :aria-label="t('chat.schedule.amountLabel')"
          @input="onAmountInput"
        />
        <select v-model="unit" class="schedule-unit" :aria-label="t('chat.schedule.unitLabel')">
          <option value="minute">{{ t('chat.schedule.unitMinute') }}</option>
          <option value="hour">{{ t('chat.schedule.unitHour') }}</option>
          <option value="day">{{ t('chat.schedule.unitDay') }}</option>
        </select>
      </div>

      <!-- Native picker on purpose: the browser/WebView already ships a
           localized date-time UI, and re-implementing a calendar would add a
           second interaction language for the same choice. -->
      <input
        v-else
        v-model="absolute"
        type="datetime-local"
        class="schedule-input"
        :min="minValue"
        :max="maxValue"
        :aria-label="t('chat.schedule.modeAbsolute')"
      />

      <!-- Always show the concrete instant: "90 分钟" is easy to misread, the
           resolved clock time is not. In the absolute tab the reverse is true —
           "11月28日 09:30" does not tell you how far away that is at a glance,
           so the delay goes in parentheses. -->
      <div v-if="preview" class="schedule-preview">
        <template v-if="relativeLabel">
          {{ t('chat.schedule.previewRelative', { time: preview, relative: relativeLabel }) }}
        </template>
        <template v-else>
          {{ t('chat.schedule.preview', { time: preview }) }}
        </template>
      </div>

      <div v-if="error" class="schedule-error">{{ error }}</div>

      <div class="schedule-actions">
        <button type="button" class="schedule-btn" @click="emit('update:show', false)">
          {{ t('common.cancel') }}
        </button>
        <button type="button" class="schedule-btn primary" :disabled="!canConfirm" @click="confirm">
          {{ t('chat.schedule.confirm') }}
        </button>
      </div>
    </div>
  </PopupMenu>
</template>

<script setup>
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PopupMenu from '@/components/common/PopupMenu.vue'
import { formatDateTimeWithYear } from '@/utils/format'

const props = defineProps({
  show: Boolean,
  targetElement: { type: Object, default: null },
  /**
   * Where the form should start. Editing an existing message passes the delay
   * it was created with, so the number the user picked last time is already in
   * the box and selected — retyping it is the common case.
   *
   * { mode: 'relative', amount: '30', unit: 'minute' }
   * { mode: 'absolute', absolute: '2026-11-28T09:30' }
   */
  initial: { type: Object, default: null },
})

const emit = defineEmits(['update:show', 'confirm'])

const { t } = useI18n()

/** Max lead time, matching the server's limit (31 days). */
const MAX_LEAD_MS = 31 * 24 * 60 * 60 * 1000

const UNIT_MS = {
  minute: 60 * 1000,
  hour: 60 * 60 * 1000,
  day: 24 * 60 * 60 * 1000,
}

const mode = ref('relative')
const amount = ref('30')
const unit = ref('minute')
const absolute = ref('')
const error = ref('')

// The instant the form was last opened (or confirmed). `target` is a computed,
// so a bare Date.now() inside it would be frozen at the moment Vue last
// re-evaluated it: with the default "30 minutes" already in the box, opening
// the panel an hour after the app started reused that hour-old instant and
// "30 minutes later" resolved to the past. Refreshing this ref on open and on
// confirm forces the recompute.
const nowMs = ref(Date.now())

const pad = n => String(n).padStart(2, '0')

/** `YYYY-MM-DDTHH:mm` in LOCAL time — the format datetime-local expects. */
function toInputValue(date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
    + `T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

/** The instant this form currently points at, or null while it is incomplete. */
const target = computed(() => {
  if (mode.value === 'relative') {
    const n = Number(amount.value)
    if (!Number.isFinite(n) || n <= 0) return null
    return new Date(nowMs.value + n * UNIT_MS[unit.value])
  }
  if (!absolute.value) return null
  const d = new Date(absolute.value)
  return Number.isFinite(d.getTime()) ? d : null
})

const preview = computed(() => (target.value ? formatDateTimeWithYear(target.value) : ''))

/**
 * "3 小时 20 分钟后" for the absolute tab.
 *
 * Only two units, largest first, and minutes are dropped once a day is shown:
 * "2 天 5 小时 13 分钟后" reads worse than "2 天 5 小时后" and the exact time is
 * already on the line. Empty when the time is in the past — the error on
 * confirm says what is wrong, a negative delay would be noise.
 */
const relativeLabel = computed(() => {
  const picked = target.value
  if (!picked || mode.value !== 'absolute') return ''
  const diff = picked.getTime() - nowMs.value
  if (diff <= 0) return ''
  const totalMinutes = Math.max(1, Math.round(diff / 60_000))
  const days = Math.floor(totalMinutes / 1440)
  const hours = Math.floor((totalMinutes % 1440) / 60)
  const minutes = totalMinutes % 60

  const parts = []
  if (days > 0) parts.push(t('chat.schedule.durDay', { n: days }))
  if (hours > 0) parts.push(t('chat.schedule.durHour', { n: hours }))
  if (days === 0 && minutes > 0) parts.push(t('chat.schedule.durMinute', { n: minutes }))
  return parts.join(' ')
})

const canConfirm = computed(() => target.value !== null)

const minValue = computed(() => toInputValue(new Date(nowMs.value + 60 * 1000)))
const maxValue = computed(() => toInputValue(new Date(nowMs.value + MAX_LEAD_MS)))

/** Strip everything that is not a digit, and keep it to a sane length. */
function onAmountInput(e) {
  const digits = String(e.target.value || '').replace(/\D/g, '').slice(0, 6)
  amount.value = digits
  // Re-assign so a rejected character disappears immediately instead of
  // waiting for the next render.
  e.target.value = digits
  error.value = ''
}

/** Carry the delay over when switching tabs, so the switch is not a reset. */
function switchToAbsolute() {
  if (target.value) absolute.value = toInputValue(target.value)
  mode.value = 'absolute'
  error.value = ''
}

const amountRef = ref(null)

/** Put the caret in the number box with the whole value selected. */
async function focusAmount() {
  await nextTick()
  const el = amountRef.value
  if (!el) return
  el.focus()
  // Select rather than place the caret: the value is already the delay the
  // user wants, and typing should replace it in one go.
  el.select()
}

// Each opening starts from a known state instead of whatever was left behind: a
// stale absolute time from yesterday would fail the "must be in the future"
// check and look like a bug.
watch(() => props.show, async (open) => {
  if (!open) return
  error.value = ''
  nowMs.value = Date.now()

  const init = props.initial
  if (init && init.mode === 'absolute' && init.absolute) {
    mode.value = 'absolute'
    absolute.value = init.absolute
    amount.value = '30'
    unit.value = 'minute'
    return
  }
  if (init && init.mode === 'relative' && init.amount) {
    mode.value = 'relative'
    amount.value = String(init.amount)
    unit.value = init.unit || 'minute'
    absolute.value = toInputValue(new Date(nowMs.value + Number(amount.value) * UNIT_MS[unit.value]))
    await focusAmount()
    return
  }

  mode.value = 'relative'
  amount.value = '30'
  unit.value = 'minute'
  absolute.value = toInputValue(new Date(nowMs.value + 30 * 60 * 1000))
  await focusAmount()
}, { immediate: true })

function confirm() {
  error.value = ''
  // Re-read the clock: the panel may have been open for a while, and the
  // resolved instant must be "now + delay", not "opened + delay".
  nowMs.value = Date.now()
  const picked = target.value
  if (!picked) {
    error.value = mode.value === 'relative'
      ? t('chat.schedule.amountRequired')
      : t('chat.schedule.invalid')
    return
  }
  const now = Date.now()
  if (picked.getTime() < now - 60 * 1000) {
    error.value = t('chat.schedule.inPast')
    return
  }
  if (picked.getTime() > now + MAX_LEAD_MS) {
    error.value = t('chat.schedule.tooFar')
    return
  }
  emit('confirm', picked.toISOString())
  emit('update:show', false)
}
</script>

<style scoped>
.schedule-menu {
  padding: var(--space-3) var(--space-4) var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.schedule-menu-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

/* Two-tab switch. Equal halves so neither reads as the "more important" one;
   the active side is the accent colour, matching the primary button. */
.schedule-tabs {
  display: flex;
  padding: 2px;
  border-radius: var(--radius-full);
  background: rgba(127, 127, 127, 0.14);
}

.schedule-tab {
  flex: 1;
  border: none;
  background: none;
  cursor: pointer;
  padding: calc(4 * var(--dp)) var(--space-2);
  border-radius: var(--radius-full);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-relaxed);
  transition: background var(--duration-base), color var(--duration-base);
}

.schedule-tab.active {
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
  box-shadow: 0 1px 2px rgba(0, 0, 0, 0.08);
}

.schedule-relative {
  display: flex;
  gap: var(--space-2);
}

.schedule-amount {
  /* Narrow enough that the number and the unit read as one control.
     width + min-width are load-bearing: an <input> is a flex item with
     min-width:auto, so its intrinsic size (size=20) would win over flex-basis
     and squeeze the unit select down to its arrow. */
  flex: 0 0 calc(72 * var(--dp));
  width: calc(72 * var(--dp));
  min-width: 0;
  box-sizing: border-box;
  padding: calc(6 * var(--dp)) var(--space-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.28));
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: inherit;
  text-align: center;
  min-height: calc(30 * var(--dp));
  /* Numbers only — no spinner arrows even if a browser decides to render them. */
  -moz-appearance: textfield;
}

.schedule-amount:focus,
.schedule-input:focus,
.schedule-unit:focus {
  outline: none;
  border-color: var(--accent-color, #0066cc);
}

.schedule-unit {
  flex: 1;
  min-width: 0;
  box-sizing: border-box;
  padding: calc(6 * var(--dp)) var(--space-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.28));
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: inherit;
  min-height: calc(30 * var(--dp));
}

.schedule-input {
  width: 100%;
  box-sizing: border-box;
  padding: calc(6 * var(--dp)) var(--space-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color, rgba(127, 127, 127, 0.28));
  background: var(--bg-tertiary, rgba(127, 127, 127, 0.08));
  color: var(--text-primary);
  font-size: var(--font-size-sm);
  font-family: inherit;
  /* iOS renders the native control with its own inner padding; without this the
     text sits slightly above the box's vertical centre. */
  min-height: calc(30 * var(--dp));
}

.schedule-preview {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  /* Reserve the line even while the input is empty, so the panel does not jump
     when a number is typed. */
  min-height: var(--line-height-relaxed);
}

.schedule-error {
  font-size: var(--font-size-xs);
  color: #e08a8a;
}

.schedule-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-2);
}

.schedule-btn {
  border: none;
  cursor: pointer;
  padding: calc(5 * var(--dp)) var(--space-3);
  border-radius: var(--radius-sm);
  background: rgba(127, 127, 127, 0.16);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}

.schedule-btn.primary {
  background: var(--accent-color, #0066cc);
  color: #fff;
}

.schedule-btn.primary:disabled {
  opacity: var(--opacity-muted);
  cursor: default;
}

@media (hover: hover) {
  .schedule-tab:not(.active):hover {
    color: var(--text-primary);
  }
  .schedule-btn:not(:disabled):hover {
    filter: brightness(1.08);
  }
}
</style>
