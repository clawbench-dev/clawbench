/**
 * TypeScript mirror of `internal/blockfence` (Go): the single implementation
 * of this project's two fenced-code-block envelopes.
 *
 *   - `cb-card`      — a DECLARED card (see internal/cardkit, rendered by the
 *      frontend as a card). Top-level JSON: {"card":"<tag>","data":{…}}.
 *   - `cb-schedule`  — an ENGINE-INTERNAL schedule signal (group-chat routing,
 *      workflow route). Never shown, never drawn. Top-level JSON:
 *      {"schedule":"<name>","data":{…}}.
 *
 * They must not share a name: "card" means something the user sees. This
 * module only scans a fence + one JSON object of the language you ask for;
 * it never treats one language as the other.
 *
 * Fence reading rules are copied from deepseek-harness's action-card scanner
 * (same as the Go side, rule for rule): a fence opens with at least three
 * backticks or tildes after at most three spaces, optionally after a list
 * marker; it closes at a same-character fence at least as long indented at
 * most three spaces past the content column (or the line start outside a
 * list); an unclosed fence runs to the end of the text. Fences in block
 * quotes or indented four+ spaces are not read, and neither is a fence nested
 * inside another fence.
 */

/** Fence languages. Each names the top-level JSON key it reads. */
export const CARD_LANGUAGE = 'cb-card'
export const SCHEDULE_LANGUAGE = 'cb-schedule'

/** Engine schedule names (the value of the "schedule" key). Closed set. */
export const SCHED_GROUP_MENTION = 'group-mention'
export const SCHED_GROUP_END = 'group-end'
export const SCHED_GOAL_SATISFIED = 'goal-satisfied'
export const SCHED_WORKFLOW_ROUTE = 'workflow-route'
export const SCHED_CLARIFY_DONE = 'clarify-done'

export interface Block {
  /** Offsets of the whole fence in the source text. */
  start: number
  end: number
  /** Source slice of the fence (opening through closing line). */
  raw: string
  /** Fence body (de-indented). */
  content: string
  /** The fence language asked for (cb-card or cb-schedule). */
  language: string
  /** The top-level name: "card" value for cb-card, "schedule" for cb-schedule. */
  name: string
  /** Top-level "data" object (parsed) or null. */
  data: Record<string, unknown> | null
  /** Content is one JSON object with only the name key and data, valid shape. */
  valid: boolean
}

function titleKey(language: string): string {
  return language === SCHEDULE_LANGUAGE ? 'schedule' : 'card'
}

const FENCE_OPENING = /^( {0,3})((?:[-+*]|\d{1,9}[.)]) {1,4})?(`{3,}|~{3,})(.*)$/
const NAME_FALLBACK = /"(?:card|schedule)"\s*:\s*"([A-Za-z0-9][A-Za-z0-9_-]*)"/g

function isWordChar(ch: string): boolean {
  return /[A-Za-z0-9_-]/.test(ch)
}

/** The leading run of letters, digits, `_` and `-` of an info string's first word, lowercased. */
function languageOf(info: string): string {
  const t = info.trim()
  let end = 0
  while (end < t.length && isWordChar(t[end])) end++
  return t.slice(0, end).toLowerCase()
}

interface RawFence {
  start: number
  end: number
  content: string
}

function matchingFences(text: string, language: string): RawFence[] {
  const out: RawFence[] = []
  interface Open {
    start: number
    char: string
    minLen: number
    closingIndent: number
    outdent: number
    want: boolean
    content: string[]
  }
  let open: Open | null = null
  let pos = 0
  while (pos <= text.length) {
    let lineEnd = text.indexOf('\n', pos)
    if (lineEnd < 0) lineEnd = text.length
    let line = text.slice(pos, lineEnd)
    if (line.endsWith('\r')) line = line.slice(0, -1)

    if (open === null) {
      const m = FENCE_OPENING.exec(line)
      if (m) {
        const indent = m[1] || ''
        const item = m[2] || ''
        const marker = m[3] || ''
        const info = m[4] || ''
        const isBacktick = marker.startsWith('`')
        if (!(isBacktick && info.includes('`'))) {
          const width = indent.length + item.length
          const closingIndent = item !== '' ? width + 3 : 3
          open = {
            start: pos,
            char: marker[0],
            minLen: marker.length,
            closingIndent,
            outdent: width,
            want: languageOf(info) === language,
            content: [],
          }
        }
      }
    } else {
      const closingRe = new RegExp(
        '^ {0,' + open.closingIndent + '}' + escapeRegExp(open.char) + '{' + open.minLen + ',}[ \\t]*$',
      )
      if (closingRe.test(line)) {
        if (open.want) out.push({ start: open.start, end: lineEnd, content: open.content.join('\n') })
        open = null
      } else if (open.want) {
        open.content.push(outdent(line, open.outdent))
      }
    }
    if (lineEnd === text.length) break
    pos = lineEnd + 1
  }
  if (open !== null && open.want) {
    out.push({ start: open.start, end: text.length, content: open.content.join('\n') })
  }
  return out
}

function escapeRegExp(s: string): string {
  return s.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
}

function outdent(line: string, width: number): string {
  let n = 0
  while (n < width && n < line.length && line[n] === ' ') n++
  return line.slice(n)
}

function salvageName(content: string): string {
  NAME_FALLBACK.lastIndex = 0
  const m = NAME_FALLBACK.exec(content)
  return m ? m[1] : ''
}

function readBlock(f: RawFence, text: string, language: string): Block {
  const blk: Block = {
    start: f.start,
    end: f.end,
    raw: text.slice(f.start, f.end),
    content: f.content,
    language,
    name: '',
    data: null,
    valid: false,
  }
  const key = titleKey(language)
  const trimmed = f.content.trim()
  let obj: unknown
  try {
    obj = JSON.parse(trimmed)
  } catch {
    blk.name = salvageName(f.content)
    return blk
  }
  if (typeof obj !== 'object' || obj === null || Array.isArray(obj)) {
    blk.name = salvageName(f.content)
    return blk
  }
  const rec = obj as Record<string, unknown>
  if (typeof rec[key] === 'string') blk.name = (rec[key] as string).trim()
  for (const k of Object.keys(rec)) {
    if (k !== key && k !== 'data') return blk
  }
  if (!blk.name) return blk
  if ('data' in rec) {
    if (typeof rec.data !== 'object' || rec.data === null || Array.isArray(rec.data)) return blk
    blk.data = rec.data as Record<string, unknown>
  }
  blk.valid = true
  return blk
}

/** scanBlocks returns every fence of text whose language is `language`, in order. */
export function scanBlocks(text: string, language: string): Block[] {
  if (!text) return []
  if (!text.includes('```') && !text.includes('~~~')) return []
  if (!text.toLowerCase().includes(language)) return []
  return matchingFences(text, language).map((f) => readBlock(f, text, language))
}

/** stripBlocks removes every block of `language` for which drop returns true. */
export function stripBlocks(text: string, language: string, drop: (b: Block) => boolean): string {
  const blocks = scanBlocks(text, language)
  if (blocks.length === 0) return text
  let out = ''
  let cursor = 0
  for (const b of blocks) {
    if (!drop(b)) continue
    if (b.start > cursor) out += text.slice(cursor, b.start)
    cursor = b.end
  }
  out += text.slice(cursor)
  return out
}

/** replaceBlocks rewrites every block of `language` for which hit returns true via fn. */
export function replaceBlocks(
  text: string,
  language: string,
  hit: (b: Block) => boolean,
  fn: (b: Block) => string,
): string {
  const blocks = scanBlocks(text, language)
  if (blocks.length === 0) return text
  let out = ''
  let cursor = 0
  for (const b of blocks) {
    if (!hit(b)) continue
    if (b.start > cursor) out += text.slice(cursor, b.start)
    out += fn(b)
    cursor = b.end
  }
  out += text.slice(cursor)
  return out
}
