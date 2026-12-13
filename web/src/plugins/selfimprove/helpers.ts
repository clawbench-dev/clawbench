import type { SkillHistory, Suggestion } from '@/plugins/selfimprove/types'

/**
 * Pure display helpers for the self-improvement panel.
 *
 * Kept out of the .vue files so the parts most likely to regress — which range
 * of a version list a "退回上一版" targets, or how a diff line is classified —
 * are unit-testable without mounting the whole panel.
 */

export type PanelTab = 'pending' | 'agreed' | 'rejected' | 'history'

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
      return 'selfImprove.history.kind.revert'
    case 'revert-backup':
      return 'selfImprove.history.kind.backup'
    case 'manual':
      return 'selfImprove.history.kind.manual'
    default:
      return 'selfImprove.history.kind.apply'
  }
}
