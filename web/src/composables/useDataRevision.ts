import { ref, watch } from 'vue'

/**
 * "The data behind this view may have changed" — one bus for every left-dock
 * panel, every embedded app page and every chat card.
 *
 * Why a bus instead of per-feature events: an AI turn can change things through
 * paths the platform never sees (it calls a hosted app's own HTTP API, or runs a
 * shell command that rewrites files). The honest signal the server can give is
 * "this project may have changed". Pages subscribe to the scopes they show and
 * refetch — they never have to know *why* it changed.
 *
 * Scopes:
 *   project        anything in the current project (every finished AI turn)
 *   files          files in the project
 *   tasks          scheduled tasks
 *   selfimprove    the self-improvement queue (a summary run adds suggestions)
 *   app:<id>       one hosted app's own data
 *
 * A refetch triggered by this bus must be cheap and idempotent: it runs after
 * every turn, and it must not steal focus, reset scroll or clear what the user
 * is typing.
 */

// 每个范围一个计数器。"这个范围变了第几次"。
//
// 刻意**不放**在应用那棵树里：它会被大量组件订阅，放进应用树会让每次变化都
// 触发全量渲染。这里用独立的一组 ref，watch 只读它。
const revisions = ref<Record<string, number>>({})

/** Scope name. Known ones are listed for autocomplete; `app:<id>` is open-ended. */
export type DataScope = 'project' | 'files' | 'tasks' | 'selfimprove' | (string & {})

/** Marks one or more scopes as changed. Empty names are ignored. */
export function bumpDataRevision(...scopes: Array<DataScope | '' | null | undefined>): void {
  const next = { ...revisions.value }
  let changed = false
  for (const scope of scopes) {
    if (!scope) continue
    next[scope] = (next[scope] || 0) + 1
    changed = true
  }
  if (changed) revisions.value = next
}

/** Current counter for a scope (0 = never bumped). */
export function dataRevision(scope: DataScope): number {
  return revisions.value[scope] || 0
}

/** Convenience: the scope name for one hosted app's own data. */
export function appDataScope(appId: string): string {
  return `app:${appId}`
}

/**
 * Calls `refresh` whenever any of `scopes` changes. Does NOT call it once on
 * registration — a panel's initial load belongs to the panel.
 *
 * Returns a stop function (Vue also stops it automatically at unmount).
 */
export function useDataRefresh(scopes: DataScope[], refresh: () => void): () => void {
  const list = scopes.filter(Boolean)
  if (list.length === 0) return () => {}
  return watch(
    () => list.map((scope) => dataRevision(scope)).join(','),
    () => refresh(),
  )
}

/** Test helper: forget every revision so cases start from a clean bus. */
export function resetDataRevisionForTest(): void {
  revisions.value = {}
}
