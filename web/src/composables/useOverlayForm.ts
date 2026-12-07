import { usePlatformDetect } from './usePlatformDetect'

/**
 * Which shape an anchored overlay takes.
 *
 * `card` — a floating card next to the thing that was clicked (wide screens,
 *          fine pointer: there is room to keep the conversation visible).
 * `sheet` — a bottom drawer / centred card (touch or narrow viewport: a floating
 *          card would be tiny, or would cover the very thing it describes).
 */
export type OverlayForm = 'card' | 'sheet'

/**
 * Is this a touch-or-narrow environment, i.e. should overlays open as a drawer?
 *
 * Three independent signals, any of which is enough:
 *   - the INPUT axis (`isTouchPrimary`): primary pointer is coarse
 *   - the VIEWPORT axis: narrower than 768 CSS px, where a floating card has no
 *     room to sit beside its anchor
 *   - a live media query, which catches hybrids the axes were read before
 *     (a convertible whose touchscreen becomes primary after load)
 *
 * Extracted from `useCodeLinkPreview`, which had this exact decision inline and
 * was the only thing that knew it. The commit-hash card needs the same answer,
 * so it lives here now and both call it — a second copy is how the two surfaces
 * end up disagreeing about what a phone is.
 */
export function isTouchEnvironment(isTouchPrimary: boolean): boolean {
    if (typeof window === 'undefined') return false
    if (isTouchPrimary) return true
    if (typeof window.innerWidth === 'number' && window.innerWidth < 768) return true
    if (typeof window.matchMedia !== 'undefined') {
        if (window.matchMedia('(hover: none), (pointer: coarse)').matches) return true
    }
    return false
}

/** The form to open with, given the input axis. */
export function overlayFormFor(isTouchPrimary: boolean): OverlayForm {
    return isTouchEnvironment(isTouchPrimary) ? 'sheet' : 'card'
}

/**
 * Composable form of the two helpers above, bound to the live platform axes.
 *
 * Both answers are functions, not refs, on purpose: the form is decided ONCE
 * when an overlay opens and then held in that overlay's own state. A reactive
 * ref would let a resize mid-read swap a card into a drawer under the user's
 * cursor.
 */
export function useOverlayForm() {
    const { isTouchPrimary } = usePlatformDetect()
    return {
        /** True when overlays should open as a drawer. */
        isTouchDevice: (): boolean => isTouchEnvironment(isTouchPrimary.value),
        /** Which shape to open with right now. */
        form: (): OverlayForm => overlayFormFor(isTouchPrimary.value),
    }
}
