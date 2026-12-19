/**
 * Per-agent capability facts shared by the summary rows and the drawers.
 *
 * The MCP checklist itself lives on the agent record; the server definitions
 * live in the global settings. Both the page (summary text) and the drawer (the
 * checklist) need the same merged list and the same "is it ticked" reading, so
 * they read it from here instead of each keeping a copy.
 */

export const BUILTIN_MCP_NAME = 'clawbench'

/** Capability identifiers, mirroring model.CapFSRead / CapFSWrite / CapExec. */
export const CAP_FS_READ = 'fs.read'
export const CAP_FS_WRITE = 'fs.write'
export const CAP_EXEC = 'exec'

export interface ToolPolicyLike {
  allow?: string[]
}

/**
 * The tool capabilities actually granted, with the closure the server applies.
 *
 * Mirrored here (rather than only on the server) because three separate places
 * ask the same question: the grant editor's tick boxes, its "N granted" footer
 * and the settings page's summary row. Two of them saying "write" while the
 * third says "read" was possible before this lived in one function.
 */
export function grantedToolCaps(policy: ToolPolicyLike | null | undefined): string[] {
  const have = new Set(policy?.allow ?? [])
  if (have.has(CAP_EXEC)) {
    have.add(CAP_FS_WRITE)
    have.add(CAP_FS_READ)
  }
  if (have.has(CAP_FS_WRITE)) have.add(CAP_FS_READ)
  return [CAP_FS_READ, CAP_FS_WRITE, CAP_EXEC].filter((c) => have.has(c))
}

/** i18n key of each tool capability's label (in grant order). */
export const TOOL_CAP_LABEL_KEYS: Record<string, string> = {
  [CAP_FS_READ]: 'settings.items.toolPolicyRead',
  [CAP_FS_WRITE]: 'settings.items.toolPolicyWrite',
  [CAP_EXEC]: 'settings.items.toolPolicyExec',
}

export interface McpServerRow {
  name: string
  transport: string
  /** Built-in server (in-process); not stored in settings, added here. */
  builtin?: boolean
  /** Installed app that brings this server (app-provided). */
  appId?: string
}

/** 一份勾选清单：显式勾上的、显式取消的。两边都没写 → 按默认表（勾上）。 */
export interface McpChecklist {
  picked?: string[]
  unpicked?: string[]
  /** 旧格式字段，只用来读老数据（换算规则见 ServerPicked）。 */
  mode?: string
  names?: string[]
  builtinDisabled?: boolean
}

export interface McpPolicyAgent {
  mcpServers?: McpChecklist
  mcpRejectsSse?: boolean
  mcpAttachesAsync?: boolean
  mcpUnsupportedBackend?: boolean
  sourceApp?: string
}

/**
 * Whether the checklist has this server ticked.
 *
 * 与后端 model.ServerPicked 同一套规则：
 *   1. 显式勾上 → 勾；
 *   2. 显式取消 → 不勾；
 *   3. 两边都没写 → 默认勾（ClawBench 内置、应用自带、你主动加的全局服务都算
 *      「主动加的」，新加的自动勾上）。
 *
 * 旧数据（mode / names / builtinDisabled）按原语义换算：all = 全勾、none = 全不勾、
 * selected = 只勾 names 里的。
 */
export function isMcpServerEnabled(agent: McpPolicyAgent | null | undefined, name: string): boolean {
  const c = agent?.mcpServers
  if ((c?.picked ?? []).includes(name)) return true
  if ((c?.unpicked ?? []).includes(name)) return false
  if (isLegacyChecklist(c)) {
    const mode = c?.mode === 'none' || c?.mode === 'selected' ? c.mode : 'all'
    if (mode === 'none') return false
    // 内置服务在旧语义里由 builtinDisabled 单独控制，不看 mode / names。
    if (name === BUILTIN_MCP_NAME) return c?.builtinDisabled !== true
    if (mode === 'selected') return (c?.names ?? []).includes(name)
    return true
  }
  return true
}

/** 这一行是否还带着旧格式字段（换算用）。新数据三个字段都是空的。 */
export function isLegacyChecklist(c: McpChecklist | null | undefined): boolean {
  if (!c) return false
  return Boolean(c.mode) || (c.names?.length ?? 0) > 0 || c.builtinDisabled === true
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

/** App-provided servers, as exposed by /api/apps (name + transport only). */
export interface McpAppSource {
  id: string
  mcp?: Array<{ name: string; transport: string }>
  /** Non-empty = the app declares agents, so its servers are scoped to them. */
  agents?: unknown[]
}

/**
 * The full checklist candidate list for one agent: built-in + global servers +
 * app-provided servers visible to this agent.
 *
 * 应用归属规则与后端一致：声明了 agents 的应用，它的 MCP 服务只给该应用的智能体；
 * 没声明 agents 的老应用，它的服务进全局清单，对所有智能体可见。
 */
export function mcpServersWithApps(
  raw: unknown,
  apps: McpAppSource[],
  sourceApp?: string,
): McpServerRow[] {
  const rows = mcpServerRows(raw)
  const seen = new Set(rows.map((r) => r.name))
  for (const app of apps) {
    // 应用智能体只拿自己应用的 MCP 服务（后端 appAgentServers 就是这么过滤的）：
    // 老应用（没声明 agents）的服务对它也无效，列出来就是个永远不生效的勾选框。
    if (sourceApp && app.id !== sourceApp) continue
    const scoped = (app.agents?.length ?? 0) > 0
    if (scoped && app.id !== sourceApp) continue
    for (const m of app.mcp ?? []) {
      if (seen.has(m.name)) continue
      seen.add(m.name)
      rows.push({ name: m.name, transport: m.transport, appId: app.id })
    }
  }
  return rows
}

/** How many servers the checklist actually turns on. */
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
