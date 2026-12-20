<template>
  <!-- Keep the form value, precision, labels and input/change contract on the field.
       readonly disables the platform picker, including on touch WebViews. -->
  <input ref="field" v-bind="$attrs" :type="minutesOnly ? 'text' : type" :value="modelValue" :min="min" :max="max"
    :step="seconds ? 1 : undefined" readonly aria-haspopup="dialog" :aria-expanded="open" :aria-label="label"
    class="picker-field" @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
    @click.stop.prevent="toggle" @keydown.enter.stop.prevent="toggle" @keydown.space.stop.prevent="toggle" />
  <PopupMenu v-if="open" :show="open" :target-element="field" :close-on-click="false" :max-width="400" :max-height="500"
    @update:show="close">
    <div ref="panel" class="picker-panel" role="dialog" :aria-label="label" @keydown.tab="tab" @keydown.esc.stop.prevent="close">
      <div v-if="type === 'datetime-local'" class="picker-actions">
        <button type="button" :aria-pressed="!clock" @click="clock = false">{{ day }}</button>
        <button type="button" :aria-pressed="clock" @click="clock = true">{{ time }}</button>
      </div>
      <TimeDrums v-if="clock" :minutes-only="minutesOnly" v-model="time" :seconds="seconds" />
      <CalendarGrid v-else v-model="day" :min="min?.slice(0,10)" :max="max?.slice(0,10)" />
      <div class="picker-actions">
        <button v-if="clearable" type="button" @click="commit('')">{{ t('picker.clear') }}</button>
        <button type="button" @click="close">{{ t('common.cancel') }}</button>
        <button type="button" :disabled="!valid" @click="commit(value)">{{ t('common.ok') }}</button>
      </div>
    </div>
  </PopupMenu>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import PopupMenu from './PopupMenu.vue'
import CalendarGrid from './CalendarGrid.vue'
import TimeDrums from './TimeDrums.vue'

defineOptions({ inheritAttrs: false })
const props = withDefaults(defineProps<{
  type: 'date' | 'time' | 'datetime-local'
  modelValue: string
  label: string
  min?: string
  max?: string
  minutesOnly?: boolean
  seconds?: boolean
  clearable?: boolean
}>(), { clearable: true })
const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
const { t } = useI18n()
const field = ref<HTMLInputElement>()
const panel = ref<HTMLElement>()
const open = ref(false)
const day = ref('')
const time = ref('')
const clock = ref(false)
const value = computed(() => props.minutesOnly ? time.value.slice(3, 5) : props.type === 'date' ? day.value : props.type === 'time' ? time.value : `${day.value}T${time.value}`)
const valid = computed(() => (!props.min || value.value >= props.min) && (!props.max || value.value <= props.max))

function toggle() {
  if (open.value) return close()
  const raw = props.modelValue || props.min || ''
  const [date, stamp] = raw.split('T')
  day.value = props.type === 'time' ? '' : date
  time.value = props.minutesOnly ? `00:${raw}` : (props.type === 'time' ? raw : stamp) || (props.seconds ? '00:00:00' : '00:00')
  clock.value = props.type === 'time'
  open.value = true
  // A nested popup (scheduled send) stops click bubbling at the parent menu.
  document.addEventListener('pointerdown', outside, true)
}
function outside(e: PointerEvent) {
  if (!panel.value?.contains(e.target as Node) && e.target !== field.value) close()
}
function close() {
  if (!open.value) return
  open.value = false
  document.removeEventListener('pointerdown', outside, true)
  field.value?.focus({ preventScroll: true })
}
function commit(next: string) {
  const input = field.value!
  close()
  if (props.modelValue === next) return
  input.value = next
  input.dispatchEvent(new Event('input', { bubbles: true }))
  input.dispatchEvent(new Event('change', { bubbles: true }))
}
function tab(e: KeyboardEvent) {
  const items = panel.value!.querySelectorAll<HTMLElement>('button:not(:disabled):not([tabindex="-1"]), [role="listbox"]')
  if (e.target === items[e.shiftKey ? 0 : items.length - 1]) {
    e.preventDefault()
    items[e.shiftKey ? items.length - 1 : 0].focus()
  }
}
onBeforeUnmount(() => document.removeEventListener('pointerdown', outside, true))
</script>

<style scoped>
.picker-field {
  cursor: pointer;
  min-width: 0;
  color: var(--text-primary);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  padding: var(--space-2);
  font: inherit;
  box-sizing: border-box;
  color-scheme: inherit;
}
.picker-field::-webkit-calendar-picker-indicator { display: none; }
.picker-panel {
  --unit: min(var(--dp), calc((100vw - 32px) / 292), 1.25px);
  --ux-surface-2: color-mix(in srgb, var(--text-primary) 9%, var(--bg-secondary));
  --ux-ink: var(--text-primary);
  --ux-ink-2: var(--text-secondary);
  --ux-ink-3: var(--text-secondary);
  --ux-accent: var(--accent-color);
  --ux-accent-ink: var(--bg-primary);
  --ux-line: var(--border-color);
  --ux-ease: cubic-bezier(.2,.8,.2,1);
  width: calc(292 * var(--unit));
  padding: calc(12 * var(--unit));
  box-sizing: border-box;
  color: var(--text-primary);
}
.picker-actions {
  display: flex;
  justify-content: space-between;
  gap: var(--space-1);
}
.picker-actions button {
  padding: calc(6 * var(--unit));
  font-size: calc(14 * var(--unit));
  color: inherit;
  background: none;
  border: 0;
  border-radius: var(--radius-sm);
  cursor: pointer;
}
.picker-actions :is([aria-pressed="true"], :hover) { background: var(--ux-surface-2); }
.picker-actions :disabled { opacity: .45; cursor: default; }
.picker-field:focus-visible, .picker-actions button:focus-visible { outline: 2px solid var(--accent-color); }
</style>
