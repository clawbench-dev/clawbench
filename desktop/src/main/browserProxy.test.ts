/**
 * browserProxy：浏览器「服务端模式」的本地代理 + 隧道。
 *
 * 这一份测的是**真的搬字节**：起一个真的本地 TCP 回显/HTTP 服务当「目标」，
 * 用一个假的设备通道发送器把 browser_tunnel_* 帧喂给一个真的假服务端
 * （照 internal/browserproxy 的语义回 ready / data / credit），再通过本地代理
 * 发请求看能不能拿到响应。只测纯函数钉不住「普通 HTTP 响应被包了两层」这种
 * 坏法。
 */
import { describe, it, expect, vi, beforeEach, afterEach, afterAll } from 'vitest'
import net from 'node:net'
import http from 'node:http'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

// browserProxy 顶层 import electron（session）与 clientLog（也拉 electron）：
// 单测里给它们替身，setProxy 被调了什么要能断言。
const h = vi.hoisted(() => ({
  proxyCalls: [] as Array<Record<string, unknown>>,
}))

vi.mock('electron', () => ({
  session: {
    fromPartition: () => ({
      setProxy: async (cfg: Record<string, unknown>) => { h.proxyCalls.push(cfg) },
    }),
  },
}))
vi.mock('./clientLog', () => ({ record: () => {} }))

import {
  _browserProxyInternals,
  bypassRulesFor,
  ensureProxyServer,
  handleTunnelFrame,
  setBrowserNetworkMode,
  setTunnelSender,
  type TunnelFrame,
} from './browserProxy'

const repoRoot = resolve(__dirname, '../../..')

/** 假的「服务端」：照 internal/browserproxy 的语义，把 open 拨到一个真端口。 */
function fakeServer(onOpen: (f: TunnelFrame) => void): (f: TunnelFrame) => void {
  const sockets = new Map<string, net.Socket>()
  return (f: TunnelFrame) => {
    if (f.type === 'browser_tunnel_open') {
      onOpen(f)
      return
    }
    if (f.type === 'browser_tunnel_data') {
      const s = sockets.get(f.tunnel_id)
      if (s && f.data) s.write(Buffer.from(f.data, 'base64'))
      return
    }
    if (f.type === 'browser_tunnel_close') {
      const s = sockets.get(f.tunnel_id)
      sockets.delete(f.tunnel_id)
      s?.destroy()
      return
    }
    if (f.type === 'browser_tunnel_credit') return
  }
  // 把 sockets 暴露给调用方用
}

/** 一条真隧道：收到 open 就去连 host:port，把两边的字节对敲成隧道帧。 */
function dialingServer(): { send: (f: TunnelFrame) => void; connect: (id: string) => net.Socket } {
  const sockets = new Map<string, net.Socket>()
  const send = (f: TunnelFrame): void => {
    if (f.type === 'browser_tunnel_open') {
      const sock = net.connect({ host: f.host ?? "", port: f.port ?? 0 })
      sockets.set(f.tunnel_id, sock)
      sock.once('connect', () => {
        handleTunnelFrame({ type: 'browser_tunnel_ready', tunnel_id: f.tunnel_id, ok: true })
      })
      sock.once('error', (err) => {
        handleTunnelFrame({ type: 'browser_tunnel_ready', tunnel_id: f.tunnel_id, ok: false, error: err.message })
      })
      sock.on('data', (chunk: Buffer) => {
        handleTunnelFrame({
          type: 'browser_tunnel_data', tunnel_id: f.tunnel_id, data: chunk.toString('base64'),
        })
      })
      sock.on('close', () => {
        handleTunnelFrame({ type: 'browser_tunnel_close', tunnel_id: f.tunnel_id })
      })
      return
    }
    if (f.type === 'browser_tunnel_data') {
      const s = sockets.get(f.tunnel_id)
      const payload = f.data ?? ''
      if (s && payload) s.write(Buffer.from(payload, 'base64'))
      // 服务端「消费掉了」：把额度还回去（照 Go 侧 pump 的做法）。
      handleTunnelFrame({ type: 'browser_tunnel_credit', tunnel_id: f.tunnel_id, bytes: Buffer.from(payload, 'base64').length })
      return
    }
    if (f.type === 'browser_tunnel_close') {
      const s = sockets.get(f.tunnel_id)
      sockets.delete(f.tunnel_id)
      s?.destroy()
    }
  }
  return { send, connect: (id) => sockets.get(id)! }
}

afterAll(() => {
  _browserProxyInternals.closeProxyServerForTest()
})

describe('bypassRulesFor', () => {
  it('always drops Chromium\'s implicit loopback bypass', () => {
    // 没有 <-loopback> 时 Chromium 连 127.0.0.1 是直连的，服务端模式对回环等于没开。
    expect(bypassRulesFor('https://clawbench.example')).toContain('<-loopback>')
  })

  it('bypasses the ClawBench server itself so the app does not proxy itself', () => {
    const rules = bypassRulesFor('https://clawbench.example:20000')
    expect(rules).toContain('clawbench.example')
    expect(rules).not.toContain('20000')
  })

  it('survives an empty or malformed server URL', () => {
    expect(bypassRulesFor('')).toBe('<-loopback>')
    expect(bypassRulesFor('not a url')).toBe('<-loopback>')
  })
})

describe('forwardableHeaders', () => {
  it('drops hop-by-hop headers (Node re-frames the body itself)', () => {
    const out = _browserProxyInternals.forwardableHeaders({
      host: 'x.test', 'transfer-encoding': 'chunked', connection: 'keep-alive',
      'proxy-connection': 'keep-alive', 'content-type': 'text/plain',
    })
    expect(out.host).toBe('x.test')
    expect(out['content-type']).toBe('text/plain')
    expect(out['transfer-encoding']).toBeUndefined()
    expect(out.connection).toBeUndefined()
    expect(out['proxy-connection']).toBeUndefined()
  })
})

describe('tunnel frames', () => {
  afterEach(() => {
    setTunnelSender(null)
  })

  it('ignores frames for an unknown tunnel', () => {
    handleTunnelFrame({ type: 'browser_tunnel_data', tunnel_id: 'nope', data: Buffer.from('x').toString('base64') })
    handleTunnelFrame({ type: 'browser_tunnel_close', tunnel_id: 'nope' })
    handleTunnelFrame({ type: 'browser_tunnel_ready', tunnel_id: 'nope', ok: false })
    expect(_browserProxyInternals.activeTunnelCount()).toBe(0)
  })
})

describe('end to end through the local proxy', () => {
  let target: net.Server
  let targetPort: number
  let targetHits: Buffer[]

  beforeEach(async () => {
    h.proxyCalls.length = 0
    targetHits = []
    // 「目标」：一个真的 HTTP 服务，回显它收到的请求。
    target = http.createServer((req, res) => {
      const chunks: Buffer[] = []
      req.on('data', (c: Buffer) => chunks.push(c))
      req.on('end', () => {
        const body = Buffer.concat(chunks)
        targetHits.push(body)
        res.writeHead(200, { 'content-type': 'text/plain', 'x-from': 'target' })
        res.end('hello from target: ' + body.toString())
      })
    })
    await new Promise<void>((r) => target.listen(0, '127.0.0.1', () => r()))
    targetPort = (target.address() as net.AddressInfo).port
    const server = dialingServer()
    setTunnelSender(server.send)
    await ensureProxyServer()
  })

  afterEach(async () => {
    setTunnelSender(null)
    await new Promise<void>((r) => target.close(() => r()))
  })

  /** 通过本地代理发一个普通 HTTP 请求（非 CONNECT）。 */
  async function proxyHttp(path: string, body?: string): Promise<{ status: number; headers: http.IncomingHttpHeaders; text: string }> {
    const port = await ensureProxyServer()
    return new Promise((resolve, reject) => {
      const req = http.request({
        host: '127.0.0.1', port, method: body ? 'POST' : 'GET',
        path: `http://127.0.0.1:${targetPort}${path}`,
        headers: body ? { 'content-type': 'text/plain', 'content-length': Buffer.byteLength(body) } : {},
      }, (res) => {
        const chunks: Buffer[] = []
        res.on('data', (c: Buffer) => chunks.push(c))
        res.on('end', () => resolve({
          status: res.statusCode || 0, headers: res.headers, text: Buffer.concat(chunks).toString(),
        }))
      })
      req.on('error', reject)
      if (body) req.write(body)
      req.end()
    })
  }

  it('forwards a plain HTTP request and returns the target\'s response verbatim', async () => {
    const res = await proxyHttp('/hello')
    // 关键：拿到的必须是目标自己的 200 与正文，不能是「200 + chunked + 正文里嵌着
    // 上游的状态行和头」（把原始字节写进 ServerResponse 就是那样）。
    expect(res.status).toBe(200)
    expect(res.headers['x-from']).toBe('target')
    expect(res.text).toBe('hello from target: ')
    expect(res.text).not.toContain('HTTP/1.1')
  })

  it('forwards a request body (POST) through the tunnel', async () => {
    const res = await proxyHttp('/echo', 'ping-body')
    expect(res.status).toBe(200)
    expect(res.text).toBe('hello from target: ping-body')
    expect(targetHits[0].toString()).toBe('ping-body')
  })

  it('tunnels a CONNECT (HTTPS-style) byte stream both ways', async () => {
    const port = await ensureProxyServer()
    // 目标换成一个纯 TCP 回显：CONNECT 隧道里走的是原始字节。
    const echoSockets: net.Socket[] = []
    const echo = net.createServer((s) => {
      echoSockets.push(s)
      s.on('data', (c) => s.write(c))
    })
    await new Promise<void>((r) => echo.listen(0, '127.0.0.1', () => r()))
    const echoPort = (echo.address() as net.AddressInfo).port
    try {
      const reply = await new Promise<string>((resolve, reject) => {
        const sock = net.connect({ host: '127.0.0.1', port })
        let buf = ''
        sock.on('data', (c) => {
          buf += c.toString()
          if (buf.includes('\r\n\r\n')) {
            const rest = buf.split('\r\n\r\n').slice(1).join('\r\n\r\n')
            if (rest.includes('pong')) {
              sock.destroy()
              resolve(buf)
            }
          }
        })
        sock.on('error', reject)
        sock.once('connect', () => {
          sock.write(`CONNECT 127.0.0.1:${echoPort} HTTP/1.1\r\nHost: 127.0.0.1:${echoPort}\r\n\r\n`)
          setTimeout(() => sock.write('pong'), 100)
        })
      })
      expect(reply).toContain('200 Connection Established')
      expect(reply).toContain('pong')
    } finally {
      for (const s of echoSockets) s.destroy()
      await new Promise<void>((r) => echo.close(() => r()))
    }
  })

  it('fails the request when the server refuses the tunnel (ok:false)', async () => {
    // 换成一个只会拒绝的「服务端」：ok:false 必须被认出来，不能挂死。
    setTunnelSender((f) => {
      if (f.type === 'browser_tunnel_open') {
        handleTunnelFrame({ type: 'browser_tunnel_ready', tunnel_id: f.tunnel_id, ok: false, error: 'too many tunnels' })
      }
    })
    const res = await proxyHttp('/nope')
    expect(res.status).toBe(502)
  })

  it('answers 502 when the device channel is not connected at all', async () => {
    setTunnelSender(null)
    const res = await proxyHttp('/nope')
    expect(res.status).toBe(502)
  })
})

describe('setBrowserNetworkMode', () => {
  beforeEach(() => { h.proxyCalls.length = 0 })
  afterEach(() => { setTunnelSender(null) })

  it('sets fixed_servers on the browser partition with <-loopback> and the server host bypassed', async () => {
    const ok = await setBrowserNetworkMode('server', 'https://clawbench.example:20000')
    expect(ok).toBe(true)
    const cfg = h.proxyCalls.at(-1)!
    expect(cfg.mode).toBe('fixed_servers')
    expect(String(cfg.proxyRules)).toMatch(/http=127\.0\.0\.1:\d+;https=127\.0\.0\.1:\d+/)
    expect(String(cfg.proxyBypassRules)).toContain('<-loopback>')
    expect(String(cfg.proxyBypassRules)).toContain('clawbench.example')
  })

  it('goes back to direct mode', async () => {
    await setBrowserNetworkMode('server', 'https://clawbench.example')
    const ok = await setBrowserNetworkMode('client', 'https://clawbench.example')
    expect(ok).toBe(true)
    expect(h.proxyCalls.at(-1)!.mode).toBe('direct')
  })
})

describe('wiring guards', () => {
  it('browser.ts registers the network-mode IPC and calls the proxy module', () => {
    const src = readFileSync(resolve(repoRoot, 'desktop/src/main/browser.ts'), 'utf8')
    expect(src).toContain("ipcMain.handle('native:browser-network-mode'")
    expect(src).toContain('setBrowserNetworkMode')
  })

  it('the preload exposes browserNetworkMode on the bridge', () => {
    const src = readFileSync(resolve(repoRoot, 'desktop/src/preload/index.ts'), 'utf8')
    expect(src).toContain("ipcRenderer.invoke('native:browser-network-mode'")
    expect(src).toContain('browserNetworkMode')
  })

  it('the device channel routes browser_tunnel_ frames to browserProxy', () => {
    const src = readFileSync(resolve(repoRoot, 'desktop/src/main/deviceChannel.ts'), 'utf8')
    expect(src).toContain("startsWith('browser_tunnel_')")
    expect(src).toContain('handleTunnelFrame')
    expect(src).toContain('setTunnelSender')
  })

  it('the device channel only clears its own socket\'s sender on close', () => {
    const src = readFileSync(resolve(repoRoot, 'desktop/src/main/deviceChannel.ts'), 'utf8')
    const idx = src.indexOf('ws.addEventListener(\'close\'')
    const block = src.slice(idx, idx + 700)
    expect(block).toContain('if (socket === ws)')
  })

  it('sets the proxy on the browser partition only, never the default session', () => {
    const src = readFileSync(resolve(repoRoot, 'desktop/src/main/browserProxy.ts'), 'utf8')
    expect(src).toContain('BROWSER_PARTITION')
    expect(src).toContain('fixed_servers')
    expect(src).not.toContain('defaultSession')
  })
})

// 这个变量只是给 fakeServer 类型占位用（保留它的签名注释价值）。
void fakeServer
