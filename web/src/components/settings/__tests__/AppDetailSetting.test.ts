import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { ref } from 'vue'

/**
 * 应用详情页该回答的是四个问题：它是什么、在不在跑、怎么配的、日志里说了什么。
 * 这些答案在别处看不到——列表只有一行字，目录里的 manifest.json 用户得自己去翻。
 *
 * 请求全部 mock：这一页的价值在于"把服务端给的字段正确地摆出来"，不在于再测一遍
 * HTTP。
 */

const detailRef = ref<unknown>(null)
const logRef = ref<{ lines: string[]; error: string | null }>({ lines: [], error: null })

const loadHostAppDetail = vi.fn(async () => detailRef.value)
const loadHostAppLog = vi.fn(async () => logRef.value)
const startHostApp = vi.fn(async () => ({ runtime: { appId: 'a', state: 'running' }, error: null }))
const stopHostApp = vi.fn(async () => ({ runtime: { appId: 'a', state: 'stopped' }, error: null }))
const deleteHostApp = vi.fn(async () => ({ ok: true, error: null }))
const reload = vi.fn(async () => {})

// 列表里"有没有这个应用"决定了打不开时显示"没了"还是"重试"。
const listApps = ref<Array<{ id: string }>>([])
const listBroken = ref<Array<{ id: string }>>([])
const loaded = ref(true)

vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({
    apps: listApps,
    broken: listBroken,
    loaded,
    reload,
    isHidden: () => false,
    setHidden: () => {},
  }),
  loadHostAppDetail: (...a: unknown[]) => loadHostAppDetail(...(a as [])),
  loadHostAppLog: (...a: unknown[]) => loadHostAppLog(...(a as [])),
  startHostApp: (...a: unknown[]) => startHostApp(...(a as [])),
  stopHostApp: (...a: unknown[]) => stopHostApp(...(a as [])),
  deleteHostApp: (...a: unknown[]) => deleteHostApp(...(a as [])),
}))

const confirmMock = vi.hoisted(() => vi.fn(async () => true))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: confirmMock }) }))

const toastShow = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: toastShow }) }))

vi.mock('@/components/settings/SettingsCard.vue', () => ({
  default: {
    name: 'SettingsCard',
    props: ['title'],
    template: '<section class="card-stub"><h3>{{ title }}</h3><slot name="actions" /><slot /></section>',
  },
}))

vi.mock('@/components/common/RefreshButton.vue', () => ({
  default: { name: 'RefreshButton', template: '<button />' },
}))

// 预览会把卡片模块真的挂上来。单测不加载应用里的真实模块（那要起应用和
// 浏览器），只验证"详情页确实按 demo 数据调用了 mount"。
vi.mock('@/utils/cardModule', () => ({
  loadCardModule: vi.fn(async () => ({
    mount(el: HTMLElement, ctx: { card: { action: string }; data: Record<string, unknown> }) {
      el.textContent = `card:${ctx.card.action}:${JSON.stringify(ctx.data)}`
      return () => { el.textContent = '' }
    },
  })),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      hostApps: {
        refresh: '刷新',
        start: '启动',
        stop: '停止',
        remove: '删除',
        kindHosted: '带后台',
        kindFrontend: '只有页面',
        stateRunning: '运行中',
        stateStarting: '正在启动',
        stateStopped: '未启动',
        stateFailed: '启动失败',
        removeConfirm: '删除应用“{name}”？',
        removeFailed: '删除失败：{error}',
        opFailed: '操作失败：{error}',
        opFailedGeneric: '未知错误',
      },
      appCenter: {
        hiddenTag: '已从左栏收起',
        install: { copy: '复制', copied: '已复制' },
        detail: {
          open: '详情',
          back: '返回应用中心',
          notFound: '这个应用不在了',
          notFoundHint: '它可能已经被删除。',
          overviewTitle: '概览',
          author: '作者：{author}',
          runtimeTitle: '运行状态',
          configTitle: '配置',
          logTitle: '日志',
          port: '端口',
          pid: '进程号',
          uptime: '已运行',
          healthCheck: '健康检查',
          healthCheckNone: '没配，只看进程活没活',
          restartOnFailure: '崩溃后自动重启',
          on: '开',
          off: '关',
          dir: '应用目录',
          command: '启动命令',
          workingDir: '工作目录',
          env: '环境变量',
          capabilities: '平台能力',
          capabilitiesHint: '没列出来的一律调不通。',
          mcp: '自带的 MCP 服务',
          mcpHint: '删掉应用它们一起消失。',
          cards: '聊天卡片',
          cardsHint: '输出任一标签都会渲染成卡片。',
          cardDemoBadge: '示例',
          cardDemoMissing: '应用没有提供预览数据，下面是模块的默认渲染。',
          cardDemoLoading: '正在加载预览…',
          skills: '自带的技能',
          skillsHint: '装好之后交给模型。',
          skillNameMismatch: '名字和目录不一致',
          logEmpty: '还没有日志。',
          logTailHint: '显示最后 {n} 行。',
          uptimeSeconds: '{n} 秒',
          uptimeMinutes: '{n} 分钟',
          uptimeHours: '{n} 小时',
          uptimeDays: '{n} 天',
        },
      },
    },
  },
})

const AppDetailSetting = (await import('@/components/settings/AppDetailSetting.vue')).default

function mountPage(appId = 'todo') {
  return mount(AppDetailSetting, {
    props: { appId },
    global: { plugins: [i18n] },
  })
}

function hostedDetail(extra: Record<string, unknown> = {}) {
  return {
    id: 'todo',
    name: '待办',
    description: '一个能加待办的小应用',
    kind: 'hosted',
    capabilities: ['ai.ask', 'file.write'],
    command: ['go', 'run', 'main.go'],
    workingDir: 'backend',
    env: { TODO_ENV: 'prod', ZED: '1' },
    healthPath: '/healthz',
    restartOnFailure: true,
    dir: '/data/apps/todo',
    logPath: '/data/apps/todo/app.log',
    runtime: { appId: 'todo', state: 'running', port: 43217, pid: 999, startedAt: Math.floor(Date.now() / 1000) - 120 },
    ...extra,
  }
}

describe('AppDetailSetting', () => {
  beforeEach(() => {
    detailRef.value = null
    logRef.value = { lines: [], error: null }
    listApps.value = []
    listBroken.value = []
    loaded.value = true
    for (const fn of [loadHostAppDetail, loadHostAppLog, startHostApp, stopHostApp, deleteHostApp, reload, toastShow]) {
      // reset 而不是 clear：上一条用例可能用 mockImplementation 让详情一直失败
      // （"应用没了"那条就是），只清调用记录会把那个实现留到下一条。
      fn.mockReset()
    }
    // 复位到默认实现（reset 会把实现一起清掉）。
    loadHostAppDetail.mockImplementation(async () => detailRef.value)
    loadHostAppLog.mockImplementation(async () => logRef.value)
    startHostApp.mockImplementation(async () => ({ runtime: { appId: 'a', state: 'running' }, error: null }))
    stopHostApp.mockImplementation(async () => ({ runtime: { appId: 'a', state: 'stopped' }, error: null }))
    deleteHostApp.mockImplementation(async () => ({ ok: true, error: null }))
    reload.mockImplementation(async () => {})
    confirmMock.mockClear()
  })

  it('把清单里的配置摆出来：命令、工作目录、环境变量、能力、健康检查', async () => {
    detailRef.value = hostedDetail()
    const w = mountPage()
    await flushPromises()

    const text = w.text()
    expect(text).toContain('go run main.go')
    expect(text).toContain('backend')
    expect(text).toContain('/healthz')
    expect(text).toContain('ai.ask')
    expect(text).toContain('file.write')
    // 环境变量按 key 排序展示：顺序固定，两次打开不会跳来跳去。
    expect(text).toContain('TODO_ENV')
    expect(text).toContain('ZED')
  })

  it('显示进程守护开关——这是"崩了会不会自己起来"的唯一答案', async () => {
    detailRef.value = hostedDetail({ restartOnFailure: true })
    const on = mountPage()
    await flushPromises()
    expect(on.text()).toContain('崩溃后自动重启')
    // 开着的时候值必须是"开"：标签在、值不在等于让用户自己猜。
    expect(on.findAll('dd').map(d => d.text())).toContain('开')
  })

  it('守护关着时明说"关"，不留白', async () => {
    detailRef.value = hostedDetail({ restartOnFailure: false })
    const off = mountPage()
    await flushPromises()
    expect(off.text()).toContain('崩溃后自动重启')
    // 关着的时候要说"关"：留白会让人以为平台根本没这个功能。
    expect(off.findAll('dd').map(d => d.text())).toContain('关')
  })

  it('运行中的带后台应用显示端口、进程号和已运行时长', async () => {
    detailRef.value = hostedDetail()
    const w = mountPage()
    await flushPromises()

    const text = w.text()
    expect(text).toContain('43217')
    expect(text).toContain('999')
    // 120 秒 → 2 分钟。用「已运行」这个词做锚点，避免和别的数字撞。
    expect(text).toContain('已运行')
    expect(text).toContain('2 分钟')
  })

  it('没配健康检查时明说"只看进程活没活"，而不是留白', async () => {
    detailRef.value = hostedDetail({ healthPath: '' })
    const w = mountPage()
    await flushPromises()
    expect(w.text()).toContain('没配')
  })

  it('日志按行显示，带行数说明', async () => {
    detailRef.value = hostedDetail()
    logRef.value = { lines: ['listening on 43217', 'panic: boom'], error: null }
    const w = mountPage()
    await flushPromises()

    const pre = w.find('[data-app-log]')
    expect(pre.exists()).toBe(true)
    expect(pre.text()).toContain('panic: boom')
    expect(w.text()).toContain('显示最后 2 行')
  })

  it('没有日志时说清楚这是正常的', async () => {
    detailRef.value = hostedDetail()
    logRef.value = { lines: [], error: null }
    const w = mountPage()
    await flushPromises()
    expect(w.text()).toContain('还没有日志')
  })

  it('只有页面的应用不显示日志卡片——它没有进程', async () => {
    detailRef.value = {
      id: 'lite', name: '轻', kind: 'frontend',
      capabilities: ['ai.ask'], restartOnFailure: false,
      dir: '/data/apps/lite',
      runtime: { appId: 'lite', state: 'stopped' },
    }
    const w = mountPage('lite')
    await flushPromises()
    expect(w.text()).toContain('只有页面')
    // 日志卡片整块不出现：没有进程就没有日志可言。
    expect(w.find('[data-app-log]').exists()).toBe(false)
    expect(w.text()).not.toContain('还没有日志')
  })

  it('坏掉的应用把原因原样显示出来', async () => {
    detailRef.value = { id: 'bad', name: 'bad', kind: '', dir: '/data/apps/bad', broken: 'manifest.json: 未知字段 capabilites' }
    const w = mountPage('bad')
    await flushPromises()
    expect(w.text()).toContain('未知字段 capabilites')
  })

  it('应用已经没了时给"返回"而不是空白页', async () => {
    // 详情 404，且列表里也没有它 → 判定为已删除。
    // 用 mockImplementation 而不是 Once：组件在 watch(immediate) 和 onMounted 里
    // 各拉一次，只让第一次失败会留下一个"还在加载"的中间态。
    loadHostAppDetail.mockImplementation(async () => { throw new Error('404') })
    const w = mountPage('ghost')
    await flushPromises()
    expect(w.text()).toContain('这个应用不在了')
  })

  it('删除成功后发出 deleted，父级才知道该弹栈', async () => {
    detailRef.value = hostedDetail()
    const w = mountPage()
    await flushPromises()

    const danger = w.findAll('.fbtn').find(b => b.classes().includes('fbtn-danger'))!
    await danger.trigger('click')
    await flushPromises()

    expect(confirmMock).toHaveBeenCalledTimes(1)
    expect(deleteHostApp).toHaveBeenCalledWith('todo')
    expect(w.emitted('deleted')).toBeTruthy()
  })
})

describe('多张卡片与自带技能', () => {
  beforeEach(() => {
    logRef.value = { lines: [], error: null }
    listApps.value = []
    listBroken.value = []
    loaded.value = true
    loadHostAppDetail.mockImplementation(async () => detailRef.value)
  })

  it('一个应用声明多张卡片时，每一张都列出来', async () => {
    detailRef.value = hostedDetail({
      cards: [
        {
          tag: 'todo',
          title: '待办',
          entry: 'card.js',
          example: '```cb-card\n{"card":"todo","data":{"id":1}}\n```',
        },
        {
          tag: 'todo-digest',
          title: '待办汇总',
          entry: 'digest.js',
          example: '```cb-card\n{"card":"todo-digest","data":{}}\n```',
        },
      ],
    })
    const w = mountPage()
    await flushPromises()

    const text = w.text()
    expect(text).toContain('todo')
    expect(text).toContain('todo-digest')
    expect(text).toContain('digest.js')
    // 计数徽标：一眼看出声明了几张。
    expect(text).toContain('2')
  })

  it('每张卡片显示模型该写的那段卡片块（服务端给的示例原样显示，不自己拼）', async () => {
    detailRef.value = hostedDetail({
      cards: [
        {
          tag: 'todo',
          title: '待办',
          entry: 'card.js',
          example: '```cb-card\n{"card":"todo","data":{"id":1}}\n```',
        },
      ],
    })
    const w = mountPage()
    await flushPromises()

    const example = w.find('.acd-carditem__example')
    expect(example.exists()).toBe(true)
    // 多行显示：反引号围栏和 JSON 各在一行，挤成一行就没法照抄。
    expect(example.element.tagName).toBe('PRE')
    expect(example.text()).toContain('```cb-card')
    expect(example.text()).toContain('{"card":"todo","data":{"id":1}}')
    // 旧的标签写法不该再出现。
    expect(w.text()).not.toContain('<todo />')
  })

  it('服务端没给示例时不显示空框', async () => {
    detailRef.value = hostedDetail({
      cards: [{ tag: 'todo', title: '待办', entry: 'card.js' }],
    })
    const w = mountPage()
    await flushPromises()
    expect(w.find('.acd-carditem__example').exists()).toBe(false)
  })

  it('每张卡片都渲染一个样例，带 demo 时用 demo 的属性', async () => {
    detailRef.value = hostedDetail({
      cards: [{
        tag: 'todo',
        title: '待办',
        entry: 'card.js',
        attributes: [{ name: 'id', required: true, type: 'number' }],
        demo: { attributes: { id: 1 }, data: { id: 1, title: '样例' } },
      }],
    })
    const w = mountPage()
    await flushPromises()
    await flushPromises()

    const demo = w.find('[data-card-demo="todo"]')
    expect(demo.exists()).toBe(true)
    // 模块收到的 ctx.data 就是 demo.attributes，不是标签里随便猜的。
    expect(demo.text()).toContain('card:todo')
    expect(demo.text()).toContain('"id":1')
  })

  it('demo 里给的值原样当 ctx.data（数字就是数字，字符串就是字符串）', async () => {
    // demo 代表"模型会写的那份 payload"，值本身就是 JSON 值，不再按声明的
    // type 二次转换：把 1 写成 "1" 会原样传成字符串，不会悄悄猜回来。
    detailRef.value = hostedDetail({
      cards: [{
        tag: 'todo',
        title: '待办',
        entry: 'card.js',
        attributes: [{ name: 'id', required: true, type: 'number' }, { name: 'title', type: 'string' }],
        demo: { attributes: { id: 2, title: '买牛奶' } },
      }],
    })
    const w = mountPage()
    await flushPromises()
    await flushPromises()

    const demo = w.find('[data-card-demo="todo"]')
    expect(demo.text()).toContain('{"id":2,"title":"买牛奶"}')
  })

  it('应用没给 demo 时说明这是模块的默认渲染', async () => {
    detailRef.value = hostedDetail({
      cards: [{ tag: 'plain-card', title: '普通卡', entry: 'card.js' }],
    })
    const w = mountPage()
    await flushPromises()
    expect(w.find('[data-card-demo="plain-card"]').text()).toContain('没有提供预览数据')
  })

  it('没有卡片的应用不显示卡片那一块', async () => {
    detailRef.value = hostedDetail({ cards: [] })
    const w = mountPage()
    await flushPromises()
    expect(w.text()).not.toContain('聊天卡片')
  })

  it('列出自带技能的名字和说明', async () => {
    detailRef.value = hostedDetail({
      skills: [
        { name: 'todo-tasks', description: '管理待办清单：查看、新建、切换完成' },
        { name: 'report', description: '生成周报' },
      ],
    })
    const w = mountPage()
    await flushPromises()

    const text = w.text()
    expect(text).toContain('todo-tasks')
    expect(text).toContain('管理待办清单')
    expect(text).toContain('report')
  })

  it('技能名和目录不一致时标出来，因为那样不能当斜杠命令用', async () => {
    detailRef.value = hostedDetail({
      skills: [{ name: 'misnamed', description: 'd', nameMismatch: true }],
    })
    const w = mountPage()
    await flushPromises()
    expect(w.text()).toContain('名字和目录不一致')
  })
})

describe('版本与作者', () => {
  beforeEach(() => {
    logRef.value = { lines: [], error: null }
    listApps.value = []
    listBroken.value = []
    loaded.value = true
    loadHostAppDetail.mockImplementation(async () => detailRef.value)
  })

  it('显示版本号和作者', async () => {
    detailRef.value = hostedDetail({ version: '1.0.2', author: '泷泽' })
    const w = mountPage()
    await flushPromises()
    const text = w.text()
    // 版本带 v 前缀，和名字排在一起。
    expect(text).toContain('v1.0.2')
    expect(text).toContain('作者：泷泽')
  })

  it('没写版本和作者时不显示空标签', async () => {
    detailRef.value = hostedDetail({ version: '', author: '' })
    const w = mountPage()
    await flushPromises()
    const text = w.text()
    // 空壳标签比不显示更糟：用户会以为"版本没读到"。
    expect(text).not.toContain('作者：')
    expect(text).not.toMatch(/\bv\s*</)
  })
})
