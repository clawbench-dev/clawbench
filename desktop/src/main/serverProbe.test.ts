import { describe, it, expect, afterEach } from 'vitest'
import http from 'node:http'
import type { AddressInfo } from 'node:net'
import { probeServerOnline } from './serverProbe'

const servers: http.Server[] = []

function startServer(status: number): Promise<string> {
  return new Promise((resolve) => {
    const srv = http.createServer((_req, res) => {
      res.statusCode = status
      res.end('{}')
    })
    servers.push(srv)
    srv.listen(0, '127.0.0.1', () => {
      const port = (srv.address() as AddressInfo).port
      resolve(`http://127.0.0.1:${port}`)
    })
  })
}

afterEach(async () => {
  await Promise.all(servers.splice(0).map(s => new Promise<void>(r => s.close(() => r()))))
})

describe('probeServerOnline', () => {
  it('reports an answering server as online', async () => {
    const url = await startServer(200)
    expect(await probeServerOnline(url)).toBe(true)
  })

  it('counts an auth failure as online (the server is there)', async () => {
    const url = await startServer(401)
    expect(await probeServerOnline(url)).toBe(true)
  })

  it('reports a server error as offline', async () => {
    const url = await startServer(503)
    expect(await probeServerOnline(url)).toBe(false)
  })

  it('reports a dead port as offline', async () => {
    // Bind and immediately close to get a port nothing listens on.
    const url = await startServer(200)
    await new Promise<void>(r => servers.splice(0).forEach(s => s.close(() => r())))
    expect(await probeServerOnline(url, 500)).toBe(false)
  })

  it('reports an unparseable address as offline', async () => {
    expect(await probeServerOnline('not a url')).toBe(false)
  })
})
