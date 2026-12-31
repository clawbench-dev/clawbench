/**
 * Per-session chat scroll position memory.
 *
 * Switching sessions rebuilds the message list DOM (listKey embeds the session
 * id), so the browser's scrollTop is lost. This module remembers where the user
 * was reading in every session they left, so returning can put them back.
 *
 * Contract (what the user expects):
 * - A session left while AT the bottom is NOT remembered — returning shows the
 *   newest content, which is exactly what "I was watching the live end" means.
 * - A session left while scrolled away from the bottom IS remembered, and
 *   returning restores that position (pixels + message anchor + ratio, so a
 *   partially loaded history can still land in the right place).
 * - Only a STILL session is restored. A running one still lands at the bottom:
 *   its output is the point, and restoring mid-list would hide it.
 * - The memory is persisted to localStorage so it survives a page reload /
 *   WebView recreation (issue #877: Android returning from the background may
 *   reload the page, which used to lose the in-memory map and drop the reader
 *   back at the newest message). Storage failures (quota, private mode) fall
 *   back to the in-memory map.
 */
export interface ChatScrollEntry {
  /** Raw scroll offset when the user left. */
  scrollTop: number
  /** `data-msg-key` of the top-most visible message; '' for transient bubbles
   *  (pending / local / drain rows carry no key), in which case only pixels and
   *  the ratio are usable. */
  anchorKey: string
  /** The anchor message's top relative to the scroll container's top. */
  anchorOffset: number
  /** scrollTop / maxScroll, for when the restored content is a different
   *  height than what the user left (lazy-loaded history). 0 when maxScroll<=0. */
  ratio: number
  /** Id of the newest message when the position was saved. On return, a
   *  different tail means new messages arrived while the user was away — the
   *  session should land at the bottom instead of silently restoring a stale
   *  mid-history position (issue #870). Optional so entries written by older
   *  callers/tests without it still restore by position. */
  tailId?: string
}

const STORAGE_KEY = 'clawbenchChatScrollMemory'

const memory = new Map<string, ChatScrollEntry>()

/** Maximum entries to keep (oldest evicted first) — prevents unbounded growth. */
const MAX_ENTRIES = 100

function getStorage(): Storage | null {
  try {
    if (typeof localStorage === 'undefined') return null
    return localStorage
  } catch {
    return null
  }
}

function persist(): void {
  const storage = getStorage()
  if (!storage) return
  try {
    storage.setItem(STORAGE_KEY, JSON.stringify([...memory.entries()]))
  } catch {
    // Quota exceeded / storage disabled — the in-memory map still works for
    // the current page lifetime.
  }
}

function loadFromStorage(): void {
  const storage = getStorage()
  if (!storage) return
  try {
    const raw = storage.getItem(STORAGE_KEY)
    if (!raw) return
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return
    for (const item of parsed) {
      if (!Array.isArray(item) || typeof item[0] !== 'string' || !item[1] || typeof item[1] !== 'object') continue
      const entry = item[1] as Partial<ChatScrollEntry>
      const valid =
        typeof entry.scrollTop === 'number' && Number.isFinite(entry.scrollTop) &&
        typeof entry.anchorKey === 'string' &&
        typeof entry.anchorOffset === 'number' && Number.isFinite(entry.anchorOffset) &&
        typeof entry.ratio === 'number' && Number.isFinite(entry.ratio) &&
        (entry.tailId === undefined || typeof entry.tailId === 'string')
      if (!valid) continue
      memory.set(item[0], entry as ChatScrollEntry)
      if (memory.size > MAX_ENTRIES) {
        const oldest = memory.keys().next().value
        if (oldest !== undefined) memory.delete(oldest)
      }
    }
  } catch {
    // Corrupt payload — start with an empty memory instead of breaking the page.
  }
}

loadFromStorage()

export function saveChatScrollPosition(sessionId: string, entry: ChatScrollEntry): void {
  if (!sessionId) return
  // Re-insert so the Map order tracks recency for the FIFO cap.
  memory.delete(sessionId)
  memory.set(sessionId, entry)
  if (memory.size > MAX_ENTRIES) {
    const oldest = memory.keys().next().value
    if (oldest !== undefined) memory.delete(oldest)
  }
  persist()
}

export function clearChatScrollPosition(sessionId: string): void {
  if (!memory.delete(sessionId)) return
  persist()
}

export function getChatScrollPosition(sessionId: string): ChatScrollEntry | undefined {
  return memory.get(sessionId)
}

export function hasChatScrollPosition(sessionId: string): boolean {
  return !!sessionId && memory.has(sessionId)
}

/**
 * Whether a session switch should restore the remembered position instead of
 * pinning to the bottom.
 *
 * Pure so the rule has exactly one definition: it is consumed by
 * `useChatSession.switchSession` (to decide `forceScrollBottom`) and pinned by
 * unit tests without any DOM.
 */
export function shouldRestoreChatScroll(hasMemory: boolean, isRunning: boolean): boolean {
  return hasMemory && !isRunning
}

/** @internal Reset all state — for tests only. */
export function _resetChatScrollMemory(): void {
  memory.clear()
  const storage = getStorage()
  if (!storage) return
  try {
    if (storage.getItem(STORAGE_KEY) !== null) storage.removeItem(STORAGE_KEY)
  } catch {
    // ignore
  }
}

/** @internal Simulate a page reload: drop the in-memory cache and re-read the
 *  persisted entries — for tests only. */
export function _reloadChatScrollMemory(): void {
  memory.clear()
  loadFromStorage()
}
