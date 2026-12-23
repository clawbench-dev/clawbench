import { describe, it, expect, vi, afterEach } from 'vitest'
import { getNative, isNativeApp, reconnectTunnel, callNative } from '../clawbenchNative'

function setNative(obj: unknown) {
  ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = obj
}

afterEach(() => {
  delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
  // The Android reconnect path parks a callback on window; a leftover one would
  // answer the NEXT test's reconnect with a stale value.
  delete (window as unknown as { __clawbenchReconnectResult?: unknown }).__clawbenchReconnectResult
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('clawbenchNative bridge wrapper', () => {
  it('getNative returns undefined when no bridge', () => {
    expect(getNative()).toBeUndefined()
  })

  it('getNative returns the bridge object', () => {
    const fake = { isNativeApp: () => true }
    setNative(fake)
    expect(getNative()).toBe(fake)
  })

  it('isNativeApp is true only when bridge reports true', () => {
    setNative({ isNativeApp: () => true })
    expect(isNativeApp()).toBe(true)
    setNative({ isNativeApp: () => false })
    expect(isNativeApp()).toBe(false)
    expect(isNativeApp()).toBe(false)
  })

  it('callNative awaits both sync and async bridge results', async () => {
    const syncNative = { getPassword: () => 'pwd' }
    setNative(syncNative)
    expect(await callNative(n => n.getPassword())).toBe('pwd')

    const asyncNative = { getPassword: () => Promise.resolve('pwd2') }
    setNative(asyncNative)
    expect(await callNative(n => n.getPassword())).toBe('pwd2')
  })

  it('callNative resolves undefined when bridge is missing', async () => {
    expect(await callNative(n => n.getPassword())).toBeUndefined()
  })

  it('reconnectTunnel resolves via Electron-style Promise', async () => {
    const native = { reconnectTunnelAsync: () => Promise.resolve(true) }
    setNative(native)
    expect(await reconnectTunnel()).toBe(true)
  })

  // The Android path: reconnectTunnelAsync returns nothing and the answer
  // arrives later through a global callback. The test must not depend on WHEN
  // that callback fires — a real 5ms timeout loses the race whenever the
  // machine is busy, which is what made this case fail only in a full run.
  //
  // Fake timers make the timing deterministic: the bridge schedules the
  // callback on a timer, and the test advances the clock instead of sleeping.
  // Note the order the implementation uses — reconnectTunnel CALLS the bridge
  // first and installs the callback afterwards, so the callback cannot be
  // invoked from inside the bridge call.
  it('reconnectTunnel resolves via Android-style global callback', async () => {
    vi.useFakeTimers()
    try {
      const native = {
        reconnectTunnelAsync: () => {
          setTimeout(() => {
            const cb = (window as unknown as {
              __clawbenchReconnectResult?: (v: boolean) => void
            }).__clawbenchReconnectResult
            cb?.(true)
          }, 5)
        },
      }
      setNative(native)
      const pending = reconnectTunnel()
      // Past the 5ms the bridge scheduled, but before the 16s safety timeout.
      await vi.advanceTimersByTimeAsync(10)
      await expect(pending).resolves.toBe(true)
    } finally {
      vi.useRealTimers()
    }
  })

  it('reconnectTunnel gives up after the safety timeout when no callback arrives', async () => {
    vi.useFakeTimers()
    try {
      setNative({ reconnectTunnelAsync: () => { /* never calls back */ } })
      const pending = reconnectTunnel()
      await vi.advanceTimersByTimeAsync(16000)
      await expect(pending).resolves.toBe(false)
      // The callback must be removed either way; a leftover one would answer a
      // later reconnect with a stale result.
      expect(
        (window as unknown as Record<string, unknown>).__clawbenchReconnectResult,
      ).toBeUndefined()
    } finally {
      vi.useRealTimers()
    }
  })

  it('reconnectTunnel falls back to blocking reconnectTunnel', async () => {
    const native = { reconnectTunnel: () => false }
    setNative(native)
    expect(await reconnectTunnel()).toBe(false)
  })

  it('reconnectTunnel resolves false when nothing available', async () => {
    expect(await reconnectTunnel()).toBe(false)
  })
})

/**
 * The tunnel-transport bridge methods.
 *
 * Both are declared optional in the contract, because older hosts predate the
 * h2 transport entirely. The caller's contract is therefore: "call if present,
 * do nothing otherwise" — an absent method must never throw, and must never be
 * mistaken for a value. The two branches (Electron Promise / Android sync, and
 * legacy) are exercised below because a host that implements only one of them
 * is the realistic case, not a hypothetical.
 */
describe('clawbenchNative tunnel transport bridge', () => {
  it('getTunnelTransport resolves an Electron Promise and an Android sync value alike', async () => {
    setNative({ getTunnelTransport: () => Promise.resolve('both') })
    expect(await getNative()?.getTunnelTransport?.()).toBe('both')

    setNative({ getTunnelTransport: () => 'ssh' })
    expect(await getNative()?.getTunnelTransport?.()).toBe('ssh')
  })

  it('getTunnelTransport resolves undefined when the host predates it', async () => {
    setNative({ isNativeApp: () => true })
    expect(await getNative()?.getTunnelTransport?.()).toBeUndefined()
  })

  it('getActiveTunnelTransport reports the transport that carried the session', async () => {
    // Distinct from the configured preference: a 'both' client reports the one
    // that actually won, which is what a status display wants.
    setNative({ getActiveTunnelTransport: () => Promise.resolve('h2') })
    expect(await getNative()?.getActiveTunnelTransport?.()).toBe('h2')
  })

  it('getActiveTunnelTransport resolves undefined on a legacy host', async () => {
    setNative({ isNativeApp: () => true })
    expect(await getNative()?.getActiveTunnelTransport?.()).toBeUndefined()
  })

  it('setTunnelTransportH2Enabled forwards the boolean on an Android sync host', () => {
    // Android's bridge is synchronous: a void method, no Promise. Nothing in
    // the call path may assume a thenable.
    const setTunnelTransportH2Enabled = vi.fn()
    setNative({ setTunnelTransportH2Enabled })

    const result = getNative()?.setTunnelTransportH2Enabled?.(true)

    expect(setTunnelTransportH2Enabled).toHaveBeenCalledWith(true)
    expect(result).toBeUndefined()
  })

  it('setTunnelTransportH2Enabled degrades to a no-op on a host that predates it', () => {
    // A legacy Android build: the method is absent. Optional chaining is the
    // whole degradation story — a throw here would abort the toggle handler.
    setNative({ isNativeApp: () => true })

    expect(() => getNative()?.setTunnelTransportH2Enabled?.(true)).not.toThrow()
  })

  it('setTunnelTransportH2Enabled degrades to a no-op with no bridge at all (web mode)', () => {
    expect(() => getNative()?.setTunnelTransportH2Enabled?.(true)).not.toThrow()
  })

  it('getTunnelTransportH2Enabled resolves an Electron Promise and an Android sync value alike', async () => {
    setNative({ getTunnelTransportH2Enabled: () => Promise.resolve(true) })
    expect(await getNative()?.getTunnelTransportH2Enabled?.()).toBe(true)

    setNative({ getTunnelTransportH2Enabled: () => false })
    expect(await getNative()?.getTunnelTransportH2Enabled?.()).toBe(false)
  })

  it('getTunnelTransportH2Enabled resolves undefined on a legacy host', async () => {
    // The caller keys row visibility off this: undefined means "hide the row",
    // never "off".
    setNative({ isNativeApp: () => true })
    expect(await getNative()?.getTunnelTransportH2Enabled?.()).toBeUndefined()
  })
})

describe('局域网扫描（lan scan）桥接封装', () => {
  it('supportsLanScan 认能力位；没有能力位时看有没有方法', async () => {
    const mod = await import('../clawbenchNative')
    expect(mod.supportsLanScan()).toBe(false) // 网页端：没有原生桥

    setNative({ isNativeApp: () => true, getCapabilities: () => ({ lanScan: true }) })
    expect(mod.supportsLanScan()).toBe(true)
    setNative({ isNativeApp: () => true, getCapabilities: () => ({ lanScan: false }) })
    expect(mod.supportsLanScan()).toBe(false)

    // 老壳没有能力位：有方法就算能。
    setNative({ isNativeApp: () => true, getCapabilities: () => ({}), scanLanDevices: () => ({}) })
    expect(mod.supportsLanScan()).toBe(true)
  })

  it('listLanInterfaces 认同数组、认 JSON 字符串、也认 {"interfaces":[]} 的老形态', async () => {
    const mod = await import('../clawbenchNative')
    const list = [{ name: 'eth0', ip: '192.168.1.5', cidr: '192.168.1.0/24', default: true }]

    setNative({ isNativeApp: () => true, listLanInterfaces: async () => list })
    expect(await mod.listLanInterfaces()).toEqual(list)

    setNative({ isNativeApp: () => true, listLanInterfaces: () => JSON.stringify(list) })
    expect(await mod.listLanInterfaces()).toEqual(list)

    setNative({ isNativeApp: () => true, listLanInterfaces: () => JSON.stringify({ interfaces: list }) })
    expect(await mod.listLanInterfaces()).toEqual(list)

    // 读不出来就是空数组（调用方据此显示「没有可扫描的网卡」），不抛。
    setNative({ isNativeApp: () => true, listLanInterfaces: async () => { throw new Error('boom') } })
    expect(await mod.listLanInterfaces()).toEqual([])

    delete (window as any).ClawBenchNative
    expect(await mod.listLanInterfaces()).toEqual([])
  })

  it('scanLanDevices 走 Promise 形态（桌面 / 鸿蒙）', async () => {
    const mod = await import('../clawbenchNative')
    const result = { subnet: '192.168.1.0/24', scanned: 254, truncated: false, elapsed_ms: 5, devices: [] }
    setNative({ isNativeApp: () => true, scanLanDevices: async () => result })
    expect(await mod.scanLanDevices('192.168.1.0/24')).toEqual(result)

    // 鸿蒙那侧回来的是 JSON 字符串，照样解开。
    setNative({ isNativeApp: () => true, scanLanDevices: async () => JSON.stringify(result) })
    expect(await mod.scanLanDevices('')).toEqual(result)

    delete (window as any).ClawBenchNative
  })

  it('scanLanDevices 走安卓异步回调：认 {ok:true,result} 信封与 {ok:false,error}', async () => {
    const mod = await import('../clawbenchNative')
    const result = { subnet: '192.168.1.0/24', scanned: 254, truncated: false, elapsed_ms: 5, devices: [] }

    let captured: { cidr: string; reqId: string } | null = null
    setNative({
      isNativeApp: () => true,
      scanLanDevicesAsync: (cidr: string, reqId: string) => {
        captured = { cidr, reqId }
        // 模拟原生层扫完回调：拿到的 reqId 必须原样回来。
        setTimeout(() => {
          ;(window as any).__clawbenchLanScanResult?.(reqId, JSON.stringify({ ok: true, result }))
        }, 0)
      },
    })
    expect(await mod.scanLanDevices('192.168.1.0/24')).toEqual(result)
    expect(captured!.cidr).toBe('192.168.1.0/24')
    expect(captured!.reqId).toBeTruthy()

    delete (window as any).__clawbenchLanScanResult
    setNative({
      isNativeApp: () => true,
      scanLanDevicesAsync: (_cidr: string, reqId: string) => {
        setTimeout(() => {
          ;(window as any).__clawbenchLanScanResult?.(reqId, JSON.stringify({ ok: false, error: '网段不对' }))
        }, 0)
      },
    })
    await expect(mod.scanLanDevices('nope')).rejects.toThrow('网段不对')

    delete (window as any).ClawBenchNative
    await expect(mod.scanLanDevices('')).rejects.toThrow()
  })

  it('并发扫描分别接收自己的回调结果', async () => {
    const mod = await import('../clawbenchNative')
    const resultA = { subnet: '192.168.1.0/24', scanned: 254, truncated: false, elapsed_ms: 5, devices: [] }
    const resultB = { subnet: '10.0.0.0/24', scanned: 254, truncated: false, elapsed_ms: 6, devices: [] }
    const requests = new Map<string, string>()
    setNative({
      isNativeApp: () => true,
      scanLanDevicesAsync: (cidr: string, reqId: string) => requests.set(reqId, cidr),
    })

    const first = mod.scanLanDevices('192.168.1.0/24')
    const second = mod.scanLanDevices('10.0.0.0/24')
    const entries = [...requests.entries()]
    expect(entries).toHaveLength(2)
    expect(entries[0][0]).not.toBe(entries[1][0])

    const callback = (window as any).__clawbenchLanScanResult
    callback(entries[1][0], JSON.stringify({ ok: true, result: resultB }))
    callback(entries[0][0], JSON.stringify({ ok: true, result: resultA }))
    await expect(first).resolves.toEqual(resultA)
    await expect(second).resolves.toEqual(resultB)
    delete (window as any).ClawBenchNative
  })

  it('过期的回调（id 对不上）被忽略，不会把结果给到下一次调用', async () => {
    const mod = await import('../clawbenchNative')
    const result = { subnet: '10.0.0.0/24', scanned: 254, truncated: false, elapsed_ms: 5, devices: [] }

    let reqId = ''
    setNative({
      isNativeApp: () => true,
      scanLanDevicesAsync: (_cidr: string, id: string) => {
        reqId = id
        setTimeout(() => {
          ;(window as any).__clawbenchLanScanResult?.('stale-id', JSON.stringify({ ok: true, result: { devices: [{ ip: '1.2.3.4', ports: [] }] } }))
          ;(window as any).__clawbenchLanScanResult?.(id, JSON.stringify({ ok: true, result }))
        }, 0)
      },
    })

    expect(await mod.scanLanDevices('10.0.0.0/24')).toEqual(result)
    expect(reqId).toBeTruthy()
    delete (window as any).ClawBenchNative
  })
})
