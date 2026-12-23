import { describe, it, expect } from 'vitest'
import {
  describeDialog,
  needsAttach,
  waitForTarget,
  type BrowserAction,
} from './browserDriverPolicy'

describe('needsAttach', () => {
  it('navigations do not need the devtools protocol', () => {
    // loadURL / goBack / reload are webContents methods: no debugger needed,
    // and the debugger is a scarce resource (DevTools cannot share a target).
    expect(needsAttach('navigate')).toBe(false)
    expect(needsAttach('back')).toBe(false)
    expect(needsAttach('reload')).toBe(false)
  })

  it('real input and page queries do need it', () => {
    for (const kind of ['click', 'type', 'press', 'scroll', 'hover', 'select', 'find', 'wait', 'dialog', 'evaluate'] as const) {
      expect(needsAttach(kind)).toBe(true)
    }
  })
})

describe('describeDialog', () => {
  it('names the dialog kind in words the model can act on', () => {
    expect(describeDialog('alert', '删除成功')).toContain('alert')
    expect(describeDialog('confirm', '确定删除吗')).toContain('confirm')
    expect(describeDialog('prompt', '输入名字')).toContain('prompt')
  })

  it('says so when the dialog has no text', () => {
    expect(describeDialog('alert', '')).toContain('没有文字')
  })
})

describe('waitForTarget', () => {
  it('time mode resolves without touching the page', async () => {
    const calls: string[] = []
    const res = await waitForTarget(0, { kind: 'wait', mode: 'time', time: 0.01 }, {
      evaluate: async (expr) => { calls.push(expr); return 'ok' },
    })
    expect(res.ok).toBe(true)
    expect(calls).toHaveLength(0)
  })

  it('text mode polls and succeeds when the page reports ok', async () => {
    const res = await waitForTarget(0, { kind: 'wait', mode: 'text', text: '成功' }, {
      evaluate: async (expr) => (expr.includes('成功') ? 'ok' : 'timeout'),
    })
    expect(res.ok).toBe(true)
    expect(res.text).toContain('成功')
  })

  it('a timeout is a failure whose message says what was waited for', async () => {
    const res = await waitForTarget(0, { kind: 'wait', mode: 'textGone', text: '加载中' }, {
      evaluate: async () => 'timeout',
    })
    expect(res.ok).toBe(false)
    expect(res.error).toContain('加载中')
    expect(res.error).toContain('30')
  })

  it('selector mode builds a querySelector condition', async () => {
    let seen = ''
    const res = await waitForTarget(0, { kind: 'wait', mode: 'selector', selector: '#done' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(res.ok).toBe(true)
    expect(seen).toContain('querySelector')
    expect(seen).toContain('#done')
  })

  it('a text containing a backslash or newline still builds a valid expression', async () => {
    // The old hand-rolled `replace(/"/g, '\"')` produced
    // `indexOf("a\b<newline>c")` — a SyntaxError inside the page, which the
    // wait then reported as "waited 30s and never saw it". A wait that can
    // never succeed is worse than no wait at all.
    let seen = ''
    const res = await waitForTarget(0, { kind: 'wait', mode: 'text', text: 'a\\b\nc"d' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(res.ok).toBe(true)
    // The expression must parse. `new Function` is the check: a SyntaxError
    // here means the page would have thrown the same.
    expect(() => new Function('document', 'window', `return ${seen}`)).not.toThrow()
    // and it must compare against the literal text, quotes and all.
    expect(seen).toContain(JSON.stringify('a\\b\nc"d'))
  })

  it('a selector containing a quote does not break the expression', async () => {
    let seen = ''
    await waitForTarget(0, { kind: 'wait', mode: 'selector', selector: 'input[name="q"]' }, {
      evaluate: async (expr) => { seen = expr; return 'ok' },
    })
    expect(() => new Function('document', 'window', `return ${seen}`)).not.toThrow()
    expect(seen).toContain(JSON.stringify('input[name="q"]'))
  })

  it('an evaluate that throws is reported, not swallowed', async () => {
    await expect(
      waitForTarget(0, { kind: 'wait', mode: 'text', text: 'x' }, {
        evaluate: async () => { throw new Error('页面没了') },
      }),
    ).rejects.toThrow('页面没了')
  })
})

describe('BrowserAction shapes', () => {
  it('each action kind is a distinct discriminated union member', () => {
    const acts: BrowserAction[] = [
      { kind: 'navigate', url: 'https://example.com' },
      { kind: 'click', ref: 'r1' },
      { kind: 'select', ref: 'r2', values: ['a'] },
      { kind: 'wait', mode: 'text', text: 'x' },
      { kind: 'dialog', accept: false },
      { kind: 'evaluate', expression: '() => 1' },
    ]
    expect(acts.map((a) => a.kind)).toEqual(['navigate', 'click', 'select', 'wait', 'dialog', 'evaluate'])
  })
})
