/**
 * Independent font-size preferences for reading surfaces (chat messages and
 * file previews).
 *
 * They are separate from the global `--ui-scale`: the global scale resizes the
 * whole layout (controls, spacing, every page), while these two only multiply
 * the typography tokens inside chat message bodies and file preview content.
 * Both are stored as plain local preferences (see `useSettingsConfig`), and
 * applied as CSS custom properties on <html> so every reading surface follows
 * without prop drilling.
 */

/** Lowest factor the sliders offer (50%). */
export const CONTENT_FONT_SCALE_MIN = 0.5

/** Highest factor the sliders offer (200%). */
export const CONTENT_FONT_SCALE_MAX = 2

/** Slider step (10 percentage points). */
export const CONTENT_FONT_SCALE_STEP = 0.1

/** Default factor — matches the existing 100% look. */
export const CONTENT_FONT_SCALE_DEFAULT = 1

/**
 * Clamp and snap a stored value to the slider grid.
 *
 * Anything unusable (missing, NaN, <= 0) falls back to 1 so a corrupt stored
 * value cannot blank the content.
 */
export function resolveContentFontScale(value: unknown): number {
  const n = Number(value)
  if (!Number.isFinite(n) || n <= 0) return CONTENT_FONT_SCALE_DEFAULT
  const clamped = Math.min(Math.max(n, CONTENT_FONT_SCALE_MIN), CONTENT_FONT_SCALE_MAX)
  const steps = Math.round((clamped - CONTENT_FONT_SCALE_MIN) / CONTENT_FONT_SCALE_STEP)
  const snapped = CONTENT_FONT_SCALE_MIN + steps * CONTENT_FONT_SCALE_STEP
  return Number(Math.min(Math.max(snapped, CONTENT_FONT_SCALE_MIN), CONTENT_FONT_SCALE_MAX).toFixed(2))
}

/**
 * Write both content font scales to <html>. Safe outside a browser (tests/SSR):
 * a missing document is a no-op.
 */
export function applyContentFontScales(chat: unknown, file: unknown): void {
  try {
    const el = document.documentElement
    if (!el) return
    el.style.setProperty('--chat-font-scale', String(resolveContentFontScale(chat)))
    el.style.setProperty('--file-font-scale', String(resolveContentFontScale(file)))
  } catch {
    // No DOM (SSR / bare unit test): nothing to apply.
  }
}
