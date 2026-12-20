import { describe, expect, it } from 'vitest'
import { formatToolInput, formatToolOutput } from '@/utils/renderToolDetail.ts'
import {
  mountHtmlInput,
  mountHtmlOutput,
} from '@/utils/toolRenderKit.ts'
import { resolveToolRender } from '@/utils/renderers.ts'
import type { ToolRenderCtx } from '@/utils/renderModuleTypes.ts'

function ctxFor(name: string, data: Record<string, unknown>, output = ''): ToolRenderCtx {
  return {
    source: 'builtin',
    app: 'builtin',
    appKind: '',
    binding: `tool:${name}`,
    item: {
      kind: 'tool',
      name,
      title: name,
      summary: '',
      data,
      hasInput: true,
      output,
      status: '',
      done: true,
      durationMs: 0,
      toolCallId: '',
    },
    theme: 'light',
    locale: 'en',
    uiScale: 1,
    capabilities: {} as ToolRenderCtx['capabilities'],
    host: {} as ToolRenderCtx['host'],
  }
}

function captureEl(): HTMLElement & { html: string } {
  let html = ''
  const el = {
    get innerHTML() { return html },
    set innerHTML(value: string) { html = value },
    get html() { return html },
  }
  return el as unknown as HTMLElement & { html: string }
}

describe('built-in mount adapters', () => {
  it('writes the same input HTML as formatToolInput and keeps .html', () => {
    const decl = resolveToolRender('Bash')?.decl
    expect(decl?.mount).toBeTypeOf('function')
    const input = { command: 'echo hi' }
    const el = captureEl()
    const expected = formatToolInput(input, 'Bash')
    decl!.mount!(el, ctxFor('Bash', input))
    expect(el.html).toBe(expected)
    // The original string renderer rides on the adapter for the string consumers.
    expect(decl!.mount!.html).toBeTypeOf('function')
  })

  it('writes the same output HTML as formatToolOutput', () => {
    const resolved = resolveToolRender('Bash')
    expect(resolved?.mountOutput).toBeTypeOf('function')
    const el = captureEl()
    const expected = formatToolOutput('ok', 'Bash', { input: { command: 'echo hi' } })
    resolved!.mountOutput!(el, ctxFor('Bash', { command: 'echo hi' }, 'ok'))
    expect(el.html).toBe(expected)
  })

  it('uses the smart-output fallback for a declaration with no output renderer', () => {
    const resolved = resolveToolRender('AskUserQuestion')
    expect(resolved?.mountOutput).toBeTypeOf('function')
    const el = captureEl()
    const expected = formatToolOutput('plain text result', 'AskUserQuestion', { input: {} })
    resolved!.mountOutput!(el, ctxFor('AskUserQuestion', {}, 'plain text result'))
    expect(el.html).toBe(expected)
  })

  it('adapters write into the element repeatedly', () => {
    const render = mountHtmlInput((input) => `<div class="x">${String(input.a)}</div>`)
    const out = mountHtmlOutput((output) => `<pre>${output}</pre>`)
    const el = captureEl()
    render(el, ctxFor('X', { a: 1 }))
    expect(el.html).toContain('<div class="x">1</div>')
    render(el, ctxFor('X', { a: 2 }))
    expect(el.html).toContain('<div class="x">2</div>')
    out(el, ctxFor('X', {}, 'result'))
    expect(el.html).toContain('<pre>result</pre>')
  })
})
