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

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import AgentMCPSection from '@/components/settings/AgentMCPSection.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          mcpEmpty: '还没有配置 MCP 服务。',
          mcpAgentAll: '全部启用',
          mcpAgentNone: '全部禁用',
          mcpAgentSelected: '只选这几个',
          mcpAgentUnsupported: '该智能体不支持 MCP',
          mcpAgentTransportUnsupported: '该智能体不支持 {transport} 型',
          mcpAgentSlowStart: '首次对话可能拿不到工具',
          mcpBuiltIn: '内置',
        },
      },
    },
  },
})

function mountSection(agent: Record<string, unknown> | null, servers: unknown[] = []) {
  mockGetServerValue.mockReturnValue(servers)
  return mount(AgentMCPSection, {
    props: { agent },
    global: {
      plugins: [i18n],
      stubs: { AlertCircle: true },
    },
  })
}

describe('AgentMCPSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockPatchAgentField.mockResolvedValue(undefined)
  })

  it('shows the unsupported notice for a backend that ignores MCP', () => {
    // The fact comes from the server (the backend's spec), so the component
    // reads the flag rather than matching on a backend id: a new backend with
    // the same quirk only has to declare it in its Go spec.
    const wrapper = mountSection(
      { id: 'a', backend: 'some-new-agent', mcpUnsupportedBackend: true, mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(wrapper.text()).toContain('该智能体不支持 MCP')
    expect(wrapper.find('input[type="radio"]').exists()).toBe(false)
  })

  it('does not consult the backend id for the unsupported notice', () => {
    // A backend id that used to be in the hard-coded list must be treated as
    // supported when the server does not flag it (and vice versa below).
    const wrapper = mountSection({ id: 'a', backend: 'dsh', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(wrapper.text()).not.toContain('该智能体不支持 MCP')
    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(3)
  })

  it('renders three mode options for a supported backend', () => {
    const wrapper = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(wrapper.findAll('input[type="radio"]')).toHaveLength(3)
  })

  it('treats an absent mode as "all", not "none"', () => {
    // The zero value means all (see model.MCPServerPolicy.Normalized). Reading
    // it as none would show the wrong mode and hide the servers.
    const wrapper = mountSection({ id: 'a', backend: 'claude' }, [{ name: 'x', transport: 'stdio' }])
    const checked = wrapper.findAll('input[type="radio"]').filter((r) => (r.element as HTMLInputElement).checked)
    expect(checked).toHaveLength(1)
    expect((checked[0].element as HTMLInputElement).value).toBe('all')
  })

  it('shows the checklist only in selected mode', () => {
    const all = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(all.findAll('input[type="checkbox"]')).toHaveLength(0)
    all.unmount()

    const selected = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: ['x'] } }, [
      { name: 'x', transport: 'stdio' },
    ])
    // 用户服务 1 条 + 内置 clawbench 1 条
    expect(selected.findAll('input[type="checkbox"]')).toHaveLength(2)
  })

  it('starts from an empty list when switching from none to selected', async () => {
    // 之前是「全部禁用」，切到「只选这几个」就该是空的，不能凭空勾上东西。
    const wrapper = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'none' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    await wrapper.findAll('input[type="radio"]')[2].trigger('change')
    await wrapper.vm.$nextTick()

    const saved = mockPatchAgentField.mock.calls.at(-1)?.[2] as { mode: string; names: string[] }
    expect(saved).toEqual({ mode: 'selected', names: [] })
  })

  it('disables and grays out an SSE server on a backend that rejects SSE', () => {
    // Such a backend fails session/new outright on an sse server, so a tick that
    // cannot work must not be tickable. Flag-driven, not backend-id-driven.
    const wrapper = mountSection(
      { id: 'a', backend: 'some-new-agent', mcpRejectsSse: true, mcpServers: { mode: 'selected', names: [] } },
      [
        { name: 'ok', transport: 'stdio' },
        { name: 'nope', transport: 'sse' },
      ],
    )
    const boxes = wrapper.findAll('input[type="checkbox"]')
    // ok / nope / 内置 clawbench
    expect(boxes).toHaveLength(3)
    expect((boxes[0].element as HTMLInputElement).disabled).toBe(false)
    expect((boxes[1].element as HTMLInputElement).disabled).toBe(true)
    expect((boxes[2].element as HTMLInputElement).disabled).toBe(false)
    expect(wrapper.findAll('.agent-mcp__row--off')).toHaveLength(1)
    expect(wrapper.text()).toContain('该智能体不支持 sse 型')
  })

  it('does not disable SSE on a backend that supports it', () => {
    const wrapper = mountSection(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 's', transport: 'sse' }],
    )
    expect((wrapper.find('input[type="checkbox"]').element as HTMLInputElement).disabled).toBe(false)
  })

  it('patches the policy when a mode is chosen', async () => {
    const wrapper = mountSection({ id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    const radios = wrapper.findAll('input[type="radio"]')
    await radios[1].trigger('change')
    expect(mockPatchAgentField).toHaveBeenCalledWith('agent-1', 'mcp_servers', { mode: 'none', names: [] })
  })

  it('seeds the full selection when switching from all to selected', async () => {
    // 「全部启用」时每个服务都是开着的，切到「只选这几个」必须保持这个状态，
    // 否则用户一按就变成「一个都不选」，把所有 MCP 一起关掉。
    const wrapper = mountSection(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all', names: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    await wrapper.findAll('input[type="radio"]')[2].trigger('change')
    expect(mockPatchAgentField).toHaveBeenCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['x', 'clawbench'],
    })
  })

  it('adds and removes a name when a checkbox is toggled', async () => {
    const wrapper = mountSection(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'selected', names: ['a'] } },
      [
        { name: 'a', transport: 'stdio' },
        { name: 'b', transport: 'stdio' },
      ],
    )
    const boxes = wrapper.findAll('input[type="checkbox"]')
    await boxes[1].setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['a', 'b'],
    })

    await boxes[0].setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: [],
    })
  })

  it('shows the slow-start hint only when the backend attaches servers async', () => {
    const on = mountSection(
      { id: 'a', backend: 'slow-start-agent', mcpAttachesAsync: true, mcpServers: { mode: 'all' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(on.text()).toContain('首次对话可能拿不到工具')
    on.unmount()

    const off = mountSection(
      { id: 'a', backend: 'slow-start-agent', mcpAttachesAsync: true, mcpServers: { mode: 'none' } },
      [{ name: 'x', transport: 'stdio' }],
    )
    expect(off.text()).not.toContain('首次对话可能拿不到工具')
    off.unmount()

    const other = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    expect(other.text()).not.toContain('首次对话可能拿不到工具')
  })

  it('always offers the built-in clawbench server, even with no global server', () => {
    // 内置服务永远在列表里，所以原来的「还没有配置 MCP 服务」空态已删除。
    const wrapper = mountSection({ id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } }, [])
    expect(wrapper.text()).not.toContain('还没有配置 MCP 服务')
    const rows = wrapper.findAll('.agent-mcp__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.agent-mcp__name').text()).toBe('clawbench')
    expect(rows[0].find('.agent-mcp__badge').text()).toBe('内置')
    expect(rows[0].find('.agent-mcp__transport').text()).toBe('stdio')
  })

  // A long server list must scroll inside the card; the mode radios above stay
  // put so the user can still switch the policy without scrolling back up.
  it('puts the selected-mode checklist in the shared capped scroll container', () => {
    const wrapper = mountSection(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 'x', transport: 'stdio' }, { name: 'y', transport: 'http' }],
    )
    const list = wrapper.find('.agent-mcp__list')
    expect(list.exists()).toBe(true)
    expect(list.classes()).toContain('settings-scroll-list')
    // x / y / 内置 clawbench
    expect(list.findAll('input[type="checkbox"]')).toHaveLength(3)
    expect(wrapper.find('.agent-mcp__modes').element.contains(list.element)).toBe(false)
  })

  it('toggles the built-in clawbench into and out of the policy', async () => {
    const wrapper = mountSection(
      { id: 'agent-1', backend: 'claude', mcpServers: { mode: 'selected', names: ['x'] } },
      [{ name: 'x', transport: 'stdio' }],
    )
    // 内置行排在最后
    const rows = wrapper.findAll('.agent-mcp__row')
    expect(rows[rows.length - 1].find('.agent-mcp__name').text()).toBe('clawbench')
    const builtinBox = rows[rows.length - 1].find('input[type="checkbox"]')

    await builtinBox.setValue(true)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['x', 'clawbench'],
    })

    await builtinBox.setValue(false)
    expect(mockPatchAgentField).toHaveBeenLastCalledWith('agent-1', 'mcp_servers', {
      mode: 'selected',
      names: ['x'],
    })
  })

  it('does not duplicate the built-in row when a same-named server already exists', () => {
    // 用户自己配了同名 clawbench：沿用用户那条，不额外补一条（与后端「同名即覆盖」一致）。
    const wrapper = mountSection(
      { id: 'a', backend: 'claude', mcpServers: { mode: 'selected', names: [] } },
      [{ name: 'clawbench', transport: 'http' }],
    )
    const rows = wrapper.findAll('.agent-mcp__row')
    expect(rows).toHaveLength(1)
    expect(rows[0].find('.agent-mcp__transport').text()).toBe('http')
    expect(rows[0].find('.agent-mcp__badge').exists()).toBe(false)
  })

  it('surfaces a save error instead of failing silently', async () => {
    mockPatchAgentField.mockRejectedValueOnce(new Error('mcp.servers[0].command not found in PATH'))
    const wrapper = mountSection({ id: 'agent-1', backend: 'claude', mcpServers: { mode: 'all' } }, [
      { name: 'x', transport: 'stdio' },
    ])
    await wrapper.findAll('input[type="radio"]')[1].trigger('change')
    await wrapper.vm.$nextTick()
    expect(wrapper.text()).toContain('not found in PATH')
  })
})

/**
 * 源码守卫：模板里不能出现**裸的 `<template>`**（不带任何指令的那种）。
 *
 * 为什么只能读源码而不是挂载后断言：裸 `<template>` 会被 Vue 编译成 HTML 原生
 * template 元素，其内容是惰性的，浏览器里整块区域不渲染（真实故障：智能体详情页
 * 的「MCP 服务」卡片变成空白，单选按钮和勾选列表全消失）。而 Vue Test Utils
 * 按组件树查找元素，照样能「找到」这些节点，所以 16 个用例全绿也发现不了。
 */
describe('AgentMCPSection 模板守卫', () => {
  function readSfc(): string {
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        return readFileSync(join(base, 'src/components/settings/AgentMCPSection.vue'), 'utf8')
      } catch {
        // 换下一个候选根目录
      }
    }
    throw new Error('AgentMCPSection.vue not found from cwd: ' + process.cwd())
  }

  it('模板里没有裸 <template> 外壳', () => {
    const sfc = readSfc()
    // 只看 <script> 之前的模板部分，避免把脚本里的字符串算进来。
    const tpl = sfc.slice(0, sfc.indexOf('<script'))
    // 注释里可能写到 <template> 这几个字（比如解释这条守卫本身），先剥掉。
    const noComments = tpl.replace(/<!--[\s\S]*?-->/g, '')
    // 去掉 SFC 最外层的那一对根 <template>，剩下的裸 template 都是问题。
    const rest = noComments.replace(/<template\s*>/, '')
    expect(rest).not.toMatch(/<template\s*>/)
  })
})
