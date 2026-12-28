/**
 * 局域网设备扫描（桌面端，Electron 主进程）。
 *
 * 只做 TCP 连接探测：从本机网卡算出网段，对每个地址并发试一批常见端口，
 * 连上即认为那台设备开着这个服务。不 ping、不 mDNS、不读 ARP 表——那几样
 * 要么要权限，要么覆盖率差（见 docs/plans/2026-12-21-port-mapping-mcp-and-lan-scan-design.md）。
 *
 * 探测必须在主进程做：渲染进程的 fetch 有 CORS 且只认 HTTP，发不出裸 TCP。
 *
 * 端口清单（PROBE_PORTS）与服务端 Go、安卓、鸿蒙各有一份，由
 * internal/lanscan/testdata/ports_corpus.json 钉住一致性——单测会读那个文件。
 */
import os from 'node:os'
import net from 'node:net'
import tls from 'node:tls'
import { lanScanLabels } from './labels'
import { getStore } from './store'

/** 一条 TCP 探测的连接超时。 */
const DIAL_TIMEOUT_MS = 300
/** TLS 握手超时（只有端口连上了才走这一步）。 */
const HANDSHAKE_TIMEOUT_MS = 500
/** 同时在飞的连接数。与服务端 lanscan 的同名常量对齐：254×22 个目标要在预算内跑完。 */
const CONCURRENCY = 256
/** 一次扫描的总时长上限：到点返回已扫到的部分结果并标 truncated。 */
const TOTAL_BUDGET_MS = 15_000
/** 一次扫描最多打的地址数（一个 /24 就是 254 台）。 */
const MAX_ADDRESSES = 254

/**
 * 要试的端口。与服务端/安卓/鸿蒙同一份清单，改这里要四端一起改并更新语料。
 *
 * 刻意用数组而不是 Set：顺序要跟语料文件一模一样，测试才好比对。
 */
export const PROBE_PORTS: number[] = [
  22, 80, 443,
  3000, 3001,
  3306, 3389,
  5000, 5001, 5173, 5432, 6379,
  7000, 8000, 8001,
  8080, 8081, 8443, 8888,
  9000, 9090,
  27017,
]

/**
 * 已知不跑 HTTP 的端口：直接标 other，不做 TLS 握手。
 *
 * 这类服务常常「接了连接就不说话」（SSH / MySQL），握手会顶满超时；而它们
 * 本来也不可能被浏览器打开。
 */
export const NON_HTTP_PORTS: number[] = [21, 22, 25, 465, 587, 2222, 3306, 5432, 6379, 27017]

/** 虚拟网卡的名字前缀：自动选网卡时排在物理网卡之后（仍出现在下拉里）。 */
const VIRTUAL_IFACE_PREFIXES = [
  'docker', 'veth', 'br-', 'virbr', 'vmnet', 'vboxnet', 'tun', 'tap',
  'utun', 'wg', 'tailscale', 'zt', 'lo',
]

export interface LanInterface {
  name: string
  ip: string
  cidr: string
  default: boolean
}

export interface LanScanPort {
  port: number
  /** http | https | other */
  protocol: string
}

export interface LanScanDevice {
  ip: string
  ports: LanScanPort[]
}

export interface LanScanResult {
  subnet: string
  /** Every subnet the scan covered (empty cidr = all of this device's interfaces). */
  subnets?: string[]
  scanned: number
  truncated: boolean
  elapsed_ms: number
  devices: LanScanDevice[]
}

function ipToInt(ip: string): number {
  const parts = ip.split('.').map(Number)
  if (parts.length !== 4 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) return -1
  return ((parts[0] << 24) | (parts[1] << 16) | (parts[2] << 8) | parts[3]) >>> 0
}

function intToIp(n: number): string {
  return [n >>> 24, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff].join('.')
}

/** 把点分掩码（255.255.255.0）换成前缀长度。非连续掩码返回 0。 */
export function netmaskToPrefix(mask: string): number {
  const v = ipToInt(mask)
  if (v < 0) return 0
  let prefix = 0
  for (let bit = 31; bit >= 0; bit--) {
    if ((v >>> bit) & 1) prefix++
    else break
  }
  // 后面还出现 1 位说明掩码不连续，按 0 处理（不可用）。
  const rest = prefix === 0 ? v : v & ((1 << (32 - prefix)) - 1)
  if (rest !== 0) return 0
  return prefix
}

/** 拼出网段写法（192.168.1.0/24）。掩码非法返回空串。 */
export function cidrOf(ip: string, mask: string): string {
  const prefix = netmaskToPrefix(mask)
  if (prefix <= 0 || prefix > 32) return ''
  const ipInt = ipToInt(ip)
  if (ipInt < 0) return ''
  const maskInt = prefix === 32 ? 0xffffffff : (~((1 << (32 - prefix)) - 1)) >>> 0
  return `${intToIp((ipInt & maskInt) >>> 0)}/${prefix}`
}

/** 解析网段，返回网段首地址与前缀长度；非法返回 null。 */
export function parseCidr(cidr: string): { base: number; prefix: number } | null {
  const m = /^(\d{1,3}(?:\.\d{1,3}){3})\/(\d{1,2})$/.exec(cidr.trim())
  if (!m) return null
  const ipInt = ipToInt(m[1])
  const prefix = Number(m[2])
  if (ipInt < 0 || prefix <= 0 || prefix > 32) return null
  const maskInt = prefix === 32 ? 0xffffffff : (~((1 << (32 - prefix)) - 1)) >>> 0
  return { base: (ipInt & maskInt) >>> 0, prefix }
}

/** 把主机地址归一成网段写法（192.168.1.5/24 → 192.168.1.0/24）。 */
export function normalizeCidr(cidr: string): string {
  const parsed = parseCidr(cidr)
  if (!parsed) return ''
  return `${intToIp(parsed.base)}/${parsed.prefix}`
}

/**
 * 网段里要打的地址。去掉网络号与广播地址（.0 与 .255）。
 *
 * /31 与 /32 没有这两个特殊地址，全部可用（RFC 3021）：少这一条会算出 0 个
 * 地址，扫描看起来就是「什么都没扫到」。
 *
 * 宽于 /24 的网段只取前 MAX_ADDRESSES+1 个，让调用方知道被裁了。
 */
export function subnetAddresses(cidr: string): string[] {
  const parsed = parseCidr(cidr)
  if (!parsed) return []
  const total = 2 ** (32 - parsed.prefix)
  const start = parsed.prefix >= 31 ? 0 : 1
  const end = parsed.prefix >= 31 ? total : total - 1
  const out: string[] = []
  for (let i = start; i < end && out.length <= MAX_ADDRESSES; i++) {
    out.push(intToIp((parsed.base + i) >>> 0))
  }
  return out
}

function looksVirtual(name: string): boolean {
  const lower = name.toLowerCase()
  return VIRTUAL_IFACE_PREFIXES.some((p) => lower.startsWith(p))
}

function isPrivate(ip: string): boolean {
  const n = ipToInt(ip)
  if (n < 0) return false
  const a = n >>> 24
  const b = (n >>> 16) & 0xff
  if (a === 10) return true
  if (a === 172 && b >= 16 && b <= 31) return true
  if (a === 192 && b === 168) return true
  return false
}

/** 在一组网卡里挑出自动选中的那张并打标（就地改 list）。 */
export function markDefault(list: LanInterface[]): void {
  if (list.length === 0) return
  let best = -1
  let bestRank = 100
  for (let i = 0; i < list.length; i++) {
    const rank = isPrivate(list[i].ip) ? (looksVirtual(list[i].name) ? 1 : 0) : 2
    if (rank < bestRank) {
      best = i
      bestRank = rank
    }
  }
  if (best >= 0) list[best].default = true
}

/**
 * 从 NetworkInterfaceInfo 列表造出可扫描的网卡（纯函数，测试直接喂假网卡）。
 *
 * 过滤：非 IPv4、回环、链路本地（169.254.x.x）。
 */
export function interfacesFrom(addrs: os.NetworkInterfaceInfo[], name: string): LanInterface[] {
  const out: LanInterface[] = []
  for (const a of addrs) {
    // Node 18 起 family 是字符串 'IPv4'，更早是数字 4——两种都认。
    const family = String(a.family)
    if (family !== 'IPv4' && family !== '4') continue
    if (a.internal) continue
    if (String(a.address).startsWith('169.254.')) continue
    const cidr = cidrOf(a.address, a.netmask)
    if (!cidr) continue
    out.push({ name, ip: a.address, cidr, default: false })
  }
  return out
}

/** 本机可扫描的网卡。 */
export function listLanInterfaces(): LanInterface[] {
  const out: LanInterface[] = []
  const ifaces = os.networkInterfaces()
  for (const [name, addrs] of Object.entries(ifaces)) {
    if (!addrs || addrs.length === 0) continue
    out.push(...interfacesFrom(addrs, name))
  }
  markDefault(out)
  return out
}

/**
 * The LAN scan labels for the language the shell renders in. `scanLan` and
 * `resolveScanCidr` are also called from unit tests that never boot Electron,
 * so an uninitialised store falls back to the default (English) wording
 * instead of throwing; the real main process always has a store by the time a
 * scan runs.
 */
function currentLanScanLabels() {
  let language = ''
  try {
    language = getStore().get('language') ?? ''
  } catch {
    language = ''
  }
  if (!language) {
    try {
      language = process.env.LANG || ''
    } catch {
      language = ''
    }
  }
  return lanScanLabels(language)
}

/**
 * 校验要扫的网段是不是本机某张网卡的网段。
 *
 * 空串 = 自动选中的那张。只允许本机网卡所在网段：这个东西很容易被当成
 * 「扫别人内网」的工具，客户端自己也要验一遍（服务端验的是服务端的网卡）。
 */
export function resolveScanCidr(cidr: string, interfaces?: LanInterface[]): string {
  const list = interfaces ?? listLanInterfaces()
  const t = currentLanScanLabels()
  if (!cidr.trim()) {
    const def = list.find((i) => i.default)
    if (!def) throw new Error(t.noInterface)
    return def.cidr
  }
  const want = normalizeCidr(cidr)
  if (!want) throw new Error(t.invalidSubnet.replace('{cidr}', cidr))
  if (!list.some((i) => i.cidr === want)) {
    throw new Error(t.foreignSubnet.replace('{cidr}', cidr))
  }
  return want
}

/** 评估一次端口分类：已知非 HTTP → other，否则看 TLS 握手成不成。 */
export function classifyPort(port: number, tlsOk: boolean): string {
  if (NON_HTTP_PORTS.includes(port)) return 'other'
  return tlsOk ? 'https' : 'http'
}

type DialFn = (host: string, port: number, timeoutMs: number) => Promise<boolean>
type ProbeFn = (host: string, port: number, timeoutMs: number) => Promise<boolean>

const dialTcp: DialFn = (host, port, timeoutMs) =>
  new Promise((resolve) => {
    const sock = net.connect({ host, port })
    let settled = false
    const finish = (ok: boolean) => {
      if (settled) return
      settled = true
      sock.destroy()
      resolve(ok)
    }
    sock.setTimeout(timeoutMs, () => finish(false))
    sock.once('connect', () => finish(true))
    sock.once('error', () => finish(false))
  })

const probeTls: ProbeFn = (host, port, timeoutMs) =>
  new Promise((resolve) => {
    const sock = tls.connect({ host, port, rejectUnauthorized: false })
    let settled = false
    const finish = (ok: boolean) => {
      if (settled) return
      settled = true
      sock.destroy()
      resolve(ok)
    }
    sock.setTimeout(timeoutMs, () => finish(false))
    sock.once('secureConnect', () => finish(true))
    sock.once('error', () => finish(false))
  })

/**
 * 真正干活的探测循环。hosts / ports 显式传进来，测试只打 127.0.0.1 上的真监听。
 *
 * 返回的 truncated：总时长到点还有探测没做完时为 true。
 */
export async function scanHosts(
  subnet: string,
  hosts: string[],
  ports: number[],
  deps: { dial: DialFn; probe: ProbeFn; budgetMs?: number; concurrency?: number },
): Promise<LanScanResult> {
  const started = Date.now()
  const budgetMs = deps.budgetMs ?? TOTAL_BUDGET_MS
  const concurrency = deps.concurrency ?? CONCURRENCY
  const deadline = started + budgetMs

  const jobs: Array<{ host: string; port: number }> = []
  for (const host of hosts) for (const port of ports) jobs.push({ host, port })

  const found = new Map<string, LanScanPort[]>()
  const pending = new Map<string, number>()
  for (const host of hosts) pending.set(host, ports.length)
  let scanned = 0
  let truncated = false
  let next = 0

  async function worker(): Promise<void> {
    for (;;) {
      if (Date.now() > deadline) {
        truncated = true
        return
      }
      const index = next++
      if (index >= jobs.length) return
      const job = jobs[index]
      const ok = await deps.dial(job.host, job.port, DIAL_TIMEOUT_MS)
      if (ok) {
        const needsProbe = !NON_HTTP_PORTS.includes(job.port)
        const tlsOk = needsProbe ? await deps.probe(job.host, job.port, HANDSHAKE_TIMEOUT_MS) : false
        const list = found.get(job.host) ?? []
        list.push({ port: job.port, protocol: classifyPort(job.port, tlsOk) })
        found.set(job.host, list)
      }
      const left = (pending.get(job.host) ?? 1) - 1
      pending.set(job.host, left)
      if (left === 0) scanned++
    }
  }

  const workers = Math.max(1, Math.min(concurrency, jobs.length))
  await Promise.all(Array.from({ length: workers }, () => worker()))

  const devices: LanScanDevice[] = []
  for (const [ip, list] of found.entries()) {
    if (list.length === 0) continue
    list.sort((a, b) => a.port - b.port)
    devices.push({ ip, ports: list })
  }
  devices.sort((a, b) => ipToInt(a.ip) - ipToInt(b.ip))

  return {
    subnet,
    scanned,
    truncated,
    elapsed_ms: Date.now() - started,
    devices,
  }
}

var scanActive = false

/**
 * 扫本机局域网：空串 = 依次扫本机所有网卡所在的网段（结果合并），
 * 否则只扫该网段（必须是本机某张网卡的网段）。同一设备同一时间只跑一次。
 */
export async function scanLan(
  cidr: string,
  deps: { dial: DialFn; probe: ProbeFn } = { dial: dialTcp, probe: probeTls },
  interfaces: LanInterface[] = listLanInterfaces(),
): Promise<LanScanResult> {
  if (scanActive) throw new Error(currentLanScanLabels().busy)
  scanActive = true
  try {
    const subnets = cidr.trim()
      ? [resolveScanCidr(cidr, interfaces)]
      : resolveAllScanCidrs(interfaces)
    const started = Date.now()
    const deadline = started + TOTAL_BUDGET_MS
    const truncList: string[] = []
    const devices = new Map<string, LanScanPort[]>()
    let scanned = 0
    let truncated = false
    for (const subnet of subnets) {
      const all = subnetAddresses(subnet)
      const truncatedBySize = all.length > MAX_ADDRESSES
      const hosts = truncatedBySize ? all.slice(0, MAX_ADDRESSES) : all
      const budgetMs = deadline - Date.now()
      if (budgetMs <= 0) {
        truncated = true
        break
      }
      const res = await scanHosts(subnet, hosts, PROBE_PORTS, { ...deps, budgetMs })
      scanned += res.scanned
      truncated = truncated || res.truncated || truncatedBySize
      truncList.push(res.subnet)
      for (const d of res.devices) {
        const prev = devices.get(d.ip) ?? []
        const seen = new Set(prev.map((p) => p.port))
        devices.set(d.ip, [...prev, ...d.ports.filter((p) => !seen.has(p.port))])
      }
    }
    const merged: LanScanDevice[] = []
    for (const [ip, ports] of devices.entries()) {
      if (ports.length === 0) continue
      ports.sort((a, b) => a.port - b.port)
      merged.push({ ip, ports })
    }
    merged.sort((a, b) => ipToInt(a.ip) - ipToInt(b.ip))
    return {
      subnet: subnets[0] ?? '',
      subnets: truncList,
      scanned,
      truncated,
      elapsed_ms: Date.now() - started,
      devices: merged,
    }
  } finally {
    scanActive = false
  }
}

/** 本机所有可扫描网卡的网段（自动选中的那张排第一），去重；没有网卡时抛错。 */
export function resolveAllScanCidrs(interfaces: LanInterface[]): string[] {
  const def = interfaces.find((i) => i.default)
  if (!def) throw new Error(currentLanScanLabels().noInterface)
  const out: string[] = [def.cidr]
  for (const i of interfaces) {
    if (!out.includes(i.cidr)) out.push(i.cidr)
  }
  return out
}
