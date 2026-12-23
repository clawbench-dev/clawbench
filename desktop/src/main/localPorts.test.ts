/**
 * Local listening-port enumeration (desktop main process): the parsers and the
 * classification loop, without depending on what this machine listens on.
 */
import { describe, it, expect } from 'vitest'
import {
  classifyListeners,
  isKnownNonHTTP,
  parseLsofLine,
  parseNetstatWindows,
  parseProcNetTcp,
} from './localPorts'

describe('localPorts parsers', () => {
  it('reads LISTEN sockets out of /proc/net/tcp', () => {
    const data = `  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode
   0: 00000000:1F90 00000000:0000 0A 00000000:00000000 00:00000000 00000000     0        0 12345 1 0 100 0 0 10 0
   1: 0100007F:1394 00000000:0000 0A 00000000:00000000 00:00000000 00000000  1000        0 67890 1 0 20 0 0 10 -1
   2: 00000000:1F90 00000000:0000 06 00000000:00000000 00000000 00000000     0        0 22222 1 0 100 0 0 10 0
`
    const got = parseProcNetTcp(data)
    expect(got.get(8080)).toBe(12345)
    expect(got.get(5012)).toBe(67890)
    // TIME_WAIT (06) is skipped: LISTEN only.
    expect(got.size).toBe(2)
  })

  it('reads a port and process name out of an lsof line', () => {
    expect(parseLsofLine('node  12345 user  23u  IPv4 0x1234  TCP *:5173 (LISTEN)')).toEqual({
      port: 5173,
      processName: 'node',
    })
    expect(parseLsofLine('postgres 99 user 5u IPv6 0x1 TCP 127.0.0.1:5432 (LISTEN)')).toEqual({
      port: 5432,
      processName: 'postgres',
    })
    expect(parseLsofLine('garbage')).toBeNull()
  })

  it('reads LISTENING sockets out of Windows netstat + tasklist', () => {
    const netstat = `
  Proto  Local Address          Foreign Address        State           PID
  TCP    0.0.0.0:5173           0.0.0.0:0              LISTENING       12345
  TCP    127.0.0.1:3306         0.0.0.0:0              LISTENING       777
  TCP    127.0.0.1:5173         127.0.0.1:9999         ESTABLISHED     12345
`
    const tasklist = `"node.exe","12345","Console","1","12,345 K"\n"mysqld.exe","777","Services","0","1,000 K"\n`
    const got = parseNetstatWindows(netstat, tasklist)
    expect(got).toEqual([
      { port: 5173, processName: 'node.exe' },
      { port: 3306, processName: 'mysqld.exe' },
    ])
  })
})

describe('localPorts classification', () => {
  it('marks known non-HTTP ports / processes as "other" without probing', async () => {
    expect(isKnownNonHTTP(22, '')).toBe(true)
    expect(isKnownNonHTTP(3306, '')).toBe(true)
    expect(isKnownNonHTTP(1234, 'redis-server')).toBe(true)
    expect(isKnownNonHTTP(3000, 'node')).toBe(false)

    let probed = 0
    const got = await classifyListeners(
      [
        { port: 22, processName: 'sshd' },
        { port: 6379, processName: 'redis-server' },
        { port: 8080, processName: 'node' },
        { port: 8443, processName: 'node' },
      ],
      async (port) => {
        probed++
        return port === 8443
      },
    )
    expect(got.map((p) => [p.port, p.protocol])).toEqual([
      [22, 'other'],
      [6379, 'other'],
      [8080, 'http'],
      [8443, 'https'],
    ])
    // Only the two unknown ports went through the TLS probe.
    expect(probed).toBe(2)
  })

  it('sorts by port, drops junk and duplicates', async () => {
    const got = await classifyListeners(
      [
        { port: 8080, processName: 'b' },
        { port: 3000, processName: 'a' },
        { port: 8080, processName: 'dup' },
        { port: 0, processName: 'bad' },
        { port: 70000, processName: 'bad' },
      ],
      async () => false,
    )
    expect(got.map((p) => p.port)).toEqual([3000, 8080])
    expect(got[1].processName).toBe('b')
  })
})
