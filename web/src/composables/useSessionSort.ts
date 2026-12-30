/**
 * Session list sort preferences (per device, localConfig-backed).
 *
 * Two independent knobs live in the footer's sort menu:
 *   - `sessionSortMode`: 'recent' (last activity) | 'created' | 'manual' (drag order)
 *   - `sessionHideEmpty`: drop sessions with no messages from the list
 *
 * Both are sent to the server as `sort=` / `hide_empty=` so the project list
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

export function hideEmptyEnabled(): boolean {
  return localConfig.sessionHideEmpty === true
}

export function setSessionSortMode(mode: SessionSortMode): void {
  setLocalConfig('sessionSortMode', mode)
}

export function setHideEmpty(enabled: boolean): void {
  setLocalConfig('sessionHideEmpty', enabled)
}

/** Reactive sort spec for components and fetch builders. */
export function useSessionSort() {
  const mode = computed<SessionSortMode>(() => currentSessionSortMode())
  const hideEmpty = computed(() => hideEmptyEnabled())
  return {
    mode,
    hideEmpty,
    /** Query params for the list endpoints. */
    params: computed(() => ({
      sort: mode.value,
      ...(hideEmpty.value ? { hide_empty: '1' } : {}),
    })),
  }
}
