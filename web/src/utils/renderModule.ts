// Registry for render declarations + discovery of the built-in families.
//
// Discovery is directory-based on purpose: `web/src/chatRenderers/<family>/index.ts`
// is picked up the moment the directory exists, and removing a tool's rendering
// is removing its directory — no registration list to edit (same rule as
// `dockPluginRuntime.ts` and `settingsFieldMap.ts`). `eager: true` is required:
// rendering is a synchronous call, so a lazy chunk cannot be awaited.
//
// This module is deliberately free of any import of `utils/renderToolDetail.ts`
// or of a family module: it is imported BY renderToolDetail, and families are
// discovered from here, so importing back would close a runtime cycle.

import type { RenderDecl, RenderPresentation } from './renderModuleTypes.ts'
import { registerToolShellMeta } from './toolShellMeta.ts'
import { appLog } from '@/utils/appLog'

/**
 * The shell metadata of a built-in tool, resolved from its declaration only
 * (implementation in the leaf module toolShellMeta.ts). Icons, display names
 * and summaries all ask this first and fall back to their shared table / field
 * chain when the name has no declaration (or the declaration left the field
 * out).
 */
export { resolveToolShellMeta, type ToolShellMeta } from './toolShellMeta.ts'

const TAG = 'renderModule'

/** A tool name split into its MCP server and the tool inside it. */
export interface ParsedToolName {
  server: string
  tool: string
}

/**
 * Split a wire tool name into `{server, tool}` for the two shapes a server
 * comes in: `mcp__<server>__<tool>` (claude / hermes / opencode …) and
 * `<tool> (<server> MCP Server)` (Qoder). Returns null for a bare tool name,
 * which has no server.
 *
 * A malformed prefixed name (`mcp__Bash`, no second separator) is NOT split:
 * guessing the boundary would decide which server owns it.
 */
export function parseToolName(name: string): ParsedToolName | null {
  const raw = (name || '').trim()
  if (!raw) return null
  const prefixed = /^mcp__(.+)$/i.exec(raw)
  if (prefixed) {
    const rest = prefixed[1]
    const sep = rest.indexOf('__')
    if (sep <= 0) return null
    const server = rest.slice(0, sep)
    const tool = rest.slice(sep + 2)
    if (!server || !tool) return null
    return { server, tool }
  }
  const suffixed = /^(.+?)\s*\(\s*(.+?)\s+MCP Server\s*\)$/i.exec(raw)
  if (suffixed) {
    const server = suffixed[2].trim()
    const tool = suffixed[1].trim()
    if (!server || !tool) return null
    return { server, tool }
  }
  return null
}

/**
 * The bare tool name of a built-in binding (`tool:Edit` → `Edit`), or undefined
 * when the binding belongs to a server (`tool:<server>/<tool>`, `tool:*`) or to
 * a card (`card:<tag>`). Only bare built-in names index the built-in table.
 */
export function bareToolNameOfBinding(binding: string): string | undefined {
  const m = /^tool:([^/*]+)$/i.exec(binding)
  const name = m?.[1]?.trim()
  return name ? name : undefined
}

// Every registered declaration, in registration order.
const ALL: RenderDecl[] = []
// `tool:<name>` (lowercased) → declaration. A Map, never a plain object: the
// tool name comes from the agent, and `TOOL_RENDERERS['constructor']` resolved
// to `Object` and was called as a renderer (see utils/toolNames.ts for the same
// trap). The same reason applies to every lookup below.
const BY_TOOL_NAME = new Map<string, RenderDecl>()
// Auto-expanding tool names, lowercased.
const AUTO_EXPAND = new Set<string>()

/**
 * Register declarations. Re-registering a binding replaces the previous
 * declaration (last one wins), which is what makes an override possible later.
 */
export function registerRenderDecls(decls: readonly RenderDecl[]): void {
  for (const decl of decls) {
    ALL.push(decl)
    for (const binding of decl.bindings) {
      const toolName = bareToolNameOfBinding(binding)
      if (!toolName) continue
      const key = toolName.toLowerCase()
      BY_TOOL_NAME.set(key, decl)
      registerToolShellMeta(toolName, decl)
      if (decl.autoExpand) AUTO_EXPAND.add(key)
      else AUTO_EXPAND.delete(key)
    }
  }
}

/** Every registered declaration, in registration order. */
export function renderDecls(): readonly RenderDecl[] {
  return ALL
}

/**
 * Default appearance per binding kind (design: 「呈现方式」): a card is inline
 * in the message stream, a tool call is a pill that opens its body in the
 * drawer. Declarations may state the other; this is only what an unset value
 * means.
 */
export function defaultPresentation(binding: string): RenderPresentation {
  return /^card:/i.test(String(binding || '').trim()) ? 'inline' : 'expand'
}

/**
 * The presentation a binding resolves to: the declaration's own choice when it
 * made one, otherwise the default for that binding kind.
 *
 * Only built-in declarations live in this registry, so a `tool:<server>/<tool>`
 * binding resolves to its kind's default here — an app's declared presentation
 * arrives in `GET /api/apps/_renderers` (see utils/renderers.ts).
 */
export function presentationOf(binding: string): RenderPresentation {
  const toolName = bareToolNameOfBinding(String(binding || '').trim())
  const decl = toolName ? resolveToolDecl(toolName) : undefined
  return decl?.presentation || defaultPresentation(binding)
}

/**
 * Resolve a tool name to its built-in declaration, or undefined.
 *
 * Case-insensitive, like the registries it replaces. A name that carries an MCP
 * server never resolves here: otherwise a server exposing a tool called `Bash`
 * (`mcp__acme__Bash`) would be captured by the built-in Bash renderer.
 */
export function resolveToolDecl(toolName: string): RenderDecl | undefined {
  if (!toolName) return undefined
  if (parseToolName(toolName)) return undefined
  return BY_TOOL_NAME.get(toolName.toLowerCase())
}

/** Whether a tool's detail area auto-expands. Case-insensitive. */
export function isAutoExpandTool(toolName: string): boolean {
  return AUTO_EXPAND.has(toolName.toLowerCase())
}

// ── Discovery ──
// One directory per tool family. A module that exports nothing usable is
// skipped with a log line rather than silently ignored: a typo in the export
// name would otherwise just make a tool render as raw JSON.
const DECL_MODULES = import.meta.glob<{ default?: RenderDecl | RenderDecl[] }>(
  '@/chatRenderers/*/index.ts',
  { eager: true },
)

for (const [path, mod] of Object.entries(DECL_MODULES)) {
  const exported = mod.default
  const decls = Array.isArray(exported) ? exported : exported ? [exported] : []
  if (decls.length === 0) {
    appLog.w(TAG, `render family has no default export: ${path}`)
    continue
  }
  registerRenderDecls(decls)
}
