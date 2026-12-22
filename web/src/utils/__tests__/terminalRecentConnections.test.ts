import { describe, expect, it, beforeEach } from 'vitest'
import {
  clearRecentConnections,
  readRecentConnections,
  rememberRecentConnection,
  MAX_RECENT_CONNECTIONS,
} from '@/utils/terminalRecentConnections'

const ssh = (id: string, name = 'dev') => ({
  kind: 'ssh' as const,
  id,
  name,
  target: `dev@${id}:22`,
})

const serial = (localPort: number) => ({
  kind: 'serial' as const,
  id: String(localPort),
  name: 'uart0',
  target: '127.0.0.1:' + localPort,
  mappingLocalPort: localPort,
})

describe('terminalRecentConnections', () => {
  beforeEach(() => {
    clearRecentConnections()
  })

  it('returns an empty list when nothing was stored', () => {
    expect(readRecentConnections()).toEqual([])
  })

  it('stores a connection and reads it back newest first', () => {
    rememberRecentConnection(ssh('a'))
    rememberRecentConnection(ssh('b'))
    const list = readRecentConnections()
    expect(list.map((r) => r.id)).toEqual(['b', 'a'])
    expect(list[0].ts).toBeGreaterThan(0)
  })

  it('moves an existing connection to the front instead of duplicating it', () => {
    rememberRecentConnection(ssh('a'))
    rememberRecentConnection(ssh('b'))
    rememberRecentConnection(ssh('a'))
    expect(readRecentConnections().map((r) => r.id)).toEqual(['a', 'b'])
  })

  it('keeps SSH and serial entries with the same id apart (kind is part of the key)', () => {
    rememberRecentConnection({ ...ssh('same'), kind: 'serial', mappingLocalPort: 3000 })
    rememberRecentConnection(ssh('same'))
    expect(readRecentConnections()).toHaveLength(2)
  })

  it('caps the list at MAX_RECENT_CONNECTIONS', () => {
    for (let i = 0; i < MAX_RECENT_CONNECTIONS + 3; i++) {
      rememberRecentConnection(ssh('id' + i))
    }
    const list = readRecentConnections()
    expect(list).toHaveLength(MAX_RECENT_CONNECTIONS)
    expect(list[0].id).toBe('id' + (MAX_RECENT_CONNECTIONS + 2))
  })

  it('drops malformed records instead of breaking the read', () => {
    localStorage.setItem('clawbench-terminal-recent-connections', JSON.stringify([
      { kind: 'ssh', id: 'ok', name: 'n', target: 't', ts: 1 },
      { kind: 'ssh' }, // missing fields
      { kind: 'serial', id: 'x', name: 'n', target: 't', ts: 1 }, // serial without a mapping local port
      'garbage',
    ]))
    expect(readRecentConnections().map((r) => r.id)).toEqual(['ok'])
  })

  it('survives unparsable storage', () => {
    localStorage.setItem('clawbench-terminal-recent-connections', '{not json')
    expect(readRecentConnections()).toEqual([])
  })

  it('remembers the serial mapping local port so a reconnect can address it', () => {
    rememberRecentConnection(serial(18080))
    const [r] = readRecentConnections()
    expect(r).toMatchObject({ kind: 'serial', mappingLocalPort: 18080 })
  })
})
