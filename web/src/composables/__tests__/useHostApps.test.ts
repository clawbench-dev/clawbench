import { beforeEach, describe, expect, it, vi } from 'vitest'

const apiGet = vi.fn()
const apiPost = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
}))

import {
  hostAppIdFromTabId,
  hostAppTabId,
  hostAppURL,
  isHostAppOpenable,
  loadHostApps,
  resetHostAppsForTest,
  startHostApp,
  useHostApps,
  type HostApp,
} from '../useHostApps'

function app(over: Partial<HostApp> = {}): HostApp {
  return {
    id: 'demo',
    name: 'Demo',
    kind: 'hosted',
    runtime: { appId: 'demo', state: 'stopped' },
    capabilities: [],
    ...over,
  }
}

describe('useHostApps', () => {
  beforeEach(() => {
    apiGet.mockReset()
    apiPost.mockReset()
    resetHostAppsForTest()
  })

  it('把服务端的应用与坏应用都收进来', async () => {
    // 服务端把好坏都放在一个 apps 数组里，坏的带 broken 字段（见
    // internal/handler/apps.go 的 ServeAppsList）。前端按这个真实形状拆开，
    // 而不是去读一个服务端根本不返回的顶层 broken 字段。
    apiGet.mockResolvedValue({
      apps: [
        app(),
        app({ id: 'lite', kind: 'frontend' }),
        { id: 'oops', name: 'oops', kind: '', runtime: { appId: 'oops', state: 'stopped' }, capabilities: [], broken: 'kind "" is invalid' },
      ],
    })

    await loadHostApps()

    const state = useHostApps()
    expect(state.apps.value.map((a) => a.id)).toEqual(['demo', 'lite'])
    // 坏的那个不隐藏：用户最需要知道"装了一个但坏了"。
    expect(state.broken.value.map((a) => a.id)).toEqual(['oops'])
    expect(state.broken.value[0].broken).toBe('kind "" is invalid')
    expect(state.loaded.value).toBe(true)
  })

  it('拉取失败只记错误，不抛出、不清空已有列表', async () => {
    apiGet.mockResolvedValueOnce({ apps: [app()] })
    await loadHostApps()

    apiGet.mockRejectedValueOnce(new Error('boom'))
    await expect(loadHostApps()).resolves.toBeUndefined()

    const state = useHostApps()
    expect(state.lastError.value).toBe('boom')
    // 上一次的结果还在，界面不会闪成空。
    expect(state.apps.value).toHaveLength(1)
  })

  it('并发调用只发一次请求', async () => {
    let release: (v: unknown) => void = () => {}
    apiGet.mockReturnValue(new Promise((r) => { release = r }))

    const a = loadHostApps()
    const b = loadHostApps()
    release({ apps: [] })
    await Promise.all([a, b])

    expect(apiGet).toHaveBeenCalledTimes(1)
  })

  it('启动成功后把运行态写回列表', async () => {
    apiGet.mockResolvedValue({ apps: [app()] })
    await loadHostApps()

    apiPost.mockResolvedValue({ appId: 'demo', state: 'running', port: 30001 })

    const runtime = await startHostApp('demo')
    expect(runtime?.state).toBe('running')
    expect(useHostApps().apps.value[0].runtime.state).toBe('running')
  })

  it('启动失败返回 null，不改动运行态', async () => {
    apiGet.mockResolvedValue({ apps: [app()] })
    await loadHostApps()

    apiPost.mockRejectedValue(new Error('HTTP 400'))

    expect(await startHostApp('demo')).toBeNull()
    expect(useHostApps().apps.value[0].runtime.state).toBe('stopped')
  })

  it('带后台的应用必须 running 才能打开，纯前端永远能打开', () => {
    expect(isHostAppOpenable(app({ runtime: { appId: 'demo', state: 'stopped' } }))).toBe(false)
    expect(isHostAppOpenable(app({ runtime: { appId: 'demo', state: 'running' } }))).toBe(true)
    expect(isHostAppOpenable(app({ kind: 'frontend' }))).toBe(true)
  })

  it('页面地址走平台转发，浏览器不直连应用端口', () => {
    expect(hostAppURL('demo')).toBe('/api/apps/demo/ui/')
    // 应用 id 里的特殊字符必须编码，否则会拼出别的路径。
    expect(hostAppURL('a/b')).toBe('/api/apps/a%2Fb/ui/')
  })

  it('左栏条目 id 带前缀，能和编译期页签区分', () => {
    expect(hostAppTabId('demo')).toBe('app:demo')
    expect(hostAppIdFromTabId('app:demo')).toBe('demo')
    // 编译期页签 id 必须还原成 null，否则会被当成应用去查清单。
    expect(hostAppIdFromTabId('stats')).toBeNull()
    expect(hostAppIdFromTabId('chat')).toBeNull()
  })
})
