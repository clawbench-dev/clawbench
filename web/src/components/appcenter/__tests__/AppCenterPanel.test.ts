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

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({
    show: (msg: string, opts: Record<string, unknown> = {}) => toastMock(msg, opts.type),
  }),
}))

import AppCenterPanel from '../AppCenterPanel.vue'
import { loadHostApps, resetHostApps } from '@/composables/useHostApps'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_l: string, key: string) => key,
  messages: { zh: { hostApps: {}, appCenter: {}, nav: {} } },
})

function mountPanel() {
  return mount(AppCenterPanel, { global: { plugins: [i18n] } })
}

function hostedApp(id: string, state: 'running' | 'stopped' = 'stopped', name = id) {
  return { id, name, kind: 'hosted', runtime: { appId: id, state }, capabilities: [] }
}

function buttonByText(wrapper: ReturnType<typeof mountPanel>, text: string) {
  return wrapper.findAll('button').find((b) => b.text() === text)
}

async function flush() {
  await Promise.resolve()
  await Promise.resolve()
  await Promise.resolve()
}

/**
 * 应用中心面板：装了什么、坏在哪、启停与删除、在左栏显示还是收起。
 *
 * 这里钉的是**失败与拒绝的路径**——成功路径谁写都对，用户真正会抱怨的是
 * 「点了删除没反应」和「删完列表里还在」。
 */
describe('AppCenterPanel', () => {
  beforeEach(() => {
    listMock.mockReset()
    postMock.mockReset()
    delMock.mockReset()
    toastMock.mockReset()
    confirmMock.mockClear()
    confirmMock.mockResolvedValue(true)
    localStorage.removeItem('clawbench-hostapps-hidden')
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
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('Good')
    expect(wrapper.text()).toContain('kind "" is invalid')
  })

  it('空列表给安装说明，而不是一片空白', async () => {
    listMock.mockResolvedValue({ apps: [] })
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    expect(wrapper.text()).toContain('hostApps.manageEmpty')
    expect(wrapper.text()).toContain('hostApps.manageEmptyHint')
  })

  it('删除前要确认，取消就不发请求', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('good')] })
    const wrapper = mountPanel()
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
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('Alpha')

    delMock.mockResolvedValue(undefined)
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
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    delMock.mockRejectedValue(new Error('HTTP 500'))
    await buttonByText(wrapper, 'hostApps.remove')!.trigger('click')
    await flush()

    expect(toastMock).toHaveBeenCalledTimes(1)
    const [msg, type] = toastMock.mock.calls[0]
    expect(String(msg)).toContain('hostApps.removeFailed')
    expect(type).toBe('error')
    expect(wrapper.text()).toContain('Keeper')
  })

  it('启动失败弹 toast，状态不变', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'stopped', 'Demo')] })
    const wrapper = mountPanel()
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
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()
    expect(buttonByText(wrapper, 'hostApps.start')).toBeDefined()

    postMock.mockResolvedValue({ appId: 'demo', state: 'running' })
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'running', 'Demo')] })
    await buttonByText(wrapper, 'hostApps.start')!.trigger('click')
    await flush()
    await wrapper.vm.$nextTick()

    expect(toastMock).not.toHaveBeenCalled()
    expect(buttonByText(wrapper, 'hostApps.stop')).toBeDefined()
  })

  it('在左栏隐藏/显示会写进本机偏好', async () => {
    listMock.mockResolvedValue({ apps: [hostedApp('demo', 'stopped', 'Demo')] })
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    await buttonByText(wrapper, 'appCenter.hideInDock')!.trigger('click')
    await wrapper.vm.$nextTick()
    expect(JSON.parse(localStorage.getItem('clawbench-hostapps-hidden') || '[]')).toEqual(['demo'])
    expect(buttonByText(wrapper, 'appCenter.showInDock')).toBeDefined()

    await buttonByText(wrapper, 'appCenter.showInDock')!.trigger('click')
    await wrapper.vm.$nextTick()
    expect(JSON.parse(localStorage.getItem('clawbench-hostapps-hidden') || '[]')).toEqual([])
  })

  it('纯前端应用不显示启动/停止按钮', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'lite', name: 'Lite', kind: 'frontend', runtime: { appId: 'lite', state: 'stopped' }, capabilities: [] },
      ],
    })
    const wrapper = mountPanel()
    await loadHostApps()
    await wrapper.vm.$nextTick()

    expect(buttonByText(wrapper, 'hostApps.start')).toBeUndefined()
    expect(buttonByText(wrapper, 'hostApps.stop')).toBeUndefined()
    expect(buttonByText(wrapper, 'hostApps.remove')).toBeDefined()
  })
})
