/**
 * Viewport clamping for the shared `.context-menu` (position: fixed, teleported
 * to <body>).
 *
 * The menu is painted at the raw click/anchor coordinates, so anything opened
 * near the right or bottom edge (the ⋮ button of a card in a narrow panel, the
 * last row of a long list) hangs off the screen. Every consumer has to clamp —
 * this module is the ONE place that does the arithmetic, so a new menu cannot
 * forget it again (the workflow list did, and its menu was cut off on phones).
 *
 * Coordinates and viewport are in the same space as `getBoundingClientRect()`
 * (see utils/viewportCoords.ts), so the comparison is zoom-consistent.
 */

import { getZoomedViewport } from '@/utils/viewportCoords'

/** Minimum gap kept between the menu and every viewport edge (CSS px). */
export const CONTEXT_MENU_EDGE_PAD = 8

export interface MenuPoint {
  x: number
  y: number
}

export interface MenuSize {
  width: number
  height: number
}

export interface MenuViewport {
  width: number
  height: number
}

/**
 * Clamp `pos` so a `size`-sized box stays inside `viewport` with `pad` on all
 * sides. When the box is larger than the viewport (a tall scrollable menu on a
 * short screen) the upper bound goes negative; `Math.max(pad, …)` then pins the
 * box's top/left on screen and the CSS `max-height` + scroll absorbs the rest.
 */
export function clampMenuPosition(
  pos: MenuPoint,
  size: MenuSize,
  viewport: MenuViewport,
  pad: number = CONTEXT_MENU_EDGE_PAD,
): MenuPoint {
  return {
    x: Math.max(pad, Math.min(pos.x, viewport.width - size.width - pad)),
    y: Math.max(pad, Math.min(pos.y, viewport.height - size.height - pad)),
  }
}

/**
 * Clamp a point against the rendered menu element.
 *
 * `offsetWidth` / `offsetHeight` are read AFTER the menu is painted, and the
 * global `.context-menu` rule caps `max-height` at the viewport — so `height`
 * here is already the capped (scrollable) height, and fitting it inside the
 * viewport is what keeps the LAST row reachable. Without the cap this
 * arithmetic broke on tall menus: `viewportH - height - pad` went negative,
 * `Math.max(pad, …)` pinned `y` to 8, and the bottom hung off the screen.
 *
 * Returns `pos` unchanged when the menu element is not rendered yet.
 */
export function clampMenuToViewport(
  pos: MenuPoint,
  menu: Element | null,
  pad: number = CONTEXT_MENU_EDGE_PAD,
): MenuPoint {
  if (!menu) return pos
  return clampMenuPosition(
    pos,
    { width: (menu as HTMLElement).offsetWidth, height: (menu as HTMLElement).offsetHeight },
    getZoomedViewport(),
    pad,
  )
}

/**
 * Find the currently visible teleported context menu. Menus are rendered with
 * `v-if` + the shared `.context-menu.visible` class; only one is open at a time.
 */
export function visibleContextMenu(): HTMLElement | null {
  return document.querySelector<HTMLElement>('.context-menu.visible')
}
