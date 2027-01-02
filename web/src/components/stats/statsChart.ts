import { WIDE_SCREEN_MIN_WIDTH } from '@/composables/useWideScreenLayout'

/** Read theme colors live from CSS variables so charts match the UI theme. */
export function resolveStatsPalette() {
  const read = (name: string, fallback: string): string => {
    try {
      const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim()
      return v || fallback
    } catch {
      return fallback
    }
  }
  return {
    accent: read('--accent-color', '#4f8cff'),
    text: read('--text-primary', '#1f2328'),
    textSecondary: read('--text-secondary', '#656d76'),
    axisLine: read('--border-color', '#d0d7de'),
    surface: read('--bg-primary', '#ffffff'),
    surfaceAlt: read('--bg-secondary', '#f8f9fa'),
  }
}

/** Thin-bar geometry shared by the stats tab charts. */
export const BAR_MAX_WIDTH = 4

type StatsPalette = ReturnType<typeof resolveStatsPalette>

/**
 * Style for the value printed at the end of a horizontal bar. The bar charts
 * draw a full-width track behind the bar, so the label has to be painted over
 * it with the card's own surface colour.
 */
export function barValueLabelStyle(p: StatsPalette, surface: string, formatter: (v: number) => string) {
  return {
    show: true,
    position: 'right' as const,
    color: p.textSecondary,
    fontSize: 10,
    backgroundColor: surface,
    padding: [1, 3],
    formatter: (pp: unknown) => formatter((pp as { value: number }).value),
  }
}

/**
 * Whether we are on a narrow (mobile) viewport, using the app's wide-screen
 * threshold so every chart shares the same split.
 */
export function isNarrowScreen(): boolean {
  try {
    return typeof window === 'undefined' || window.innerWidth < WIDE_SCREEN_MIN_WIDTH
  } catch {
    return false
  }
}
