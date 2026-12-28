/**
 * TypeScript mirror of `internal/grouprouting` (Go).
 *
 * Both group-chat modes express themselves through ONE unified signal: a
 * `cb-schedule` fenced code block holding one JSON object (see blockFence.ts):
 *
 *   ```cb-schedule
 *   {"schedule":"group-mention","data":{"targets":["A","B"],"text":"给 A、B 的内容"}}
 *   ```
 *   ```cb-schedule
 *   {"schedule":"group-mention","data":{"targets":["C"],"private":true,"text":"只有 C 能看到的密送"}}
 *   ```
 *   ```cb-schedule
 *   {"schedule":"group-end"}
 *   ```
 *
 *   - HOST mode: the host names the next speakers (targets) and hands them a
 *     directive (text).
 *   - FREE mode: any member names the member(s) it wants to hand the floor to.
 *
 * These are ENGINE-INTERNAL schedule signals (a `cb-schedule` fence, not a
 * card): parsed here and stripped from the bubble, never rendered.
 *
 * Kept in sync with the Go implementation by
 * `internal/grouprouting/testdata/parity_corpus.json`.
 *
 * Contract (mirrors the Go side): detect-then-parse; an unparseable
 * `group-mention` block is NEVER stripped — the caller keeps the original text
 * visible. Status blocks (group-end / goal-satisfied) are fail-closed: they
 * are recognised and stripped even when the JSON is malformed.
 *
 * Legacy XML tags (`<clawbench-mention>` …) are NOT recognised at all.
 */

import { fuzzyMatch } from '@/utils/completionMatch.ts'
import {
  SCHED_GOAL_SATISFIED,
  SCHED_GROUP_END,
  SCHED_GROUP_MENTION,
  SCHEDULE_LANGUAGE,
  replaceBlocks,
  scanBlocks,
  stripBlocks,
  type Block,
} from '@/utils/blockFence.ts'

export interface MentionEntry {
  /** Named members the block addresses, in order, trimmed, empties dropped. */
  targets: string[]
  /** The block's text, trimmed. */
  content: string
  /** Whether the block carried `"private": true`. */
  private: boolean
  /** 'parallel' when the block carried `"mode":"parallel"`, else 'sequential'. */
  mode: DeliveryMode
}

export type DeliveryMode = 'sequential' | 'parallel'

/**
 * MentionGroup is one public mention block flattened for the orchestrator: the
 * members it names plus how they should speak. It is the source of truth for
 * routing (`speakers` is derived from it), because it preserves the PER-BLOCK
 * boundary that the flat `speakers` list loses.
 */
export interface MentionGroup {
  /** The block's targets, in order, trimmed, de-duplicated across groups. */
  members: string[]
  /** Whether this group speaks concurrently. */
  parallel: boolean
  /** This block's text (the directive handed to its members). */
  instruction: string
}

export interface BccEntry {
  /** Named members the note is addressed to, in order, trimmed. */
  targets: string[]
  /** The note's text, trimmed. */
  content: string
}

export interface GroupRouting {
  found: boolean
  speakers: string[]
  /**
   * The ordered list of PUBLIC mention blocks, flattened to members + mode +
   * instruction. The source of truth for routing (`speakers` is its flat
   * de-duplicated concatenation).
   */
  groups: MentionGroup[]
  instruction: string
  /** Prose outside every engine block before the first public mention block. */
  before: string
  /** Prose outside every engine block after the last public mention block. */
  after: string
  /** Every well-formed private note, in order. */
  bcc: BccEntry[]
  /** Every well-formed mention block, in order. */
  mentions: MentionEntry[]
  end: boolean
  /** Whether the speaker declared the goal met (a goal-satisfied block). */
  goalSatisfied: boolean
  raw: string
}

function isStatusSignal(name: string): boolean {
  return name === SCHED_GROUP_END || name === SCHED_GOAL_SATISFIED
}

function isEngineSignal(name: string): boolean {
  return name === SCHED_GROUP_MENTION || isStatusSignal(name)
}

/**
 * mentionFromBlock reads a group-mention block's data. Returns null when the
 * block is malformed (invalid JSON, targets not a non-empty array of non-empty
 * strings). Unknown / wrongly typed mode, private or text fall back to
 * defaults and never make the block malformed.
 */
function mentionFromBlock(b: Block): MentionEntry | null {
  if (b.name !== SCHED_GROUP_MENTION || !b.valid || !b.data) return null
  const rawTargets = b.data.targets
  if (!Array.isArray(rawTargets)) return null
  const targets: string[] = []
  for (const t of rawTargets) {
    if (typeof t !== 'string') return null
    const s = t.trim()
    if (s !== '') targets.push(s)
  }
  if (targets.length === 0) return null
  const text = typeof b.data.text === 'string' ? b.data.text.trim() : ''
  const priv = b.data.private === true
  const mode: DeliveryMode =
    typeof b.data.mode === 'string' && b.data.mode.trim().toLowerCase() === 'parallel'
      ? 'parallel'
      : 'sequential'
  return { targets, content: text, private: priv, mode }
}

/** stripEngineBlocks removes every engine block (mentions and status blocks). */
function stripEngineBlocks(text: string): string {
  return stripBlocks(text, SCHEDULE_LANGUAGE, (b) => isEngineSignal(b.name))
}

/** parseGroupRouting locates every mention block in an agent message. */
export function parseGroupRouting(text: string): GroupRouting {
  const res: GroupRouting = {
    found: false, speakers: [], groups: [], instruction: '', before: '', after: '',
    bcc: [], mentions: [], end: false, goalSatisfied: false, raw: '',
  }
  const blocks = scanBlocks(text || '', SCHEDULE_LANGUAGE)
  if (blocks.length === 0) return res

  let firstPublicStart = -1
  let lastPublicEnd = -1
  for (const b of blocks) {
    if (b.name === SCHED_GROUP_MENTION) {
      const entry = mentionFromBlock(b)
      if (!entry) continue // malformed: not a mention, leave the block in place
      res.mentions.push(entry)
      res.raw = b.raw
      if (!entry.private) {
        if (firstPublicStart < 0) firstPublicStart = b.start
        lastPublicEnd = b.end
      }
    } else if (b.name === SCHED_GROUP_END) {
      res.end = true
      if (!res.raw) res.raw = b.raw
    } else if (b.name === SCHED_GOAL_SATISFIED) {
      res.goalSatisfied = true
      if (!res.raw) res.raw = b.raw
    }
  }

  if (firstPublicStart < 0) {
    for (const b of blocks) {
      if (isEngineSignal(b.name)) {
        firstPublicStart = b.start
        break
      }
    }
  }
  if (firstPublicStart >= 0) {
    res.before = stripEngineBlocks(text.slice(0, firstPublicStart)).trim()
  }
  if (lastPublicEnd >= 0) {
    res.after = stripEngineBlocks(text.slice(lastPublicEnd)).trim()
  }
  if (res.mentions.length === 0) return res

  res.found = true
  // Derive the routing view: `groups` is the source of truth (per-block
  // boundary + mode + instruction); `speakers` is its flat de-duplicated
  // concatenation. A member named by an earlier group is not re-listed.
  const seen = new Set<string>()
  for (const e of res.mentions) {
    if (e.private) {
      res.bcc.push({ targets: e.targets, content: e.content })
      continue
    }
    const group: MentionGroup = { members: [], parallel: e.mode === 'parallel', instruction: e.content }
    for (const t of e.targets) {
      if (seen.has(t)) continue
      seen.add(t)
      group.members.push(t)
      res.speakers.push(t)
    }
    if (group.members.length > 0) res.groups.push(group)
    if (e.content !== '') {
      if (res.instruction !== '') res.instruction += '\n\n'
      res.instruction += e.content
    }
  }
  return res
}

/**
 * hasScheduleWord is the cheap pre-filter: fences match case-insensitively
 * (blockFence.languageOf lowercases), so this guard must lowercase too — a
 * case-sensitive guard silently skipped stripping for `CB-SCHEDULE`.
 */
function hasScheduleWord(text: string): boolean {
  return text.toLowerCase().includes(SCHEDULE_LANGUAGE)
}

/** stripEndTag removes the group-end and goal-satisfied blocks from text. */
export function stripEndTag(text: string): string {
  const out = stripBlocks(text, SCHEDULE_LANGUAGE, (b) => isStatusSignal(b.name))
  return out === text ? text : out.trim()
}

/**
 * stripGoalSatisfiedTag removes ONLY the goal-satisfied block from text,
 * leaving mention blocks and prose untouched (the single-chat primitive).
 */
export function stripGoalSatisfiedTag(text: string): string {
  if (!text || !hasScheduleWord(text)) return text
  let hit = false
  const out = stripBlocks(text, SCHEDULE_LANGUAGE, (b) => {
    if (b.name === SCHED_GOAL_SATISFIED) {
      hit = true
      return true
    }
    return false
  })
  return hit ? out.trim() : text
}

/**
 * stripGroupProtocolTags removes every engine block while keeping the PUBLIC
 * prose: public mention blocks are unwrapped (their text survives), private
 * mentions are removed entirely (fail-closed), malformed mention blocks are
 * dropped whole (fail-closed), and status blocks are dropped.
 *
 * It is what a member should see of the HOST's speech in host mode, and it is
 * ALSO the fail-closed primitive for the reading-summary / TTS / push / quote
 * boundaries (texts that leave the device or are spoken aloud).
 */
export function stripGroupProtocolTags(text: string): string {
  if (!text || !hasScheduleWord(text)) return text
  const replaced = replaceMentions(text, (entry) => (entry && !entry.private ? entry.content : ''))
  const out = stripEndTag(replaced)
  return out === text ? text : out.trim()
}

/**
 * stripGroupBccSpans removes EVERY mention block from text (well-formed,
 * malformed or private) and returns the remainder trimmed. Fail-closed
 * primitive for the INJECTION boundary.
 */
export function stripGroupBccSpans(text: string): string {
  return stripMentionBlocks(text).trim()
}

function stripMentionBlocks(text: string): string {
  return stripBlocks(text, SCHEDULE_LANGUAGE, (b) => b.name === SCHED_GROUP_MENTION)
}

/**
 * replaceMentions rewrites every group-mention block using fn: fn receives the
 * parsed entry, or null when the block is malformed (the caller typically drops
 * it — fail-closed). Other blocks are left untouched.
 */
function replaceMentions(text: string, fn: (entry: MentionEntry | null) => string): string {
  if (!text || !hasScheduleWord(text)) return text
  return replaceBlocks(
    text,
    SCHEDULE_LANGUAGE,
    (b) => b.name === SCHED_GROUP_MENTION,
    (b) => fn(mentionFromBlock(b)),
  )
}

/** A minimal speaker shape the mention-name resolver needs. */
export interface MentionSpeaker {
  name: string
}

/**
 * resolveMentionDisplayName maps a raw mention target to the label shown in an
 * inline @chip. `userDisplay` is what the reserved human target renders as.
 */
export function resolveMentionDisplayName(
  target: string,
  resolveId: ((t: string) => MentionSpeaker | null) | null | undefined,
  resolveName: ((t: string) => MentionSpeaker | null) | null | undefined,
  userDisplay: string,
  userTarget: string = GROUP_USER_TARGET_NAME,
): string {
  if (target === userTarget) return userDisplay
  const clean = target.replace(/^[@＠]/, '').trim()
  if (clean === userTarget) return userDisplay
  const byId = resolveId?.(clean) || resolveId?.(target)
  if (byId?.name) return byId.name
  const byName = resolveName?.(clean) || resolveName?.(target)
  if (byName?.name) return byName.name
  return clean || target
}

/** The inline chip class the message renderer styles (and DOMPurify must keep). */
export const MENTION_CHIP_CLASS = 'msg-mention-chip'

/**
 * stripTrailingSpecParentheses strips at the LAST opening bracket of the same
 * width when the string ends with its closing bracket, mirroring Go.
 */
export function stripTrailingSpecParentheses(name: string): string {
  const s = name.trim()
  if (s.endsWith('）')) {
    const i = s.lastIndexOf('（')
    return i > 0 ? s.slice(0, i).trim() : s
  }
  if (s.endsWith(')')) {
    const i = s.lastIndexOf('(')
    return i > 0 ? s.slice(0, i).trim() : s
  }
  return s
}

/** normalizeSpeakerTarget trims a target and strips one leading @/＠. */
export function normalizeSpeakerTarget(target: string): string {
  return (target || '').trim().replace(/^[@＠]/, '')
}

/** matchSpeakerName checks a target against a speaker name (or one stripped of a trailing parenthetical). */
export function matchSpeakerName(target: string, name: string | undefined): boolean {
  const t = normalizeSpeakerTarget(target)
  const nm = (name || '').trim()
  if (!t || !nm) return false
  if (t === nm) return true
  const stripped = stripTrailingSpecParentheses(t)
  if (stripped && stripped !== t && stripped === nm) return true
  return false
}

/** The reserved group-chat participant name of the HUMAN user (mirrors Go). */
export const GROUP_USER_TARGET_NAME = 'User'

/**
 * renderMentionChips rewrites a message body for DISPLAY: each well-formed
 * public mention block becomes inline `@target` chips followed by its text,
 * each private mention is dropped entirely (fail-closed), and status blocks
 * are removed. Malformed mention blocks are left verbatim.
 */
export function renderMentionChips(text: string, resolveTarget?: (target: string) => string): string {
  const label = (t: string) => (resolveTarget ? resolveTarget(t) : t)
  const cleaned = replaceBlocks(
    text,
    SCHEDULE_LANGUAGE,
    (b) => b.name === SCHED_GROUP_MENTION,
    (b) => {
      const entry = mentionFromBlock(b)
      if (entry === null) return b.raw // malformed block: keep verbatim
      if (entry.private) return ''
      const at = entry.targets.map((t) => `<span class="${MENTION_CHIP_CLASS}">@${escapeChipText(label(t))}</span>`).join(' ')
      return entry.content === '' ? at + ' ' : at + ' ' + entry.content + ' '
    },
  )
  return stripEndTag(cleaned).trim()
}

/** escapeChipText HTML-escapes a target name. */
function escapeChipText(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
}

/** The minimum shape buildMemberCandidates needs from a group member. */
export interface MentionableMember {
  id: string
  name: string
  /** 禁用：仍是在群成员，但当前不参与调度，故不进 @ 候选。 */
  disabled?: boolean
  /** The underlying agent id. */
  agentId?: string
  /** The member's own avatar snapshot. */
  avatar?: string
  /** The member's backend. */
  backend?: string
  /** The underlying REAL agent name. */
  agentName?: string
}

/** A member candidate for the `@` completion menu. */
export interface MemberCandidate {
  key: string
  label: string
  description: string
  /** The member ROW id written into the mention block on select. */
  mentionMemberId: string
  agentId?: string
  avatar?: string
  backend?: string
  agentName?: string
  positions?: number[]
  score?: number
}

/**
 * buildMemberCandidates returns the group members matching `query`, for the
 * `@` completion menu. Disabled members are excluded (not scheduled right now).
 */
export function buildMemberCandidates(members: MentionableMember[], query: string): MemberCandidate[] {
  const q = query.trim()
  const out: MemberCandidate[] = []
  for (const m of members) {
    if (m.disabled) continue
    if (!m.id || !m.name) continue
    const match = q ? fuzzyMatch(q, m.name) : null
    if (q && !match) continue
    out.push({
      key: `member:${m.id}`,
      label: m.name,
      description: '',
      mentionMemberId: m.id,
      agentId: m.agentId,
      avatar: m.avatar,
      backend: m.backend,
      agentName: m.agentName,
      positions: match?.positions,
      score: match?.score,
    })
  }
  return out
}

/** One staged member card, as the input serializes it on send. */
export interface MentionCardSpec {
  /** The member ROW id (targets value). */
  memberId: string
  /** The card's annotation — a PRIVATE note to that member. '' = no note. */
  note?: string
}

/**
 * serializeMentionCards turns the input's member cards into the protocol text a
 * send carries. Each card yields ONE public mention block (empty text: the card
 * is a "who should speak" marker), and a card WITH a note yields an additional
 * private block carrying that note (the 密送 channel). Public blocks first, then
 * private ones.
 */
export function serializeMentionCards(cards: MentionCardSpec[]): string {
  const seen = new Set<string>()
  const publicParts: string[] = []
  const privateParts: string[] = []
  for (const c of cards) {
    const id = c.memberId
    if (!id || seen.has(id)) continue
    seen.add(id)
    publicParts.push(mentionBlock({ targets: [id] }))
    const note = sanitizeNoteBody(c.note)
    if (note) privateParts.push(mentionBlock({ targets: [id], private: true, text: note }))
  }
  return [...publicParts, ...privateParts].join('\n')
}

/** buildMentionTag renders the block a user's @-mention of a member inserts. */
export function buildMentionTag(memberRowId: string): string {
  return mentionBlock({ targets: [memberRowId] }) + '\n'
}

interface MentionData {
  targets: string[]
  private?: boolean
  text?: string
}

/** mentionBlock renders one group-mention cb-schedule block. */
export function mentionBlock(data: MentionData): string {
  const payload = { schedule: SCHED_GROUP_MENTION, data }
  return '```cb-schedule\n' + JSON.stringify(payload) + '\n```'
}

/**
 * sanitizeNoteBody strips any fence opener from a note body so a crafted note
 * cannot terminate its own block early and leak the remainder as prose.
 */
function sanitizeNoteBody(note: string | undefined): string {
  if (!note) return ''
  return note.replace(/`{3,}|~{3,}/g, '').trim()
}
