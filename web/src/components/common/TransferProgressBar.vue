<template>
  <div
    v-if="visible"
    ref="rootEl"
    class="transfer-progress"
    :class="{
      'transfer-progress--floating': floating,
      'transfer-progress--dragging': dragging,
      'transfer-progress--dragged': !!pos,
    }"
    :style="floating ? barStyle : undefined"
    @pointerdown="onDragStart"
    @pointermove="onDragMove"
    @pointerup="onDragEnd"
    @pointercancel="onDragEnd"
  >
    <div class="transfer-progress-head">
      <span class="transfer-progress-label" :title="label">{{ label }}</span>
      <span v-if="detail" class="transfer-progress-detail">{{ detail }}</span>
      <span class="transfer-progress-value" :title="valueTitle || undefined">{{ value }}</span>
      <button class="transfer-progress-cancel" :title="cancelTitle" @click="emit('cancel')">
        <X :size="12" />
      </button>
    </div>
    <div class="transfer-progress-track">
      <div
        class="transfer-progress-fill"
        :class="{ 'transfer-progress-fill--indeterminate': indeterminate }"
        :style="indeterminate ? undefined : { width: percent + '%' }"
      ></div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { X } from 'lucide-vue-next'
import { readPanelState, writePanelState, type BarPosition } from '@/utils/panelState'

/**
 * Presentational transfer-progress bar, shared by uploads and downloads.
 *
 * Both directions are the same shape — a label, a value, a bar and a cancel
 * button — so only the data differs. Keeping one component means the two can
 * never drift visually, and a styling change lands in both at once. The two
 * callers (`UploadProgressBar`, `DownloadProgressBar`) are thin adapters that
 * map their own state onto these props.
 *
 * Two placements, chosen by the host:
 *  - INLINE (default): a normal flow child. Uploads use this inside the
 *    file-manager/terminal panel, where the bar should push the list down.
 *  - FLOATING (`floating`): fixed at the very top of the screen (above the app
 *    header), centered, capped in width. Downloads use this — a download can
 *    start from any surface, and as a flow child it either pushed the whole
 *    layout down or sat at the window bottom. Floating keeps it in one
 *    predictable place without disturbing the content beneath it, and the user
 *    can drag it anywhere (the position is remembered in panelState).
 *
 * `indeterminate` is for transfers with no known size (the streamed archive
 * endpoint sends no Content-Length): the bar animates instead of sitting at a
 * misleading 0%.
 */
const props = withDefaults(defineProps<{
  visible: boolean
  /** Left-hand text: the file name, or what is being transferred. */
  label: string
  /** Right-hand value, e.g. "45%" or "2/4". */
  value: string
  /** Bar fill, 0-100. Ignored when `indeterminate`. */
  percent: number
  /** Optional secondary text after the label (e.g. an item count). */
  detail?: string
  /** No known total: animate the bar rather than show a fixed width. */
  indeterminate?: boolean
  /** Tooltip for the value, e.g. "1.2 MB / 4.8 MB". */
  valueTitle?: string
  cancelTitle: string
  /** Pin to the top of the screen; false lets the host position the bar in flow. */
  floating?: boolean
}>(), {
  detail: '',
  indeterminate: false,
  valueTitle: '',
  floating: false,
})

const emit = defineEmits<{
  cancel: []
}>()

// ── Drag to move (floating only) ───────────────────────────────────────────
// Un-dragged, the floating bar sits centered at the very top of the screen via
// CSS (it clears the notch with the safe-area inset, not the app header).
// Once dragged, a px position overrides that and is remembered across downloads
// (panelState `downloadBarPos`).
const rootEl = ref<HTMLElement | null>(null)
const pos = ref<BarPosition | null>(
  props.floating ? readPanelState<BarPosition | null>('downloadBarPos') : null,
)
const dragging = ref(false)

const barStyle = computed<Record<string, string> | undefined>(() => {
  if (!pos.value) return undefined
  return { left: `${pos.value.x}px`, top: `${pos.value.y}px`, transform: 'none' }
})

let dragStartX = 0
let dragStartY = 0
let dragOriginX = 0
let dragOriginY = 0

/** Keep the bar fully inside the viewport. */
function clampPos(x: number, y: number): BarPosition {
  const el = rootEl.value
  const maxX = Math.max(0, window.innerWidth - (el?.offsetWidth ?? 0))
  const maxY = Math.max(0, window.innerHeight - (el?.offsetHeight ?? 0))
  return {
    x: Math.round(Math.min(Math.max(0, x), maxX)),
    y: Math.round(Math.min(Math.max(0, y), maxY)),
  }
}

function onDragStart(e: PointerEvent) {
  if (!props.floating || e.button !== 0) return
  // The cancel button (and any other control) stays a plain click.
  if ((e.target as HTMLElement | null)?.closest('button')) return
  const el = rootEl.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  dragging.value = true
  dragStartX = e.clientX
  dragStartY = e.clientY
  dragOriginX = rect.left
  dragOriginY = rect.top
  el.setPointerCapture?.(e.pointerId)
  e.preventDefault()
}

function onDragMove(e: PointerEvent) {
  if (!dragging.value) return
  pos.value = clampPos(
    dragOriginX + e.clientX - dragStartX,
    dragOriginY + e.clientY - dragStartY,
  )
}

function onDragEnd(e: PointerEvent) {
  if (!dragging.value) return
  dragging.value = false
  rootEl.value?.releasePointerCapture?.(e.pointerId)
  if (pos.value) writePanelState('downloadBarPos', pos.value)
}

/** Re-clamp a remembered position after a resize / rotation. */
function clampToViewport() {
  if (!props.floating || !pos.value) return
  const next = clampPos(pos.value.x, pos.value.y)
  if (next.x !== pos.value.x || next.y !== pos.value.y) pos.value = next
}

watch(() => props.visible, (v) => {
  if (v) clampToViewport()
})

onMounted(() => {
  window.addEventListener('resize', clampToViewport)
  clampToViewport()
})

onBeforeUnmount(() => {
  window.removeEventListener('resize', clampToViewport)
})

defineExpose({ pos, dragging })
</script>

<style scoped>
.transfer-progress {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
  padding: var(--space-3) var(--space-4, 12px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 10%, var(--bg-secondary, #fff));
  box-shadow: var(--shadow-md);
  flex-shrink: 0;
}

/* Floating at the very top of the screen, centered and width-capped.
   `left: 50%` + `translateX(-50%)` centers it at any width without the bar
   having to know its container's size; the cap keeps it from stretching edge
   to edge on desktop, and `calc(100% - 2*inset)` keeps a gutter on narrow
   viewports (where the cap does not apply) so it never touches the edges.
   `top` is the safe-area inset only (it sits ON the header, at the real top of
   the screen). A host with its own chrome above it (the share SPA's 44px
   topbar) overrides `--transfer-progress-top`. A dragged position overrides
   this rule inline (left/top px, transform: none). */
.transfer-progress--floating {
  position: fixed;
  top: var(--transfer-progress-top,
    calc(var(--header-safe-area-top, 0px) + var(--space-2, 4px)));
  left: 50%;
  transform: translateX(-50%);
  width: calc(100% - 2 * var(--space-4, 12px));
  max-width: calc(520 * var(--dp));
  /* Above the app header: the bar sits ON the header at y≈4px and the header
     comes later in the DOM, so an equal z-index let the header paint over the
     bar and swallow every drag. Same one-step-above trick as WelcomeOverlay. */
  z-index: calc(var(--z-header, 1100) + 1);
  cursor: grab;
  /* The header underneath is a frameless-window drag region; opt out so a drag
     on the bar moves the bar, not the whole window (desktop shell). */
  -webkit-app-region: no-drag;
  touch-action: none;
  user-select: none;
  -webkit-user-select: none;
}

.transfer-progress--dragging {
  cursor: grabbing;
}

.transfer-progress-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.transfer-progress-label {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: var(--line-height-tight);
}

.transfer-progress-detail,
.transfer-progress-value {
  flex-shrink: 0;
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  line-height: var(--line-height-tight);
  white-space: nowrap;
}

.transfer-progress-track {
  height: calc(3 * var(--dp));
  overflow: hidden;
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary, #f0f0f0);
}

.transfer-progress-fill {
  height: 100%;
  background: var(--accent-color, #4a90d9);
  border-radius: var(--radius-xs);
  transition: width var(--duration-base) ease;
}

.transfer-progress-fill--indeterminate {
  width: 30%;
  animation: transfer-indeterminate 1.2s ease-in-out infinite;
}

@keyframes transfer-indeterminate {
  0% { transform: translateX(-100%); }
  100% { transform: translateX(400%); }
}

.transfer-progress-cancel {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  padding: 0;
  border: none;
  border-radius: 50%;
  background: var(--bg-tertiary, #f0f0f0);
  color: var(--text-secondary, #666);
  cursor: pointer;
  transition: all var(--duration-base);
}
.transfer-progress--floating .transfer-progress-cancel {
  cursor: pointer;
  touch-action: auto;
}

@media (hover: hover) {
  .transfer-progress-cancel:hover {
    background: var(--color-red);
    color: #fff;
  }
}
</style>
