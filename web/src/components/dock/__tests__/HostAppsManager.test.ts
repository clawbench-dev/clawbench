import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const listMock = vi.fn()
const postMock = vi.fn()
const delMock = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...a: unknown[]) => listMock(...a),
  apiPost: (...a: unknown[]) => postMock(...a),
  apiDelete: (...a: unknown[]) => delMock(...a),
}))

const confirmMock = vi.fn(async () => true)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: confirmMock }),
}))

import HostAppsManager from '../HostAppsManager.vue'
import { resetHostAppsForTest } from '@/composables/useHostApps'

/**
 * 管理面板只做三件事：列出装了什么、显示坏在哪、能删。
 * "安装"没有按钮——装应用是往数据目录放一个目录，给一个按不动的按钮比不给更糟。
 */
function mountManager() {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    missing: (_locale: string, key: string) => key,
    messages: { zh: { hostApps: {}, common: {} } },
  })
  return mount(HostAppsManager, {
    props: { open: true },
    global: { plugins: [i18n] },
  })
}

describe('HostAppsManager', () => {
  beforeEach(() => {
    listMock.mockReset()
    postMock.mockReset()
    delMock.mockReset()
    confirmMock.mockClear()
    resetHostAppsForTest()
  })

  it('坏应用也列出来，并显示坏在哪', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'good', name: 'Good', kind: 'frontend', runtime: { appId: 'good', state: 'stopped' }, capabilities: [] },
        { id: 'bad', name: 'bad', kind: '', runtime: { appId: 'bad', state: 'stopped' }, capabilities: [], broken: 'kind "" is invalid' },
      ],
    })

    const wrapper = mountManager()
    const { loadHostApps } = await import('@/composables/useHostApps')
    await loadHostApps()
    await wrapper.vm.$nextTick()

    const text = wrapper.text()
    expect(text).toContain('Good')
    expect(text).toContain('bad')
    // 原因要原样露出来：用户不该自己去翻日志。
    expect(text).toContain('kind "" is invalid')
  })

  it('删除前要确认，取消就不发请求', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'good', name: 'Good', kind: 'frontend', runtime: { appId: 'good', state: 'stopped' }, capabilities: [] },
      ],
    })
    const wrapper = mountManager()
    const { loadHostApps } = await import('@/composables/useHostApps')
    await loadHostApps()
    await wrapper.vm.$nextTick()

    confirmMock.mockResolvedValueOnce(false)
    // i18n 在本测试里只有键名（没装语言包），所以按 key 找。
    const removeBtn = wrapper.findAll('button').find((b) => b.text().includes('hostApps.remove'))
    expect(removeBtn).toBeDefined()
    await removeBtn!.trigger('click')
    await new Promise((r) => setTimeout(r, 0))

    expect(confirmMock).toHaveBeenCalled()
    expect(delMock).not.toHaveBeenCalled()
  })

  it('纯前端应用不显示启动/停止按钮', async () => {
    listMock.mockResolvedValue({
      apps: [
        { id: 'lite', name: 'Lite', kind: 'frontend', runtime: { appId: 'lite', state: 'stopped' }, capabilities: [] },
      ],
    })
    const wrapper = mountManager()
    const { loadHostApps } = await import('@/composables/useHostApps')
    await loadHostApps()
    await wrapper.vm.$nextTick()

    const labels = wrapper.findAll('button').map((b) => b.text())
    expect(labels.some((l) => l.includes('hostApps.start'))).toBe(false)
    expect(labels.some((l) => l.includes('hostApps.stop'))).toBe(false)
    expect(labels.some((l) => l.includes('hostApps.remove'))).toBe(true)
  })
})
