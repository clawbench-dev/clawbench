import { ref } from 'vue'
import { getLastOverlayScopeTarget } from '@/composables/overlayScope'
import { useSessionIdentity } from '@/composables/useSessionIdentity.ts'
import type { CreatedSession } from '@/composables/useSessionIdentity.ts'
import { useChatContext } from '@/composables/useChatContext.ts'
import { useToast } from '@/composables/useToast.ts'
import { gt } from '@/composables/useLocale'
import { store } from '@/stores/app.ts'
import { materializeQuotes } from '@/utils/quoteItem.ts'
import type { QuoteData } from '@/composables/useChatContext.ts'
import { isItemEntry, type FileEntry } from '@/utils/fileAttachmentUtils'

/**
 * A quote captured for deferred delivery: the raw payload, its annotation, and
 * an id minted at capture time.
 *
 * The id matters for the SEND path: `toFileEntry` carries it to the backend,
 * which addresses the entry by it when the annotation is edited after sending.
 * An id-less quote would send fine but be uneditable afterwards.
 */
export interface PendingQuote extends QuoteData {
  note: string
  id: string
}

/**
 * A fresh id for a quote captured for deferred delivery.
 *
 * Lives here (next to {@link PendingQuote}) rather than in each caller: the id
 * only has to be unique within one picker request, and every producer minting
 * its own format is how the two would drift.
 */
export function mintPendingQuoteId(): string {
  return `quote-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
}

/**
 * Where a quote / attachment should be delivered.
 *
 *  - `session`  — a session the user picked in the picker. Picking the session
 *    already on screen is just this case with the current id; the dispatcher
 *    notices and uses the live input instead of the stored draft.
 *  - `create`   — a brand-new session, created with the DEFAULT agent.
 */
export type SessionTarget =
  | { kind: 'session'; id: string }
  | { kind: 'create' }

/** What the pending picker request will do once the user chooses. */
export interface PendingRequest {
  mode: 'add' | 'send'
  /**
   * Open the target session after delivering, instead of staying put.
   *
   * Set by the picker's "add and open" button. Only meaningful for `add` — a
   * `send` is already running in the background and the user asked to stay.
   */
  openAfter?: boolean
  /**
   * The payload, snapshotted at trigger time.
   *
   * The delivery flow dismisses the quote bar before opening the picker,
   * and the live staged quotes belong to the current session's draft.
   * By the time the user confirms, both are gone — so the payload has to be
   * captured here.
   */
  quotes: PendingQuote[]
  attachments: FileEntry[]
  /** The message text ('' for a pure "add to draft" with no typed text). */
  text: string
}

// ── Open-session handler ───────────────────────────────────────

/**
 * How to actually OPEN a session: switch to it AND bring the chat panel into
 * view. Injected by App.vue because revealing the panel is a tab switch that
 * only App owns — `switchSession` alone would change the session while the user
 * is still looking at another tab.
 */
let openSession: ((sessionId: string) => void) | null = null

export function setOpenSessionHandler(fn: (sessionId: string) => void) {
  openSession = fn
}

// ── Picker state ───────────────────────────────────────────────

const pickerOpen = ref(false)
const pending = ref<PendingRequest | null>(null)
/** Panel/column the picker should be scoped to; null = global. */
const pickerScopeTarget = ref<HTMLElement | null>(null)

/**
 * Why the picker is open.
 *
 *  - `deliver` — the classic flow: a payload is already snapshotted in
 *    {@link pending} and confirming DELIVERS it to the chosen session.
 *  - `choose`  — the user is only picking a destination ahead of time (the
 *    quote bar's "发送到 <session>" row). Nothing is pending; confirming just
 *    records the choice in {@link chosenTarget} and the bar keeps composing.
 *
 * These must not be conflated: a `choose` confirm that ran the delivery path
 * would send an empty payload, and a `deliver` confirm that only recorded a
 * choice would silently drop the card.
 */
const pickerIntent = ref<'deliver' | 'choose'>('deliver')

/** A destination picked ahead of time, shown in the quote bar. */
export interface TargetChoice {
  id: string
  /** Display name; '' means the session has no title yet (render a fallback). */
  title: string
  /** The session's agent, so the row can show the same icon the picker does. */
  agentId: string
}

/**
 * The destination the user picked from the quote bar's "发送到" row.
 *
 * Scoped to ONE composition: the bar clears it when it closes, so a choice made
 * for one comment cannot silently redirect the next one.
 */
const chosenTarget = ref<TargetChoice | null>(null)

/** Read the picked destination (null = "use the active session"). */
export function useChosenTarget() {
  return chosenTarget
}

/** Forget the picked destination (bar closed / committed). */
export function clearChosenTarget(): void {
  chosenTarget.value = null
}

/**
 * Options for {@link requestTarget}.
 *
 * `deliverTo: 'active'` means "this is a comment on what I am looking at, put
 * it in the conversation I am working in" — the overwhelmingly common case
 * (issue #560). The payload is delivered straight to the active session and no
 * picker appears. When there is no active session at all (fresh install, or a
 * document opened before any conversation was loaded) it falls back to the
 * picker, which is also where "create a session" lives.
 *
 * Omitting it keeps the explicit picker: entry points that are ABOUT choosing a
 * destination (the chat message's own "quote" button, file-manager "add to
 * session") still ask, because for those the destination is the question.
 */
export interface RequestTargetOptions {
  deliverTo?: 'active'
}

/**
 * The session a comment should land in by default.
 *
 * `currentSessionId` is the conversation the app is working in — it survives
 * tab switches, so a comment made in a document still targets the chat the user
 * left. It is empty only before the first session loads; '' then means the
 * picker is the only way to answer (and it also offers "create a session").
 */
function resolveActiveSessionId(): string {
  return useSessionIdentity().currentSessionId?.value || ''
}

/**
 * Ask the user where the payload should go, or deliver it to the active
 * session when the caller says that is the obvious destination.
 *
 * Every quote/attach entry point routes through here so the same gesture
 * behaves identically everywhere. Two behaviours, chosen by the caller rather
 * than by which tab happens to be open:
 *
 *  - default — open the picker. Used where the destination genuinely is the
 *    question (quoting a whole message, attaching a file from the browser).
 *  - `deliverTo: 'active'` — deliver immediately to the session the user is
 *    already in. Used by comments (a selection on a chat message, a document,
 *    a terminal, a forge object): the user is annotating what they are reading,
 *    so asking "which conversation?" on every single comment is pure friction.
 *    Cross-session delivery stays reachable from the same button via long-press,
 *    which forces the picker.
 *
 * Returning void (not a boolean) is the point: the caller has no local fallback
 * to run, so no call site may keep an `if (requestTarget(...)) return` branch —
 * that would silently strand the payload.
 */
export function requestTarget(request: PendingRequest, opts: RequestTargetOptions = {}): void {
  if (opts.deliverTo === 'active') {
    // A destination picked in the bar wins over the active session: the user
    // explicitly said "not this one" and the row still shows that choice, so
    // delivering to the active session would contradict what is on screen.
    const chosen = chosenTarget.value
    const activeId = chosen?.id || resolveActiveSessionId()
    if (activeId) {
      // Deliberately not awaited: every caller is a synchronous UI handler, and
      // the request object is already a snapshot, so nothing can mutate under it.
      void dispatchToTarget({ kind: 'session', id: activeId }, request).then(
        (ok) => { if (!ok) fallBackToPicker(request) },
        // A rejected dispatch (bridge missing, network throw) must not swallow
        // the payload either — same fallback as a clean `false`.
        () => fallBackToPicker(request),
      )
      return
    }
  }
  openPicker(request)
}

/** Show the picker for an explicitly requested destination choice. */
function openPicker(request: PendingRequest): void {
  pickerIntent.value = 'deliver'
  pending.value = request
  pickerScopeTarget.value = getLastOverlayScopeTarget()
  pickerOpen.value = true
}

/**
 * Open the picker purely to CHOOSE a destination — no payload, nothing to
 * deliver on confirm. Used by the quote bar's "发送到" row.
 *
 * The bar stays open behind the sheet (it is the thing being configured), so
 * this must not dismiss anything.
 */
export function chooseTarget(): void {
  pickerIntent.value = 'choose'
  pending.value = null
  pickerScopeTarget.value = getLastOverlayScopeTarget()
  pickerOpen.value = true
}

/** Which kind of picker session is in progress (see {@link pickerIntent}). */
export function usePickerIntent() {
  return pickerIntent
}

/** Record a destination chosen ahead of time (the `choose` confirm path). */
export function setChosenTarget(choice: TargetChoice): void {
  chosenTarget.value = choice
}

/**
 * The active-session delivery failed (the chat panel is not mounted yet, so the
 * enqueue bridge is missing; or the request threw). Dropping the card silently
 * is exactly the "did my comment go anywhere?" confusion this feature must not
 * introduce, so ask instead.
 *
 * A genuinely EMPTY request is the one exception: `dispatchToTarget` rejects it
 * because there is nothing to deliver, and a picker over nothing would be noise.
 */
function fallBackToPicker(request: PendingRequest): void {
  if (!request.text.trim() && request.quotes.length === 0 && request.attachments.length === 0) return
  openPicker(request)
}

/** The request awaiting a choice, for the dialog to render against. */
export function usePendingTarget() {
  return { pickerOpen, pending, pickerScopeTarget }
}

export function cancelTarget() {
  pickerOpen.value = false
  pending.value = null
  pickerScopeTarget.value = null
  pickerIntent.value = 'deliver'
}

/**
 * Route an "attach this to the chat" action.
 *
 * Only the ADD direction goes through here. Removing an attachment must stay
 * immediate: asking "which conversation?" to take something away would be
 * nonsense, and the user can only remove what they can already see.
 *
 * A path-less entry opens nothing (there would be nothing to attach).
 *
 * An ARRAY means one gesture covered several files (the file manager's context
 * menu acting on a multi-selection); they are delivered as one request so the
 * picker asks for a destination once instead of once per file.
 *
 * `opts.deliverTo` mirrors {@link requestTarget}: the markdown / mermaid badges
 * are comments on the document being read, so they land in the active
 * conversation; the file browser's "add to session" keeps the picker, because
 * there the destination is what the user is choosing.
 */
export function requestAttachmentTarget(
  entry: FileEntry | FileEntry[],
  opts: RequestTargetOptions = {},
): void {
  const entries = (Array.isArray(entry) ? entry : [entry]).filter(e => e?.path)
  if (!entries.length) return
  requestTarget({ mode: 'add', quotes: [], attachments: entries, text: '' }, opts)
}

// ── Dispatch ───────────────────────────────────────────────────

function newQueueId(): string {
  return `pending-${Date.now()}-${Math.random().toString(36).slice(2, 8)}`
}

/**
 * Resolve the chosen target to a concrete session id.
 *
 * `session` is already concrete. `create` makes a session with the default
 * agent — deliberately no agent choice, since the user is picking a destination
 * for an already-composed message, not configuring a conversation — and
 * refreshes the session list so the new row appears. Returns an empty id when
 * creation failed (already toasted).
 *
 * A `session` target carries no metadata (the caller already has the picker's
 * copy); a created one carries the server-assigned title/agent, which is what
 * lets the `choose` path describe it before the list refetches.
 */
async function resolveTargetId(target: SessionTarget): Promise<CreatedSession> {
  const identity = useSessionIdentity()
  if (target.kind === 'session') return { id: target.id, title: '', agentId: '' }

  const maxCount = store.state.sessionMaxCount
  if (maxCount > 0 && store.state.sessionCount >= maxCount) {
    useToast().show(gt('chat.session.sessionLimitReached'), { icon: 'warning', type: 'error' })
    return { id: '', title: '', agentId: '' }
  }
  const created = await identity.createSessionInBackground()
  if (!created.id) {
    useToast().show(gt('chat.session.createFailed', { status: '' }), { icon: 'warning', type: 'error' })
    return { id: '', title: '', agentId: '' }
  }
  return created
}

/**
 * Open a session: switch to it and bring the chat panel into view. Falls back
 * to a plain switch when no handler was injected (unit tests, early boot).
 */
function openTargetSession(sessionId: string) {
  if (openSession) openSession(sessionId)
  else useSessionIdentity().switchSession(sessionId)
}

/**
 * Deliver a snapshotted payload to the chosen session.
 *
 * The two modes differ in intent:
 *  - `send`  — post it now. Goes through the shared enqueue path for ANY
 *    session (idle → backend starts the turn; running → drain loop), which is
 *    how the push bots already deliver into sessions nobody is watching. No
 *    switch, so the user stays where they are.
 *  - `add`   — stage it into that session's stored draft, so it is waiting in
 *    the input when the user opens that session. For the CURRENT session it
 *    goes to the live input instead, since there is nothing to restore.
 *
 * `request.openAfter` is the picker's "add and open" half: same delivery, then
 * navigate. The delivery always happens first, so opening can never lose the
 * payload.
 */
export async function dispatchToTarget(target: SessionTarget, request: PendingRequest): Promise<boolean> {
  const identity = useSessionIdentity()
  const chatContext = useChatContext()

  const resolved = await resolveTargetId(target)
  const sessionId = resolved.id
  if (!sessionId) return false

  const isCurrent = sessionId === identity.currentSessionId.value
  const isNew = target.kind === 'create'
  const quoteEntries = materializeQuotes(request.quotes)
  const entries: FileEntry[] = [...request.attachments, ...quoteEntries]
  if (request.mode === 'send') {
    if (!request.text.trim() && entries.length === 0) return false
    const ok = await identity.enqueueToSession(sessionId, request.text, entries, newQueueId())
    if (ok) {
      // Name the outcome that actually happened: "sent" reads oddly when the
      // user had to have a session created for them.
      useToast().show(
        gt(isNew ? 'quoteBar.createdSession' : 'quoteBar.sentToSession'),
        { icon: 'success', type: 'success', duration: 2000 },
      )
    }
    return ok
  }

  // mode === 'add'
  if (isCurrent && !isNew) {
    // Nothing to restore later — the card belongs in the live input right now.
    // (A freshly created session can never be the one already on screen, hence
    // the `!isNew` guard: it must take the draft path so the payload is waiting
    // when the session opens.)
    for (const q of request.quotes) chatContext.addStagedQuote(q, q.note)
    for (const f of request.attachments) {
      // Items carry their payload rather than a path, so they go through their
      // own staging call — `addAttachedFile('')` would be a no-op.
      if (isItemEntry(f)) chatContext.addItemAttachment(f)
      else chatContext.addAttachedFile(f.path, f.isDir, f.startLine, f.endLine)
    }
    useToast().show(gt('quoteBar.addedToChat'), { icon: 'attach', type: 'success', duration: 1500 })
    // Already on this session; "open" is a no-op, and there is nothing to
    // reveal that is not already in front of the user.
    return true
  }

  for (const q of request.quotes) chatContext.stageQuoteIntoDraft(sessionId, q, q.note)
  for (const f of request.attachments) chatContext.stageAttachmentIntoDraft(sessionId, f)

  if (request.openAfter) {
    // Open LAST: `switchSession` snapshots the live input on the way out, so
    // doing it after the staging above cannot disturb the payload we just
    // parked in the target's draft.
    openTargetSession(sessionId)
    useToast().show(
      gt(isNew ? 'quoteBar.openAndCreated' : 'quoteBar.addedToChat'),
      { icon: 'attach', type: 'success', duration: 2000 },
    )
    return true
  }

  // Say where it went: the card is not on screen, so a bare "added" would look
  // like nothing happened. The create row's plain click reaches here too, and
  // it must NOT claim the session was opened.
  useToast().show(
    gt(isNew ? 'quoteBar.createdSession' : 'quoteBar.addedToSessionDraft'),
    { icon: 'attach', type: 'success', duration: 2000 },
  )
  return true
}

/**
 * Confirm the pending request against the chosen session and close the picker.
 * A no-op when nothing is pending (e.g. a stray event after cancel).
 *
 * `opts.openAfter` comes from the picker's "add and open" button.
 *
 * In the `choose` intent there is no payload: the pick is recorded for the quote
 * bar and the user keeps composing. `openAfter` is meaningless there — the bar
 * is still on screen, so jumping to the session would abandon the draft.
 */
export async function confirmTarget(target: SessionTarget, opts: { openAfter?: boolean } = {}): Promise<void> {
  if (pickerIntent.value === 'choose') {
    pickerOpen.value = false
    pickerScopeTarget.value = null
    pickerIntent.value = 'deliver'
    if (target.kind === 'session') {
      const identity = useSessionIdentity()
      const meta = metaFor(target.id)
      setChosenTarget({
        id: target.id,
        title: target.id === identity.currentSessionId.value
          ? identity.currentSessionTitle.value
          : meta.title,
        agentId: target.id === identity.currentSessionId.value
          ? identity.currentAgentId.value
          : meta.agentId,
      })
      return
    }
    // `create`: the destination must EXIST to be shown in the bar, so the row
    // creates the session here and records it. Deferring creation to send time
    // (the earlier behaviour) left the bar with nothing it could name, which
    // made the row look broken — it closed the sheet and did nothing visible.
    // The empty session this can leave behind if the user abandons the bar is
    // the same one the "+ new session" button makes, and is just as removable.
    const created = await resolveTargetId(target)
    if (!created.id) return
    setChosenTarget({ id: created.id, title: created.title, agentId: created.agentId })
    return
  }

  const request = pending.value
  pickerOpen.value = false
  pending.value = null
  pickerScopeTarget.value = null
  if (!request) return
  if (opts.openAfter) request.openAfter = true
  await dispatchToTarget(target, request)
}

/**
 * Title + agent of a session the picker listed, for the bar's "发送到" row.
 *
 * The picker already fetched the list; the row only needs those two fields, so
 * the lookup is registered by the dialog instead of issuing a second request
 * from the bar.
 */
let metaLookup: ((sessionId: string) => { title: string; agentId: string }) | null = null

export function setTargetMetaLookup(
  fn: ((sessionId: string) => { title: string; agentId: string }) | null,
): void {
  metaLookup = fn
}

function metaFor(sessionId: string): { title: string; agentId: string } {
  return metaLookup ? metaLookup(sessionId) : { title: '', agentId: '' }
}
