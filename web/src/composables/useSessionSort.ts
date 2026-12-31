/**
 * Session list sort preferences (per device, localConfig-backed).
 *
 * Two independent knobs live in the footer's sort menu:
 *   - `sessionSortMode`: 'recent' (last activity) | 'created' | 'manual' (drag order)
 *   - `sessionHideEmpty`: drop sessions with no messages from the list
 * plus a global-list-only `sessionGroupByProject`: split the list into project
 * groups (this project first, the rest by most recent activity) and keep the
 * chosen sort inside each group.
 *
 * The first two are sent to the server as `sort=` / `hide_empty=` so the
 * project list and the global list share one ordering (and pagination stays
 * correct). `group_by_project=1` is appended by the global list alone
 * (useCrossProjectSessions) — the project list is already a single project.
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

export function groupByProjectEnabled(): boolean {
  return localConfig.sessionGroupByProject === true
}

export function setSessionSortMode(mode: SessionSortMode): void {
  setLocalConfig('sessionSortMode', mode)
}

export function setHideEmpty(enabled: boolean): void {
  setLocalConfig('sessionHideEmpty', enabled)
}

export function setGroupByProject(enabled: boolean): void {
  setLocalConfig('sessionGroupByProject', enabled)
}

/** Reactive sort spec for components and fetch builders. */
export function useSessionSort() {
  const mode = computed<SessionSortMode>(() => currentSessionSortMode())
  const hideEmpty = computed(() => hideEmptyEnabled())
  const groupByProject = computed(() => groupByProjectEnabled())
  return {
    mode,
    hideEmpty,
    groupByProject,
    /** Query params for the list endpoints. */
    params: computed(() => ({
      sort: mode.value,
      ...(hideEmpty.value ? { hide_empty: '1' } : {}),
    })),
  }
}
