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
  beforeEach(() => {
    startMock.mockReset()
    // 默认"起来了又停了"：不写默认值的话自动启动会拿到 undefined 直接抛错。
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'stopped' }, error: null })
  })

  it('打开页签就自动启动，不用再点第二次', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    expect(startMock).toHaveBeenCalledWith('demo')
    expect(wrapper.emitted('runtime-changed')).toHaveLength(1)
    wrapper.unmount()
  })

  it('启动过程中显示骨架占位和"正在启动"，不给按钮', async () => {
    // 挂在 half-open 的 promise 上：这就是用户看到的那几秒。
    startMock.mockReturnValue(new Promise(() => {}))
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(wrapper.text()).toContain('hostApps.starting')
    expect(wrapper.find('iframe').exists()).toBe(false)
    // 占位是骨架（有扫光），不是一个转圈：转圈只说"在等"，说不出"要来一块内容"。
    expect(wrapper.find('.host-app-tile.skeleton-block').exists()).toBe(true)
    expect(wrapper.find('.fbtn').exists()).toBe(false)
    wrapper.unmount()
  })

  it('服务端说它已经在起时，也显示占位而不是"没有在运行 + 启动按钮"', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'starting' }, error: null })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'starting' } })
    await flush()

    expect(wrapper.text()).toContain('hostApps.starting')
    expect(wrapper.find('.host-app-tile').exists()).toBe(true)
    expect(wrapper.find('.fbtn').exists()).toBe(false)
    wrapper.unmount()
  })

  it('自动启动失败：写清原因、给回按钮，且不自己重试', async () => {
    startMock.mockResolvedValue({
      runtime: { appId: 'demo', state: 'failed', lastError: 'port 30001 busy' },
      error: null,
    })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('port 30001 busy')
    expect(wrapper.find('.fbtn').exists()).toBe(true)
    // 失败也要让外层重拉清单：左栏的状态点是服务端那份说了算。
    expect(wrapper.emitted('runtime-changed')).toHaveLength(1)
    wrapper.unmount()
  })

  it('请求直接失败（runtime 为 null）时把错误原文显示出来', async () => {
    startMock.mockResolvedValue({ runtime: null, error: 'network down' })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(wrapper.text()).toContain('network down')
    expect(wrapper.find('.fbtn').exists()).toBe(true)
    wrapper.unmount()
  })

  it('页签不是当前页时不动手，切回来才启动', async () => {
    const wrapper = mount(HostAppFrame, {
      props: {
        app: {
          id: 'demo', name: 'Demo', kind: 'hosted',
          runtime: { appId: 'demo', state: 'stopped' },
          capabilities: [],
        } as never,
        active: false,
      },
      global: { plugins: [i18n] },
    })
    await flush()
    expect(startMock).not.toHaveBeenCalled()

    await wrapper.setProps({ active: true })
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('切走再回来算新的一次打开，会再自动试一次', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    expect(startMock).toHaveBeenCalledTimes(1)

    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flush()

    expect(startMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('没在跑时是一个正经空状态：图标 + 标题 + 横幅 + 主按钮', async () => {
    const wrapper = mountFrame({
      runtime: { appId: 'demo', state: 'stopped', lastError: 'port 30001 busy' },
    })
    await flush()

    expect(wrapper.find('iframe').exists()).toBe(false)
    // 全站空状态只有一种形状，容器类由共享组件提供。
    expect(wrapper.find('.empty-state').exists()).toBe(true)
    expect(wrapper.find('.empty-state__icon').exists()).toBe(true)
    expect(wrapper.text()).toContain('hostApps.startTitle')
    expect(wrapper.text()).toContain('hostApps.start')
    // 空状态里的动作是共享药丸，不是自造按钮。
    expect(wrapper.find('.empty-state__action .fbtn').exists()).toBe(true)
    wrapper.unmount()
  })

  it('起不来的原因是一条警告横幅：图标 + 标题 + 正文，不是一行红字', async () => {
    const wrapper = mountFrame({
      runtime: { appId: 'demo', state: 'stopped', lastError: 'port 30001 busy' },
    })
    await flush()

    const alert = wrapper.find('.warning-banner')
    expect(alert.exists()).toBe(true)
    // 读屏用户要能被通知到：横幅是 alert，正文是它的文本。
    expect(alert.attributes('role')).toBe('alert')
    expect(alert.text()).toContain('hostApps.startFailed')
    expect(alert.text()).toContain('port 30001 busy')
    // 图标在横幅里（lucide 渲染成 svg），且对读屏隐藏——信息在文字里。
    expect(alert.find('svg').exists()).toBe(true)
    wrapper.unmount()
  })

  it('没失败时不显示横幅，只有一句"还没启动"', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(wrapper.find('.warning-banner').exists()).toBe(false)
    // 测试用的语言包里 notRunning 就是「没启动」，直接读译文更贴近用户看到的东西。
    expect(wrapper.text()).toContain('没启动')
    wrapper.unmount()
  })

  it('应用自带图标时用图标图片，没有就用默认字形', async () => {
    const withIcon = mountFrame({
      icon: 'data:image/svg+xml;base64,AAAA',
      runtime: { appId: 'demo', state: 'stopped' },
    })
    await flush()
    expect(withIcon.find('img.empty-state__icon').attributes('src')).toContain('data:image/svg+xml')
    withIcon.unmount()

    const withoutIcon = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    expect(withoutIcon.find('img.empty-state__icon').exists()).toBe(false)
    expect(withoutIcon.find('svg.empty-state__icon').exists()).toBe(true)
    withoutIcon.unmount()
  })

  it('启动成功后重建 iframe 并通知外部', async () => {
    // 组件读的是**服务端返回的运行态**，不是本地那份还是 stopped 的副本：服务端
    // 已经起来了，页面就必须换成 iframe，否则用户看着"启动"按钮永远在那。
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped', lastError: '' } })
    await flush()
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })

    await wrapper.find('.fbtn').trigger('click')
    await flush()

    expect(wrapper.emitted('runtime-changed')).toHaveLength(2)
    // 重建之后 App.vue 会用新清单重挂这个组件；本次渲染里 props 还是旧的，所以
    // iframe 不一定在这一帧出现——这里钉的是"确实走了重建那条路"。
    expect(wrapper.find('iframe').exists()).toBe(false)
    wrapper.unmount()
  })

  it('启动没起来时不重建 iframe，按钮恢复可用', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'failed' }, error: null })

    await wrapper.find('.fbtn').trigger('click')
    await flush()

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('.fbtn').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('启动返回 null（请求失败）时也不崩', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    startMock.mockResolvedValue({ runtime: null, error: 'boom' })

    await wrapper.find('.fbtn').trigger('click')
    await flush()

    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.find('.fbtn').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('HostAppFrame 页面加载占位', () => {
  it('页面加载完之前盖一块骨架，load 之后撤掉', async () => {
    const wrapper = mountFrame({})
    // iframe 必须已经在 DOM 里（不在就不会开始加载），占位是叠在它上面的。
    expect(wrapper.find('iframe').exists()).toBe(true)
    expect(wrapper.find('.host-app-wait-cover').exists()).toBe(true)
    expect(wrapper.find('.host-app-tile.skeleton-block').exists()).toBe(true)
    expect(wrapper.text()).toContain('common.loading')

    await wrapper.find('iframe').trigger('load')

    expect(wrapper.find('.host-app-wait').exists()).toBe(false)
    wrapper.unmount()
  })

  it('占位只盖内容区，不盖头部', async () => {
    // 加载那几秒里用户仍然要看得见自己打开的是哪个应用。占位是
    // `position: absolute; inset: 0`，所以它必须挂在内层的内容容器里，
    // 不能和头部平级。
    const wrapper = mountFrame({})

    const cover = wrapper.find('.host-app-wait-cover')
    expect(cover.exists()).toBe(true)
    expect(cover.element.parentElement?.className).toContain('host-app-body')
    expect(wrapper.find('.host-app-header').exists()).toBe(true)
    wrapper.unmount()
  })

  it('没在跑的时候不显示加载占位（那是启动占位，文案不同）', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()

    expect(wrapper.find('.host-app-wait-cover').exists()).toBe(false)
    wrapper.unmount()
  })

  it('占位里用应用自己的图标，没有才退回默认字形', async () => {
    // 有自定义图标的应用，等的时候看见的应该是它自己的图标——用户认的是那个
    // 图形，换成通用方块等于把"哪个应用在起"这件事抹掉。
    const withIcon = mountFrame({ icon: 'data:image/svg+xml;base64,BBBB' })
    expect(withIcon.find('.host-app-tile img.host-app-tile-icon').attributes('src'))
      .toContain('data:image/svg+xml')
    withIcon.unmount()

    const withoutIcon = mountFrame({})
    expect(withoutIcon.find('.host-app-tile img').exists()).toBe(false)
    expect(withoutIcon.find('.host-app-tile svg').exists()).toBe(true)
    withoutIcon.unmount()
  })
})

describe('HostAppFrame 面板头部', () => {
  it('走的是标准面板头部：`.list-header` 那一行 + 应用名', async () => {
    // 高度、左右内边距、底色、分隔线由全局规则按 `.list-header` 给，宽屏下也
    // 自动给窗口控制让出右边。自己另起一个类名就等于跳出那套几何。
    const wrapper = mountFrame({ name: '待办' })
    const header = wrapper.find('.host-app-header')

    expect(header.exists()).toBe(true)
    expect(header.classes()).toContain('list-header')
    expect(header.text()).toContain('待办')
    wrapper.unmount()
  })

  it('左边是应用自己的图标，没有才用默认字形', async () => {
    const withIcon = mountFrame({ icon: 'data:image/svg+xml;base64,CCCC' })
    expect(withIcon.find('.host-app-heading img').attributes('src')).toContain('data:image/svg+xml')
    expect(withIcon.find('.host-app-heading .panel-header-icon').exists()).toBe(false)
    withIcon.unmount()

    const withoutIcon = mountFrame({})
    expect(withoutIcon.find('.host-app-heading img').exists()).toBe(false)
    // 每个面板头部都自己拥有领头字形，且共用 `.panel-header-icon` 的几何。
    expect(withoutIcon.find('.host-app-heading .panel-header-icon').exists()).toBe(true)
    withoutIcon.unmount()
  })

  it('名字再长也只截断，不会把窗口控制顶出去', async () => {
    // `title` 给全名，省略号之外还有一条路能看到完整名称。
    const wrapper = mountFrame({ name: '一个名字特别特别长的应用'.repeat(4) })
    const name = wrapper.find('.host-app-heading-name')

    expect(name.attributes('title')).toBe('一个名字特别特别长的应用'.repeat(4))
    wrapper.unmount()
  })

  it('三种状态都留着头部：加载中、起不来、清单坏了', async () => {
    // 头部回答"我现在在哪个应用里"，这个答案不随内容状态变化。
    const loading = mountFrame({ name: '待办' })
    expect(loading.find('.host-app-header').text()).toContain('待办')
    loading.unmount()

    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'failed' }, error: null })
    const failed = mountFrame({ name: '待办', runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    expect(failed.find('.host-app-header').exists()).toBe(true)
    failed.unmount()

    const broken = mountFrame({ name: '待办', broken: 'manifest.json: id 与目录名不一致', kind: '' })
    expect(broken.find('.host-app-header').text()).toContain('待办')
    broken.unmount()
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
