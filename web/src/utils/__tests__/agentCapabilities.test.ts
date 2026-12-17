import { describe, expect, it } from 'vitest'
import {
  BUILTIN_MCP_NAME,
  enabledMcpCount,
  isLegacyChecklist,
  isMcpServerEnabled,
  isMcpTransportSupported,
  mcpServerRows,
  mcpServersWithApps,
} from '@/utils/agentCapabilities'

describe('agentCapabilities', () => {
  it('treats an empty checklist as "everything on"', () => {
    // Zero value = all: a server not named in either list follows the default
    // table (ClawBench built-in, app-provided and user-configured are on).
    expect(isMcpServerEnabled(undefined, 'x')).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: {} }, 'x')).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: {} }, BUILTIN_MCP_NAME)).toBe(true)
    expect(isLegacyChecklist({})).toBe(false)
  })

  it('appends the built-in server once, and lets a user server win', () => {
    const list = mcpServerRows([{ name: 'x', transport: 'http' }])
    expect(list.map((s) => s.name)).toEqual(['x', BUILTIN_MCP_NAME])
    expect(list[1].builtin).toBe(true)

    const sameName = mcpServerRows([{ name: BUILTIN_MCP_NAME, transport: 'http' }])
    expect(sameName).toHaveLength(1)
    expect(sameName[0].transport).toBe('http')
    expect(sameName[0].builtin).toBeUndefined()
  })

  it('honours explicit picked / unpicked lists', () => {
    const servers = mcpServerRows([{ name: 'x', transport: 'stdio' }])
    const agent = { mcpServers: { picked: ['x'], unpicked: [BUILTIN_MCP_NAME] } }
    expect(isMcpServerEnabled(agent, 'x')).toBe(true)
    expect(isMcpServerEnabled(agent, BUILTIN_MCP_NAME)).toBe(false)
    expect(enabledMcpCount(agent, servers)).toBe(1)
  })

  it('converts legacy mode rows on read', () => {
    const servers = mcpServerRows([{ name: 'x', transport: 'stdio' }])
    expect(isLegacyChecklist({ mode: 'all' })).toBe(true)
    expect(enabledMcpCount({ mcpServers: { mode: 'all' } }, servers)).toBe(2)
    expect(enabledMcpCount({ mcpServers: { mode: 'none' } }, servers)).toBe(0)
    // 内置 clawbench 默认开着，所以「只选 x」实际是 2 个服务
    expect(enabledMcpCount({ mcpServers: { mode: 'selected', names: ['x'] } }, servers)).toBe(2)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'selected', names: ['x'] } }, 'x')).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'selected', names: ['x'] } }, 'y')).toBe(false)
  })

  it('keeps the built-in server on by default and off only when the user turns it off', () => {
    expect(isMcpServerEnabled({ mcpServers: { mode: 'all' } }, BUILTIN_MCP_NAME)).toBe(true)
    expect(
      isMcpServerEnabled({ mcpServers: { mode: 'all', builtinDisabled: true } }, BUILTIN_MCP_NAME),
    ).toBe(false)
    expect(
      isMcpServerEnabled({ mcpServers: { mode: 'selected', names: [] } }, BUILTIN_MCP_NAME),
    ).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'none' } }, BUILTIN_MCP_NAME)).toBe(false)
    expect(
      isMcpServerEnabled({ mcpServers: { unpicked: [BUILTIN_MCP_NAME] } }, BUILTIN_MCP_NAME),
    ).toBe(false)
  })

  it('treats app-provided agents like any other agent', () => {
    // The app manifest only seeds the checklist; the agent follows the same
    // default table (built-in on, explicit unpicked off).
    expect(
      isMcpServerEnabled({ sourceApp: 'todo-app', mcpServers: { mode: 'selected', names: ['todo'] } }, BUILTIN_MCP_NAME),
    ).toBe(true)
    expect(
      isMcpServerEnabled({ sourceApp: 'todo-app', mcpServers: { picked: ['todo'], unpicked: ['todo-api'] } }, 'todo-api'),
    ).toBe(false)
  })

  it('includes app servers per ownership rules', () => {
    const scoped = { id: 'todo', mcp: [{ name: 'todo-api', transport: 'stdio' }], agents: [{}] }
    const legacy = { id: 'old', mcp: [{ name: 'old-api', transport: 'http' }] }
    // Ordinary agent: only legacy-app servers are global; a scoped app's
    // servers stay hidden.
    const ordinary = mcpServersWithApps([], [scoped, legacy]).map((s) => s.name)
    expect(ordinary).toContain('old-api')
    expect(ordinary).not.toContain('todo-api')
    expect(ordinary).toContain(BUILTIN_MCP_NAME)
    // App agent: only its OWN app's servers (the backend's appAgentServers does
    // the same) — a legacy app's global servers are not given to app agents.
    const appAgent = mcpServersWithApps([], [scoped, legacy], 'todo').map((s) => s.name)
    expect(appAgent).toContain('todo-api')
    expect(appAgent).not.toContain('old-api')
    // App-provided rows carry their app id (for the badge).
    const row = mcpServersWithApps([], [scoped], 'todo').find((s) => s.name === 'todo-api')
    expect(row?.appId).toBe('todo')
  })

  it('never lists another app\'s servers for an app agent', () => {
    // 后端 appAgentServers 只给应用智能体自己应用的 MCP 服务；老应用（没声明
    // agents）的服务对它也无效，列出来就是个永远不生效的勾选框。
    const mine = { id: 'todo', mcp: [{ name: 'todo-api', transport: 'stdio' }], agents: [{}] }
    const legacy = { id: 'old', mcp: [{ name: 'old-api', transport: 'http' }] }
    const names = mcpServersWithApps([], [mine, legacy], 'todo').map((s) => s.name)
    expect(names).toContain('todo-api')
    expect(names).not.toContain('old-api')
    // 普通智能体仍然能拿到老应用的服务（它是全局的）。
    expect(mcpServersWithApps([], [mine, legacy]).map((s) => s.name)).toContain('old-api')
  })

  it('rejects SSE only for backends flagged as such', () => {
    expect(isMcpTransportSupported({ mcpRejectsSse: true }, 'sse')).toBe(false)
    expect(isMcpTransportSupported({ mcpRejectsSse: false }, 'sse')).toBe(true)
    expect(isMcpTransportSupported({ mcpRejectsSse: true }, 'stdio')).toBe(true)
  })
})
