/**
 * useProjectSwitchCache — in-memory per-project UI snapshots for instant project
 * switching.
 *
 * When leaving a project we capture the lightweight state the UI needs to paint
 * itself (counts, git, current session identity, first screen of the session
 * list, first page of chat messages). Switching back restores that snapshot
 * synchronously so the user sees the previous screen immediately, while the
 * normal background loaders refresh real data and patch the snapshot.
 *
 * Design constraints:
 * - Memory only, never localStorage: a reload starts fresh, so no stale
 *   snapshot can survive a browser restart.
 * - LRU, capped at MAX_PROJECTS entries.
 * - Chat messages are capped by count and serialized size; oversized snapshots
 *   simply drop the message part and keep the rest of the shell.
 * - Snapshots are deep-cloned on write and read so reactive objects from the
 *   old component tree never leak into the new one.
 */

export const SNAPSHOT_VERSION = 1
export const MAX_PROJECTS = 5
export const MAX_MESSAGES = 100
export const MAX_MESSAGE_BYTES = 512 * 1024
export const MAX_TASKS = 100

export interface ChatSnapshot {
  sessionId: string
  messages: unknown[]
  hasMore: boolean
  oldestLoadedId: unknown
}

export interface SessionListSnapshot {
  rows: unknown[]
  totalCount?: number
}

export interface CurrentSessionSnapshot {
  id: string
  title: string
  backend: string
  sessionType: string
  archived: boolean
  task: unknown
  agentId: string
  modelId: string
  modelName: string
  autoApprove: boolean
  cruise: boolean
}

export interface ProjectSnapshot {
  version: number
  projectPath: string
  savedAt: number
  // Project basics (rootPaths/homeDir/limits are refreshed from POST anyway;
  // kept for completeness and tests)
  projectName?: string
  rootPaths?: string[]
  homeDir?: string
  limits?: Record<string, number>
  // Header / sidebar counts
  sessionCount?: number
  chatUnreadCount?: number
  taskUnreadCount?: number
  todoOpenCount?: number
  taskRunning?: boolean
  terminalSessionCount?: number
  portForwardEnabledCount?: number
  // Git
  gitBranch?: string
  gitHead?: string
  gitDirty?: boolean
  gitWorkingTreeChangeCount?: number
  // Small project-scoped lists
  tasks?: unknown[]
  hostApps?: unknown[]
  // Current session + first page of chat
  currentSession?: CurrentSessionSnapshot
  chat?: ChatSnapshot
  // Current project's session list first screen
  sessionList?: SessionListSnapshot
}

// ── Module-level singleton state ──
const snapshots = new Map<string, ProjectSnapshot>()

// Pending UI hydration consumed by the freshly mounted components after a
// project switch. Separate from the snapshot map: these are one-shot handoffs.
let pendingChatHydration: ChatSnapshot | null = null
let pendingSessionListHydration: { projectPath: string; snapshot: SessionListSnapshot } | null = null

function clone<T>(value: T): T {
  if (value === null || value === undefined) return value
  try {
    return JSON.parse(JSON.stringify(value)) as T
  } catch {
    return value
  }
}

function trimMessages(messages: unknown[]): unknown[] | null {
  if (!Array.isArray(messages)) return null
  let kept = messages.slice(-MAX_MESSAGES)
  try {
    while (kept.length > 0 && JSON.stringify(kept).length > MAX_MESSAGE_BYTES) {
      kept = kept.slice(Math.ceil(kept.length / 2))
    }
    if (kept.length === 0) return null
    if (JSON.stringify(kept).length > MAX_MESSAGE_BYTES) return null
  } catch {
    return null
  }
  return kept
}

/** Insert/overwrite a snapshot, trimming oversized parts and evicting LRU. */
export function putProjectSnapshot(path: string, snapshot: ProjectSnapshot): void {
  if (!path) return
  const next: ProjectSnapshot = clone({ ...snapshot, projectPath: path, version: SNAPSHOT_VERSION, savedAt: Date.now() })
  if (next.chat) {
    const trimmed = trimMessages(next.chat.messages)
    if (trimmed) next.chat.messages = trimmed
    else delete next.chat
  }
  if (Array.isArray(next.tasks) && next.tasks.length > MAX_TASKS) {
    next.tasks = next.tasks.slice(-MAX_TASKS)
  }
  if (Array.isArray(next.hostApps) && next.hostApps.length > MAX_TASKS) {
    next.hostApps = next.hostApps.slice(-MAX_TASKS)
  }
  // Re-insert so the newest entry sits at the end (Map keeps insertion order).
  snapshots.delete(path)
  snapshots.set(path, next)
  while (snapshots.size > MAX_PROJECTS) {
    const oldest = snapshots.keys().next().value
    if (oldest === undefined) break
    snapshots.delete(oldest)
  }
}

/** Read a snapshot (deep-cloned). Invalid/old-version entries are dropped. */
export function getProjectSnapshot(path: string): ProjectSnapshot | null {
  if (!path) return null
  const found = snapshots.get(path)
  if (!found) return null
  if (found.version !== SNAPSHOT_VERSION) {
    snapshots.delete(path)
    return null
  }
  // Touch for LRU.
  snapshots.delete(path)
  snapshots.set(path, found)
  return clone(found)
}

/** Merge a partial update into an existing snapshot (no-op when absent). */
export function patchProjectSnapshot(path: string, patch: Partial<ProjectSnapshot>): void {
  const current = snapshots.get(path)
  if (!current) return
  putProjectSnapshot(path, { ...current, ...clone(patch) })
}

export function invalidateProjectSnapshot(path: string): void {
  if (!path) return
  snapshots.delete(path)
  if (pendingSessionListHydration?.projectPath === path) pendingSessionListHydration = null
}

export function clearProjectSnapshots(): void {
  snapshots.clear()
  pendingChatHydration = null
  pendingSessionListHydration = null
}

/** @internal Test hook. */
export function resetProjectSwitchCacheForTest(): void {
  clearProjectSnapshots()
}

/** @internal Test hook: current keys in LRU order (oldest first). */
export function projectSnapshotKeysForTest(): string[] {
  return Array.from(snapshots.keys())
}

// ── One-shot hydration handoffs (consumed by newly mounted components) ──

export function armChatHydration(chat: ChatSnapshot | null | undefined): void {
  pendingChatHydration = chat ? clone(chat) : null
}

export function takeChatHydration(): ChatSnapshot | null {
  const out = pendingChatHydration
  pendingChatHydration = null
  return out
}

export function armSessionListHydration(projectPath: string, list: SessionListSnapshot | null | undefined): void {
  pendingSessionListHydration = projectPath && list ? { projectPath, snapshot: clone(list) } : null
}

export function takeSessionListHydration(projectPath: string): SessionListSnapshot | null {
  if (!pendingSessionListHydration) return null
  if (pendingSessionListHydration.projectPath !== projectPath) return null
  const out = pendingSessionListHydration.snapshot
  pendingSessionListHydration = null
  return out
}

export function useProjectSwitchCache() {
  return {
    putProjectSnapshot,
    getProjectSnapshot,
    patchProjectSnapshot,
    invalidateProjectSnapshot,
    clearProjectSnapshots,
  }
}
