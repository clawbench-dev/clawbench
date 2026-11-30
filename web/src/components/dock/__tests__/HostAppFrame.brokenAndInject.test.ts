import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const startMock = vi.fn()
vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string; kind: string }) => app.kind === 'frontend' ? `/api/apps/${app.id}/ui/` : `/api/apps/${app.id}/`,
  isHostAppOpenable: (app: { kind: string; runtime: { state: string } }) =>
    app.kind === 'frontend' || app.runtime.state === 'running',
  startHostApp: (...a: unknown[]) => startMock(...a),
}))

const attachMock = vi.fn(() => () => {})
vi.mock('@/utils/voiceBridge', () => ({
  attachVoiceBridge: (...a: unknown[]) => attachMock(...a),
}))

import HostAppFrame from '../HostAppFrame.vue'

/** 让 handler 里的 await 链与 Vue 的更新都跑完。 */
async function flush() {
  await new Promise((r) => setTimeout(r, 0))
}

/**
 * 容器的三种形态与两条消息通道：
 *
 *   1. 坏应用在左栏有点，点进去必须看到"坏在哪"——不能给一张 404 页面，更不能
 *      什么都没有；
 *   2. 带后台但没启动：先给按钮，别让用户撞上转发层的 409；
 *   3. 应用调完 `chat.inject` 后要把文字交给父文档，父文档必须认，且只认自己
 *      那个 iframe 发来的。
 */
/** 共享一个 i18n 实例：每条用例现建会让 `app.use` 启一串从不结束的 devtools promise。 */
const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missing: (_l: string, key: string) => key,
  messages: { zh: { hostApps: { broken: '装得不对', notRunning: '没启动' } } },
})

function mountFrame(app: Record<string, unknown>) {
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

describe('HostAppFrame 未启动', () => {
  beforeEach(() => startMock.mockReset())

  it('先给启动按钮，失败原因一起显示', () => {
    const wrapper = mountFrame({
      runtime: { appId: 'demo', state: 'stopped', lastError: 'port 30001 busy' },
    })

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.text()).toContain('hostApps.start')
    expect(wrapper.text()).toContain('port 30001 busy')
  })

  it('启动成功后重建 iframe 并通知外部', async () => {
    // 组件读的是**服务端返回的运行态**，不是本地那份还是 stopped 的副本：服务端
    // 已经起来了，页面就必须换成 iframe，否则用户看着"启动"按钮永远在那。
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped', lastError: '' } })
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })

    await wrapper.find('.host-app-btn').trigger('click')
    await flush()

    expect(startMock).toHaveBeenCalledWith('demo')
    expect(wrapper.emitted('runtime-changed')).toHaveLength(1)
    // 重建之后 App.vue 会用新清单重挂这个组件；本次渲染里 props 还是旧的，所以
    // iframe 不一定在这一帧出现——这里钉的是"确实走了重建那条路"。
    expect(wrapper.find('iframe').exists()).toBe(false)
  })

  it('启动没起来时不重建 iframe，按钮恢复可用', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'failed' }, error: null })

    await wrapper.find('.host-app-btn').trigger('click')
    await flush()

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.emitted('runtime-changed')).toBeUndefined()
    expect(wrapper.find('.host-app-btn').attributes('disabled')).toBeUndefined()
  })

  it('启动返回 null（请求失败）时也不崩', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    startMock.mockResolvedValue({ runtime: null, error: 'boom' })

    await wrapper.find('.host-app-btn').trigger('click')
    await flush()

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('.host-app-btn').attributes('disabled')).toBeUndefined()
  })
})

describe('HostAppFrame 语音桥', () => {
  beforeEach(() => attachMock.mockClear())

  it('iframe 加载后挂桥，重建时先卸旧的', async () => {
    const wrapper = mountFrame({})
    const detach = vi.fn()
    attachMock.mockReturnValue(detach)

    await wrapper.find('iframe').trigger('load')
    expect(attachMock).toHaveBeenCalledTimes(1)
    expect(detach).not.toHaveBeenCalled()

    // 再加载一次（重新打开面板 / 重试）：旧桥必须先卸掉，否则监听越积越多。
    await wrapper.find('iframe').trigger('load')
    expect(detach).toHaveBeenCalledTimes(1)
    expect(attachMock).toHaveBeenCalledTimes(2)

    wrapper.unmount()
    expect(detach).toHaveBeenCalledTimes(2)
  })

  it('expanded reload 换 key 时重新挂桥', async () => {
    const wrapper = mountFrame({})
    await wrapper.find('iframe').trigger('load')
    expect(attachMock).toHaveBeenCalledTimes(1)

    ;(wrapper.vm as unknown as { reload: () => void }).reload()
    await wrapper.vm.$nextTick()
    await wrapper.find('iframe').trigger('load')
    expect(attachMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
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

    expect(wrapper.emitted('inject-chat')?.[0]).toEqual([{ text: '放进输入框的话', files: [] }])
    wrapper.unmount()
  })

  it('把附件路径一起转交出去（字符串与 {path} 两种形态都认）', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow

    window.dispatchEvent(new MessageEvent('message', {
      data: {
        __clawbenchHostApp: 'injectChat',
        text: '',
        files: [
          `.clawbench/uploads/${'a'.repeat(64)}.png`,
          { path: `.clawbench/uploads/${'b'.repeat(64)}.jpg` },
          '',
          7,
          // 不在上传目录 / 不是图片 / 不是平台分配的哈希名：纯前端注入不经过
          // 服务端，必须在这里挡掉。`image_1.png` 是用户粘贴上传的旧文件。
          'secret.png',
          '.clawbench/uploads/../../secret.png',
          '.clawbench/uploads/a.svg',
          '.clawbench/uploads/image_1.png',
        ],
      },
      source: win,
    }))

    expect(wrapper.emitted('inject-chat')?.[0]).toEqual([{
      text: '',
      files: [`.clawbench/uploads/${'a'.repeat(64)}.png`, `.clawbench/uploads/${'b'.repeat(64)}.jpg`],
    }])
    wrapper.unmount()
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
    wrapper.unmount()
  })

  it('不认别的消息类型', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'somethingElse', text: 'x' },
      source: win,
    }))

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
    wrapper.unmount()
  })

  it('畸形消息（null / 非字符串文本 / 空文本）都不转交', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow
    const send = (data: unknown) => window.dispatchEvent(
      new MessageEvent('message', { data, source: win }),
    )

    expect(() => {
      send(null)
      send('not an object')
      send({ __clawbenchHostApp: 'injectChat', text: 42 })
      send({ __clawbenchHostApp: 'injectChat', text: '' })
    }).not.toThrow()

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
    wrapper.unmount()
  })

  it('卸载后不再理会消息', () => {
    const wrapper = mountFrame({})
    const win = wrapper.find('iframe').element.contentWindow
    wrapper.unmount()

    window.dispatchEvent(new MessageEvent('message', {
      data: { __clawbenchHostApp: 'injectChat', text: 'late' },
      source: win,
    }))

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
  })
})
