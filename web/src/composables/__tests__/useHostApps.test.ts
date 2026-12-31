import { beforeEach, describe, expect, it, vi } from 'vitest'

const apiGet = vi.fn()
const apiPost = vi.fn()
const apiDelete = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => apiGet(...args),
  apiPost: (...args: unknown[]) => apiPost(...args),
  apiDelete: (...args: unknown[]) => apiDelete(...args),
}))

import {
  deleteHostApp,
  ensureHostAppRunning,
  hostAppIdFromTabId,
  hostAppTabId,
  hostAppStatusLabel,
  hostAppURL,
  isHostAppOpenable,
  loadHostApps,
  resetHostApps,
  startHostApp,
  stopHostApp,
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
    apiDelete.mockReset()
    resetHostApps()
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

  it('并发调用共享同一个请求，且都等它落地', async () => {
    let release: (v: unknown) => void = () => {}
    apiGet.mockReturnValue(new Promise((r) => { release = r }))

    const a = loadHostApps()
    const b = loadHostApps()
    // 两个调用拿到的必须是**同一个** Promise：第二个另起一次请求会多打一次接口，
    // 而直接 return（不共享）会让调用方在数据落地之前就继续跑。
    expect(b).toBe(a)
    expect(apiGet).toHaveBeenCalledTimes(1)

    release({ apps: [app()] })
    await Promise.all([a, b])

    expect(apiGet).toHaveBeenCalledTimes(1)
    expect(useHostApps().apps.value).toHaveLength(1)
    expect(useHostApps().loading.value).toBe(false)
  })

  it('一次请求挂住之后，下一次仍然会真的重发（不是永久 no-op）', async () => {
    let release: (v: unknown) => void = () => {}
    apiGet.mockReturnValueOnce(new Promise((r) => { release = r }))
    const stuck = loadHostApps()
    expect(useHostApps().loading.value).toBe(true)

    // 挂着的这次落地后才允许下一次。
    release({ apps: [] })
    await stuck

    apiGet.mockResolvedValueOnce({ apps: [app()] })
    await loadHostApps()
    expect(apiGet).toHaveBeenCalledTimes(2)
    expect(useHostApps().apps.value).toHaveLength(1)
  })

  it('resetHostApps 清空全部模块级状态', async () => {
    apiGet.mockResolvedValueOnce({ apps: [app()] })
    await loadHostApps()
    expect(useHostApps().loaded.value).toBe(true)

    resetHostApps()

    const state = useHostApps()
    expect(state.apps.value).toEqual([])
    expect(state.broken.value).toEqual([])
    expect(state.loaded.value).toBe(false)
    expect(state.loading.value).toBe(false)
    expect(state.lastError.value).toBeNull()
  })

  it('启动成功后把运行态写回列表', async () => {
    apiGet.mockResolvedValue({ apps: [app()] })
    await loadHostApps()

    apiPost.mockResolvedValue({ appId: 'demo', state: 'running', port: 30001 })

    const { runtime, error } = await startHostApp('demo')
    expect(error).toBeNull()
    expect(runtime?.state).toBe('running')
    expect(useHostApps().apps.value[0].runtime.state).toBe('running')
  })

  it('启动失败返回 null，不改动运行态，并把原因写进 lastError', async () => {
    apiGet.mockResolvedValue({ apps: [app()] })
    await loadHostApps()

    apiPost.mockRejectedValue(new Error('HTTP 400'))

    const res = await startHostApp('demo')
    expect(res.runtime).toBeNull()
    // 原因随结果返回：调用方 await 之后立刻拼 toast，不能依赖可能被覆盖的模块级状态。
    expect(res.error).toBe('HTTP 400')
    expect(useHostApps().apps.value[0].runtime.state).toBe('stopped')
    // 管理面板靠它弹 toast：只返回 null 的话用户点了按钮看不到任何反馈。
    expect(useHostApps().lastError.value).toBe('HTTP 400')
  })

  it('停止成功不会碰别的应用', async () => {
    apiGet.mockResolvedValue({ apps: [app(), app({ id: 'other' })] })
    await loadHostApps()

    apiPost.mockResolvedValue({ appId: 'demo', state: 'stopped', port: 1 })
    await stopHostApp('demo')

    expect(apiPost).toHaveBeenCalledWith('/api/apps/demo/stop', {})
    const list = useHostApps().apps.value
    expect(list.find((a) => a.id === 'other')!.runtime.port).toBeUndefined()
  })

  it('删除成功把这行移掉（好应用与坏应用都移）', async () => {
    apiGet.mockResolvedValue({
      apps: [app(), { id: 'oops', name: 'oops', kind: '', runtime: { appId: 'oops', state: 'stopped' }, capabilities: [], broken: 'bad' }],
    })
    await loadHostApps()

    apiDelete.mockResolvedValue(undefined)
    expect(await deleteHostApp('oops')).toEqual({ ok: true, error: null })
    expect(useHostApps().broken.value).toEqual([])

    expect(await deleteHostApp('demo')).toEqual({ ok: true, error: null })
    expect(useHostApps().apps.value).toEqual([])
  })

  it('删除失败返回 false 并记下原因', async () => {
    apiGet.mockResolvedValue({ apps: [app()] })
    await loadHostApps()

    apiDelete.mockRejectedValue(new Error('HTTP 500'))
    expect(await deleteHostApp('demo')).toEqual({ ok: false, error: 'HTTP 500' })
    expect(useHostApps().lastError.value).toBe('HTTP 500')
    expect(useHostApps().apps.value).toHaveLength(1)
  })

  it('状态短标签：坏应用优先报坏，纯前端报 frontend', () => {
    expect(hostAppStatusLabel({ ...app(), broken: 'x' } as HostApp)).toBe('broken')
    expect(hostAppStatusLabel(app({ kind: 'frontend' }))).toBe('frontend')
    expect(hostAppStatusLabel(app({ runtime: { appId: 'demo', state: 'running' } }))).toBe('running')
  })

  it('带后台的应用必须 running 才能打开，纯前端永远能打开', () => {
    expect(isHostAppOpenable(app({ runtime: { appId: 'demo', state: 'stopped' } }))).toBe(false)
    expect(isHostAppOpenable(app({ runtime: { appId: 'demo', state: 'running' } }))).toBe(true)
    expect(isHostAppOpenable(app({ kind: 'frontend' }))).toBe(true)
  })

  it('页面地址与形态无关：都走 /ui/，由平台从应用目录发出', () => {
    // 这条以前断言"两种形态拼不同地址"。统一模型之后，页面一律由平台发，
    // 进程只提供接口——于是"页面从哪来"不再是作者要回答的问题。
    expect(hostAppURL(app({ kind: 'frontend' }))).toBe('/api/apps/demo/ui/')
    expect(hostAppURL(app({ kind: 'hosted' }))).toBe('/api/apps/demo/ui/')
    // 坏清单里 kind 是空串，地址照样得拼得出来。
    expect(hostAppURL(app({ kind: '' }))).toBe('/api/apps/demo/ui/')
    // 应用 id 里的特殊字符必须编码，否则会拼出别的路径。
    expect(hostAppURL(app({ id: 'a/b', kind: 'frontend' }))).toBe('/api/apps/a%2Fb/ui/')
    expect(hostAppURL(app({ id: 'a/b', kind: 'hosted' }))).toBe('/api/apps/a%2Fb/ui/')
  })

  it('重启后 loading 与 loaded 一致：失败也结束 loading', async () => {
    apiGet.mockRejectedValueOnce(new Error('offline'))
    await loadHostApps()
    expect(useHostApps().loading.value).toBe(false)
    expect(useHostApps().loaded.value).toBe(false)
  })

  it('左栏条目 id 带前缀，能和编译期页签区分', () => {
    expect(hostAppTabId('demo')).toBe('app:demo')
    expect(hostAppIdFromTabId('app:demo')).toBe('demo')
    // 编译期页签 id 必须还原成 null，否则会被当成应用去查清单。
    expect(hostAppIdFromTabId('stats')).toBeNull()
    expect(hostAppIdFromTabId('chat')).toBeNull()
  })
})
describe('ensureHostAppRunning', () => {
  beforeEach(() => {
    apiGet.mockReset()
    apiPost.mockReset()
    resetHostApps()
  })

  it('清单里写着 running 但服务端实际已停：拉起它', async () => {
    apiGet.mockResolvedValueOnce({ apps: [app({ runtime: { appId: 'demo', state: 'running' } })] })
    await loadHostApps()

    apiGet.mockResolvedValueOnce({ appId: 'demo', state: 'stopped' })
    apiPost.mockResolvedValueOnce({ appId: 'demo', state: 'running' })

    const res = await ensureHostAppRunning('demo')

    expect(apiGet).toHaveBeenLastCalledWith('/api/apps/demo/status')
    expect(apiPost).toHaveBeenCalledWith('/api/apps/demo/start', {})
    expect(res.runtime?.state).toBe('running')
    expect(useHostApps().apps.value[0].runtime.state).toBe('running')
  })

  it('服务端说还在跑就不再重复启动', async () => {
    apiGet.mockResolvedValueOnce({ apps: [app({ runtime: { appId: 'demo', state: 'running' } })] })
    await loadHostApps()

    apiGet.mockResolvedValueOnce({ appId: 'demo', state: 'running' })
    const res = await ensureHostAppRunning('demo')

    expect(apiPost).not.toHaveBeenCalled()
    expect(res.runtime?.state).toBe('running')
  })

  it('纯前端应用没有进程，不做任何请求', async () => {
    apiGet.mockResolvedValueOnce({ apps: [app({ kind: 'frontend' })] })
    await loadHostApps()
    apiGet.mockClear()

    const res = await ensureHostAppRunning('demo')

    expect(apiGet).not.toHaveBeenCalled()
    expect(apiPost).not.toHaveBeenCalled()
    expect(res.runtime).toBeNull()
  })
})
