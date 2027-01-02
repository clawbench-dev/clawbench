/**
 * 内置浏览器的「服务端模式」：本地代理 + 隧道。
 *
 * 浏览器页签仍然是 <webview>，但它的网络请求可以改走服务端：
 *
 *   <webview> → 本地 HTTP 代理（本文件，127.0.0.1:<port>）
 *             → 设备 WS 通道上的 browser_tunnel_* 帧
 *             → 服务端 internal/browserproxy 拨目标、搬字节
 *
 * 只设在浏览器分区那个 session 上（`persist:clawbench-browser`），主界面的
 * session 完全不动。切回客户端模式就是 `setProxy({ mode: 'direct' })`。
 *
 * 两条必须的代理规则（少一条服务端模式就不成立）：
 *   - `<-loopback>`：Chromium 内置「回环地址一律直连」，不加这条 127.0.0.1
 *     根本不走代理；
 *   - ClawBench 服务器自身地址加进绕过规则：否则应用连服务端的请求也进隧道，
 *     自己代理自己，死循环。
 *
 * 设计见 docs/plans/2027-01-02-browser-server-mode-design.md。
 */
import http from 'node:http'
import net from 'node:net'
import { Duplex } from 'node:stream'
import { randomUUID } from 'node:crypto'
import { session } from 'electron'
import { BROWSER_PARTITION } from './browserPolicy'
import { record } from './clientLog'

const TAG = 'BrowserProxy'

export type BrowserNetworkMode = 'client' | 'server'

/** 隧道帧（与 internal/browserproxy/tunnel.go 的 Frame 字段名一致）。 */
export type TunnelFrame = {
  type: 'browser_tunnel_open' | 'browser_tunnel_ready' | 'browser_tunnel_data' | 'browser_tunnel_close' | 'browser_tunnel_credit'
  tunnel_id: string
  host?: string
  port?: number
  data?: string // base64
  bytes?: number
  ok?: boolean
  error?: string
}

const CREDIT_INITIAL = 256 * 1024

/**
 * 一条隧道，同时是 Node 的 Duplex 流：写进去的字节变成 browser_tunnel_data
 * 发给服务端，服务端回来的字节从它读出来。
 *
 * 用 Duplex 而不是「把原始字节写进 ServerResponse」：HTTP 响应有自己的
 * 状态行与头，直接写进去会被 ServerResponse 再包一层（变成 200 + chunked，
 * 正文里嵌着上游的头）。有了 Duplex，普通请求可以走 Node 自己的 http.request
 * （它负责成帧、chunked、逐跳头），CONNECT 就直接把客户端 socket 接上来。
 *
 * 两个方向都有流控：发出去的字节受 credit 约束（服务端给的额度，用完就等
 * 服务端回 credit），收到的字节要等下游消费（push 返回 false 时先不还额度）。
 */
class TunnelStream extends Duplex {
  private readonly id: string
  private credit = CREDIT_INITIAL
  /** 服务端还没回 ready 之前不往隧道里写数据。 */
  private ready = false
  private readyWaiters: Array<{ resolve: () => void; reject: (e: Error) => void }> = []
  /** 等 credit 的写请求（_write 是串行的，所以这里只有一条）。 */
  private creditWaiter: (() => void) | null = null
  /** 那条写请求的回调：隧道被销毁时要拿它收尾，否则写永远挂着。 */
  private creditWriteCb: ((err?: Error | null) => void) | null = null
  /** 收到的数据下游还没消费完时攒着的额度，_read 里还回去。 */
  private owedCredit = 0
  private tunnelClosed = false

  constructor(
    id: string,
    private readonly send: (f: TunnelFrame) => void,
  ) {
    super({ allowHalfOpen: true })
    this.id = id
  }

  /** 服务端回 ready 了（或拒绝了）。 */
  onReady(ok: boolean, error?: string): void {
    if (ok) {
      this.ready = true
      for (const w of this.readyWaiters.splice(0)) w.resolve()
      return
    }
    const err = new Error(error || 'tunnel refused')
    for (const w of this.readyWaiters.splice(0)) w.reject(err)
    this.destroy(err)
  }

  /** 服务端发来一块数据：交给下游。 */
  onData(chunk: Buffer): void {
    if (this.destroyed) return
    if (this.push(chunk)) {
      this.send({ type: 'browser_tunnel_credit', tunnel_id: this.id, bytes: chunk.length })
    } else {
      // 下游还没读：先不还额度，等 _read 被叫到再还（否则内存会被堆满）。
      this.owedCredit += chunk.length
    }
  }

  onClose(): void {
    this.tunnelClosed = true
    this.destroy()
  }

  onCredit(bytes: number): void {
    this.credit += bytes
    const w = this.creditWaiter
    this.creditWaiter = null
    this.creditWriteCb = null
    w?.()
  }

  override _read(): void {
    if (this.owedCredit > 0) {
      const n = this.owedCredit
      this.owedCredit = 0
      this.send({ type: 'browser_tunnel_credit', tunnel_id: this.id, bytes: n })
    }
  }

  override _write(chunk: Buffer, _enc: BufferEncoding, cb: (err?: Error | null) => void): void {
    if (this.closed || this.destroyed) {
      cb(new Error('tunnel closed'))
      return
    }
    const waitReady = (): Promise<void> => {
      if (this.ready) return Promise.resolve()
      return new Promise<void>((resolve, reject) => this.readyWaiters.push({ resolve, reject }))
    }
    const write = (): void => {
      if (this.closed || this.destroyed) {
        cb(new Error('tunnel closed'))
        return
      }
      // 额度不够就先等 credit（_write 是串行的，这里只有一条在等）。
      if (this.credit < chunk.length) {
        this.creditWaiter = write
        this.creditWriteCb = cb
        return
      }
      this.credit -= chunk.length
      this.send({ type: 'browser_tunnel_data', tunnel_id: this.id, data: chunk.toString('base64') })
      cb()
    }
    waitReady().then(write).catch((err: Error) => cb(err))
  }

  override _final(cb: () => void): void {
    // 这一半写完了，但隧道是双向的：响应还在回来的路上，**不能**在这里发
    // browser_tunnel_close——服务端收到 close 会整条隧道收掉，响应就丢了。
    // 真正收场由 _destroy 负责。
    cb()
  }

  override _destroy(err: Error | null, cb: (err?: Error | null) => void): void {
    if (!this.tunnelClosed) {
      this.tunnelClosed = true
      this.send({ type: 'browser_tunnel_close', tunnel_id: this.id })
    }
    this.creditWaiter = null
    // 正挂着的那条写：以错误结束，别让它永远不回调。
    const pendingCb = this.creditWriteCb
    this.creditWriteCb = null
    pendingCb?.(err ?? new Error('tunnel closed'))
    for (const w of this.readyWaiters.splice(0)) w.reject(err ?? new Error('tunnel closed'))
    tunnels.delete(this.id)
    cb(err)
  }
}

const tunnels = new Map<string, TunnelStream>()
let activeSend: ((f: TunnelFrame) => void) | null = null
let proxyServer: http.Server | null = null
let proxyPort = 0
let mode: BrowserNetworkMode = 'client'

/** 设备通道装上的帧发送器（deviceChannel 在 WS 打开时装上、断开时卸掉）。 */
export function setTunnelSender(send: ((f: TunnelFrame) => void) | null): void {
  activeSend = send
  if (!send) closeAllTunnels()
}

function sendFrame(f: TunnelFrame): void {
  try {
    activeSend?.(f)
  } catch (err) {
    record('W', TAG, `send tunnel frame failed: ${String(err)}`)
  }
}

/**
 * 处理一条设备通道上的隧道帧（服务端 → 设备）。
 *
 * 在 deviceChannel 的消息监听里调：`browser_tunnel_` 前缀的帧归这里。
 */
export function handleTunnelFrame(f: TunnelFrame): void {
  const id = f.tunnel_id
  if (!id) return
  const stream = tunnels.get(id)
  switch (f.type) {
    case 'browser_tunnel_ready': {
      if (!stream) return
      // 服务端的拒绝帧是 `ok:false`（Go 侧显式发出来，没有 omitempty）。
      // 老服务端可能不发 ok 字段：按「不是 true 就是拒绝」兜底。
      if (f.ok !== true) {
        record('W', TAG, `tunnel refused: ${f.error || 'unknown'}`)
        stream.onReady(false, f.error)
        return
      }
      stream.onReady(true)
      return
    }
    case 'browser_tunnel_data': {
      if (!stream || !f.data) return
      try {
        stream.onData(Buffer.from(f.data, 'base64'))
      } catch {
        stream.destroy()
      }
      return
    }
    case 'browser_tunnel_close':
      stream?.onClose()
      return
    case 'browser_tunnel_credit': {
      if (stream && f.bytes && f.bytes > 0) stream.onCredit(f.bytes)
      return
    }
    default:
      return
  }
}

function closeAllTunnels(): void {
  for (const stream of [...tunnels.values()]) stream.destroy()
}

/** 开一条隧道流（不做任何 I/O 之外的事）。没有设备通道时返回 null。 */
function openTunnel(host: string, port: number): TunnelStream | null {
  if (!activeSend) return null
  const id = randomUUID()
  const stream = new TunnelStream(id, sendFrame)
  tunnels.set(id, stream)
  sendFrame({ type: 'browser_tunnel_open', tunnel_id: id, host, port })
  return stream
}

/** 启动本地 HTTP 代理（幂等）。返回它监听的端口。 */
export function ensureProxyServer(): Promise<number> {
  if (proxyServer && proxyPort > 0) return Promise.resolve(proxyPort)
  return new Promise((resolve, reject) => {
    const srv = http.createServer((req, res) => {
      // 普通 HTTP 请求：交给 Node 自己的 http.request，让它处理成帧、chunked
      // 与逐跳头——我们只负责提供一条「经隧道的连接」。
      let target: URL
      try {
        target = new URL(req.url || '')
      } catch {
        res.writeHead(400)
        res.end('bad request')
        return
      }
      if (target.protocol !== 'http:') {
        res.writeHead(400)
        res.end('only http is proxied here')
        return
      }
      const tunnel = openTunnel(target.hostname.replace(/^\[|\]$/g, ''), Number(target.port) || 80)
      if (!tunnel) {
        res.writeHead(502)
        res.end('browser tunnel is not connected')
        return
      }
      // 隧道被服务端拒绝（ok:false）时会带着错误销毁：把这条错误转给 upstream，
      // 由它走 502 那条路，而不是变成没人接的 'error' 事件。
      let upstreamErr: ((e: Error) => void) | null = null
      tunnel.on('error', (e: Error) => upstreamErr?.(e))
      const upstream = http.request({
        host: target.hostname,
        port: Number(target.port) || 80,
        method: req.method,
        path: target.pathname + target.search,
        headers: forwardableHeaders(req.headers),
        agent: false,
        createConnection: () => tunnel as unknown as net.Socket,
      })
      upstream.on('response', (up) => {
        res.writeHead(up.statusCode || 502, up.headers)
        up.pipe(res)
      })
      upstream.on('error', (err) => {
        if (!res.headersSent) res.writeHead(502)
        res.end(String(err))
      })
      upstreamErr = (e: Error) => upstream.destroy(e)
      req.pipe(upstream)
      res.on('close', () => {
        upstream.destroy()
        tunnel.destroy()
      })
    })
    srv.on('connect', (req, clientSocket, head) => {
      // HTTPS：CONNECT host:port，隧道里是 TLS 字节，服务端看不到内容。
      const hostPort = String(req.url || '')
      const sep = hostPort.lastIndexOf(':')
      const host = (sep >= 0 ? hostPort.slice(0, sep) : hostPort).replace(/^\[|\]$/g, '')
      const port = sep >= 0 ? Number(hostPort.slice(sep + 1)) || 443 : 443
      if (!host) {
        clientSocket.end('HTTP/1.1 400 Bad Request\r\n\r\n')
        return
      }
      const tunnel = openTunnel(host, port)
      if (!tunnel) {
        clientSocket.end('HTTP/1.1 502 Bad Gateway\r\n\r\n')
        return
      }
      clientSocket.write('HTTP/1.1 200 Connection Established\r\n\r\n')
      if (head && head.length > 0) tunnel.write(head)
      tunnel.pipe(clientSocket)
      clientSocket.pipe(tunnel)
      const drop = (): void => {
        tunnel.destroy()
        try { clientSocket.destroy() } catch { /* already closed */ }
      }
      clientSocket.on('error', drop)
      clientSocket.on('close', drop)
      tunnel.on('error', drop)
    })
    srv.once('error', reject)
    srv.listen(0, '127.0.0.1', () => {
      const addr = srv.address() as { port: number }
      proxyServer = srv
      proxyPort = addr.port
      record('I', TAG, `local proxy listening on 127.0.0.1:${proxyPort}`)
      resolve(proxyPort)
    })
  })
}

/** 逐跳头不能转发（RFC 7230 §6.1）：由 Node 自己按新连接重新成帧。 */
const HOP_BY_HOP = new Set([
  'connection', 'keep-alive', 'proxy-connection', 'proxy-authorization',
  'te', 'trailer', 'transfer-encoding', 'upgrade',
])

function forwardableHeaders(headers: http.IncomingHttpHeaders): Record<string, string | string[]> {
  const out: Record<string, string | string[]> = {}
  for (const [k, v] of Object.entries(headers)) {
    if (v === undefined) continue
    if (HOP_BY_HOP.has(k.toLowerCase())) continue
    out[k] = v
  }
  return out
}

/** 服务器自身地址：要绕开代理，否则应用自己连服务端也会进隧道。 */
export function bypassRulesFor(serverUrl: string): string {
  const rules = ['<-loopback>']
  try {
    const u = new URL(serverUrl)
    if (u.hostname) rules.push(u.hostname)
  } catch {
    // serverUrl 不合法时只留 <-loopback>。
  }
  return rules.join(',')
}

/**
 * 把浏览器分区切到指定模式。
 *
 * server：起本地代理 + `setProxy({mode:'fixed_servers'})`；
 * client：`setProxy({mode:'direct'})`，并关掉所有隧道。
 *
 * 返回 true 表示设置成功（调用方据此 reload 当前标签）。
 */
export async function setBrowserNetworkMode(next: BrowserNetworkMode, serverUrl: string): Promise<boolean> {
  const ses = session.fromPartition(BROWSER_PARTITION)
  try {
    if (next === 'server') {
      const port = await ensureProxyServer()
      await ses.setProxy({
        mode: 'fixed_servers',
        proxyRules: `http=127.0.0.1:${port};https=127.0.0.1:${port}`,
        proxyBypassRules: bypassRulesFor(serverUrl),
      })
    } else {
      await ses.setProxy({ mode: 'direct' })
      closeAllTunnels()
    }
    mode = next
    record('I', TAG, `network mode -> ${next}`)
    return true
  } catch (err) {
    record('W', TAG, `set network mode failed: ${String(err)}`)
    return false
  }
}

/** 当前模式（主进程里的这一份；渲染层的持久化状态是权威，这里只记最近一次设的）。 */
export function currentNetworkMode(): BrowserNetworkMode {
  return mode
}

export const _browserProxyInternals = {
  bypassRulesFor,
  handleTunnelFrame,
  setTunnelSender,
  forwardableHeaders,
  activeTunnelCount: (): number => tunnels.size,
  /** 测试用：关掉本地代理（进程里只该起一个）。 */
  closeProxyServerForTest(): void {
    proxyServer?.close()
    proxyServer = null
    proxyPort = 0
  },
}
