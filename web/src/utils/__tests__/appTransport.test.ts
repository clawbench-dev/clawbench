import { afterEach, describe, expect, it, vi } from 'vitest'
import { createAppTransport, normalizeAppPath } from '../appTransport'

describe('normalizeAppPath', () => {
  it('strips leading slashes and keeps nested paths', () => {
    expect(normalizeAppPath('api/todos')).toBe('api/todos')
    expect(normalizeAppPath('/api/todos')).toBe('api/todos')
    expect(normalizeAppPath('///api/todos')).toBe('api/todos')
  })

  it('rejects anything that could escape the app proxy prefix', () => {
    for (const bad of ['', '   ', 'https://evil.example/x', 'a/../b', 'a\\b', 'a//b', '%2e%2e/x']) {
      expect(() => normalizeAppPath(bad), bad).toThrow('invalid app path')
    }
  })
})

describe('createAppTransport', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  const source = (appId: string, kind: string) => ({
    appId: () => appId,
    kind: () => kind,
    locale: () => 'zh',
  })

  it('refuses to call before the app is installed', async () => {
    const t = createAppTransport(source('', 'hosted'))
    await expect(t.request('GET', 'api/x')).rejects.toThrow('app is not installed')
    await expect(t.invoke('readCard')).rejects.toThrow('app is not installed')
  })

  it('routes request() only for hosted apps and invoke() only for frontend apps', async () => {
    const frontend = createAppTransport(source('app-1', 'frontend'))
    await expect(frontend.request('GET', 'api/x')).rejects.toThrow('only available to hosted apps')

    const hosted = createAppTransport(source('app-1', 'hosted'))
    await expect(hosted.invoke('readCard')).rejects.toThrow('hosted apps call their backend')
  })

  it('requests through the app proxy and parses JSON', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ ok: true }), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const t = createAppTransport(source('app 1', 'hosted'))

    await expect(t.request('POST', '/api/todos', { title: 'x' })).resolves.toEqual({ ok: true })
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/apps/app%201/api/todos')
    expect(init.method).toBe('POST')
    expect(init.body).toBe(JSON.stringify({ title: 'x' }))
    expect((init.headers as Record<string, string>)['X-Locale']).toBe('zh')
  })

  it('falls back to text for a non-JSON body', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('plain text', { status: 200 })))
    const t = createAppTransport(source('app-1', 'hosted'))
    await expect(t.request('GET', 'api/x')).resolves.toBe('plain text')
  })

  it('surfaces the status and body of an HTTP error', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(JSON.stringify({ error: 'nope' }), { status: 500 })))
    const t = createAppTransport(source('app-1', 'hosted'))
    await expect(t.request('GET', 'api/x')).rejects.toMatchObject({ status: 500, body: { error: 'nope' } })
  })

  it('invokes a capability for a frontend app', async () => {
    const fetchMock = vi.fn(async () => new Response(JSON.stringify({ result: 1 }), { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const t = createAppTransport(source('app-1', 'frontend'))

    await expect(t.invoke('readCard', { card: 1 })).resolves.toEqual({ result: 1 })
    const [url, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(url).toBe('/api/apps/app-1/invoke')
    expect(JSON.parse(String(init.body))).toEqual({ capability: 'readCard', payload: { card: 1 } })
  })

  it('defaults an omitted invoke payload to an empty object', async () => {
    const fetchMock = vi.fn(async () => new Response('{}', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const t = createAppTransport(source('app-1', 'frontend'))
    await t.invoke('readCard')
    const [, init] = fetchMock.mock.calls[0] as unknown as [string, RequestInit]
    expect(JSON.parse(String(init.body))).toEqual({ capability: 'readCard', payload: {} })
  })
})
