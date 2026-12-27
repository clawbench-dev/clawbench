<!-- Lucian UX/UI Prompt #431 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#431 -->
<template>
  <div class="u431">
    <div class="u431-hd">
      <b :aria-label="monthLabel">{{ monthLabel }}</b>
      <input ref="typed" v-model="typedValue" type="text" class="u431-type" inputmode="numeric"
        autocomplete="off" :placeholder="t('picker.dateFormat')" :aria-label="t('picker.typeDate')"
        :aria-invalid="typedInvalid" @keydown.enter.stop.prevent="commitTyped" @keydown.esc.stop.prevent="typedValue = ''; typedInvalid = false"
        @input="typedInvalid = false" />
      <button v-for="dir in [-1, 1]" :key="dir" type="button" class="u431-nav"
        :aria-label="t(dir < 0 ? 'picker.previous' : 'picker.next')" :disabled="!canMove(dir)" @click="shift(dir)">
        <svg viewBox="0 0 24 24" aria-hidden="true"><path :d="dir < 0 ? 'm14.5 6-6 6 6 6' : 'm9.5 6 6 6-6 6'" /></svg>
      </button>
    </div>
    <div class="u431-wk" aria-hidden="true"><span v-for="(name,i) in week" :key="i">{{ name }}</span></div>
    <div class="u431-gw">
      <i ref="marker" class="u431-sel" aria-hidden="true" :style="selection" />
      <div :key="month" ref="grid" class="u431-g" :class="slide" role="grid" :aria-label="monthLabel" @keydown="navigate">
        <template v-for="(day, i) in days" :key="i">
          <button v-if="day" type="button" role="gridcell" class="u431-d" :data-date="day" :disabled="!valid(day)"
            :aria-selected="day === modelValue" :aria-current="day === today ? 'date' : undefined"
            :aria-label="dayLabel(day)" :tabindex="day === focusDay ? 0 : -1" @click="pick(day)">{{ Number(day.slice(-2)) }}</button>
          <span v-else role="gridcell" />
        </template>
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, nextTick, onMounted, onBeforeUnmount, ref, watch } from 'vue'
import { readableTextOn } from '@/utils/tagColor'
import { useI18n } from 'vue-i18n'

const props = defineProps<{ modelValue: string; min?: string; max?: string }>()
const emit = defineEmits<{ 'update:modelValue': [day: string] }>()
const { t, locale } = useI18n()
const now = new Date()
const today = new Date(now.getTime() - now.getTimezoneOffset() * 60000).toISOString().slice(0, 10)
// Use UTC only for calendar arithmetic. The strings remain local civil dates.
const month = ref((props.modelValue || props.min || today).slice(0, 7))
const first = computed(() => new Date(`${month.value}-01T00:00:00Z`))
const format = (date: Date, options: Intl.DateTimeFormatOptions) =>
  date.toLocaleDateString(locale.value, { ...options, timeZone: 'UTC' })
const monthLabel = computed(() => format(first.value, { month: 'long', year: 'numeric' }))
const week = computed(() => Array.from({ length: 7 }, (_, i) =>
  format(new Date(Date.UTC(2023, 0, i + 1)), { weekday: 'narrow' })))
const grid = ref<HTMLElement>()
const marker = ref<HTMLElement>()
const slide = ref('')
const iso = (d: Date) => d.toISOString().slice(0, 10)
const valid = (d: string) => d >= (props.min || '0001-01-01') && d <= (props.max || '9999-12-31')
const days = computed(() => Array.from({ length: 42 }, (_, i) => {
  const d = new Date(first.value)
  d.setUTCDate(1 + i - d.getUTCDay())
  return d.getUTCMonth() === first.value.getUTCMonth() ? iso(d) : ''
}))
const focusDay = computed(() => {
  const candidates = [props.modelValue, today, props.min, props.max, days.value.find(Boolean)]
  return candidates.find((d): d is string => !!d && days.value.includes(d) && valid(d)) || days.value.find(valid)
})
const dayLabel = (day: string) => format(new Date(`${day}T00:00:00Z`), { day: 'numeric', month: 'long', year: 'numeric', weekday: 'long' })
// An empty selection collapses the marker; never let -1 leak as a grid cell.
const selection = computed(() => {
  const i = props.modelValue ? days.value.indexOf(props.modelValue) : -1
  return i < 0
    ? { '--col': 0, '--row': 0, '--ss': 0 }
    : { '--col': i % 7, '--row': Math.floor(i / 7), '--ss': 1 }
})
function canMove(dir: number) {
  return dir < 0 ? month.value > (props.min || '0001-01').slice(0, 7) : month.value < (props.max || '9999-12').slice(0, 7)
}
function shift(dir: number) {
  const d = new Date(first.value)
  d.setUTCMonth(d.getUTCMonth() + dir)
  slide.value = dir > 0 ? 'is-l' : 'is-r'
  month.value = iso(d).slice(0, 7)
}
// Resolve the cell by date rather than by index: after a month change the grid
// is re-rendered for the new month and the old index points at the wrong row.
function pick(day: string) {
  emit('update:modelValue', day)
  if (!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
    marker.value?.animate?.([{ filter: 'brightness(1.15)' }, { filter: 'none' }], { duration: 400 })
  }
  nextTick(() => grid.value?.querySelector<HTMLElement>(`[data-date="${day}"]`)?.focus({ preventScroll: true }))
}
const clamp = (d: Date) => {
  const lo = new Date(`${(props.min || '0001-01-01').slice(0, 10)}T00:00:00Z`)
  const hi = new Date(`${(props.max || '9999-12-31').slice(0, 10)}T00:00:00Z`)
  return d < lo ? lo : d > hi ? hi : d
}
function navigate(e: KeyboardEvent) {
  const key = (e.target as HTMLElement).dataset.date
  if (!key) return
  const d = new Date(`${key}T00:00:00Z`)
  const delta = { ArrowRight: 1, ArrowLeft: -1, ArrowDown: 7, ArrowUp: -7 }[e.key]
  if (delta) d.setUTCDate(d.getUTCDate() + delta)
  else if (e.key === 'PageDown' || e.key === 'PageUp') {
    const n = (e.key === 'PageDown' ? 1 : -1) * (e.shiftKey ? 12 : 1)
    const end = new Date(d)
    end.setUTCMonth(d.getUTCMonth() + n + 1, 0)
    d.setUTCMonth(d.getUTCMonth() + n, Math.min(d.getUTCDate(), end.getUTCDate()))
  } else return
  e.preventDefault()
  e.stopPropagation()
  // Crossing min/max stops on the bound (the last enabled cell) instead of
  // silently swallowing the key.
  // clamp() also bounds the year, so an arrow past 9999 lands on the upper bound.
  const next = iso(clamp(d))
  if (!next.startsWith(month.value)) {
    slide.value = next > key ? 'is-l' : 'is-r'
    month.value = next.slice(0, 7)
  }
  pick(next)
}
const typed = ref<HTMLInputElement>()
const typedValue = ref('')
const typedInvalid = ref(false)
/**
 * Type a date instead of paging month by month: the calendar has no year
 * jump, so reaching a far-off day meant a dozen clicks. Accepts
 * YYYY-MM-DD / YYYY/M/D / YYYY.M.D, rejects impossible dates (2026-02-31)
 * and anything outside min/max. Only the day is picked; the grid follows.
 */
function parseTyped(raw: string): string {
  const m = /^(\d{4})[-/.](\d{1,2})[-/.](\d{1,2})$/.exec(raw.trim())
  if (!m) return ''
  const isoDay = `${m[1]}-${m[2].padStart(2, '0')}-${m[3].padStart(2, '0')}`
  const d = new Date(`${isoDay}T00:00:00Z`)
  if (Number.isNaN(d.getTime()) || iso(d) !== isoDay) return ''
  return valid(isoDay) ? isoDay : ''
}
// The parent can move the selection outside the visible month ("今天" button,
// a typed date): follow it so the selected day is always on screen. A click on
// a cell is already in the visible month, so this is a no-op there.
watch(() => props.modelValue, (v) => {
  if (!v || v.slice(0, 7) === month.value) return
  slide.value = v > `${month.value}-31` ? 'is-l' : 'is-r'
  month.value = v.slice(0, 7)
})

function commitTyped() {
  const day = parseTyped(typedValue.value)
  if (!day) {
    typedInvalid.value = true
    return
  }
  typedInvalid.value = false
  typedValue.value = day
  if (!day.startsWith(month.value)) {
    slide.value = day > (modelValueOrToday()) ? 'is-l' : 'is-r'
    month.value = day.slice(0, 7)
  }
  pick(day)
}
const modelValueOrToday = () => props.modelValue || today
// An accent can be light even on a light theme. Choose the foreground per palette.
function contrast() {
  const el = marker.value?.parentElement
  if (!el) return
  const accent = getComputedStyle(el).getPropertyValue('--accent-color').trim()
  if (/^#[a-f0-9]{6}$/i.test(accent)) el.style.setProperty('--ux-accent-ink', readableTextOn(accent))
}
const observer = new MutationObserver(contrast)
onMounted(() => {
  contrast()
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme'] })
  grid.value?.querySelector<HTMLElement>('[tabindex="0"]')?.focus({ preventScroll: true })
})
onBeforeUnmount(() => observer.disconnect())
</script>

<style scoped>
.u431-hd {
  display: flex;
  align-items: center;
  height: calc(32 * var(--unit));
  padding: 0 calc(2 * var(--unit)) 0 calc(8 * var(--unit));
}
.u431-hd b {
  flex: 1;
  font-size: calc(15 * var(--unit));
  font-weight: 700;
  letter-spacing: -.02em;
  font-variant-numeric: tabular-nums;
}
.u431-type {
  flex: 0 0 calc(96 * var(--unit));
  width: calc(96 * var(--unit));
  min-width: 0;
  box-sizing: border-box;
  margin-right: calc(2 * var(--unit));
  padding: calc(3 * var(--unit)) calc(6 * var(--unit));
  border: 1px solid var(--ux-line);
  border-radius: calc(7 * var(--unit));
  background: none;
  color: var(--ux-ink);
  font: inherit;
  font-size: calc(12 * var(--unit));
  font-variant-numeric: tabular-nums;
}
.u431-type::placeholder {
  color: var(--ux-ink-3);
}
.u431-type:focus {
  outline: none;
  border-color: var(--ux-accent);
}
.u431-type[aria-invalid="true"] {
  border-color: #e08a8a;
}
.u431-nav {
  width: calc(30 * var(--unit));  height: calc(30 * var(--unit));
  padding: 0;
  border: 0;
  border-radius: calc(9 * var(--unit));
  display: grid;
  place-items: center;
  background: none;
  color: var(--ux-ink-2);
  transform: scale(var(--k,1));
  transition: background-color .15s,color .15s,opacity .15s,transform .4s cubic-bezier(.34,1.7,.5,1);
}
.u431-nav:hover:not(:disabled) {
  background: var(--ux-surface-2);
  color: var(--ux-ink);
}
.u431-nav:active:not(:disabled) {
  --k: .86;
  transition: transform .1s var(--ux-ease);
}
.u431-nav:disabled {
  opacity: .25;
  cursor: default;
}
.u431-nav svg {
  width: calc(16 * var(--unit));
  height: calc(16 * var(--unit));
  fill: none;
  stroke: currentColor;
  stroke-width: 2.2;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.u431-wk,.u431-g {
  display: grid;
  grid-template-columns: repeat(7,1fr);
}
.u431-wk {
  margin-top: calc(4 * var(--unit));
}
.u431-wk span {
  height: calc(24 * var(--unit));
  display: grid;
  place-items: center;
  font-size: calc(11 * var(--unit));
  font-weight: 600;
  color: var(--ux-ink-3);
}
.u431-gw {
  position: relative;
  overflow: hidden;
  container-type: inline-size;
}
.u431-g {
  position: relative;
  grid-template-rows: repeat(6,calc(32 * var(--unit)));
}
.u431-g.is-l {
  animation: u431-l .42s cubic-bezier(.25,1,.4,1);
}
.u431-g.is-r {
  animation: u431-r .42s cubic-bezier(.25,1,.4,1);
}
@keyframes u431-l{from {
  opacity: 0;
  transform: translateX(calc(44 * var(--unit)));
}}
@keyframes u431-r{from {
  opacity: 0;
  transform: translateX(calc(-44 * var(--unit)));
}}
.u431-sel {
  position: absolute;
  left: 0;
  top: 0;
  width: calc(32 * var(--unit));
  height: calc(32 * var(--unit));
  border-radius: 50%;
  background: var(--ux-accent);
  box-shadow: 0 calc(6 * var(--unit)) calc(14 * var(--unit)) calc(-6 * var(--unit)) var(--ux-accent);
  transform: translate(calc((var(--col) + .5) * 100cqw / 7 - 50%),calc(var(--row) * 100%)) scale(var(--ss,0));
  transition: transform .5s cubic-bezier(.3,1.45,.5,1);
  pointer-events: none;
}

.u431-d {
  position: relative;
  z-index: 1;
  justify-self: center;
  width: calc(32 * var(--unit));
  height: calc(32 * var(--unit));
  padding: 0;
  border: 0;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: none;
  font-size: calc(13 * var(--unit));
  font-weight: 500;
  font-variant-numeric: tabular-nums;
  color: var(--ux-ink);
  transition: color .2s var(--ux-ease),background-color .15s;
}
.u431-d:hover:not(:disabled):not([aria-selected="true"]) {
  background: color-mix(in srgb,var(--ux-ink) 7%,transparent);
}
.u431-d:disabled {
  color: var(--ux-ink-3);
  opacity: .5;
  cursor: default;
}
.u431-d[aria-selected="true"] {
  color: var(--ux-accent-ink);
  font-weight: 700;
  transition: color .2s var(--ux-ease) .12s;
}
.u431-d[aria-current="date"] {
  font-weight: 700;
  color: var(--ux-ink);
}
.u431-d[aria-current="date"]::after {
  content: "";
  position: absolute;
  left: 50%;
  bottom: calc(3 * var(--unit));
  width: calc(4 * var(--unit));
  height: calc(4 * var(--unit));
  margin-left: calc(-2 * var(--unit));
  border-radius: 50%;
  background: var(--ux-accent);
}
.u431-d[aria-current="date"][aria-selected="true"] {
  color: var(--ux-accent-ink);
}
.u431-d[aria-current="date"][aria-selected="true"]::after {
  background: currentColor;
}
.u431 .u431-d:focus-visible,.u431 .u431-nav:focus-visible {
  outline: calc(2 * var(--unit)) solid var(--ux-accent);
  outline-offset: calc(-2 * var(--unit));
}
.u431 button {
  cursor: pointer;
}
@media(prefers-reduced-motion:reduce){.u431 * {
  animation: none!important;
  transition: none!important;
}}
</style>
