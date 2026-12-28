<!-- Lucian UX/UI Prompt #362 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#362 -->
<template>
  <div class="u362">
    <div class="u362-hd">
      <!-- Hour / minute / second are three separately selectable segments (no
           typing the ":" separators). They mirror the drums' selection. -->
      <div ref="segRoot" class="u362-seg" role="group" :aria-label="t('picker.typeTime', { format })">
        <template v-if="minutesOnly">
          <input class="u362-part" data-part="minute" type="text" inputmode="numeric" maxlength="2"
            autocomplete="off" :value="seg('minute')" :aria-label="t('picker.minute')"
            :aria-invalid="invalidSeg === 'minute'" @focus="selectSeg" @input="onSegInput('minute', $event)"
            @keydown="onSegKey('minute', $event)" @blur="clearSeg('minute')" />
        </template>
        <template v-else>
          <input class="u362-part" data-part="hour" type="text" inputmode="numeric" maxlength="2"
            autocomplete="off" :value="seg('hour')" :aria-label="t('picker.hour')"
            :aria-invalid="invalidSeg === 'hour'" @focus="selectSeg" @input="onSegInput('hour', $event)"
            @keydown="onSegKey('hour', $event)" @blur="clearSeg('hour')" />
          <span class="u362-sep" aria-hidden="true">:</span>
          <input class="u362-part" data-part="minute" type="text" inputmode="numeric" maxlength="2"
            autocomplete="off" :value="seg('minute')" :aria-label="t('picker.minute')"
            :aria-invalid="invalidSeg === 'minute'" @focus="selectSeg" @input="onSegInput('minute', $event)"
            @keydown="onSegKey('minute', $event)" @blur="clearSeg('minute')" />
          <template v-if="seconds">
            <span class="u362-sep" aria-hidden="true">:</span>
            <input class="u362-part" data-part="second" type="text" inputmode="numeric" maxlength="2"
              autocomplete="off" :value="seg('second')" :aria-label="t('picker.second')"
              :aria-invalid="invalidSeg === 'second'" @focus="selectSeg" @input="onSegInput('second', $event)"
              @keydown="onSegKey('second', $event)" @blur="clearSeg('second')" />
          </template>
        </template>
      </div>
    </div>
    <div class="u362-pk">
      <span class="u362-band" aria-hidden="true" />
      <div v-for="(column, i) in columns" :key="column.name" ref="drums" class="u362-col"
        :class="{ ap: column.name === 'period' }" tabindex="0" role="listbox"
        :aria-label="t(`picker.${column.name}`)" :aria-activedescendant="`${id}-${i}-${selected[i]}`"
        @wheel="wheel($event, i)" @pointerdown="targets[i] = undefined" @scroll.passive="scroll(i)" @scrollend="settle(i)"
        @keydown="key($event, i)">
        <ul role="presentation">
          <li v-for="(value, j) in column.values" :id="`${id}-${i}-${j}`" :key="j" role="option"
            :aria-selected="selected[i] === j" @click="go(i, j)"><span>{{ value }}</span></li>
        </ul>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ modelValue: string; seconds?: boolean; minutesOnly?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [time: string] }>()
const { t } = useI18n()
const id = useId()
const drums = ref<HTMLElement[]>([])
const segRoot = ref<HTMLElement>()
const pad = (n: number) => String(n).padStart(2, '0')
const units = Array.from({ length: 60 }, (_, i) => pad(i))
const columns = computed(() => props.minutesOnly ? [{ name: 'minute', values: units }] : [
  { name: 'period', values: [t('picker.am'), t('picker.pm')] },
  { name: 'hour', values: Array.from({ length: 12 }, (_, i) => String(i + 1)) },
  { name: 'minute', values: units },
  ...(props.seconds ? [{ name: 'second', values: units }] : []),
])
const format = computed(() => props.minutesOnly ? 'mm' : props.seconds ? 'HH:mm:ss' : 'HH:mm')
const [hour, minute, second = 0] = props.modelValue.split(':').map(Number)
const selected = ref(props.minutesOnly ? [minute] : [Number(hour >= 12), (hour + 11) % 12, minute, second])
const hour24 = computed(() => {
  if (props.minutesOnly) return 0
  const [period, h] = selected.value
  return period * 12 + (h + 1) % 12
})
const minuteVal = computed(() => props.minutesOnly ? selected.value[0] : selected.value[2])
const secondVal = computed(() => props.seconds ? selected.value[3] : 0)
const drafts = ref<Record<string, string>>({})
const invalidSeg = ref('')
const LIMIT: Record<string, number> = { hour: 23, minute: 59, second: 59 }
function actual(key: string) {
  return key === 'hour' ? pad(hour24.value) : key === 'minute' ? pad(minuteVal.value) : pad(secondVal.value)
}
function seg(key: string) {
  return drafts.value[key] ?? actual(key)
}
function clearSeg(key: string) {
  delete drafts.value[key]
  if (invalidSeg.value === key) invalidSeg.value = ''
}
function selectSeg(e: FocusEvent) {
  (e.target as HTMLInputElement).select()
}
function segInputs() {
  return Array.from(segRoot.value?.querySelectorAll<HTMLInputElement>('[data-part]') ?? [])
}
function focusSibling(key: string, dir: number) {
  const inputs = segInputs()
  const i = inputs.findIndex(el => el.dataset.part === key)
  const next = inputs[i + dir]
  if (next) { next.focus(); next.select() }
}
function setHour(h24: number) {
  const m = props.minutesOnly ? 0 : selected.value[2]
  const s = selected.value[3] ?? 0
  const period = h24 >= 12 ? 1 : 0
  const idx = h24 % 12 === 0 ? 11 : (h24 % 12) - 1
  selected.value = [period, idx, m, s]
}
function setMinute(m: number) {
  if (props.minutesOnly) { selected.value = [m]; return }
  selected.value = [selected.value[0], selected.value[1], m, selected.value[3] ?? 0]
}
function setSecond(s: number) {
  selected.value = [selected.value[0], selected.value[1], selected.value[2], s]
}
function currentTime() {
  if (props.minutesOnly) return `00:${pad(selected.value[0])}`
  const [period, h, m, s] = selected.value
  return [period * 12 + (h + 1) % 12, m, ...(props.seconds ? [s] : [])].map(pad).join(':')
}
function applySeg(key: string, n: number) {
  if (key === 'hour') setHour(n)
  else if (key === 'minute') setMinute(n)
  else setSecond(n)
  nextTick(align)
  emit('update:modelValue', currentTime())
}
function onSegInput(key: string, e: Event) {
  const el = e.target as HTMLInputElement
  const raw = el.value.replace(/\D/g, '').slice(0, 2)
  drafts.value = { ...drafts.value, [key]: raw }
  invalidSeg.value = ''
  if (raw === '') return
  const n = Number(raw)
  if (n > LIMIT[key]) { invalidSeg.value = key; return }
  applySeg(key, n)
  // Two digits typed: move on to the next segment (typing "21" flows into
  // minutes without having to reach for the mouse). A complete value settles
  // back to its padded form ("7" -> "07").
  if (raw.length === 2) {
    drafts.value = { ...drafts.value, [key]: pad(n) }
    const inputs = segInputs()
    const i = inputs.findIndex(x => x.dataset.part === key)
    inputs[i + 1]?.focus()
  }
}
function onSegKey(key: string, e: KeyboardEvent) {
  if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
    e.preventDefault()
    e.stopPropagation()
    const delta = e.key === 'ArrowUp' ? 1 : -1
    const max = LIMIT[key]
    const cur = key === 'hour' ? hour24.value : key === 'minute' ? minuteVal.value : secondVal.value
    clearSeg(key)
    applySeg(key, (cur + delta + max + 1) % (max + 1))
  } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    e.preventDefault()
    e.stopPropagation()
    focusSibling(key, e.key === 'ArrowRight' ? 1 : -1)
  }
}
const frames: number[] = []
const timers: number[] = []
const targets: (number | undefined)[] = []
let observer: ResizeObserver | undefined

function update(i: number, j: number) {
  j = Math.max(0, Math.min(j, columns.value[i].values.length - 1))
  if (selected.value[i] === j) return
  selected.value[i] = j
  emit('update:modelValue', currentTime())
}
// Measure the untransformed row: --dp can be fractional and can change while open.
function height(el: HTMLElement) {
  return el.querySelector('li')!.getBoundingClientRect().height || 36
}
function go(i: number, index: number) {
  const el = drums.value[i]
  const j = Math.max(0, Math.min(index, columns.value[i].values.length - 1))
  // Advance from the requested value, not an intermediate frame of a smooth scroll.
  clearTimeout(timers[i])
  targets[i] = j
  update(i, j)
  el.scrollTo?.({ top: j * height(el), behavior: window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ? 'instant' : 'smooth' })
}
function wheel(e: WheelEvent, i: number) {
  if (!e.deltaY || e.ctrlKey) return
  e.preventDefault()
  e.stopPropagation()
  go(i, selected.value[i] + Math.sign(e.deltaY))
}
function key(e: KeyboardEvent, i: number) {
  if (e.key !== 'ArrowUp' && e.key !== 'ArrowDown') return
  e.preventDefault()
  e.stopPropagation()
  go(i, selected.value[i] + (e.key === 'ArrowDown' ? 1 : -1))
}
function bend(el: HTMLElement) {
  const middle = el.scrollTop / height(el)
  el.querySelectorAll('li span').forEach((item, j) => {
    const d = j - middle
    const angle = Math.max(-80, Math.min(80, d * 22))
    const style = (item as HTMLElement).style
    style.transform = `rotateX(${-angle}deg) translateZ(${-Math.abs(d) * 4}px)`
    style.opacity = String(Math.max(0.15, 1 - Math.abs(d) * 0.28))
  })
}
// Scroll frames only bend the wheel visually. The value follows once the wheel
// has come to rest (scrollend, or 120ms without another scroll), so a touch
// flick across several rows never emits the rows it passes through.
function scroll(i: number) {
  const el = drums.value[i]
  if (!frames[i]) frames[i] = requestAnimationFrame(() => {
    frames[i] = 0
    bend(el)
  })
  clearTimeout(timers[i])
  timers[i] = window.setTimeout(() => settle(i), 120)
}
function settle(i: number) {
  if (targets[i] != null) return
  clearTimeout(timers[i])
  targets[i] = undefined
  const el = drums.value[i]
  update(i, Math.round(el.scrollTop / height(el)))
}
function align() {
  drums.value.forEach((el, i) => {
    el.scrollTop = selected.value[i] * height(el)
    bend(el)
  })
}
onMounted(() => {
  align()
  drums.value[0]?.focus({ preventScroll: true })
  if (typeof ResizeObserver !== 'undefined') {
    observer = new ResizeObserver(align)
    observer.observe(drums.value[0])
  }
})
onBeforeUnmount(() => {
  observer?.disconnect()
  frames.forEach(n => cancelAnimationFrame(n))
  timers.forEach(n => clearTimeout(n))
})
</script>

<style scoped>
.u362 {
  /* Same scale as the panel (DateTimeField); declared here too so the drums
     still size correctly when mounted on its own (component gallery). */
  --unit: min(var(--dp), calc((100vw - 32px) / 292), 1.25px);
}
.u362-hd {
  display: flex;
  align-items: center;
  margin-bottom: calc(4 * var(--unit));
}
.u362-seg {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: calc(2 * var(--unit));
}
.u362-part {
  width: calc(34 * var(--unit));
  min-width: 0;
  box-sizing: border-box;
  padding: calc(3 * var(--unit)) calc(2 * var(--unit));
  border: 1px solid transparent;
  border-radius: calc(7 * var(--unit));
  background: none;
  color: var(--ux-ink);
  font: inherit;
  font-size: var(--font-size-lg);
  font-weight: 850;
  letter-spacing: calc(-0.4 * var(--dp));
  font-variant-numeric: tabular-nums;
  text-align: center;
  transition: border-color .15s, background-color .15s;
}
.u362-part::placeholder {
  color: var(--ux-ink-3);
  font-weight: 500;
}
.u362-part:hover {
  border-color: var(--ux-line);
}
.u362-part:focus {
  outline: none;
  border-color: var(--ux-accent);
  background: color-mix(in srgb, var(--text-primary) 4%, transparent);
}
.u362-part[aria-invalid="true"] {
  border-color: #e08a8a;
}
.u362-sep {
  color: var(--ux-ink-3);
  font-size: var(--font-size-lg);
  font-weight: 850;
  user-select: none;
}
.u362-pk {
  position: relative;
  display: flex;
  justify-content: center;
  gap: calc(4 * var(--unit));
  margin-top: 0;
  height: calc(216 * var(--unit));
  -webkit-mask-image: linear-gradient(transparent,#000 30%,#000 70%,transparent);
  mask-image: linear-gradient(transparent,#000 30%,#000 70%,transparent);
}
.u362-band {
  position: absolute;
  left: 0;
  right: 0;
  top: calc(90 * var(--unit));
  height: calc(36 * var(--unit));
  border-radius: calc(12 * var(--unit));
  background: var(--ux-surface-2);
  box-shadow: inset 0 0 0 calc(1 * var(--unit)) var(--ux-line);
}
.u362-col {
  position: relative;
  width: calc(76 * var(--unit));
  min-width: 0;
  height: calc(216 * var(--unit));
  overflow-y: auto;
  overscroll-behavior: contain;
  scroll-snap-type: y mandatory;
  scrollbar-width: none;
  outline: none;
  border-radius: calc(12 * var(--unit));
}
.u362-col::-webkit-scrollbar {
  display: none;
}
.u362-col:focus-visible {
  box-shadow: inset 0 0 0 calc(2 * var(--unit)) var(--ux-accent);
}
.u362-col ul {
  margin: 0;
  padding: calc(90 * var(--unit)) 0;
  list-style: none;
  user-select: none;
}
.u362-col li {
  height: calc(36 * var(--unit));
  display: flex;
  align-items: center;
  justify-content: center;
  scroll-snap-align: center;
  font-size: var(--font-size-md);
  font-weight: 750;
  color: var(--ux-ink);
  font-variant-numeric: tabular-nums;
  perspective: calc(300 * var(--unit));
  cursor: pointer;
  backface-visibility: hidden;
}
.u362-col.ap li {
  font-size: var(--font-size-sm);
}
.u362-col li span {
  pointer-events: none;
}
</style>
