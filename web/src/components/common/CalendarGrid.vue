<!-- Lucian UX/UI Prompt #431 · MIT License (c) 2026 Seokwoooo · https://lucianlabs.dev/uxui-prompt/#431 -->
<template>
  <div class="u431">
    <div class="u431-hd">
      <!-- Year / month / day are three separately selectable segments (no
           typing the "-" separators). Changing year/month moves the grid;
           changing the day picks that day. -->
      <div ref="segRoot" class="u431-seg" role="group" :aria-label="t('picker.typeDate')">
        <input class="u431-part" data-part="year" type="text" inputmode="numeric" maxlength="4"
          autocomplete="off" :value="seg('year')" :placeholder="fmt[0]" :aria-label="t('picker.year')"
          :aria-invalid="invalidSeg === 'year'" @focus="selectSeg" @input="onSegInput('year', $event)"
          @keydown="onSegKey('year', $event)" @blur="clearSeg('year')" />
        <span class="u431-sep" aria-hidden="true">-</span>
        <input class="u431-part" data-part="month" type="text" inputmode="numeric" maxlength="2"
          autocomplete="off" :value="seg('month')" :placeholder="fmt[1]" :aria-label="t('picker.month')"
          :aria-invalid="invalidSeg === 'month'" @focus="selectSeg" @input="onSegInput('month', $event)"
          @keydown="onSegKey('month', $event)" @blur="clearSeg('month')" />
        <span class="u431-sep" aria-hidden="true">-</span>
        <input class="u431-part" data-part="day" type="text" inputmode="numeric" maxlength="2"
          autocomplete="off" :value="seg('day')" :placeholder="fmt[2]" :aria-label="t('picker.day')"
          :aria-invalid="invalidSeg === 'day'" @focus="selectSeg" @input="onSegInput('day', $event)"
          @keydown="onSegKey('day', $event)" @blur="clearSeg('day')" />
      </div>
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
const pad = (n: number) => String(n).padStart(2, '0')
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
function pick(day: string, moveFocus = true) {
  emit('update:modelValue', day)
  if (!window.matchMedia?.('(prefers-reduced-motion: reduce)').matches) {
    marker.value?.animate?.([{ filter: 'brightness(1.15)' }, { filter: 'none' }], { duration: 400 })
  }
  if (moveFocus) nextTick(() => grid.value?.querySelector<HTMLElement>(`[data-date="${day}"]`)?.focus({ preventScroll: true }))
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

// ── Year / month / day segments ────────────────────────────────────────────
const segRoot = ref<HTMLElement>()
const drafts = ref<Record<string, string>>({})
const invalidSeg = ref('')
const fmt = computed(() => t('picker.dateFormat').split('-'))
const viewYear = computed(() => month.value.slice(0, 4))
const viewMonth = computed(() => month.value.slice(5, 7))
const viewDay = computed(() => props.modelValue && props.modelValue.slice(0, 7) === month.value ? props.modelValue.slice(8, 10) : '')
function actual(key: string) {
  return key === 'year' ? viewYear.value : key === 'month' ? viewMonth.value : viewDay.value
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
const minMonth = () => (props.min || '0001-01-01').slice(0, 7)
const maxMonth = () => (props.max || '9999-12-31').slice(0, 7)
function monthLength(year: number, m: number) {
  return new Date(Date.UTC(year, m, 0)).getUTCDate()
}
// Move the grid to another month, carrying the selected day along (clamped to
// the month's length) so editing year or month keeps a coherent date.
function applyMonth(next: string): boolean {
  if (next < minMonth() || next > maxMonth()) return false
  if (next !== month.value) {
    slide.value = next > month.value ? 'is-l' : 'is-r'
    month.value = next
  }
  if (props.modelValue) {
    const dayNum = Math.min(Number(props.modelValue.slice(8, 10)) || 1,
      monthLength(Number(next.slice(0, 4)), Number(next.slice(5, 7))))
    const candidate = `${next}-${String(dayNum).padStart(2, '0')}`
    if (candidate !== props.modelValue && valid(candidate)) pick(candidate, false)
  }
  return true
}
function applyYear(n: number): boolean {
  if (n < 1 || n > 9999) return false
  return applyMonth(`${String(n).padStart(4, '0')}-${viewMonth.value}`)
}
function applyMonthNum(n: number): boolean {
  if (n < 1 || n > 12) return false
  return applyMonth(`${viewYear.value}-${String(n).padStart(2, '0')}`)
}
function applyDay(n: number): boolean {
  if (n < 1 || n > monthLength(Number(viewYear.value), Number(viewMonth.value))) return false
  const candidate = `${month.value}-${String(n).padStart(2, '0')}`
  if (!valid(candidate)) return false
  if (candidate !== props.modelValue) pick(candidate, false)
  return true
}
function onSegInput(key: string, e: Event) {
  const el = e.target as HTMLInputElement
  const raw = el.value.replace(/\D/g, '').slice(0, key === 'year' ? 4 : 2)
  drafts.value = { ...drafts.value, [key]: raw }
  invalidSeg.value = ''
  if (raw === '') return
  const n = Number(raw)
  if (key === 'year') {
    // A year is only meaningful once all four digits are in.
    if (raw.length < 4) return
    if (!applyYear(n)) invalidSeg.value = 'year'
  } else if (key === 'month') {
    if (!applyMonthNum(n)) invalidSeg.value = 'month'
  } else if (!applyDay(n)) {
    invalidSeg.value = 'day'
  }
  if (raw.length === 2) drafts.value = { ...drafts.value, [key]: pad(n) }
  if (raw.length === 2) {
    const inputs = segInputs()
    const i = inputs.findIndex(x => x.dataset.part === key)
    inputs[i + 1]?.focus()
  }
  else if (key === 'day' && n > 0) drafts.value = { ...drafts.value, [key]: pad(n) }
}
function onSegKey(key: string, e: KeyboardEvent) {
  if (e.key === 'ArrowUp' || e.key === 'ArrowDown') {
    e.preventDefault()
    e.stopPropagation()
    const delta = e.key === 'ArrowUp' ? 1 : -1
    clearSeg(key)
    if (key === 'year') applyYear(Number(viewYear.value) + delta)
    else if (key === 'month') applyMonthNum(((Number(viewMonth.value) - 1 + delta + 12) % 12) + 1)
    else {
      const len = monthLength(Number(viewYear.value), Number(viewMonth.value))
      const cur = viewDay.value ? Number(viewDay.value) : (delta > 0 ? 0 : 1)
      applyDay(((cur - 1 + delta + len) % len) + 1)
    }
  } else if (e.key === 'ArrowLeft' || e.key === 'ArrowRight') {
    e.preventDefault()
    e.stopPropagation()
    focusSibling(key, e.key === 'ArrowRight' ? 1 : -1)
  }
}
// The parent can move the selection outside the visible month ("今天" button,
// a grid click across a month, or our own month edit): follow it so the
// selected day is always on screen.
watch(() => props.modelValue, (v) => {
  invalidSeg.value = ''
  if (!v || v.slice(0, 7) === month.value) return
  slide.value = v > `${month.value}-31` ? 'is-l' : 'is-r'
  month.value = v.slice(0, 7)
})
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
.u431 {
  /* Same scale as the panel (DateTimeField); declared here too so the grid
     still sizes correctly when mounted on its own (component gallery). */
  --unit: min(var(--dp), calc((100vw - 32px) / 292), 1.25px);
}
.u431-hd {
  display: flex;
  align-items: center;
  height: calc(32 * var(--unit));
  padding: 0 calc(2 * var(--unit)) 0 calc(8 * var(--unit));
}
.u431-seg {
  flex: 1;
  min-width: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: calc(2 * var(--unit));
}
.u431-part {
  min-width: 0;
  box-sizing: border-box;
  padding: calc(3 * var(--unit)) calc(2 * var(--unit));
  border: 1px solid transparent;
  border-radius: calc(7 * var(--unit));
  background: none;
  color: var(--ux-ink);
  font: inherit;
  font-size: var(--font-size-lg);
  font-weight: 700;
  letter-spacing: calc(-0.3 * var(--dp));
  font-variant-numeric: tabular-nums;
  text-align: center;
  transition: border-color .15s, background-color .15s;
}
.u431-part[data-part="year"] { width: calc(54 * var(--unit)); }
.u431-part[data-part="month"],
.u431-part[data-part="day"] { width: calc(32 * var(--unit)); }
.u431-part::placeholder {
  color: var(--ux-ink-3);
  font-weight: 500;
}
.u431-part:hover {
  border-color: var(--ux-line);
}
.u431-part:focus {
  outline: none;
  border-color: var(--ux-accent);
  background: color-mix(in srgb, var(--text-primary) 4%, transparent);
}
.u431-part[aria-invalid="true"] {
  border-color: #e08a8a;
}
.u431-sep {
  color: var(--ux-ink-3);
  font-size: var(--font-size-lg);
  font-weight: 700;
  user-select: none;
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
  font-size: var(--font-size-xs);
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
  font-size: var(--font-size-md);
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
.u431 .u431-d:focus-visible,.u431 .u431-nav:focus-visible,.u431 .u431-part:focus-visible {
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
