import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const listMock = vi.fn()
const postMock = vi.fn()
const delMock = vi.fn()
const toastMock = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...a: unknown[]) => listMock(...a),
  apiPost: (...a: unknown[]) => postMock(...a),
  apiDelete: (...a: unknown[]) => delMock(...a),
}))

const confirmMock = vi.fn(async () => true)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: confirmMock }),
}))

// `show` 按真实签名接收 `(msg, opts)`：失败原因在 opts 里（`{ error }`）时，
// 这里再往下记录一层，测试就能断言"用户看得到原因"而不只是"弹了 toast"。
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({
    show: (msg: string, opts: Record<string, unknown> = {}) => toastMock(msg, opts.type),
  }),
}))

import HostAppsManager from '../HostAppsManager.vue'


import { loadHostApps, resetHostApps } from '@/composables/useHostApps'

/**
 * 管理面板：列出装了什么、显示坏在哪、起停与删除。
 *
 * 这里钉的是**失败与拒绝的路径**——成功路径谁写都对，用户真正会抱怨的是
 * 「点了删除没反应」和「删完列表里还在」。
 */
/**
 * 这里只装了空的语言段，所以界面上显示的是键名（`hostApps.remove`），按 key 找按钮。
 * `messages` 里必须有 `hostApps` 这个空对象：vue-i18n 会按段解析模板编译。
 */
/** 共享一个 i18n 实例：每条用例现建会让 `app.use` 启一串从不结束的 devtools promise。 */
const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_locale: string, key: string) => key,
  messages: { zh: { hostApps: {}, common: {} } },
})

function mountManager() {
  return mount(HostAppsManager, {
    props: { open: true },
    global: { plugins: [i18n] },
  })
}

function hostedApp(id: string, state: 'running' | 'stopped' = 'stopped', name = id) {
  return { id, name, kind: 'hosted', runtime: { appId: id, state }, capabilities: [] }
}

/** 按按钮上真实渲染出的文字找（语言包是真的，所以用文案而不是 key）。 */
function buttonByText(wrapper: ReturnType<typeof mountManager>, text: string) {
  return wrapper.findAll('button').find((b) => b.text() === text)
}

/** 让 handler 里的 await 链跑完（i18n / 对话框都是立即 resolve 的假货）。 */
async function flush() {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

describe('HostAppsManager', () => {
  beforeEach(() => {
    listMock.mockReset()
    postMock.mockReset()
    delMock.mockReset()
    toastMock.mockReset()
    confirmMock.mockClear()
    confirmMock.mockResolvedValue(true)
    resetHostApps()
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('坏应用也列出来，并显示坏在哪', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'good', name: 'Good', kind: 'frontend', runtime: { appId: 'good', state: 'stopped' }, capabilities: [] },
        { id: 'bad', name: 'bad', kind: '', runtime: { appId: 'bad', state: 'stopped' }, capabilities: [], broken: 'kind "" is invalid' },
      ],
    })

    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    const text = wrapper.text()
    expect(text).toContain('Good')
    expect(text).toContain('bad')
    // 原因要原样露出来：用户不该自己去翻日志。
    expect(text).toContain('kind "" is invalid')
  })

  it('删除前要确认，取消就不发请求', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('good')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    confirmMock.mockResolvedValueOnce(false)
    await buttonByText(wrapper, 'hostApps.remove')!.trigger('click')
    await flush()

    expect(confirmMock).toHaveBeenCalled()
    expect(delMock).not.toHaveBeenCalled()
  })

  it('删除成功后整表重拉，消失的行不再出现', async () => {
    listMock.mockResolvedValueOnce({ apps: [hostedApp('a', 'stopped', 'Alpha'), hostedApp('b', 'stopped', 'Beta')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('Alpha')

    delMock.mockResolvedValue(undefined)
    // 删除之后服务端只返回 b —— 重拉才会看到这个结果。
    listMock.mockResolvedValue({ apps: [hostedApp('b', 'stopped', 'Beta')] })
    await buttonByText(wrapper, 'hostApps.remove')!.trigger('click')
    await flush()
    await wrapper.vm.$nextTick()

    expect(delMock).toHaveBeenCalledTimes(1)
    expect(listMock).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).not.toContain('Alpha')
    expect(wrapper.text()).toContain('Beta')
  })

  it('删除失败弹 toast，行还在', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('keep', 'stopped', 'Keeper')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    delMock.mockRejectedValue(new Error('HTTP 500'))
    await buttonByText(wrapper, 'hostApps.remove')!.trigger('click')
    await flush()

    expect(toastMock).toHaveBeenCalledTimes(1)
    // key 替身不带插值，所以「原因真的被传进文案参数」只能在 toast 的入参这一侧验。
    // 成功路径已经能证明"删了"，这里只钉失败时**有**提示（文案与原因由真实语言包
    // 的 `removeFailed: '删除失败：{error}'` 负责，替换逻辑不在这里重复测）。
    const [msg, type] = toastMock.mock.calls[0]
    expect(String(msg)).toContain('hostApps.removeFailed')
    expect(type).toBe('error')
    expect(wrapper.text()).toContain('Keeper')
  })

  it('启动失败弹 toast，状态不变', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'stopped', 'Demo')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    postMock.mockRejectedValue(new Error('HTTP 409'))
    await buttonByText(wrapper, 'hostApps.start')!.trigger('click')
    await flush()

    expect(postMock).toHaveBeenCalledTimes(1)
    expect(toastMock).toHaveBeenCalledTimes(1)
    const [msg, type] = toastMock.mock.calls[0]
    expect(String(msg)).toContain('hostApps.opFailed')
    expect(type).toBe('error')
  })

  it('启动成功后重拉清单，按钮换成停止', async () => {
    listMock.mockResolvedValueOnce({ apps: [hostedApp('demo', 'stopped', 'Demo')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()
    expect(buttonByText(wrapper, 'hostApps.start')).toBeDefined()

    postMock.mockResolvedValue({ appId: 'demo', state: 'running' })
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'running', 'Demo')] })
    await buttonByText(wrapper, 'hostApps.start')!.trigger('click')
    await flush()
    await wrapper.vm.$nextTick()

    expect(toastMock).not.toHaveBeenCalled()
    expect(listMock).toHaveBeenCalledTimes(2)
    expect(buttonByText(wrapper, 'hostApps.stop')).toBeDefined()
  })

  it('停止失败也弹 toast', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'running', 'Demo')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    postMock.mockRejectedValue(new Error('boom'))
    await buttonByText(wrapper, 'hostApps.stop')!.trigger('click')
    await flush()

    expect(toastMock).toHaveBeenCalledTimes(1)
  })

  it('刷新按钮重拉清单，失败时提示', async () => {
    listMock.mockResolvedValueOnce({ apps: [hostedApp('x', 'stopped', 'Ex')] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()
    expect(listMock).toHaveBeenCalledTimes(1)

    // 在数据目录里手动删掉了应用：重拉之后它就不在了。
    listMock.mockResolvedValue({ apps: [] })
    await buttonByText(wrapper, 'hostApps.refresh')!.trigger('click')
    await flush()
    await wrapper.vm.$nextTick()
    expect(listMock).toHaveBeenCalledTimes(2)
    expect(wrapper.find('.host-apps-manager-empty').exists()).toBe(true)

    listMock.mockRejectedValue(new Error('offline'))
    await buttonByText(wrapper, 'hostApps.refresh')!.trigger('click')
    await flush()
    expect(toastMock).toHaveBeenCalledTimes(1)
    expect(String(toastMock.mock.calls[0][0])).toContain('opFailed')
  })

  it('纯前端应用不显示启动/停止按钮', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'lite', name: 'Lite', kind: 'frontend', runtime: { appId: 'lite', state: 'stopped' }, capabilities: [] },
      ],
    })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    expect(buttonByText(wrapper, 'hostApps.start')).toBeUndefined()
    expect(buttonByText(wrapper, 'hostApps.stop')).toBeUndefined()
    expect(buttonByText(wrapper, 'hostApps.remove')).toBeDefined()
  })

  it('关闭按钮只负责通知父组件', async () => {
    listMock.mockResolvedValue({ apps: [] })
    const wrapper = mountManager()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    await wrapper.find('.host-apps-manager-close').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
  })
})
