import { computed, inject, onUnmounted, provide, ref, type ComputedRef, type InjectionKey, type Ref } from 'vue'

/**
 * The settings page's persistent footer: the one bar at the bottom of the
 * panel that never scrolls away.
 *
 * A settings panel's bottom actions (分组面板的保存/测试、专家详情的操作行…) used
 * to sit at the end of the scrolling body, so on a long page they were out of
 * reach exactly when the user needed them. The shell now owns one footer and a
 * panel Teleports its action row into it — the same pattern the dialog footer
 * uses (`footerEl` on ConfirmCard / SecretCard).
 *
 * A panel mounted OUTSIDE the settings page (a drawer, a unit test) injects
 * nothing, gets a null target, and its `Teleport :disabled` keeps the row inline
 * exactly as before — so the row still has a single markup source.
 */
export interface SettingsPanelFooterApi {
  /** Teleport target inside the shell's footer; null until the footer mounts. */
  target: Ref<HTMLElement | null>
  /** How many panels currently contribute footer content. */
  count: Ref<number>
  register: () => void
  unregister: () => void
}

const KEY: InjectionKey<SettingsPanelFooterApi> = Symbol('settings-panel-footer')

export function provideSettingsPanelFooter(): SettingsPanelFooterApi {
  const target = ref<HTMLElement | null>(null)
  const count = ref(0)
  const api: SettingsPanelFooterApi = {
    target,
    count,
    register: () => { count.value += 1 },
    unregister: () => { count.value = Math.max(0, count.value - 1) },
  }
  provide(KEY, api)
  return api
}

/**
 * Called by a panel that wants its action row in the shell footer.
 * `disabled` keeps the row inline (a drawer has its own footer slot).
 */
export function useSettingsPanelFooter(disabled = false): { target: ComputedRef<HTMLElement | null> } {
  const api = inject(KEY, null)
  const active = api !== null && !disabled
  if (active) {
    api.register()
    onUnmounted(api.unregister)
  }
  const target = computed(() => (active ? api.target.value : null))
  return { target }
}
