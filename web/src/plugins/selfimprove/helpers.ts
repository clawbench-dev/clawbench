import type {
  MemoryAction,
  MemoryEntry,
  MemoryKind,
  MemoryScope,
  MemorySource,
  SkillHistory,
  Suggestion,
  SuggestionType,
} from '@/plugins/selfimprove/types'

/**
 * Pure display helpers for the self-improvement panel.
 *
 * Kept out of the .vue files so the parts most likely to regress — which range
 * of a version list a "退回上一版" targets, or how a diff line is classified —
 * are unit-testable without mounting the whole panel.
 */

export type PanelTab = 'pending' | 'agreed' | 'rejected' | 'memory' | 'skill'

/** The 全部 / 只看记忆 / 只看技能 filter above the suggestion lists. */
export type TypeFilter = 'all' | 'memory' | 'skill'

/** A suggestion's type, with pre-memory records (no `type`) read as skills. */
export function suggestionType(s: Suggestion): SuggestionType {
  return s.type === 'memory' ? 'memory' : 'skill'
}

export function filterByType(items: Suggestion[], filter: TypeFilter): Suggestion[] {
  if (filter === 'all') return items
  return items.filter((s) => suggestionType(s) === filter)
}

/** A memory suggestion's action, with older records read as plain additions. */
export function suggestionAction(s: Suggestion): MemoryAction {
  return s.action ?? 'add'
}

/** Whether this action replaces/absorbs existing entries (needs 旧 → 新). */
export function actionShowsReplacement(action: MemoryAction): boolean {
  return action === 'revise' || action === 'merge'
}

/** i18n key for a suggestion's type badge. */
export function typeBadgeKey(type: SuggestionType): string {
  return `selfImprove.type.${type}`
}

/** i18n key for a memory suggestion's action badge. */
export function actionKey(action: MemoryAction): string {
  return `selfImprove.action.${action}`
}

/** i18n key for a memory entry's kind (preference / fact / environment). */
export function memoryKindKey(kind: MemoryKind): string {
  return `selfImprove.memory.kind.${kind}`
}

/** i18n key for a memory scope (global / project). */
export function memoryScopeKey(scope: MemoryScope): string {
  return `selfImprove.scope.${scope}`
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

/** Suggestion rows that belong in the "待审" tab. */
export function pendingRows(items: Suggestion[]): Suggestion[] {
  return items.filter((s) => s.status === 'pending' || s.status === 'writing')
}

/**
 * The number on each status capsule. It is computed from the rows on screen,
 * NOT from the server total: a type filter is a view of the same rows, so a
 * filtered list that still says "待审 7" while showing 2 is a lie.
 */
export function tabCounts(items: Suggestion[]): { pending: number; agreed: number; rejected: number } {
  let pending = 0
  let agreed = 0
  let rejected = 0
  for (const s of items) {
    if (s.status === 'pending' || s.status === 'writing') pending++
    else if (s.status === 'agreed') agreed++
    else if (s.status === 'rejected') rejected++
  }
  return { pending, agreed, rejected }
}

/**
 * Session pointers behind a suggestion's 「依据」. A skill suggestion carries
 * several; a memory suggestion carries exactly one (`memorySource`).
 */
export function suggestionSources(s: Suggestion): MemorySource[] {
  if (s.memorySource?.session_id) return [s.memorySource]
  return Array.isArray(s.sources) ? s.sources : []
}

/**
 * Default tick state for a pending row: facts are worth a bulk accept, guesses
 * are not (design 4.3/4.4) — an un-evidenced proposal is the one most likely to
 * be wrong, so it must be an explicit opt-in.
 */
export function defaultChecked(s: Suggestion): boolean {
  return s.confidence !== 'guess' && s.status === 'pending'
}

/** A "全选采纳" that skips guesses: only what the bulk button should send. */
export function bulkAcceptIds(items: Suggestion[], checked: ReadonlySet<string>): string[] {
  return items.filter((s) => checked.has(s.id) && s.status === 'pending').map((s) => s.id)
}

/** CSS class for one diff line: add → green, del → red, ctx → muted. */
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
