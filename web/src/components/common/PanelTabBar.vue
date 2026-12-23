<template>
  <div class="panel-tab-bar" :class="{ 'panel-tab-bar--embedded': embedded }" role="tablist">
    <!-- Section glyph (the same circular badge every panel header uses). -->
    <span v-if="$slots.icon" class="panel-header-icon" aria-hidden="true">
      <slot name="icon" />
    </span>

    <!-- Horizontally scrollable strip. A narrow panel scrolls the labels
         sideways instead of squeezing them or letting the row overflow its
         box (which painted the last tab over the refresh button and under the
         panel's window controls). Touch pans natively; a mouse drags and the
         wheel scrolls sideways, because the scrollbar is hidden — it would be
         taller than the 36px row. -->
    <div
      ref="listRef"
      class="panel-tab-list"
      :class="{ 'is-overflowing': overflowing }"
      @wheel="onHorizontalWheel"
    >
      <button
        v-for="tab in tabs"
        :key="tab.key"
        type="button"
        role="tab"
        class="panel-tab"
        :class="{ active: modelValue === tab.key }"
        :aria-selected="modelValue === tab.key"
        :data-tab="tab.key"
        :disabled="tab.disabled"
        v-bind="tab.attrs || {}"
        @click="select(tab.key)"
      >
        <component :is="tab.icon" v-if="tab.icon" :size="tab.iconSize || 13" />
        <span class="panel-tab-label">{{ tab.label }}</span>
        <span v-if="tab.count != null" class="count-badge panel-tab-count">{{ tab.count }}</span>
        <slot name="tab-extra" :tab="tab" />
      </button>
    </div>

    <!-- Trailing row actions (e.g. the stats panel's refresh button). -->
    <div v-if="$slots.actions" class="panel-tab-actions">
      <slot name="actions" />
    </div>
  </div>
</template>

<script setup lang="ts">
import { ref, watch, onMounted, onBeforeUnmount, nextTick } from 'vue'
import type { Component } from 'vue'
import { attachDragScroll, canDragScroll } from '@/utils/dragScroll'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'

/**
 * PanelTabBar — 左栏面板的页签条（全站唯一一份样式）。
 *
 * Shape: connected rectangular tabs inside a panel-header row — a
 * natural-width label row, a tinted background plus a bottom accent line on
 * the active tab, a little air above the tab and rounded top corners only (the
 * bottom stays flush with the bar's accent line). One implementation shared by
 * the stats panel, forge, git management, port mapping and the file overlay's
 * empty state — they used to each carry a copy of these rules and drift apart.
 *
 * Every tab carries an optional glyph, a label and an optional count badge
 * (the shared `.count-badge`). `tab-extra` lets a host append bespoke content
 * inside the tab (a recording dot, a second badge).
 */
interface PanelTab {
  key: string
  label: string
  icon?: Component
  iconSize?: number
  /** Rendered when not null/undefined (0 is a real count, shown as "0"). */
  count?: number | string | null
  disabled?: boolean
  /** Arbitrary attributes falling through to the tab button (data-action, …). */
  attrs?: Record<string, unknown>
}

const props = defineProps<{
  modelValue: string
  tabs: PanelTab[]
  /**
   * Embedded in a host's own header row (e.g. the file overlay's empty-state
   * header): the bar drops its row height / surface and fills the row instead.
   */
  embedded?: boolean
}>()

const emit = defineEmits<{
  'update:modelValue': [key: string]
  select: [key: string]
}>()

function select(key: string) {
  if (key === props.modelValue) return
  emit('update:modelValue', key)
  emit('select', key)
}

// ── Strip scrolling ──
const listRef = ref<HTMLElement | null>(null)
const overflowing = ref(false)
let stopDragScroll: (() => void) | null = null
let tabResizeObserver: ResizeObserver | null = null

/** Attach/detach drag-to-scroll to match whether the strip actually overflows. */
function syncDragScroll() {
  const el = listRef.value
  if (!el) return
  const shouldAttach = canDragScroll('mouse', 0, el.scrollWidth, el.clientWidth)
  overflowing.value = shouldAttach
  if (shouldAttach && !stopDragScroll) {
    stopDragScroll = attachDragScroll(el)
  } else if (!shouldAttach && stopDragScroll) {
    stopDragScroll()
    stopDragScroll = null
  }
}

/** Keep the active tab visible: after a split-ratio change the strip may sit
 *  scrolled away from it, and the accent line is the only selection cue. */
function scrollActiveIntoView() {
  const el = listRef.value
  if (!el) return
  const active = el.querySelector('.panel-tab.active')
  if (!active || typeof active.scrollIntoView !== 'function') return
  active.scrollIntoView({ behavior: 'auto', block: 'nearest', inline: 'nearest' })
}

watch(() => props.modelValue, () => {
  void nextTick(scrollActiveIntoView)
})

onMounted(() => {
  void nextTick(syncDragScroll)
  // The overflow depends on the rendered width: the split ratio changes it
  // continuously, and the panel is hidden (width 0) until the tab is opened.
  if (typeof ResizeObserver !== 'undefined') {
    tabResizeObserver = new ResizeObserver(() => {
      syncDragScroll()
      if (overflowing.value) scrollActiveIntoView()
    })
    if (listRef.value) tabResizeObserver.observe(listRef.value)
  }
})

onBeforeUnmount(() => {
  stopDragScroll?.()
  stopDragScroll = null
  tabResizeObserver?.disconnect()
  tabResizeObserver = null
})
</script>

<style scoped>
.panel-tab-bar {
  display: flex;
  align-items: stretch;
  /* Panel-header row height, same token as every other page (the shared
     header rule enforces it in both layouts; declared here so the bar still
     has a definite height on its own). */
  height: var(--header-height);
  flex-shrink: 0;
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  position: relative;
  z-index: 2;
}

/* Embedded in a host's own header row: the host owns the row geometry. */
.panel-tab-bar--embedded {
  height: 100%;
  min-width: 0;
  flex: 1 1 auto;
  background: transparent;
  border-bottom: none;
  z-index: auto;
}

/* The bar has no gap (the strip is meant to start flush at its edge), so the
   section glyph carries its own spacing. */
.panel-tab-bar > .panel-header-icon {
  margin-right: var(--space-3);
}

.panel-tab-list {
  display: flex;
  align-items: stretch;
  gap: 0;
  flex: 1;
  min-width: 0;
  /* Scroll sideways rather than squeezing the labels: `overflow-x: auto` also
     clips the strip at its own edge, so an overlong row can never paint over
     the refresh button or the window controls on the right. */
  overflow-x: auto;
  overflow-y: hidden;
  overscroll-behavior-x: contain;
  -webkit-overflow-scrolling: touch;
  /* Hidden scrollbar: it would be taller than the 36px row, and a visible bar
     under the labels reads as a second border. */
  scrollbar-width: none;
}

.panel-tab-list::-webkit-scrollbar {
  display: none;
}

/* Drag affordance only when the strip really overflows (class is measured). */
.panel-tab-list.is-overflowing {
  cursor: grab;
}

.panel-tab-list.is-overflowing.is-dragging,
.panel-tab-list.is-overflowing.is-dragging .panel-tab {
  cursor: grabbing;
  user-select: none;
  -webkit-user-select: none;
}

.panel-tab {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: calc(5 * var(--dp));
  padding: 0 var(--space-7);
  border: none;
  background: transparent;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  user-select: none;
  -webkit-tap-highlight-color: transparent;
  position: relative;
  /* Natural width, never compressed — a squeezed label is worse than one the
     user scrolls to. The bar is a fixed-height strip, so the label must also
     stay on one line. */
  flex: 0 0 auto;
  white-space: nowrap;
  /* A tab is a tab, not the whole strip: it leaves a little air above it and
     only rounds its top corners, so it reads as sitting in the bar instead of
     filling it edge to edge. `align-items: stretch` on the strip keeps the
     bottom flush with the accent line below. */
  margin-top: var(--space-3);
  border-radius: var(--radius-sm) var(--radius-sm) 0 0;
}

.panel-tab > svg {
  flex-shrink: 0;
}

/* Long labels shrink inside their tab instead of pushing the row wider. */
.panel-tab-label {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.panel-tab-count {
  color: var(--text-muted, #999);
}

.panel-tab.active .panel-tab-count {
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
  color: var(--accent-color);
}

@media (hover: hover) {
  .panel-tab:hover {
    /* Half the active tint (8%): a hover one step ABOVE the resting surface
       but clearly BELOW the selected tab. */
    background: color-mix(in srgb, var(--text-primary) 4%, transparent);
    color: var(--text-primary);
  }
}

.panel-tab.active {
  color: var(--text-primary);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
}

.panel-tab.active::after {
  content: '';
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: calc(2 * var(--dp));
  background: var(--accent-color, #4f8cff);
}

.panel-tab:disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.panel-tab-actions {
  display: flex;
  align-items: center;
  padding: 0 var(--space-3);
  flex-shrink: 0;
}
</style>
