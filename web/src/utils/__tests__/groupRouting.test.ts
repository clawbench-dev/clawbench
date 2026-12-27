import { describe, expect, it } from 'vitest'
import {
  parseGroupRouting,
  stripGroupBccSpans,
  stripGroupProtocolTags,
  renderMentionChips,
  buildMemberCandidates,
  buildMentionTag,
  serializeMentionCards,
  resolveMentionDisplayName,
  stripGoalSatisfiedTag,
  stripTrailingSpecParentheses,
  matchSpeakerName,
  mentionBlock,
  MENTION_CHIP_CLASS,
} from '@/utils/groupRouting.ts'

import { blk } from '@/utils/__tests__/testSignalBlocks'

// 本文件的本地构造器：targets 在前（与共享 helper 的 gm(text, ...targets) 不同，
// 所以不叫 gm，免得写下一个测试时参数传反还照样通过）。
function mBlock(targets: string[], text?: string, extra?: Record<string, unknown>): string {
  const data: Record<string, unknown> = { targets, ...(extra ?? {}) }
  if (text !== undefined) data.text = text
  return blk({ schedule: 'group-mention', data })
}
const gEnd = blk({ schedule: 'group-end' })
const gGoal = blk({ schedule: 'goal-satisfied' })

describe('parseGroupRouting before/after (prose around mentions)', () => {
  it('is empty when the mention leads the message', () => {
    const r = parseGroupRouting(mBlock(['A'], '请谈谈'))
    expect(r.found).toBe(true)
    expect(r.before).toBe('')
    expect(r.after).toBe('')
  })

  it('returns the text preceding the mention', () => {
    const r = parseGroupRouting('A 的观点不错\n' + mBlock(['B'], '请回应'))
    expect(r.found).toBe(true)
    expect(r.before).toBe('A 的观点不错')
  })

  it('returns the text following the mention', () => {
    const r = parseGroupRouting(mBlock(['B'], '请回应') + '大家补充')
    expect(r.after).toBe('大家补充')
  })

  it('trims surrounding whitespace around the background', () => {
    const r = parseGroupRouting('\n  背景上下文 \n \n' + mBlock(['A'], '请表态'))
    expect(r.before).toBe('背景上下文')
  })

  it('is empty when no block is present', () => {
    const r = parseGroupRouting('普通发言，没有标签')
    expect(r.found).toBe(false)
    expect(r.before).toBe('')
  })

  it('still slices the background ahead of a malformed block (never strips)', () => {
    const r = parseGroupRouting('背景在此\n' + mBlock([], '空'))
    expect(r.found).toBe(false)
    expect(r.before).toBe('背景在此')
  })

  it('ignores the legacy XML tags entirely', () => {
    const legacy = '<clawbench-mention targets="B">请回应</clawbench-mention><clawbench-group-end/>'
    const r = parseGroupRouting(legacy)
    expect(r.found).toBe(false)
    expect(r.end).toBe(false)
  })
})

describe('parseGroupRouting mentions', () => {
  it('parses a public mention: targets + text', () => {
    const r = parseGroupRouting(mBlock(['A', 'B'], '请分别表态'))
    expect(r.found).toBe(true)
    expect(r.speakers).toEqual(['A', 'B'])
    expect(r.instruction).toBe('请分别表态')
  })

  it('de-duplicates targets across several public mentions', () => {
    const r = parseGroupRouting(mBlock(['A'], '先说') + mBlock(['A', 'B'], '再说'))
    expect(r.speakers).toEqual(['A', 'B'])
    expect(r.instruction).toBe('先说\n\n再说')
  })

  it('trims targets and drops blanks; absent text is empty', () => {
    const r = parseGroupRouting(mBlock([' A ', '', '  ']))
    expect(r.speakers).toEqual(['A'])
    expect(r.instruction).toBe('')
  })

  it('treats an unknown or wrongly typed mode as sequential', () => {
    const par = parseGroupRouting(mBlock(['A', 'B'], '同时', { mode: 'PARALLEL' }))
    expect(par.groups[0].parallel).toBe(true)
    const seq = parseGroupRouting(mBlock(['A'], '照常', { mode: 'turbo' }))
    expect(seq.groups[0].parallel).toBe(false)
    const num = parseGroupRouting(mBlock(['A'], '照常', { mode: 1 }))
    expect(num.groups[0].parallel).toBe(false)
  })
})

describe('parseGroupRouting private notes', () => {
  it('extracts a note and removes it from the public instruction', () => {
    const r = parseGroupRouting(
      mBlock(['A'], '请表态') + mBlock(['A'], '你重点看性能', { private: true }),
    )
    expect(r.bcc).toEqual([{ targets: ['A'], content: '你重点看性能' }])
    expect(r.instruction).toBe('请表态')
    expect(r.instruction).not.toContain('性能')
  })

  it('trims targets of a private note', () => {
    const r = parseGroupRouting(mBlock([' A ', 'B'], '都注意', { private: true }))
    expect(r.bcc[0].targets).toEqual(['A', 'B'])
  })

  it('keeps CJK parenthesized names as a single target', () => {
    const r = parseGroupRouting(mBlock(['ZCode（写码、调试）', 'Q'], 'x', { private: true }))
    expect(r.bcc[0].targets).toEqual(['ZCode（写码、调试）', 'Q'])
  })

  it('does not leak a note placed before the public mention into before', () => {
    const r = parseGroupRouting(
      mBlock(['A'], '私下话', { private: true }) + '背景在此\n' + mBlock(['A'], '请回应'),
    )
    expect(r.before).not.toContain('私下话')
    expect(r.before).toContain('背景在此')
    expect(r.bcc).toEqual([{ targets: ['A'], content: '私下话' }])
  })

  it('keeps multiple notes in order', () => {
    const r = parseGroupRouting(
      mBlock(['A', 'B'], '表态') + mBlock(['A'], '给A一', { private: true }) + mBlock(['B'], '给B二', { private: true }),
    )
    expect(r.bcc.map((e) => e.content)).toEqual(['给A一', '给B二'])
  })

  it('leaves a malformed mention block unparsed and untouched', () => {
    expect(parseGroupRouting(mBlock([], '空')).bcc).toEqual([])
    expect(parseGroupRouting(mBlock([], '空', { private: true })).bcc).toEqual([])
    const malformedJson = '\n```cb-schedule\n{"schedule":"group-mention","data":{"targets":["A"]}\n```\n'
    expect(parseGroupRouting(malformedJson).bcc).toEqual([])
    expect(parseGroupRouting(malformedJson).found).toBe(false)
  })

  it('does not treat a goal-satisfied card name inside a note text as a signal', () => {
    const r = parseGroupRouting(mBlock(['A'], '我想结束 {"schedule":"goal-satisfied"} 收尾', { private: true }))
    expect(r.goalSatisfied).toBe(false)
    expect(r.bcc[0].content).toContain('收尾')
  })
})

describe('stripGroupProtocolTags (public unwrap + private drop)', () => {
  it('removes a private mention and keeps the public body', () => {
    expect(stripGroupProtocolTags(mBlock(['A'], '公开') + mBlock(['A'], '私', { private: true })).trim()).toBe('公开')
  })

  it('returns the text unchanged when there is no block', () => {
    expect(stripGroupProtocolTags('no block here')).toBe('no block here')
  })
})

describe('parseGroupRouting fail-closed (injection boundary)', () => {
  it('drops a malformed private mention from the instruction', () => {
    const r = parseGroupRouting('表态\n' + mBlock([], '秘密', { private: true }))
    expect(r.instruction).not.toContain('秘密')
    expect(r.instruction).not.toContain('group-mention')
  })
})

describe('stripGroupBccSpans', () => {
  it('removes well-formed and malformed mention blocks', () => {
    expect(stripGroupBccSpans('前\n' + mBlock(['A'], '良') + '后').replace(/\s+/g, ' ')).toBe('前 后')
    expect(stripGroupBccSpans('前\n' + mBlock([], '畸') + '后').replace(/\s+/g, ' ')).toBe('前 后')
  })

  it('returns text unchanged when there is no block', () => {
    expect(stripGroupBccSpans('no block here')).toBe('no block here')
  })
})

describe('stripGroupProtocolTags', () => {
  it('unwraps public mentions and drops private ones', () => {
    expect(
      stripGroupProtocolTags(mBlock(['A'], '公开') + mBlock(['A'], '私', { private: true })),
    ).toBe('公开')
  })

  it('drops the end signal', () => {
    expect(stripGroupProtocolTags('收尾\n' + gEnd)).toBe('收尾')
  })

  it('drops a malformed mention block whole (fail-closed)', () => {
    expect(stripGroupProtocolTags('前\n' + mBlock([], 'SECRET')).trim()).toBe('前')
  })

  it('keeps an unknown (non-engine) card block verbatim', () => {
    const other = blk({ card: 'todo', data: { id: 1 } })
    expect(stripGroupProtocolTags('前' + other + '后')).toBe(('前' + other + '后').trim())
  })
})

describe('renderMentionChips', () => {
  it('turns a public mention into an inline chip followed by its body', () => {
    const html = renderMentionChips(mBlock(['B'], '请回应'))
    expect(html).toContain(`<span class="${MENTION_CHIP_CLASS}">@B</span>`)
    expect(html).toContain('请回应')
    expect(html).not.toContain('cb-schedule')
  })

  it('renders one chip per target', () => {
    const html = renderMentionChips(mBlock(['A', 'B'], '表态'))
    expect(html).toContain('@A')
    expect(html).toContain('@B')
  })

  it('drops a private mention entirely', () => {
    const html = renderMentionChips(mBlock(['A'], '公开') + mBlock(['A'], '秘密', { private: true }))
    expect(html).toContain('公开')
    expect(html).not.toContain('秘密')
  })

  it('drops the end signal', () => {
    expect(renderMentionChips('收尾\n' + gEnd)).toBe('收尾')
  })

  it('escapes a target name so it cannot inject markup', () => {
    const html = renderMentionChips(mBlock(['a<b&c'], 'x'))
    expect(html).not.toContain('<b')
    expect(html).toContain('&lt;b')
    expect(html).toContain('&amp;')
  })

  it('leaves a malformed (unparseable) block verbatim (never lose content)', () => {
    const malformed = blk({ schedule: 'group-mention', data: { targets: [] } })
    expect(renderMentionChips(malformed)).toBe(malformed.trim())
  })

  it('resolves a target id to a display name through the resolver', () => {
    const html = renderMentionChips(mBlock(['m-b']), (t) => (t === 'm-b' ? 'Bob' : t))
    expect(html).toContain('@Bob')
    expect(html).not.toContain('m-b')
  })
})

describe('resolveMentionDisplayName', () => {
  const byId = (t: string) => (t === 'm-b' ? { name: 'Bob' } : null)
  const byName = (t: string) => (t === 'Alice' ? { name: 'Alice' } : null)

  it('renders the reserved human name as the reader label, never the raw token', () => {
    // "User" must resolve to the label even when the resolvers would (wrongly)
    // claim it, and even when there is no roster (both resolvers null).
    expect(resolveMentionDisplayName('User', byId, byName, '你')).toBe('你')
    expect(resolveMentionDisplayName('User', null, null, 'you')).toBe('you')
  })

  it('renders a configured nickname for the reserved human target (5th arg)', () => {
    // With a nickname configured, both the display label AND the matched token
    // are the nickname — the raw "User" is no longer special (only-new-nickname
    // semantics: a historical "User" chip falls through to the raw token).
    expect(resolveMentionDisplayName('老板', byId, byName, '老板', '老板')).toBe('老板')
    expect(resolveMentionDisplayName('User', byId, byName, '老板', '老板')).toBe('User')
    // The default 5th arg keeps the pre-setting behavior intact.
    expect(resolveMentionDisplayName('User', byId, byName, '老板')).toBe('老板')
  })

  it('resolves by member row id, then by display name', () => {
    expect(resolveMentionDisplayName('m-b', byId, byName, '你')).toBe('Bob')
    expect(resolveMentionDisplayName('Alice', byId, byName, '你')).toBe('Alice')
  })

  it('falls back to the raw target when nothing resolves (intent stays visible)', () => {
    expect(resolveMentionDisplayName('ghost', byId, byName, '你')).toBe('ghost')
    expect(resolveMentionDisplayName('ghost', null, null, '你')).toBe('ghost')
  })

  it('strips one leading @/＠ before resolving and in the fallback label', () => {
    // A model that copies "@Alice" out of a message must resolve to Alice, and
    // an unresolvable "@ghost" must render WITHOUT the @ (the chip template adds
    // it back), so the label never doubles up.
    expect(resolveMentionDisplayName('@Alice', byId, byName, '你')).toBe('Alice')
    expect(resolveMentionDisplayName('＠Alice', byId, byName, '你')).toBe('Alice')
    expect(resolveMentionDisplayName('@ghost', byId, byName, '你')).toBe('ghost')
    expect(resolveMentionDisplayName('＠ghost', byId, byName, '你')).toBe('ghost')
    // A bare "@" has nothing left after the strip: keep the raw token so the
    // chip is not rendered empty.
    expect(resolveMentionDisplayName('@', byId, byName, '你')).toBe('@')
    // The reserved human target is matched AFTER the strip too.
    expect(resolveMentionDisplayName('@User', byId, byName, '你')).toBe('你')
  })
})

describe('buildMemberCandidates', () => {
  const members = [
    { id: 'm-a', name: 'Alice' },
    { id: 'm-b', name: 'Bob' },
    { id: 'm-gone', name: 'Gone', disabled: true },
  ]

  it('lists every speaking member for an empty query', () => {
    expect(buildMemberCandidates(members, '').map((c) => c.label)).toEqual(['Alice', 'Bob'])
  })

  it('filters by case-insensitive substring', () => {
    expect(buildMemberCandidates(members, 'bo').map((c) => c.label)).toEqual(['Bob'])
  })

  // The @ menu highlights member names with the same per-character contract as
  // the @-file menu (fuzzyMatch positions), so a matched name must carry them.
  it('returns the matched character positions for highlighting', () => {
    const c = buildMemberCandidates(members, 'bo')[0]
    expect(c.positions).toEqual([0, 1])
    expect(c.score).toBeGreaterThan(0)
  })

  it('matches as a fuzzy subsequence, like the @-file menu', () => {
    // 'ac' is not a substring of 'Alice' but is a subsequence, so the two
    // menus agree on what matches.
    expect(buildMemberCandidates([{ id: 'm-a', name: 'Alice' }], 'ac').map((c) => c.label)).toEqual(['Alice'])
  })

  it('leaves positions undefined for an empty query (nothing to highlight)', () => {
    const c = buildMemberCandidates(members, '')[0]
    expect(c.positions).toBeUndefined()
    expect(c.score).toBeUndefined()
  })

  it('excludes disabled members', () => {
    expect(buildMemberCandidates(members, 'gone')).toEqual([])
  })

  it('carries the member row id, not the name', () => {
    expect(buildMemberCandidates(members, 'Alice')[0].mentionMemberId).toBe('m-a')
  })

  it('carries the agent id, backend and member avatar through', () => {
    const withAvatar = [{ id: 'm-a', name: 'Alice', agentId: 'a-1', avatar: '<svg>alice</svg>', backend: 'claude' }]
    const c = buildMemberCandidates(withAvatar, 'Alice')[0]
    expect(c.agentId).toBe('a-1')
    expect(c.backend).toBe('claude')
    expect(c.avatar).toBe('<svg>alice</svg>')
  })

  it('leaves agentId/backend/avatar undefined when the member does not provide them', () => {
    const c = buildMemberCandidates(members, 'Alice')[0]
    expect(c.agentId).toBeUndefined()
    expect(c.backend).toBeUndefined()
    expect(c.avatar).toBeUndefined()
  })

  // The underlying real agent name rides through so the @ list can disclose it
  // next to an auto-derived nickname (pool name / "<base> <n>").
  it('carries the underlying agent name through', () => {
    const withName = [{ id: 'm-a', name: 'Alice', agentId: 'a-1', agentName: 'Claude' }]
    expect(buildMemberCandidates(withName, 'Alice')[0].agentName).toBe('Claude')
  })

  it('leaves agentName undefined when the member does not provide it', () => {
    expect(buildMemberCandidates(members, 'Alice')[0].agentName).toBeUndefined()
  })

  it('keeps two instances of the same agent distinguishable by their own avatar', () => {
    const two = [
      { id: 'm-a', name: 'Alice', agentId: 'a-1', avatar: '<svg>alice</svg>' },
      { id: 'm-b', name: 'Alicia', agentId: 'a-1', avatar: '<svg>alicia</svg>' },
    ]
    const [a, b] = buildMemberCandidates(two, '')
    expect(a.agentId).toBe(b.agentId)
    expect(a.avatar).not.toBe(b.avatar)
  })
})

describe('buildMentionTag', () => {
  it('writes the member row id as the sole target with no text', () => {
    expect(buildMentionTag('m-a')).toBe(mentionBlock({ targets: ['m-a'] }) + '\n')
  })

  it('round-trips through parseGroupRouting', () => {
    const tag = buildMentionTag('m-a') + '\n请你说说'
    const r = parseGroupRouting(tag)
    expect(r.speakers).toEqual(['m-a'])
    expect(r.instruction).toBe('')
  })
})

describe('serializeMentionCards', () => {
  it('emits one public block per card', () => {
    const out = serializeMentionCards([{ memberId: 'm-a' }, { memberId: 'm-b' }])
    const parsed = parseGroupRouting(out)
    expect(parsed.speakers).toEqual(['m-a', 'm-b'])
    expect(parsed.groups.length).toBe(2)
    expect(out.split('```cb-schedule').length - 1).toBe(2)
  })

  it('emits an extra private block after the public ones when a note is present', () => {
    const out = serializeMentionCards([{ memberId: 'm-b', note: '仅你可见' }])
    const parsed = parseGroupRouting(out)
    expect(parsed.speakers).toEqual(['m-b'])
    expect(parsed.bcc).toEqual([{ targets: ['m-b'], content: '仅你可见' }])
    // The private block comes after the public one.
    expect(out.indexOf('"private":true')).toBeGreaterThan(out.indexOf('"targets":["m-b"]'))
  })

  it('trims the note and omits the private block when it is blank', () => {
    expect(serializeMentionCards([{ memberId: 'm-a', note: '   ' }])).toBe(mentionBlock({ targets: ['m-a'] }))
  })

  // 发送时的真实拼接形态：用户正文在前，块另起新行（ChatPanelContent 用 '\n' 拼）。
  // 用空格拼会把围栏挤到行中间 → 围栏不认 → 点名失效、块原文漏进气泡。
  it('parses when appended to user prose with a newline', () => {
    const cards = serializeMentionCards([{ memberId: 'm-b', note: '仅你可见' }])
    const msg = '请你说说' + '\n' + cards
    const r = parseGroupRouting(msg)
    expect(r.speakers).toEqual(['m-b'])
    expect(r.bcc).toEqual([{ targets: ['m-b'], content: '仅你可见' }])
    expect(r.before).toBe('请你说说')
    expect(stripGroupProtocolTags(msg)).toBe('请你说说')
  })

  it('returns an empty string for no cards', () => {
    expect(serializeMentionCards([])).toBe('')
  })

  it('dedupes repeated cards for the same member', () => {
    expect(serializeMentionCards([{ memberId: 'm-a' }, { memberId: 'm-a' }])).toBe(mentionBlock({ targets: ['m-a'] }))
  })

  it('round-trips through parseGroupRouting (public speakers + private notes)', () => {
    const text = '请你们表态\n' + serializeMentionCards([
      { memberId: 'm-a' },
      { memberId: 'm-b', note: '你的词是西瓜' },
    ])
    const r = parseGroupRouting(text)
    expect(r.speakers).toEqual(['m-a', 'm-b'])
    // The user's own words survive as the prose before the blocks.
    expect(r.before).toBe('请你们表态')
    expect(r.bcc).toEqual([{ targets: ['m-b'], content: '你的词是西瓜' }])
  })

  // A note containing a fence opener would close the block early and leak the
  // remainder as prose to EVERY member. Fence runs are stripped from the note.
  it('strips fence runs embedded in a note so the block cannot close early', () => {
    const out = serializeMentionCards([
      { memberId: 'm-a', note: '机密```泄漏片段' },
    ])
    const r = parseGroupRouting(out)
    expect(r.bcc).toEqual([{ targets: ['m-a'], content: '机密泄漏片段' }])
    expect(r.after).not.toContain('泄漏片段')
  })

  it('strips tilde fences embedded in a note too', () => {
    const out = serializeMentionCards([
      { memberId: 'm-a', note: '前~~~后' },
    ])
    const r = parseGroupRouting(out)
    expect(r.bcc).toEqual([{ targets: ['m-a'], content: '前后' }])
  })
})

describe('stripGoalSatisfiedTag (single chat)', () => {
  it('strips ONLY the completion block and leaves the prose intact', () => {
    expect(stripGoalSatisfiedTag('最终结论：已修复。\n' + gGoal)).toBe('最终结论：已修复。')
    expect(stripGoalSatisfiedTag(gGoal + '结论')).toBe('结论')
  })

  // Regression 58879: a single chat's reply that merely DISCUSSES the block
  // syntax must NOT be truncated.
  it('never truncates prose that discusses the block syntax', () => {
    const text = '你可以写 cb-schedule 块来点名，但它不会被剥离'
    expect(stripGoalSatisfiedTag(text)).toBe(text)
    const withSignal = text + '\n' + gGoal
    expect(stripGoalSatisfiedTag(withSignal)).toBe(text)
  })

  it('leaves mention blocks untouched (single chat does not parse mentions)', () => {
    const m = mBlock(['A'], '点名')
    expect(stripGoalSatisfiedTag(m)).toBe(m)
  })

  it('returns the input unchanged when no signal is present', () => {
    const text = '普通回复，没有标签'
    expect(stripGoalSatisfiedTag(text)).toBe(text)
  })
})

describe('stripTrailingSpecParentheses', () => {
  it('strips full-width parentheses descriptions', () => {
    expect(stripTrailingSpecParentheses('ZCode（智谱 GLM 编码代理）')).toBe('ZCode')
  })

  it('strips ASCII parentheses descriptions', () => {
    expect(stripTrailingSpecParentheses('Codebuddy(全栈开发助手)')).toBe('Codebuddy')
  })

  it('leaves names without trailing parentheses intact', () => {
    expect(stripTrailingSpecParentheses('ZCode')).toBe('ZCode')
  })

  it('strips a trailing group even when the bare name itself has parentheses', () => {
    expect(stripTrailingSpecParentheses('agy(zhu)')).toBe('agy')
  })

  it('only strips a group that ends the target', () => {
    // Mirrors Go's trimTrailingBracketGroup: an inner group must stay intact so
    // both sides resolve the same targets.
    expect(stripTrailingSpecParentheses('ZCode（任意描述）补充')).toBe('ZCode（任意描述）补充')
  })

  it('mirrors Go on nested and unbalanced trailing brackets', () => {
    // Go strips at the LAST same-width opening bracket when the target ends
    // with its closing bracket; these cases pin that rule on both sides.
    const cases: Array<[string, string]> = [
      ['agy(zhu)（架构）', 'agy(zhu)'],
      ['A（x）y）', 'A'],
      ['A（x（y））', 'A（x'],
      ['A(x)y)', 'A'],
      ['A(x(y))', 'A(x'],
      ['A（x）y)', 'A（x）y)'],
      ['A(x)y）', 'A(x)y）'],
      ['A（x)y）', 'A'],
      ['A(x）y)', 'A'],
      ['A（x（y）', 'A（x'],
      ['A(x(y)', 'A(x'],
    ]
    for (const [input, want] of cases) {
      expect(stripTrailingSpecParentheses(input), input).toBe(want)
    }
  })
})

describe('matchSpeakerName', () => {
  it('matches exact name', () => {
    expect(matchSpeakerName('ZCode', 'ZCode')).toBe(true)
    expect(matchSpeakerName('agy(zhu)', 'agy(zhu)')).toBe(true)
    expect(matchSpeakerName('@agy(zhu)', 'agy(zhu)')).toBe(true)
    expect(matchSpeakerName('＠ZCode', 'ZCode')).toBe(true)
  })

  it('matches a name with a trailing parenthesized description (fullwidth or ASCII)', () => {
    expect(matchSpeakerName('ZCode（智谱 GLM 编码代理）', 'ZCode')).toBe(true)
    expect(matchSpeakerName('ZCode(智谱 GLM 编码代理)', 'ZCode')).toBe(true)
    expect(matchSpeakerName('ZCode（任意描述）', 'ZCode')).toBe(true)
    expect(matchSpeakerName('Codebuddy(other)', 'Codebuddy')).toBe(true)
  })

  it('does not confuse distinct parenthesized names like agy(zhu) and agy(hw)', () => {
    expect(matchSpeakerName('agy(zhu)', 'agy(hw)')).toBe(false)
    expect(matchSpeakerName('agy(hw)', 'agy(zhu)')).toBe(false)
  })

  it('does not strip a group that is not at the end (mirrors Go lookupMember)', () => {
    expect(matchSpeakerName('ZCode（自定义描述）补充', 'ZCode')).toBe(false)
  })
})
