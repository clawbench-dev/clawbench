<template>
  <!-- Keep the form value, precision, labels and input/change contract on the field.
       readonly disables the platform picker, including on touch WebViews. -->
  <input ref="field" v-bind="$attrs" :type="minutesOnly ? 'text' : type" :value="modelValue" :min="min" :max="max"
    :step="seconds ? 1 : undefined" readonly aria-haspopup="dialog" :aria-expanded="open" :aria-label="label"
    class="picker-field" @input="emit('update:modelValue', ($event.target as HTMLInputElement).value)"
    @click.stop.prevent="toggle" @keydown.enter.stop.prevent="toggle" @keydown.space.stop.prevent="toggle"
    @keydown.delete.stop @keydown.backspace.stop />
  <PopupMenu v-if="open" :show="open" :target-element="field" :close-on-click="false" :max-width="400" :max-height="500"
    @update:show="close">
    <div ref="panel" class="picker-panel" role="dialog" :aria-label="label" @keydown.tab="tab" @keydown.esc.stop.prevent="close"
      @keydown.delete.stop @keydown.backspace.stop>
      <div v-if="type === 'datetime-local'" class="picker-actions picker-tabs">
        <button type="button" :aria-pressed="!clock" @click="clock = false">{{ t('picker.date') }}</button>
        <button type="button" :aria-pressed="clock" @click="clock = true">{{ t('picker.time') }}</button>
      </div>
      <TimeDrums v-if="clock" :minutes-only="minutesOnly" v-model="time" :seconds="seconds" />
      <CalendarGrid v-else v-model="day" :min="min?.slice(0,10)" :max="max?.slice(0,10)" />
      <div class="picker-actions">
        <div class="picker-actions-side">
          <button v-if="type !== 'time'" type="button" data-action="picker-today" :disabled="!todayAllowed" @click="pickToday">{{ t('picker.today') }}</button>
          <button v-if="clearable && allowClear" type="button" data-action="picker-clear" :disabled="!modelValue" @click="commit('')">{{ t('picker.clear') }}</button>
        </div>
        <div class="picker-actions-side">
          <button type="button" data-action="picker-cancel" @click="close">{{ t('common.cancel') }}</button>
          <button type="button" data-action="picker-ok" :disabled="!valid" @click="commit(value)">{{ t('common.ok') }}</button>
        </div>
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
// An empty draft is never committable: an empty date/time anchor would be
// dropped downstream without telling the user. Clear goes through its own button.
const valid = computed(() => (props.minutesOnly || !!day.value || props.type === 'time')
  && !!value.value
  && (!props.min || value.value >= props.min) && (!props.max || value.value <= props.max))
// date editors are stored as non-empty YYYY-MM-DD anchors, so they cannot be cleared.
const allowClear = computed(() => props.type !== 'date')

/** Today in LOCAL civil date — the picker's calendar works in local dates. */
function todayStr(): string {
  const d = new Date()
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}-${String(d.getDate()).padStart(2, '0')}`
}
// Hidden on time-only editors, and disabled when today is outside min/max
// (a schedule picker that only accepts future times cannot pick today).
const todayAllowed = computed(() => {
  const today = todayStr()
  return (!props.min || today >= props.min.slice(0, 10)) && (!props.max || today <= props.max.slice(0, 10))
})
function pickToday() {
  day.value = todayStr()
  clock.value = false
}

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
  if (panel.value?.contains(e.target as Node) || e.target === field.value) return
  // 点别处 = 「确定」，不是「取消」：用户选了日子再去点「保存」或下一个字段，
  // 不能把刚选的值悄悄丢掉（待办里就出现过「选了截止日期、保存后还是旧的」）。
  // 空草稿没得可交（valid=false），直接关掉；要放弃就用弹层里的「取消」。
  if (valid.value) commit(value.value)
  else close()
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
// Keep Tab inside the dialog. Cells with tabindex="-1" are reachable too, so a
// Tab that would leave the panel wraps to the first/last item instead of
// escaping to the page behind it.
function tab(e: KeyboardEvent) {
  const items = Array.from(panel.value!.querySelectorAll<HTMLElement>('button:not(:disabled), input:not(:disabled), [role="listbox"], [tabindex="0"]'))
    .filter(el => el.tabIndex >= 0)
  if (!items.length) return
  const first = items[0]
  const last = items[items.length - 1]
  const active = document.activeElement as HTMLElement | null
  const outside = !active || !panel.value!.contains(active)
  const atEdge = e.shiftKey ? active === first || outside : active === last || outside
  if (atEdge) {
    e.preventDefault()
    ;(e.shiftKey ? last : first).focus()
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
  /* 不给字号就会继承页面的基础字号（15dp），比周围所有表单控件都大一圈。
     默认按全站默认控件字号 md（13dp），个别要更小/更大的调用方自己覆盖。 */
  font-size: var(--font-size-md);
  font-family: inherit;
  line-height: var(--input-line-height);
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
.picker-tabs {
  gap: calc(2 * var(--unit));
  margin-bottom: calc(8 * var(--unit));
  padding: calc(2 * var(--unit));
  border-radius: calc(9 * var(--unit));
  background: color-mix(in srgb, var(--text-primary) 5%, transparent);
}
.picker-tabs button {
  flex: 1;
  padding: calc(5 * var(--unit)) calc(8 * var(--unit));
  border-radius: calc(7 * var(--unit));
  font-weight: 600;
}
.picker-tabs button[aria-pressed="true"] {
  color: var(--ux-ink);
}
.picker-actions-side {
  display: flex;
  gap: var(--space-1);
}
.picker-actions button {
  padding: calc(6 * var(--unit));
  font-size: var(--font-size-md);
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
