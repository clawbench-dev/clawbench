/**
 * The ONE source of a tool call's detail — its input and output — for the chat
 * UI, the detail drawer and the file-changes drawer.
 *
 * Why this exists as one module instead of a fetch in each caller:
 *
 * Content blocks in the browser are SLIM (`model.SlimBlocks` on the server, the
 * same shape a chat_history row holds): a tool_use block carries its identity,
 * status, summary and timing, while input/output live in `chat_tool_calls` and
 * are served by `GET /api/ai/chat/tool-call`. The stream frames (tool_use /
 * tool_result) deliberately stay slim too. So a renderer that needs the call's
 * arguments or result — an app's `toolRenderers[]` module reading
 * `ctx.item.output`, the detail drawer, the diff drawer — has to get them from
 * here.
 *
 * Before this module three places each hand-built the URL and each decided on
 * its own when to fetch (the message stream only on mount and only when input
 * was missing; the drawer on open with its own 404 retry loop; the diff drawer
 * on open). The gap that produced the "inline tool card shows 'no output'
 * until the next message arrives" report was nobody owning the moment a tool
 * finishes. Now: a tool block that needs its detail asks for it (ensure) when
 * it appears and again — forced — the moment it turns done, and this module
 * dedupes, retries and caches for all callers.
 *
 * What it stores is what the API SAID. Monotonic merging with the live block
 * (`done` only moves forward, `status` is sticky) stays with the consumers,
 * because the live stream is the fresher copy for those two fields.
 */
import { reactive } from 'vue'
import { appLog } from '@/utils/appLog'
import { getShareToolCall, shareDataKey, type ShareToolCallData } from '@/share/shareMode'

const TAG = 'ToolCallDetail'

export type ToolCallDetailState = 'loading' | 'ready' | 'missing' | 'failed'

export interface ToolCallDetail {
  state: ToolCallDetailState
  name: string
  /** The parsed arguments. Absent when the record carries none (or is not ready). */
  input?: Record<string, unknown>
  output: string
  status: string
  done?: boolean
  durationMs?: number
  summary?: string
  /** The server record still said `done: false` after the retries were spent
   *  while the caller already knew the tool had finished (a "stale" 200), or
   *  the record went missing (404) after an older rendering was already on
   *  screen. The data is shown but flagged so it is not mistaken for final. */
  stale?: boolean
}

export interface EnsureToolCallOptions {
  /** chat_history row id the tool block lives in. */
  msgId: string | number
  /** The tool call id (the block's `id` / `tool_id`). */
  toolId: string | number
  /** Current session id — lets the backend fall back to tool_id+session_id when a
   *  message split stored the row under a different message id. */
  sessionId?: string
  /** Refetch even when a ready entry is cached. Use it when the cache may hold a
   *  half-finished value: the tool just turned done, the user hit retry, or the
   *  drawer's running-tool poll fired. */
  force?: boolean
  /** The caller already knows the tool finished (the live block's done state).
   *  When the API row still reports done=false, the loader retries the record
   *  and flags the entry `stale` once the retries are spent. */
  knownDone?: boolean
}

/** A 404 right after a tool finishes is expected: the record lands one ~500 ms
 *  flush later. Retry that many times before calling the record missing. */
const NOT_FOUND_RETRIES = 3
const NOT_FOUND_RETRY_MS = 800

const entries = reactive(new Map<string, ToolCallDetail>())
const inflight = new Map<string, Promise<ToolCallDetail | undefined>>()
const seqByKey = new Map<string, number>()
/** Bumped by resetToolCallDetails; responses started before a reset are dropped. */
let epoch = 0

/** Cache key for one tool call — same shape the share snapshot uses. */
export function toolCallDetailKey(msgId: string | number, toolId: string | number): string {
  return shareDataKey(msgId, String(toolId))
}

/** The cached detail, reactive: reading it inside a computed/render tracks it. */
export function getToolCallDetail(msgId: string | number, toolId: string | number): ToolCallDetail | undefined {
  const id = toolId == null ? '' : String(toolId)
  if (!id || msgId == null || String(msgId) === '') return undefined
  return entries.get(toolCallDetailKey(msgId, id))
}

/** Drop every cached entry. For tests (and a logout). */
export function resetToolCallDetails(): void {
  epoch++
  entries.clear()
  inflight.clear()
  seqByKey.clear()
}

function bumpSeq(key: string): number {
  const next = (seqByKey.get(key) ?? 0) + 1
  seqByKey.set(key, next)
  return next
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms))
}

function parseInput(raw: unknown): Record<string, unknown> | undefined {
  let value = raw
  if (typeof value === 'string') {
    try {
      value = JSON.parse(value)
    } catch {
      return undefined
    }
  }
  return value && typeof value === 'object' && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : undefined
}

function loadingEntry(prev?: ToolCallDetail): ToolCallDetail {
  return {
    state: 'loading',
    name: prev?.name || '',
    input: prev?.input,
    output: prev?.output || '',
    status: prev?.status || '',
    done: prev?.done,
    durationMs: prev?.durationMs,
    summary: prev?.summary || '',
  }
}

function fromShare(shared: ShareToolCallData): ToolCallDetail {
  return {
    state: 'ready',
    name: '',
    input: parseInput(shared.input),
    output: shared.output != null ? String(shared.output) : '',
    status: shared.status || '',
    done: shared.done,
    durationMs: shared.durationMs,
    summary: shared.summary || '',
  }
}

function buildUrl(opts: EnsureToolCallOptions): string {
  let url = `/api/ai/chat/tool-call?tool_id=${encodeURIComponent(String(opts.toolId))}&message_id=${encodeURIComponent(String(opts.msgId))}`
  if (opts.sessionId) url += `&session_id=${encodeURIComponent(opts.sessionId)}`
  return url
}

/**
 * Make sure the tool call's detail is loaded (or in flight), and return the
 * entry.
 *
 * - A ready entry is served from the cache unless `force` is set.
 * - A call for a key already being fetched returns that same promise.
 * - `force` starts a fresh round: a newer request supersedes the older one, and
 *   the older response is dropped when it lands.
 * - Share pages read the inlined snapshot and never touch the network.
 */
export function ensureToolCallDetail(opts: EnsureToolCallOptions): Promise<ToolCallDetail | undefined> {
  const toolId = opts?.toolId == null ? '' : String(opts.toolId)
  if (!toolId || opts?.msgId == null || String(opts.msgId) === '') return Promise.resolve(undefined)
  const key = toolCallDetailKey(opts.msgId, toolId)

  // Session-share snapshots inline every tool call's input/output: render
  // straight from the snapshot, there is no authenticated endpoint to call.
  const shared = getShareToolCall(opts.msgId, toolId)
  if (shared) {
    entries.set(key, fromShare(shared))
    return Promise.resolve(entries.get(key))
  }

  const existing = entries.get(key)
  if (existing?.state === 'ready' && !opts.force) return Promise.resolve(existing)

  const pending = inflight.get(key)
  if (pending && !opts.force) return pending

  const mySeq = bumpSeq(key)
  if (!existing || existing.state !== 'ready') entries.set(key, loadingEntry(existing))

  const p = fetchDetail(key, opts, mySeq, epoch)
  inflight.set(key, p)
  const cleanup = () => {
    if (inflight.get(key) === p) inflight.delete(key)
  }
  void p.then(cleanup, cleanup)
  return p
}

async function fetchDetail(
  key: string,
  opts: EnsureToolCallOptions,
  mySeq: number,
  myEpoch: number,
): Promise<ToolCallDetail | undefined> {
  const superseded = () => seqByKey.get(key) !== mySeq || myEpoch !== epoch
  const url = buildUrl(opts)

  for (let attempt = 0; ; attempt++) {
    let resp: Response
    try {
      resp = await fetch(url)
    } catch (err) {
      if (superseded()) return entries.get(key)
      appLog.w(TAG, 'failed to fetch tool call detail', err)
      entries.set(key, { ...loadingEntry(entries.get(key)), state: 'failed' })
      return entries.get(key)
    }
    if (superseded()) return entries.get(key)

    if (resp.status === 404) {
      // The record is written by the executor's periodic flush, so a tool that
      // just finished can be asked about before its row exists.
      if (attempt < NOT_FOUND_RETRIES) {
        await sleep(NOT_FOUND_RETRY_MS)
        if (superseded()) return entries.get(key)
        continue
      }
      entries.set(key, { ...loadingEntry(entries.get(key)), state: 'missing' })
      return entries.get(key)
    }
    if (!resp.ok) {
      entries.set(key, { ...loadingEntry(entries.get(key)), state: 'failed' })
      return entries.get(key)
    }

    try {
      const data = (await resp.json()) as Record<string, unknown>
      if (superseded()) return entries.get(key)
      const done = typeof data.done === 'boolean' ? data.done : undefined
      // The live block (or an earlier response) already told us the tool
      // finished, but the server row still says done=false: the row is a
      // lagging snapshot (it can remain done=false forever for a cancelled
      // turn). Retry the record a few times like a 404 so it can catch up to
      // the ~500 ms flush; if it never does, flag the entry stale instead of
      // silently presenting a running record as the final result.
      const knownDone = entries.get(key)?.done ?? opts.knownDone
      const stale = knownDone === true && done === false
      if (stale && attempt < NOT_FOUND_RETRIES) {
        await sleep(NOT_FOUND_RETRY_MS)
        if (superseded()) return entries.get(key)
        continue
      }
      entries.set(key, {
        state: 'ready',
        name: typeof data.name === 'string' ? data.name : '',
        input: parseInput(data.input),
        output: data.output != null ? String(data.output) : '',
        status: typeof data.status === 'string' ? data.status : '',
        done,
        durationMs: typeof data.duration_ms === 'number' ? data.duration_ms : undefined,
        summary: typeof data.summary === 'string' ? data.summary : '',
        stale,
      })
      return entries.get(key)
    } catch (err) {
      if (superseded()) return entries.get(key)
      appLog.w(TAG, 'tool call detail response unreadable', err)
      entries.set(key, { ...loadingEntry(entries.get(key)), state: 'failed' })
      return entries.get(key)
    }
  }
}
