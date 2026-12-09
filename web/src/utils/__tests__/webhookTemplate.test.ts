import { describe, expect, it } from 'vitest'
import {
  defaultWebhookTemplate,
  renderWebhookTemplate,
  webhookContentType,
} from '../webhookTemplate'

describe('webhookTemplate', () => {
  it('gives a format-appropriate default template', () => {
    expect(defaultWebhookTemplate('json')).toBe('{"title":"{{title}}","body":"{{body}}"}')
    expect(defaultWebhookTemplate('form')).toBe('title={{title}}&body={{body}}')
    expect(defaultWebhookTemplate('text')).toBe('{{title}}\n\n{{body}}')
    // Unknown format falls back to JSON, same as the server.
    expect(defaultWebhookTemplate('xml')).toBe('{"title":"{{title}}","body":"{{body}}"}')
  })

  it('maps formats to content types', () => {
    expect(webhookContentType('json')).toBe('application/json')
    expect(webhookContentType('form')).toBe('application/x-www-form-urlencoded')
    expect(webhookContentType('text')).toBe('text/plain; charset=utf-8')
  })

  it('escapes values for JSON so the result stays valid', () => {
    const out = renderWebhookTemplate(
      '{"text":"{{title}}","body":"{{body}}"}',
      'say "hi"',
      'line1\nline2',
      'json',
    )
    expect(JSON.parse(out)).toEqual({ text: 'say "hi"', body: 'line1\nline2' })
  })

  it('escapes values for form encoding', () => {
    const out = renderWebhookTemplate('title={{title}}&desp={{body}}', 'a b', 'x&y', 'form')
    expect(out).toBe('title=a+b&desp=x%26y')
  })

  it('leaves values raw for plain text', () => {
    const out = renderWebhookTemplate('{{title}}\n---\n{{body}}', 'a "b"', 'c & d', 'text')
    expect(out).toBe('a "b"\n---\nc & d')
  })

  it('substitutes in a single pass so a title cannot expand placeholders', () => {
    const out = renderWebhookTemplate('{{title}}|{{body}}', 'literal {{body}}', 'real', 'text')
    expect(out).toBe('literal {{body}}|real')
  })

  it('leaves unknown placeholders untouched', () => {
    const out = renderWebhookTemplate('{{title}} {{downstream}}', 'hi', 'x', 'text')
    expect(out).toBe('hi {{downstream}}')
  })
})
