/**
 * Desktop device channel for the connection manager.
 *
 * The desktop app is one of the "native client" devices the server can address
 * by its stable device ID. It registers itself once (pairing code typed by the
 * user), stores the one-time credential in the main-process store, and keeps a
 * WebSocket open to /api/connections/device/ws. Commands arrive only for this
 * device's ID: a TCP probe for a registered service, or a LAN scan limited to
 * this machine's own interfaces.
 *
 * No arbitrary command execution: the probe dials a host:port the server already
 * validated as a registered service; the scan uses the existing lanScan module.
 */
import { getStore } from './store'
import { scanLan } from './lanScan'
import { record } from './clientLog'
import { getCookieHeaderForUrl } from './clientLog'
import { trustedFingerprintFor } from './certificateTrust'
import { resolveNativeLanguage, deviceChannelLabels } from './labels'
import net from 'node:net'
import { fingerprintMatches } from './httpGet'

const TAG = 'DeviceChannel'

export interface DeviceConfig {
  deviceId: string
  credential: string
  /** Server this credential belongs to; the channel only runs against it. */
  server: string
}

type Command = {
  type: 'probe' | 'scan'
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
export function wsOptions(base: string, credential: string): Record<string, unknown> {
  const opts: Record<string, unknown> = {
    headers: { Authorization: `Bearer ${credential}` },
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
  return getStore().get('serverUrl') || ''
}

/**
 * Called when the user switches server: drop the channel of the old server and
 * only reconnect if the paired server matches the new one. Without this, a
 * device paired to server A keeps showing online on A after switching to B.
 */
export function onServerChanged(newUrl: string): void {
  const cfg = readDeviceConfig()
  if (!cfg) return
  stop()
  const paired = (cfg.server || '').replace(/\/+$/, '')
  if (!newUrl || paired !== newUrl.replace(/\/+$/, '')) return
  start()
}

function wsUrlFor(base: string): string {
  return base.replace(/^http:/, 'ws:').replace(/^https:/, 'wss:') + '/api/connections/device/ws'
}

function readDeviceConfig(): DeviceConfig | null {
  const raw = getStore().get('deviceCredential' as never) as unknown
  if (!raw || typeof raw !== 'object') return null
  const cfg = raw as Partial<DeviceConfig>
  if (!cfg.deviceId || !cfg.credential) return null
  return { deviceId: cfg.deviceId, credential: cfg.credential, server: cfg.server || '' }
}

function writeDeviceConfig(cfg: DeviceConfig | null): void {
  getStore().set('deviceCredential' as never, cfg as never)
}

function pairedServer(): string {
  return (readDeviceConfig()?.server || '').replace(/\/+$/, '')
}

/** Pair this desktop as a device using a one-time code from the server page. */
export async function pairDevice(code: string, name: string): Promise<{ deviceId: string }> {
  const base = serverUrl()
  if (!base) throw new Error('no server configured')
  // Pairing goes through the same pinned dispatcher as the WebSocket: a
  // self-signed server the user accepted in the window is only reachable in
  // the main process by pinning its certificate (bare fetch has no trust for
  // it and would fail with "fetch failed"). Without a remembered fingerprint
  // the dispatcher is omitted and normal verification applies.
  const pinned = base.startsWith('https://') ? trustedFingerprintFor(base) : ''
  const init: RequestInit & { dispatcher?: unknown } = {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ code, name, platform: process.platform + '-' + process.arch, kind: 'native', capabilities: ['tcp_stream'] }),
  }
  if (pinned) {
    const { Agent } = require('undici') as { Agent: new (o: unknown) => unknown }
    init.dispatcher = new Agent({ connect: pinnedConnector(pinned) })
  }
  const res = await fetch(base + '/api/connections/pair', init as RequestInit)
  if (res.status !== 201) {
    // A 429 is the pairing rate limiter and a 5xx is a server fault: neither
    // means the code was wrong, and telling the user "invalid or expired"
    // would send them to regenerate a code that was fine.
    const labels = deviceChannelLabels(resolveNativeLanguage())
    if (res.status === 429) throw new Error(labels.pairRateLimited)
    if (res.status >= 500) throw new Error(labels.pairServerError)
    throw new Error(labels.pairRejected)
  }
  const data = (await res.json()) as { device: { id: string }; credential: string }
  writeDeviceConfig({ deviceId: data.device.id, credential: data.credential, server: base.replace(/\/+$/, '') })
  restart()
  return { deviceId: data.device.id }
}

export function deviceStatus(): { deviceId: string; connected: boolean } | null {
  const cfg = readDeviceConfig()
  if (!cfg) return null
  return { deviceId: cfg.deviceId, connected: socket?.readyState === WS_OPEN }
}

export function unpairDevice(): void {
  stop()
  writeDeviceConfig(null)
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
  return { id: cmd.id, ok: false, error: 'unsupported command' }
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

function start(): void {
  const cfg = readDeviceConfig()
  const base = serverUrl()
  if (!cfg || !base) return
  // Only connect to the server this device is paired with.
  if (cfg.server && pairedServer() !== base.replace(/\/+$/, '')) return
  // A start() that runs while a socket is still open would leave two channels:
  // the server attaches the new one and drops the old one, whose close handler
  // then schedules yet another connect (a 3-second flap loop).
  if (socket) {
    const prev = socket
    socket = null
    try { prev.close() } catch { /* already closed */ }
  }
  stopped = false
  const gen = ++generation
  // Node's global WebSocket (undici) supports custom headers, which is what
  // carries the device credential; no extra dependency needed.
  const WsCtor = (globalThis as unknown as { WebSocket: new (url: string, opts: Record<string, unknown>) => DeviceSocket }).WebSocket
  const ws = new WsCtor(wsUrlFor(base), wsOptions(base, cfg.credential))
  socket = ws
  activeSocket = ws
  ws.addEventListener('open', () => record('I', TAG, `connected as ${cfg.deviceId}`))
  ws.addEventListener('message', (ev: unknown) => {
    const raw = (ev as { data?: unknown }).data
    let parsed: Record<string, unknown>
    try {
      parsed = JSON.parse(String(raw)) as Record<string, unknown>
    } catch {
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
    closeAllStreams()
    if (socket === ws) {
      socket = null
      activeSocket = null
    }
    if (stopped || gen !== generation) return
    // A close carries no HTTP status, so the credential may simply have been
    // revoked (the server closes the channel on revoke). Ask the heartbeat
    // endpoint: a 401 means retrying forever would just hammer the server and
    // leave the user staring at a channel that can never come back.
    void probeCredential(base, cfg.credential).then((valid) => {
      // Stale probe: a restart()/stop() happened while it was in flight.
      if (stopped || gen !== generation) return
      if (!valid) {
        record('W', TAG, 'device credential rejected; stop reconnecting')
        stopped = true
        return
      }
      reconnectTimer = setTimeout(start, 3000)
    })
  })
  ws.addEventListener('error', () => {
    record('W', TAG, 'socket error')
  })
}

/**
 * Whether the stored credential is still accepted: POST the heartbeat endpoint
 * with the same Bearer header and treat a 401 as "revoked". Any other outcome
 * (2xx, network error) keeps the channel reconnecting — only a definitive
 * rejection stops it.
 */
async function probeCredential(base: string, credential: string): Promise<boolean> {
  try {
    const pinned = base.startsWith('https://') ? trustedFingerprintFor(base) : ''
    const init: RequestInit & { dispatcher?: unknown } = {
      method: 'POST',
      headers: { Authorization: `Bearer ${credential}` },
    }
    if (pinned) {
      init.dispatcher = pinnedDispatcher(pinned)
    }
    const res = await fetch(base.replace(/\/+$/, '') + '/api/connections/device/heartbeat', init as RequestInit)
    return res.status !== 401
  } catch {
    return true
  }
}

function stop(): void {
  stopped = true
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
  start()
}

/** Start the device channel at app boot if this install is already paired. */
export function initDeviceChannel(): void {
  if (readDeviceConfig()) start()
}

// Kept referenced so the cookie helper stays available for future authenticated
// device APIs that need it (the WS channel uses the Bearer credential).
export const _deviceChannelInternals = {
  getCookieHeaderForUrl,
  // The stream data plane, exposed so a test can drive frames without a socket.
  handleStreamFrame,
  setActiveSocketForTest(ws: DeviceSocket | null): void { activeSocket = ws },
  activeStreamCount(): number { return streams.size },
}
