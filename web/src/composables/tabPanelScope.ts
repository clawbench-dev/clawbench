import { computed, inject, type ComputedRef, type InjectionKey } from 'vue'

/**
 * Tab-panel scope for teleported overlays.
 *
 * TabPanel keeps its subtree mounted with `v-show`, but BottomSheet /
 * ModalDialog teleport their DOM to <body>, so hiding the panel does nothing to
 * them. Every caller used to have to remember `useTabDrawer`, which was missed
 * repeatedly (most visibly on the settings page's many drawers).
 *
 * TabPanel provides its active state here instead; the overlay components inject
 * it and gate/close automatically. Explicit useTabDrawer callers keep working:
 * their `effectiveOpen` already turns false while away, so the overlay sees the
 * same inactive state and does not emit an extra close (restore semantics stay
 * intact).
 */
export interface TabPanelScope {
  /** The tab id this panel represents. */
  tabId: string
  /** True while this panel is the visible one. */
  active: ComputedRef<boolean>
}

export const TAB_PANEL_SCOPE: InjectionKey<TabPanelScope> = Symbol('tabPanelScope')

/**
 * Read the nearest TabPanel scope. Outside a TabPanel (global overlays in
 * App.vue, share view, unit tests) there is no scope and overlays behave as
 * before: always active.
 */
export function useTabPanelScope() {
  const scope = inject(TAB_PANEL_SCOPE, null)
  const active = computed(() => scope?.active.value ?? true)
  return { scope, active }
}
