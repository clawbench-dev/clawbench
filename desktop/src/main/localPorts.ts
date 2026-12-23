/**
 * Local listening-port enumeration for the desktop device channel
 * (main process only).
 *
 * The server asks this desktop (through /api/connections/device/ws) which TCP
 * ports are listening on this machine — the same list GET /api/proxy/detect
 * returns for the server host, with the process name and protocol. It runs in
 * the main process because the renderer cannot read /proc, lsof or netstat nor
 * open a raw loopback socket for the TLS probe.
 *
 * The Go side lives in internal/localports/localports.go (server host and the
 * standalone bridge share it); both use the SAME port-classification table
 * (NON_HTTP_PORTS) so a port known not to speak HTTP is reported as "other" on
 * every path.
 */
import { execFile } from 'node:child_process'
import { readFile, readdir, readlink } from 'node:fs/promises'
import tls from 'node:tls'
import path from 'node:path'
import { NON_HTTP_PORTS } from './lanScan'

export interface LocalPort {
  port: number
  protocol: 'http' | 'https' | 'other'
  processName: string
}

/** Probe concurrency, matching internal/localports.ProbeConcurrency. */
const PROBE_CONCURRENCY = 32
const DIAL_TIMEOUT_MS = 500
const HANDSHAKE_TIMEOUT_MS = 500
/** Process names known not to speak HTTP (same list as the Go side). */
const NON_HTTP_PROCESS_NAMES = ['ssh', 'sshd', 'mysql', 'mysqld', 'postgres', 'redis', 'mongod']

/** A raw listening socket found in the OS socket table. */
interface RawListener {
  port: number
  processName: string
}

/** The classification table shared with the LAN scan (lanscan.NON_HTTP). */
export function isKnownNonHTTP(port: number, processName: string): boolean {
  if (NON_HTTP_PORTS.includes(port)) return true
  const name = String(processName || '').toLowerCase()
  return NON_HTTP_PROCESS_NAMES.some((kw) => name.includes(kw))
}

/** Probe whether 127.0.0.1:port speaks TLS (short timeouts — loopback only). */
function detectTls(port: number): Promise<boolean> {
  return new Promise((resolve) => {
    const sock = tls.connect({ host: '127.0.0.1', port, rejectUnauthorized: false })
    let settled = false
    const finish = (ok: boolean) => {
      if (settled) return
      settled = true
      sock.destroy()
      resolve(ok)
    }
    sock.setTimeout(DIAL_TIMEOUT_MS, () => finish(false))
    sock.once('secureConnect', () => finish(true))
    sock.once('error', () => finish(false))
  })
}

/**
 * Parse /proc/net/tcp (Linux): LISTEN sockets only, port + inode.
 * Exposed for unit tests with fixture text.
 */
export function parseProcNetTcp(data: string): Map<number, number> {
  const out = new Map<number, number>()
  const lines = String(data).split('\n')
  for (let i = 1; i < lines.length; i++) {
    const line = lines[i].trim()
    if (!line) continue
    const fields = line.split(/\s+/)
    if (fields.length < 4) continue
    if (fields[3] !== '0A') continue // 0A = LISTEN
    const local = fields[1]
    const colon = local.lastIndexOf(':')
    if (colon < 0) continue
    const port = parseInt(local.slice(colon + 1), 16)
    if (!Number.isFinite(port) || port <= 0) continue
    const inode = fields.length > 9 ? Number(fields[9]) : 0
    out.set(port, Number.isFinite(inode) ? inode : 0)
  }
  return out
}

/** Linux: map socket inode → process name by scanning /proc/<pid>/fd. */
async function resolveInodesLinux(): Promise<Map<number, string>> {
  const out = new Map<number, string>()
  let pids: string[] = []
  try {
    pids = await readdir('/proc')
  } catch {
    return out
  }
  for (const pidStr of pids) {
    if (!/^\d+$/.test(pidStr)) continue
    let argv: string[]
    try {
      const raw = await readFile(`/proc/${pidStr}/cmdline`, 'utf8')
      argv = raw.split('\0').filter((s) => s.length > 0)
    } catch {
      continue
    }
    if (argv.length === 0) continue
    const procName = path.basename(argv[0])
    let fds: string[] = []
    try {
      fds = await readdir(`/proc/${pidStr}/fd`)
    } catch {
      continue
    }
    for (const fd of fds) {
      let link = ''
      try {
        link = await readlink(`/proc/${pidStr}/fd/${fd}`)
      } catch {
        continue
      }
      if (!link.startsWith('socket:[')) continue
      const inode = Number(link.slice('socket:['.length, -1))
      if (Number.isFinite(inode) && !out.has(inode)) out.set(inode, procName)
    }
  }
  return out
}

async function listLinux(): Promise<RawListener[]> {
  let data = ''
  try {
    data = await readFile('/proc/net/tcp', 'utf8')
  } catch {
    return []
  }
  const inodes = parseProcNetTcp(data)
  const names = await resolveInodesLinux()
  const out: RawListener[] = []
  for (const [port, inode] of inodes.entries()) {
    out.push({ port, processName: (inode > 0 && names.get(inode)) || '' })
  }
  return out
}

/** Parse one `lsof -iTCP -sTCP:LISTEN -P -n` output line into a listener. */
export function parseLsofLine(line: string): RawListener | null {
  const fields = line.trim().split(/\s+/)
  if (fields.length < 2) return null
  const procName = fields[0]
  // The port sits after the last ':' before the trailing "(LISTEN)".
  const idx = line.lastIndexOf(':')
  if (idx < 0) return null
  const m = /^(\d+)/.exec(line.slice(idx + 1))
  if (!m) return null
  const port = parseInt(m[1], 10)
  if (!Number.isFinite(port) || port <= 0) return null
  return { port, processName: procName }
}

function runExec(file: string, args: string[]): Promise<string> {
  return new Promise((resolve) => {
    execFile(file, args, { timeout: 5000 }, (err, stdout) => {
      resolve(err ? '' : String(stdout || ''))
    })
  })
}

async function listDarwin(): Promise<RawListener[]> {
  const output = await runExec('lsof', ['-iTCP', '-sTCP:LISTEN', '-P', '-n'])
  const seen = new Map<number, string>()
  for (const line of output.split('\n')) {
    const parsed = parseLsofLine(line)
    if (parsed && !seen.has(parsed.port)) seen.set(parsed.port, parsed.processName)
  }
  return [...seen.entries()].map(([port, processName]) => ({ port, processName }))
}

/** Parse `netstat -ano` plus `tasklist /FO CSV /NH` (Windows). */
export function parseNetstatWindows(netstat: string, tasklist: string): RawListener[] {
  const pidByPort = new Map<number, number>()
  for (const line of netstat.split('\n')) {
    if (!line.includes('LISTENING')) continue
    const fields = line.trim().split(/\s+/)
    if (fields.length < 5) continue
    const local = fields[1]
    const colon = local.lastIndexOf(':')
    if (colon < 0) continue
    const port = parseInt(local.slice(colon + 1), 10)
    const pid = parseInt(fields[fields.length - 1], 10)
    if (!Number.isFinite(port) || port <= 0 || !Number.isFinite(pid)) continue
    if (!pidByPort.has(port)) pidByPort.set(port, pid)
  }
  const nameByPid = new Map<number, string>()
  for (const line of tasklist.split('\n')) {
    const m = /^"([^"]*)","(\d+)"/.exec(line.trim())
    if (!m) continue
    nameByPid.set(parseInt(m[2], 10), m[1])
  }
  return [...pidByPort.entries()].map(([port, pid]) => ({ port, processName: nameByPid.get(pid) || '' }))
}

async function listWindows(): Promise<RawListener[]> {
  const [netstat, tasklist] = await Promise.all([
    runExec('netstat', ['-ano']),
    runExec('tasklist', ['/FO', 'CSV', '/NH']),
  ])
  return parseNetstatWindows(netstat, tasklist)
}

/** Classify + probe a raw listener list into the wire shape. */
export async function classifyListeners(
  raw: RawListener[],
  probe: (port: number) => Promise<boolean> = detectTls,
): Promise<LocalPort[]> {
  const unique = new Map<number, RawListener>()
  for (const item of raw) {
    if (!item || !Number.isFinite(item.port) || item.port <= 0 || item.port > 65535) continue
    if (!unique.has(item.port)) unique.set(item.port, item)
  }
  const sorted = [...unique.values()].sort((a, b) => a.port - b.port)
  const out: LocalPort[] = new Array(sorted.length)
  let next = 0
  async function worker(): Promise<void> {
    for (;;) {
      const i = next++
      if (i >= sorted.length) return
      const item = sorted[i]
      let protocol: LocalPort['protocol'] = 'http'
      if (isKnownNonHTTP(item.port, item.processName)) {
        protocol = 'other'
      } else if (await probe(item.port)) {
        protocol = 'https'
      }
      out[i] = { port: item.port, protocol, processName: item.processName || '' }
    }
  }
  const workers = Math.max(1, Math.min(PROBE_CONCURRENCY, Math.max(1, sorted.length)))
  await Promise.all(Array.from({ length: workers }, () => worker()))
  return out
}

/**
 * Enumerate the TCP ports listening on this machine: sorted by port, each
 * probed for TLS. Returns [] on an OS this build cannot read (never throws:
 * the device channel answers "nothing found" rather than an error).
 */
export async function listLocalPorts(): Promise<LocalPort[]> {
  let raw: RawListener[] = []
  try {
    if (process.platform === 'linux') raw = await listLinux()
    else if (process.platform === 'darwin') raw = await listDarwin()
    else if (process.platform === 'win32') raw = await listWindows()
  } catch {
    return []
  }
  try {
    return await classifyListeners(raw)
  } catch {
    return []
  }
}
