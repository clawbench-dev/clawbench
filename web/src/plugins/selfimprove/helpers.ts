import type {
  MemoryEntry,
  MemoryKind,
  MemoryScope,
  SkillHistory,
} from '@/plugins/selfimprove/types'

/**
 * Pure display helpers for the self-improvement panel.
 *
 * Kept out of the .vue files so the parts most likely to regress — which range
 * of a version list a "退回上一版" targets, or how a diff line is classified —
 * are unit-testable without mounting the whole panel.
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

/** The version a group-header "退回上一版" should restore. */
export interface RevertTarget {
  /** The version being restored. */
  versionId: string
  /** The current version it replaces (what the user sees now). */
  currentVersionId: string
}

/**
 * The "退回上一版" target for a skill group, or null when there is nothing to
 * go back to.
 *
 * `versions` is newest-first (server order). "上一版" is the version that comes
 * after the CURRENT one in that list — i.e. the one before it in time. A skill
 * with only its first version has no previous state, so the action is hidden
 * rather than offered and then rejected server-side.
 */
export function previousVersionOf(versions: SkillHistory['versions']): RevertTarget | null {
  if (!versions || versions.length < 2) return null
  let currentIdx = versions.findIndex((v) => v.current)
  if (currentIdx < 0) currentIdx = 0 // no explicit current ⇒ newest is current
  const previous = versions[currentIdx + 1]
  if (!previous) return null
  return { versionId: previous.id, currentVersionId: versions[currentIdx].id }
}

export function diffLineClass(type: string): string {
  switch (type) {
    case 'add':
      return 'diff-line diff-line--add'
    case 'del':
      return 'diff-line diff-line--del'
    default:
      return 'diff-line diff-line--ctx'
  }
}

/** Badge label key for a history version's kind. */
export function versionBadgeKey(kind: string): string {
  switch (kind) {
    case 'revert':
      return 'selfImprove.skill.history.kind.revert'
    case 'revert-backup':
      return 'selfImprove.skill.history.kind.backup'
    case 'manual':
      return 'selfImprove.skill.history.kind.manual'
    default:
      return 'selfImprove.skill.history.kind.apply'
  }
}
