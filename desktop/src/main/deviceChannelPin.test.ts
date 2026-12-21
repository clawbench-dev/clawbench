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

describe('pinnedConnector', () => {
  it('rejects a peer certificate whose fingerprint does not match', async () => {
    const { pinnedConnector } = await import('./deviceChannel')
    // Start a throwaway self-signed HTTPS server on an ephemeral port.
    const tls = require('node:tls') as typeof import('node:tls')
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
      await expect(
        fetch(`https://127.0.0.1:${port}/`, { dispatcher } as RequestInit),
      ).rejects.toThrow()
      void tls
    } finally {
      await new Promise<void>((resolve) => server.close(() => resolve()))
    }
  }, 30000)

  it('accepts the peer when the pin matches its certificate', async () => {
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
