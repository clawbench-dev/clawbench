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

export interface Suggestion {
  id: string
  projectId: number
  scope: SuggestionScope
  skill: string
  section: string
  problem: string
  desired: string
  evidence: string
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
}

export interface HistoryVersion {
  id: string
  at: string
  summary: string
  kind: VersionKind
  suggestionId?: string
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
}

export interface ApplyResult {
  applied: number
  failed?: { id: string; error: string }[]
}
