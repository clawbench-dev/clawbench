import { describe, expect, it } from 'vitest'
import {
  CARD_LANGUAGE,
  SCHEDULE_LANGUAGE,
  scanBlocks,
  stripBlocks,
} from '@/utils/blockFence'

describe('scanBlocks (TS mirror of internal/blockfence)', () => {
  it('reads name, data and raw span of a cb-card block', () => {
    const ms = scanBlocks('前文\n```cb-card\n{"card":"todo","data":{"id":1}}\n```\n后文', CARD_LANGUAGE)
    expect(ms).toHaveLength(1)
    expect(ms[0].valid).toBe(true)
    expect(ms[0].name).toBe('todo')
    expect(ms[0].data).toEqual({ id: 1 })
    expect(ms[0].raw.startsWith('```cb-card')).toBe(true)
  })

  it('reads name and data of a cb-schedule block', () => {
    const ms = scanBlocks('前文\n```cb-schedule\n{"schedule":"group-mention","data":{"targets":["A"]}}\n```\n后文', SCHEDULE_LANGUAGE)
    expect(ms).toHaveLength(1)
    expect(ms[0].valid).toBe(true)
    expect(ms[0].name).toBe('group-mention')
    expect(ms[0].data).toEqual({ targets: ['A'] })
  })

  // The two languages must not read each other.
  it('does not cross languages', () => {
    const card = '```cb-card\n{"card":"todo","data":{"id":1}}\n```'
    expect(scanBlocks(card, SCHEDULE_LANGUAGE)).toHaveLength(0)
    const sched = '```cb-schedule\n{"schedule":"group-end"}\n```'
    expect(scanBlocks(sched, CARD_LANGUAGE)).toHaveLength(0)
    // cb-card whose JSON uses the schedule key is invalid, not read.
    const mixed = scanBlocks('```cb-card\n{"schedule":"group-end"}\n```', CARD_LANGUAGE)
    expect(mixed).toHaveLength(1)
    expect(mixed[0].valid).toBe(false)
    expect(mixed[0].name).toBe('')
  })

  const rules: Array<[string, string, number]> = [
    ['tilde fence', '~~~cb-schedule\n{}\n~~~', 1],
    ['four backticks', '````cb-schedule\n{}\n````', 1],
    ['info string extra word', '```cb-schedule x\n{}\n```', 1],
    ['case insensitive', '```CB-Schedule\n{}\n```', 1],
    ['wrong language word', '```cb-schedulex\n{}\n```', 0],
    ['inline code span', '```cb-schedule x```\n{}', 0],
    ['three-space indent opens', '   ```cb-schedule\n   {}\n   ```', 1],
    ['list item opens', '- ```cb-schedule\n  {}\n  ```', 1],
    ['blockquote not read', '> ```cb-schedule\n> {}\n> ```', 0],
    ['indented code not read', '    ```cb-schedule\n    {}\n    ```', 0],
    ['nested in another fence', '````markdown\n```cb-schedule\n{}\n```\n````', 0],
    ['unclosed runs to end', '```cb-schedule\n{}', 1],
  ]
  for (const [name, text, want] of rules) {
    it(`fence rule: ${name}`, () => {
      expect(scanBlocks(text, SCHEDULE_LANGUAGE)).toHaveLength(want)
    })
  }

  it('salvages the name from malformed JSON', () => {
    const ms = scanBlocks('```cb-schedule\n{"schedule":"group-end"\n```', SCHEDULE_LANGUAGE)
    expect(ms).toHaveLength(1)
    expect(ms[0].valid).toBe(false)
    expect(ms[0].name).toBe('group-end')
  })

  it('rejects bad data shapes and non-string names', () => {
    const bad = [
      '```cb-schedule\n{"schedule":"group-end","data":[1]}\n```',
      '```cb-schedule\n{"schedule":"group-end","data":null}\n```',
      '```cb-schedule\n{"schedule":"group-end","data":"x"}\n```',
      '```cb-schedule\n{"schedule":"group-end","title":"x"}\n```',
      '```cb-schedule\n{"schedule":7,"data":{}}\n```',
      '```cb-schedule\n{"schedule":{},"data":{}}\n```',
      '```cb-schedule\n{"schedule":"","data":{}}\n```',
      '```cb-schedule\n[1]\n```',
    ]
    for (const text of bad) {
      const ms = scanBlocks(text, SCHEDULE_LANGUAGE)
      expect(ms).toHaveLength(1)
      expect(ms[0].valid, text).toBe(false)
    }
    // A number name is not a string name -> name empty (not salvaged).
    expect(scanBlocks('```cb-schedule\n{"schedule":7,"data":{}}\n```', SCHEDULE_LANGUAGE)[0].name).toBe('')
  })

  it('strips status blocks behind an uppercase fence (fail-closed)', () => {
    const text = 'a\n```CB-SCHEDULE\n{"schedule":"group-end"}\n```\nb'
    const got = stripBlocks(text, SCHEDULE_LANGUAGE, (b) => b.name === 'group-end')
    expect(got).not.toContain('group-end')
    expect(got).toContain('a')
  })

  it('stripBlocks removes only the dropped spans of the asked language', () => {
    const text = 'a\n```cb-schedule\n{"schedule":"group-end"}\n```\nb\n```cb-schedule\n{"schedule":"other"}\n```\nc'
    const got = stripBlocks(text, SCHEDULE_LANGUAGE, (b) => b.name === 'group-end')
    expect(got).not.toContain('group-end')
    expect(got).toContain('other')
  })
})
