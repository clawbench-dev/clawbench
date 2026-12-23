/**
 * 局域网设备扫描的纯逻辑（鸿蒙端）。
 *
 * 与 Go 服务端 / 桌面 Electron / 安卓同一套：从网卡算出网段，对每个地址并发
 * 试一批常见端口，连上即认为那台设备开着这个服务。这里只放**不碰系统 API**
 * 的那部分（地址计算、端口清单、探测循环、结果整理），单测在
 * harmony/tests/lan-scan.test.mjs 里用 node --test 跑；真正拨号与列网卡由
 * services/LanScanService.ets 注入进来。
 *
 * 端口清单在四端各写一份（离线也要能扫），由仓库里的
 * internal/lanscan/testdata/ports_corpus.json 钉住一致性。
 */

/** 要试的端口。改这里要四端一起改并更新语料文件。 */
export const PROBE_PORTS: number[] = [
  22, 80, 443,
  3000, 3001,
  3306, 3389,
  5000, 5001, 5173, 5432, 6379,
  7000, 8000, 8001,
  8080, 8081, 8443, 8888,
  9000, 9090,
  27017
];

/** 已知不跑 HTTP 的端口：直接标 other，不做 TLS 握手。 */
export const NON_HTTP_PORTS: number[] = [21, 22, 25, 465, 587, 2222, 3306, 5432, 6379, 27017];

export const DIAL_TIMEOUT_MS = 300;
export const HANDSHAKE_TIMEOUT_MS = 500;
export const CONCURRENCY = 256;
export const TOTAL_BUDGET_MS = 15000;
export const MAX_ADDRESSES = 254;

const VIRTUAL_IFACE_PREFIXES: string[] = [
  'docker', 'veth', 'br-', 'virbr', 'vmnet', 'vboxnet', 'tun', 'tap',
  'utun', 'wg', 'tailscale', 'zt', 'lo'
];

export interface LanInterface {
  name: string;
  ip: string;
  cidr: string;
  default: boolean;
}

export interface LanScanPort {
  port: number;
  protocol: string;
}

export interface LanScanDevice {
  ip: string;
  ports: LanScanPort[];
}

export interface LanScanResult {
  subnet: string;
  /** Every subnet the scan covered (empty cidr = all of this device's interfaces). */
  subnets?: string[];
  scanned: number;
  truncated: boolean;
  elapsed_ms: number;
  devices: LanScanDevice[];
}

/** 拨一个 host:port，连上返回 true。由服务层注入。 */
export type LanDial = (host: string, port: number, timeoutMs: number) => Promise<boolean>;

export function ipToInt(ip: string): number {
  const parts = ip.trim().split('.');
  if (parts.length !== 4) return -1;
  let value = 0;
  for (const part of parts) {
    if (!/^\d{1,3}$/.test(part)) return -1;
    const n = Number(part);
    if (n < 0 || n > 255) return -1;
    value = value * 256 + n;
  }
  return value >>> 0;
}

export function intToIp(n: number): string {
  return [(n >>> 24) & 0xff, (n >>> 16) & 0xff, (n >>> 8) & 0xff, n & 0xff].join('.');
}

/** 点分掩码（255.255.255.0）换前缀长度；非连续掩码返回 0。 */
export function netmaskToPrefix(mask: string): number {
  const v = ipToInt(mask);
  if (v < 0) return 0;
  let prefix = 0;
  for (let bit = 31; bit >= 0; bit--) {
    if ((v >>> bit) & 1) prefix++;
    else break;
  }
  const rest = prefix === 0 ? v : v & ((1 << (32 - prefix)) - 1);
  return rest === 0 ? prefix : 0;
}

function maskForPrefix(prefix: number): number {
  if (prefix <= 0) return 0;
  if (prefix >= 32) return 0xffffffff;
  return (~((1 << (32 - prefix)) - 1)) >>> 0;
}

/** 地址 + 掩码拼出网段写法（192.168.1.0/24）；非法返回空串。 */
export function cidrOf(ip: string, netmask: string): string {
  const prefix = netmaskToPrefix(netmask);
  if (prefix <= 0 || prefix > 32) return '';
  const ipInt = ipToInt(ip);
  if (ipInt < 0) return '';
  return `${intToIp((ipInt & maskForPrefix(prefix)) >>> 0)}/${prefix}`;
}

/** 主机地址归一成网段写法（192.168.1.5/24 → 192.168.1.0/24）；非法返回空串。 */
export function normalizeCidr(cidr: string): string {
  const trimmed = (cidr ?? '').trim();
  const slash = trimmed.indexOf('/');
  if (slash <= 0) return '';
  const ipInt = ipToInt(trimmed.slice(0, slash));
  if (ipInt < 0) return '';
  const prefixText = trimmed.slice(slash + 1);
  if (!/^\d{1,2}$/.test(prefixText)) return '';
  const prefix = Number(prefixText);
  if (prefix <= 0 || prefix > 32) return '';
  return `${intToIp((ipInt & maskForPrefix(prefix)) >>> 0)}/${prefix}`;
}

/**
 * 网段里要打的地址：去掉网络号与广播地址。
 *
 * /31 与 /32 没有这两个特殊地址，全部可用（RFC 3021）——少这一条会算出 0 个
 * 地址，界面看起来就是「什么都没扫到」。
 *
 * 宽于 /24 的网段只取到上限+1 个，让调用方知道被裁了。
 */
export function subnetAddresses(cidr: string): string[] {
  const normalized = normalizeCidr(cidr);
  if (!normalized) return [];
  const slash = normalized.indexOf('/');
  const base = ipToInt(normalized.slice(0, slash));
  const prefix = Number(normalized.slice(slash + 1));
  const total = 2 ** (32 - prefix);
  const start = prefix >= 31 ? 0 : 1;
  const end = prefix >= 31 ? total : total - 1;
  const out: string[] = [];
  for (let i = start; i < end && out.length <= MAX_ADDRESSES; i++) {
    out.push(intToIp((base + i) >>> 0));
  }
  return out;
}

function looksVirtual(name: string): boolean {
  const lower = (name ?? '').toLowerCase();
  return VIRTUAL_IFACE_PREFIXES.some(prefix => lower.startsWith(prefix));
}

/** RFC1918 私有地址。 */
export function isPrivateIp(ip: string): boolean {
  const n = ipToInt(ip);
  if (n < 0) return false;
  const a = (n >>> 24) & 0xff;
  const b = (n >>> 16) & 0xff;
  if (a === 10) return true;
  if (a === 172 && b >= 16 && b <= 31) return true;
  return a === 192 && b === 168;
}

/** 在一组网卡里挑出自动选中的那张并打标（就地改）。 */
export function markDefault(list: LanInterface[]): void {
  if (list.length === 0) return;
  let best = -1;
  let bestRank = 100;
  for (let i = 0; i < list.length; i++) {
    const rank = isPrivateIp(list[i].ip) ? (looksVirtual(list[i].name) ? 1 : 0) : 2;
    if (rank < bestRank) {
      best = i;
      bestRank = rank;
    }
  }
  if (best >= 0) list[best].default = true;
}

/**
 * 校验要扫的网段是不是本机某张网卡的网段（空串 = 自动选中的那张）。
 *
 * 只允许本机网卡所在网段：这个东西很容易被当成「扫别人内网」的工具。
 */
export function resolveScanCidr(cidr: string, interfaces: LanInterface[]): string {
  if (!(cidr ?? '').trim()) {
    const def = interfaces.find(item => item.default);
    if (!def) throw new Error('no scannable network interface on this device');
    return def.cidr;
  }
  const want = normalizeCidr(cidr);
  if (!want) throw new Error(`invalid subnet (expected something like 192.168.1.0/24): ${cidr}`);
  if (!interfaces.some(item => item.cidr === want)) {
    throw new Error(`subnet ${cidr} is not one of this device's interface subnets`);
  }
  return want;
}

/** 评估一个端口的协议分类：已知非 HTTP → other，否则看 TLS 握手成不成。 */
export function classifyPort(port: number, tlsOk: boolean): string {
  return NON_HTTP_PORTS.includes(port) ? 'other' : (tlsOk ? 'https' : 'http');
}

export interface ScanOptions {
  dial: LanDial;
  probe: (host: string, port: number, timeoutMs: number) => Promise<boolean>;
  budgetMs?: number;
  concurrency?: number;
}

/**
 * 真正的探测循环。hosts / ports 显式传进来，测试只打假实现。
 *
 * 返回的 truncated：总时长到点还有探测没做完时为 true。
 */
export async function scanHosts(
  subnet: string, hosts: string[], ports: number[], options: ScanOptions
): Promise<LanScanResult> {
  const started = Date.now();
  const budgetMs = options.budgetMs ?? TOTAL_BUDGET_MS;
  const concurrency = options.concurrency ?? CONCURRENCY;
  const deadline = started + budgetMs;

  const jobs: Array<{ host: string; port: number }> = [];
  for (const host of hosts) for (const port of ports) jobs.push({ host, port });

  const found = new Map<string, LanScanPort[]>();
  const pending = new Map<string, number>();
  for (const host of hosts) pending.set(host, ports.length);
  let scanned = 0;
  let truncated = false;
  let next = 0;

  async function worker(): Promise<void> {
    for (;;) {
      if (Date.now() > deadline) {
        truncated = true;
        return;
      }
      const index = next++;
      if (index >= jobs.length) return;
      const job = jobs[index];
      const ok = await options.dial(job.host, job.port, DIAL_TIMEOUT_MS);
      if (ok) {
        const needsProbe = !NON_HTTP_PORTS.includes(job.port);
        const tlsOk = needsProbe ? await options.probe(job.host, job.port, HANDSHAKE_TIMEOUT_MS) : false;
        const list = found.get(job.host) ?? [];
        list.push({ port: job.port, protocol: classifyPort(job.port, tlsOk) });
        found.set(job.host, list);
      }
      const left = (pending.get(job.host) ?? 1) - 1;
      pending.set(job.host, left);
      if (left === 0) scanned++;
    }
  }

  const workers = Math.max(1, Math.min(concurrency, jobs.length));
  await Promise.all(Array.from({ length: workers }, () => worker()));

  const devices: LanScanDevice[] = [];
  for (const [ip, list] of found.entries()) {
    if (list.length === 0) continue;
    list.sort((a, b) => a.port - b.port);
    devices.push({ ip, ports: list });
  }
  devices.sort((a, b) => ipToInt(a.ip) - ipToInt(b.ip));

  return {
    subnet,
    scanned,
    truncated,
    elapsed_ms: Date.now() - started,
    devices
  };
}

let activeScan = false;

/** 本机所有可扫描网卡的网段（自动选中的那张排第一），去重；没有网卡时抛错。 */
export function resolveAllScanCidrs(interfaces: LanInterface[]): string[] {
  const def = interfaces.find(item => item.default);
  if (!def) throw new Error('no scannable network interface on this device');
  const out: string[] = [def.cidr];
  for (const it of interfaces) {
    if (!out.includes(it.cidr)) out.push(it.cidr);
  }
  return out;
}

/**
 * 扫本机局域网：空串 = 依次扫本机所有网卡所在的网段（结果合并），
 * 否则只扫该网段（必须是本机某张网卡的网段）。同一设备同一时间只跑一次。
 */
export async function scanLan(
  cidr: string, interfaces: LanInterface[], options: ScanOptions
): Promise<LanScanResult> {
  if (activeScan) throw new Error('a LAN scan is already running, try again later');
  activeScan = true;
  try {
    const subnets = (cidr ?? '').trim()
      ? [resolveScanCidr(cidr, interfaces)]
      : resolveAllScanCidrs(interfaces);
    const started = Date.now();
    const deadline = started + (options.budgetMs ?? TOTAL_BUDGET_MS);
    const covered: string[] = [];
    const devices = new Map<string, LanScanPort[]>();
    let scanned = 0;
    let truncated = false;
    for (const subnet of subnets) {
      const all = subnetAddresses(subnet);
      const truncatedBySize = all.length > MAX_ADDRESSES;
      const hosts = truncatedBySize ? all.slice(0, MAX_ADDRESSES) : all;
      const budgetMs = deadline - Date.now();
      if (budgetMs <= 0) {
        truncated = true;
        break;
      }
      const res = await scanHosts(subnet, hosts, PROBE_PORTS, { ...options, budgetMs });
      scanned += res.scanned;
      truncated = truncated || res.truncated || truncatedBySize;
      covered.push(subnet);
      for (const d of res.devices) {
        const prev = devices.get(d.ip) ?? [];
        const seen = new Set(prev.map(p => p.port));
        devices.set(d.ip, prev.concat(d.ports.filter(p => !seen.has(p.port))));
      }
    }
    const merged: LanScanDevice[] = [];
    for (const [ip, ports] of devices.entries()) {
      if (ports.length === 0) continue;
      ports.sort((a, b) => a.port - b.port);
      merged.push({ ip, ports });
    }
    merged.sort((a, b) => ipToInt(a.ip) - ipToInt(b.ip));
    return {
      subnet: subnets[0] ?? '',
      subnets: covered,
      scanned,
      truncated,
      elapsed_ms: Date.now() - started,
      devices: merged
    };
  } finally {
    activeScan = false;
  }
}
