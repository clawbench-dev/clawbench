<!-- Lucian UX/UI Prompt #362 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#362 -->
<template>
  <div class="u362">
    <p class="u362-al" :aria-label="minutesOnly ? modelValue.slice(3, 5) : modelValue">{{ minutesOnly ? modelValue.slice(3, 5) : modelValue }}</p>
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
import { computed, onBeforeUnmount, onMounted, ref, useId } from 'vue'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ modelValue: string; seconds?: boolean; minutesOnly?: boolean }>()
const emit = defineEmits<{ 'update:modelValue': [time: string] }>()
const { t } = useI18n()
const id = useId()
const drums = ref<HTMLElement[]>([])
const pad = (n: number) => String(n).padStart(2, '0')
const units = Array.from({ length: 60 }, (_, i) => pad(i))
const columns = computed(() => props.minutesOnly ? [{ name: 'minute', values: units }] : [
  { name: 'period', values: [t('picker.am'), t('picker.pm')] },
  { name: 'hour', values: Array.from({ length: 12 }, (_, i) => String(i + 1)) },
  { name: 'minute', values: units },
  ...(props.seconds ? [{ name: 'second', values: units }] : []),
])
const [hour, minute, second = 0] = props.modelValue.split(':').map(Number)
const selected = ref(props.minutesOnly ? [minute] : [Number(hour >= 12), (hour + 11) % 12, minute, second])
const frames: number[] = []
const timers: number[] = []
const targets: (number | undefined)[] = []
let observer: ResizeObserver | undefined

function update(i: number, j: number) {
  j = Math.max(0, Math.min(j, columns.value[i].values.length - 1))
  if (selected.value[i] === j) return
  selected.value[i] = j
  if (props.minutesOnly) return emit('update:modelValue', `00:${pad(j)}`)
  const [period, h, m, s] = selected.value
  emit('update:modelValue', [period * 12 + (h + 1) % 12, m, ...(props.seconds ? [s] : [])].map(pad).join(':'))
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
.u362-al {
  margin: 0;
  font-size: calc(20 * var(--unit));
  font-weight: 850;
  letter-spacing: -.03em;
  font-variant-numeric: tabular-nums;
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
  font-size: calc(22 * var(--unit));
  font-weight: 750;
  color: var(--ux-ink);
  font-variant-numeric: tabular-nums;
  perspective: calc(300 * var(--unit));
  cursor: pointer;
  backface-visibility: hidden;
}
.u362-col.ap li {
  font-size: calc(17 * var(--unit));
}
.u362-col li span {
  pointer-events: none;
}
</style>
