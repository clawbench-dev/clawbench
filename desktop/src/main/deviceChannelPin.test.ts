/**
 * The device channel's certificate pinning, exercised against a REAL TLS
 * handshake.
 *
 * The previous implementation used `checkServerIdentity` together with
 * `rejectUnauthorized: false`. Node never calls that hook when the chain did
 * not verify — which is exactly the self-signed case the pin exists for — so
 * every certificate was accepted while the code and the contract test both
 * claimed otherwise. A string assertion could not see that; a real handshake
 * can.
 */
import { describe, expect, it } from 'vitest'

/** Whether the `openssl` binary is available (the tests generate a throwaway
 * self-signed cert with it; skip instead of failing on a machine without it). */
function hasOpenssl(): boolean {
  try {
    require('node:child_process').execFileSync('openssl', ['version'], { stdio: 'ignore' })
    return true
  } catch {
    return false
  }
}

describe('pinnedConnector', () => {
  it.skipIf(!hasOpenssl())('rejects a peer certificate whose fingerprint does not match', async () => {
    const { pinnedConnector } = await import('./deviceChannel')
    // Start a throwaway self-signed HTTPS server on an ephemeral port.
    const https = require('node:https') as typeof import('node:https')
    const { execFileSync } = require('node:child_process') as typeof import('node:child_process')
    const { mkdtempSync, readFileSync } = require('node:fs') as typeof import('node:fs')
    const os = require('node:os') as typeof import('node:os')
    const path = require('node:path') as typeof import('node:path')

    const dir = mkdtempSync(path.join(os.tmpdir(), 'cb-pin-'))
    const keyPath = path.join(dir, 'key.pem')
    const certPath = path.join(dir, 'cert.pem')
    execFileSync('openssl', [
      'req', '-x509', '-newkey', 'rsa:2048', '-keyout', keyPath, '-out', certPath,
      '-days', '1', '-nodes', '-subj', '/CN=localhost',
    ], { stdio: 'ignore' })

    const server = https.createServer(
      { key: readFileSync(keyPath), cert: readFileSync(certPath) },
      (_req: unknown, res: { end: (s: string) => void }) => res.end('SECRET'),
    )
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    const port = (server.address() as { port: number }).port
    try {
      // A pin that is definitely NOT this certificate's fingerprint.
      const wrongPin = 'AA'.repeat(32)
      const dispatcher = new (require('undici') as { Agent: new (o: unknown) => unknown }).Agent({
        connect: pinnedConnector(wrongPin),
      })
      // Assert on the CAUSE: any failure (DNS, TLS setup) would make a bare
      // rejects.toThrow() green — only the fingerprint message proves the pin
      // is what refused the peer.
      let message = ''
      try {
        await fetch(`https://127.0.0.1:${port}/`, { dispatcher } as RequestInit)
      } catch (err) {
        const cause = (err as { cause?: { message?: string } }).cause
        message = `${(err as Error).message} ${cause?.message ?? ''}`
      }
      expect(message).toContain('fingerprint does not match')
    } finally {
      await new Promise<void>((resolve) => server.close(() => resolve()))
    }
  }, 30000)

  it.skipIf(!hasOpenssl())('accepts the peer when the pin matches its certificate', async () => {
    const { pinnedConnector } = await import('./deviceChannel')
    const https = require('node:https') as typeof import('node:https')
    const { execFileSync } = require('node:child_process') as typeof import('node:child_process')
    const { mkdtempSync, readFileSync } = require('node:fs') as typeof import('node:fs')
    const os = require('node:os') as typeof import('node:os')
    const path = require('node:path') as typeof import('node:path')

    const dir = mkdtempSync(path.join(os.tmpdir(), 'cb-pin2-'))
    const keyPath = path.join(dir, 'key.pem')
    const certPath = path.join(dir, 'cert.pem')
    execFileSync('openssl', [
      'req', '-x509', '-newkey', 'rsa:2048', '-keyout', keyPath, '-out', certPath,
      '-days', '1', '-nodes', '-subj', '/CN=localhost',
    ], { stdio: 'ignore' })

    const certPem = readFileSync(certPath)
    const x509 = new (require('node:crypto') as typeof import('node:crypto')).X509Certificate(certPem)
    const goodPin = x509.fingerprint256 // "AA:BB:..." colon hex

    const server = https.createServer(
      { key: readFileSync(keyPath), cert: certPem },
      (_req: unknown, res: { end: (s: string) => void }) => res.end('OK-BODY'),
    )
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve))
    const port = (server.address() as { port: number }).port
    try {
      const dispatcher = new (require('undici') as { Agent: new (o: unknown) => unknown }).Agent({
        connect: pinnedConnector(goodPin),
      })
      const res = await fetch(`https://127.0.0.1:${port}/`, { dispatcher } as RequestInit)
      expect(await res.text()).toBe('OK-BODY')
    } finally {
      await new Promise<void>((resolve) => server.close(() => resolve()))
    }
  }, 30000)
})
