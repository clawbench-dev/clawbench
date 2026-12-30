import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { defineComponent, h, nextTick, reactive, ref } from 'vue'
import { _resetChatRowIdentityForTest } from '@/utils/chatRowIdentity'

/**
 * Regression: sending a message must patch the transcript in place.
 *
 * The optimistic user bubble starts with a transient string id, adopts its
 * numeric DB id, moves to its conversational slot, and is then replaced by a
 * fresh snapshot object from the DB. All three steps must keep the SAME DOM
 * node and the SAME list container; only a genuine row replacement (a key
 * vanishing at the same length) may rebuild the container.
 *
 * jsdom has no compositor, but Vue's keyed patch behaviour IS observable here:
 * a changed v-for key unmounts the old component instance and creates a new
 * DOM node, while a stable key moves/patches the existing node.
 */

vi.mock('lucide-vue-next', async (importOriginal) => {
  const actual = await importOriginal<Record<string, unknown>>()
  const out: Record<string, unknown> = {}
  for (const key of Object.keys(actual)) {
    out[key] = defineComponent({ name: key, render: () => null })
  }
  return out
})

vi.mock('@/composables/useTabDrawer', () => ({
  useTabDrawer: () => ({
    isOpen: { value: false },
    effectiveOpen: { value: false },
    open: vi.fn(),
    close: vi.fn(),
    toggle: vi.fn(),
  }),
}))

vi.mock('../ChatMessageItem.vue', () => ({
  default: defineComponent({
    name: 'ChatMessageItem',
    props: ['msg'],
    setup(props) {
      return () =>
        h(
          'div',
          {
            class: 'chat-message',
            'data-msg-key': props.msg?.id ? `db-${props.msg.id}` : null,
          },
          `msg-${props.msg?.id}`,
        )
    },
  }),
}))

vi.mock('@/components/common/AvatarStack.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/AgentIcon.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/ProviderIcon.vue', () => ({ default: { render: () => null } }))
vi.mock('../UserMsgIndexDrawer.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/common/TableRowModal.vue', () => ({ default: { render: () => null } }))
vi.mock('@/components/file/CodeLinkPreview.vue', () => ({ default: { render: () => null } }))
vi.mock('@/composables/useCodeLinkPreview.ts', () => ({
  useCodeLinkPreview: () => ({ enabled: { value: false }, containerRef: null }),
  handleVerifiedFilePathClick: () => {},
}))
vi.mock('@/composables/useTextSelection.ts', () => ({ useTextSelectionActive: () => ({ active: { value: false } }) }))
vi.mock('@/composables/useFilePathAnnotation.ts', () => ({
  registerWorktreeCacheClearter: () => {},
  useFilePathAnnotation: () => ({ openFilePath: vi.fn(), readLineTargetFromEl: vi.fn() }),
}))
vi.mock('@/composables/useCodeBlockHeader.ts', () => ({
  handleCodeBlockClick: vi.fn(),
  handleTableBlockClick: vi.fn(),
  closeAllTableBlockMenus: vi.fn(),
  closeAllBlockCopyMenus: vi.fn(),
}))
vi.mock('@/composables/useLocalhostAnnotation.ts', () => ({
  useLocalhostUrlClickHandler: () => ({ handleLocalhostUrlClick: vi.fn() }),
}))
vi.mock('@/composables/useDoubleClickCopy.ts', () => ({ useDoubleClickCopy: () => ({ handleDblClick: vi.fn() }) }))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: vi.fn() }) }))
vi.mock('@/composables/useUserMsgIndex.ts', () => ({
  useUserMsgIndex: () => ({
    userMsgIndexList: ref([]),
    drawer: { effectiveOpen: { value: false }, isOpen: { value: false }, open: vi.fn(), close: vi.fn() },
    loadingTarget: { value: null },
    loadingIndex: { value: false },
    toggleUserMsgIndex: vi.fn(),
    closeUserMsgIndex: vi.fn(),
    jumpToUserMessage: vi.fn(),
    jumpToAdjacentMessage: vi.fn(),
    scrollToMessage: vi.fn(),
    ensureIndexLoaded: vi.fn(),
    refreshIndexIfStale: vi.fn(),
    hasBtw: () => false,
  }),
}))
vi.mock('@/composables/useTableRowExpand.ts', () => ({
  useTableRowExpand: () => ({
    tableRowModal: { value: null },
    closeTableRowModal: vi.fn(),
    tableRowPrev: vi.fn(),
    tableRowNext: vi.fn(),
    handleTableRowClick: vi.fn(),
    onTableMouseDown: vi.fn(),
    onTableTouchStart: vi.fn(),
  }),
}))
vi.mock('@/stores/app.ts', () => ({ store: { state: {} } }))
vi.mock('@/utils/appLog', () => ({ appLog: { w: vi.fn(), e: vi.fn(), i: vi.fn(), d: vi.fn() } }))
vi.mock('@/utils/domFlash', () => ({ flashElement: vi.fn() }))
vi.mock('@/composables/useSessionIdentity', async () => {
  const { ref } = await import('vue')
  return { runningSessions: ref(new Set<string>()) }
})

import ChatMessageList from '../ChatMessageList.vue'

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en: { chat: { messageList: {} } } } })

interface Row {
  role: string
  id?: unknown
  content: string
}

function mountList(messages: Row[]) {
  return mount(ChatMessageList, {
    props: {
      messages,
      expandedTools: {},
      blockTasks: {},
      blockAskQuestions: {},
      agents: [],
      staticBlockCache: {},
      active: true,
      isGroupSession: false,
      currentSessionId: 's1',
    },
    global: { plugins: [i18n] },
  })
}

const rowElements = (wrapper: ReturnType<typeof mountList>) =>
  wrapper.findAll('.chat-message').map((w) => w.element)

describe('ChatMessageList — send patches rows in place', () => {
  beforeEach(() => {
    _resetChatRowIdentityForTest()
  })

  it('keeps the container and existing row nodes through id adoption, reorder and snapshot', async () => {
    const messages = reactive<Row[]>([
      { role: 'assistant', id: 1, content: 'one' },
      { role: 'assistant', id: 2, content: 'two' },
      { role: 'user', id: 'pending-1', content: 'hello' },
    ])
    const wrapper = mountList(messages)

    const listEl = wrapper.get('.chat-messages-list').element
    const before = rowElements(wrapper)
    expect(before).toHaveLength(3)

    // 1. stream_start appends a streaming placeholder and gives it DB id 4
    //    before the user bubble adopts its own id: [1, 2, 4, pending].
    const placeholder: Row = { role: 'assistant', id: 'drain-1', content: '' }
    messages.push(placeholder)
    await nextTick()
    // ws_stream_start assigns the placeholder its DB id before the user bubble
    // adopts its own: the placeholder now sorts before the transient user row.
    placeholder.id = 4
    messages.splice(0, messages.length, messages[0], messages[1], messages[3], messages[2])
    await nextTick()
    await nextTick()

    expect(wrapper.get('.chat-messages-list').element).toBe(listEl)
    let after = rowElements(wrapper)
    const placeholderEl = after[2]
    expect(after[0]).toBe(before[0])
    expect(after[1]).toBe(before[1])
    expect(after[2]).not.toBe(before[2]) // the new placeholder is a new node
    expect(after[3]).toBe(before[2]) // the user bubble kept its node while moving

    // 2. The POST response adopts the user bubble's DB id 3: it moves back
    //    before the reply — a reorder of the same rows.
    messages[3].id = 3
    messages.splice(0, messages.length, messages[0], messages[1], messages[3], messages[2])
    await nextTick()
    await nextTick()

    expect(wrapper.get('.chat-messages-list').element).toBe(listEl)
    after = rowElements(wrapper)
    expect(after[0]).toBe(before[0])
    expect(after[1]).toBe(before[1])
    expect(after[2]).toBe(before[2])
    expect(after[3]).toBe(placeholderEl)

    // 3. Turn-end loadHistory: rebuildFromDb recreates every row as a fresh
    //    object with the same DB id.
    messages.splice(
      0,
      messages.length,
      { role: 'assistant', id: 1, content: 'one' },
      { role: 'assistant', id: 2, content: 'two' },
      { role: 'user', id: 3, content: 'hello' },
      { role: 'assistant', id: 4, content: 'reply' },
    )
    await nextTick()
    await nextTick()

    expect(wrapper.get('.chat-messages-list').element).toBe(listEl)
    after = rowElements(wrapper)
    expect(after[0]).toBe(before[0])
    expect(after[1]).toBe(before[1])
    expect(after[2]).toBe(before[2])
    expect(after[3]).toBe(placeholderEl)

    // 4. A genuine in-place replacement (same length, one key vanishes) still
    //    rebuilds the container so no stale DOM node can linger.
    messages.splice(
      0,
      messages.length,
      { role: 'assistant', id: 1, content: 'one' },
      { role: 'assistant', id: 2, content: 'two' },
      { role: 'user', id: 99, content: 'replaced' },
      { role: 'assistant', id: 4, content: 'reply' },
    )
    await nextTick()
    await nextTick()

    expect(wrapper.get('.chat-messages-list').element).not.toBe(listEl)
  })
})
