import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const startMock = vi.fn()
const loadMock = vi.fn(async () => {})
vi.mock('@/composables/useHostApps', () => ({
  hostAppURL: (app: { id: string; kind: string }) => app.kind === 'frontend' ? `/api/apps/${app.id}/ui/` : `/api/apps/${app.id}/`,
  isHostAppOpenable: (app: { kind: string; runtime: { state: string } }) =>
    app.kind === 'frontend' || app.runtime.state === 'running',
  startHostApp: (...a: unknown[]) => startMock(...a),
  loadHostApps: (...a: unknown[]) => loadMock(...a),
}))

import HostAppFrame from '../HostAppFrame.vue'

/** 让 handler 里的 await 链与 Vue 的更新都跑完。 */
async function flush() {
  await new Promise<void>((r) => { let n = 0; const step = () => (++n >= 30 ? r() : queueMicrotask(step)); queueMicrotask(step) })
}

/**
 * 容器的几种形态与聊天注入：
 *
 *   1. 坏应用在左栏有点，点进去必须看到"坏在哪"——不能给一张 404 页面，更不能
 *      什么都没有；
 *   2. 带后台但没启动：先给按钮，别让用户撞上转发层的 409；
 *   3. 应用调完 `chat.inject` 后要把文字交给宿主（同页之后经
 *      `window.__clawbenchHostApp`，不再经 postMessage）；
 *   4. 页面挂载失败要有提示，不能整块白掉。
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

beforeEach(() => {
  // 页面现在由平台发、组件用 fetch 取回再注入。测试里给一个固定页面，
  // 让"取页面"这一步不成为噪音。
  vi.stubGlobal('fetch', vi.fn(async () => new Response('<p>app</p>', { status: 200 })))
  startMock.mockReset()
  loadMock.mockClear()
})

/** 取当前挂载的应用页面那份 window 替身里的宿主接口。 */
function hostBridge(id = 'demo'): Record<string, (...args: unknown[]) => unknown> {
  const scopes = (window as unknown as {
    __clawbenchScopes?: Record<string, { window: Record<string, unknown> }>
  }).__clawbenchScopes
  return (scopes?.[id]?.window?.__clawbenchHostApp ?? {}) as Record<string, (...args: unknown[]) => unknown>
}

describe('HostAppFrame 坏应用', () => {
  it('显示坏在哪，而不是渲染一个打不开的 iframe', () => {
    const wrapper = mountFrame({ broken: 'manifest.json: id 与目录名不一致', kind: '' })

    expect(wrapper.find('.host-app-page').exists()).toBe(false)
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
    expect(wrapper.find('.host-app-page').exists()).toBe(false)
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

    expect(wrapper.find('.host-app-page').exists()).toBe(false)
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
    expect(wrapper.find('.host-app-page').exists()).toBe(false)
    wrapper.unmount()
  })

  it('启动没起来时不重建 iframe，按钮恢复可用', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'failed' }, error: null })

    await wrapper.find('.fbtn').trigger('click')
    await flush()

    expect(wrapper.find('.host-app-page').exists()).toBe(false)
    expect(wrapper.find('.fbtn').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('启动返回 null（请求失败）时也不崩', async () => {
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'stopped' } })
    await flush()
    startMock.mockResolvedValue({ runtime: null, error: 'boom' })

    await wrapper.find('.fbtn').trigger('click')
    await flush()

    expect(wrapper.find('.host-app-page').exists()).toBe(false)
    expect(wrapper.find('.fbtn').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('HostAppFrame 页面加载占位', () => {
  it('页面挂载完之前盖一块骨架，挂载之后撤掉', async () => {
    const wrapper = mountFrame({})
    await flush()
    // 同页渲染之后不再有 iframe 的 load 事件，"加载完"等于页面被注入到容器里。
    expect(wrapper.find('.host-app-page').exists()).toBe(true)

    // 挂载完成后占位撤掉、页面内容出现。
    expect(wrapper.find('.host-app-wait').exists()).toBe(false)
    expect(wrapper.find('.host-app-page').text()).toContain('app')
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

describe('HostAppFrame chat.inject', () => {
  /**
   * 应用把文字与图片交给宿主、由宿主放进待发送区。
   *
   * 同页渲染之后不再经 postMessage：SDK 直接调**它自己那份** `window` 替身上的
   * `__clawbenchHostApp.injectChat`（见 `utils/appScope.ts`）。
   * 那条路径没有"窗口身份"可校验了，但**附件路径仍然要在这里挡一次**——应用不能
   * 把项目里的任意文件塞进待发送区（用户只看到"应用要发消息"，看不到夹带了什么）。
   */
  function hostBridge() {
    return (window as unknown as {
      __clawbenchScopes: Record<string, {
        window: { __clawbenchHostApp: { injectChat: (p: { text?: string; files?: unknown }) => void } }
      }>
    }).__clawbenchScopes.demo.window.__clawbenchHostApp
  }

  it('把文字转交出去', async () => {
    const wrapper = mountFrame({})
    await flush()
    hostBridge().injectChat({ text: '放进输入框的话' })

    expect(wrapper.emitted('inject-chat')?.[0]).toEqual([{ text: '放进输入框的话', files: [] }])
    wrapper.unmount()
  })

  it('把附件路径一起转交出去（字符串与 {path} 两种形态都认）', async () => {
    const wrapper = mountFrame({})
    await flush()
    hostBridge().injectChat({
      text: '',
      files: [
        `.clawbench/uploads/${'a'.repeat(64)}.png`,
        { path: `.clawbench/uploads/${'b'.repeat(64)}.jpg` },
        '',
        7,
        // 不在上传目录 / 不是图片 / 不是平台分配的哈希名：必须挡掉。
        // `image_1.png` 是用户自己粘贴上传的旧文件，同样不该被应用引用。
        'secret.png',
        '.clawbench/uploads/../../secret.png',
        '.clawbench/uploads/a.svg',
        '.clawbench/uploads/image_1.png',
      ],
    })

    expect(wrapper.emitted('inject-chat')?.[0]).toEqual([{
      text: '',
      files: [`.clawbench/uploads/${'a'.repeat(64)}.png`, `.clawbench/uploads/${'b'.repeat(64)}.jpg`],
    }])
    wrapper.unmount()
  })

  it('空文本且无附件时不转交（避免弹出一个空的待发送区）', async () => {
    const wrapper = mountFrame({})
    await flush()
    hostBridge().injectChat({ text: '   ' })
    hostBridge().injectChat({})
    hostBridge().injectChat({ text: '', files: [] })

    expect(wrapper.emitted('inject-chat')).toBeUndefined()
    wrapper.unmount()
  })

  it('形态不对的载荷不崩', async () => {
    const wrapper = mountFrame({})
    await flush()
    const bridge = hostBridge()
    expect(() => {
      bridge.injectChat({ text: undefined, files: 'not-an-array' as never })
      bridge.injectChat({ text: 123 as never, files: null as never })
    }).not.toThrow()
    wrapper.unmount()
  })
})

describe('HostAppFrame openFile', () => {
  /**
   * 应用请求「用平台查看器打开这个文件」。
   *
   * 容器只做一件事：把载荷收成"一个非空字符串路径"再往上交。能打开什么由
   * App.vue 决定（它持有项目、查看器与返回目标）——容器不该认识文件系统。
   */
  function hostBridge() {
    return (window as unknown as {
      __clawbenchScopes: Record<string, {
        window: { __clawbenchHostApp: { openFile: (p: { path?: unknown }) => void } }
      }>
    }).__clawbenchScopes.demo.window.__clawbenchHostApp
  }

  it('把路径原样转交出去', async () => {
    const wrapper = mountFrame({})
    await flush()
    hostBridge().openFile({ path: 'docs/方案 v2.docx' })

    // 不能 trim 或拼前缀：含空格的合法文件名会因此打不开。
    expect(wrapper.emitted('open-file')?.[0]).toEqual([{ path: 'docs/方案 v2.docx' }])
    wrapper.unmount()
  })

  it('空路径与非字符串不转交', async () => {
    const wrapper = mountFrame({})
    await flush()
    const bridge = hostBridge()
    expect(() => {
      bridge.openFile({})
      bridge.openFile({ path: '   ' })
      bridge.openFile({ path: 123 })
      bridge.openFile(null as never)
    }).not.toThrow()

    expect(wrapper.emitted('open-file')).toBeUndefined()
    wrapper.unmount()
  })
})

describe('HostAppFrame 页面挂不出来的兜底', () => {
  /**
   * 同页渲染之后，应用坏掉的表现是"这一块是空的"——没有报错、没有红字，用户
   * 只能猜。所以这条要测的是**屏幕上真的出现了提示**，而不是源码里有个变量名。
   *
   * 反例提醒：之前 `mountError` 赋值了但模板从没渲染它，一条 `toContain('mountError')`
   * 的字符串断言照样绿。那次教训就是这条用例存在的理由。
   */
  it('取页面失败时显示原因和重试按钮', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('nope', { status: 503 })))
    const wrapper = mountFrame({})
    await flush()

    // 不能是空白容器：用户得看到"打不开"和为什么。
    expect(wrapper.text()).toContain('hostApps.loadFailed')
    expect(wrapper.text()).toContain('HTTP 503')
    // 重试按钮要能点。
    const retry = wrapper.findAll('button').find((b) => b.text().includes('hostApps.retry'))
    expect(retry).toBeTruthy()
    wrapper.unmount()
  })

  it('重试会重新取一次页面', async () => {
    const fetchMock = vi
      .fn()
      .mockResolvedValueOnce(new Response('nope', { status: 500 }))
      .mockResolvedValueOnce(new Response('<p>ok now</p>', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountFrame({})
    await flush()
    expect(wrapper.text()).toContain('hostApps.loadFailed')

    const retry = wrapper.findAll('button').find((b) => b.text().includes('hostApps.retry'))
    await retry!.trigger('click')
    await flush()

    expect(fetchMock.mock.calls.length).toBeGreaterThanOrEqual(2)
    expect(wrapper.text()).not.toContain('hostApps.loadFailed')
    wrapper.unmount()
  })

  it('正常加载时不显示失败提示', async () => {
    const wrapper = mountFrame({})
    await flush()
    expect(wrapper.text()).not.toContain('hostApps.loadFailed')
    wrapper.unmount()
  })
})

/**
 * 应用跑起来之后自己抛的错。
 *
 * 同页渲染之后，应用脚本的未捕获错误会冒到 window 上，和主界面自己的错误混在
 * 一起。这里钉两件事：来自本应用的错误要看得见；主界面自己的错误不能被误报成
 * 应用的。
 */
describe('HostAppFrame 运行期错误', () => {
  it('应用脚本抛错时显示提示，页面仍然保留', async () => {
    const wrapper = mountFrame({})
    await flush()

    window.dispatchEvent(new ErrorEvent('error', {
      message: 'boom from app',
      filename: 'http://localhost/api/apps/demo/app.js',
    }))
    await flush()

    expect(wrapper.find('.host-app-runtime-error').exists()).toBe(true)
    expect(wrapper.text()).toContain('boom from app')
    // 运行期出错不该把应用整个换掉——它还在跑，只是某次操作失败了。
    expect(wrapper.find('.host-app-page').exists()).toBe(true)
    wrapper.unmount()
  })

  it('主界面自己的错误不会被算到应用头上', async () => {
    const wrapper = mountFrame({})
    await flush()

    window.dispatchEvent(new ErrorEvent('error', {
      message: 'unrelated failure',
      filename: 'http://localhost/assets/index-abc123.js',
    }))
    await flush()

    expect(wrapper.find('.host-app-runtime-error').exists()).toBe(false)
    wrapper.unmount()
  })

  it('重试会清掉运行期错误', async () => {
    const wrapper = mountFrame({})
    await flush()

    window.dispatchEvent(new ErrorEvent('error', {
      message: 'boom again',
      filename: 'http://localhost/api/apps/demo/app.js',
    }))
    await flush()
    expect(wrapper.find('.host-app-runtime-error').exists()).toBe(true)

    // 运行期错误时页面还在，错误页的重试按钮不在；用暴露的 reload 走同一条清空路径。
    ;(wrapper.vm as unknown as { reload: () => void }).reload()
    await flush()
    expect(wrapper.find('.host-app-runtime-error').exists()).toBe(false)
    wrapper.unmount()
  })
})

/**
 * 页面把 `<script>` 放在 `<head>` 里是很常见的写法（尤其 `<script defer>`）。
 * 注入时只搬 body 的脚本会让这类页面静默不工作——不报错，就是没反应。
 */
describe('HostAppFrame 脚本位置', () => {
  it('head 里的脚本会被搬进来，不是丢掉', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      '<html><head><script>window.__headScriptRan = true</script></head><body><p>app</p></body></html>',
      { status: 200 },
    )))

    const wrapper = mountFrame({})
    await flush()

    // jsdom 不执行注入的内联脚本，所以断言"节点被搬进来了"而不是"它跑过了"。
    // body 里没有脚本，这里能找到一个就说明 head 那个没被漏掉。
    const scripts = wrapper.findAll('.host-app-page script')
    expect(scripts.length).toBe(1)
    expect(scripts[0].text()).toContain('__headScriptRan')
    wrapper.unmount()
  })
})

/**
 * 应用样式不许漏到主界面。
 *
 * 同页渲染之后应用的 `<style>` 会进主界面的 head。待办样例就是因为写了
 * `body { ... }` / `:root { ... }`，把 ClawBench 的字体、颜色、背景全改了。
 * 这里钉的是平台那层兜底：无论应用怎么写，注入的规则都只能命中容器内部。
 */
describe('HostAppFrame 样式作用域', () => {
  it('应用里的 body / :root 规则不会落到主界面', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      '<html><head><style>body { background: rgb(1, 2, 3) } :root { --x: 1 } .btn { color: red }</style></head><body><button class="btn">app</button></body></html>',
      { status: 200 },
    )))

    const wrapper = mountFrame({})
    await flush()

    const injected = Array.from(document.head.querySelectorAll('style'))
      .map((s) => s.textContent ?? '')
      .join('\n')
    expect(injected).toContain('.host-app-page[data-host-app="demo"]')
    // 注入的文本里不能再有"裸"的 body / :root 选择器。
    expect(injected).not.toMatch(/(^|\n|\})\s*(body|html|:root)\s*\{/)
    // 主界面的 body 没有被改成应用的背景色。
    expect(document.body.style.backgroundColor).toBe('')

    wrapper.unmount()
  })
})

/**
 * 同页渲染下页面脚本与 SDK 原本都是全局的：两个应用同时挂在文档里，后挂的
 * `window.clawbench` 会盖掉前挂的。现在每个应用有一份自己的 `window` / `document`
 * 替身（`utils/appScope.ts`），所以两个应用能同时活着。
 *
 * 这里钉三件事：挂载时把 app id 告诉**它自己那份** window（SDK 从地址栏拿不到）；
 * 切走时页面留在原地不拆；卸载时把替身收掉。
 */
describe('HostAppFrame 同页挂载边界', () => {
  function scopeWindow(appId: string) {
    return (window as unknown as {
      __clawbenchScopes: Record<string, { window: Record<string, unknown> }>
    }).__clawbenchScopes[appId]?.window
  }

  it('挂载时把应用 id 写进它自己那份 window，不碰主界面的', async () => {
    const wrapper = mountFrame({})
    await flush()

    expect(scopeWindow('demo')?.__clawbenchAppId).toBe('demo')
    // 主界面的 window 上不该出现这个字段：两个应用会互相覆盖。
    expect((window as unknown as { __clawbenchAppId?: string }).__clawbenchAppId).toBeUndefined()
    wrapper.unmount()
  })

  it('切走时页面留在原地（不拆页面、不收回注入的样式）', async () => {
    const wrapper = mountFrame({})
    await flush()
    const before = wrapper.find('.host-app-page').element

    await wrapper.setProps({ active: false })
    await flush()

    // 切回来要看到原来那一份：容器还是同一个节点，页面没被重建。
    expect(wrapper.find('.host-app-page').exists()).toBe(true)
    expect(wrapper.find('.host-app-page').element).toBe(before)
    expect(scopeWindow('demo')?.__clawbenchAppId).toBe('demo')
    wrapper.unmount()
  })

  it('卸载时把替身收掉，注册表里不留这一条', async () => {
    const wrapper = mountFrame({})
    await flush()
    expect(scopeWindow('demo')).toBeTruthy()

    wrapper.unmount()

    expect(scopeWindow('demo')).toBeUndefined()
  })

  it('应用被停掉后容器卸载，替身也跟着收掉', async () => {
    // 停掉（闲置回收 / 手动停止）会让页面容器整个消失。那时候替身不能留在
    // 注册表里：它指向的容器已经不在文档里了，下一次挂载会换新的。
    const wrapper = mountFrame({})
    await flush()
    expect(scopeWindow('demo')).toBeTruthy()

    await wrapper.setProps({
      app: {
        id: 'demo', name: 'Demo', kind: 'hosted',
        runtime: { appId: 'demo', state: 'stopped' },
        capabilities: [],
      } as never,
    })
    await flush()

    expect(wrapper.find('.host-app-page').exists()).toBe(false)
    expect(scopeWindow('demo')).toBeUndefined()
    wrapper.unmount()
  })

  it('两个应用同时活着时各认各的 id 与宿主接口', async () => {
    const first = mountFrame({})
    await flush()
    const second = mount(HostAppFrame, {
      props: {
        app: {
          id: 'other', name: 'Other', kind: 'hosted',
          runtime: { appId: 'other', state: 'running' },
          capabilities: [],
        } as never,
        active: false,
      },
      global: { plugins: [i18n] },
    })
    await flush()

    expect(scopeWindow('demo')?.__clawbenchAppId).toBe('demo')
    expect(scopeWindow('other')?.__clawbenchAppId).toBe('other')
    // 两个应用的宿主接口是两个对象：一个应用报的"数据变了"只会算到它自己头上。
    expect(scopeWindow('demo')?.__clawbenchHostApp).not.toBe(scopeWindow('other')?.__clawbenchHostApp)

    first.unmount()
    second.unmount()
  })
})

/**
 * 页面会被反复挂载（重试、重建），脚本也要重新执行。顶层 `const` /
 * `let` 第二次执行会报"已声明"，整个脚本不跑（待办的数据空、主题没设就是这么
 * 来的）。平台把脚本包进函数作用域，重复执行才安全。
 */
describe('HostAppFrame 脚本重复执行', () => {
  it('注入的脚本包了函数作用域，并换上这个应用自己的 window / document', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      '<html><body><div class="app"></div><script>const x = 1</script></body></html>',
      { status: 200 },
    )))
    const wrapper = mountFrame({})
    await flush()

    const scripts = wrapper.findAll('.host-app-page script')
    expect(scripts.length).toBe(1)
    const text = scripts[0].text()
    expect(text).toContain('(function')
    expect(text).toContain('const x = 1')
    // 脚本拿到的 window / document 是它自己那份替身，按应用 id 找。
    expect(text).toContain('__clawbenchScopes')
    expect(text).toContain('"demo"')
    expect(text).toContain('__cbScope.document')
    wrapper.unmount()
  })

  it('模块脚本不包函数，改用同名常量遮蔽全局名字', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(
      '<html><body><div class="app"></div><script type="module">export const a = 1</script></body></html>',
      { status: 200 },
    )))
    const wrapper = mountFrame({})
    await flush()

    const scripts = wrapper.findAll('.host-app-page script')
    expect(scripts.length).toBe(1)
    const text = scripts[0].text()
    // 模块自带作用域，包函数会让 export 变成语法错误。
    expect(text).not.toContain('(function')
    expect(text).toContain('const window = __cbScope.window;')
    expect(text).toContain('const document = __cbScope.document;')
    expect(text).toContain('export const a = 1')
    wrapper.unmount()
  })
})

describe('HostAppFrame 被闲置回收后的恢复', () => {
  it('收到 app is not running 时自动拉起一次并重新挂载页面', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const fetchMock = vi.fn(async () => new Response('<p>app</p>', { status: 200 }))
    vi.stubGlobal('fetch', fetchMock)
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'running' } })
    await flush()
    expect(fetchMock).toHaveBeenCalledTimes(1)

    hostBridge().notRunning?.()
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    expect(startMock).toHaveBeenCalledWith('demo')
    // 拉起后换 key 重新挂载：页面从头取数，不再停在失败的那次请求上。
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(wrapper.emitted('runtime-changed')).toHaveLength(1)
    wrapper.unmount()
  })

  it('第二次还是 app is not running 就不再自动拉起，给出失败页和重试入口', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'running' } })
    await flush()

    hostBridge().notRunning?.()
    await flush()
    expect(startMock).toHaveBeenCalledTimes(1)

    // 重新挂载后替身换了新的，取新的宿主接口再触发一次。
    hostBridge().notRunning?.()
    await flush()
    expect(startMock).toHaveBeenCalledTimes(1)
    expect(wrapper.find('.empty-state').exists()).toBe(true)
    const retry = wrapper.find('.empty-state .fbtn')
    expect(retry.exists()).toBe(true)

    // 用户点重试：重新允许自动救援并拉起应用。
    await retry.trigger('click')
    await flush()
    expect(startMock).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('过了一段冷却时间后再次被回收，允许再自动拉起一次', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'running' } })
    await flush()

    const now = vi.spyOn(Date, 'now').mockReturnValue(1_000_000)
    hostBridge().notRunning?.()
    await flush()
    expect(startMock).toHaveBeenCalledTimes(1)

    now.mockReturnValue(1_000_000 + 31_000)
    hostBridge().notRunning?.()
    await flush()
    expect(startMock).toHaveBeenCalledTimes(2)
    now.mockRestore()
    wrapper.unmount()
  })

  it('启动失败时把原因摆在失败页上，不自己循环重试', async () => {
    startMock.mockResolvedValue({
      runtime: { appId: 'demo', state: 'failed', lastError: 'port busy' },
      error: null,
    })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'running' } })
    await flush()

    hostBridge().notRunning?.()
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('port busy')
    expect(wrapper.find('.empty-state .fbtn').exists()).toBe(true)
    wrapper.unmount()
  })

  it('切回页签时重拉清单，让回收后的 stopped 状态能被看见', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const wrapper = mount(HostAppFrame, {
      props: {
        app: {
          id: 'demo', name: 'Demo', kind: 'hosted',
          runtime: { appId: 'demo', state: 'running' },
          capabilities: [],
        } as never,
        active: false,
      },
      global: { plugins: [i18n] },
    })
    await flush()
    expect(loadMock).not.toHaveBeenCalled()

    await wrapper.setProps({ active: true })
    await flush()

    expect(loadMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('清单刷新后运行态变成 stopped 时自动拉起', async () => {
    startMock.mockResolvedValue({ runtime: { appId: 'demo', state: 'running' }, error: null })
    const wrapper = mountFrame({ runtime: { appId: 'demo', state: 'running' } })
    await flush()
    expect(startMock).not.toHaveBeenCalled()

    await wrapper.setProps({ app: {
      id: 'demo', name: 'Demo', kind: 'hosted',
      runtime: { appId: 'demo', state: 'stopped' },
      capabilities: [],
    } })
    await flush()

    expect(startMock).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
