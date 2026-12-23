import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { nextTick, reactive } from 'vue'
import { createI18n } from 'vue-i18n'

// The platform's one tool-detail loader. Record what the chat list asks for:
// the point of these tests is WHO fetches and WHEN (an inline tool card used to
// stay on its empty state until the next message rebuilt the list).
const ensureCalls: Array<Record<string, unknown>> = []
vi.mock('@/composables/useToolCallDetail', () => ({
  ensureToolCallDetail: (opts: Record<string, unknown>) => {
    ensureCalls.push(opts)
    return Promise.resolve(undefined)
  },
  getToolCallDetail: () => undefined,
  toolCallDetailKey: (msgId: any, toolId: any) => `${msgId}:${toolId}`,
}))

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(async () => ({
    renderers: [
      {
        binding: 'tool:todo/list_todos',
        app: 'todo-app',
        presentation: 'inline',
        entry: 'tool-list.js',
        version: '1',
      },
    ],
  })),
}))

vi.mock('@/stores/app.ts', () => ({
  store: { state: reactive({ tasks: [] as unknown[], projectRoot: '/proj' }) },
}))

vi.mock('@/composables/useHostApps', () => ({
  useHostApps: () => ({ apps: { value: [] } }),
}))

// Keep the heavy sub-renders out: this test is about the fetch trigger only.
vi.mock('@/components/chat/ToolRenderHost.vue', () => ({
  default: { name: 'ToolRenderHost', template: '<div class="tool-render-host-stub" />' },
}))
vi.mock('@/components/chat/CardHost.vue', () => ({
  default: { name: 'CardHost', template: '<div class="card-host-stub" />' },
}))
vi.mock('@/components/chat/RichTextBlock.vue', () => ({
  default: { name: 'RichTextBlock', template: '<div class="rich-text-stub" />' },
}))

import ContentBlocks from '@/components/chat/ContentBlocks.vue'
import { invalidateRenderers } from '@/utils/renderers'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: {} } })

function mountBlocks(props: Record<string, unknown> = {}) {
  return mount(ContentBlocks, {
    props: {
      blocks: [],
      msgId: 'msg-1',
      sessionId: 'sess-1',
      renderTextBlock: (text: string) => `<p>${text}</p>`,
      formatToolInput: () => '',
      toolCallSummary: () => '',
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

describe('ContentBlocks — inline tool detail trigger', () => {
  beforeEach(() => {
    ensureCalls.length = 0
    invalidateRenderers()
  })

  it('asks for the detail of a slim inline tool block when it appears, and forces a refresh when it turns done', async () => {
    // Slim block: identity/status only — no input, no output (they live in
    // chat_tool_calls). The app declared this tool to render INLINE, so its
    // module needs the record to draw anything.
    const wrapper = mountBlocks({
      blocks: [{ type: 'tool_use', name: 'mcp__todo__list_todos', id: 'call-1', done: false, status: 'running' }],
    })
    await flushPromises()
    await flushPromises()

    const first = ensureCalls.filter((c) => c.toolId === 'call-1')
    expect(first.length).toBeGreaterThanOrEqual(1)
    expect(first[0]).toMatchObject({ msgId: 'msg-1', toolId: 'call-1', sessionId: 'sess-1' })
    expect(first[0].force).toBeFalsy()

    // The tool finishes: the cached copy may be a half answer, so the platform
    // must ask again with force — this is the moment that used to be missed.
    ensureCalls.length = 0
    await wrapper.setProps({
      blocks: [{ type: 'tool_use', name: 'mcp__todo__list_todos', id: 'call-1', done: true, status: 'success' }],
    })
    await nextTick()
    await flushPromises()

    const second = ensureCalls.filter((c) => c.toolId === 'call-1')
    expect(second.length).toBeGreaterThanOrEqual(1)
    expect(second.some((c) => c.force === true)).toBe(true)
  })

  it('never fetches for the platform interactive cards (their payload rides on the block)', async () => {
    mountBlocks({
      blocks: [
        {
          type: 'tool_use', name: 'AskUserQuestion', id: 'ask-1', done: false,
          input: { questions: [{ question: 'Q', options: [{ label: 'A' }] }] },
        },
        {
          type: 'tool_use', name: 'PermissionApproval', id: 'perm-1', done: false,
          input: { toolName: 'Bash', options: [{ name: 'Allow', kind: 'allow_once', optionId: 'a1' }] },
        },
      ],
    })
    await flushPromises()
    await flushPromises()
    expect(ensureCalls.filter((c) => c.toolId === 'ask-1' || c.toolId === 'perm-1')).toEqual([])
  })
})
