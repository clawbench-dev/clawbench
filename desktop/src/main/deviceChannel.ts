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
    const host = params.hostname || params.host || ''
    const socket = tls.connect({
      host,
      port: Number(params.port) || 443,
      servername: params.servername || host,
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
    // undici is a declared dependency (not a dev-only one): the packaged app
    // installs production deps only, and requiring a dev dep there would throw
    // MODULE_NOT_FOUND and kill the channel.
    const { Agent } = require('undici') as { Agent: new (o: unknown) => unknown }
    opts.dispatcher = new Agent({ connect: pinnedConnector(pinned) })
  }
  return opts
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
    body: JSON.stringify({ code, name, platform: process.platform + '-' + process.arch, kind: 'native' }),
  }
  if (pinned) {
    const { Agent } = require('undici') as { Agent: new (o: unknown) => unknown }
    init.dispatcher = new Agent({ connect: pinnedConnector(pinned) })
  }
  const res = await fetch(base + '/api/connections/pair', init as RequestInit)
  if (res.status !== 201) throw new Error(deviceChannelLabels(resolveNativeLanguage()).pairRejected)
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

function start(): void {
  const cfg = readDeviceConfig()
  const base = serverUrl()
  if (!cfg || !base) return
  // Only connect to the server this device is paired with.
  if (cfg.server && pairedServer() !== base.replace(/\/+$/, '')) return
  stopped = false
  // Node's global WebSocket (undici) supports custom headers, which is what
  // carries the device credential; no extra dependency needed.
  const WsCtor = (globalThis as unknown as { WebSocket: new (url: string, opts: Record<string, unknown>) => DeviceSocket }).WebSocket
  const ws = new WsCtor(wsUrlFor(base), wsOptions(base, cfg.credential))
  socket = ws
  ws.addEventListener('open', () => record('I', TAG, `connected as ${cfg.deviceId}`))
  ws.addEventListener('message', (ev: unknown) => {
    const raw = (ev as { data?: unknown }).data
    let cmd: Command
    try {
      cmd = JSON.parse(String(raw)) as Command
    } catch {
      return
    }
    if (!cmd?.id || !cmd.type) return
    void handle(cmd).then((reply) => {
      if (ws.readyState === WS_OPEN) ws.send(JSON.stringify(reply))
    })
  })
  ws.addEventListener('close', () => {
    if (socket === ws) socket = null
    if (stopped) return
    // A close carries no HTTP status, so the credential may simply have been
    // revoked (the server closes the channel on revoke). Ask the heartbeat
    // endpoint: a 401 means retrying forever would just hammer the server and
    // leave the user staring at a channel that can never come back.
    void probeCredential(base, cfg.credential).then((valid) => {
      if (stopped) return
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
      const { Agent } = require('undici') as { Agent: new (o: unknown) => unknown }
      init.dispatcher = new Agent({ connect: pinnedConnector(pinned) })
    }
    const res = await fetch(base.replace(/\/+$/, '') + '/api/connections/device/heartbeat', init as RequestInit)
    return res.status !== 401
  } catch {
    return true
  }
}

function stop(): void {
  stopped = true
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
export const _deviceChannelInternals = { getCookieHeaderForUrl }
