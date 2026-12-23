// The renderer declarations an install has, indexed by BINDING.
//
// One list, three kinds of binding (design: 「解析与优先级」):
//
//   card:<tag>              the model wrote a `cb-card` block (an app's cards[]
//                           or the platform's own built-in card spec)
//   tool:<server>/<tool>    an app's toolRenderers[] entry for one MCP tool
//   tool:<server>/*         the same, for every tool of that server
//
// The browser needs this before it can render anything: a block only carries a
// tag / a tool name and the payload, while "which app draws it and how does it
// appear (inline body vs. collapsed pill)" is runtime data that changes when
// apps are installed or removed — hence `GET /api/apps/_renderers` (the single
// source: `internal/handler/apps_renderers.go`).
//
// Every lookup is a Map, never a plain object: the key comes from the model's
// payload or from the agent's tool name, and `SPECS['constructor']` used to
// resolve to `Object` (see utils/toolNames.ts for the same trap).

import { ref } from 'vue'
import { apiGet } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { builtinCardFor } from '@/utils/builtinCards'
import { loadAppModule } from '@/utils/cardModule'
import { localConfig, setLocalConfig } from '@/composables/useSettingsConfig'
import { parseToolName, presentationOf, resolveToolDecl } from '@/utils/renderModule'
import type {
  RenderDecl,
  RenderPresentation,
  ToolBodyMount,
  ToolRenderCtx,
} from '@/utils/renderModuleTypes'
import { mountHtmlOutput, renderSmartOutput } from '@/utils/toolRenderKit'

const TAG = 'renderers'

/**
 * One card declaration: the fields `internal/cardkit.Spec` sends (names kept
 * verbatim — the index is built straight off them) plus the `binding` the
 * unified list puts on every entry.
 */
export interface CardSpec {
  /** `card:<tag>`. */
  binding: string
  tag: string
  app: string
  title?: string
  fallback?: string
  dataSource?: string
  readPath?: string
  kind?: string
  icon?: string
  entry?: string
  idField?: string
  version?: string
  attributes?: Array<{ name: string; required?: boolean; type?: string }>
  /** How the card appears in the stream (design: 「呈现方式」); `inline` by default. */
  presentation?: RenderPresentation
  /** What the declaring app asked for; the card bridge enforces it. */
  capabilities?: string[]
}

/** One tool declaration from an app's `toolRenderers[]`. */
export interface ToolRendererSpec {
  /** `tool:<server>/<tool>` or `tool:<server>/*`. */
  binding: string
  app: string
  presentation?: RenderPresentation
  entry?: string
  version?: string
}

export type RendererSpec = CardSpec | ToolRendererSpec

/**
 * What the message stream needs to draw a card's shell — resolved from whichever
 * declaration is in force (an app's card wins over the platform's built-in one,
 * the plan's 「解析与优先级」).
 */
export interface CardDecl {
  title: string
  icon: string
  presentation: RenderPresentation
}

/** The binding of a card tag. */
export function cardBinding(tag: string): string {
  return `card:${tag}`
}

/** The binding of one tool of one MCP server (built for error messages too). */
export function toolBinding(server: string, tool: string): string {
  return `tool:${server}/${tool}`
}

let cache: Map<string, RendererSpec> | null = null
let inflight: Promise<Map<string, RendererSpec>> | null = null
let generation = 0

/** Bumps when the installed renderers change; components watch it to reload. */
export const renderersEpoch = ref(0)

/** Drop the cache; the next render loads the current declarations. */
export function invalidateRenderers(): void {
  generation++
  cache = null
  inflight = null
  renderersEpoch.value++
}

/** Whether the declarations have been loaded at least once. */
export function renderersLoaded(): boolean {
  return cache !== null
}

/**
 * Index one response by binding. A binding is normalised to lower case on both
 * sides of every lookup (the registries it replaces are case-insensitive), so a
 * tag the model wrote as `Todo` still finds `card:todo`.
 */
function indexOf(list: RendererSpec[]): Map<string, RendererSpec> {
  const index = new Map<string, RendererSpec>()
  let skipped = 0
  for (const entry of list) {
    if (!entry || typeof entry.binding !== 'string' || !entry.binding.trim()) {
      skipped++
      continue
    }
    index.set(entry.binding.trim().toLowerCase(), entry)
  }
  // A declaration without a binding can never be looked up: say so instead of
  // letting a server-side shape change turn into silently missing renderers.
  if (skipped > 0) {
    appLog.w(TAG, `skipped ${skipped} renderer declaration(s) with no binding`)
  }
  return index
}

/** Load (once) and index the installed renderer declarations. */
export function loadRenderers(): Promise<Map<string, RendererSpec>> {
  if (cache) return Promise.resolve(cache)
  if (inflight) return inflight
  const startedAt = generation
  inflight = (async () => {
    try {
      const resp = await apiGet<{ renderers?: RendererSpec[] }>('/api/apps/_renderers')
      // A newer invalidation owns the cache now; do not let this older
      // response overwrite it.
      if (startedAt !== generation) return cache || new Map()
      cache = indexOf(Array.isArray(resp?.renderers) ? resp.renderers : [])
      return cache
    } catch (err) {
      // 503 = app hosting is off; 401 = a read-only share page. Neither is a
      // failure: there is simply no renderer to use, so the block degrades to
      // its fallback text. Only unexpected errors deserve a line, or every
      // share page view would fill the log.
      const status = (err as { status?: number })?.status
      if (status !== 503 && status !== 401) {
        appLog.w(TAG, 'failed to load renderer declarations', err)
      }
      if (startedAt !== generation) return cache || new Map()
      cache = new Map()
      return cache
    } finally {
      if (startedAt === generation) inflight = null
    }
  })()
  return inflight
}

/** Synchronous lookup by exact binding; null until the list has loaded. */
export function getRendererByBinding(binding: string): RendererSpec | null {
  const key = String(binding || '').trim().toLowerCase()
  if (!key) return null
  return cache?.get(key) || null
}

/** The card declaration for a tag, or null when nothing declares it. */
export function getCardSpec(tag: string): CardSpec | null {
  const key = String(tag || '').trim()
  if (!key) return null
  const spec = getRendererByBinding(cardBinding(key))
  return spec && (spec as CardSpec).tag ? (spec as CardSpec) : null
}

/**
 * The tool renderer for a wire tool name, following the design's resolution
 * order: `tool:<server>/<tool>` first, then the server wildcard
 * `tool:<server>/*`.
 *
 * A name that carries an MCP server never falls back to a bare `tool:<name>`
 * entry, and a bare name never matches a server wildcard: the server is
 * unknown there, so applying "every tool of acme" to a bare `deploy` would be
 * guessing (design: 「解析与优先级」, rules 1 and 2). The built-in tool table is
 * NOT consulted here — it lives in utils/renderModule.ts and only ever answers
 * for names that carry no server.
 *
 * App-declared entries only. `resolveToolRender` below is the entry point the
 * UI uses; it adds the built-in step and honours the per-renderer switch.
 */
export function resolveToolRenderer(toolName: string): ToolRendererSpec | null {
  const raw = String(toolName || '').trim()
  if (!raw) return null
  const parsed = parseToolName(raw)
  if (parsed) {
    const exact = toolBinding(parsed.server, parsed.tool)
    if (!isRendererDisabled(exact)) {
      const hit = getRendererByBinding(exact)
      if (hit) return hit as ToolRendererSpec
    }
    const wildcard = toolBinding(parsed.server, '*')
    if (!isRendererDisabled(wildcard)) {
      const hit = getRendererByBinding(wildcard)
      if (hit) return hit as ToolRendererSpec
    }
    return null
  }
  const bare = getRendererByBinding(`tool:${raw}`) as ToolRendererSpec | null
  if (!bare || isRendererDisabled(bare.binding)) return null
  return bare
}

// ── Per-renderer switch (design: 「界面要改什么」3) ──
//
// A pure UI preference, so it lives in `localConfig` (localStorage on this
// device) and never in config.yaml: which renderers a reader wants is how this
// screen draws a transcript, not how the server behaves. A binding listed here
// is skipped during resolution and the block falls to the next level.
//
// The keys are the RESOLVED bindings (`tool:acme/deploy`, `tool:acme/*`), so
// switching off one entry of an app's toolRenderers[] disables exactly that
// entry.
const DISABLED_RENDERERS_KEY = 'disabledRenderers'

/**
 * The bindings the reader switched off, lower-cased for comparison.
 *
 * `localConfig` is read through a cast on purpose: several settings tests mock
 * `@/composables/useSettingsConfig` with a partial factory that has no
 * `localConfig`, and the resolver runs on those screens too. A missing store
 * means "nothing is switched off", never a crash.
 */
export function disabledRendererBindings(): string[] {
  const raw = (localConfig as { disabledRenderers?: unknown } | undefined)?.disabledRenderers
  if (!Array.isArray(raw)) return []
  return raw
    .filter((b): b is string => typeof b === 'string')
    .map((b) => b.trim().toLowerCase())
    .filter(Boolean)
}

/** Whether one binding is switched off. Case-insensitive. */
export function isRendererDisabled(binding: string): boolean {
  const key = String(binding || '').trim().toLowerCase()
  if (!key) return false
  return disabledRendererBindings().includes(key)
}

/**
 * Switch one binding on or off. Takes effect immediately: the epoch bump makes
 * every host re-read the resolutions it already drew (no page reload).
 */
export function setRendererDisabled(binding: string, disabled: boolean): void {
  const key = String(binding || '').trim().toLowerCase()
  if (!key) return
  const current = disabledRendererBindings()
  const next = disabled
    ? (current.includes(key) ? current : [...current, key])
    : current.filter((b) => b !== key)
  if (next.length === current.length && current.every((b, i) => next[i] === b)) return
  setLocalConfig(DISABLED_RENDERERS_KEY, next)
  renderersEpoch.value++
}

/** Whether any declared renderer belongs to this MCP server (MCP settings badge). */
export function serverHasAppRenderer(server: string): boolean {
  const name = String(server || '').trim().toLowerCase()
  if (!name || !cache) return false
  for (const key of cache.keys()) {
    const m = /^tool:([^/]+)\/.+$/.exec(key)
    if (m && m[1] === name) return true
  }
  return false
}

/**
 * The ONE resolution entry for a `tool_use` block (design: 「解析与优先级」).
 *
 * | 块                                  | 试的顺序                                        |
 * |-------------------------------------|-------------------------------------------------|
 * | 能解析出 `(server, tool)`            | ① 应用 `tool:<server>/<tool>` ② 应用 `tool:<server>/*` |
 * | 裸名（无服务器）                     | ① 内置表 `tool:<name>` ② 应用点名的 `tool:<name>`      |
 *
 * "解析出服务器之后内置表不参与" is why the bare branch is the only one that
 * consults `resolveToolDecl`: otherwise a server exposing a tool called `Bash`
 * (`mcp__acme__Bash`) would be captured by the built-in Bash renderer. A bare
 * name never reaches a server wildcard (rule 2), and every lookup is a Map, so
 * `constructor` / `__proto__` resolve to nothing (rule 3).
 *
 * `null` means "no declaration": the block keeps its default rendering (a pill
 * whose drawer body is the JSON fallback). A switched-off declaration is
 * skipped and the next level is tried — app → built-in → nothing.
 */
export function resolveToolRender(toolName: string): ResolvedToolRenderer | null {
  const raw = String(toolName || '').trim()
  if (!raw) return null
  if (parseToolName(raw)) {
    // ① + ②: app declarations only; the built-in table never answers here.
    const spec = resolveToolRenderer(raw)
    return spec ? appToolRenderer(spec) : null
  }
  // ① built-in table
  const decl = resolveToolDecl(raw)
  if (decl) {
    const binding = decl.bindings.find((b) => b.toLowerCase() === `tool:${raw}`.toLowerCase()) || `tool:${raw}`
    if (!isRendererDisabled(binding)) return builtinToolRenderer(binding, decl)
  }
  // ② an app that named this exact tool (no server wildcard: there is no server)
  const spec = resolveToolRenderer(raw)
  return spec ? appToolRenderer(spec) : null
}

/**
 * What a `tool_use` block resolves to: a built-in declaration or an app module.
 */
export interface ResolvedToolRenderer {
  /** `'builtin'` or the declaring app's id. */
  source: string
  /** The declaring app ('' for the built-in table). */
  app: string
  /** Every entry carries its binding, which is also the switch's key. */
  binding: string
  presentation: RenderPresentation
  /** The built-in declaration behind this entry (absent for app modules). */
  decl?: RenderDecl
  /**
   * Draw the tool call's BODY into `el`. Built-in declarations wrap their
   * string renderer with the kit adapter and run synchronously; app modules
   * load their JS module through the shared loader and may resolve with a
   * cleanup function. A load failure or a module without `mount` rejects, so
   * the host can show its fallback.
   */
  mount?: (el: HTMLElement, ctx: ToolRenderCtx) => void | (() => void) | Promise<void | (() => void)>
  /**
   * Draw the tool RESULT body into `el` (the platform output section).
   * Built-in declarations always have one: their declared `mountOutput`, or
   * the shared smart-output builder when the declaration has none. App
   * modules draw the whole body through `mount` (and read `ctx.item.output`),
   * so they leave this unset.
   */
  mountOutput?: ToolBodyMount
}

function builtinToolRenderer(binding: string, decl: RenderDecl): ResolvedToolRenderer {
  return {
    source: 'builtin',
    app: 'builtin',
    binding,
    presentation: decl.presentation || presentationOf(binding),
    decl,
    mount: decl.mount,
    mountOutput: decl.mountOutput || mountHtmlOutput(renderSmartOutput),
  }
}

function appToolRenderer(spec: ToolRendererSpec): ResolvedToolRenderer {
  const entry = spec.entry || 'tool.js'
  const app = spec.app || ''
  const version = spec.version || ''
  return {
    source: app,
    app,
    binding: spec.binding,
    // A tool binding defaults to `expand` (a pill that opens the drawer); the
    // declaration's own `presentation` wins when it states one.
    presentation: spec.presentation || presentationOf(spec.binding),
    mount: (el, ctx) => {
      const url = `/api/apps/${encodeURIComponent(app)}/ui/${entry}${version ? `?v=${encodeURIComponent(version)}` : ''}`
      return loadAppModule<ToolRenderCtx>(url).then((mod) => {
        if (typeof mod?.mount !== 'function') throw new Error('tool render module has no mount()')
        return mod.mount(el, ctx)
      })
    },
  }
}

/**
 * The declaration that governs a card's shell: an app's `card:<tag>` wins, and
 * the platform's built-in spec takes over when no app declares the tag.
 */
export function resolveCardDecl(tag: string): CardDecl | null {
  const key = String(tag || '').trim()
  if (!key) return null
  const appSpec = getCardSpec(key)
  const builtin = builtinCardFor(key)
  const useBuiltin = !!builtin && (!appSpec || appSpec.app === 'builtin')
  const decl = useBuiltin ? builtin : appSpec
  if (!decl) return null
  return {
    title: decl.title || key,
    icon: decl.icon || '',
    // Cards default to `inline` (a card's content is the point); the switch to
    // a pill has to be declared.
    presentation: decl.presentation || presentationOf(cardBinding(key)),
  }
}
