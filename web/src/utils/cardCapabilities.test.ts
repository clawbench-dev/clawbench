import { describe, expect, it, vi } from 'vitest'
import { CARD_CAPABILITIES, cardHasCapability, createCardCapabilities } from './cardCapabilities'

function host() {
  return {
    invoke: vi.fn(() => Promise.resolve({ ok: true })),
    request: vi.fn(() => Promise.resolve({})),
    readCard: vi.fn(() => Promise.resolve({ id: 1 })),
  }
}

describe('card capabilities', () => {
  it('maps every method to the same capability name the backend uses', async () => {
    const h = host()
    const caps = createCardCapabilities(h, () => true)

    await caps.readFile('a.md')
    await caps.listFiles()
    await caps.ask('hi')
    await caps.notify('t', 'b')
    await caps.readRecord()
    await caps.self()

    expect(h.invoke).toHaveBeenCalledWith('file.read', { path: 'a.md' })
    expect(h.invoke).toHaveBeenCalledWith('file.list', { path: '' })
    expect(h.invoke).toHaveBeenCalledWith('ai.ask', { prompt: 'hi' })
    expect(h.invoke).toHaveBeenCalledWith('notify.write', { title: 't', body: 'b' })
    expect(h.invoke).toHaveBeenCalledWith('app.self', {})
    expect(h.readCard).toHaveBeenCalledTimes(1)
  })

  it('passes an outbound call through as net.fetch with the service name only', async () => {
    const h = host()
    const caps = createCardCapabilities(h, () => true)

    await caps.outbound('weather', { method: 'GET', path: 'now', query: { city: 'beijing' } })

    // 卡片只能报服务名，报不出地址——地址在清单里，平台按名字查。
    expect(h.invoke).toHaveBeenCalledWith('net.fetch', {
      service: 'weather',
      method: 'GET',
      path: 'now',
      query: { city: 'beijing' },
    })
  })

  it('refuses a capability the app never declared, without calling the host', async () => {
    const h = host()
    const caps = createCardCapabilities(h, (name) => name === 'file.read')

    await expect(caps.ask('hi')).rejects.toThrow(/ai\.ask is not declared/)
    expect(h.invoke).not.toHaveBeenCalled()
    await expect(caps.readFile('a.md')).resolves.toEqual({ ok: true })
  })

  it('compares capability names case-insensitively', () => {
    expect(cardHasCapability(['File.Read'], 'file.read')).toBe(true)
    expect(cardHasCapability(undefined, 'file.read')).toBe(false)
  })

  it('lists exactly the capabilities the table marks for cards', () => {
    // 与 internal/apphost 能力表的 Card 列一致：两边各写一份时最容易漂移的
    // 就是这张清单，测试把它钉住。
    expect([...CARD_CAPABILITIES].sort()).toEqual(
      ['ai.ask', 'app.self', 'card.read', 'file.list', 'file.read', 'net.fetch', 'notify.write'],
    )
  })
})
