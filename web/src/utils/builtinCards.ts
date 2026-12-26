// The platform's own chat cards: their specs and how they mount.
//
// An app's card arrives as a declaration in `GET /api/apps/_renderers` plus a JS
// module loaded from the app directory. A BUILT-IN card has neither: it ships
// with the platform, so its spec is written here and its body is an existing
// Vue component wrapped as a `mount(el, ctx)` module (design:
// 「内置任务卡：一起换」). The wrapper is the same shape the app modules
// implement on purpose — the host treats both identically.
//
// The spec values mirror `internal/cardkit`'s builtin table (`builtinSpecs`):
// the server sends the same spec in `_renderers` with `app: "builtin"`, and this
// table is what the frontend can still render when that list has not arrived
// (or when app hosting is off entirely).

import { h, render as renderVNode, type AppContext } from 'vue'
import TaskChatCard from '@/components/chat/TaskChatCard.vue'
import AskCard from '@/components/chat/AskCard.vue'
import HandoffCard from '@/components/chat/HandoffCard.vue'
import type { CardSpec } from '@/utils/renderers'

/** The tag of the scheduled-task card, bound as `card:scheduled-task`. */
export const SCHEDULED_TASK_TAG = 'scheduled-task'

/** The tag of the ask card (a question the model put to the user). */
export const ASK_TAG = 'ask'

/** The tag of the confirm card (a tool call / permission request awaiting a yes). */
export const CONFIRM_TAG = 'confirm'

/** The tag of the workflow handoff card (a step handing over to the next one). */
export const HANDOFF_TAG = 'handoff'

/** The tag of the secret card (the model asking the user for a credential). */
export const SECRET_TAG = 'secret'

/**
 * How a declaration appears in the message stream (design: 「呈现方式」).
 *
 * `inline` (the card default) is a title bar + body in the message stream;
 * `expand` is a one-line pill whose body opens in the detail drawer.
 */
export type CardPresentation = 'inline' | 'expand'

export interface BuiltinCardAttribute {
  name: string
  required?: boolean
  type?: string
}

/**
 * The task record a builtin task card shows. Same shape as one `blockTasks`
 * entry: the chat render batch-fetches the tasks its card blocks point at, and
 * the host hands this block's entry over.
 */
export interface BuiltinTaskEntry {
  taskId?: number
  task?: Record<string, unknown> | null
  loading?: boolean
  deleted?: boolean
}

/** What the host hands a built-in card's `mount`. */
export interface BuiltinCardContext {
  /** The block's payload — the `data` the model wrote, e.g. `{ id: 42 }`. */
  data: Record<string, unknown>
  /** This card's task data, or `{}` before the batch fetch resolves. */
  taskEntry: BuiltinTaskEntry
  /** Agent lookup helpers, injected down the chat render chain. */
  getAgentBackend: (agentId: string) => string
  getAgentName: (agentId: string) => string
  getAgentAvatar: (agentId: string) => string
  /** The reader clicked the card: the host jumps to the task page. */
  select: (taskId: number) => void
  /**
   * Answerable cards (ask): the outcome already recorded for this block.
   * `state` is "" while open; history assembly fills `settled`/`expired`/
   * `cancelled` and the recorded `answers`.
   */
  state?: string
  answers?: Array<{ id: string; selected: string[]; custom?: string }>
  channel?: string
  readOnly?: boolean
  /**
   * Submit an answer batch for this card (POST /api/cards/answer). Resolves when
   * the server accepted it; rejects with `status` on failure (409 = already
   * settled / expired).
   */
  answer?: (answers: Array<{ id: string; selected: string[]; custom?: string }>) => Promise<void>
  /**
   * 这条卡片所在消息属于哪条会话（工作流聚合视图里是节点会话 id）。
   * 交接卡的「进入会话」入口靠它知道自己该跳去哪条会话。
   */
  sessionId?: string
  /** 用户点了卡片里的「进入会话」：宿主按会话 id 跳过去。 */
  openSession?: (sessionId: string) => void
  /**
   * The host component's app context. A component rendered by `render()` gets
   * an empty one, and `useI18n()` inside it would then throw (there is no app
   * to read the symbol from), so the host lends its own.
   */
  appContext?: AppContext
}

export interface BuiltinCardSpec extends Omit<CardSpec, 'app' | 'binding'> {
  tag: string
  /** Marks the card as the platform's own; no app directory, no module file. */
  app: 'builtin'
  title: string
  /** Plain-text template used when the card cannot draw itself (`{{id}}`). */
  fallback: string
  icon: string
  attributes: BuiltinCardAttribute[]
  dataSource?: string
  idField?: string
  /** See `CardPresentation` — carried now, used by the next step. */
  presentation: CardPresentation
  mount: (el: HTMLElement, ctx: BuiltinCardContext) => void | (() => void)
}

/** A Map, not a plain object: the tag comes from the model's payload. */
const BUILTIN_CARDS = new Map<string, BuiltinCardSpec>([
  [
    SCHEDULED_TASK_TAG,
    {
      tag: SCHEDULED_TASK_TAG,
      app: 'builtin',
      title: '定时任务',
      fallback: '已创建定时任务 #{{id}}',
      icon: 'clock',
      attributes: [{ name: 'id', required: true, type: 'number' }],
      // The card carries only the id; the platform fetches the task by it.
      dataSource: 'task',
      idField: 'id',
      presentation: 'inline',
      // The body stays `TaskChatCard.vue` unchanged — it is the card, this is
      // only the component → `mount` adapter.
      mount(el, ctx) {
        const vnode = h(TaskChatCard, {
          task: (ctx.taskEntry.task ?? null) as Record<string, unknown> | null,
          loading: !!ctx.taskEntry.loading,
          deleted: !!ctx.taskEntry.deleted,
          getAgentBackend: ctx.getAgentBackend,
          getAgentName: ctx.getAgentName,
          getAgentAvatar: ctx.getAgentAvatar,
          onSelect: () => ctx.select(Number(ctx.taskEntry.taskId ?? ctx.data.id)),
        })
        if (ctx.appContext) vnode.appContext = ctx.appContext
        renderVNode(vnode, el)
        return () => renderVNode(null, el)
      },
    },
  ],
  [
    ASK_TAG,
    {
      tag: ASK_TAG,
      app: 'builtin',
      title: '提问',
      fallback: '等待你的回答',
      icon: 'ask',
      attributes: [],
      presentation: 'inline',
      // `AskCard.vue` draws the whole card; this is only the component → mount
      // adapter (same shape the task card uses).
      mount(el, ctx) {
        const raw = Array.isArray(ctx.data.questions) ? ctx.data.questions : []
        const questions = (raw as Array<Record<string, unknown>>).map((q, i) => ({
          id: typeof q.id === 'string' && q.id ? q.id : `q${i + 1}`,
          header: typeof q.header === 'string' ? q.header : '',
          question: String(q.question || ''),
          multiSelect: q.multiSelect === true,
          options: Array.isArray(q.options)
            ? (q.options as Array<Record<string, unknown>>).map((o) => ({
                label: String(o.label || ''),
                description: typeof o.description === 'string' ? o.description : '',
              })).filter((o) => o.label !== '')
            : [],
        }))
        const vnode = h(AskCard, {
          questions,
          state: ctx.state || '',
          answers: ctx.answers || [],
          readOnly: !!ctx.readOnly,
          onAnswer: (answers: Array<{ id: string; selected: string[]; custom?: string }>) =>
            ctx.answer ? ctx.answer(answers) : Promise.reject(new Error('answer not available')),
        })
        if (ctx.appContext) vnode.appContext = ctx.appContext
        renderVNode(vnode, el)
        return () => renderVNode(null, el)
      },
    },
  ],
  [
    HANDOFF_TAG,
    {
      tag: HANDOFF_TAG,
      app: 'builtin',
      title: '交接',
      fallback: '已交接给下一步',
      icon: 'handoff',
      attributes: [],
      presentation: 'inline',
      // `HandoffCard.vue` draws the whole card; this is only the component →
      // mount adapter (same shape the ask card uses).
      mount(el, ctx) {
        const routes = Array.isArray(ctx.data.routes)
          ? (ctx.data.routes as unknown[]).map((r) => String(r || '')).filter((r) => r !== '')
          : []
        const vnode = h(HandoffCard, {
          handoff: String(ctx.data.handoff || ''),
          routes,
          state: ctx.state || '',
          readOnly: !!ctx.readOnly,
          sessionId: ctx.sessionId || '',
          onOpenSession: ctx.openSession,
          onAnswer: (answers: Array<{ id: string; selected: string[]; custom?: string }>) =>
            ctx.answer ? ctx.answer(answers) : Promise.reject(new Error('answer not available')),
        })
        if (ctx.appContext) vnode.appContext = ctx.appContext
        renderVNode(vnode, el)
        return () => renderVNode(null, el)
      },
    },
  ],
])

/** The built-in declaration for a tag, or null when the platform has none. */
export function builtinCardFor(tag: string): BuiltinCardSpec | null {
  return BUILTIN_CARDS.get(tag) || null
}

/** Every tag the platform draws itself (used by tests and diagnostics). */
export function builtinCardTags(): string[] {
  return [...BUILTIN_CARDS.keys()]
}
