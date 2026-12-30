import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import SessionSearchDrawer from '@/components/session/SessionSearchDrawer.vue'

// ── Mocks ────────────────────────────────────────────────────
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => {
    const map: Record<string, string> = {
      'sessionSearch.title': 'Search Sessions',
      'sessionSearch.placeholder': 'Search...',
      'sessionSearch.noQuery': 'Enter a query',
      'sessionSearch.searching': 'Searching...',
      'sessionSearch.noResults': 'No results',
      'sessionSearch.resultCount': `${params?.count ?? 0} results`,
      'sessionSearch.untitledSession': 'Untitled',
      'sessionSearch.archived': 'Archived',
      'sessionSearch.chunks': `${params?.count ?? 0} chunks`,
      'sessionSearch.roleUser': 'User',
      'sessionSearch.roleAssistant': 'Assistant',
      'sessionSearch.resume': 'Resume Session',
      'sessionSearch.destroy': 'Remove',
      'sessionSearch.openSession': 'Open',
      'sessionSearch.modeHybrid': 'Hybrid',
      'sessionSearch.modeFts': 'Full-text',
      'sessionSearch.modeTitle': 'Name only',
      'sessionSearch.titleMatch': 'Name match',
      'sessionSearch.modeLabel': 'Search Mode',
      'sessionSearch.filterArchive': 'Status',
      'sessionSearch.archiveAll': 'All',
      'sessionSearch.archiveActive': 'Active',
      'sessionSearch.archiveArchived': 'Archived',
      'sessionSearch.filterType': 'Type',
      'sessionSearch.typeAll': 'All',
      'sessionSearch.typeChat': 'Chat',
      'sessionSearch.typeGroup': 'Group',
      'sessionSearch.typeWorkflow': 'Workflow',
      'sessionSearch.typeTask': 'Task',
      'group.hostMode': 'Host mode',
      'group.freeMode': 'Free mode',
      'sessionSearch.sortLabel': 'Sort',
      'sessionSearch.sortRelevance': 'Relevance',
      'sessionSearch.sortNewest': 'Newest',
      'sessionSearch.sortOldest': 'Oldest',
      'sessionSearch.timeAll': 'Any time',
      'sessionSearch.timeToday': 'Today',
      'sessionSearch.time7d': 'Last 7 days',
      'sessionSearch.time30d': 'Last 30 days',
      'sessionSearch.timeCustom': 'Custom',
      'sessionSearch.noPreview': 'No messages in this session',
      'sessionSearch.loadingPreview': 'Loading preview...',
      'sessionSearch.loadingMore': 'Loading more...',
      'sessionSearch.noMore': 'No more sessions',
    }
    return map[key] ?? key
  }}),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The drawer reads store.state.projectRoot to mark the current project's tag
// in cross-project ("all" scope) results. Mocking the store keeps its heavy
// module graph (api → i18n → createI18n) out of this suite.
vi.mock('@/stores/app', () => ({
  store: { state: { projectRoot: '/work/current' } },
}))

vi.mock('@/utils/format', () => ({
  formatRelativeTime: (d: string) => d || 'now',
}))

vi.mock('@/utils/searchUtils', () => ({
  highlightTextByPositions: (text: string, positions: { start: number; end: number }[]) => {
    if (!positions || positions.length === 0) return text
    return text + '<mark>highlighted</mark>'
  },
}))

vi.mock('@/utils/html.ts', () => ({
  escapeHtml: (text: string) => text.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;'),
}))

vi.mock('@/composables/useMarkdownRenderer.ts', () => ({
  renderMarkdownHtml: (text: string) => `<p>${text}</p>`,
}))

vi.mock('@/composables/useBackHandler', () => ({
  registerBackHandler: () => vi.fn(),
}))

const mockClear = vi.fn()
const mockSetQuery = vi.fn()
const mockBrowse = vi.fn()
const mockSetFilters = vi.fn()
const mockLoadMore = vi.fn()
const mockSearchState = vi.fn()
const mockFetchFirstMessage = vi.fn()

vi.mock('@/composables/useSessionSearch', () => ({
  useSessionSearch: () => ({
    state: mockSearchState(),
    setQuery: mockSetQuery,
    browse: mockBrowse,
    clear: mockClear,
    setFilters: mockSetFilters,
    loadMore: mockLoadMore,
  }),
  fetchSessionFirstMessage: (...args: unknown[]) => mockFetchFirstMessage(...args),
}))

// Stub child components
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    name: 'BottomSheet',
    template: '<div class="bottom-sheet-stub"><slot name="header" /><slot /><slot name="footer" /></div>',
  },
}))

vi.mock('@/components/common/SearchInput.vue', () => ({
  default: {
    name: 'SearchInput',
    template: '<div class="search-input-stub" />',
    methods: { focus: vi.fn() },
  },
}))

// GroupMemberStack pulls in AvatarStack → useAgents → utils/api → the i18n
// runtime, which this suite does not mock. Stub it; the drawer only needs to
// render it (its avatars are covered by their own tests).
vi.mock('@/components/session/GroupMemberStack.vue', () => ({
  default: {
    name: 'GroupMemberStack',
    props: ['members'],
    template: '<span class="group-member-stack-stub" />',
  },
}))

// PopupMenu teleports to body; stub it to render its slot inline so menu items
// are queryable within the wrapper.
vi.mock('@/components/common/PopupMenu.vue', () => ({
  default: {
    name: 'PopupMenu',
    props: ['show', 'targetElement', 'maxWidth', 'menuItemsCount', 'anchor'],
    template: '<div v-if="show" class="popup-menu-stub"><slot /></div>',
  },
}))

// jsdom does not implement IntersectionObserver; the browse list uses one for
// infinite scroll. Stub it so mounting does not throw.
class MockIntersectionObserver {
  callback: any
  constructor(cb: any) { this.callback = cb }
  observe() {}
  disconnect() {}
  unobserve() {}
}
vi.stubGlobal('IntersectionObserver', MockIntersectionObserver)

function createState(overrides = {}) {
  return {
    query: '',
    results: [],
    total: 0,
    loading: false,
    error: null as string | null,
    searchMode: '',
    preferMode: 'hybrid' as const,
    archivedFilter: 'all' as const,
    typeFilter: 'all' as const,
    sortOrder: 'relevance' as const,
    scope: 'project' as const,
    timeRange: 'all' as const,
    customFrom: '',
    customTo: '',
    hasMore: false,
    loadingMore: false,
    ...overrides,
  }
}

const sampleResult = {
  session_id: 's1',
  session_title: 'My Session',
  score: 0.9,
  backend: 'cli',
  project_path: '/tmp',
  archived: false,
  created_at: '2025-01-01',
  match_count: 3,
  session_type: 'chat',
  chunks: [{
    chunk_id: 1,
    chunk_text: 'some matching text here',
    match_positions: [{ start: 5, end: 13 }],
    score: 0.9,
    role: 'user',
    message_id: 1,
    created_at: '2025-01-01',
  }],
}

function mountDrawer(props = {}) {
  return mount(SessionSearchDrawer, {
    props: {
      open: true,
      ...props,
    },
  })
}

describe('SessionSearchDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSearchState.mockReturnValue(createState())
  })

  it('renders when open', () => {
    const wrapper = mountDrawer()
    expect(wrapper.find('.bottom-sheet-stub').exists()).toBe(true)
    expect(wrapper.find('.session-search-body').exists()).toBe(true)
  })

  it('emits open-acp-sessions when the ACP resume button is clicked', async () => {
    const wrapper = mountDrawer()
    const btn = wrapper.find('.acp-resume-header-btn')
    expect(btn.exists()).toBe(true)
    await btn.trigger('click')
    expect(wrapper.emitted('open-acp-sessions')).toBeTruthy()
  })

  it('lists browsed sessions when query is empty', () => {
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], total: 1 }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item').exists()).toBe(true)
    expect(wrapper.find('.session-search-item-title').text()).toBe('My Session')
    // No "enter a query" placeholder blocks the browse list.
    expect(wrapper.find('.session-search-empty').exists()).toBe(false)
  })

  it('shows searching state', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', loading: true }))
    const wrapper = mountDrawer()
    // First load previews the result rows instead of a lone ring; the loading
    // text still reaches assistive tech through the skeleton's live region.
    expect(wrapper.find('.panel-skeleton').exists()).toBe(true)
    expect(wrapper.find('[role="status"]').text()).toContain('Searching...')
  })

  it('shows error state', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', error: 'Something went wrong' }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-error').text()).toContain('Something went wrong')
  })

  it('shows no results message', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [] }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-empty').text()).toContain('No results')
  })

  it('shows search results', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-results').exists()).toBe(true)
    expect(wrapper.find('.session-search-item').exists()).toBe(true)
    expect(wrapper.find('.session-search-item-title').text()).toBe('My Session')
    expect(wrapper.find('.session-search-item-chunks').text()).toContain('3 chunks')
  })

  it('shows untitled session fallback', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{
        session_id: 's2',
        session_title: '',
        score: 0.5,
        backend: '',
        project_path: '',
        archived: false,
        created_at: '2025-01-01',
        match_count: 1,
        chunks: [],
      }],
    }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-title').text()).toBe('Untitled')
  })

  it('shows archived badge', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{
        session_id: 's3',
        session_title: 'Archived Session',
        score: 0.5,
        backend: 'cli',
        project_path: '',
        archived: true,
        created_at: '2025-01-01',
        match_count: 1,
        chunks: [],
      }],
    }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-archived').exists()).toBe(true)
    expect(wrapper.find('.session-search-item-archived').text()).toBe('Archived')
  })

  it('drills down to detail view when clicking a result', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))

    const wrapper = mountDrawer()

    // Set selectedSession via internal ref and force re-render.
    // Due to monorepo dual-reactivity-module issue, Composition API ref changes
    // don't trigger Vue's scheduler in this test environment. We access the raw
    // ref through setupState and call update() manually.
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = sampleResult
    instance.update()
    await flushPromises()

    // Should show detail view
    expect(wrapper.find('.detail-page').exists()).toBe(true)
    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
    expect(wrapper.find('.fbtn-primary').exists()).toBe(true)
    // Search results list should be hidden
    expect(wrapper.find('.session-search-body').exists()).toBe(false)
  })

  it('emits open WITH the matched message id from a chunk jump button', async () => {
    // Regression (issue #580): opening a session from a search hit used to drop
    // the message id, so the reader landed at the bottom of a long conversation
    // with no way to find the match. The chunk jump must carry message_id.
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = sampleResult
    instance.update()
    await flushPromises()

    const jump = wrapper.find('.detail-chunk-jump')
    expect(jump.exists()).toBe(true)
    await jump.trigger('click')

    const emitted = wrapper.emitted('open')
    expect(emitted).toBeTruthy()
    expect(emitted![0][0]).toMatchObject({ session_id: 's1' })
    expect(emitted![0][1]).toBe(1) // sampleResult.chunks[0].message_id
  })

  it('keeps the chunk jump on an archived session', async () => {
    // Archived sessions now open in the read-only chat shell
    // (GET /api/ai/chat?include_archived=1), so jumping to a match works there
    // too — the jump is no longer hidden for them.
    const archivedResult = { ...sampleResult, archived: true }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [archivedResult] }))
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = archivedResult
    instance.update()
    await flushPromises()

    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
    expect(wrapper.find('.detail-chunk-jump').exists()).toBe(true)
  })

  it('hides the chunk jump for browse previews (not a search hit)', async () => {
    // Browse mode shows the session's first message as a preview, not a match —
    // offering "jump to this message" there would be meaningless.
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent' }))
    mockFetchFirstMessage.mockResolvedValue({
      chunk_id: 42,
      chunk_text: 'first message body',
      match_positions: [],
      score: 0,
      role: 'user',
      message_id: 42,
      created_at: '2025-01-01',
    })
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(sampleResult)
    await flushPromises()
    instance.update()

    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
    expect(wrapper.find('.detail-chunk-jump').exists()).toBe(false)
  })

  it('lazily fetches the first message when drilling into a browse result', async () => {
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent' }))
    mockFetchFirstMessage.mockResolvedValue({
      chunk_id: 42,
      chunk_text: 'first message body',
      match_positions: [],
      score: 0,
      role: 'user',
      message_id: 42,
      created_at: '2025-01-01',
    })

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(sampleResult)
    await flushPromises()
    instance.update()

    expect(mockFetchFirstMessage).toHaveBeenCalledWith('s1', '/tmp')
    expect(wrapper.find('.detail-page').exists()).toBe(true)
    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
  })

  it('shows an empty preview when a browse session has no first message', async () => {
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent' }))
    mockFetchFirstMessage.mockResolvedValue(null)

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(sampleResult)
    await flushPromises()
    instance.update()

    expect(wrapper.find('.detail-empty').exists()).toBe(true)
    expect(wrapper.find('.detail-chunk').exists()).toBe(false)
  })

  it('does not lazily fetch for search-mode results (they already carry chunks)', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], searchMode: 'hybrid' }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(sampleResult)
    await flushPromises()
    instance.update()

    expect(mockFetchFirstMessage).not.toHaveBeenCalled()
    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
  })

  it('names the group member as the speaker of an assistant chunk', async () => {
    const groupResult = {
      ...sampleResult,
      session_type: 'group',
      group_speakers: { m1: 'Host', m2: 'Peer' },
      chunks: [{
        chunk_id: 1,
        chunk_text: 'spoken by peer',
        match_positions: [],
        score: 0.9,
        role: 'assistant',
        message_id: 1,
        agent_id: 'm2',
        created_at: '2025-01-01',
      }],
    }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult], searchMode: 'hybrid' }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(groupResult)
    await flushPromises()
    instance.update()

    expect(wrapper.find('.detail-chunk-role').text()).toBe('Peer')
  })

  it('resolves a disabled member via group_speakers (which includes disabled members)', async () => {
    const groupResult = {
      ...sampleResult,
      session_type: 'group',
      // group_members (avatar stack) is speaking-only, but group_speakers keeps
      // the disabled member so their past speech still resolves to their name.
      group_members: [{ id: 'm1', agentId: 'a1', name: 'Host', backend: 'claude', isHost: true }],
      group_speakers: { m1: 'Host', 'm-gone': 'Former Member' },
      chunks: [{
        chunk_id: 1,
        chunk_text: 'spoken by someone who is disabled',
        match_positions: [],
        score: 0.9,
        role: 'assistant',
        message_id: 1,
        agent_id: 'm-gone',
        created_at: '2025-01-01',
      }],
    }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult], searchMode: 'hybrid' }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(groupResult)
    await flushPromises()
    instance.update()

    expect(wrapper.find('.detail-chunk-role').text()).toBe('Former Member')
  })

  it('falls back to the generic Assistant label when a chunk speaker is unresolved', async () => {
    const groupResult = {
      ...sampleResult,
      session_type: 'group',
      group_speakers: { m1: 'Host' },
      chunks: [{
        chunk_id: 1,
        chunk_text: 'unknown speaker',
        match_positions: [],
        score: 0.9,
        role: 'assistant',
        message_id: 1,
        agent_id: 'm-unknown',
        created_at: '2025-01-01',
      }],
    }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult], searchMode: 'hybrid' }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(groupResult)
    await flushPromises()
    instance.update()

    expect(wrapper.find('.detail-chunk-role').text()).toBe('Assistant')
  })

  it('returns to search list from detail view via back button', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))

    const wrapper = mountDrawer()
    // Drill down via internal ref
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = sampleResult
    instance.update()
    await flushPromises()
    expect(wrapper.find('.detail-page').exists()).toBe(true)

    // Click back button — same reactivity workaround: set via internal ref + update()
    instance.setupState.selectedSession = null
    instance.update()
    await flushPromises()

    // Should return to search results list
    expect(wrapper.find('.session-search-body').exists()).toBe(true)
    expect(wrapper.find('.detail-page').exists()).toBe(false)
  })

  it('emits open for non-archived session from detail view', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))

    const wrapper = mountDrawer()
    // Drill down via internal ref
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = sampleResult
    instance.update()
    await flushPromises()

    // Click open button (non-archived session)
    await wrapper.find('.fbtn-primary').trigger('click')
    expect(wrapper.emitted('open')).toBeTruthy()
    expect(wrapper.emitted('resume')).toBeFalsy()
  })

  it('emits open for archived session from detail view (view, not restore)', async () => {
    // 归档会话的主按钮是「查看」：直接进只读壳，不恢复（恢复是次按钮，见下）。
    const archivedResult = { ...sampleResult, archived: true }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [archivedResult] }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = archivedResult
    instance.update()
    await flushPromises()

    await wrapper.find('.fbtn-primary').trigger('click')
    expect(wrapper.emitted('open')).toBeTruthy()
    expect(wrapper.emitted('resume')).toBeFalsy()
  })

  it('emits resume for archived session from the secondary button', async () => {
    const archivedResult = { ...sampleResult, archived: true }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [archivedResult] }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = archivedResult
    instance.update()
    await flushPromises()

    await wrapper.find('[data-action="session-search-resume"]').trigger('click')
    expect(wrapper.emitted('resume')).toBeTruthy()
  })

  it('shows destroy button only for archived session in detail view', async () => {
    const archivedResult = { ...sampleResult, archived: true }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [archivedResult] }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = archivedResult
    instance.update()
    await flushPromises()

    expect(wrapper.find('.fbtn-danger').exists()).toBe(true)
    expect(wrapper.find('.fbtn-danger').text()).toBe('Remove')
  })

  it('does not show destroy button for non-archived session in detail view', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult] }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = sampleResult
    instance.update()
    await flushPromises()

    expect(wrapper.find('.fbtn-danger').exists()).toBe(false)
  })

  it('emits destroy when destroy button is clicked on archived session', async () => {
    const archivedResult = { ...sampleResult, archived: true }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [archivedResult] }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = archivedResult
    instance.update()
    await flushPromises()

    await wrapper.find('.fbtn-danger').trigger('click')
    expect(wrapper.emitted('destroy')).toBeTruthy()
    expect(wrapper.emitted('destroy')![0][0]).toStrictEqual(archivedResult)
  })

  it('emits close when handleClose is triggered', async () => {
    const wrapper = mountDrawer()
    const bs = wrapper.findComponent({ name: 'BottomSheet' })
    await bs.vm.$emit('close')
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('renders mode dropdown showing the current mode', () => {
    const wrapper = mountDrawer()
    // First trigger on the row is the search-mode dropdown.
    const trigger = wrapper.findAll('.filter-dropdown-btn')[0]
    expect(trigger.text()).toContain('Hybrid')
  })

  it('opens the mode dropdown and lists both options', async () => {
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[0].trigger('click')
    const items = wrapper.findAll('.filter-menu-item')
    expect(items.map(i => i.text())).toEqual(['Hybrid', 'Full-text'])
  })

  it('switches to FTS mode and re-searches via the mode dropdown', async () => {
    const state = createState({ query: 'test' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[0].trigger('click')
    await wrapper.findAll('.filter-menu-item')[1].trigger('click')
    expect(state.preferMode).toBe('fts')
    // setMode triggers re-search via setQuery
    expect(mockSetQuery).toHaveBeenCalledWith('test')
  })

  it('shows actual search mode badge in results', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], searchMode: 'hybrid' }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-mode').text()).toBe('Hybrid')
  })

  it('shows FTS mode badge label for fts search mode', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], searchMode: 'fts' }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-mode').text()).toBe('Full-text')
  })

  // "title" means only the name channel ran (RAG not configured). It must not
  // be confused with "recent" (browse), which renders the paginated browse list.
  it('shows the name-only badge and no browse sentinel in title mode', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: true, title_only: true, chunks: [] }],
      searchMode: 'title',
    }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-mode').text()).toBe('Name only')
    expect(wrapper.find('.session-search-sentinel').exists()).toBe(false)
    expect(wrapper.find('.session-search-end').exists()).toBe(false)
  })

  it('does not show a mode badge when searchMode is empty', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], searchMode: '' }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-mode').exists()).toBe(false)
  })

  it('does not show a mode badge in browse mode even when mode is set', () => {
    // Browse mode reports mode "recent"; the badge must stay hidden when no
    // query has been entered.
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent' }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-mode').exists()).toBe(false)
  })

  it('renders the infinite-scroll sentinel in browse mode', () => {
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent', hasMore: true }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-sentinel').exists()).toBe(true)
  })

  it('does not render the sentinel in search mode', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], searchMode: 'hybrid', hasMore: true }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-sentinel').exists()).toBe(false)
  })

  it('shows the end marker in browse mode when there are no more pages', () => {
    mockSearchState.mockReturnValue(createState({ query: '', results: [sampleResult], searchMode: 'recent', hasMore: false }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-end').exists()).toBe(true)
  })

  it('shows an escaped preview when a chunk has no match positions', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{
        ...sampleResult,
        chunks: [{ ...sampleResult.chunks[0], match_positions: [] }],
      }],
    }))
    const wrapper = mountDrawer()
    // Preview renders via getPreviewHtml → escapeHtml when no match positions
    expect(wrapper.find('.session-search-item-preview').exists()).toBe(true)
  })

  it('browses sessions when opened and clears when closed', async () => {
    vi.useFakeTimers()
    const wrapper = mountDrawer({ open: false })
    await wrapper.setProps({ open: true })
    await vi.advanceTimersByTimeAsync(300)
    expect(mockBrowse).toHaveBeenCalled()

    await wrapper.setProps({ open: false })
    expect(mockClear).toHaveBeenCalled()
    vi.useRealTimers()
  })

  it('focusSearchInput is callable without throwing', () => {
    const wrapper = mountDrawer()
    expect(() => wrapper.vm.focusSearchInput()).not.toThrow()
  })

  it('setMode re-searches when there is an active query', async () => {
    const state = createState({ query: 'active' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[0].trigger('click')
    await wrapper.findAll('.filter-menu-item')[1].trigger('click')
    expect(mockSetQuery).toHaveBeenCalledWith('active')
  })

  it('setMode does not re-search when query is blank', async () => {
    mockSetQuery.mockClear()
    const state = createState({ query: '' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[0].trigger('click')
    await wrapper.findAll('.filter-menu-item')[1].trigger('click')
    expect(mockSetQuery).not.toHaveBeenCalled()
  })

  it('renders scope, archive, sort and type dropdown triggers on the search row', () => {
    const wrapper = mountDrawer()
    const triggers = wrapper.findAll('.filter-dropdown-btn')
    expect(triggers).toHaveLength(5)
    // Triggers: mode / scope / archive / sort / type.
    // Defaults: Hybrid / project scope / All / Relevance / All.
    expect(triggers[0].text()).toContain('Hybrid')
    expect(triggers[1].text()).toContain('sessionSearch.scopeProject')
    expect(triggers[2].text()).toContain('All')
    expect(triggers[3].text()).toContain('Relevance')
    expect(triggers[4].text()).toContain('All')
    // Mode trigger is never highlighted; the filters are when non-default.
    expect(triggers[0].classes()).not.toContain('filter-active')
    expect(triggers[1].classes()).not.toContain('filter-active')
    expect(triggers[2].classes()).not.toContain('filter-active')
    expect(triggers[3].classes()).not.toContain('filter-active')
    expect(triggers[4].classes()).not.toContain('filter-active')
  })

  // ── Project scope (issue #883) ──
  it('opens the scope dropdown and lists the two options', async () => {
    const wrapper = mountDrawer()
    await wrapper.find('[data-role="search-scope-trigger"]').trigger('click')
    const items = wrapper.findAll('.filter-menu-item')
    expect(items.map(i => i.text())).toEqual(['sessionSearch.scopeProject', 'sessionSearch.scopeAll'])
  })

  it('applies the all-projects scope via the dropdown and highlights the trigger', async () => {
    const state = createState({ query: 'deploy' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.find('[data-role="search-scope-trigger"]').trigger('click')
    await wrapper.findAll('.filter-menu-item')[1].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ scope: 'all' })
  })

  it('highlights the scope trigger when all projects is active', () => {
    mockSearchState.mockReturnValue(createState({ scope: 'all' }))
    const wrapper = mountDrawer()
    const trigger = wrapper.find('[data-role="search-scope-trigger"]')
    expect(trigger.classes()).toContain('filter-active')
    expect(trigger.text()).toContain('sessionSearch.scopeAll')
  })

  it('does not re-search when choosing the already-active scope', async () => {
    mockSearchState.mockReturnValue(createState({ scope: 'project' }))
    const wrapper = mountDrawer()
    await wrapper.find('[data-role="search-scope-trigger"]').trigger('click')
    await wrapper.findAll('.filter-menu-item')[0].trigger('click')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  it('shows the project tag on rows only in all-projects scope', () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], scope: 'all' }))
    const wrapper = mountDrawer()
    const tag = wrapper.find('.session-search-item-project')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('tmp')
    expect(tag.attributes('title')).toBe('/tmp')
    // The current project's tag gets the solid border and bolder label (projectTagStyle current=true).
    expect(tag.attributes('style')).toContain('background')

    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult], scope: 'project' }))
    const projectScopeWrapper = mountDrawer()
    expect(projectScopeWrapper.find('.session-search-item-project').exists()).toBe(false)
  })

  it('shows the project tag in the detail meta bar in all-projects scope', async () => {
    const result = { ...sampleResult, project_path: '/work/other' }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [result], scope: 'all' }))
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectedSession = result
    instance.update()
    await flushPromises()

    const tag = wrapper.find('.detail-meta-bar .session-search-item-project')
    expect(tag.exists()).toBe(true)
    expect(tag.text()).toBe('other')
  })

  it('passes the session project_path to the first-message preview fetch', async () => {
    const result = { ...sampleResult, project_path: '/work/other' }
    mockSearchState.mockReturnValue(createState({ query: '', results: [result], searchMode: 'recent' }))
    mockFetchFirstMessage.mockResolvedValue(null)
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession(result)
    await flushPromises()
    expect(mockFetchFirstMessage).toHaveBeenCalledWith('s1', '/work/other')
  })

  it('opens the archive dropdown and lists the three options', async () => {
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[2].trigger('click')
    const items = wrapper.findAll('.filter-menu-item')
    expect(items.map(i => i.text())).toEqual(['All', 'Active', 'Archived'])
  })

  it('applies archive filter via the dropdown', async () => {
    const state = createState({ query: 'test' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[2].trigger('click')
    await wrapper.findAll('.filter-menu-item')[2].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ archived: 'archived' })
  })

  it('does not re-filter when choosing the already-active archive option', async () => {
    mockSearchState.mockReturnValue(createState({ archivedFilter: 'all' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[2].trigger('click')
    await wrapper.findAll('.filter-menu-item')[0].trigger('click')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  it('highlights the archive trigger when a non-default filter is active', () => {
    mockSearchState.mockReturnValue(createState({ archivedFilter: 'archived' }))
    const wrapper = mountDrawer()
    const trigger = wrapper.findAll('.filter-dropdown-btn')[2]
    expect(trigger.classes()).toContain('filter-active')
    expect(trigger.text()).toContain('Archived')
  })

  it('opens the sort dropdown and lists the three options', async () => {
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[3].trigger('click')
    const items = wrapper.findAll('.filter-menu-item')
    expect(items.map(i => i.text())).toEqual(['Relevance', 'Newest', 'Oldest'])
  })

  it('applies sort order via the dropdown', async () => {
    const state = createState({ query: 'test' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[3].trigger('click')
    await wrapper.findAll('.filter-menu-item')[2].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ sort: 'oldest' })
  })

  it('does not re-sort when choosing the already-active sort option', async () => {
    mockSearchState.mockReturnValue(createState({ sortOrder: 'relevance' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[3].trigger('click')
    await wrapper.findAll('.filter-menu-item')[0].trigger('click')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  // ── Session type filter ──
  it('opens the type dropdown and lists the five options', async () => {
    const wrapper = mountDrawer()
    await wrapper.findAll('.filter-dropdown-btn')[4].trigger('click')
    const items = wrapper.findAll('.filter-menu-item')
    expect(items.map(i => i.text())).toEqual(['All', 'Chat', 'Group', 'Workflow', 'Task'])
  })

  it('applies the type filter via the dropdown', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test' }))
    const wrapper = mountDrawer()

    // Type options are All / Chat / Group / Workflow / Task, so Task is the 5th item.
    await wrapper.findAll('.filter-dropdown-btn')[4].trigger('click')
    await wrapper.findAll('.filter-menu-item')[4].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ type: 'task' })
  })

  it('offers a dedicated Group type option and applies it', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[4].trigger('click')
    // Group sits between Chat and Workflow.
    await wrapper.findAll('.filter-menu-item')[2].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ type: 'group' })
  })

  it('offers a dedicated Workflow type option and applies it', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[4].trigger('click')
    // Workflow sits between Group and Task.
    await wrapper.findAll('.filter-menu-item')[3].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ type: 'workflow' })
  })

  it('labels a workflow node session "Workflow" with its own badge class', () => {
    const nodeResult = { ...sampleResult, session_id: 's4', session_type: 'workflow_node' }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [nodeResult] }))
    const wrapper = mountDrawer()

    const badge = wrapper.find('.session-search-item-type')
    expect(badge.text()).toBe('Workflow')
    expect(badge.classes()).toContain('session-search-item-type-workflow_node')
  })

  it('does not re-apply the type filter when choosing the already-active option', async () => {
    mockSearchState.mockReturnValue(createState({ typeFilter: 'all' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.filter-dropdown-btn')[4].trigger('click')
    await wrapper.findAll('.filter-menu-item')[0].trigger('click')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  it('highlights the type trigger when a non-default type is active', () => {
    mockSearchState.mockReturnValue(createState({ typeFilter: 'task' }))
    const wrapper = mountDrawer()
    const trigger = wrapper.findAll('.filter-dropdown-btn')[4]
    expect(trigger.classes()).toContain('filter-active')
    expect(trigger.text()).toContain('Task')
  })

  it('badges both session types in the result list', () => {
    const taskResult = { ...sampleResult, session_id: 's2', session_type: 'scheduled' }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [sampleResult, taskResult] }))
    const wrapper = mountDrawer()

    const badges = wrapper.findAll('.session-search-item-type')
    expect(badges.map(b => b.text())).toEqual(['Chat', 'Task'])
    // The class carries the raw stored type so each badge can be styled apart.
    expect(badges[0].classes()).toContain('session-search-item-type-chat')
    expect(badges[1].classes()).toContain('session-search-item-type-scheduled')
  })

  it('labels a group session "Group" with its own badge class', () => {
    const groupResult = { ...sampleResult, session_id: 's3', session_type: 'group' }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult] }))
    const wrapper = mountDrawer()

    const badge = wrapper.find('.session-search-item-type')
    expect(badge.text()).toBe('Group')
    expect(badge.classes()).toContain('session-search-item-type-group')
  })

  it('renders the member stack and host-mode chip for a group result', () => {
    const groupResult = {
      ...sampleResult,
      session_id: 's3',
      session_type: 'group',
      group_members: [
        { id: 'm1', agentId: 'a1', name: 'Host', backend: 'claude', isHost: true },
        { id: 'm2', agentId: 'a2', name: 'Peer', backend: 'codex' },
      ],
    }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult] }))
    const wrapper = mountDrawer()

    const group = wrapper.find('.session-search-item-group')
    expect(group.exists()).toBe(true)
    expect(group.find('.group-member-stack-stub').exists()).toBe(true)
    expect(group.text()).toContain('Host mode')
  })

  it('omits the member stack for a group result with no preview', () => {
    const groupResult = { ...sampleResult, session_id: 's3', session_type: 'group' }
    mockSearchState.mockReturnValue(createState({ query: 'test', results: [groupResult] }))
    const wrapper = mountDrawer()

    expect(wrapper.find('.session-search-item-group').exists()).toBe(false)
  })

  it('omits the type badge when the backend reports no session type', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, session_type: '' }],
    }))
    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-type').exists()).toBe(false)
  })

  // ── Time range ──
  it('renders the time-range chips with "Any time" active by default', () => {
    const wrapper = mountDrawer()
    const chips = wrapper.findAll('.time-chip')
    expect(chips.map(c => c.text())).toEqual([
      'Any time',
      'Today',
      'Last 7 days',
      'Last 30 days',
      'Custom',
    ])
    expect(chips[0].classes()).toContain('active')
    // Custom date inputs stay hidden until the "Custom" chip is chosen.
    expect(wrapper.findAll('.time-date-input')).toHaveLength(0)
  })

  it('applies a time preset when a chip is clicked', async () => {
    const state = createState({ query: 'test' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.findAll('.time-chip')[2].trigger('click')
    expect(mockSetFilters).toHaveBeenCalledWith({ timeRange: '7d' })
  })

  it('does not re-filter when the already-active time chip is clicked', async () => {
    mockSearchState.mockReturnValue(createState({ timeRange: 'all' }))
    const wrapper = mountDrawer()

    await wrapper.findAll('.time-chip')[0].trigger('click')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  it('highlights the active time chip', () => {
    mockSearchState.mockReturnValue(createState({ timeRange: '30d' }))
    const wrapper = mountDrawer()
    const chips = wrapper.findAll('.time-chip')
    expect(chips[3].classes()).toContain('active')
    expect(chips[0].classes()).not.toContain('active')
  })

  it('reveals date inputs and seeds them when switching to custom', async () => {
    const state = createState({ query: 'test' })
    mockSearchState.mockReturnValue(state)
    const wrapper = mountDrawer()

    await wrapper.findAll('.time-chip')[4].trigger('click')

    // The composable state is seeded so the fields are not blank, then the
    // selection is applied.
    expect(state.customFrom).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(state.customTo).toMatch(/^\d{4}-\d{2}-\d{2}$/)
    expect(mockSetFilters).toHaveBeenCalledWith({ timeRange: 'custom' })

    // setFilters is mocked here, so apply the resulting selection manually to
    // assert the custom date inputs render.
    state.timeRange = 'custom'
    const instance = (wrapper.vm as any).$
    instance.update()
    expect(wrapper.findAll('.time-date-input')).toHaveLength(2)
  })

  it('re-runs the search when a custom date bound changes', async () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      timeRange: 'custom',
      customFrom: '2024-01-01',
      customTo: '2024-02-01',
    }))
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.update()
    await flushPromises()

    await wrapper.findAll('.time-date-input')[0].trigger('change')
    expect(mockSetFilters).toHaveBeenCalledWith({})
  })

  it('does not re-run the search when a custom date change leaves both bounds empty', async () => {
    mockSearchState.mockReturnValue(createState({ query: 'test', timeRange: 'custom' }))
    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.update()
    await flushPromises()

    await wrapper.findAll('.time-date-input')[0].trigger('change')
    expect(mockSetFilters).not.toHaveBeenCalled()
  })

  // ── Title matching ──

  it('badges a session found by its name', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: true, title_only: false }],
    }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-titlematch').exists()).toBe(true)
    expect(wrapper.find('.session-search-item-titlematch').text()).toBe('Name match')
  })

  it('does not badge a content-only match', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: false, title_only: false }],
    }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-titlematch').exists()).toBe(false)
  })

  it('highlights the matched words in the title', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{
        ...sampleResult,
        session_title: 'My Session',
        title_match: true,
        title_only: true,
        title_match_positions: [{ start: 0, end: 2 }],
      }],
    }))

    const wrapper = mountDrawer()
    // The mocked highlighter appends a marker when positions are present.
    expect(wrapper.find('.session-search-item-title').html()).toContain('<mark>')
  })

  it('renders a plain title when there are no match positions', () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: false, title_only: false }],
    }))

    const wrapper = mountDrawer()
    expect(wrapper.find('.session-search-item-title').html()).not.toContain('<mark>')
  })

  // A title-only match carries no chunks, so the detail view must lazily fetch
  // the first message — exactly as browse mode does.
  it('lazily fetches the first message when drilling into a title-only match', async () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: true, title_only: true, chunks: [] }],
      searchMode: 'fts',
    }))
    mockFetchFirstMessage.mockResolvedValue({
      chunk_id: 7,
      chunk_text: 'first message body',
      match_positions: [],
      score: 0,
      role: 'user',
      message_id: 7,
      created_at: '2025-01-01',
    })

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession({ ...sampleResult, title_match: true, title_only: true, chunks: [] })
    await flushPromises()
    instance.update()

    expect(mockFetchFirstMessage).toHaveBeenCalledWith('s1', '/tmp')
    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
  })

  // A session found by both channels keeps its chunks: no lazy fetch, and the
  // detail view shows the message hits it already has.
  it('does not lazily fetch for a session matching both title and content', async () => {
    mockSearchState.mockReturnValue(createState({
      query: 'test',
      results: [{ ...sampleResult, title_match: true, title_only: false }],
      searchMode: 'fts',
    }))

    const wrapper = mountDrawer()
    const instance = (wrapper.vm as any).$
    instance.setupState.selectSession({ ...sampleResult, title_match: true, title_only: false })
    await flushPromises()
    instance.update()

    expect(mockFetchFirstMessage).not.toHaveBeenCalled()
    expect(wrapper.find('.detail-chunk').exists()).toBe(true)
  })
})
