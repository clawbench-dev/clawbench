/**
 * Wire types for the skill self-improvement loop (`/api/self-improve`).
 *
 * These mirror `internal/selfimprove/types.go` field-for-field. There is no
 * generated client for that package, so the shape is repeated here on purpose:
 * the one caller (the dock plugin + its panels) is the only consumer.
 */

export type SuggestionScope = 'project' | 'global'
export type SuggestionConfidence = 'fact' | 'guess'
export type SuggestionStatus = 'pending' | 'agreed' | 'writing' | 'applied' | 'rejected'
export type DecisionKind = 'accept' | 'reject' | 'unreject' | 'delete' | 'cancel'
export type RunStatus = 'ok' | 'failed' | 'running' | 'never'
export type VersionKind = 'apply' | 'revert' | 'manual'

/**
 * What a suggestion produces: a memory ("what is true") or a skill edit ("how
 * to do something") — design 3.1. Older records predate the field; the panel
 * treats a missing value as "skill" so they keep rendering unchanged.
 */
export type SuggestionType = 'skill' | 'memory'

/**
 * How a memory suggestion acts on the store — design 8.1. It is shown as its
 * own badge because a revise/merge read as "new" otherwise (design 8.10).
 */
export type MemoryAction = 'add' | 'revise' | 'merge' | 'promote' | 'archive'

export type MemoryScope = 'global' | 'project'
export type MemoryKind = 'preference' | 'fact' | 'environment'
export type MemoryStatus = 'pending' | 'agreed' | 'applied' | 'superseded' | 'deleted'

/**
 * One "where it was confirmed" pointer (design 7.2). Field names are
 * snake_case on the wire because they live in the memory file, which the user
 * may read by hand — `internal/selfimprove/memory_store.go` owns that shape.
 */
export interface MemorySource {
  session_id: string
  message_id: number
  quote: string
  at?: string
  /** False when the session (or message) is gone; the UI then offers no jump. */
  sessionExists?: boolean
}

/** The memory payload of a suggestion (mirrors `MemoryProposal`). */
export interface MemoryProposal {
  kind: MemoryKind
  subject: string
  content: string
}

export interface Suggestion {
  id: string
  projectId: number
  scope: SuggestionScope
  /** Defaults to `skill` on the wire for pre-memory records. */
  type?: SuggestionType
  /** Defaults to `add` on the wire. */
  action?: MemoryAction
  skill: string
  section: string
  problem: string
  desired: string
  /** Shown verbatim in the 「依据」 section (may quote several messages). */
  evidence: string
  /** Memory suggestions only: what to write (kind / subject / sentence). */
  memory?: MemoryProposal
  /** Memory suggestions only: the message it was learned from. */
  memorySource?: MemorySource
  /** The existing entry a revise touches ("" for an add). */
  memoryId?: string
  /** Revise/merge/promote: the entry being replaced, so the card can show 旧 → 新. */
  replaces?: MemoryEntry
  /** Merge only: the entry whose content survives. */
  memoryKeep?: string
  /** Merge only: the entries folded into `memoryKeep`. */
  memoryDrop?: string[]
  /** Skill suggestions: every message the evidence points at (design 10). */
  sources?: MemorySource[]
  confidence: SuggestionConfidence
  status: SuggestionStatus
  rejectReason?: string
  createdAt: string
  decidedAt?: string | null
  appliedAt?: string | null
  error?: string
  versionId?: string
}

export interface LastRun {
  at?: string | null
  status: RunStatus
  suggestions: number
  applied: number
  error?: string
  durationMs?: number
  /** Archived/soft-deleted sessions this pass read (design 6.7). */
  sessions?: number
  /** Sessions that failed and were skipped; the pass still counts as ok. */
  failedSessions?: number
  /** How many of `suggestions` were memories. */
  memories?: number
}

/** One stored memory entry (design 7.2, `MemoryEntry` in memory_store.go). */
export interface MemoryEntry {
  id: string
  scope: MemoryScope
  project_id?: number
  kind: MemoryKind
  /** Stable short topic; same scope + same subject = same entry. */
  subject: string
  content: string
  sources: MemorySource[]
  confidence: SuggestionConfidence
  status: MemoryStatus
  version: number
  confirmed_count: number
  last_confirmed_at?: string | null
  merged_into?: string
  archived_at?: string | null
  /**
   * Who deleted this entry: 'user' (the user's own click) or 'ai' (the review
   * agent found it no longer true). Empty on entries deleted before the field
   * existed.
   */
  deleted_by?: 'user' | 'ai' | ''
  /** Why it was deleted — set when the review agent deleted it. */
  deleted_reason?: string
  created_at: string
  updated_at: string
  applied_at?: string | null
}

/** Live = injected: applied, not merged, not archived (design 7.6). */
export function isLiveMemory(e: MemoryEntry): boolean {
  return e.status === 'applied' && !e.merged_into && !e.archived_at
}

/** Counts for one scope in the checkup report (`MemoryCounts` in Go). */
export interface MemoryCounts {
  total: number
  /** Injected right now. */
  live: number
  pending: number
  merged: number
  archived: number
  stale: number
}

/** One memory snapshot in the history list (design 7.10 / 8.6). */
export interface MemoryHistoryVersion {
  id: string
  at: string
  /** Usually "N 条" — rendered as-is. */
  summary: string
  /** `snapshot` for memory versions. */
  kind: string
  /**
   * Not on the wire: the snapshot list does not say which one is live, so the
   * dialog marks the NEWEST of each scope (the list is newest-first).
   */
  current?: boolean
}

/** One scope's snapshot timeline. */
export interface MemoryHistoryGroup {
  scope: MemoryScope
  projectId: number
  versions: MemoryHistoryVersion[]
}

/**
 * The weekly checkup (design 8.8). It is advisory only: the lists are the
 * entries themselves, shown as "这些可以整理一下", nothing is changed.
 */
export interface MemoryCheckup {
  at?: string | null
  global?: MemoryCounts
  project?: MemoryCounts
  stale?: MemoryEntry[]
  mergeHints?: { subject: string; ids: string[]; reason: string }[]
  promoteHints?: { subject: string; projectId: number; ids: string[]; reason: string }[]
}

export interface SelfImproveStatus {
  enabled: boolean
  running: boolean
  pending: number
  agreed: number
  rejected: number
  lastRun: LastRun
  modelConfigured: boolean
  model?: string
  managedSkills: number
  nextRunAt?: string | null
  /** Pending split by type, so the type filter can show its own numbers. */
  pendingMemory?: number
  pendingSkill?: number
  /** Live (injected) memory entries right now: global + this project. */
  memories?: number
}

/** Result of a manual 「现在处理一遍」: what the run that just finished did. */
export interface RunNowResult {
  /** The run's final state. */
  run: LastRun
  /** Suggestions created by this run (0 ⇒ "nothing new"). */
  added: number
}

/**
 * Result of summarizing ONE conversation (the chat Action Bar's 「总结经验」).
 *
 * `suggestions` counts what entered the review queue; `confirmed` counts
 * memories that were restated (metadata only, no new card). 0/0 is the honest
 * "this conversation taught nothing new" — the server answers 409 with its own
 * sentence when there was nothing to read at all.
 */
export interface SessionSummary {
  suggestions: number
  skills: number
  memory: number
  confirmed: number
}

export interface HistoryVersion {
  id: string
  at: string
  summary: string
  kind: VersionKind
  /** 这次改动来自哪个会话（没有就是手工改的）；历史里可以点过去跳转。 */
  sessionId?: string
  current?: boolean
}

export interface SkillHistory {
  name: string
  scope: SuggestionScope
  projectId: number
  path: string
  latestAt: string
  versions: HistoryVersion[]
}

export interface DiffLine {
  type: 'add' | 'del' | 'ctx'
  text: string
}

export interface VersionDetail {
  version: HistoryVersion
  content: string
  previousContent: string
  previousVersion?: { id: string; at: string } | null
  diff: DiffLine[]
}

export interface ManagedSkill {
  name: string
  scope: SuggestionScope
  projectId: number
  path: string
  description: string
  versions: number
  /** 最近一次改动：时间和类型。没改过就没有这两个字段。 */
  latestAt?: string
  latestKind?: VersionKind
}

/** 已经被删除、还在保留期里的技能（对应记忆那边的「已删除」）。 */
export interface DeletedSkill {
  name: string
  scope: SuggestionScope
  projectId: number
  deletedAt: string
  /** 谁删的：用户自己还是 AI。旧数据可能没有。 */
  deletedBy?: 'user' | 'ai' | ''
  /** 不是用户点删除时，为什么删。 */
  reason?: string
  description?: string
}

/** 技能体检的一条提示（名字 + 原因）。 */
export interface SkillCheckupItem {
  name: string
  scope: SuggestionScope
  reason: string
  summary: string
}

/** 几个技能简介几乎一样，列成一组。 */
export interface SkillDuplicateGroup {
  names: string[]
  reason: string
}

export interface SkillCheckup {
  at?: string | null
  total?: number
  global?: number
  project?: number
  stale?: SkillCheckupItem[]
  mismatched?: SkillCheckupItem[]
  duplicates?: SkillDuplicateGroup[]
  staleCount?: number
  neverEdited?: number
}

export interface ApplyResult {
  applied: number
  failed?: { id: string; error: string }[]
}
