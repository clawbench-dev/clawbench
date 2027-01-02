<template>
  <div class="toc-dock" :class="`toc-dock--${side}`" :style="dockStyle">
    <!-- Drag divider to resize — the shared SplitDivider (same control the
         split panes use), so the 1px line, accent hover, touch-thickened line,
         ±12dp touch grab band and z-index all stay identical to every other
         divider. Only its placement on the dock's edge is ours. -->
    <SplitDivider
      class="toc-dock-divider"
      orientation="horizontal"
      :title="t('toc.dragResize')"
      @pointerdown="onDividerPointerDown"
      @dragmove="onDragMove"
    />

    <div class="toc-dock-header">
      <List :size="12" class="toc-dock-header-icon" />
      <span class="toc-dock-header-title">{{ t('toc.title') }}</span>
      <button
        class="toc-dock-side-toggle"
        @click="toggleSide"
        :title="side === 'left' ? t('toc.dockRight') : t('toc.dockLeft')"
      >
        <ArrowRightToLine v-if="side === 'left'" :size="12" />
        <ArrowLeftToLine v-else :size="12" />
      </button>
      <button class="toc-dock-close" @click="emit('close')" :title="t('common.close')">
        <X :size="12" />
      </button>
    </div>

    <TocPanel
      open
      :file="file"
      :pdf-outline="pdfOutline"
      :code-view="codeView"
      @jump="(line, anchorId) => emit('jump', line, anchorId)"
      @jump-page="emit('jumpPage', $event)"
    />
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeftToLine, ArrowRightToLine, List, X } from 'lucide-vue-next'
import SplitDivider from '@/components/common/SplitDivider.vue'
import TocPanel from '@/components/TocPanel.vue'
import { useTocDockPreference } from '@/composables/useTocDockPreference'

const props = defineProps({
  file: Object,
  pdfOutline: { type: Array, default: () => [] },
  /** Whether the underlying content is rendered by CodeMirror (drives scroll-follow). */
  codeView: { type: Boolean, default: false },
  /** Which edge of the content area the dock is attached to. */
  side: { type: String, default: 'right' },
})
const emit = defineEmits(['close', 'jump', 'jumpPage'])

const { t } = useI18n()
const { tocDockWidth, setWidth, toggleSide } = useTocDockPreference()

const dockStyle = computed(() => ({ width: `${tocDockWidth.value}px` }))

// ── Drag-to-resize: delegated to the shared SplitDivider ──
// It owns pointer capture, the expanded highlight for touch, the touch grab
// band and the shared line styles. Only the dock's own width math lives here.
let startClientX = 0
let startWidth = 0

/** Native pointerdown on the divider root (attrs fall through to SplitDivider). */
function onDividerPointerDown(e) {
  if (e.button !== 0) return
  startClientX = e.clientX
  startWidth = tocDockWidth.value
}

function onDragMove(clientX) {
  const delta = clientX - startClientX
  if (props.side === 'left') {
    // Left-side dock: the divider is its RIGHT edge, which follows the
    // pointer. Dragging right widens the dock, dragging left narrows it —
    // so the delta is ADDED.
    setWidth(startWidth + delta)
  } else {
    // Right-side dock: the divider is its LEFT edge. Dragging left widens
    // the dock, dragging right narrows it — the delta is SUBTRACTED.
    setWidth(startWidth - delta)
  }
}
</script>

<style scoped>
.toc-dock {
  position: relative;
  display: flex;
  flex-direction: column;
  min-width: calc(200 * var(--dp));
  max-width: calc(400 * var(--dp));
  flex-shrink: 0;
  background: var(--bg-secondary);
  /* No border-left: the drag divider's line (on this edge) already provides the
     separator — combining both would render a thick double line between the
     content area and the dock.
     No border-top: the FileHeader's bottom border already separates it.

     `overflow: visible`, NOT `hidden`: the divider's `::before` grab band
     straddles this edge, and the 2px highlight grows 0.5px past it — a clipping
     dock would cut the content-side half away, leaving a 1px-wide grab zone and
     a lopsided highlight. The panel content cannot leak anyway — `.toc-list`
     scrolls internally and every label ellipsizes. */
  overflow: visible;
}

/* Divider placement — the control itself is the shared SplitDivider (same 1px
   line, accent hover, 3dp touch-thickened line, ±12dp touch grab band and
   z-index: 2 as every other divider). Only where it hangs off the dock is
   ours: the dock's LEFT edge when docked right, its RIGHT edge when docked
   left.

   `position: absolute` overrides SplitDivider's `relative` flex-item role so
   the divider does not take a row of the dock's column layout; the width /
   highlight geometry stays SplitDivider's own (it grows 1px → 2px with
   negative margins, so the dock does not shift). */
.toc-dock .toc-dock-divider {
  position: absolute;
  left: 0;
  top: 0;
  bottom: 0;
}
.toc-dock--left .toc-dock-divider {
  left: auto;
  right: 0;
}

.toc-dock-header {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-bottom: 1px solid var(--border-color);
  flex-shrink: 0;
  min-height: calc(28 * var(--dp));
}

.toc-dock-header-icon {
  flex-shrink: 0;
  color: var(--text-muted);
}

.toc-dock-header-title {
  flex: 1;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.toc-dock-close {
  padding: var(--space-1);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
}
.toc-dock-side-toggle {
  padding: var(--space-1);
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
}
@media (hover: hover) {
  .toc-dock-close:hover {
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
    color: var(--accent-color);
  }
  .toc-dock-side-toggle:hover {
    background: color-mix(in srgb, var(--accent-color) 12%, transparent);
    color: var(--accent-color);
  }
}
</style>
