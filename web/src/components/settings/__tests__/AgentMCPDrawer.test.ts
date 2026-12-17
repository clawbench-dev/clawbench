import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'

// The component reads the global server list and patches the agent through the
// composable, so the mock has to provide BOTH entry points. A partial mock makes
// setup throw and fails every test in the file (observed on SettingsAgentDetail).
const mockGetServerValue = vi.fn()
const mockPatchAgentField = vi.fn().mockResolvedValue(undefined)

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValue: mockGetServerValue,
    patchAgentField: mockPatchAgentField,
  }),
}))

vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({
    apps: {
      value: [{
        id: 'todo',
        name: '待办',
        mcp: [{ name: 'todo-api', transport: 'stdio' }],
        agents: [{ id: 'butler', agentId: 'app.todo.butler', name: '待办管家' }],
      }],
    },
  }),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import AgentMCPDrawer from '@/components/settings/AgentMCPDrawer.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { done: '完成' },
      settings: {
        items: {
          mcpAgentSection: 'MCP 服务',
          mcpAgentUnsupported: '该智能体不支持 MCP',
          mcpAgentTransportUnsupported: '该智能体不支持 {transport} 型',
          mcpAgentSlowStart: '首次对话可能拿不到工具',
          mcpBuiltIn: '内置',
          mcpAgentDrawerDesc: '选择服务',
          mcpAgentAppDrawerDesc: '由应用提供',
          mcpAgentLegacyModeHint: '旧版设置',
          mcpAgentAppOverwriteHint: '改完下次应用升级会被清单覆盖',
          mcpAgentCount: '已启用 {enabled} / {total} 个服务',
          mcpAgentSearchPlaceholder: '搜索服务名称…',
          mcpAgentNoneMatch: '没有匹配「{query}」的服务。',
          capFilterAll: '全部',
          capFilterBuiltin: 'ClawBench 自带',
          capFilterApp: '应用自带',
          capFilterMineMcp: '我配的',
          capFilterSelectAll: '全选 {count} 项',
          capFilterSelectNone: '取消全选 {count} 项',
          agentCapabilityFromApp: '应用',
          agentAppManaged: '{app} 托管',
        },
      },
    },
  },
})

function mountDrawer(agent: Record<string, unknown> | null, servers: unknown[] = [], open = true) {
  mockGetServerValue.mockReturnValue(servers)
  return mount(AgentMCPDrawer, {
    props: { agent, open },
    global: {
      plugins: [i18n],
      stubs: {
        // The real shell teleports to <body>; a slot-rendering stub keeps the
        // content in the wrapper so assertions can see it.
        BottomSheet: {
          template: '<div class="bs-stub"><slot name="header" /><slot /><slot name="footer" /></div>',
        },
        SearchInput: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: `<input class="q" :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`,
        },
      },
    },
  })
}

function boxes(wrapper: ReturnType<typeof mountDrawer>) {
  return wrapper.findAll('.mcp-drawer__row input[type="checkbox"]')
}

describe('AgentMCPDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockPatchAgentField.mockResolvedValue(undefined)
  })

  it('shows the unsupported notice for a backend that ignores MCP', () => {
    // The fact comes from the server (the backend's spec), so the component
    // reads the flag rather than matching on a backend id.
    const wrapper = mountDrawer(
      { id: 'a', backend: 'some-new-agent', mcpUnsupportedBackend: true, mcpServers: {} },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(wrapper.text()).toContain('该智能体不支持 MCP')
    expect(wrapper.find('.cap-filter').exists()).toBe(false)
    expect(boxes(wrapper)).toHaveLength(0)
  })

  it('has no all/none/selected mode buttons for a supported backend', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: {} }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(wrapper.find('.seg').exists()).toBe(false)
    expect(wrapper.findAll('.seg-btn')).toHaveLength(0)
    expect(boxes(wrapper)).toHaveLength(2)
  })

  it('ticks everything by default (including the built-in server)', () => {
    // Zero value = default table: ClawBench built-in and user-configured
    // servers are on. No mode field to read.
    const wrapper = mountDrawer({ id: 'a', backend: 'claude' }, [{ name: 'x', transport: 'stdio' }])
    expect(boxes(wrapper)).toHaveLength(2)
    expect(boxes(wrapper).every((b) => (b.element as HTMLInputElement).checked)).toBe(true)
    expect(boxes(wrapper).every((b) => !(b.element as HTMLInputElement).disabled)).toBe(true)
  })

  it('unticking a server records it in unpicked and keeps the rest', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: {} },
      [{ name: 'x', transport: 'stdio' }],
    )
    // 全局服务 x 在前，内置 clawbench 在后
    await boxes(wrapper)[0].setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      picked: [],
      unpicked: ['x'],
    })
  })

  it('turns the built-in clawbench off and back on', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { picked: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows[rows.length - 1].find('.mcp-drawer__name').text()).toBe('clawbench')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')
    expect((builtinBox.element as HTMLInputElement).checked).toBe(true)

    await builtinBox.setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      picked: ['x'],
      unpicked: ['clawbench'],
    })
  })

  it('re-enables a previously unpicked built-in server', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { picked: ['x'], unpicked: ['clawbench'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')
    expect((builtinBox.element as HTMLInputElement).checked).toBe(false)

    await builtinBox.setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      picked: ['clawbench', 'x'],
      unpicked: [],
    })
  })

  it('converts a legacy "only selected" row before changing it', async () => {
    // 老数据 mode=selected names=['a']：只有 a 和内置服务开着。改任意一项时必须
    // 先把当前状态换算成两份名单，否则保存后其余服务会被按默认勾上。
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'selected', names: ['a'] } },
      [{ name: 'a', transport: 'stdio' }, { name: 'b', transport: 'stdio' }],
    )
    expect(wrapper.text()).toContain('旧版设置')
    // a / b / clawbench
    expect((boxes(wrapper)[1].element as HTMLInputElement).checked).toBe(false)

    await boxes(wrapper)[1].setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      picked: ['a', 'b', 'clawbench'],
      unpicked: [],
    })
  })

  it('converts a legacy builtinDisabled flag when toggling the built-in row', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all', builtinDisabled: true } },
      [{ name: 'x', transport: 'stdio' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')
    expect((builtinBox.element as HTMLInputElement).checked).toBe(false)

    await builtinBox.setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      picked: ['clawbench', 'x'],
      unpicked: [],
    })
  })

  it('disables and grays out an SSE server on a backend that rejects SSE', () => {
    // Such a backend fails session/new outright on an sse server, so a tick that
    // cannot work must not be tickable. Flag-driven, not backend-id-driven.
    const wrapper = mountDrawer(
      { id: 'a', backend: 'some-new-agent', mcpRejectsSse: true, mcpServers: {} },
      [
        { name: 'ok', transport: 'stdio' },
        { name: 'nope', transport: 'sse' },
      ],
    )
    const list = boxes(wrapper)
    // ok / nope / 内置 clawbench
    expect(list).toHaveLength(3)
    expect((list[0].element as HTMLInputElement).disabled).toBe(false)
    expect((list[1].element as HTMLInputElement).disabled).toBe(true)
    expect((list[2].element as HTMLInputElement).disabled).toBe(false)
    expect(wrapper.findAll('.mcp-drawer__row--off')).toHaveLength(1)
    expect(wrapper.text()).toContain('该智能体不支持 sse 型')
  })

  it('does not disable SSE on a backend that supports it', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: {} },
      [{ name: 's', transport: 'sse' }],
    )
    expect((boxes(wrapper)[0].element as HTMLInputElement).disabled).toBe(false)
  })

  it('shows the slow-start hint when the backend attaches servers async', () => {
    const on = mountDrawer(
      { id: 'a', backend: 'slow-start-agent', mcpAttachesAsync: true, mcpServers: {} },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(on.text()).toContain('首次对话可能拿不到工具')
    on.unmount()

    const other = mountDrawer({ id: 'a', backend: 'claude', mcpServers: {} }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(other.text()).not.toContain('首次对话可能拿不到工具')
  })

  it('always offers the built-in clawbench server, even with no global server', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: {} }, [])
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.mcp-drawer__name').text()).toBe('clawbench')
    expect(rows[0].find('.mcp-drawer__badge').text()).toBe('内置')
    expect(rows[0].find('.mcp-drawer__transport').text()).toBe('stdio')
  })

  it('does not duplicate the built-in row when a same-named server already exists', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: {} },
      [{ name: 'clawbench', transport: 'http' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.mcp-drawer__transport').text()).toBe('http')
    expect(rows[0].find('.mcp-drawer__badge').exists()).toBe(false)
  })

  it('filters the list by server name', async () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: {} },
      [{ name: 'alpha', transport: 'stdio' }, { name: 'beta', transport: 'stdio' }],
    )
    await wrapper.find('.q').setValue('alp')
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('alpha')
  })

  it('filters by source and bulk-ticks only the visible rows', async () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: { picked: [], unpicked: [] } },
      [{ name: 'alpha', transport: 'stdio' }, { name: 'beta', transport: 'stdio' }],
    )
    // all / builtin / mine (app chip is hidden: no app servers)
    expect(wrapper.findAll('.cap-filter__chip').map((c) => c.attributes('data-filter')))
      .toEqual(['all', 'builtin', 'mine'])
    await wrapper.find('.cap-filter__chip[data-filter="mine"]').trigger('click')
    expect(wrapper.find('[data-action="select-visible"]').text()).toContain('全选 2 项')
    await wrapper.find('[data-action="select-visible"]').trigger('click')
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('a', 'mcp_servers', {
      picked: ['alpha', 'beta'],
      unpicked: [],
    })

    await wrapper.find('[data-action="clear-visible"]').trigger('click')
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('a', 'mcp_servers', {
      picked: [],
      unpicked: ['alpha', 'beta'],
    })
  })

  it('treats an app agent like any other agent, with its app servers listed', async () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', sourceApp: 'todo', mcpServers: {} },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(wrapper.find('.cap-filter').exists()).toBe(true)
    // x / 内置 clawbench / todo-api
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(3)
    expect(boxes(wrapper)).toHaveLength(3)
    expect(rows[2].text()).toContain('todo-api')
    expect(rows[2].text()).toContain('应用')
    expect(wrapper.text()).toContain('改完下次应用升级会被清单覆盖')
    // 应用带来的服务也是默认勾上的，用户可以取消
    await boxes(wrapper)[2].setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('a', 'mcp_servers', {
      picked: [],
      unpicked: ['todo-api'],
    })
  })

  it('surfaces a save error instead of failing silently', async () => {
    mockPatchAgentField.mockRejectedValueOnce(new Error('mcp.servers[0].command not found in PATH'))
    const wrapper = mountDrawer({ id: 'agent-1', backend: 'claude', mcpServers: {} }, [
      { name: 'x', transport: 'stdio' },
    ])
    await boxes(wrapper)[0].setValue(false)
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('not found in PATH')
  })

  it('reports the live count in the footer', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: {} },
      [{ name: 'x', transport: 'stdio' }],
    )
    // x + 内置 clawbench：默认都开着
    expect(wrapper.text()).toContain('已启用 2 / 2 个服务')
  })
})

/**
 * 源码守卫：模板里不能出现**裸的 `<template>`**（不带任何指令的那种）。
 *
 * 裸 `<template>` 会被 Vue 编译成 HTML 原生 template 元素，其内容是惰性的，
 * 浏览器里整块区域不渲染（真实故障：智能体详情页的「MCP 服务」卡片变成空白，
 * 单选按钮和勾选列表全消失）。而 Vue Test Utils 按组件树查找元素，照样能
 * 「找到」这些节点，所以单测全绿也发现不了。
 */
describe('AgentMCPDrawer 模板守卫', () => {
  function readSfc(): string {
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        return readFileSync(join(base, 'src/components/settings/AgentMCPDrawer.vue'), 'utf8')
      } catch {
        // 换下一个候选根目录
      }
    }
    throw new Error('AgentMCPDrawer.vue not found from cwd: ' + process.cwd())
  }

  it('模板里没有裸 <template> 外壳', () => {
    const sfc = readSfc()
    const tpl = sfc.slice(0, sfc.indexOf('<script'))
    const noComments = tpl.replace(/<!--[\s\S]*?-->/g, '')
    const rest = noComments.replace(/<template\s*>/, '')
    expect(rest).not.toMatch(/<template\s*>/)
  })
})
