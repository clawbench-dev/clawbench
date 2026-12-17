/**
 * Per-agent capability facts shared by the summary rows and the drawers.
 *
 * The MCP policy itself lives on the agent record; the server definitions live
 * in the global settings. Both the page (summary text) and the drawer (the
 * checklist) need the same merged list and the same "what does the zero value
 * mean" reading, so they read it from here instead of each keeping a copy.
 */

export const BUILTIN_MCP_NAME = 'clawbench'

export interface McpServerRow {
  name: string
  transport: string
  /** Built-in server (in-process); not stored in settings, added here. */
  builtin?: boolean
}

export type McpPolicyMode = 'all' | 'none' | 'selected'

export interface McpPolicyAgent {
  mcpServers?: { mode?: string; names?: string[]; builtinDisabled?: boolean }
  mcpRejectsSse?: boolean
  mcpAttachesAsync?: boolean
  mcpUnsupportedBackend?: boolean
  sourceApp?: string
}

/**
 * The zero value means "all" (see model.MCPServerPolicy.Normalized). Reading it
 * as "none" would show the wrong mode for an agent that never set one.
 */
export function normalizeMcpMode(mode: string | undefined): McpPolicyMode {
  return mode === 'none' || mode === 'selected' ? mode : 'all'
}

/**
 * The global server list plus the built-in one. The built-in server is not
 * stored in settings, so it is appended here — unless the user configured a
 * server with the same name, in which case theirs wins (the backend resolves a
 * same-named server the same way).
 */
export function mcpServerRows(raw: unknown): McpServerRow[] {
  const list = Array.isArray(raw) ? (raw as McpServerRow[]) : []
  if (list.some((s) => s.name === BUILTIN_MCP_NAME)) return list
  return [...list, { name: BUILTIN_MCP_NAME, transport: 'stdio', builtin: true }]
}

/** Whether a server is on under the agent's policy (the drawer's tick state). */
export function isMcpServerEnabled(agent: McpPolicyAgent | null | undefined, name: string): boolean {
  const mode = normalizeMcpMode(agent?.mcpServers?.mode)
  if (mode === 'none') return false
  if (name === BUILTIN_MCP_NAME) {
    // 内置服务默认挂上（应用自带的智能体除外），只有用户明确取消才关。
    // 它不由 mode / names 控制：这两个字段管的是用户配置的全局服务。
    if (agent?.sourceApp) return false
    return agent?.mcpServers?.builtinDisabled !== true
  }
  if (mode === 'all') return true
  return (agent?.mcpServers?.names ?? []).includes(name)
}

/** How many servers the policy actually turns on. */
export function enabledMcpCount(agent: McpPolicyAgent | null | undefined, servers: McpServerRow[]): number {
  return servers.filter((s) => isMcpServerEnabled(agent, s.name)).length
}

/**
 * SSE was measured per backend, not assumed: some backends fail session/new
 * outright on an sse server. Flag-driven so a new backend only declares it in
 * its Go spec.
 */
export function isMcpTransportSupported(agent: McpPolicyAgent | null | undefined, transport: string): boolean {
  if (transport === 'sse') return agent?.mcpRejectsSse !== true
  return true
}
