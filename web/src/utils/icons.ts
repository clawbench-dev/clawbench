import type { Component } from 'vue'
import { localizedToolName } from './toolNames'
import { bareToolNameOfBinding, renderDecls, resolveToolShellMeta, type ToolShellMeta } from './renderModule'
import {
  // Card shell icons (a declared card picks one of these by name)
  Box, Clock,
  // Fallback
  Wrench as WrenchFallback,
} from 'lucide-vue-next'

/**
 * Tool icon mapping: tool name -> { icon: LucideComponent, category: string }
 * Category values drive the CSS color system via [data-category] selectors in ContentBlocks.vue
 *
 * DERIVED, not hand-written: every entry comes from the `icon` / `category`
 * fields of the built-in render declarations in `web/src/chatRenderers/*`
 * (design: 「内置渲染模块」). A new built-in tool gets its icon from its own
 * declaration; there is no second table to update here.
 */
export interface ToolIconEntry {
  icon: Component
  category: string
}

export const TOOL_ICONS: Record<string, ToolIconEntry> = {}

export const FALLBACK_TOOL_ICON: ToolIconEntry = { icon: WrenchFallback, category: 'fallback' }

/**
 * One entry object per declaration, so `getToolIcon(name)` and
 * `TOOL_ICONS[name]` return the SAME object (the lookup is memoized by
 * reference; components rely on the stable identity).
 */
const ENTRY_BY_META = new WeakMap<ToolShellMeta, ToolIconEntry>()

function iconEntryOf(meta: ToolShellMeta): ToolIconEntry {
  let entry = ENTRY_BY_META.get(meta)
  if (!entry) {
    entry = { icon: meta.icon ?? FALLBACK_TOOL_ICON.icon, category: meta.category || 'fallback' }
    ENTRY_BY_META.set(meta, entry)
  }
  return entry
}

for (const decl of renderDecls()) {
  for (const binding of decl.bindings) {
    const name = bareToolNameOfBinding(binding)
    if (!name) continue
    TOOL_ICONS[name] = iconEntryOf(decl)
  }
}

/**
 * The header icon of a declared card, by its `icon` name.
 *
 * A card names an icon instead of carrying one; a name the platform does not
 * know falls back to the generic card glyph rather than to an empty slot. The
 * one source for both hosts (the inline card and the detail drawer's header).
 */
export function cardIconFor(iconName?: string) {
  return iconName === 'clock' ? Clock : Box
}

/**
 * Known Agent sub-type names that should use the Agent icon/category.
 * ACP ToolCallUpdate may set block.name to the sub-type title (e.g. "Explore")
 * instead of the canonical "Agent". Without this mapping, the frontend falls
 * back to the wrench icon. These names always render with Bot icon + agent category.
 */
const AGENT_SUBTYPE_NAMES = new Set([
  'explore', 'plan', 'general-purpose', 'general', 'claude',
  'code-reviewer', 'statusline-setup', 'fork',
  // OpenCode 2.x's delegation tool; older stored blocks still carry this name
  // verbatim, so the icon must resolve even without the backend remap.
  'subagent', 'sub agent', 'sub-agent',
])

/** Tool names that are the Agent delegation card (all backends' spellings). */
const AGENT_FAMILY_NAMES = new Set(['agent', 'task', 'subagent', 'sub agent', 'sub-agent'])

/** Whether a tool name belongs to the Agent delegation family. */
export function isAgentFamilyToolName(name?: string): boolean {
  return !!name && AGENT_FAMILY_NAMES.has(name.toLowerCase())
}

/** Look up tool icon by name (case-insensitive), with Agent sub-type fallback */
export function getToolIcon(name: string) {
  const safeName = name || ''
  if (!safeName) return FALLBACK_TOOL_ICON
  // Ask the declaration first (design: the declaration owns the shell metadata);
  // any name without one falls back to the Agent sub-type rule then the wrench.
  const meta = resolveToolShellMeta(safeName)
  if (meta) return iconEntryOf(meta)
  const lower = safeName.toLowerCase()
  // Unrecognized name that is a known Agent sub-type → use Agent icon/category
  if (AGENT_SUBTYPE_NAMES.has(lower)) {
    return TOOL_ICONS['Agent']
  }
  return FALLBACK_TOOL_ICON
}

/**
 * Card titles for the task-management tool family live in utils/toolNames.ts
 * together with every other known tool name (the lookup there is the single
 * source). Re-exported from here because this module was their original home
 * and remains the import site the icon/name guards use.
 */
export { TASK_TOOL_TITLE_KEYS } from './toolNames'

/**
 * Return the display name for a tool call block.
 *
 * Priority (design: 「覆盖顺序」): the declaration's `title` rule → the
 * pre-extracted `display_name` on the block → the built-in name table →
 * the raw wire name. Agent-family tools state their own subagent-type rule as
 * the declaration's title, so it is part of the first step.
 */
export function toolDisplayName(name: string, input?: Record<string, unknown>, displayName?: string): string {
  const safeName = name || ''
  const declared = safeName ? resolveToolShellMeta(safeName)?.title?.(input) : ''
  if (declared) return declared
  // Prefer pre-extracted display_name from slim SSE/DB
  if (displayName) return displayName
  const lower = safeName.toLowerCase()
  // Agent-family tools: show the sub-agent type instead of the generic label.
  // OpenCode 2.x uses `subagent` + an `agent` input field (v1/Claude use `task`/
  // `agent` + `subagent_type`), so both shapes resolve here.
  if (AGENT_FAMILY_NAMES.has(lower)) {
    const raw = input?.subagent_type || input?.agent || input?.mode
    if (raw) {
      const s = String(raw)
      return s.charAt(0).toUpperCase() + s.slice(1)
    }
    if (lower !== 'agent' && lower !== 'task') return localizedToolName('Agent')
  }
  // Known tools show what they DO ("Run command", "Read file"), not the wire
  // name the backend happens to use. Unknown names (custom ACP / MCP tools)
  // fall through unchanged.
  return localizedToolName(safeName)
}
