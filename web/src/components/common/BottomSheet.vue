<template>
  <Teleport :to="teleportTarget">
    <div
      v-if="everOpened"
      v-show="sheetOpen || leaving"
      ref="overlayRef"
      class="bs-overlay"
      :class="[{ 'bs-leaving': leaving, 'bs-instant': instant, 'bs-transparent-overlay': transparentOverlay, 'bs-overlay-fullscreen': fullscreen, 'bs-overlay-wide-auto': isWideScreen, 'bs-overlay--scoped': scoped }, $attrs.class]"
      :style="{ '--bs-open-order': openOrder }"
      tabindex="-1"
      @pointerdown="onOverlayPointerDown"
      @click.self="onOverlayClick"
      @keydown.escape="handleEscapeKey"
    >
      <div
        class="bs-panel"
        :class="[
          { 'bs-leaving': leaving, 'bs-instant': instant, 'bs-auto': auto, 'bs-handle-only': handleOnly, 'bs-wide-auto': isWideScreen, 'bs-maximized': maximized, 'bs-panel--narrow': size === 'narrow', 'bs-panel--wide': size === 'wide' },
          panelClass
        ]"
      >
        <!-- Header -->
        <div
          v-if="!noHeader"
          class="bs-header"
          :class="{ 'bs-header-handle-only': handleOnly, 'bs-header-has-close': !handleOnly && isWideScreen }"
          @click="handleHeaderClick"
        >
          <div class="bs-handle" />
          <slot v-if="!handleOnly" name="header">
            <span class="bs-title">{{ title }}</span>
          </slot>
          <!-- Close button only in centered-card (wide) mode. The narrow bottom
               drawer closes via its header tap / drag handle instead — a floating
               X on a bottom sheet is redundant with the handle. -->
          <button
            v-if="!handleOnly && isWideScreen"
            type="button"
            class="modal-close-btn"
            :aria-label="closeLabel"
            :title="closeLabel"
            @click.stop="handleClose"
          >
            <X :size="16" />
          </button>
        </div>
        <!-- ⚠️ NO PADDING — .bs-body has NO inset of its own, in BOTH the
             narrow bottom drawer and the wide centred card. Every consumer
             MUST add its own padding, or the content sits flush against the
             panel edges and looks broken. -->
        <div class="bs-body">
          <slot />
        </div>
        <!-- Footer slot. In centered-card (wide) mode a footer is ALWAYS
             rendered, matching ModalDialog, so the card has the same bottom
             chrome as a native modal. When it ends up with no element content —
             either no slot at all, or a slot whose own `v-if` is false (the
             session list's tab bar hides when there are no cross-project
             sessions) — CSS collapses it to the slim bar via
             `:not(:has(> *))` in modal-card.css. The bottom drawer (narrow)
             only shows a footer when the consumer provides one. -->
        <footer v-if="$slots.footer || isWideScreen" class="bs-footer">
          <slot name="footer" />
        </footer>
      </div>
    </div>
  </Teleport>
</template>

<script setup>
import { ref, watch, nextTick, onBeforeUnmount, computed } from 'vue'
import { X } from 'lucide-vue-next'
import i18n from '@/i18n'
import { registerBackHandler } from '@/composables/useBackHandler'
import { getWideScreenState } from '@/composables/useWideScreenLayout'
import { useTabPanelScope } from '@/composables/tabPanelScope'
import { isOverlayScopeAttached, useOverlayScope } from '@/composables/overlayScope'
import { nextDrawerId, pushDrawer, removeDrawer, drawerZOffset } from '@/utils/drawerStack'
import '@/assets/modal-card.css'
import '@/assets/modal-footer-btn.css'

const props = defineProps({
  open: Boolean,
  title: {
    type: String,
    default: '',
  },
  /**
   * Explicit overlay scope target:
   *   undefined — use the nearest overlay scope (TabPanel / right pane);
   *   null      — force global (body);
   *   element   — mount the overlay inside that element.
   */
  scopeTarget: { type: Object, default: undefined },
  instant: Boolean,  // 立即关闭，无动画
  auto: Boolean,     // 自适应模式，高度按内容需要，最大全屏
  noHeader: Boolean, // 隐藏Header（含手柄）
  handleOnly: Boolean, // 仅显示拖拽手柄，无标题栏
  transparentOverlay: Boolean, // 透明遮罩（可点击关闭但可见底层内容）
  fullscreen: Boolean, // 全屏模式，覆盖 app header，用于无 header 的页面（如终端）
  /**
   * 最大化：面板铺满可用高度，而非按内容自适应。
   * 与 ModalDialog 的 fullHeight 对应（同一语义，两种容器）。
   * 用于内容需要长期占满空间的抽屉（如搜索结果列表），
   * 避免每次结果变化时面板高度跳动。
   */
  maximized: Boolean,
  closeGuard: Boolean, // 阻止一切关闭操作（overlay点击/header点击/返回手势），用于内部有原生选择器等场景
  backEvent: String, // 自定义"返回"手势发出的事件名（默认 close）。用于下钻抽屉：边缘内滑返回时发出指定事件而非关闭。
  /**
   * Width tier for the wide-screen centered card (the narrow bottom drawer is
   * always full width). Exactly two tiers, both declared in css/variables.css
   * as `--modal-width-narrow` / `--modal-width-wide`; this prop only selects
   * one (see modal-card.css). Consumers must NOT override
   * `--modal-max-width` locally — that is what made four drawers wider than
   * the rest for no stated reason.
   *
   *   'narrow' (default) — forms, lists, settings: one readable column
   *   'wide'             — diffs, code, transcripts, tables/grids
   */
  size: {
    type: String,
    default: 'narrow',
    validator: (v) => v === 'narrow' || v === 'wide',
  },
  panelClass: {
    type: [String, Array, Object],
    default: '',
  },
})

const emit = defineEmits(['close', 'back'])

const closeLabel = computed(() => i18n.global.t('common.close'))

// Wide-screen detection mirrors useWideScreenLayout (physical-width aware, so
// high-DPR tablets in landscape are constrained even when CSS width < 1024px).
const { isWideScreen } = getWideScreenState()
const { active: panelActive } = useTabPanelScope()
const overlayScope = useOverlayScope()
const scopedTarget = computed(() => {
  const explicit = props.scopeTarget
  const el = explicit !== undefined ? explicit : overlayScope?.target.value ?? null
  return isOverlayScopeAttached(el) ? el : null
})
const scoped = computed(() => !!scopedTarget.value)
const teleportTarget = computed(() => scopedTarget.value ?? 'body')
// A teleported sheet must never stay visible once its owning tab panel is
// hidden by v-show. Gating here makes every drawer tab-safe by construction.
const sheetOpen = computed(() => props.open && panelActive.value)

const leaving = ref(false)
const everOpened = ref(false)
const overlayRef = ref(null)
let leaveTimer = null

// ── Open-order stacking ──
// A drawer opened from inside another must paint above it, but every BottomSheet
// teleports to <body> at one z-index tier, so DOM order decides — and Teleport
// fixes that at MOUNT time, not open time (see utils/drawerStack.ts).
//
// The stack lives in a module on purpose: top-level state in `<script setup>`
// runs once per instance, so a stack declared here would give every drawer its
// own copy and every offset would read 0.
const instanceSeq = nextDrawerId()
let unregisterBack = null

/** This drawer's z-index offset within the overlay band. */
const openOrder = drawerZOffset(instanceSeq)

// When the owning panel goes inactive while the sheet is still open, close its
// state so it does not pop back up when the user returns to that tab. Post-flush
// so useTabDrawer(autoRestore: true) callers have already lowered props.open.
watch([() => props.open, panelActive], ([open, active]) => {
  if (open && !active && !props.closeGuard) emit('close')
}, { flush: 'post', immediate: true })

watch(sheetOpen, (val) => {
  clearTimeout(leaveTimer)
  if (val) {
    everOpened.value = true
    leaving.value = false
    // Claim the top of the open stack so this drawer paints above any drawer
    // that was already open (see utils/drawerStack.ts). Idempotent: an
    // already-open drawer must not be pushed twice.
    pushDrawer(instanceSeq)
    // Auto-focus overlay so Escape key works immediately
    nextTick(() => {
      overlayRef.value?.focus()
    })
    // Register back handler so edge-swipe / Android back closes this drawer
    if (!props.closeGuard && !unregisterBack) {
      registerDrawerBackHandler()
    }
  } else if (leaving.value) {
    // Close triggered externally while animating — cancel animation, hide now
    leaving.value = false
  }
  // Unregister back handler when drawer fully closes
  if (!val && unregisterBack) {
    unregisterBack()
    unregisterBack = null
  }
  // Release the stack slot once closed, so the drawers opened before it drop
  // back to their original (lower) z-index.
  if (!val) removeDrawer(instanceSeq)
}, { immediate: true })

// Respond to dynamic closeGuard changes (e.g. when a native file picker
// opens inside the drawer, we block all close attempts to prevent the
// drawer from dismissing while the picker is active).
watch(() => props.closeGuard, (guard) => {
  if (guard && unregisterBack) {
    unregisterBack()
    unregisterBack = null
  } else if (!guard && sheetOpen.value && !unregisterBack) {
    registerDrawerBackHandler()
  }
})

function registerDrawerBackHandler() {
  const id = `bs-drawer-${instanceSeq}`
  // Registered on open, unregistered on close — so within the `drawer` tier the
  // registration order IS the open order, which is also the paint order
  // (drawerStack). No per-instance priority number is needed.
  unregisterBack = registerBackHandler({
    id,
    canGoBack: () => sheetOpen.value && !leaving.value,
    goBack: () => {
      // Drill-down drawers may customize the back gesture to emit an event
      // (e.g. "back") that returns to the parent drawer instead of closing.
      //
      // That is a level change INSIDE the drawer, not a close: the sheet stays
      // on screen, so it must not play the 250ms slide-down + fade-out first
      // (it would slide away and then slide back up for the new view). Only a
      // real close animates.
      if (props.backEvent) {
        emit(props.backEvent)
      } else {
        handleClose()
      }
    },
    tier: 'drawer',
  })
}

onBeforeUnmount(() => {
  if (unregisterBack) {
    unregisterBack()
    unregisterBack = null
  }
  // A drawer can be unmounted while still open (its host is torn down, e.g. a
  // tab switch or session change). Without this the slot would be held forever
  // and every later drawer would open one level too high.
  removeDrawer(instanceSeq)
})

function handleEscapeKey(e) {
  // If focus is inside an input/textarea/contenteditable, blur first and
  // move focus back to the overlay so the next ESC closes the drawer
  const tag = e.target?.tagName
  if (tag === 'INPUT' || tag === 'TEXTAREA' || e.target?.isContentEditable) {
    e.target.blur()
    overlayRef.value?.focus()
    return
  }
  handleClose()
}

/**
 * Header tap closes the sheet only in narrow (bottom-drawer) mode, where the
 * header is the close affordance and there is no X button. In wide
 * (centered-card) mode the dedicated close button owns that job, so the header
 * stays inert. Interactive elements inside the header slot must `@click.stop`
 * so they do not bubble here (all current consumers do).
 */
function handleHeaderClick(e) {
  if (isWideScreen.value) return
  // Interactive controls inside the header (e.g. the project/global scope
  // switch) handle their own click; treating it as a header tap closed the
  // whole drawer on narrow screens.
  const target = e?.target
  if (target && typeof target.closest === 'function' &&
      target.closest('button, a, input, select, textarea, [role="tab"], [role="button"]')) {
    return
  }
  handleClose()
}

/**
 * Whether the press that produced the current click STARTED on the mask itself.
 *
 * null = no pointerdown was seen (a programmatic .click() or a keyboard
 * activation): keep the old behaviour and close.
 *
 * Why the press has to be tracked: on a phone the sheet is anchored to the
 * bottom, so when the soft keyboard opens the sheet slides up. A tap that
 * starts on a textarea can then END with the finger over the mask, and the
 * browser delivers that as a click on the mask (target === overlay) — the
 * drawer closed itself on the second tap of the condition input. Requiring
 * the press to have started on the mask too makes that gesture do nothing.
 */
let overlayPointerDown = null

function onOverlayPointerDown(e) {
  overlayPointerDown = e.target === e.currentTarget
}

function onOverlayClick(e) {
  if (e.target !== e.currentTarget) return
  const startedOnMask = overlayPointerDown
  overlayPointerDown = null
  if (startedOnMask === false) return
  handleClose()
}

function handleClose(eventName) {
  // Click handlers pass the click Event as the first arg — normalize to 'close'.
  if (typeof eventName !== 'string') eventName = 'close'
  if (props.closeGuard) return
  if (leaving.value) return
  if (props.instant) {
    emit(eventName)
    return
  }
  leaving.value = true
  leaveTimer = setTimeout(() => {
    leaving.value = false
    leaveTimer = null
    emit(eventName)
  }, 250)
}

defineExpose({
  close: handleClose,
})
</script>

<style>
/* ── BottomSheet base styles ── */

.bs-overlay {
  position: fixed;
  top: calc(var(--header-height) + var(--header-safe-area-top));
  left: 0;
  right: 0;
  bottom: var(--dock-height, 0);
  background: rgba(0, 0, 0, 0.5);
  /* Base tier, raised by the drawer's open-order slot (see openDrawerStack) so
     a drawer opened from inside another one paints above it regardless of the
     Teleport mount order. --bs-open-order defaults to 0 for any caller that
     renders the class outside the component. */
  z-index: calc(var(--z-overlay) + var(--bs-open-order, 0));
  display: flex;
  align-items: flex-end;
  overflow: hidden;
  animation: bs-fadeIn 0.2s ease;
  outline: none;
}

.bs-overlay.bs-leaving {
  animation: bs-fadeOut 0.25s ease forwards;
}

.bs-panel {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  top: 0;
  background: var(--bg-secondary, #fff);
  border-top: none;
  border-radius: var(--radius-lg) var(--radius-lg) 0 0;
  box-shadow: 0 calc(-4 * var(--dp)) calc(20 * var(--dp)) rgba(0, 0, 0, 0.15);
  display: flex;
  flex-direction: column;
  overflow: hidden;
  animation: bs-slideUp 0.25s ease;
}

/* Auto mode - auto height based on content, max full screen */
.bs-panel.bs-auto {
  top: auto;
  height: auto;
  max-height: 100%;
}

/* Maximized: fill the available height instead of hugging the content. Pairs
   with `auto` (the overlay is still bottom-anchored on narrow screens). Used by
   panels whose content is a long, changing list — auto height would make the
   sheet grow and shrink on every result update. */
.bs-panel.bs-auto.bs-maximized {
  height: 100%;
}

.bs-panel.bs-leaving {
  animation: bs-slideDown 0.25s ease forwards;
}

.bs-panel.bs-auto .bs-body {
  overflow-y: auto;
}

@keyframes bs-slideUp {
  from { transform: translateY(100%); }
  to   { transform: translateY(0); }
}

@keyframes bs-slideDown {
  from { transform: translateY(0); }
  to   { transform: translateY(100%); }
}

@keyframes bs-fadeIn {
  from { opacity: 0; }
  to   { opacity: 1; }
}

@keyframes bs-fadeOut {
  from { opacity: 1; }
  to   { opacity: 0; }
}

/* Instant close (no animation) */
.bs-overlay.bs-instant {
  animation: none;
}

.bs-panel.bs-instant {
  animation: none;
}

.bs-overlay.bs-instant.bs-leaving {
  display: none;
}

.bs-panel.bs-instant.bs-leaving {
  display: none;
}

/* ── Unified Drawer Header ── */
.bs-header {
  display: flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  padding: 0 var(--space-3);
  height: var(--header-height);
  border-bottom: none;
  box-shadow: 0 1px 0 var(--border-color, #e5e5e5);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
  position: relative;
}

/* The header's right padding (to clear the absolute .modal-close-btn) and the
   button's own styling live in modal-card.css, which this component imports. */

/* Android-style drag handle */
.bs-handle {
  position: absolute;
  top: calc(4 * var(--dp));
  left: 50%;
  transform: translateX(-50%);
  width: calc(32 * var(--dp));
  height: calc(4 * var(--dp));
  border-radius: var(--radius-xs);
  background: var(--text-muted, #bbb);
  opacity: var(--opacity-muted);
}

/* Handle-only header — compact, no box-shadow, centered handle */
.bs-header-handle-only {
  justify-content: center;
  height: calc(12 * var(--dp));
  padding: 0;
  box-shadow: none;
}

.bs-header-handle-only .bs-handle {
  top: calc(4 * var(--dp));
}

.bs-header-icon {
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  /* Same reason as .modal-header-icon (modal-card.css): this class is usually
     put straight on a lucide <svg>, so the 24dp box would otherwise stretch the
     16dp glyph to 24dp. The padding keeps the glyph native and the tile intact. */
  padding: calc(4 * var(--dp));
  border-radius: var(--radius-sm);
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.bs-header-title {
  font-weight: var(--font-weight-semibold);
  font-size: var(--font-size-lg);
  color: var(--text-primary, #1a1a1a);
  flex-shrink: 0;
  white-space: nowrap;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}

.bs-header-description {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  display: flex;
  align-items: center;
}

/* ── Body ── */
.bs-body {
  flex: 1;
  overflow: hidden;
  display: flex;
  flex-direction: column;
  min-height: 0;
}

/* ── Footer ── */
.bs-panel > .bs-footer {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  /* Scroll the actions when they do not fit instead of wrapping/squashing.
     `safe` keeps the leftmost action reachable on overflow (see
     modal-card.css for the same rule on the centered modal). */
  justify-content: safe flex-end;
  flex-wrap: nowrap;
  overflow-x: auto;
  overflow-y: hidden;
  padding: var(--space-4) var(--space-6);
  border-top: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
  gap: var(--space-4);
}

/* Transparent overlay — clickable but see-through */
.bs-overlay.bs-transparent-overlay {
  background: transparent;
}

/* ── Fullscreen mode ── */
/* Overlay covers entire viewport including app header; z-index above app header (1100) */
.bs-overlay.bs-overlay-fullscreen {
  top: 0;
  bottom: 0;
  z-index: calc(var(--z-sheet) + var(--bs-open-order, 0));
}

/* Scoped overlay: mounted inside its owning panel/column, so absolute
   positioning bounds the mask to that element instead of the viewport. The
   wide-screen card rule in modal-card.css also sets fixed/inset — this
   selector outranks it regardless of stylesheet order. */
.bs-overlay.bs-overlay--scoped,
.bs-overlay.bs-overlay-wide-auto.bs-overlay--scoped {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
}

/* ── Wide-screen auto mode: centered floating card ── */

/* Reposition the panel as a centered card (shared layer provides the look) */
.bs-panel.bs-wide-auto {
  position: relative;
  top: auto;
  bottom: auto;
  left: auto;
  right: auto;
}

/* Hide drag handle in centered card mode */
.bs-overlay.bs-overlay-wide-auto .bs-handle {
  display: none;
}

/* Wide-screen + maximized: the centered card fills the available height. The
   overlay already reserves vertical padding (modal-card.css), so 100% means
   "as tall as the viewport allows" without overflowing. Mirrors
   ModalDialog's .modal-full-height. */
.bs-panel.bs-wide-auto.bs-maximized {
  height: 100%;
}

/* Body: scrollable in centered card mode */
.bs-panel.bs-wide-auto .bs-body {
  overflow-y: auto;
}
</style>
