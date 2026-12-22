import { afterEach, describe, expect, it } from 'vitest'
import {
  supportsDevicePairing,
  pairNativeDevice,
  nativeDeviceStatus,
  unpairNativeDevice,
  reconnectNativeDevice,
} from '@/utils/clawbenchNative'

function setNative(obj: unknown) {
  ;(window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative = obj
}

afterEach(() => {
  delete (window as unknown as { ClawBenchNative?: unknown }).ClawBenchNative
})

/**
 * 连接管理里「把本机登记为设备」的原生桥封装。
 *
 * 两种宿主形态都要认：桌面是 Promise 对象，安卓的 @JavascriptInterface 只能
 * 同步返回 JSON 字符串。封装把它们统一成同一套 Promise 接口，面板不关心宿主。
 */
describe('设备配对桥接封装', () => {
  it('网页端没有原生桥时不能登记', async () => {
    expect(supportsDevicePairing()).toBe(false)
    await expect(pairNativeDevice('ABCD-EFGH', 'x')).rejects.toThrow()
  })

  it('桌面端 Promise 形态直接返回设备 ID', async () => {
    setNative({ devicePair: async () => ({ deviceId: 'dev-1' }) })
    expect(supportsDevicePairing()).toBe(true)
    expect(await pairNativeDevice('ABCD-EFGH', '桌面')).toEqual({ deviceId: 'dev-1' })
  })

  it('安卓同步返回 JSON 字符串也能解开', async () => {
    setNative({
      devicePair: () => JSON.stringify({ ok: true, deviceId: 'dev-2' }),
    })
    expect(await pairNativeDevice('ABCD-EFGH', '安卓')).toEqual({ deviceId: 'dev-2' })
  })

  it('安卓返回 ok:false 时抛出它给的原因', async () => {
    setNative({
      devicePair: () => JSON.stringify({ ok: false, error: '配对码无效或已过期' }),
    })
    await expect(pairNativeDevice('BAD', '安卓')).rejects.toThrow('配对码无效或已过期')
  })

  it('status 认对象与 JSON 字符串；未配对返回 null', async () => {
    setNative({ deviceStatus: async () => ({ deviceId: 'dev-1', connected: true }) })
    expect(await nativeDeviceStatus()).toEqual({ deviceId: 'dev-1', connected: true })

    setNative({ deviceStatus: () => JSON.stringify({ deviceId: 'dev-2', connected: false }) })
    expect(await nativeDeviceStatus()).toEqual({ deviceId: 'dev-2', connected: false })

    setNative({ deviceStatus: () => null })
    expect(await nativeDeviceStatus()).toBeNull()

    setNative({ deviceStatus: () => 'null' })
    expect(await nativeDeviceStatus()).toBeNull()

    setNative({ deviceStatus: () => JSON.stringify({ deviceId: '', connected: true }) })
    expect(await nativeDeviceStatus()).toBeNull()
  })

  it('没有 status 方法的老壳返回 null 而不是抛', async () => {
    setNative({ isNativeApp: () => true })
    expect(await nativeDeviceStatus()).toBeNull()
  })

  it('unpair / reconnect 在缺方法时是空操作', async () => {
    setNative({ isNativeApp: () => true })
    await expect(unpairNativeDevice()).resolves.toBeUndefined()
    await expect(reconnectNativeDevice()).resolves.toBeUndefined()
  })
})
