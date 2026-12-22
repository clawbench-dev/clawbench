import { describe, expect, it } from 'vitest'
import {
  defaultWebhookTemplate,
  emptyWebhookValues,
  renderWebhookTemplate,
  renderWebhookURL,
  webhookContentType,
  type WebhookTemplateValues,
} from '../webhookTemplate'

const values: WebhookTemplateValues = {
  title: '会话已完成',
  body: '第一行\n第二行',
  sms_summary: '测试通过 & 待发布',
  project_name: 'my-app',
  project_path: '/home/me/my-app',
}

describe('webhookTemplate', () => {
  it('gives a format-appropriate default template', () => {
    expect(defaultWebhookTemplate('json')).toBe('{"title":"{{title}}","body":"{{body}}"}')
    expect(defaultWebhookTemplate('form')).toBe('title={{title}}&body={{body}}')
    expect(defaultWebhookTemplate('text')).toBe('{{title}}\n\n{{body}}')
    // Unknown format falls back to JSON, same as the server.
    expect(defaultWebhookTemplate('xml')).toBe('{"title":"{{title}}","body":"{{body}}"}')
  })

  it('escapes SMS summaries like any other placeholder', () => {
    const text = renderWebhookTemplate('{{ sms_summary }}', values, 'text')
    expect(text).toBe(values.sms_summary)
    expect(renderWebhookURL('/?s={{sms_summary}}', values)).toContain('+%26+')
  })

  it('maps formats to content types', () => {
    expect(webhookContentType('json')).toBe('application/json')
    expect(webhookContentType('form')).toBe('application/x-www-form-urlencoded')
    expect(webhookContentType('text')).toBe('text/plain; charset=utf-8')
  })

  it('escapes values for JSON so the result stays valid', () => {
    const out = renderWebhookTemplate(
      '{"text":"{{title}}","body":"{{body}}"}',
      values,
      'json',
    )
    expect(JSON.parse(out)).toEqual({ text: '会话已完成', body: '第一行\n第二行' })
  })

  it('escapes values for form encoding', () => {
    const out = renderWebhookTemplate('title={{title}}&desp={{body}}', values, 'form')
    expect(out).toBe('title=%E4%BC%9A%E8%AF%9D%E5%B7%B2%E5%AE%8C%E6%88%90&desp=%E7%AC%AC%E4%B8%80%E8%A1%8C%0A%E7%AC%AC%E4%BA%8C%E8%A1%8C')
  })

  it('leaves values raw for plain text', () => {
    const out = renderWebhookTemplate('{{title}}\n---\n{{body}}', values, 'text')
    expect(out).toBe('会话已完成\n---\n第一行\n第二行')
  })

  it('substitutes project name and path', () => {
    const out = renderWebhookTemplate('{{project_name}}|{{project_path}}', values, 'text')
    expect(out).toBe('my-app|/home/me/my-app')
  })

  it('renders missing project values as empty', () => {
    const out = renderWebhookTemplate('[{{project_name}}]', emptyWebhookValues(), 'text')
    expect(out).toBe('[]')
  })

  it('substitutes in a single pass so a title cannot expand placeholders', () => {
    const out = renderWebhookTemplate(
      '{{title}}|{{body}}',
      { ...emptyWebhookValues(), title: 'literal {{body}}', body: 'real' },
      'text',
    )
    expect(out).toBe('literal {{body}}|real')
  })

  it('leaves unknown placeholders untouched', () => {
    const out = renderWebhookTemplate('{{title}} {{downstream}}', values, 'text')
    expect(out).toBe('会话已完成 {{downstream}}')
  })

  it('escapes URL placeholders by position', () => {
    const out = renderWebhookURL('https://x/{{project_name}}?title={{title}}', values)
    expect(out).toBe(
      'https://x/my-app?title=%E4%BC%9A%E8%AF%9D%E5%B7%B2%E5%AE%8C%E6%88%90',
    )
  })
})
