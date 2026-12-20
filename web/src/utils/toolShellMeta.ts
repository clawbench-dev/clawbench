// Leaf lookup for the shell metadata declared by the built-in render modules.
//
// Populated from `web/src/chatRenderers/*` by utils/renderModule.ts (the
// declarations are the only source), and read through the single resolver
// below. It is a LEAF module (type-only imports) because lightweight consumers
// such as utils/chatBlocks.ts must resolve a declaration's summary without
// pulling the renderer graph (families → markdown renderer etc.) in.

import type { ToolShellMeta } from './renderModuleTypes.ts'

export type { ToolShellMeta } from './renderModuleTypes.ts'

const BY_TOOL_NAME = new Map<string, ToolShellMeta>()

/** Register one tool's declaration metadata. Last registration wins. */
export function registerToolShellMeta(toolName: string, meta: ToolShellMeta): void {
  if (!toolName) return
  BY_TOOL_NAME.set(toolName.toLowerCase(), meta)
}

/** Resolve a bare tool name to its declaration metadata (case-insensitive). */
export function resolveToolShellMeta(toolName: string): ToolShellMeta | undefined {
  if (!toolName) return undefined
  return BY_TOOL_NAME.get(toolName.toLowerCase())
}
