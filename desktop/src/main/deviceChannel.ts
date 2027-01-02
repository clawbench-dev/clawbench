/**
 * Desktop device channel for the connection manager.
 *
 * Every logged-in client is a bridge automatically: the desktop keeps a
 * stable per-install `local_id` (generated once and stored in the main-process
 * store) and opens a WebSocket to /api/connections/device/ws carrying the
 * login session cookie and that `local_id` in the query. The server registers
 * or refreshes this desktop as a native bridge from the session; no pairing
 * code and no Bearer credential are involved. Commands arrive only for this
 * device's ID: a TCP probe, a LAN scan limited to this machine's own
 * interfaces, or tcp_stream frames.
 *
 * No arbitrary command execution: the probe dials a host:port the server
 * already decided to command; the scan uses the existing lanScan module.
 */
import { getStore } from './store'
import { scanLan, listLanInterfaces } from './lanScan'
import { listLocalPorts } from './localPorts'
import { record } from './clientLog'
import { getCookieHeaderForUrl } from './clientLog'
import { trustedFingerprintFor } from './certificateTrust'
import net from 'node:net'
import os from 'node:os'
import { randomUUID } from 'node:crypto'
import { fingerprintMatches } from './httpGet'
import { handleTunnelFrame, setTunnelSender, type TunnelFrame } from './browserProxy'

const TAG = 'DeviceChannel'

/** Capabilities this desktop actually implements (probe, LAN scan, TCP stream, own listening ports, local listeners for forward bridge mappings; no serial). */
export const DEVICE_CAPABILITIES = 'tcp_probe,lan_scan,tcp_stream,port_scan,tcp_listen'

/** Platform label reported to the server (same shape the old pairing request sent). */
export function devicePlatform(): string {
  return process.platform + '-' + process.arch
}

/** Human-readable machine name reported to the server. */
export function deviceName(): string {
  try {
    return os.hostname() || ''
  } catch {
    return ''
  }
}

type Command = {
  type: 'probe' | 'scan' | 'list_interfaces' | 'listen_ports' | 'listen' | 'unlisten'
  id: string
  service_id?: string
  host?: string
  port?: number
  cidr?: string
}

/**
 * One stream frame (docs/plans/2026-12-21-device-serial-stream-design.md §3.2).
 * `type` starts with `stream_`, which is disjoint from the probe/scan commands.
 */
type StreamFrame = {
  type: 'stream_open' | 'stream_data' | 'stream_close' | 'stream_ready' | 'stream_credit'
  stream_id: string
  service_id?: string
  protocol?: string
  host?: string
  port?: number
  params?: Record<string, unknown>
  data?: string // base64
  bytes?: number
  ok?: boolean
  error?: string
}

type Reply = {
  id: string
  ok: boolean
  reachable?: boolean
  error?: string
  result?: unknown
}

type DeviceSocket = {
  readyState: number
  send(data: string): void
  close(): void
  addEventListener(type: string, cb: (ev: unknown) => void): void
}

const WS_OPEN = 1

let socket: DeviceSocket | null = null
let reconnectTimer: NodeJS.Timeout | null = null
let stopped = true
// Bumped on every stop()/start(): an async callback (the credential probe after
// a close) captures it and does nothing when it is stale, so a probe that
// resolves after a restart cannot schedule a second connect loop.
let generation = 0

/**
 * A TLS connector that accepts the handshake and then checks the peer
 * certificate's SHA-256 fingerprint itself.
 *
 * Why not `checkServerIdentity`: with `rejectUnauthorized: false` Node never
 * calls it (the hook only runs when the chain already verified), so a
 * "pinned" connection built that way accepted ANY certificate — verified
 * against a real self-signed server: the request came back 200. The check
 * therefore has to run on `secureConnect`, after the socket exists.
 *
 * The socket is destroyed and the connect callback is failed the moment the
 * fingerprint does not match, so no HTTP or WebSocket bytes are ever sent.
 */
export function pinnedConnector(pin: string) {
  return function connect(
    params: { hostname?: string; host?: string; port?: number | string; servername?: string },
    callback: (err: Error | null, socket?: unknown) => void,
  ): unknown {
    // require() inside the function so this module stays importable in tests
    // that never touch a socket.
    const tls = require('node:tls') as typeof import('node:tls')
    const net = require('node:net') as typeof import('node:net')
    const host = params.hostname || params.host || ''
    // SNI must not carry an IP literal (RFC 6066; Node warns DEP0123 and future
    // versions refuse it). An IP target simply has no SNI.
    const sni = params.servername || (net.isIP(host) ? undefined : host)
    const socket = tls.connect({
      host,
      port: Number(params.port) || 443,
      ...(sni ? { servername: sni } : {}),
      rejectUnauthorized: false,
    })
    let settled = false
    socket.once('secureConnect', () => {
      const peer = socket.getPeerCertificate?.() ?? ({} as ReturnType<typeof socket.getPeerCertificate>)
      if (!fingerprintMatches(pin, peer.fingerprint256 ?? '')) {
        settled = true
        socket.destroy(new Error('server certificate fingerprint does not match the pinned fingerprint'))
        callback(new Error('server certificate fingerprint does not match the pinned fingerprint'))
        return
      }
      settled = true
      callback(null, socket)
    })
    socket.once('error', (err: Error) => {
      if (!settled) {
        settled = true
        callback(err)
      }
    })
    return socket
  }
}

/**
 * TLS options for the device channel.
 *
 * A self-signed server is only reachable if the user already accepted that
 * exact certificate in the window (Settings → Security / the trust prompt):
 * then its remembered SHA-256 fingerprint is pinned here, and a changed
 * certificate is rejected instead of silently trusted. Without a remembered
 * fingerprint the default verification applies (a self-signed server fails).
 */
export function wsOptions(base: string, cookie: string): Record<string, unknown> {
  // The login session cookie is the whole authentication: the server
  // identifies this desktop from middleware.IsAuthenticated(r) + local_id.
  const opts: Record<string, unknown> = {
    headers: { Cookie: cookie },
  }
  const pinned = base.startsWith('https://') ? trustedFingerprintFor(base) : ''
  if (pinned) {
    opts.dispatcher = pinnedDispatcher(pinned)
  }
  return opts
}

// One undici Agent per pinned fingerprint. Creating one per call leaked an
// Agent (with its keep-alive pool) on every reconnect / pairing / probe.
const pinnedAgents = new Map<string, unknown>()

function pinnedDispatcher(pin: string): unknown {
  const cached = pinnedAgents.get(pin)
  if (cached) return cached
  // undici is a declared dependency (not a dev-only one): the packaged app
  // installs production deps only, and requiring a dev dep there would throw
  // MODULE_NOT_FOUND and kill the channel.
  const { Agent } = require('undici') as { Agent: new (o: unknown) => unknown }
  const agent = new Agent({ connect: pinnedConnector(pin) })
  pinnedAgents.set(pin, agent)
  return agent
}

function serverUrl(): string {
  return (getStore().get('serverUrl') || '').replace(/\/+$/, '')
}

/** Stable per-install id the server keys this desktop's native bridge row by. */
export function readLocalId(): string {
  const value = getStore().get('deviceLocalId')
  return typeof value === 'string' ? value.trim() : ''
}

/** Read the stored local id, generating and persisting one on first use. */
export function ensureLocalId(): string {
  const existing = readLocalId()
  if (existing) return existing
  const id = randomUUID()
  getStore().set('deviceLocalId', id)
  record('I', TAG, 'generated device local id')
  return id
}

/**
 * Called when the user switches or removes the active server: drop the socket
 * (its session cookie belongs to the old server) and, once a server is active
 * again, open a fresh channel — the login session cookie then decides whether
 * the server accepts us as a bridge.
 */
export function onServerChanged(newUrl: string): void {
  stop()
  if (!newUrl) return
  void start()
}

/** The device WS URL with the query the cookie path registers/updates from. */
export function buildDeviceWsUrl(
  base: string,
  localId: string,
  name: string,
  platform: string,
  capabilities: string,
): string {
  const ws = base.replace(/\/+$/, '').replace(/^http:/, 'ws:').replace(/^https:/, 'wss:') + '/api/connections/device/ws'
  const url = new URL(ws)
  url.searchParams.set('local_id', localId)
  if (name) url.searchParams.set('name', name)
  if (platform) url.searchParams.set('platform', platform)
  if (capabilities) url.searchParams.set('capabilities', capabilities)
  return url.toString()
}

/**
 * Legacy pairing entry point. Kept so the IPC channel and the web wrapper
 * (`devicePair`) still resolve instead of throwing; a desktop is already a
 * bridge automatically from its login session + local id, so no pairing
 * request is sent and no credential is created.
 */
export async function pairDevice(_code: string, name: string): Promise<{ deviceId: string }> {
  const localId = ensureLocalId()
  record('I', TAG, `pairing is automatic; ignoring code for ${name || 'device'} (${localId})`)
  return { deviceId: localId }
}

export function deviceStatus(): { deviceId: string; connected: boolean } | null {
  return { deviceId: ensureLocalId(), connected: socket?.readyState === WS_OPEN }
}

export function unpairDevice(): void {
  // There is no server-side pairing to undo (the native bridge row is managed
  // by the login session). Dropping the local id makes the next connect
  // register as a fresh device.
  stop()
  getStore().set('deviceLocalId', '')
}

function dialProbe(cmd: Command): Promise<Reply> {
  return new Promise((resolve) => {
    if (!cmd.host || !cmd.port) {
      resolve({ id: cmd.id, ok: false, error: 'invalid target' })
      return
    }
    const sock = net.connect({ host: cmd.host, port: cmd.port })
    const done = (reachable: boolean) => {
      sock.destroy()
      resolve({ id: cmd.id, ok: true, reachable })
    }
    sock.setTimeout(3000, () => done(false))
    sock.on('connect', () => done(true))
    sock.on('error', () => done(false))
  })
}

async function handle(cmd: Command): Promise<Reply> {
  if (cmd.type === 'probe') return dialProbe(cmd)
  if (cmd.type === 'scan') {
    try {
      const res = await scanLan(cmd.cidr || '')
      return { id: cmd.id, ok: true, result: res }
    } catch (e) {
      return { id: cmd.id, ok: false, error: e instanceof Error ? e.message : String(e) }
    }
  }
  if (cmd.type === 'list_interfaces') {
    // Read-only: the server asks which NICs this machine has so the UI can let
    // the user pick a subnet before any probing starts.
    try {
      return { id: cmd.id, ok: true, result: listLanInterfaces() }
    } catch (e) {
      return { id: cmd.id, ok: false, error: e instanceof Error ? e.message : String(e) }
    }
  }
  if (cmd.type === 'listen_ports') {
    // Read-only: the server asks which TCP ports this machine is listening on
    // (the desktop half of "scan this bridge's own ports", like /api/proxy/detect).
    try {
      return { id: cmd.id, ok: true, result: await listLocalPorts() }
    } catch (e) {
      return { id: cmd.id, ok: false, error: e instanceof Error ? e.message : String(e) }
    }
  }
  if (cmd.type === 'listen') {
    // A forward bridge mapping: the server asks this desktop to open a local
    // TCP listener. Every accepted connection is announced back as a
    // stream_open; the server dials the mapping's target and pumps bytes.
    if (!cmd.port || cmd.port <= 0 || cmd.port > 65535) {
      return { id: cmd.id, ok: false, error: 'invalid port' }
    }
    try {
      await startListener(cmd.port)
      return { id: cmd.id, ok: true }
    } catch (e) {
      return { id: cmd.id, ok: false, error: e instanceof Error ? e.message : String(e) }
    }
  }
  if (cmd.type === 'unlisten') {
    stopListener(cmd.port || 0)
    return { id: cmd.id, ok: true }
  }
  return { id: cmd.id, ok: false, error: 'unsupported command' }
}

// ── inbound listeners (forward bridge mappings) ────────────────────────────
//
// The server sends `listen {port}`; this desktop binds 127.0.0.1:<port>. Each
// accepted connection is announced with stream_open {stream_id, port} and waits
// for the server's stream_ready before pumping. The desktop never picks the
// target — the server dials it from the stored mapping.

const listeners = new Map<number, net.Server>()
/** Inbound streams waiting for the server's stream_ready. */
const pendingReady = new Map<string, (ok: boolean) => void>()

async function startListener(port: number): Promise<void> {
  if (listeners.has(port)) return
  await new Promise<void>((resolve, reject) => {
    const srv = net.createServer((sock) => {
      const id = randomUUID()
      const slot: StreamSlot = { sock, credit: STREAM_CREDIT_INITIAL, closed: false }
      streams.set(id, slot)
      sendStreamFrame({ type: 'stream_open', stream_id: id, port })
      const onReady = (ok: boolean): void => {
        pendingReady.delete(id)
        if (!ok) {
          closeStream(id)
          return
        }
        wireSocket(id, slot)
      }
      pendingReady.set(id, onReady)
      // A wait timeout must not leave the connection hanging forever.
      setTimeout(() => {
        const still = pendingReady.get(id)
        if (still) {
          pendingReady.delete(id)
          closeStream(id)
        }
      }, 15000)
    })
    srv.once('error', reject)
    srv.listen(port, '127.0.0.1', () => {
      listeners.set(port, srv)
      resolve()
    })
  })
}

function stopListener(port: number): void {
  const srv = listeners.get(port)
  if (!srv) return
  listeners.delete(port)
  try { srv.close() } catch { /* already closed */ }
}

function stopAllListeners(): void {
  for (const port of [...listeners.keys()]) stopListener(port)
  for (const [, resolve] of pendingReady) resolve(false)
  pendingReady.clear()
}

// ── stream data plane (tcp_stream) ────────────────────────────────────────
//
// The server opens a stream naming a service + the registered endpoint; this
// device dials it, answers stream_ready, then pumps bytes both ways as
// base64 stream_data frames. A serial stream is NOT handled here (desktop does
// not declare the serial capability — design §7); an open for one is refused.

const STREAM_CREDIT_INITIAL = 256 * 1024

type StreamSlot = {
  sock: net.Socket
  credit: number
  closed: boolean
}

const streams = new Map<string, StreamSlot>()
let activeSocket: DeviceSocket | null = null

function sendStreamFrame(f: StreamFrame): void {
  const ws = activeSocket
  if (ws && ws.readyState === WS_OPEN) ws.send(JSON.stringify(f))
}

function streamReady(streamId: string, ok: boolean, error?: string): void {
  sendStreamFrame({ type: 'stream_ready', stream_id: streamId, ok, ...(error ? { error } : {}) })
}

function handleStreamFrame(f: StreamFrame): void {
  const id = f.stream_id
  if (!id) return
  switch (f.type) {
    case 'stream_open':
      openStream(id, f)
      return
    case 'stream_ready': {
      // The server's answer to an inbound stream_open we sent (a connection we
      // accepted on a listener): pump only when the server dialed the target.
      const resolve = pendingReady.get(id)
      if (resolve) resolve(f.ok !== false)
      return
    }
    case 'stream_data':
      writeStreamData(id, f)
      return
    case 'stream_close':
      closeStream(id)
      return
    case 'stream_credit': {
      const slot = streams.get(id)
      if (slot && f.bytes && f.bytes > 0) slot.credit += f.bytes
      return
    }
    default:
      return
  }
}

function openStream(id: string, f: StreamFrame): void {
  if (f.protocol === 'serial') {
    // Desktop does not declare `serial` (design §7): refuse rather than pretend.
    streamReady(id, false, 'unsupported')
    return
  }
  if (!f.host || !f.port) {
    streamReady(id, false, 'invalid target')
    return
  }
  const sock = net.connect({ host: f.host, port: f.port })
  const slot: StreamSlot = { sock, credit: STREAM_CREDIT_INITIAL, closed: false }
  streams.set(id, slot)
  sock.setNoDelay?.(true)
  sock.once('connect', () => streamReady(id, true))
  sock.once('error', (err: Error) => {
    if (!streams.has(id)) return
    // A dial failure before connect is "refused"; after connect it is a close.
    streamReady(id, false, err.message || 'dial failed')
    closeStream(id)
  })
  wireSocket(id, slot)
}

/**
 * Wires the byte pump of a socket that is already connected (a dialed target or
 * a connection accepted on an inbound listener): socket reads become stream_data
 * under the credit gate, and socket close tells the server.
 */
function wireSocket(id: string, slot: StreamSlot): void {
  const sock = slot.sock
  sock.on('close', () => {
    if (streams.get(id) === slot) {
      sendStreamFrame({ type: 'stream_close', stream_id: id })
      streams.delete(id)
      slot.closed = true
    }
  })
  sock.on('data', (chunk: Buffer) => {
    if (slot.closed) return
    // Credit gate: wait for the server to grant room before sending.
    const send = (): void => {
      if (slot.closed || streams.get(id) !== slot) return
      if (slot.credit <= 0) {
        setTimeout(send, 20)
        return
      }
      sendStreamFrame({ type: 'stream_data', stream_id: id, data: chunk.toString('base64') })
      slot.credit -= chunk.length
    }
    send()
  })
}

function writeStreamData(id: string, f: StreamFrame): void {
  const slot = streams.get(id)
  if (!slot || slot.closed || !f.data) return
  try {
    const buf = Buffer.from(f.data, 'base64')
    slot.sock.write(buf)
    // The bytes are consumed: hand the credit back to the server.
    sendStreamFrame({ type: 'stream_credit', stream_id: id, bytes: buf.length })
  } catch {
    closeStream(id)
  }
}

function closeStream(id: string): void {
  const slot = streams.get(id)
  if (!slot) return
  slot.closed = true
  streams.delete(id)
  try { slot.sock.destroy() } catch { /* already closed */ }
}

function closeAllStreams(): void {
  for (const id of [...streams.keys()]) closeStream(id)
}

const RECONNECT_MS = 3000
let waitingForLogin = false

async function start(): Promise<void> {
  const base = serverUrl()
  if (!base) return
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  // A start() while a socket is still open would leave two channels: the
  // server attaches the new one and drops the old one, whose close handler
  // then schedules yet another connect (a 3-second flap loop).
  const prev = socket
  if (prev) {
    socket = null
    try { prev.close() } catch { /* already closed */ }
  }
  stopped = false
  const gen = ++generation
  const localId = ensureLocalId()
  // The login session cookie is the credential. Electron's jar is keyed by the
  // URL the request goes to, so ask for the exact endpoint URL.
  const cookie = await getCookieHeaderForUrl(base + '/api/connections/device/ws')
  // Stale start: a restart()/stop() happened while the cookie lookup was in flight.
  if (stopped || gen !== generation) return
  if (!cookie) {
    if (!waitingForLogin) {
      waitingForLogin = true
      record('I', TAG, 'no login session yet; waiting to register as bridge')
    }
    scheduleReconnect(gen)
    return
  }
  waitingForLogin = false
  // Node's global WebSocket (undici) supports custom headers, which is what
  // carries the login session cookie; no extra dependency needed.
  const WsCtor = (globalThis as unknown as { WebSocket: new (url: string, opts: Record<string, unknown>) => DeviceSocket }).WebSocket
  const ws = new WsCtor(
    buildDeviceWsUrl(base, localId, deviceName(), devicePlatform(), DEVICE_CAPABILITIES),
    wsOptions(base, cookie),
  )
  socket = ws
  activeSocket = ws
  setTunnelSender((f) => {
    if (ws.readyState === WS_OPEN) ws.send(JSON.stringify(f))
  })
  ws.addEventListener('open', () => record('I', TAG, `connected as ${localId}`))
  ws.addEventListener('message', (ev: unknown) => {
    const raw = (ev as { data?: unknown }).data
    let parsed: Record<string, unknown>
    try {
      parsed = JSON.parse(String(raw)) as Record<string, unknown>
    } catch {
      return
    }
    // 浏览器服务端模式的隧道帧：`browser_tunnel_*`，归 browserProxy 处理。
    if (typeof parsed?.type === 'string' && parsed.type.startsWith('browser_tunnel_')) {
      handleTunnelFrame(parsed as unknown as TunnelFrame)
      return
    }
    // A stream frame carries a `stream_` type; a command carries `id`. Stream
    // frames are handled here (and never answered with a `Reply`).
    if (typeof parsed?.type === 'string' && parsed.type.startsWith('stream_')) {
      handleStreamFrame(parsed as unknown as StreamFrame)
      return
    }
    const cmd = parsed as unknown as Command
    if (!cmd?.id || !cmd.type) return
    void handle(cmd).then((reply) => {
      if (ws.readyState === WS_OPEN) ws.send(JSON.stringify(reply))
    })
  })
  ws.addEventListener('close', () => {
    // 只清自己这一条 socket 的：start() 替换旧连接时会先 close 旧的再建新的，
    // 旧 socket 的 close 事件是异步的，落在新 sender 装好之后就会把它清掉
    // （之后所有 browser_tunnel_* 帧静默丢弃）。
    if (socket === ws) {
      closeAllStreams()
      stopAllListeners()
      setTunnelSender(null)
      socket = null
      activeSocket = null
    }
    if (stopped || gen !== generation) return
    // The close carries no HTTP status (the server closes on logout or a
    // replaced session). Retry: the next start() reads the cookie afresh and
    // keeps waiting quietly while there is no login session.
    scheduleReconnect(gen)
  })
  ws.addEventListener('error', () => {
    record('W', TAG, 'socket error')
  })
}

function scheduleReconnect(gen: number): void {
  if (stopped || gen !== generation) return
  if (reconnectTimer) return
  reconnectTimer = setTimeout(() => {
    reconnectTimer = null
    if (stopped || gen !== generation) return
    void start()
  }, RECONNECT_MS)
}

function stop(): void {
  stopped = true
  waitingForLogin = false
  generation++
  if (reconnectTimer) {
    clearTimeout(reconnectTimer)
    reconnectTimer = null
  }
  if (socket) {
    socket.close()
    socket = null
  }
}

/** Reconnect after the server URL changes. */
export function restart(): void {
  stop()
  void start()
}

/** Start the device channel at app boot; the login session decides when it registers. */
export function initDeviceChannel(): void {
  if (!serverUrl()) return
  ensureLocalId()
  void start()
}

// Kept referenced so tests can reach the cookie helper and the stream data
// plane without opening a socket.
export const _deviceChannelInternals = {
  getCookieHeaderForUrl,
  // The stream data plane, exposed so a test can drive frames without a socket.
  handleStreamFrame,
  setActiveSocketForTest(ws: DeviceSocket | null): void { activeSocket = ws },
  activeStreamCount(): number { return streams.size },
}
