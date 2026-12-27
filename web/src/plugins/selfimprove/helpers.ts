import type {
  ManagedSkill,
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

/** Group memories into 全局级 first, then 项目级 (design 7.10). */
export function groupMemories(items: MemoryEntry[]): { global: MemoryEntry[]; project: MemoryEntry[] } {
  return {
    global: items.filter((m) => m.scope === 'global'),
    project: items.filter((m) => m.scope !== 'global'),
  }
}

/**
 * How a list is ordered. 'default' keeps whatever order the server sent (the
 * order things were written), 'recent' puts the newest first so a fresh entry
 * is at the top of its group instead of buried at the bottom.
 */
export type SortMode = 'default' | 'recent'

function timeOf(value?: string | null): number {
  if (!value) return 0
  const t = new Date(value).getTime()
  return Number.isNaN(t) ? 0 : t
}

/**
 * Order memories for display. 'recent' = newly added first (created_at desc);
 * a missing/unreadable timestamp sorts last. Stable, so equal stamps keep the
 * server's order.
 */
export function sortMemories(items: MemoryEntry[], mode: SortMode): MemoryEntry[] {
  if (mode !== 'recent') return items
  return [...items].sort((a, b) => timeOf(b.created_at) - timeOf(a.created_at))
}

/**
 * Order skills for display. 'recent' = most recently changed first (the
 * SKILL.md mtime the server reports as updatedAt); skills without a readable
 * timestamp sort last.
 */
export function sortSkills(items: ManagedSkill[], mode: SortMode): ManagedSkill[] {
  if (mode !== 'recent') return items
  return [...items].sort((a, b) => timeOf(b.updatedAt) - timeOf(a.updatedAt))
}
