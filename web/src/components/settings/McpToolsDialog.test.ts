import { describe, expect, it, vi, beforeEach } from 'vitest'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick } from 'vue'
import McpToolsDialog from '@/components/settings/McpToolsDialog.vue'
import { _resetMcpToolsForTesting, useMcpTools } from '@/composables/useMcpTools'

/**
 * 契约：内置工具面板的勾选只影响「保存时发什么」；统计与列表以后端返回为准；
 * 保存失败必须让用户看见。
 */

vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: defineComponent({
    name: 'BottomSheet',
    props: ['open', 'title', 'size', 'auto', 'maximized', 'closeGuard'],
    emits: ['close'],
    setup(props, { slots, emit }) {
      return () =>
        h('div', { class: 'modal-stub', 'data-open': String(!!props.open) }, [
          h('div', { class: 'stub-header' }, typeof slots.header === 'function' ? slots.header() : []),
          typeof slots.default === 'function' ? slots.default() : [],
          typeof slots.footer === 'function' ? slots.footer() : [],
          h('button', { class: 'stub-close', onClick: () => emit('close') }),
        ])
    },
  }),
}))

const apiGet = vi.fn()
const apiPut = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...a: unknown[]) => apiGet(...a),
  apiPut: (...a: unknown[]) => apiPut(...a),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { loading: 'Loading', cancel: 'Cancel', save: 'Save', close: 'Close' },
      settings: {
        items: {
          mcpToolsTitle: 'ClawBench tools',
          mcpToolsIntro: 'intro',
          mcpToolsSelectAll: 'Select all',
          mcpToolsSelectNone: 'Select none',
          mcpToolsSelectReadOnly: 'Read-only only',
          mcpToolsToggleGroup: 'Toggle group',
          mcpToolsLoadFailed: 'load failed',
          mcpToolsSaveFailed: 'Save failed: {reason}',
          mcpToolsSelected: '{count} tools selected',
          mcpToolNeedsConfirm: 'Needs confirmation',
          mcpToolGroup: {
            history: 'Conversation history',
            kb: 'Knowledge base',
            usage: 'Usage & cost',
            task: 'Scheduled tasks',
            agent: 'Agents',
            skill: 'Skills',
            memory: 'Memory',
            mcp: 'MCP servers & tool switches',
            profile: 'Profile',
            secret: 'Credentials',
            device: 'Devices & connections',
            proxy: 'Port mapping',
            browser: 'Browser automation',
            other: 'Other',
          },
        },
      },
    },
  },
})

function tool(name: string, over: Record<string, unknown> = {}) {
  return {
    name,
    label: name,
    group: 'history',
    description: '',
    readOnly: true,
    needsConfirm: false,
    bytes: 100,
    enabled: false,
    ...over,
  }
}

const payload = {
  tools: [
    tool('search_sessions', { label: '搜索会话', enabled: true }),
    tool('list_projects', { label: '列出项目', readOnly: false, enabled: true }),
    tool('delete_task', { label: '删除任务', group: 'task', readOnly: false, needsConfirm: true, enabled: false }),
  ],
  enabledCount: 2,
  totalCount: 3,
}

/** watch 是异步触发的：让 load() 的 Promise 链先走完（多次微任务）。 */
async function flush() {
  for (let i = 0; i < 8; i++) await new Promise((r) => setTimeout(r, 0))
}

function mountDialog(props = { open: true }) {
  return mount(McpToolsDialog, { props, global: { plugins: [i18n] } })
}

describe('McpToolsDialog', () => {
  beforeEach(() => {
    _resetMcpToolsForTesting()
    apiGet.mockReset()
    apiPut.mockReset()
    apiGet.mockResolvedValue(structuredClone(payload))
  })

  it('打开时拉取列表并渲染五组之一（实际用到的）与需确认标记', async () => {
    const wrapper = mountDialog()
    // 初始 open=true 时 watch 不会触发（未 immediate）；与真实用法一致：
    // 弹窗先挂载为关闭，用户点开后变 true。这里显式走一遍开→关→开。
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()


    expect(apiGet).toHaveBeenCalledWith('/api/mcp/tools')
    expect(wrapper.text()).toContain('搜索会话')
    expect(wrapper.text()).toContain('delete_task')
    expect(wrapper.text()).toContain('Needs confirmation')
    expect(wrapper.text()).toContain('2 tools selected')
  })

  it('浏览器工具渲染在独立的「浏览器自动化」分组里，不落到「其他」', async () => {
    // 分组顺序表里少了 browser 时，浏览器工具会全被算进「其他」——看起来
    // 就是「浏览器工具没有独立分组」。
    apiGet.mockResolvedValue({
      tools: [
        tool('search_sessions'),
        tool('browser_click', { label: '点击浏览器里的元素', group: 'browser', readOnly: false }),
        tool('browser_snapshot', { label: '查看浏览器当前页面', group: 'browser' }),
        tool('mystery_tool', { label: '未知分组', group: 'unknown' }),
      ],
      enabledCount: 0,
      totalCount: 4,
    })
    const wrapper = mountDialog()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    const names = wrapper.findAll('.mcp-tools__group-name').map((n) => n.text())
    expect(names).toContain('Browser automation')
    // 浏览器工具在这个组里（不是「Other」）。
    const browserGroup = wrapper.findAll('.mcp-tools__group').find((g) => g.text().includes('Browser automation'))!
    expect(browserGroup.text()).toContain('browser_click')
    expect(browserGroup.text()).toContain('browser_snapshot')
    // 未知分组仍然兜底到「其他」，并且排在最后。
    const otherGroup = wrapper.findAll('.mcp-tools__group').find((g) => g.text().includes('Other'))!
    expect(otherGroup.text()).toContain('mystery_tool')
    expect(names[names.length - 1]).toBe('Other')
  })

  it('勾选后底部统计变化', async () => {
    const wrapper = mountDialog()
    // 初始 open=true 时 watch 不会触发（未 immediate）；与真实用法一致：
    // 弹窗先挂载为关闭，用户点开后变 true。这里显式走一遍开→关→开。
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    // 只取工具行里的勾选框：组头也有一个「整组开关」，按全局索引取会错位。
    const boxes = wrapper.findAll('.mcp-tools__row input[type="checkbox"]')
    // 第三个是 delete_task（未勾选）
    await boxes[2].setValue(true)
    await nextTick()

    expect(wrapper.text()).toContain('3 tools selected')
  })

  it('组头勾选框：整组一次选中或取消', async () => {
    const wrapper = mountDialog()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    const heads = wrapper.findAll('.mcp-tools__group-top input[type="checkbox"]')
    expect(heads).toHaveLength(2)

    // history 组两个都启用 → 组头选中；task 组未启用 → 未选中
    expect((heads[0].element as HTMLInputElement).checked).toBe(true)
    expect((heads[1].element as HTMLInputElement).checked).toBe(false)

    // 选中 task 组 → delete_task 被勾上
    await heads[1].setValue(true)
    await nextTick()
    expect(wrapper.text()).toContain('3 tools selected')

    // 取消 history 组 → 整组两个都取消，只剩 delete_task
    await heads[0].setValue(false)
    await nextTick()
    expect(wrapper.text()).toContain('1 tools selected')
  })

  it('保存发出正确的 enabled 列表并关闭', async () => {
    apiPut.mockResolvedValue(structuredClone({ ...payload, enabledCount: 1, totalCount: 3 }))
    const wrapper = mountDialog()
    // 初始 open=true 时 watch 不会触发（未 immediate）；与真实用法一致：
    // 弹窗先挂载为关闭，用户点开后变 true。这里显式走一遍开→关→开。
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    // 取消 delete_task 之外的第二个（list_projects）
    // 只取工具行里的勾选框：组头也有一个「整组开关」，按全局索引取会错位。
    const boxes = wrapper.findAll('.mcp-tools__row input[type="checkbox"]')
    await boxes[1].setValue(false)
    await nextTick()

    const saveBtn = wrapper.findAll('button').find((b) => b.text() === 'Save')!
    await saveBtn.trigger('click')
    await flush()

    expect(apiPut).toHaveBeenCalledWith('/api/mcp/tools', { enabled: ['search_sessions'] })
    expect(wrapper.emitted('saved')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('保存失败显示原因且不关闭', async () => {
    apiPut.mockRejectedValueOnce(new Error('server exploded'))
    const wrapper = mountDialog()
    // 初始 open=true 时 watch 不会触发（未 immediate）；与真实用法一致：
    // 弹窗先挂载为关闭，用户点开后变 true。这里显式走一遍开→关→开。
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    const saveBtn = wrapper.findAll('button').find((b) => b.text() === 'Save')!
    await saveBtn.trigger('click')
    await flush()

    expect(wrapper.text()).toContain('Save failed: server exploded')
    expect(wrapper.emitted('close')).toBeFalsy()
  })

  it('只选只读：需确认工具与可写工具都不选', async () => {
    const wrapper = mountDialog()
    // 初始 open=true 时 watch 不会触发（未 immediate）；与真实用法一致：
    // 弹窗先挂载为关闭，用户点开后变 true。这里显式走一遍开→关→开。
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    const roBtn = wrapper.findAll('button').find((b) => b.text() === 'Read-only only')!
    await roBtn.trigger('click')
    await nextTick()

    // 只有 search_sessions 是 readOnly && 非需确认
    expect(wrapper.text()).toContain('1 tools selected')
  })

  it('标题走共享 header 插槽：图标 + .bs-header-title，而不是裸 title prop', async () => {
    // 只传 :title 时 BottomSheet 渲染的是 .bs-title —— 那个类的字号/字重只在
    // 宽屏居中卡片里有规则，窄屏底部抽屉里它就是一段裸文本，跟别的抽屉头不一样。
    // 全站统一的抽屉头是「图标方块 + .bs-header-title」，这里钉住。
    const wrapper = mountDialog()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    const header = wrapper.find('.stub-header')
    expect(header.find('.bs-header-title').text()).toBe('ClawBench tools')
    expect(header.find('.bs-header-icon').exists()).toBe(true)
  })

  it('useMcpTools：字段缺失按安全默认，缺 group 落「其他」', async () => {
    apiGet.mockResolvedValueOnce({ tools: [{ name: 'delete_task' }], enabledCount: 0, totalCount: 1 })
    const { load, tools } = useMcpTools()
    await load()
    expect(tools.value[0]).toMatchObject({ name: 'delete_task', enabled: false, needsConfirm: false, readOnly: false })
    // 后端不会缺 group（缺元数据启动即 panic），兜底统一归「其他」
    expect(tools.value[0].group).toBe('other')
  })

  it('加载失败后不重建草稿、保存被禁用：绝不发出 PUT', async () => {
    apiGet.mockRejectedValueOnce(new Error('network down'))
    const wrapper = mountDialog()
    await wrapper.setProps({ open: false })
    await wrapper.setProps({ open: true })
    await flush()

    // 失败态要能看到（用户知道列表没加载出来）
    expect(wrapper.text()).toContain('load failed')

    const saveBtn = wrapper.findAll('button').find((b) => b.text() === 'Save')!
    expect((saveBtn.element as HTMLButtonElement).disabled).toBe(true)
    // 即使强制触发 click（禁用按钮真实点击不会触发，directive 兜底一次）也不能发 PUT
    await saveBtn.trigger('click')
    await flush()
    expect(apiPut).not.toHaveBeenCalled()
  })

  it('统计优先用后端的 enabledCount / totalCount，而不是从 tools 重算', async () => {
    // 服务端说 40 个里开了 12 个，但本次只下发了 2 个（且其中 1 个是开的）：
    // 界面必须显示后端的 12/40，而不是 1/2。
    apiGet.mockResolvedValueOnce({
      tools: [
        tool('search_sessions', { label: '搜索会话', enabled: true }),
        tool('list_projects', { label: '列出项目', readOnly: false, enabled: false }),
      ],
      enabledCount: 12,
      totalCount: 40,
    })
    const { load, enabledCount, totalCount } = useMcpTools()
    const ok = await load()
    expect(ok).toBe(true)
    expect(enabledCount.value).toBe(12)
    expect(totalCount.value).toBe(40)
  })

  it('统计字段缺失时回落到从 tools 重算', async () => {
    apiGet.mockResolvedValueOnce({
      tools: [
        tool('a', { enabled: true }),
        tool('b', { enabled: true }),
        tool('c', { enabled: false }),
      ],
    })
    const { load, enabledCount, totalCount } = useMcpTools()
    await load()
    expect(enabledCount.value).toBe(2)
    expect(totalCount.value).toBe(3)
  })
})


describe('the group order stays in step with the backend', () => {
  /**
   * 前端的 GROUP_ORDER 是一张**手写的**顺序表：后端给出 group 名，前端用这张表
   * 决定「有哪些组、谁在前、谁落到其他」。表里漏了一个后端真实存在的组名，
   * 那一组工具就会全部静默落进「其他」——浏览器工具曾经就是这样（后端早就
   * 分了 browser 组，前端表里没有它）。
   */
  it('lists every group the backend Groups() declares, in the same order', () => {
    const candidates = [process.cwd(), join(process.cwd(), '..'), join(process.cwd(), 'web')]
    let registry = ''
    for (const base of candidates) {
      try {
        registry = readFileSync(join(base, 'internal/mcpserver/registry.go'), 'utf8')
        break
      } catch {
        // try the next root
      }
    }
    expect(registry, 'internal/mcpserver/registry.go must be readable').not.toBe('')

    const groupsFn = registry.match(/func Groups\(\) \[\]string \{\s*return \[\]string\{([^}]*)\}/)
    expect(groupsFn, 'Groups() must be found in registry.go').not.toBeNull()
    const backendGroups = groupsFn![1]
      .split(',')
      .map((x) => x.trim())
      .filter(Boolean)
      .map((x) => x.replace(/^Group/, '').replace(/^"|"$/g, '').toLowerCase())
    expect(backendGroups).toContain('browser')

    let dialog = ''
    for (const base of candidates) {
      try {
        dialog = readFileSync(join(base, 'src/components/settings/McpToolsDialog.vue'), 'utf8')
        break
      } catch {
        // try the next root
      }
    }
    const order = dialog.match(/const GROUP_ORDER: \(McpToolGroup \| 'delegate'\)\[\] = \[([^\]]*)\]/)
    expect(order, 'GROUP_ORDER must be found in McpToolsDialog.vue').not.toBeNull()
    const frontendGroups = order![1]
      .split(',')
      .map((x) => x.trim().replace(/^'|'$/g, ''))
      .filter(Boolean)
    // 'other' 是前端自己的兜底组，后端没有；除它之外必须一一对应、顺序一致。
    expect(frontendGroups.filter((g) => g !== 'other')).toEqual(backendGroups)
  })

  it('has a label for every group key (a missing key renders the raw key)', () => {
    const candidates = [process.cwd(), join(process.cwd(), '..'), join(process.cwd(), 'web')]
    let registry = ''
    for (const base of candidates) {
      try {
        registry = readFileSync(join(base, 'internal/mcpserver/registry.go'), 'utf8')
        break
      } catch {
        // try the next root
      }
    }
    const groupsFn = registry.match(/func Groups\(\) \[\]string \{\s*return \[\]string\{([^}]*)\}/)
    expect(groupsFn, 'Groups() must be found in registry.go').not.toBeNull()
    // 组名从后端的 Groups() 现取，不在测试里手抄一份 key 列表：手抄的那份会
    // 一直检查已经删掉的旧键，而新加的组缺文案却没人发现。
    const keys = groupsFn![1]
      .split(',')
      .map((x) => x.trim())
      .filter(Boolean)
      .map((x) => x.replace(/^Group/, '').replace(/^"|"$/g, '').toLowerCase())
    expect(keys.length).toBeGreaterThan(0)

    for (const locale of ['zh.ts', 'en.ts']) {
      let src = ''
      for (const base of candidates) {
        try {
          src = readFileSync(join(base, 'src/i18n/locales', locale), 'utf8')
          break
        } catch {
          // try the next root
        }
      }
      const block = src.match(/mcpToolGroup: \{([^}]*)\}/)
      expect(block, `mcpToolGroup block in ${locale}`).not.toBeNull()
      for (const key of [...keys, 'other']) {
        expect(block![1], `${locale} mcpToolGroup.${key}`).toMatch(new RegExp(`\\b${key}:`))
      }
    }
  })
})
