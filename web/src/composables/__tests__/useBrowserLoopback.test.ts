import { describe, it, expect, beforeEach } from 'vitest'
import {
  decideLoopbackOpen,
  declineLoopbackPort,
  findLoopbackMapping,
  _resetLoopbackDeclinedForTest,
} from '@/composables/useBrowserLoopback'
import type { ForwardedPort } from '@/utils/portForwardUtils'

const base: ForwardedPort = {
  port: 3000, localPort: 3000, host: '', name: '', protocol: 'tcp', active: true, enabled: true,
}

const ctx = (over: Partial<Parameters<typeof decideLoopbackOpen>[1]> = {}) => ({
  appMode: true, sameMachine: false, tunnelSupported: true, existing: null, ...over,
})

describe('findLoopbackMapping', () => {
  it('finds a local forward covering the target port', () => {
    const ports = [{ ...base, port: 3000, localPort: 3001 }]
    expect(findLoopbackMapping(ports, 3000)?.localPort).toBe(3001)
  })

  it('does not match by the local listening port', () => {
    // 地址里的端口说的是「服务端那个端口」；本机 3001 上的服务不该被那条
    // 3000→3001 的映射「劫持」，所以按 localPort 命中会把用户自己的服务认错。
    const ports = [{ ...base, port: 3000, localPort: 3001 }]
    expect(findLoopbackMapping(ports, 3001)).toBeNull()
  })

  it('ignores disabled mappings (nothing is listening, and the banner must still ask)', () => {
    expect(findLoopbackMapping([{ ...base, enabled: false }], 3000)).toBeNull()
  })

  it('ignores reverse and bridge mappings and non-empty hosts', () => {
    expect(findLoopbackMapping([{ ...base, direction: 'reverse' }], 3000)).toBeNull()
    expect(findLoopbackMapping([{ ...base, targetKind: 'bridge' }], 3000)).toBeNull()
    expect(findLoopbackMapping([{ ...base, host: '192.168.1.5' }], 3000)).toBeNull()
  })
})

describe('decideLoopbackOpen', () => {
  beforeEach(() => _resetLoopbackDeclinedForTest())

  it('is a no-op for a non-loopback URL', () => {
    expect(decideLoopbackOpen('https://example.com/x', ctx())).toEqual({ kind: 'none' })
  })

  it('is a no-op without a port (http://localhost/ is the server itself)', () => {
    expect(decideLoopbackOpen('http://localhost/', ctx())).toEqual({ kind: 'none' })
  })

  it('is a no-op in web mode, on the same machine, or without tunnel support', () => {
    const url = 'http://127.0.0.1:3000/'
    expect(decideLoopbackOpen(url, ctx({ appMode: false }))).toEqual({ kind: 'none' })
    expect(decideLoopbackOpen(url, ctx({ sameMachine: true }))).toEqual({ kind: 'none' })
    expect(decideLoopbackOpen(url, ctx({ tunnelSupported: false }))).toEqual({ kind: 'none' })
  })

  it('rewrites to an existing mapping without asking', () => {
    const decision = decideLoopbackOpen('http://127.0.0.1:3000/a?x=1', ctx({ existing: { ...base, localPort: 4000 } }))
    expect(decision).toEqual({ kind: 'rewrite', url: 'http://localhost:4000/a?x=1' })
  })

  it('offers to create a mapping when none covers the port', () => {
    const decision = decideLoopbackOpen('http://127.0.0.1:3000/a', ctx())
    expect(decision.kind).toBe('offer')
    if (decision.kind !== 'offer') return
    expect(decision.offer.port).toBe(3000)
    expect(decision.offer.protocol).toBe('http')
    expect(decision.offer.address).toBe('127.0.0.1:3000')
    expect(decision.offer.url).toBe('http://127.0.0.1:3000/a')
  })

  it('stops asking for a port the user declined', () => {
    declineLoopbackPort(3000)
    expect(decideLoopbackOpen('http://localhost:3000/', ctx())).toEqual({ kind: 'none' })
    // another port is still asked
    expect(decideLoopbackOpen('http://localhost:5173/', ctx()).kind).toBe('offer')
  })
})
