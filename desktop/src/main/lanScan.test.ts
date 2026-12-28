import { describe, it, expect } from 'vitest'
import fs from 'node:fs'
import path from 'node:path'
import { lanScanLabels } from './labels'
import {
  PROBE_PORTS,
  NON_HTTP_PORTS,
  netmaskToPrefix,
  cidrOf,
  normalizeCidr,
  subnetAddresses,
  interfacesFrom,
  markDefault,
  resolveScanCidr,
  resolveAllScanCidrs,
  classifyPort,
  scanHosts,
  scanLan,
  type LanInterface,
} from './lanScan'

// 与 browserWiring / certificateWiring 同一套定位：测试由 vitest 在 desktop/ 下跑，
// __dirname 是 src/main，往上三层就是仓库根。
const repoRoot = path.resolve(__dirname, '../../..')

// 扫描的错误提示随宿主语言走（labels.lanScanLabels）：同一句话在中文/英文下表
// 述不同。测试不绑某一种语言，按系统 locale 取当前生效的那一份来断言。
const LANG = (process.env.LANG || '').toLowerCase()
const T = lanScanLabels(LANG.startsWith('zh') ? 'zh' : 'en')

function corpusPorts(): number[] {
  const file = path.join(repoRoot, 'internal/lanscan/testdata/ports_corpus.json')
  return JSON.parse(fs.readFileSync(file, 'utf8')) as number[]
}

describe('PROBE_PORTS', () => {
  it('与四端共享语料一模一样', () => {
    // 服务端 Go、桌面、安卓、鸿蒙各写一份清单（离线也要能扫），这份语料钉住一致。
    expect(PROBE_PORTS).toEqual(corpusPorts())
  })

  it('清单里那些「接了连接就不说话」的端口都在非 HTTP 表里', () => {
    // 少登记一个，TLS 握手会顶满 500ms 超时（SSH / MySQL 这类服务不谈 TLS）。
    for (const p of [22, 3306, 5432, 6379, 27017]) {
      expect(NON_HTTP_PORTS).toContain(p)
      expect(PROBE_PORTS).toContain(p)
    }
  })
})

describe('netmaskToPrefix / cidrOf', () => {
  it('点分掩码换前缀长度', () => {
    expect(netmaskToPrefix('255.255.255.0')).toBe(24)
    expect(netmaskToPrefix('255.255.0.0')).toBe(16)
    expect(netmaskToPrefix('255.255.255.255')).toBe(32)
    expect(netmaskToPrefix('255.255.255.252')).toBe(30)
    expect(netmaskToPrefix('0.0.0.0')).toBe(0)
    expect(netmaskToPrefix('not-a-mask')).toBe(0)
  })

  it('地址 + 掩码拼出网段写法', () => {
    expect(cidrOf('192.168.1.5', '255.255.255.0')).toBe('192.168.1.0/24')
    expect(cidrOf('10.1.2.3', '255.255.0.0')).toBe('10.1.0.0/16')
    expect(cidrOf('192.168.1.5', '255.255.255.255')).toBe('192.168.1.5/32')
    expect(cidrOf('192.168.1.5', 'bogus')).toBe('')
  })

  it('主机地址归一成网段', () => {
    expect(normalizeCidr('192.168.1.5/24')).toBe('192.168.1.0/24')
    expect(normalizeCidr('192.168.1.0/24')).toBe('192.168.1.0/24')
    expect(normalizeCidr('nope')).toBe('')
  })
})

describe('subnetAddresses', () => {
  it('/24 去掉网络号与广播地址，剩 254 个', () => {
    const hosts = subnetAddresses('192.168.1.0/24')
    expect(hosts).toHaveLength(254)
    expect(hosts[0]).toBe('192.168.1.1')
    expect(hosts[hosts.length - 1]).toBe('192.168.1.254')
  })

  it('/31 与 /32 全部可用（RFC 3021）', () => {
    // 少这一条会算出 0 个地址：界面上分不清是「网段没设备」还是「网段算错了」。
    expect(subnetAddresses('192.168.1.0/31')).toEqual(['192.168.1.0', '192.168.1.1'])
    expect(subnetAddresses('192.168.1.7/32')).toEqual(['192.168.1.7'])
  })

  it('/16 只取到上限+1，让调用方知道被裁了', () => {
    const hosts = subnetAddresses('10.0.0.0/16')
    expect(hosts).toHaveLength(255)
  })

  it('非法网段返回空数组', () => {
    expect(subnetAddresses('nope')).toEqual([])
  })
})

describe('interfacesFrom', () => {
  const info = (address: string, netmask: string, extra: Record<string, unknown> = {}) =>
    ({ address, netmask, family: 'IPv4', internal: false, mac: '', cidr: null, ...extra }) as never

  it('滤掉回环与链路本地', () => {
    const list = interfacesFrom(
      [info('127.0.0.1', '255.0.0.0', { internal: true }), info('169.254.3.4', '255.255.0.0'), info('192.168.1.5', '255.255.255.0')],
      'eth0',
    )
    expect(list).toHaveLength(1)
    expect(list[0].cidr).toBe('192.168.1.0/24')
    expect(list[0].name).toBe('eth0')
  })

  it('滤掉 IPv6', () => {
    const list = interfacesFrom([info('fe80::1', 'ffff:ffff:ffff:ffff::', { family: 'IPv6' })], 'eth0')
    expect(list).toEqual([])
  })
})

describe('markDefault', () => {
  const iface = (name: string, ip: string, cidr: string): LanInterface => ({ name, ip, cidr, default: false })

  it('物理网卡上的私有地址优先于虚拟网卡', () => {
    const list = [iface('docker0', '172.17.0.1', '172.17.0.0/16'), iface('eth0', '192.168.1.5', '192.168.1.0/24')]
    markDefault(list)
    expect(list[1].default).toBe(true)
  })

  it('只剩虚拟网卡但有私有地址时也选它，而不是公网地址那张', () => {
    const list = [iface('eth0', '203.0.113.5', '203.0.113.0/24'), iface('wg0', '10.8.0.2', '10.8.0.0/24')]
    markDefault(list)
    expect(list[1].default).toBe(true)
  })

  it('空列表不炸', () => {
    expect(() => markDefault([])).not.toThrow()
  })
})

describe('resolveScanCidr', () => {
  const list: LanInterface[] = [
    { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true },
    { name: 'wg0', ip: '10.8.0.2', cidr: '10.8.0.0/24', default: false },
  ]

  it('空串取自动选中的那张', () => {
    expect(resolveScanCidr('', list)).toBe('192.168.1.0/24')
  })

  it('主机地址写法也认（归一成网段）', () => {
    expect(resolveScanCidr('192.168.1.77/24', list)).toBe('192.168.1.0/24')
  })

  it('不是本机网卡的网段被拒', () => {
    // 这条规则是「不能拿它当扫别人内网的工具」的落点。
    expect(() => resolveScanCidr('8.8.8.0/24', list)).toThrow(/8\.8\.8\.0\/24/)
  })

  it('格式不对被拒', () => {
    expect(() => resolveScanCidr('nope', list)).toThrow(T.invalidSubnet.replace('{cidr}', 'nope'))
  })

  it('没有网卡时报清楚', () => {
    expect(() => resolveScanCidr('', [])).toThrow(T.noInterface)
  })
})

describe('classifyPort', () => {
  it('已知非 HTTP 端口一律 other，与 TLS 结果无关', () => {
    expect(classifyPort(6379, true)).toBe('other')
    expect(classifyPort(22, false)).toBe('other')
  })

  it('其余按 TLS 握手给 https / http', () => {
    expect(classifyPort(8080, true)).toBe('https')
    expect(classifyPort(8080, false)).toBe('http')
  })
})

describe('scanHosts', () => {
  const deps = (okPorts: number[]) => ({
    dial: async (_host: string, port: number) => okPorts.includes(port),
    probe: async () => false,
  })

  it('只把连得上的端口收进结果，按地址与端口排序', async () => {
    const res = await scanHosts('192.168.1.0/24', ['192.168.1.10', '192.168.1.9'], [80, 8080], deps([8080]))
    expect(res.subnet).toBe('192.168.1.0/24')
    expect(res.truncated).toBe(false)
    expect(res.scanned).toBe(2)
    expect(res.devices.map((d) => d.ip)).toEqual(['192.168.1.9', '192.168.1.10'])
    expect(res.devices[0].ports).toEqual([{ port: 8080, protocol: 'http' }])
  })

  it('已知非 HTTP 端口不做 TLS 探测', async () => {
    let probed = 0
    const res = await scanHosts('10.0.0.0/24', ['10.0.0.5'], [6379], {
      dial: async () => true,
      probe: async () => {
        probed++
        return true
      },
    })
    expect(probed).toBe(0)
    expect(res.devices[0].ports).toEqual([{ port: 6379, protocol: 'other' }])
  })

  it('没扫到设备时 devices 是空数组', async () => {
    const res = await scanHosts('10.0.0.0/24', ['10.0.0.5'], [80], { dial: async () => false, probe: async () => false })
    expect(res.devices).toEqual([])
  })

  it('预算到点返回部分结果并标 truncated', async () => {
    let calls = 0
    const res = await scanHosts('10.0.0.0/24', ['10.0.0.1', '10.0.0.2', '10.0.0.3', '10.0.0.4'], [80], {
      dial: async () => {
        calls++
        await new Promise((r) => setTimeout(r, 40))
        return false
      },
      probe: async () => false,
      budgetMs: 30,
      concurrency: 1,
    })
    expect(res.truncated).toBe(true)
    expect(calls).toBeLessThan(4)
    expect(res.scanned).toBeLessThan(4)
  })

  it('scanLan rejects overlapping scans and releases the gate after completion', async () => {
    let unblock!: () => void
    const blocked = new Promise<void>((resolve) => { unblock = resolve })
    // A /30 is enough to exercise the gate: the full /24 × 22 ports is 5,588
    // jobs, which under async-leak instrumentation takes ~3.6 s — too close
    // to the 5 s default timeout when the suite runs in parallel.
    const interfaces = [{ name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/30', default: true }]
    const first = scanLan('192.168.1.0/30', {
      dial: async () => { await blocked; return false },
      probe: async () => false,
    }, interfaces)
    await expect(scanLan('192.168.1.0/30', { dial: async () => false, probe: async () => false }, interfaces))
      .rejects.toThrow(T.busy)
    unblock()
    await expect(first).resolves.toMatchObject({ scanned: 2 })
    await expect(scanLan('192.168.1.0/30', { dial: async () => false, probe: async () => false }, interfaces))
      .resolves.toMatchObject({ scanned: 2 })
  })

  it('resolveAllScanCidrs lists every interface subnet, default first and deduplicated', () => {
    const interfaces: LanInterface[] = [
      { name: 'docker0', ip: '172.17.0.1', cidr: '172.17.0.0/16', default: false },
      { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true },
      { name: 'eth0:0', ip: '192.168.1.6', cidr: '192.168.1.0/24', default: false },
      { name: 'wg0', ip: '10.8.0.2', cidr: '10.8.0.0/24', default: false },
    ]
    expect(resolveAllScanCidrs(interfaces)).toEqual([
      '192.168.1.0/24',
      '172.17.0.0/16',
      '10.8.0.0/24',
    ])
    expect(() => resolveAllScanCidrs([])).toThrow(T.noInterface)
  })

  it('scanLan(空串) sweeps every interface subnet and merges devices', async () => {
    const interfaces: LanInterface[] = [
      { name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/30', default: true },
      { name: 'wg0', ip: '10.8.0.2', cidr: '10.8.0.0/30', default: false },
    ]
    const res = await scanLan('', {
      dial: async (host, port) => port === 80 && (host === '192.168.1.2' || host === '10.8.0.2'),
      probe: async () => false,
    }, interfaces)
    expect(res.subnet).toBe('192.168.1.0/30')
    expect(res.subnets).toEqual(['192.168.1.0/30', '10.8.0.0/30'])
    expect(res.scanned).toBe(4)
    expect(res.devices.map(d => d.ip)).toEqual(['10.8.0.2', '192.168.1.2'])
  })
})
