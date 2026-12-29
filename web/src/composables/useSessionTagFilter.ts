/**
 * Session tag filter state (shared module-level singleton).
 *
 * The tag filter control lives in the list footer (`SessionListFooter`), while
 * the list itself (`SessionList`) owns the fetch. Both need the same state, and
 * the sidebar and the mobile drawer mount their own SessionList, so the state
 * is a module singleton — the same pattern as `useCrossProjectSessions`.
 *
 * Two independent selections, one per scope, so switching between the project
 * view and the global view never carries a filter across:
 *   - `projectTagFilter` — the project list's `tag=` param
 *   - `globalTagFilter`  — the global list's `tag=` param (also its fetch key)
 *
 * `tagFilterTags` is the in-use tag set of the scope currently displayed, with
 * session counts (GET /api/ai/session/tags?inUse=1). The footer's filter button
 * only exists while there is at least one such tag.
 */
import { ref } from 'vue'

export interface SessionTagInUse {
  name: string
  scope?: string
  count?: number
}

/** In-use tags of the displayed scope (project or global). */
export const tagFilterTags = ref<SessionTagInUse[]>([])

/** Applied filter in the project view ('' = no filter). */
export const projectTagFilter = ref('')

/** Applied filter in the global view ('' = no filter). */
export const globalTagFilter = ref('')

/** @internal Reset all state — for tests only. */
export function resetSessionTagFilterForTest(): void {
  tagFilterTags.value = []
  projectTagFilter.value = ''
  globalTagFilter.value = ''
}
