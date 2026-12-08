import { ref } from 'vue'
import type { FileEntry } from '@/utils/fileAttachmentUtils'
import type { QuoteItem, QuoteSourceKind } from '@/utils/quoteItem'

/**
 * A quote as it travels between surfaces (no id/note yet).
 *
 * Derived from `QuoteItem` rather than re-declared: this shape was copied into
 * three places historically (here, `QuoteItem`, `PendingQuote`), and every new
 * locator had to be added to all of them or be silently dropped on one path.
 * `id`/`note` are added by whoever stages the quote (see `StagedQuote`).
 *
 * `sourceKind` is relaxed to optional because a producer that does not know the
 * origin (a plain markdown selection) may omit it — `fromStagedQuote` infers it
 * from url/path at that point. Everything else stays as strict as `QuoteItem`,
 * which is the point of deriving instead of re-typing.
 */
export type QuoteData = Omit<QuoteItem, 'id' | 'note' | 'sourceKind'> & {
  sourceKind?: QuoteSourceKind
}

export interface StagedQuote extends QuoteData {
  id: string
  note: string
}

/**
 * A staged group-chat member card: the user @-names a member in a group
 * session, and may attach a PRIVATE note (密送) meant for that member alone.
 *
 * The card is the input-side representation; on send it is serialized to the
 * group protocol text (see serializeMentionCards). Keeping the identity here —
 * the member ROW id, never the display name — is what makes a rename or a
 * duplicate name safe: the tag is written from `memberId`, not from `name`.
 */
export interface StagedMention {
  id: string
  /** The member ROW id (the tag's targets value). */
  memberId: string
  /** Display name, for the card label and the mention chips. */
  name: string
  /** Underlying agent id — used to fall back to the AGENT avatar when the
   *  member has no avatar of its own. */
  agentId?: string
  /** Resolved avatar for the card: the member's own snapshot when set, else the
   *  underlying agent's avatar (resolved by the caller at pick time). */
  memberAvatar?: string
  /** Member backend, for the built-in icon when no custom avatar is set. */
  backend?: string
  /** The private note (密送) for this member. '' = none. */
  note: string
}

// ───────────────────────────────────────────────────────────
// Module-level singleton state — shared across the whole app.
// useChatContext unifies "context sent to chat" from any tab:
//   - attachedFiles: files to include as context
//   - quoteData: code selection referenced from file preview
// ───────────────────────────────────────────────────────────

const attachedFiles = ref<FileEntry[]>([])
const quoteData = ref<QuoteData | null>(null)
const stagedQuotes = ref<StagedQuote[]>([])
const stagedMentions = ref<StagedMention[]>([])
let quoteId = 0
let mentionId = 0

// ── Per-session attachment draft ──
// Mirrors ChatInputBar's draftCache for text: when switching sessions, the
// current session's attached files + staged quotes are snapshotted here and
// restored when the user switches back. Without this, attachments vanish on
// session switch while the typed text survives (see ChatInputBar draftCache).
interface AttachmentSnapshot {
  files: FileEntry[]
  quotes: StagedQuote[]
  quote: QuoteData | null
  mentions: StagedMention[]
}

const attachmentDrafts = new Map<string, AttachmentSnapshot>()

// ── Draft persistence ──
//
// The draft map is module-level, so it survives session switches and project
// switches (the app subtree is rebuilt, the module is not). It does NOT survive
// a page reload, and that is what made the session picker's "add" path lie: the
// toast says "added to that session's input", but after a refresh the card was
// gone with no trace.
//
// sessionStorage (not localStorage) because these are ephemeral, tab-scoped
// staging buffers: a second tab must not inherit another tab's half-composed
// attachment list, and the single-tab guard means there is only ever one writer.
// Failures are swallowed — quota or a disabled storage must never break the
// in-memory path, which is what the current session actually uses.
const DRAFT_STORAGE_KEY = 'clawbench-attachment-drafts'
// A quote carries its verbatim text, so a big selection can be large. Above
// this the whole map is left in memory only rather than risking the quota (a
// failed write would otherwise throw on EVERY subsequent edit).
const DRAFT_STORAGE_MAX_BYTES = 512 * 1024

function loadAttachmentDrafts(): void {
  try {
    const raw = sessionStorage.getItem(DRAFT_STORAGE_KEY)
    if (!raw) return
    const parsed = JSON.parse(raw) as Record<string, AttachmentSnapshot>
    for (const [sessionId, snap] of Object.entries(parsed || {})) {
      if (!sessionId || !snap || !Array.isArray(snap.files) || !Array.isArray(snap.quotes)) continue
      attachmentDrafts.set(sessionId, {
        files: snap.files,
        quotes: snap.quotes,
        quote: snap.quote ?? null,
        mentions: Array.isArray(snap.mentions) ? snap.mentions : [],
      })
    }
  } catch {
    // Corrupt or unavailable storage: start with no drafts rather than failing
    // module init (the app would otherwise not boot at all).
  }
}

function persistAttachmentDrafts(): void {
  try {
    if (attachmentDrafts.size === 0) {
      sessionStorage.removeItem(DRAFT_STORAGE_KEY)
      return
    }
    const encoded = JSON.stringify(Object.fromEntries(attachmentDrafts))
    if (encoded.length > DRAFT_STORAGE_MAX_BYTES) {
      sessionStorage.removeItem(DRAFT_STORAGE_KEY)
      return
    }
    sessionStorage.setItem(DRAFT_STORAGE_KEY, encoded)
  } catch {
    // Quota exceeded / storage disabled: keep the in-memory copy, which is what
    // the current session uses. Never let bookkeeping break staging.
  }
}

loadAttachmentDrafts()

/**
 * Identity of an attached file entry. A path may carry MULTIPLE independent
 * references: a plain whole-file attach (no lines), and one or more distinct
 * line ranges (e.g. quoting a Mermaid diagram's source fence). The composite
 * key (path, startLine ?? 0, endLine ?? 0) keeps them separate, so attaching a
 * diagram range to a file that is already attached as a whole keeps both.
 */
function sameEntry(a: FileEntry, b: FileEntry): boolean {
  // URL attachments are identified by their address, not a path.
  if (a.kind === 'url' || b.kind === 'url') return a.kind === b.kind && a.url === b.url
  return a.path === b.path
    && (a.startLine ?? 0) === (b.startLine ?? 0)
    && (a.endLine ?? 0) === (b.endLine ?? 0)
}

/**
 * Attach a file entry. Returns whether it was actually added — false when the
 * path is empty or the exact same entry is already attached. Callers that
 * report the outcome to the user (a multi-item drop) need this to distinguish
 * "added" from "already there".
 */
function addAttachedFile(path: string, isDir: boolean = false, startLine?: number, endLine?: number): boolean {
  if (!path) return false
  const candidate: FileEntry = { path, isDir, startLine, endLine }
  if (attachedFiles.value.some(f => sameEntry(f, candidate))) return false
  attachedFiles.value.push(candidate)
  return true
}

/**
 * Attach an external URL (e.g. a GitHub issue or PR) to the chat context.
 *
 * The entry carries kind="url" so the backend never tries to resolve it as a
 * local path. `label` is the chip text (e.g. "owner/repo#123"); the URL itself
 * is what gets sent.
 */
function addUrlAttachment(url: string, label: string) {
  if (!url) return
  const candidate: FileEntry = { path: label || url, kind: 'url', url }
  if (attachedFiles.value.some(f => f.kind === 'url' && f.url === url)) return
  attachedFiles.value.push(candidate)
}

function removeAttachedFile(index: number) {
  attachedFiles.value.splice(index, 1)
}

/**
 * Attach a structured item dragged out of a hosted app (a todo, a task, …).
 *
 * The entry has NO path: its identity is the whole payload (see
 * `fileEntryKey`), because two different todos may share a title. Returns
 * whether it was added — false when the same item is already staged, so the
 * drop handler can say "already attached" instead of silently doing nothing.
 */
function addItemAttachment(entry: FileEntry): boolean {
  if (!entry || entry.kind !== 'item') return false
  // Title/subtitle are trimmed (they are single-line labels); the body keeps its
  // own line breaks because it is the item's verbatim content.
  const title = (entry.title ?? '').trim()
  const subtitle = (entry.subtitle ?? '').trim()
  const text = entry.text ?? ''
  const images = [...(entry.images ?? [])]
  // Nothing to show and nothing to send → do not stage an empty card.
  if (!title && !text.trim() && images.length === 0) return false
  // `appId` must survive: it is what makes the card open the app it came from.
  // This copy used to rebuild the entry field by field, which silently dropped
  // it — the card rendered and sent fine, and clicking it did nothing.
  const appId = (entry.appId ?? '').trim()
  const candidate: FileEntry = {
    path: '',
    kind: 'item',
    title,
    subtitle,
    text,
    images,
    ...(appId ? { appId } : {}),
  }
  if (attachedFiles.value.some(f => sameItem(f, candidate))) return false
  attachedFiles.value.push(candidate)
  return true
}

/** Identity of an item entry: the whole payload, never just the title.
 *  The source app is part of it — two apps may stage an item with the same
 *  title, and they are different attachments. */
function sameItem(a: FileEntry, b: FileEntry): boolean {
  if (a.kind !== 'item' || b.kind !== 'item') return false
  return (a.appId ?? '') === (b.appId ?? '')
    && (a.title ?? '') === (b.title ?? '')
    && (a.subtitle ?? '') === (b.subtitle ?? '')
    && (a.text ?? '') === (b.text ?? '')
    && (a.images ?? []).join(',') === (b.images ?? []).join(',')
}

/**
 * Remove an attached entry by its IDENTITY rather than its path.
 *
 * Item cards (and any future pathless kind) cannot be removed through
 * `removeAttachedFileByPath`: `path` is empty, so it would match the first
 * empty-path entry and silently remove the wrong thing — or nothing at all.
 */
function removeAttachedEntry(entry: FileEntry) {
  const idx = attachedFiles.value.findIndex(f => sameItem(f, entry))
  if (idx >= 0) attachedFiles.value.splice(idx, 1)
}

/**
 * Remove an attached file entry.
 * With a line range, only the entry whose range matches exactly is removed
 * (a whole-file entry for the same path stays). Without lines, the first
 * path match is removed (legacy whole-file semantics; a path shown as
 * "attached" via hasAttachedFile(path) is detached here even when what is
 * attached is actually a diagram line-range).
 */
function removeAttachedFileByPath(path: string, startLine?: number, endLine?: number) {
  if (!path) return
  const idx = attachedFiles.value.findIndex(f =>
    startLine === undefined
      ? f.path === path
      : sameEntry(f, { path, startLine, endLine }))
  if (idx >= 0) attachedFiles.value.splice(idx, 1)
}

function toggleAttachedFile(path: string, isDir: boolean = false) {
  if (!path) return
  const idx = attachedFiles.value.findIndex(f => f.path === path)
  if (idx >= 0) {
    attachedFiles.value.splice(idx, 1)
  } else {
    attachedFiles.value.push({ path, isDir })
  }
}

/**
 * Whether a path (or a specific line range of it) is attached.
 * With a range, only an exact range match counts; without, any entry for the
 * path counts (a whole-file / image attach remains truthy when only a diagram
 * range is attached).
 */
function hasAttachedFile(path: string, startLine?: number, endLine?: number): boolean {
  return attachedFiles.value.some(f =>
    startLine === undefined
      ? f.path === path
      : sameEntry(f, { path, startLine, endLine }))
}

function setQuoteData(data: QuoteData | null) {
  quoteData.value = data
}

function sameQuote(a: QuoteData, b: QuoteData): boolean {
  // The LOCATORS are part of the identity, not just the label. A label is a
  // human-facing name and is not unique: two scheduled tasks may share a name
  // (the schema has no unique constraint), and two CI runs may share a workflow
  // name and number across repositories. Comparing only the label would collapse
  // them into a single card and silently drop one.
  //
  // The bag is compared WHOLE (every key, not a hand-picked list), so a locator
  // added later is part of the identity automatically — the same reason the bag
  // exists. Enumerating keys here is how `mailId` and `meetingToken` were
  // missed: two emails with the same subject and sender collapsed into one card
  // and the second annotation overwrote the first.
  return a.filePath === b.filePath
    && a.startLine === b.startLine
    && a.endLine === b.endLine
    && a.text === b.text
    && (a.url ?? '') === (b.url ?? '')
    && sameLocators(a.locators, b.locators)
}

/** Whether two locator bags describe the same source (missing key == empty). */
function sameLocators(a: QuoteData['locators'], b: QuoteData['locators']): boolean {
  // Empty values are dropped first: `{task: ''}` and `{}` mean the same thing
  // (no task locator), and a producer that writes an empty string instead of
  // omitting the key must not read as a different quote.
  const clean = (bag: QuoteData['locators']): Array<[string, string]> =>
    Object.entries(bag ?? {}).filter(([, v]) => v !== '')
  const ka = clean(a)
  const kb = clean(b)
  if (ka.length !== kb.length) return false
  const map = new Map(kb)
  for (const [key, value] of ka) {
    if (map.get(key) !== value) return false
  }
  return true
}

/**
 * Mint a staged quote into `list`, deduping against what is already there.
 *
 * Split out of addStagedQuote so the same identity rules (dedupe by locator,
 * normalize the note, mint a fresh id) apply whether the card lands in the
 * LIVE input or in another session's stored draft — see stageQuoteIntoDraft.
 * Duplicating the minting would let the two paths drift on dedupe.
 */
function mintQuote(list: StagedQuote[], data: QuoteData, note = ''): StagedQuote {
  const normalizedNote = note.trim()
  const existing = list.find(item => sameQuote(item, data))
  if (existing) {
    if (normalizedNote) existing.note = normalizedNote
    return existing
  }

  const item: StagedQuote = {
    ...data,
    id: `quote-${Date.now()}-${++quoteId}`,
    note: normalizedNote,
  }
  list.push(item)
  return item
}

function addStagedQuote(data: QuoteData, note = ''): StagedQuote {
  return mintQuote(stagedQuotes.value, data, note)
}

function removeStagedQuote(id: string) {
  const index = stagedQuotes.value.findIndex(item => item.id === id)
  if (index >= 0) stagedQuotes.value.splice(index, 1)
}

/**
 * Replace the annotation on a staged quote. No-op when the id is unknown.
 * Used by the quote detail drawer while the quote is still un-sent.
 */
function updateStagedQuoteNote(id: string, note: string) {
  const item = stagedQuotes.value.find(q => q.id === id)
  if (item) item.note = note.trim()
}

function clearQuotes() {
  quoteData.value = null
  stagedQuotes.value = []
}

function clearMentions() {
  stagedMentions.value = []
}

/**
 * Mint a member card into `list`, deduping by member row id.
 *
 * Dedupe is by ID (not name): the same member must never appear as two cards,
 * and two members sharing a display name must stay distinct. A re-pick updates
 * the existing card's identity fields rather than appending.
 */
function mintMention(list: StagedMention[], data: Omit<StagedMention, 'id' | 'note'>): StagedMention {
  const existing = list.find(item => item.memberId === data.memberId)
  if (existing) {
    existing.name = data.name
    if (data.agentId !== undefined) existing.agentId = data.agentId
    if (data.memberAvatar !== undefined) existing.memberAvatar = data.memberAvatar
    if (data.backend !== undefined) existing.backend = data.backend
    return existing
  }
  const item: StagedMention = {
    ...data,
    id: `mention-${Date.now()}-${++mentionId}`,
    note: '',
  }
  list.push(item)
  return item
}

function addStagedMention(data: Omit<StagedMention, 'id' | 'note'>): StagedMention {
  return mintMention(stagedMentions.value, data)
}

function removeStagedMention(id: string) {
  const index = stagedMentions.value.findIndex(item => item.id === id)
  if (index >= 0) stagedMentions.value.splice(index, 1)
}

/** Replace a member card's private note. No-op when the id is unknown. */
function updateStagedMentionNote(id: string, note: string) {
  const item = stagedMentions.value.find(m => m.id === id)
  if (item) item.note = note.trim()
}

function clearAll() {
  attachedFiles.value = []
  clearQuotes()
  clearMentions()
}

/**
 * Session id most recently snapshotted-and-cleared on departure.
 *
 * Makes a repeated departure from the SAME session idempotent: two overlapping
 * project switches both capture the same leaving session, and the second must
 * not overwrite the first's snapshot with the already-cleared (empty) live
 * state. Reset by `restoreAttachments` (a restore ends the departure), so a
 * genuine user-driven "removed everything, then left" still snapshots — that is
 * a different departure, not a repeat of this one.
 */
let lastDepartedSessionId: string | null = null

/** Whether the live staged input currently holds nothing. */
function liveStagedEmpty(): boolean {
  return attachedFiles.value.length === 0
    && stagedQuotes.value.length === 0
    && stagedMentions.value.length === 0
    && !quoteData.value
}

/**
 * Snapshot the current input attachments + staged quotes under a session id.
 * Called before switching away — the snapshot is restored when the user
 * switches back to that session.
 */
function snapshotAttachments(sessionId: string) {
  if (!sessionId) return
  // A second departure from the same session in one switch (concurrent project
  // switches) must not clobber the first snapshot — the live refs were already
  // cleared, so it would store an empty draft and lose the user's staged input.
  // A real "user removed everything then left" is a different departure:
  // restoreAttachments reset the marker in between, so it still snapshots.
  if (liveStagedEmpty() && lastDepartedSessionId === sessionId) return
  lastDepartedSessionId = sessionId
  attachmentDrafts.set(sessionId, {
    files: attachedFiles.value.map(f => ({ ...f })),
    quotes: stagedQuotes.value.map(q => ({ ...q })),
    quote: quoteData.value ? { ...quoteData.value } : null,
    mentions: stagedMentions.value.map(m => ({ ...m })),
  })
  persistAttachmentDrafts()
}

/**
 * Restore a previously snapshotted attachment draft for the given session.
 * Overwrites the current input state (call right after switching in).
 *
 * `onlyIfLiveEmpty` skips the restore when the live input already holds
 * something — used by the project switch, whose restore runs after the new
 * subtree is already interactive, so anything the user staged during that
 * window must not be discarded. The session-switch path leaves it off: there
 * the input was cleared up front and the target draft is meant to replace it.
 */
function restoreAttachments(sessionId: string, opts?: { onlyIfLiveEmpty?: boolean }) {
  if (!sessionId) return
  const snap = attachmentDrafts.get(sessionId)
  if (!snap) return
  if (opts?.onlyIfLiveEmpty && !liveStagedEmpty()) return
  // The departure is over — a later departure from this session is a new one.
  lastDepartedSessionId = null
  attachedFiles.value = snap.files.map(f => ({ ...f }))
  stagedQuotes.value = snap.quotes.map(q => ({ ...q }))
  quoteData.value = snap.quote ? { ...snap.quote } : null
  stagedMentions.value = (snap.mentions || []).map(m => ({ ...m }))
}

/** Drop the attachment draft for a session (e.g. when the session is destroyed). */
function discardAttachmentDraft(sessionId: string) {
  if (!sessionId) return
  attachmentDrafts.delete(sessionId)
  persistAttachmentDrafts()
  // The draft is gone — a later departure from this session is not a repeat.
  if (lastDepartedSessionId === sessionId) lastDepartedSessionId = null
}

/**
 * Get a session's stored draft, creating an empty one when absent.
 *
 * Creating on demand is load-bearing for the cross-session staging below:
 * `restoreAttachments` is a no-op when no snapshot exists, so staging into a
 * session the user has never opened would otherwise drop the card silently —
 * it would only surface if that session happened to have a draft already.
 */
function ensureAttachmentDraft(sessionId: string): AttachmentSnapshot {
  let snap = attachmentDrafts.get(sessionId)
  if (!snap) {
    snap = { files: [], quotes: [], quote: null, mentions: [] }
    attachmentDrafts.set(sessionId, snap)
  }
  return snap
}

/**
 * Stage a quote into ANOTHER session's draft instead of the live input.
 *
 * Used when the user picks a session that is not the one on screen (the
 * session picker). The card is written to that session's stored draft, so
 * `restoreAttachments` brings it into the input the moment the user opens that
 * session — the same mechanism that already preserves drafts across switches.
 *
 * Deliberately does NOT touch the live `stagedQuotes`: the current input is a
 * different session's draft, and polluting it would make the card appear in
 * the wrong conversation.
 */
function stageQuoteIntoDraft(sessionId: string, data: QuoteData, note = ''): StagedQuote | null {
  if (!sessionId) return null
  const staged = mintQuote(ensureAttachmentDraft(sessionId).quotes, data, note)
  persistAttachmentDrafts()
  return staged
}

/**
 * Stage a file/URL attachment into another session's draft.
 *
 * Mirror of stageQuoteIntoDraft for the "attach to chat" buttons. Returns
 * whether it was added (false when the same entry is already staged there), so
 * a caller can report "already attached" instead of silently double-adding.
 */
function stageAttachmentIntoDraft(sessionId: string, entry: FileEntry): boolean {
  if (!sessionId || !entry) return false
  // An item has no path, so the path guard below would reject it and the same
  // item dragged onto a session row would silently go nowhere.
  const item = entry.kind === 'item'
  if (!item && !entry.path) return false
  const snap = ensureAttachmentDraft(sessionId)
  const duplicate = item ? snap.files.some(f => sameItem(f, entry)) : snap.files.some(f => sameEntry(f, entry))
  if (duplicate) return false
  snap.files.push({ ...entry, ...(entry.images ? { images: [...entry.images] } : {}) })
  persistAttachmentDrafts()
  return true
}

/**
 * Put staged quote + member cards back into the live input.
 *
 * The send path clears them up front (so the user sees immediate feedback) and
 * restores on failure. Without this the cards are gone after a failed send while
 * the text no longer carries their tags — the @ intent and any private note
 * vanish with no trace. Snapshots are deep-copied on restore so a later edit
 * cannot mutate the captured list.
 */
function restoreStagedCards(mentions: StagedMention[], quotes: StagedQuote[]) {
  stagedMentions.value = mentions.map(m => ({ ...m }))
  stagedQuotes.value = quotes.map(q => ({ ...q }))
}

export function useChatContext() {
  return {
    attachedFiles,
    quoteData,
    stagedQuotes,
    stagedMentions,
    addAttachedFile,
    addUrlAttachment,
    addItemAttachment,
    removeAttachedFile,
    removeAttachedEntry,
    removeAttachedFileByPath,
    toggleAttachedFile,
    hasAttachedFile,
    setQuoteData,
    addStagedQuote,
    removeStagedQuote,
    updateStagedQuoteNote,
    clearQuotes,
    addStagedMention,
    removeStagedMention,
    updateStagedMentionNote,
    clearMentions,
    clearAll,
    snapshotAttachments,
    restoreAttachments,
    discardAttachmentDraft,
    stageQuoteIntoDraft,
    stageAttachmentIntoDraft,
    restoreStagedCards,
  }
}
