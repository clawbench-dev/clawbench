<template>
  <PopupMenu
    :show="show"
    :target-element="targetElement"
    :max-width="300"
    :min-width="260"
    :max-height="420"
    :menu-items-count="5"
    :close-on-click="false"
    @update:show="emit('update:show', $event)"
  >
    <div class="schedule-menu">
      <div class="schedule-menu-title">{{ t('chat.schedule.title') }}</div>

      <div class="schedule-quick">
        <button
          v-for="preset in presets"
          :key="preset.key"
          type="button"
          class="schedule-quick-btn"
          :class="{ active: value === preset.value }"
          @click="value = preset.value"
        >
          {{ preset.label }}
        </button>
      </div>

      <!-- Native picker on purpose: the browser/WebView already ships a
           localized date-time UI, and re-implementing a calendar would add a
           second interaction language for the same choice. -->
      <input
        v-model="value"
        type="datetime-local"
        class="schedule-input"
        :min="minValue"
        :max="maxValue"
        :aria-label="t('chat.schedule.title')"
      />

      <div v-if="error" class="schedule-error">{{ error }}</div>

      <div class="schedule-actions">
        <button type="button" class="schedule-btn" @click="emit('update:show', false)">
          {{ t('common.cancel') }}
        </button>
        <button type="button" class="schedule-btn primary" :disabled="!value" @click="confirm">
          {{ t('chat.schedule.confirm') }}
        </button>
      </div>
    </div>
  </PopupMenu>
</template>

<script setup>
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import PopupMenu from '@/components/common/PopupMenu.vue'

const props = defineProps({
  show: Boolean,
  targetElement: { type: Object, default: null },
})

const emit = defineEmits(['update:show', 'confirm'])

const { t } = useI18n()

/** Max lead time, matching the server's limit (31 days). */
const MAX_LEAD_MS = 31 * 24 * 60 * 60 * 1000

const value = ref('')
const error = ref('')

const pad = n => String(n).padStart(2, '0')

/** `YYYY-MM-DDTHH:mm` in LOCAL time — the format datetime-local expects. */
function toInputValue(date) {
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}`
    + `T${pad(date.getHours())}:${pad(date.getMinutes())}`
}

function atTime(dayOffset, hours, minutes) {
  const d = new Date()
  d.setDate(d.getDate() + dayOffset)
  d.setHours(hours, minutes, 0, 0)
  return d
}

/** The next occurrence of a wall-clock time: today if still ahead, else tomorrow. */
function nextAt(hours, minutes) {
  const today = atTime(0, hours, minutes)
  if (today.getTime() > Date.now()) return today
  return atTime(1, hours, minutes)
}

const presets = computed(() => {
  const inHour = new Date(Date.now() + 60 * 60 * 1000)
  inHour.setSeconds(0, 0)
  const noon = nextAt(12, 30)
  const morning = nextAt(9, 0)
  return [
    { key: 'hour', label: t('chat.schedule.presetHour'), value: toInputValue(inHour) },
    { key: 'noon', label: t('chat.schedule.presetNoon'), value: toInputValue(noon) },
    { key: 'morning', label: t('chat.schedule.presetMorning'), value: toInputValue(morning) },
  ]
})

const minValue = computed(() => toInputValue(new Date(Date.now() + 60 * 1000)))
const maxValue = computed(() => toInputValue(new Date(Date.now() + MAX_LEAD_MS)))

// Each opening starts from a sensible default instead of whatever was picked
// last time: a stale value from yesterday would fail the "must be in the
// future" check and look like a bug.
watch(() => props.show, (open) => {
  if (!open) return
  error.value = ''
  const inHour = new Date(Date.now() + 60 * 60 * 1000)
  inHour.setSeconds(0, 0)
  value.value = toInputValue(inHour)
})

function confirm() {
  if (!value.value) return
  // datetime-local carries no zone: the browser parses it as LOCAL time, which
  // is what the user saw when they picked it. toISOString then sends the exact
  // instant, so the server never has to guess a zone.
  const picked = new Date(value.value)
  if (!Number.isFinite(picked.getTime())) {
    error.value = t('chat.schedule.invalid')
    return
  }
  if (picked.getTime() < Date.now() - 60 * 1000) {
    error.value = t('chat.schedule.inPast')
    return
  }
  if (picked.getTime() > Date.now() + MAX_LEAD_MS) {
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

.schedule-quick {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-2);
}

.schedule-quick-btn {
  border: none;
  cursor: pointer;
  padding: 2px calc(9 * var(--dp));
  border-radius: var(--radius-full);
  background: rgba(127, 127, 127, 0.16);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  line-height: var(--line-height-relaxed);
  transition: background var(--duration-base), color var(--duration-base);
}

.schedule-quick-btn.active {
  background: var(--accent-color, #0066cc);
  color: #fff;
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
  .schedule-quick-btn:not(.active):hover {
    background: rgba(127, 127, 127, 0.28);
  }
  .schedule-btn:not(:disabled):hover {
    filter: brightness(1.08);
  }
}
</style>
