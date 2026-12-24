/**
 * The desktop device channel in automatic mode: it registers as a bridge from
 * the login session cookie + its own stable local_id, with no pairing code and
 * no Bearer credential.
 *
 * These pin the parts a broken change fails silently on:
 *   - the WS URL carries local_id / name / platform / capabilities;
 *   - the WS request authenticates with the Cookie header (never Authorization);
 *   - the local_id is generated once and reused across connects;
 *   - no login session => the channel waits and retries instead of dialing.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'

const h = vi.hoisted(() => ({
  values: new Map<string, unknown>(),
  cookie: undefined as string | undefined,
  sockets: [] as Array<{ url: string; opts: Record<string, unknown> }>,
}))

vi.mock('./store', () => ({
  getStore: () => ({
    get: (key: string) => h.values.get(key),
    set: (key: string, value: unknown) => { h.values.set(key, value) },
  }),
}))

vi.mock('./clientLog', () => ({
  record: () => {},
  getCookieHeaderForUrl: async () => h.cookie,
}))

class FakeWebSocket {
  readyState = 0
  constructor(public url: string, public opts: Record<string, unknown>) {
    h.sockets.push({ url, opts })
  }
  send(): void {}
  close(): void { this.readyState = 3 }
  addEventListener(): void {}
}

async function load() {
  return import('./deviceChannel')
}

describe('desktop device channel auto registration', () => {
  const RealWebSocket = globalThis.WebSocket

  beforeEach(() => {
    h.values.clear()
    h.cookie = undefined
    h.sockets.length = 0
    ;(globalThis as unknown as { WebSocket: unknown }).WebSocket = FakeWebSocket
  })

  afterEach(async () => {
    const mod = await load()
    await mod.onServerChanged('')
    ;(globalThis as unknown as { WebSocket: unknown }).WebSocket = RealWebSocket
  })

  it('builds the WS URL with local_id and declared capabilities', async () => {
    const { buildDeviceWsUrl } = await load()
    const url = new URL(buildDeviceWsUrl('https://box.example:20000/', 'lid-1', 'my host', 'linux-x64', 'tcp_probe,lan_scan,tcp_stream,port_scan'))
    expect(url.protocol).toBe('wss:')
    expect(url.pathname).toBe('/api/connections/device/ws')
    expect(url.searchParams.get('local_id')).toBe('lid-1')
    expect(url.searchParams.get('name')).toBe('my host')
    expect(url.searchParams.get('platform')).toBe('linux-x64')
    expect(url.searchParams.get('capabilities')).toBe('tcp_probe,lan_scan,tcp_stream,port_scan')
  })

  it('authenticates with the login session Cookie header, never Bearer', async () => {
    const { wsOptions } = await load()
    const opts = wsOptions('http://127.0.0.1:20000', 'clawbench_session=abc')
    expect(opts.headers).toEqual({ Cookie: 'clawbench_session=abc' })
    expect(JSON.stringify(opts)).not.toContain('Bearer')
  })

  it('generates a local_id once and reuses it', async () => {
    const { ensureLocalId, readLocalId } = await load()
    expect(readLocalId()).toBe('')
    const first = ensureLocalId()
    expect(first).toMatch(/^[0-9a-f-]{36}$/)
    expect(ensureLocalId()).toBe(first)
    expect(readLocalId()).toBe(first)
  })

  it('connects with the cookie and query on start, and deviceStatus reports the local_id', async () => {
    const mod = await load()
    h.values.set('serverUrl', 'http://127.0.0.1:20000')
    h.cookie = 'clawbench_session=sess'
    await mod.onServerChanged('http://127.0.0.1:20000')
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(h.sockets).toHaveLength(1)
    const url = new URL(h.sockets[0].url)
    expect(url.searchParams.get('local_id')).toBe(mod.readLocalId())
    expect(url.searchParams.get('capabilities')).toBe('tcp_probe,lan_scan,tcp_stream,port_scan,tcp_listen')
    expect(h.sockets[0].opts.headers).toEqual({ Cookie: 'clawbench_session=sess' })
    const status = mod.deviceStatus()
    expect(status?.deviceId).toBe(mod.readLocalId())
    expect(status?.connected).toBe(false)
  })

  it('does not dial without a login session', async () => {
    const mod = await load()
    h.values.set('serverUrl', 'http://127.0.0.1:20000')
    h.cookie = undefined
    await mod.onServerChanged('http://127.0.0.1:20000')
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(h.sockets).toHaveLength(0)
    // Local id still exists: the desktop has an identity before it logs in.
    expect(mod.readLocalId()).not.toBe('')
  })
})
