import { describe, expect, it } from 'vitest'
import {
  BUILTIN_MCP_NAME,
  enabledMcpCount,
  isMcpServerEnabled,
  isMcpTransportSupported,
  mcpServerRows,
  normalizeMcpMode,
} from '@/utils/agentCapabilities'

describe('agentCapabilities', () => {
  it('reads an absent mode as "all"', () => {
    // Zero value = all (model.MCPServerPolicy.Normalized). "none" would turn
    // every server off for an agent that never set a policy.
    expect(normalizeMcpMode(undefined)).toBe('all')
    expect(normalizeMcpMode('')).toBe('all')
    expect(normalizeMcpMode('none')).toBe('none')
    expect(normalizeMcpMode('selected')).toBe('selected')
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

  it('derives enabled servers from the mode', () => {
    const servers = mcpServerRows([{ name: 'x', transport: 'stdio' }])
    expect(enabledMcpCount({ mcpServers: { mode: 'all' } }, servers)).toBe(2)
    expect(enabledMcpCount({ mcpServers: { mode: 'none' } }, servers)).toBe(0)
    // 内置 clawbench 默认开着，所以「只选 x」实际是 2 个服务
    expect(enabledMcpCount({ mcpServers: { mode: 'selected', names: ['x'] } }, servers)).toBe(2)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'selected', names: ['x'] } }, 'x')).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'selected', names: ['x'] } }, 'y')).toBe(false)
  })

  it('keeps the built-in server on by default and off only when the user turns it off', () => {
    // 内置服务不由 mode / names 控制：默认挂上，用户明确取消（builtinDisabled）才不挂。
    expect(isMcpServerEnabled({ mcpServers: { mode: 'all' } }, BUILTIN_MCP_NAME)).toBe(true)
    expect(
      isMcpServerEnabled({ mcpServers: { mode: 'all', builtinDisabled: true } }, BUILTIN_MCP_NAME),
    ).toBe(false)
    expect(
      isMcpServerEnabled({ mcpServers: { mode: 'selected', names: [] } }, BUILTIN_MCP_NAME),
    ).toBe(true)
    expect(isMcpServerEnabled({ mcpServers: { mode: 'none' } }, BUILTIN_MCP_NAME)).toBe(false)
  })

  it('never offers the built-in server to an app-provided agent', () => {
    expect(
      isMcpServerEnabled({ sourceApp: 'todo-app', mcpServers: { mode: 'selected', names: ['todo'] } }, BUILTIN_MCP_NAME),
    ).toBe(false)
  })

  it('rejects SSE only for backends flagged as such', () => {
    expect(isMcpTransportSupported({ mcpRejectsSse: true }, 'sse')).toBe(false)
    expect(isMcpTransportSupported({ mcpRejectsSse: false }, 'sse')).toBe(true)
    expect(isMcpTransportSupported({ mcpRejectsSse: true }, 'stdio')).toBe(true)
  })
})
