import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (id: string) => `/api/apps/${id}/ui/`,
  isHostAppOpenable: () => true,
  startHostApp: vi.fn(),
}))

import HostAppFrame from '../HostAppFrame.vue'

/**
 * 两件"看起来有、实际没有"的事：
 *
 *   1. 坏应用在左栏有点，点进去必须看到"坏在哪"——不能给一张 404 页面，更不能
 *      什么都没有。
 *   2. 应用调完 `chat.inject` 后要把文字交给父文档（沙箱里够不到聊天区），
 *      父文档必须认这一条消息，且只认自己那个 iframe 发来的。
 */
function mountFrame(app: Record<string, unknown>) {
  const i18n = createI18n({
    legacy: false,
    locale: 'zh',
    missing: (_l: string, key: string) => key,
    messages: { zh: { hostApps: { broken: '装得不对' } } },
  })
  return mount(HostAppFrame, {
    props: {
      app: {
        id: 'demo', name: 'Demo', kind: 'hosted',
        runtime: { appId: 'demo', state: 'running' },
        capabilities: [],
        ...app,
      } as never,
      active: true,
    },
    global: { plugins: [i18n] },
  })
}

describe('HostAppFrame 坏应用', () => {
  it('显示坏在哪，而不是渲染一个打不开的 iframe', () => {
    const wrapper = mountFrame({ broken: 'manifest.json: id 与目录名不一致', kind: '' })

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.text()).toContain('manifest.json: id 与目录名不一致')
  })
})

describe('HostAppFrame chat.inject', () => {
  it('把 iframe 推来的文字转交出去', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'injectChat', text: '放进输入框的话' },
      source: win,
    }))

    expect(wrapper.emitted('inject-chat')?.[0]).toEqual(['放进输入框的话'])
  })

  it('不认别的窗口发来的同格式消息', () => {
    const wrapper = mountFrame({})
    const other = document.createElement('iframe')
    document.body.appendChild(other)

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'injectChat', text: '伪造的' },
      source: other.contentWindow,
    }))

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
    other.remove()
  })

  it('不认别的消息类型', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'somethingElse', text: 'x' },
      source: win,
    }))

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
  })
})
