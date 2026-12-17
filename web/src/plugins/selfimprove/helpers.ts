import type {
  MemoryEntry,
  MemoryKind,
  MemoryScope,
} from '@/plugins/selfimprove/types'

/**
 * Pure display helpers for the self-improvement panel.
 *
 * Kept out of the .vue files so the display logic (grouping, staleness,
 * labels) is unit-testable without mounting the whole panel.
 */

export type PanelTab = 'memory' | 'skill'

/** i18n key for a memory entry's kind (preference / fact / environment). */
export function memoryKindKey(kind: MemoryKind): string {
  return `selfImprove.memory.kind.${kind}`
}

/** i18n key for a memory scope (global / project). */
export function memoryScopeKey(scope: MemoryScope): string {
  return `selfImprove.scope.${scope}`
}

/**
 * i18n key for who deleted an entry: the user's own click or the review agent.
 * Entries deleted before the field existed have no label at all.
 */
export function deletedByKey(by?: string): string {
  if (by === 'user') return 'selfImprove.deleted.byUser'
  if (by === 'ai') return 'selfImprove.deleted.byAI'
  return 'selfImprove.deleted.byUnknown'
}

/**
 * "久未确认" (design 8.5): no confirmation for this many days. It only changes
 * what the list SHOWS — nothing is demoted or deleted automatically.
 */
export const STALE_DAYS = 90

export function isStale(entry: MemoryEntry, now: number = Date.now()): boolean {
  const last = entry.last_confirmed_at || entry.applied_at || entry.created_at
  if (!last) return false
  const t = new Date(last).getTime()
  if (Number.isNaN(t)) return false
  return now - t > STALE_DAYS * 24 * 60 * 60 * 1000
}

/** Group memories into 全局 first, then 本项目 (design 7.10). */
export function groupMemories(items: MemoryEntry[]): { global: MemoryEntry[]; project: MemoryEntry[] } {
  return {
    global: items.filter((m) => m.scope === 'global'),
    project: items.filter((m) => m.scope !== 'global'),
  }
}
