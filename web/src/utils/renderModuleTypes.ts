// The rendering-module CONTRACT, type-only.
//
// Kept in its own file so `utils/renderModule.ts` (the registry) and
// `web/src/chatRenderers/<family>/index.ts` (the declarations) can share it
// without any runtime import between them — a type-only import is erased, so
// it cannot close a cycle.
//
// Shape follows `docs/plans/2026-12-19-tool-render-plugin-design.md`
// ("统一模型"): one declaration binds an implementation to something
// renderable and says how it appears (inline body vs. collapsed pill). The
// platform draws the shell; the module only draws the body.

import type { ToolInput } from '@/utils/toolRenderKit.ts'
import type { CardCapabilities } from '@/utils/cardCapabilities.ts'
import type { CardContext } from '@/utils/cardModule.ts'

/** How a declaration appears in the message stream (design: 「呈现方式」). */
export type RenderPresentation = 'inline' | 'expand'

/**
 * Extra block-level context handed to a declaration's `renderInput`.
 *
 * Declared here (not in utils/renderToolDetail.ts) because the family modules
 * need the shape without importing the aggregator; renderToolDetail re-exports
 * it under the same name, so the renderer-facing import is unchanged.
 */
export interface ToolBlockCtx {
  done?: boolean
  status?: string
  output?: string
  /**
   * Stable identity of the ask card this input belongs to, written into the
   * rendered markup as `data-ask-key`. The card body is rendered through
   * `v-html`, so without a key there is no way to associate a freshly-rebuilt
   * card with the answer state the user already entered (see
   * askQuestionState.ts). Callers that render an AskUserQuestion card must
   * supply it; other tools ignore it.
   */
  askKey?: string
}

/**
 * Extra context handed to a declaration's `renderOutput`.
 *
 * `input` exists because some results only make sense next to their request:
 * ViewImage's result is a (clipped) image payload whose preview has to be
 * loaded from the input's `image_path`.
 */
export interface ToolOutputCtx {
  input?: ToolInput
}

/** What a declaration may render. */
export interface RenderDecl {
  /**
   * What this declaration is bound to, e.g. `['tool:Edit', 'tool:MultiEdit']`.
   * `tool:<name>` is a built-in tool (no server); `tool:<server>/<tool>` /
   * `tool:<server>/*` and `card:<tag>` arrive with the app-declared bindings.
   * Every lookup is case-insensitive.
   */
  bindings: string[]
  /** Default appearance; `expand` for `tool:` bindings, `inline` for `card:`. */
  presentation?: RenderPresentation
  /** Auto-expand the detail area on render (today: the two inline cards). */
  autoExpand?: boolean
  /** Draw the BODY of the tool invocation (its input). */
  renderInput?: (input: ToolInput, ctx?: ToolBlockCtx) => string
  /** Draw the body of the tool RESULT. */
  renderOutput?: (output: string, ctx?: ToolOutputCtx) => string
  /**
   * Handle a click inside the rendered body. Returns true when the event was
   * consumed. Same contract as `registerToolActionHandler`.
   */
  onAction?: (event: Event, emit: (type: string, payload?: unknown, detail?: unknown) => void) => boolean
  /**
   * Shell metadata. DECLARED BUT NOT WIRED YET: the display name, summary and
   * icon still come from `utils/toolNames.ts`, `utils/chatBlocks.ts` and
   * `utils/icons.ts`; a later step of the plan resolves these first and falls
   * back to those tables (design: 「覆盖顺序」).
   */
  icon?: string
  category?: string
  title?: string
  summary?: string
}

// ── What a TOOL render module gets (design: 「模块拿到的上下文」) ──
//
// A card module's context is `CardContext` (utils/cardModule.ts); a tool
// module's is the same shape with the card record replaced by the tool call.
// `ctx.item` is the unified view of "the thing being rendered" — a card module
// will migrate to it later, tool modules start there.

/** The rendered tool call, as a module sees it. */
export interface ToolRenderItem {
  kind: 'tool'
  /** The wire tool name, verbatim (case kept): `mcp__acme__deploy`. */
  name: string
  /** The display name the platform resolved for the shell. */
  title: string
  /** The one-line summary the platform resolved for the shell. */
  summary: string
  /** The tool's input object (empty object when it has none yet). */
  data: Record<string, unknown>
  /**
   * The tool's result text. MAY ARRIVE LATE: the detail drawer fetches it after
   * opening, so the host remounts the module the moment it lands. Read it as
   * "undefined = not fetched yet", never as "the tool produced nothing".
   */
  output?: string
  /** '' | 'error' | 'interrupted' — the verdict, same field the shell shows. */
  status?: string
  done?: boolean
  durationMs?: number
  toolCallId?: string
}

/** Everything a tool render module receives in `mount(el, ctx)`. */
export interface ToolRenderCtx {
  /** Who brought the module: `'builtin'` or the declaring app's id. */
  source: string
  /** The declaring app's id ('' for a built-in declaration). */
  app: string
  appKind: 'hosted' | 'frontend' | ''
  /** e.g. `tool:acme/deploy`, `tool:acme/*`. */
  binding: string
  item: ToolRenderItem
  theme: 'dark' | 'light'
  locale: string
  uiScale: number
  /**
   * The same capability bridge a card gets, checked against what the declaring
   * app declared in its manifest: calling one it did not declare throws.
   */
  capabilities: CardCapabilities
  /**
   * The same shell bridge a card gets (`CardContext['host']`). Two verbs are
   * meaningless for a tool and throw with a clear message instead of pretending:
   * `readCard` (a tool call has no card record behind its id) and `act` (a card
   * action is recorded against a card block's id).
   */
  host: CardContext['host']
}
