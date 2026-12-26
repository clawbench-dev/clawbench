/**
 * Wire types for the self-improvement loop (`/api/self-improve`).
 *
 * These mirror `internal/selfimprove/types.go` field-for-field. There is no
 * generated client for that package, so the shape is repeated here on purpose:
 * the one caller (the dock plugin + its panels) is the only consumer.
 */

export type SuggestionScope = 'project' | 'global'
export type SuggestionConfidence = 'fact' | 'guess'
export type RunStatus = 'ok' | 'failed' | 'running' | 'never'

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
  /**
   * 这一轮是用户手动停掉的，不是失败：已经处理完的会话保留了进度，剩下的
   * 留到下一轮。界面要把它和「失败」分开说。
   */
  stopped?: boolean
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
  /** 用户钉住的记忆：不能删除（用户和 AI 都不行），AI 也不能改内容。 */
  pinned?: boolean
  created_at: string
  updated_at: string
  applied_at?: string | null
}

/** Live = injected: applied, not merged, not archived (design 7.6). */
export function isLiveMemory(e: MemoryEntry): boolean {
  return e.status === 'applied' && !e.merged_into && !e.archived_at
}

export interface SelfImproveStatus {
  enabled: boolean
  running: boolean
  lastRun: LastRun
  modelConfigured: boolean
  model?: string
  managedSkills: number
  nextRunAt?: string | null
  /** Live (injected) memory entries right now: global + this project. */
  memories?: number
  /**
   * 归档 / 已删除的单聊会话里还有多少条没整理过（没跑过、上次失败、
   * 或者之后又聊了新内容）。这是进度条的分母——不传就等于「看不出还剩多少」。
   * 不受「每晚最多处理几个」的限制：那一晚的处理量，这里说的是整个积压。
   */
  pending?: number
  /** 已经整理过的会话数（有成功记账的那些）。 */
  improved?: number
  /** 计数读不出来时为 false：面板据此不画进度条，而不是显示一个假的 0。 */
  countsKnown?: boolean
  /** 正在跑的这一轮进度；只在 running 时有，跑完就没有了。 */
  progress?: { total: number; done: number; startedAt?: string | null } | null
  /**
   * 这个项目能不能停掉正在跑的那一轮。运行标志是全进程一个，但「停止」要认
   * 项目：面板属于别的项目时不能假装自己停得掉它（服务端说了算）。
   */
  canStop?: boolean
  /**
   * 设置里配的「每轮最多处理几个」。手动执行的弹框用它当默认值——用户能在
   * 弹框里改，所以客户端不必去读整份配置。
   */
  maxSessions?: number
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
 * `skills` / `memory` count what was saved; 0/0 is the honest "this
 * conversation taught nothing new" — the server answers 409 with its own
 * sentence when there was nothing to read at all.
 */
export interface SessionSummary {
  suggestions: number
  skills: number
  memory: number
  confirmed: number
}

export interface ManagedSkill {
  name: string
  scope: SuggestionScope
  projectId: number
  path: string
  description: string
  /** 最近一次改动 SKILL.md 的时间（文件 mtime）；读不到就没有这个字段。 */
  updatedAt?: string
}

/** 已经被删除、还在保留期里的技能（对应记忆那边的「回收站」）。 */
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
