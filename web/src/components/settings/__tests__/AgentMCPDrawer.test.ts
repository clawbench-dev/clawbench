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
    apps: { value: [{ id: 'todo', name: '待办', mcp: [{ name: 'todo-api', transport: 'stdio' }] }] },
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
          mcpAgentAll: '全部启用',
          mcpAgentNone: '全部禁用',
          mcpAgentSelected: '只选这几个',
          mcpAgentUnsupported: '该智能体不支持 MCP',
          mcpAgentTransportUnsupported: '该智能体不支持 {transport} 型',
          mcpAgentSlowStart: '首次对话可能拿不到工具',
          mcpBuiltIn: '内置',
          mcpAgentDrawerDesc: '选择服务',
          mcpAgentAppDrawerDesc: '由应用提供',
          mcpAgentModeAllBanner: '当前为「全部启用」',
          mcpAgentModeNoneBanner: '当前为「全部禁用」',
          mcpAgentCount: '已启用 {enabled} / {total} 个服务',
          mcpAgentAppCount: '共 {count} 个服务 · 由应用决定',
          mcpAgentSearchPlaceholder: '搜索服务名称…',
          mcpAgentNoneMatch: '没有匹配「{query}」的服务。',
          agentCapabilityFromApp: '应用',
          agentAppManaged: '{app} 托管',
          agentAppNoMcp: '应用没有提供 MCP',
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
      { id: 'a', backend: 'some-new-agent', mcpUnsupportedBackend: true, mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(wrapper.text()).toContain('该智能体不支持 MCP')
    expect(wrapper.find('.seg').exists()).toBe(false)
    expect(boxes(wrapper)).toHaveLength(0)
  })

  it('does not consult the backend id for the unsupported notice', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'dsh', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(wrapper.text()).not.toContain('该智能体不支持 MCP')
    expect(wrapper.findAll('.seg-btn')).toHaveLength(3)
  })

  it('renders three mode options for a supported backend', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(wrapper.findAll('.seg-btn')).toHaveLength(3)
    expect(wrapper.find('.seg-btn[data-mode="all"]').classes()).toContain('active')
  })

  it('treats an absent mode as "all", not "none"', () => {
    // The zero value means all (see model.MCPServerPolicy.Normalized). Reading
    // it as none would show the wrong mode and paint every row unticked.
    const wrapper = mountDrawer({ id: 'a', backend: 'claude' }, [{ name: 'x', transport: 'stdio' }])
    expect(wrapper.find('.seg-btn[data-mode="all"]').classes()).toContain('active')
    expect(boxes(wrapper).every((b) => (b.element as HTMLInputElement).checked)).toBe(true)
  })

  it('always lists the servers but only lets the user tick in selected mode', () => {
    // The list is the answer to "which servers exist", so hiding it in all/none
    // left the drawer looking empty. The mode still owns the tick state.
    const all = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(boxes(all)).toHaveLength(2)
    // 全局服务那一行在 all 模式下不可勾（由模式决定），但内置 clawbench
    // 那一行默认开着、可以单独取消——这就是「除非用户自己禁用」的入口。
    expect((boxes(all)[0].element as HTMLInputElement).disabled).toBe(true)
    expect((boxes(all)[1].element as HTMLInputElement).disabled).toBe(false)
    expect((boxes(all)[1].element as HTMLInputElement).checked).toBe(true)
    expect(all.text()).toContain('当前为「全部启用」')
    all.unmount()

    const selected = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: ['x'] } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(boxes(selected)).toHaveLength(2)
    expect(boxes(selected).some((b) => (b.element as HTMLInputElement).disabled)).toBe(false)
  })

  it('keeps the built-in box disabled while the mode is "none"', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'none' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect((boxes(wrapper)[1].element as HTMLInputElement).disabled).toBe(true)
    expect((boxes(wrapper)[1].element as HTMLInputElement).checked).toBe(false)
  })

  it('starts from an empty list when switching from none to selected', async () => {
    // 之前是「全部禁用」，切到「只选这几个」就该是空的，不能凭空勾上东西。
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'none' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    await wrapper.find('.seg-btn[data-mode="selected"]').trigger('click')

    const saved = mockPatchAgentField.mock.calls.at(-1)?.[2] as { mode: string; names: string[] }
    expect(saved).toEqual({ mode: 'selected', names: [], builtinDisabled: false })
  })

  it('disables and grays out an SSE server on a backend that rejects SSE', () => {
    // Such a backend fails session/new outright on an sse server, so a tick that
    // cannot work must not be tickable. Flag-driven, not backend-id-driven.
    const wrapper = mountDrawer(
      { id: 'a', backend: 'some-new-agent', mcpRejectsSse: true, mcpServers: { mode: 'selected', names: [] } },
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
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 's', transport: 'sse' }],
    )
    expect((boxes(wrapper)[0].element as HTMLInputElement).disabled).toBe(false)
  })

  it('patches the policy when a mode is chosen', async () => {
    const wrapper = mountDrawer({ id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    await wrapper.find('.seg-btn[data-mode="none"]').trigger('click')
    expect(mockPatchAgentField).toHaveBeenCalledWith('agent-1', 'mcp_servers', {
      mode: 'none',
      names: [],
      builtinDisabled: false,
    })
  })

  it('seeds the full selection when switching from all to selected', async () => {
    // 「全部启用」时每个服务都是开着的，切到「只选这几个」必须保持这个状态，
    // 否则用户一按就变成「一个都不选」，把所有 MCP 一起关掉。
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all', names: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    await wrapper.find('.seg-btn[data-mode="selected"]').trigger('click')
    // 内置 clawbench 不在 names 里：它由 builtinDisabled 单独控制。
    expect(mockPatchAgentField).toHaveBeenCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['x'],
      builtinDisabled: false,
    })
  })

  it('does not seed a server this backend cannot run', async () => {
    // An SSE server is grayed out and untickable here; writing it into `names`
    // would leave a policy entry the user cannot see, let alone remove.
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'no-sse', mcpRejectsSse: true, mcpServers: { mode: 'all' } },
      [
        { name: 'ok', transport: 'stdio' },
        { name: 'nope', transport: 'sse' },
      ],
    )
    await wrapper.find('.seg-btn[data-mode="selected"]').trigger('click')
    expect(mockPatchAgentField).toHaveBeenCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['ok'],
      builtinDisabled: false,
    })
  })

  it('adds and removes a name when a checkbox is toggled', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'selected', names: ['a'] } },
      [
        { name: 'a', transport: 'stdio' },
        { name: 'b', transport: 'stdio' },
      ],
    )
    const list = boxes(wrapper)
    await list[1].setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['a', 'b'],
      builtinDisabled: false,
    })

    await list[0].setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: [],
      builtinDisabled: false,
    })
  })

  it('shows the slow-start hint only when the backend attaches servers async', () => {
    const on = mountDrawer(
      { id: 'a', backend: 'slow-start-agent', mcpAttachesAsync: true, mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(on.text()).toContain('首次对话可能拿不到工具')
    on.unmount()

    const off = mountDrawer(
      { id: 'a', backend: 'slow-start-agent', mcpAttachesAsync: true, mcpServers: { mode: 'none' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(off.text()).not.toContain('首次对话可能拿不到工具')
    off.unmount()

    const other = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(other.text()).not.toContain('首次对话可能拿不到工具')
  })

  it('always offers the built-in clawbench server, even with no global server', () => {
    const wrapper = mountDrawer({ id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } }, [])
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.mcp-drawer__name').text()).toBe('clawbench')
    expect(rows[0].find('.mcp-drawer__badge').text()).toBe('内置')
    expect(rows[0].find('.mcp-drawer__transport').text()).toBe('stdio')
  })

  it('turns the built-in clawbench off and back on through builtinDisabled', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'selected', names: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    // 内置行排在最后
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows[rows.length - 1].find('.mcp-drawer__name').text()).toBe('clawbench')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')
    expect((builtinBox.element as HTMLInputElement).checked).toBe(true)

    await builtinBox.setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['x'],
      builtinDisabled: true,
    })
  })

  it('can cancel the built-in clawbench in "all" mode without changing the mode', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')

    await builtinBox.setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'all',
      names: [],
      builtinDisabled: true,
    })
  })

  it('re-enables a previously cancelled built-in server', async () => {
    const wrapper = mountDrawer(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all', builtinDisabled: true } },
      [{ name: 'x', transport: 'stdio' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')
    expect((builtinBox.element as HTMLInputElement).checked).toBe(false)

    await builtinBox.setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'all',
      names: [],
      builtinDisabled: false,
    })
  })

  it('does not duplicate the built-in row when a same-named server already exists', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 'clawbench', transport: 'http' }],
    )
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.mcp-drawer__transport').text()).toBe('http')
    expect(rows[0].find('.mcp-drawer__badge').exists()).toBe(false)
  })

  it('filters the list by server name', async () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 'alpha', transport: 'stdio' }, { name: 'beta', transport: 'stdio' }],
    )
    await wrapper.find('.q').setValue('alp')
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('alpha')
  })

  it('shows an app-managed list read-only, without checkboxes', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', sourceApp: 'todo', mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(wrapper.find('.seg').exists()).toBe(false)
    expect(boxes(wrapper)).toHaveLength(0)
    const rows = wrapper.findAll('.mcp-drawer__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('todo-api')
    expect(wrapper.text()).toContain('待办 托管')
  })

  it('surfaces a save error instead of failing silently', async () => {
    mockPatchAgentField.mockRejectedValueOnce(new Error('mcp.servers[0].command not found in PATH'))
    const wrapper = mountDrawer({ id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    await wrapper.find('.seg-btn[data-mode="none"]').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('not found in PATH')
  })

  it('reports the live count in the footer', () => {
    const wrapper = mountDrawer(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    // x + 内置 clawbench：内置默认开着，所以两个都算启用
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
