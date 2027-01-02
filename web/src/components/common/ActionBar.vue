<template>
  <div
    ref="rootRef"
    class="ab"
    :class="[
      {
        'ab--scroll': mode === 'scroll',
        'ab--overflowing': overflowing,
        'ab-dragging': dragging,
        'ab--end': align === 'end',
        'ab--header': size === 'header',
        'ab--bar': size === 'bar',
      },
    ]"
    :style="gap != null ? { gap: `calc(${gap} * var(--dp))` } : undefined"
    @scroll.passive="onScroll"
  >
    <slot />

    <!-- Menu mode: buttons that do not fit are hidden and offered here. -->
    <button
      v-if="mode === 'menu' && (hiddenItems.length > 0 || alwaysMore)"
      ref="moreBtnRef"
      class="ab-more"
      data-ab-more
      :title="moreText"
      :aria-label="moreText"
      @click.stop="menuOpen = !menuOpen"
    >
      <MoreHorizontal :size="16" />
    </button>

    <!-- Mounted only while open: PopupMenu teleports to <body>, and an
         always-present teleport breaks tests (and any host) that reset the body
         between mounts. The "more" button itself stays; the menu mounts on the
         click that opens it (PopupMenu positions itself when mounted open). -->
    <PopupMenu
      v-if="mode === 'menu' && menuOpen"
      v-model:show="menuOpen"
      :target-element="moreBtnRef"
      :menu-items-count="menuItemCount"
      anchor="right"
    >
      <!-- Second level: a row whose action opens a list of its own (the file
           header's "translate" → languages). Drill-down instead of a flyout:
           one popup, works on touch, and no second panel to position. -->
      <template v-if="activeSub">
        <button class="ab-menu-item ab-menu-item--back" @click.stop="activeSub = null">
          <ChevronLeft :size="14" class="ab-menu-chevron" />
          <span class="ab-menu-text">{{ t('common.back') }}</span>
        </button>
        <button
          v-for="(child, i) in activeSub.children"
          :key="i"
          class="ab-menu-item"
          @click.stop="runChild(child)"
        >
          <span class="ab-menu-text">{{ child.label }}</span>
        </button>
      </template>
      <template v-else>
        <button
          v-for="item in hiddenItems"
          :key="item.key"
          class="ab-menu-item"
          :disabled="item.disabled"
          @click.stop="onItemClick(item)"
        >
          <span class="ab-menu-icon" v-html="item.iconHtml" />
          <span class="ab-menu-text">{{ item.label }}</span>
          <ChevronRight v-if="item.children" :size="14" class="ab-menu-chevron" />
        </button>
        <!-- Permanent menu entries the caller owns (e.g. a file's "delete"),
             rendered in the same popup so there is one "more" affordance. -->
        <slot name="menu-extra" />
      </template>
    </PopupMenu>
  </div>
</template>

<script setup lang="ts">
/**
 * ActionBar — the one control for a row of icon buttons.
 *
 * Two behaviours live here and nowhere else:
 *   1. overflow: `mode="menu"` hides the buttons that do not fit and lists them
 *      in a "more" menu; `mode="scroll"` keeps them all and lets the row scroll;
 *   2. scroll affordances (scroll mode): drag-to-scroll with a mask fade on the
 *      side that still has hidden content.
 *
 * Buttons are ICONS ONLY. There was a third behaviour once — each button could
 * carry a `<span class="action-label">` that appeared when the row had room —
 * and it cost more than it was worth: a labelled button changes the row's
 * `min-width`, so the row's own width became a ratchet that had to be measured
 * off the parent; the measurement had to force the labels on and pin every
 * non-button child to its natural width; and the fold decision had to run first
 * because a row that had already hidden buttons could never look roomy enough
 * for labels. Every button therefore carries a `title` (and hosts with a real
 * phone may add `aria-label`), and the "more" menu spells the actions out.
 *
 * The gap between buttons is owned here too. It used to be left to each host's
 * CSS and one row ended up at 0: as soon as a button's background lit up (hover
 * or toggled on) the two tints touched and the pair read as a single control.
 *
 * Design notes: docs/spec/client/design-guide.md
 * 「图标按钮：空间够就带上文字标签」.
 */
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronLeft, ChevronRight, MoreHorizontal } from 'lucide-vue-next'
import PopupMenu from '@/components/common/PopupMenu.vue'
import { attachDragScroll, canDragScroll } from '@/utils/dragScroll'

const props = withDefaults(
  defineProps<{
    /** How the row degrades when it runs out of room. */
    mode?: 'menu' | 'scroll'
    /** Gap between buttons, in design px. Defaults to the shared row rhythm;
     *  pass 0 for a keyboard-like strip whose keys are meant to touch. */
    gap?: number
    /** Width reserved for the "more" button, in design px. */
    moreWidth?: number
    /** Accessible name of the "more" button. Defaults to the shared "more". */
    moreLabel?: string
    /** Which edge the buttons hug when the row has spare room. */
    align?: 'start' | 'end'
    /**
     * Visual weight of the row. `header` = panel/app header bars, `bar` = a tool
     * strip inside content, `custom` = the bar keeps its own button geometry
     * (chat composer, terminal keys — they follow a different rhythm on purpose).
     * Both shared sizes are declared once in web/css/components.css so a new bar
     * cannot invent a third one.
     */
    size?: 'header' | 'bar' | 'custom'
    /**
     * Render the "more" button even when nothing is folded — for bars that own
     * permanent menu entries (a file's delete, details, …).
     */
    alwaysMore?: boolean
    /**
     * Optional second level for a menu row. Return the entries to turn that
     * row into a nested list (its own button is not clicked then), or null to
     * leave it a plain item. Only rows that were folded into the menu consult
     * this — a visible button keeps its own popup.
     */
    submenu?: (el: HTMLElement) => { label: string; run: () => void }[] | null
  }>(),
  {
    mode: 'menu',
    gap: 8,
    moreWidth: 28,
    moreLabel: '',
    align: 'start',
    size: 'custom',
    alwaysMore: false,
  },
)

const { t } = useI18n()
const moreText = computed(() => props.moreLabel || t('nav.more'))

const rootRef = ref<HTMLElement | null>(null)
const moreBtnRef = ref<HTMLElement | null>(null)

const overflowing = ref(false)
const dragging = ref(false)
const menuOpen = ref(false)

interface MenuChild {
  label: string
  run: () => void
}

interface HiddenItem {
  key: number
  label: string
  iconHtml: string
  disabled: boolean
  run: () => void
  /** Present when this row opens a second level instead of acting itself. */
  children?: MenuChild[]
}

const hiddenItems = ref<HiddenItem[]>([])
/** Buttons currently folded into the menu — the menu rows are read from them. */
let hiddenEls: HTMLElement[] = []
/** The row whose second level is on screen, or null for the first level. */
const activeSub = ref<HiddenItem | null>(null)
const menuItemCount = computed(() =>
  activeSub.value ? (activeSub.value.children?.length ?? 0) + 1 : hiddenItems.value.length + 4,
)

// Reopening the menu must start at the first level, never on the language
// list the user happened to open last time. Opening also re-reads the labels:
// a folded button's wording can change while it sits in the menu.
watch(menuOpen, (open) => {
  if (open) syncHiddenItems()
  else activeSub.value = null
})

let stopDrag: (() => void) | null = null
let observer: ResizeObserver | null = null
let frame = 0
let lastWidth = -1
/**
 * Spare room required before one more button is promoted out of the "more"
 * menu (CSS px). The fold boundary is a step function of the bar's width, so
 * without this band any width source that oscillates by a pixel or two — live
 * content, a webfont, an IME — flips the same button in and out every frame.
 */
const FOLD_HYST_PX = 8
/** The fold decision the hysteresis compares against (-1 = none yet). */
let lastFoldCount = -1

function gapPx(el: HTMLElement): number {
  const gap = getComputedStyle(el).columnGap
  return parseFloat(gap) || 0
}

function toggleMenu(): void {
  menuOpen.value = !menuOpen.value
}

defineExpose({ measure, schedule, toggleMenu, menuOpen })

function designPx(value: number): number {
  // `--dp` is `1rem / 15`; read it so the reserve follows the UI scale.
  const root = document.documentElement
  const rem = parseFloat(getComputedStyle(root).fontSize) || 15
  return (rem / 15) * value
}

/**
 * The room the buttons really have, not what the bar reports about itself.
 *
 * A row's own `clientWidth` can over-report: `min-width: min-content` puts a
 * floor under the row, so a bar squeezed inside a narrower container keeps
 * reporting its floor while overflowing what is actually painted. The parent's
 * content box is the honest ceiling; when the bar was already wider than it,
 * the bar is what has to be measured down. A parent that is not laid out yet
 * reports 0 (jsdom, a hidden pane) and is ignored.
 */
function usableWidth(el: HTMLElement): number {
  const own = el.clientWidth
  const parent = el.parentElement
  if (!parent) return own
  const pcs = getComputedStyle(parent)
  const parentContent =
    parent.clientWidth - (parseFloat(pcs.paddingLeft) || 0) - (parseFloat(pcs.paddingRight) || 0)
  if (parentContent <= 0) return own
  return Math.min(own, parentContent)
}

/** Everything the slot rendered, in DOM order, minus the bar's own "more". */
function items(): HTMLElement[] {
  const root = rootRef.value
  if (!root) return []
  return (Array.from(root.children) as HTMLElement[]).filter(el => !el.hasAttribute('data-ab-more'))
}

const isButton = (el: HTMLElement) => el.tagName === 'BUTTON'

/** The slotted buttons, in DOM order. */
function buttons(): HTMLElement[] {
  return items().filter(isButton)
}

/**
 * One synchronous pass: decide how many buttons stay inline.
 */
function measure(): void {
  const root = rootRef.value
  if (!root) return

  const kids = buttons()
  const fixed = items().filter(el => !isButton(el))
  if (kids.length === 0) {
    hiddenItems.value = []
    // A row may legitimately hold no direct buttons — the code preview groups
    // them in a wrapper. Scroll mode still has to report its overflow, or the
    // fade hints and drag-to-scroll never turn on and the row just clips.
    updateScrollState()
    return
  }

  const gap = gapPx(root)
  // Content box, not border box: the bar's own horizontal padding is not room
  // the buttons can use, and counting it lets the row overflow by exactly that
  // much.
  const cs = getComputedStyle(root)
  const innerWidth = usableWidth(root) - (parseFloat(cs.paddingLeft) || 0) - (parseFloat(cs.paddingRight) || 0)
  if (innerWidth <= 0) {
    // Not laid out yet (hidden pane, jsdom): keep every button and assume room.
    // Clear the scroll flags too — a hidden bar must not keep advertising
    // "there is more this way" from the last time it was visible.
    kids.forEach(k => { k.style.display = '' })
    hiddenItems.value = []
    overflowing.value = false
    return
  }

  // A bar may also hold a title/breadcrumb. Pin those to their natural width
  // while measuring: otherwise they would shrink to absorb the buttons and the
  // row would always look like it fits.
  const pinned = fixed.map(el => {
    const prev = el.style.flex
    el.style.flex = '0 0 auto'
    return { el, prev }
  })
  const fixedWidth =
    fixed.reduce((sum, el) => sum + el.getBoundingClientRect().width, 0) + gap * fixed.length
  const availableWidth = Math.max(0, innerWidth - fixedWidth)

  // ── 1. Which buttons stay inline ──
  // Every button is measured where it can be seen: a button still folded away
  // keeps `display: none`, so unhide the whole row for the read and re-fold it
  // below.
  kids.forEach(k => { k.style.display = '' })
  const widths = kids.map(k => k.getBoundingClientRect().width)

  let visibleCount = kids.length
  if (props.mode === 'menu') {
    const total = widths.reduce((a, b) => a + b, 0) + gap * (kids.length - 1)
    const reserve = designPx(props.moreWidth) + gap
    if (total > availableWidth) {
      // `reserve` must be subtracted FIRST and the per-button loop runs on the
      // remainder. This bar can legitimately end up narrower than one button +
      // the "more" button (the git toolbar lets the pickers keep their names
      // and folds EVERY button) — computing `available` as a floor-at-zero
      // width lied to the loop, which then kept a button that does not fit and
      // squeezed the "more" button itself out of the bar. When not even one
      // button + "more" fits, fold everything: the menu is the only affordance
      // left, and it is the one the user asked for ("buttons first to go").
      const available = availableWidth - reserve
      let used = 0
      visibleCount = 0
      for (let i = 0; i < kids.length; i++) {
        const add = widths[i] + (i > 0 ? gap : 0)
        if (used + add > available) break
        used += add
        visibleCount++
      }
      // At least one button stays — but only when it actually fits TOGETHER
      // with the "more" button. A row of only "more" is not useless, it is the
      // fold-everything state; a row with a button but NO "more" is, because
      // the folded actions are then unreachable.
      if (available >= designPx(props.moreWidth) && visibleCount === 0) visibleCount = 1
    }
    // Hysteresis on the fold boundary.
    //
    // The fold count is a step function of the bar's available width, and that
    // width is not stable: a sibling that sizes itself against the row (a file
    // name, a live transcript title), a webfont swap, or an IME opening moves
    // it a pixel or two at a time. On a boundary those pixels flip the same
    // button in and out of the "more" menu on every frame — the row visibly
    // flickers between "the icons are there" and "the icons are in the menu".
    if (lastFoldCount >= 0 && lastFoldCount !== visibleCount) {
      // The room `n` buttons need, including the "more" button that replaces
      // whatever is still folded. The "more" button takes room whenever it
      // will be rendered: anything still folded, or a host that always shows
      // it (the file header keeps permanent menu entries there).
      const needed = (n: number) => {
        const used = widths.slice(0, n).reduce((a, b) => a + b, 0) + gap * Math.max(0, n - 1)
        return used + (n < kids.length || props.alwaysMore ? reserve : 0)
      }
      if (visibleCount > lastFoldCount) {
        // Promoting one more button only when the extra room is real, not a
        // boundary coincidence: below the band the row keeps the folded state.
        // Demotion stays unconditional — a demoted row never clips, and with
        // the promotion band alone the boundary settles on the folded side.
        if (availableWidth - needed(visibleCount) < FOLD_HYST_PX) visibleCount = lastFoldCount
      }
    }
    lastFoldCount = visibleCount
  }
  kids.forEach((k, i) => { k.style.display = i < visibleCount ? '' : 'none' })

  // ── 1b. Ground truth: does the first button still stick out? ──
  // With `align="end"` the row is justified to flex-end, so any overflow spills
  // out of the START edge — exactly where `overflow: hidden` clips it, and the
  // element still reports scrollWidth === clientWidth, so the browser pretends
  // nothing is wrong. The width arithmetic above is therefore not allowed to be
  // the last word: read the layout back and keep folding until the first
  // visible button is inside the bar. This catches any under-estimate (a
  // measurement taken while the bar was a few pixels wider than it paints).
  if (props.mode === 'menu' && visibleCount > 1) {
    const barRect = root.getBoundingClientRect()
    // Compare real boxes only: a folded button (and a bar that has not been
    // laid out yet, e.g. jsdom or a hidden pane) reports a zero-size rect at
    // 0,0, which would otherwise read as "sticking out" for ever.
    const firstVisible = () => kids.find(k => k.style.display !== 'none')
    let firstRect = firstVisible()?.getBoundingClientRect()
    let guard = kids.length
    while (
      guard-- > 0 &&
      visibleCount > 1 &&
      barRect.width > 0 &&
      !!firstRect &&
      firstRect.width > 0 &&
      firstRect.left < barRect.left - 0.5
    ) {
      visibleCount = Math.max(1, visibleCount - 1)
      kids.forEach((k, i) => { k.style.display = i < visibleCount ? '' : 'none' })
      firstRect = firstVisible()?.getBoundingClientRect()
    }
    // The band above may have kept a button that the real layout says must go:
    // record what was actually painted, or the next pass would compare against
    // a count the row never showed.
    lastFoldCount = visibleCount
  }
  const hidden = kids.slice(visibleCount)
  hiddenEls = hidden
  syncHiddenItems()

  pinned.forEach(({ el, prev }) => { el.style.flex = prev })

  updateScrollState()
}

/**
 * Rebuild the menu rows from the folded buttons.
 *
 * The menu entry's text is the button's own `title` / `aria-label`: with no
 * visible label anywhere, that is the only place the wording lives. That
 * wording can change while the button is folded (a toggle that says "expand
 * all" and later "collapse all"), so the rows cannot be a snapshot taken at
 * the last measure — they are re-read whenever the menu opens and whenever a
 * folded button's title/disabled state changes.
 */
function syncHiddenItems(): void {
  const next = hiddenEls
    .filter(el => el.getAttribute('data-menu-label') || el.getAttribute('title') || el.getAttribute('aria-label'))
    .map((el, i) => {
      const children = props.submenu?.(el) || undefined
      return {
        key: i,
        // `data-menu-label` 是给菜单用的短名字（「运行」）；`title` 是悬停说明，
        // 可能是一整句解释（「还有 2 个问题待处理，配好才能运行」），菜单里只列
        // 短名字，长说明留给点击后的弹框。
        label: el.getAttribute('data-menu-label') || el.getAttribute('title') || el.getAttribute('aria-label') || '',
        iconHtml: el.querySelector('svg')?.outerHTML || '',
        disabled: (el as HTMLButtonElement).disabled === true,
        run: () => el.click(),
        ...(children && children.length > 0 ? { children } : {}),
      }
    })
  // Skip the assignment when nothing visible changed: the attribute observer
  // fires on every Vue patch of these buttons, and rewriting the array would
  // re-render the open menu for nothing.
  const unchanged = next.length === hiddenItems.value.length && next.every((item, i) => {
    const prev = hiddenItems.value[i]
    return item.label === prev.label && item.iconHtml === prev.iconHtml && item.disabled === prev.disabled
  })
  if (!unchanged) hiddenItems.value = next
  if (hiddenItems.value.length === 0 && !props.alwaysMore) menuOpen.value = false
}

function updateScrollState(): void {
  const root = rootRef.value
  if (!root || props.mode !== 'scroll') {
    overflowing.value = false
    return
  }
  overflowing.value = root.scrollWidth > root.clientWidth + 1
  updateFades()
  syncDrag()
}

function syncDrag(): void {
  const root = rootRef.value
  if (!root) return
  if (overflowing.value && !stopDrag) {
    stopDrag = attachDragScroll(root)
    root.addEventListener('pointerdown', onPointerDown)
    root.addEventListener('pointerup', onPointerUp)
    root.addEventListener('pointercancel', onPointerUp)
  } else if (!overflowing.value && stopDrag) {
    stopDrag()
    stopDrag = null
    root.removeEventListener('pointerdown', onPointerDown)
    root.removeEventListener('pointerup', onPointerUp)
    root.removeEventListener('pointercancel', onPointerUp)
    dragging.value = false
  }
}

function onPointerDown(e: PointerEvent): void {
  const root = rootRef.value
  if (!root || !canDragScroll(e.pointerType, e.button, root.scrollWidth, root.clientWidth)) return
  dragging.value = true
}

function onPointerUp(): void {
  dragging.value = false
}

function onScroll(): void {
  if (props.mode === 'scroll') updateFades()
}

// Fades are applied to the track as data attributes so the mask stays in CSS.
function updateFades(): void {
  const root = rootRef.value
  if (!root) return
  root.dataset.fadeLeft = root.scrollLeft > 1 ? '1' : '0'
  root.dataset.fadeRight = root.scrollLeft + root.clientWidth < root.scrollWidth - 1 ? '1' : '0'
}

function schedule(): void {
  if (frame) return
  frame = requestAnimationFrame(() => {
    frame = 0
    measure()
    updateFades()
  })
}

/**
 * The bar's own box changed. Shrinks are ALWAYS honoured, even 1px ones.
 *
 * The width can creep down in sub-2px steps (a webfont swapping in, fractional
 * layout), and a dead-band swallowed every step: the fold decision stayed the
 * one made for a bar a few pixels wider, so the row overflowed — and because
 * `align="end"` pushes overflow past the START edge, the first button was
 * silently clipped (measured: 7 buttons kept where only 6 fit, `scrollWidth`
 * still reporting "no overflow").
 *
 * Growth keeps the old hysteresis: growing by a pixel or two never uncovers
 * anything, and skipping it avoids re-measuring through sub-pixel jitter.
 * measure() is rAF-batched, so honouring every shrink costs one pass a frame.
 */
function onResize(): void {
  const root = rootRef.value
  const width = root ? usableWidth(root) : 0
  if (lastWidth >= 0 && width >= lastWidth && width - lastWidth < 2) return
  lastWidth = width
  schedule()
}

function runItem(item: HiddenItem): void {
  menuOpen.value = false
  item.run()
}

/** A row with a second level opens it; every other row acts immediately. */
function onItemClick(item: HiddenItem): void {
  if (item.children && item.children.length > 0) {
    activeSub.value = item
    return
  }
  runItem(item)
}

function runChild(child: MenuChild): void {
  menuOpen.value = false
  child.run()
}

onMounted(() => {
  measure()
  updateFades()
  lastWidth = rootRef.value ? usableWidth(rootRef.value) : -1
  if (typeof ResizeObserver !== 'undefined' && rootRef.value) {
    observer = new ResizeObserver(onResize)
    observer.observe(rootRef.value)
  }
  if (typeof MutationObserver !== 'undefined' && rootRef.value) {
    childObserver = new MutationObserver(() => schedule())
    childObserver.observe(rootRef.value, { childList: true })
    // A folded button's title / disabled state can change while it is out of
    // sight; the open menu must follow instead of keeping the old wording.
    labelObserver = new MutationObserver(() => {
      if (hiddenEls.length) syncHiddenItems()
    })
    labelObserver.observe(rootRef.value, {
      attributes: true,
      subtree: true,
      attributeFilter: ['title', 'aria-label', 'disabled', 'data-menu-label'],
    })
  }
})

onBeforeUnmount(() => {
  observer?.disconnect()
  observer = null
  childObserver?.disconnect()
  childObserver = null
  labelObserver?.disconnect()
  labelObserver = null
  if (frame) cancelAnimationFrame(frame)
  stopDrag?.()
  stopDrag = null
  const root = rootRef.value
  root?.removeEventListener('pointerdown', onPointerDown)
  root?.removeEventListener('pointerup', onPointerUp)
  root?.removeEventListener('pointercancel', onPointerUp)
})

// Conditional buttons appear/disappear WITHOUT resizing the bar, so the
// ResizeObserver never fires for them. A `watch` on a computed child count does
// not work either: reading the DOM inside the getter tracks nothing reactive.
// A MutationObserver is what actually sees the slot content change.
let childObserver: MutationObserver | null = null
let labelObserver: MutationObserver | null = null
</script>

<style scoped>
.ab {
  display: flex;
  align-items: center;
  /* No `min-width` here — not even `auto`. Any value on this scoped rule
     outranks the shared per-size floors in web/css/components.css
     (`.ab--header` / `.ab--bar` declare "one button + the more button"), so a
     literal here silently disabled that floor: measured on a 390px phone, the
     git toolbar's ActionBar shrank to 55px and the whole row of buttons was
     pushed out of the panel. The default (no declaration) is `auto`, which is
     exactly what the custom-size bars want, and the size-class floors win. */
  overflow: hidden;
}
/* Right-aligned bars (detail headers) hug the trailing edge; the "more" button
   then sits last, which is where the eye already looks for it. */
.ab--end {
  justify-content: flex-end;
}

/* Scroll mode: the row itself scrolls; buttons are never hidden. */
.ab--scroll {
  overflow-x: auto;
  overflow-y: hidden;
  scrollbar-width: none;
  /* Always start at the scroll origin. With `justify-content: flex-end` the
     overflow lands on the START side, where the scrollport cannot reach it —
     measured: the element even reports scrollWidth === clientWidth, so the
     first buttons are clipped and no amount of scrolling brings them back.
     A scroll row therefore ignores `align`. */
  justify-content: flex-start;
}
.ab--scroll::-webkit-scrollbar {
  display: none;
}
.ab--scroll.ab--overflowing {
  cursor: grab;
}
.ab--scroll.ab-dragging {
  cursor: grabbing;
  user-select: none;
}

/* Fade the side that still has content behind it. A mask, not an overlay: the
   bars sit on translucent surfaces (wallpaper), so a painted gradient would show
   a second colour. */
.ab--scroll[data-fade-left='1'] {
  -webkit-mask-image: linear-gradient(to right, transparent 0, #000 calc(20 * var(--dp)));
  mask-image: linear-gradient(to right, transparent 0, #000 calc(20 * var(--dp)));
}
.ab--scroll[data-fade-right='1'] {
  -webkit-mask-image: linear-gradient(to left, transparent 0, #000 calc(20 * var(--dp)));
  mask-image: linear-gradient(to left, transparent 0, #000 calc(20 * var(--dp)));
}
.ab--scroll[data-fade-left='1'][data-fade-right='1'] {
  -webkit-mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 calc(20 * var(--dp)),
    #000 calc(100% - 20 * var(--dp)),
    transparent 100%
  );
  mask-image: linear-gradient(
    to right,
    transparent 0,
    #000 calc(20 * var(--dp)),
    #000 calc(100% - 20 * var(--dp)),
    transparent 100%
  );
}

/* Shape (height, radius) and colour come from the shared ActionBar rules in
   web/css/components.css — they must match the row's buttons, and a scoped rule
   here would be a second copy of the same numbers. */
.ab-more {
  display: flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  padding: 0 calc(6 * var(--dp));
  border: none;
  background: transparent;
  color: var(--text-secondary);
  cursor: pointer;
}
@media (hover: hover) {
  .ab-more:hover {
    background: color-mix(in srgb, var(--text-primary) 12%, transparent);
  }
}

</style>
