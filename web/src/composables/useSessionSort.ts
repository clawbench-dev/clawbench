/**
 * Session list sort preferences (per device, localConfig-backed).
 *
 * Two independent knobs live in the footer's sort menu:
 *   - `sessionSortMode`: 'recent' (last activity) | 'created' | 'manual' (drag order)
 *   - `sessionSortEmptyLast`: push sessions with no messages to the bottom
 *
 * Both are sent to the server as `sort=` / `empty_last=` so the project list
 * and the global list share one ordering (and pagination stays correct).
 */
import { computed } from 'vue'
import { localConfig, setLocalConfig } from '@/composables/useSettingsConfig'

export type SessionSortMode = 'recent' | 'created' | 'manual'

export const SESSION_SORT_MODES: SessionSortMode[] = ['recent', 'created', 'manual']

/** Current sort mode, falling back to recent for unknown stored values. */
export function currentSessionSortMode(): SessionSortMode {
  const v = String(localConfig.sessionSortMode ?? 'recent')
  return (SESSION_SORT_MODES as string[]).includes(v) ? (v as SessionSortMode) : 'recent'
}

export function emptyLastEnabled(): boolean {
  return localConfig.sessionSortEmptyLast !== false
}

export function setSessionSortMode(mode: SessionSortMode): void {
  setLocalConfig('sessionSortMode', mode)
}

export function setEmptyLast(enabled: boolean): void {
  setLocalConfig('sessionSortEmptyLast', enabled)
}

/** Reactive sort spec for components and fetch builders. */
export function useSessionSort() {
  const mode = computed<SessionSortMode>(() => currentSessionSortMode())
  const emptyLast = computed(() => emptyLastEnabled())
  return {
    mode,
    emptyLast,
    /** Query params for the list endpoints. */
    params: computed(() => ({
      sort: mode.value,
      ...(emptyLast.value ? { empty_last: '1' } : {}),
    })),
  }
}
