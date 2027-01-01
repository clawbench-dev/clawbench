import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { nextTick } from 'vue'
import { mount, enableAutoUnmount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import ForgePanelContent from '@/components/forge/ForgePanelContent.vue'
import { canNavigateBack, handleBackNavigation, _resetHandlers } from '@/composables/useBackHandler'
import {
  setPendingForgeTarget,
  clearPendingForgeTarget,
  consumePendingForgeTarget,
  pendingForgeTarget,
} from '@/composables/useForgeNavigation'

// Panels keep timers/watchers alive after a test; auto-unmount every wrapper so
// one test's panel cannot affect the next.
enableAutoUnmount(afterEach)

// ── Mocks ────────────────────────────────────────────────────
const mockLoadBinding = vi.fn()
const mockLoad = vi.fn()
const mockLoadMore = vi.fn()
const mockSetType = vi.fn()
const mockSetState = vi.fn()
const mockSetMineFilter = vi.fn()
const mockSetQuery = vi.fn()
const mockPipelinesLoad = vi.fn()
const mockPipelinesLoadMore = vi.fn()
const mockPipelinesSetFilter = vi.fn()

const state = {
  items: { value: [] as unknown[] },
  binding: { value: null as unknown },
  suggested: { value: null as unknown },
  loading: { value: false },
  loadingMore: { value: false },
  error: { value: null as unknown },
  type: { value: 'issue' as const },
  state: { value: 'open' as const },
  mineFilter: { value: 'all' as const },
  query: { value: '' },
  hasMore: { value: false },
  nextPage: { value: 1 },
  isBound: { value: false },
  isEmpty: { value: false },
  loadBinding: mockLoadBinding,
  load: mockLoad,
  loadMore: mockLoadMore,
  setType: mockSetType,
  setState: mockSetState,
  setMineFilter: mockSetMineFilter,
  setQuery: mockSetQuery,
  reset: vi.fn(),
  markItemRead: vi.fn(),
  markAllRead: vi.fn(),
}

/** Mirrors the real useForgePipelines shape closely enough for the panel. */
const pipelineState = {
  pipelines: { value: [] as unknown[] },
  loading: { value: false },
  loadingMore: { value: false },
  error: { value: null as unknown },
  filter: { value: 'failure' as const },
  hasMore: { value: false },
  nextPage: { value: 1 },
  load: mockPipelinesLoad,
  loadMore: mockPipelinesLoadMore,
  setFilter: mockPipelinesSetFilter,
  reset: vi.fn(),
  markItemRead: vi.fn(),
  markAllRead: vi.fn(),
}

// The unread list is stubbed in the tab-wiring tests, but the earlier describes
// mount the REAL panel, which renders it — so the mock must cover the composable
// it calls or module resolution throws.
const unreadListState = {
  items: { value: [] as unknown[] },
  loading: { value: false },
  loaded: { value: false },
  error: { value: null as unknown },
  filter: { value: 'unread' as const },
  load: vi.fn(),
  setFilter: vi.fn(),
  markAllRead: vi.fn(),
  markRowRead: vi.fn(),
}

vi.mock('@/composables/useForge', () => ({
  useForgeItems: () => state,
  useForgePipelines: () => pipelineState,
  useForgeUnreadItems: () => unreadListState,
  FORGE_PIPELINE_FILTERS: ['failure', 'running', 'all'],
  FORGE_ACTIVITY_FILTERS: ['unread', 'read', 'all'],
  useForgeDetail: () => ({
    item: { value: null },
    comments: { value: [] },
    loading: { value: false },
    loadingComments: { value: false },
    refreshing: { value: false },
    error: { value: null },
    hasMoreComments: { value: false },
    open: vi.fn(),
    loadOlderComments: vi.fn(),
    refresh: vi.fn(),
    close: vi.fn(),
  }),
  useForgePipelineDetail: () => ({
    run: { value: null },
    jobs: { value: [] },
    loading: { value: false },
    refreshing: { value: false },
    error: { value: null },
    open: vi.fn(),
    refresh: vi.fn(),
    close: vi.fn(),
  }),
}))

// A real ref, not a {value} literal: templates only auto-unwrap actual refs, and
// the button's disabled state compares against the unwrapped number.
const unreadCount = vi.hoisted(() => ({ current: null as null | { value: number } }))
vi.mock('@/composables/useForgeUnread', async () => {
  const { ref } = await import('vue')
  const count = ref(0)
  unreadCount.current = count
  return {
    useForgeUnread: () => ({
      forgeUnreadCount: count,
      refresh: vi.fn(),
      onForgeEvent: vi.fn(),
      markRead: vi.fn(),
    }),
  }
})

const mockCopyText = vi.hoisted(() => vi.fn((_text: string, onSuccess?: () => void) => onSuccess?.()))
vi.mock('@/utils/clipboard', () => ({
  copyText: (text: string, onSuccess?: () => void, onError?: () => void) => mockCopyText(text, onSuccess, onError),
}))

const mockOpenComposer = vi.fn()
vi.mock('@/composables/useQuoteQuestion', () => ({
  useQuoteQuestion: () => ({ openComposer: mockOpenComposer }),
}))

const mockFetchRemotes = vi.fn(async () => ({ remotes: [] }))
const mockSetBinding = vi.fn(async () => ({ binding: {} }))
const mockDeleteBinding = vi.fn(async () => undefined)
const mockMarkForgeRead = vi.fn(async () => ({ count: 0 }))
vi.mock('@/utils/forgeApi', async () => {
  const actual = await vi.importActual<typeof import('@/utils/forgeApi')>('@/utils/forgeApi')
  return {
    ...actual,
    fetchForgeRemotes: (...a: unknown[]) => mockFetchRemotes(...a),
    setForgeBinding: (...a: unknown[]) => mockSetBinding(...a),
    deleteForgeBinding: (...a: unknown[]) => mockDeleteBinding(...a),
    markForgeRead: (...a: unknown[]) => mockMarkForgeRead(...a),
  }
})

function makeI18n() {
  return createI18n({
    legacy: false,
    locale: 'en',
    messages: {
      en: {
        common: { copy: 'Copy', copied: 'Copied' },
        nav: { refresh: 'Refresh', forgeGithub: 'Forge', forgeGitlab: 'Forge', forgeGitea: 'Forge' },
        file: { header: { quoteInChat: 'Quote in chat' } },
        forge: {
          type: { issues: 'Issues', prs: 'Pull Requests', pipelines: 'Pipelines' },
          filter: { state: 'State', mine: 'Assignee', read: 'Read' },
          state: { open: 'Open', closed: 'Closed', all: 'All', merged: 'Merged' },
          mine: { all: 'All', assigned: 'Assigned to me', created: 'Created by me', review: 'Awaiting my review' },
          searchIssuePlaceholder: 'Search issues',
          searchPrPlaceholder: 'Search pull requests',
          loading: 'Loading',
          emptyList: 'No matching issues or PRs',
          markAllRead: 'Mark all read',
          unreadItem: 'New activity',
          overview: {
            title: 'Activity',
            filter: { unread: 'Unread', read: 'Read', all: 'All' },
            empty: {
              unread: 'Nothing unread',
              read: 'Nothing read yet',
              all: 'No activity yet',
            },
            emptyHint: {
              unread: 'New activity shows up here',
              read: 'Opened items stay here',
              all: 'Activity shows up here',
            },
            markAllRead: 'Mark all read',
            pipelineRef: 'Pipeline run {runId}',
            eventCount: '{count} events',
            reason: {
              opened: 'Opened', closed: 'Closed', merged: 'Merged',
              reopened: 'Reopened', commented: 'New comment', pipeline_done: 'Pipeline finished',
            },
          },
          retry: 'Retry',
          pipeline: {
            status: { success: 'Success', failure: 'Failed', running: 'Running', cancelled: 'Cancelled', skipped: 'Skipped', unknown: 'Unknown' },
            filter: { failure: 'Failures only', running: 'Running', all: 'All' },
            emptyList: 'No matching pipelines',
            emptyJobs: 'No job information',
            noPlatform: 'This platform does not expose pipelines',
            loadFailed: 'Failed to load',
            jobName: 'Job',
            jobStage: 'Stage',
            jobStatus: 'Status',
            jobDuration: 'Duration',
            runNumber: 'Run',
            event: 'Trigger',
            duration: 'Duration',
            jobs: 'Jobs',
            openRun: 'Open in browser',
            quote: 'Quote in chat',
            detail: { back: 'Back' },
          },
          empty: {
            noProjectHeader: 'Which project?',
            noProjectBody: 'Pick a project.',
            chooseProject: 'Choose a project',
            noBindingHeader: 'Which repository?',
            noBindingBody: 'Not bound yet.',
            bindRepo: 'Bind a repository',
          },
          bind: {
            title: 'Bind repository',
            fromRemote: 'Pick a local remote',
            platform: 'Platform',
            platformAuto: 'Detect',
            platformGitea: 'Gitea / Forgejo',
            manual: 'Enter a repository URL',
            urlPlaceholder: 'https://...',
            submit: 'Bind',
            nonOfficialHost: 'non-official host',
            change: 'Change repository',
            openRepo: 'Open repository',
            unbind: 'Unbind',
          },
          detail: { back: 'Back', openBrowser: 'Open', analyze: 'Analyze', loadOlder: 'Load older' },
          error: {
            auth: 'Auth failed',
            rateLimit: 'Rate limited',
            network: 'Network',
            noCredential: 'Repository not accessible or no access token configured',
            generic: 'Failed',
          },
        },
      },
    },
  })
}

/**
 * FilterSelect stub.
 *
 * The real component is a popup, so "which options are offered" cannot be read
 * off the rendered DOM without opening a menu. The stub exposes the `options`
 * prop (the choice vocabulary) and the resolved caption/current value as data
 * attributes, which is exactly the contract the panel promises the filter bar.
 */
const FilterSelectStub = {
  name: 'FilterSelect',
  props: ['modelValue', 'options', 'caption', 'allLabel', 'allValue', 'menuWidth', 'disabled'],
  emits: ['update:modelValue'],
  template: `<div class="filter-select-stub"
    :data-caption="caption"
    :data-value="String(modelValue)"
    :data-options="(options || []).map(o => o.label).join(',')" />`,
}

/** Labels of the state filter's real options, read off the FilterSelect stub. */
function stateFilterOptions(wrapper: { findAll: (sel: string) => { attributes: (n: string) => string | undefined }[] }) {
  const filter = wrapper.findAll('.filter-select-stub').find(f => f.attributes('data-caption') === 'State')
  return (filter?.attributes('data-options') ?? '').split(',').filter(Boolean)
}

const globalOpts = {
  plugins: [makeI18n()],
  stubs: {
    LoadingIndicator: true,
    RefreshButton: true,
    ModalDialog: true,
    ForgeDetail: true,
    FilterSelect: FilterSelectStub,
    PopupMenu: {
      props: ['show'],
      template: '<div class="popup-menu-stub" v-if="show"><slot /></div>',
    },
  },
}

/**
 * Mount the panel and select the Issues tab.
 *
 * The panel now opens on the "unread" tab, so tests about the issue/PR list must
 * switch first. Issues is index 1 (unread is 0).
 */
async function mountOnIssues() {
  const wrapper = mount(ForgePanelContent, {
    props: { active: true, projectPath: '/proj' },
    global: globalOpts,
  })
  await flushPromises()
  await wrapper.findAll('.panel-tab')[1].trigger('click')
  await flushPromises()
  return wrapper
}

describe('ForgePanelContent', () => {
  beforeEach(() => {
    _resetHandlers()
    vi.clearAllMocks()
    state.items.value = []
    state.binding.value = null
    state.suggested.value = null
    state.loading.value = false
    state.error.value = null
    state.isBound.value = false
    state.type.value = 'issue'
    state.state.value = 'open'
    state.mineFilter.value = 'all'
    pipelineState.pipelines.value = []
  })

  it('shows the no-project question card when no project is selected', () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '' },
      global: globalOpts,
    })
    expect(wrapper.text()).toContain('Which project?')
    expect(wrapper.text()).toContain('Choose a project')
    // 空状态也带页头行：窄屏上它是这个页签唯一的图标与名字来源。
    expect(wrapper.find('.forge-header--state').exists()).toBe(true)
    expect(wrapper.find('.forge-header--state .panel-header-icon').exists()).toBe(true)
  })

  it('emits request-project when the choose-project option is clicked', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '' },
      global: globalOpts,
    })
    await wrapper.find('.forge-state .empty-state__action .fbtn').trigger('click')
    expect(wrapper.emitted('request-project')).toBeTruthy()
  })

  it('shows the no-binding question card when the project has no repository', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    expect(wrapper.text()).toContain('Which repository?')
    expect(wrapper.text()).toContain('Bind a repository')
    // 没绑定仓库的空状态同样保留页头行（图标 + 页签名）。
    expect(wrapper.find('.forge-header--state').exists()).toBe(true)
    expect(wrapper.find('.forge-header--state .panel-header-icon').exists()).toBe(true)
  })

  it('renders the item list when bound', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 2, url: 'u', createdAt: '', updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b' },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()
    expect(wrapper.text()).toContain('A bug')
    expect(wrapper.text()).toContain('#7')
    expect(wrapper.find('.forge-row').exists()).toBe(true)
  })

  it('names the current item type in the search placeholder', async () => {
    // The box searches one type at a time, so a shared "issues / PRs" hint
    // promised something the request never did. The hint must also carry the
    // number-search affordance, since that is the only way to discover it.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 2, url: 'u', createdAt: '', updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b' },
    ]

    const issues = await mountOnIssues()
    await flushPromises()
    expect(issues.find('.forge-search input').attributes('placeholder')).toBe('Search issues')

    // The mock's `type` is a plain object, so this second mount is what proves
    // the hint is derived from the active type rather than hard-coded.
    state.type.value = 'pr'
    const prs = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await prs.findAll('.panel-tab')[2].trigger('click')
    await flushPromises()
    expect(prs.find('.forge-search input').attributes('placeholder')).toBe('Search pull requests')
  })

  it('replaces the row chevron with a quote action, matching the task list', async () => {
    // The row click already opens the detail, so the trailing chevron only
    // repeated that. The quote action used to be reachable only by dragging the
    // row; the scheduled-task list puts a button in this slot, so forge rows do
    // the same.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 2, url: 'https://github.com/a/b/issues/7', createdAt: '', updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b' },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()

    const row = wrapper.find('.forge-row')
    expect(row.find('.forge-row-chevron').exists(), 'the chevron must be gone').toBe(false)
    expect(row.find('.forge-row-quote').exists(), 'a quote action must take its place').toBe(true)

    await row.find('.forge-row-quote').trigger('click')

    expect(mockOpenComposer).toHaveBeenCalledTimes(1)
    const ctx = mockOpenComposer.mock.calls[0][0] as {
      quote?: { filePath?: string; language?: string; url?: string }
      label?: string
    }
    expect(ctx.quote?.filePath).toBe('a/b#7')
    expect(ctx.quote?.language).toBe('issue')
    expect(ctx.quote?.url).toBe('https://github.com/a/b/issues/7')
    expect(ctx.label).toBe('a/b#7')
    // `@click.stop`: quoting must not also drill into the detail.
    expect(wrapper.find('forge-detail-stub').exists()).toBe(false)
  })

  it('shows no count badge in the header', async () => {
    // The header used to render items.length — the number of items loaded so
    // far, which starts at the page size (30) and grows on scroll. That is not
    // a total and not an unread count, so it carried no actionable meaning and
    // was removed. This guards against it creeping back.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 2, url: 'u', createdAt: '', updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b' },
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 8, title: 'Another bug', state: 'open', author: 'bob', commentCount: 0, url: 'u', createdAt: '', updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b' },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()
    // Both rows render, yet nothing in the header counts them.
    expect(wrapper.findAll('.forge-row')).toHaveLength(2)
    expect(wrapper.find('.forge-header-count').exists()).toBe(false)
  })

  it('renders the type switch as page tabs (stats-style), not a segmented control', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = await mountOnIssues()
    await flushPromises()
    // Four connected page tabs in the shared PanelTabBar. Pipelines is
    // a peer of Issues and PRs: a CI run is neither, and it needs its own
    // filters, so it cannot be a chip or a filter inside another tab.
    expect(wrapper.find('.panel-tab-bar').exists()).toBe(true)
    const tabs = wrapper.findAll('.panel-tab')
    expect(tabs).toHaveLength(4)
    // The retired segmented-control markup must be gone.
    expect(wrapper.find('.forge-segment').exists()).toBe(false)
    expect(wrapper.find('.forge-segment-btn').exists()).toBe(false)
  })

  it('offers the merged chip on the change-request tab only', async () => {
    // GitLab reports merged as its own MR state and its API rejects
    // state=merged on the issues endpoint; GitHub issues have no merge concept.
    // Offering the chip on the issues tab would present a filter that is
    // always empty.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []

    // Issues tab: no merged option.
    state.type.value = 'issue'
    const issues = await mountOnIssues()
    await flushPromises()
    expect(stateFilterOptions(issues)).not.toContain('Merged')

    // Change-request tab: merged is offered.
    state.type.value = 'pr'
    const prs = await mountOnIssues()
    await flushPromises()
    expect(stateFilterOptions(prs)).toContain('Merged')
  })

  it('switches to the pipelines tab and loads its data', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()

    const tabs = wrapper.findAll('.panel-tab')
    await tabs[3].trigger('click')
    await flushPromises()

    expect(tabs[3].classes()).toContain('active')
    // The pipeline list has its own loader; the issue/PR list must not be
    // reloaded as a side effect of switching.
    expect(mockPipelinesLoad).toHaveBeenCalled()
    expect(mockSetType).not.toHaveBeenCalled()
  })

  it('quotes a pipeline run from its row button instead of showing a chevron', async () => {
    state.binding.value = { platform: 'gitlab', host: 'gitlab.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    pipelineState.pipelines.value = [
      {
        platform: 'gitlab', host: 'gitlab.com', owner: 'a', repo: 'b', id: 11, number: 12,
        name: 'deploy', status: 'success', ref: 'main', sha: 'abcdef1234567', event: 'push',
        actor: 'alice', url: 'https://gitlab.com/a/b/-/pipelines/11', createdAt: '',
        updatedAt: '2026-09-10T00:00:00Z', slug: 'a/b',
      },
    ]
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[3].trigger('click')
    await flushPromises()

    const row = wrapper.find('.forge-pipeline-row')
    expect(row.find('.forge-row-chevron').exists()).toBe(false)
    await row.find('.forge-row-quote').trigger('click')

    expect(mockOpenComposer).toHaveBeenCalledTimes(1)
    const ctx = mockOpenComposer.mock.calls[0][0] as {
      quote?: { filePath?: string; language?: string; url?: string; locators?: Record<string, string> }
    }
    expect(ctx.quote?.language).toBe('pipeline')
    expect(ctx.quote?.filePath).toBe('deploy #12')
    expect(ctx.quote?.locators?.commit).toBe('abcdef1234567')
    // `@click.stop`: quoting must not also drill into the run.
    expect(wrapper.findComponent({ name: 'ForgePipelineDetail' }).exists()).toBe(false)
  })

  it('shows the pipeline status filters instead of the issue state/mine chips', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[3].trigger('click')
    await flushPromises()

    // A run has no open/closed state and no assignee, so there must be no
    // state or assignee filter at all — not one that is shown and ignored.
    const filters = wrapper.findAll('.filter-select-stub')
    expect(filters).toHaveLength(1)
    const labels = filters[0].attributes('data-options')!.split(',')
    // FilterSelect owns the "All" row (from `all-label`), so the caller only
    // supplies the real choices.
    expect(labels).toEqual(['Failures only', 'Running'])
    expect(filters[0].attributes('data-caption')).toBe('State')
    expect(wrapper.text()).not.toContain('Assigned to me')
  })

  it('defaults the pipeline list to failures', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[3].trigger('click')
    await flushPromises()

    // A busy repository produces far more green runs than anyone wants to
    // scroll, and the reason to open this tab is usually "what broke".
    expect(pipelineState.filter.value).toBe('failure')
    const filter = wrapper.find('.filter-select-stub')
    expect(filter.attributes('data-value')).toBe('failure')
    // The pill has no active tint any more — the value itself is the state.
    expect(filter.attributes('data-active')).toBeUndefined()
  })

  it('marks only the active type tab', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    state.type.value = 'issue'
    const wrapper = await mountOnIssues()
    await flushPromises()
    let tabs = wrapper.findAll('.panel-tab')
    // Index 0 is the unread tab; this test is on Issues (index 1).
    expect(tabs[0].classes()).not.toContain('active')
    expect(tabs[1].classes()).toContain('active')
    expect(tabs[2].classes()).not.toContain('active')
    expect(tabs[3].classes()).not.toContain('active')

    // setType is a spy in this harness (it does not mutate state), so assert
    // the click is routed to the right setter rather than the resulting state.
    // Index 2 is the PR tab (0 unread, 1 issues, 2 pr, 3 pipelines).
    await tabs[2].trigger('click')
    expect(mockSetType).toHaveBeenCalledWith('pr')
  })

  it('reloads the issue/PR list when its tab is entered from the activity tab', async () => {
    // Regression: the panel mounts on the Activity tab, and the issue/PR
    // composable has already defaulted its type to 'issue'. setType('issue') is
    // therefore a no-op (its guard returns early), so entering the Issues tab
    // fetched nothing at all and showed whatever state was left over — while
    // every other tab refreshes on entry (Pipelines loads directly, Activity
    // remounts and its own watcher fetches). The user-visible symptom was "it
    // does not auto-refresh the first time, but switching back from PR does".
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    // Drop the mount-time refresh so only the click's effect is observed.
    mockLoad.mockClear()

    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()

    expect(mockLoad, 'entering the Issues tab must fetch its list').toHaveBeenCalled()
  })

  it('does not double-load when the tab actually changes the item type', async () => {
    // The complement: when setType DOES change the type it already loads, so the
    // explicit fallback load must stay out of the way — otherwise every PR
    // switch would fire two identical requests.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.items.value = []
    state.type.value = 'issue'
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    mockLoad.mockClear()
    mockSetType.mockClear()

    await wrapper.findAll('.panel-tab')[2].trigger('click')
    await flushPromises()

    expect(mockSetType).toHaveBeenCalledWith('pr')
    expect(mockLoad, 'setType already loads; a second load would duplicate it').not.toHaveBeenCalled()
  })

  it('uses the GitHub brand icon for the panel identity, semantic glyphs for the type tabs', async () => {
    // The panel header keeps the GitHub brand mark (the forge integration is
    // GitHub-flavoured), but the switch carries distinct semantic glyphs: a
    // circled question mark for issues (the "what's the problem?" reading), the
    // merge arrow for pull/merge requests, and an activity trace for CI runs.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = await mountOnIssues()
    await flushPromises()
    const html = wrapper.html()
    // Header brand mark is still present.
    expect(html).toContain('lucide-github')
    // Each tab gets its own semantic icon, not a shared generic one.
    expect(html).toContain('lucide-circle-question-mark')
    expect(html).toContain('lucide-git-pull-request')
    expect(html).toContain('lucide-activity')
    const tabs = wrapper.findAll('.panel-tab')
    expect(tabs[0].find('.lucide-rss').exists(), 'overview tab uses the rss glyph').toBe(true)
    expect(tabs[1].find('.lucide-circle-question-mark').exists(), 'issues tab uses the question-mark glyph').toBe(true)
    expect(tabs[2].find('.lucide-git-pull-request').exists(), 'PR tab uses the pull-request glyph').toBe(true)
    expect(tabs[3].find('.lucide-activity').exists(), 'pipelines tab uses the activity glyph').toBe(true)
  })

  it('shows the GitHub icon in the unbound fallback card too', async () => {
    state.binding.value = null
    state.isBound.value = false
    state.loading.value = false
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    expect(wrapper.html()).toContain('lucide-github')
    expect(wrapper.html()).not.toContain('lucide-git-pull-request')
  })

  it('renders the binding dialog from the 更换仓库 menu item too', async () => {
    // Both entry points (the fallback card's button and the header badge's
    // 更换仓库 item) funnel into the same single ModalDialog, so the same
    // missing `:open` prop broke both. This pins the header path specifically.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        plugins: [makeI18n()],
        stubs: {
          LoadingIndicator: true,
          RefreshButton: true,
          ForgeDetail: true,
          // Keep the real PopupMenu: the menu is what we click through.
        },
      },
      attachTo: document.body,
    })
    await flushPromises()

    // Open the badge menu. PopupMenu teleports to body, so query the document
    // rather than the wrapper.
    await wrapper.find('.forge-repo-badge').trigger('click')
    // PopupMenu teleports and opens on the next tick; wait for its rows rather
    // than guessing a delay.
    await vi.waitFor(() => {
      const items = Array.from(document.body.querySelectorAll('.forge-repo-menu-item'))
      expect(items.length, 'the switcher menu should list change + open + unbind').toBe(3)
    })
    const items = Array.from(document.body.querySelectorAll('.forge-repo-menu-item'))
    ;(items[0] as HTMLElement).click()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.modal-overlay'), '更换仓库 must open the dialog').not.toBeNull()
      expect(document.body.querySelector('.forge-bind-form')).not.toBeNull()
    })

    wrapper.unmount()
    document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
    document.body.querySelectorAll('.popup-menu').forEach(el => el.remove())
  })

  it('opens the repository in a new tab from the header dropdown', async () => {
    // The entry has to be a real anchor: the browser then handles the new tab
    // (and middle-click / "copy link") natively, which window.open cannot.
    state.binding.value = {
      platform: 'gitlab',
      host: 'git.internal.corp:8080',
      scheme: 'http',
      owner: 'acme',
      repo: 'widgets',
      slug: 'acme/widgets',
    }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        plugins: [makeI18n()],
        stubs: { LoadingIndicator: true, RefreshButton: true, ForgeDetail: true },
      },
      attachTo: document.body,
    })
    await flushPromises()

    await wrapper.find('.forge-repo-badge').trigger('click')
    await vi.waitFor(() => {
      expect(document.body.querySelector('.forge-repo-menu-item[href]'), 'the dropdown must expose an anchor entry').not.toBeNull()
    })

    const link = document.body.querySelector('.forge-repo-menu-item[href]') as HTMLAnchorElement | null
    // The resolved API scheme is reused, not assumed https: this instance is
    // reached over plain http, so an https URL would not load.
    expect(link!.getAttribute('href')).toBe('http://git.internal.corp:8080/acme/widgets')
    expect(link!.getAttribute('target')).toBe('_blank')
    // reverse tabnabbing guard — the opened page must not get window.opener.
    expect(link!.getAttribute('rel')).toContain('noopener')

    // The full address is shown in the menu, not only hidden in the link title,
    // and a copy button copies it without closing the menu (so the check is
    // visible). Copying must not trigger the menu's own close-on-click.
    const urlRow = document.body.querySelector('.forge-repo-url-row')
    expect(urlRow?.querySelector('.forge-repo-url-text')?.textContent).toBe('http://git.internal.corp:8080/acme/widgets')
    const copyBtn = urlRow?.querySelector('.forge-repo-copy-btn') as HTMLElement | null
    expect(copyBtn, 'the repository address row must carry a copy button').not.toBeNull()
    mockCopyText.mockClear()
    copyBtn!.click()
    await nextTick()
    expect(mockCopyText).toHaveBeenCalledTimes(1)
    expect(mockCopyText.mock.calls[0][0]).toBe('http://git.internal.corp:8080/acme/widgets')
    expect(document.body.querySelector('.forge-repo-menu-item[href]'), 'menu stays open after copying').not.toBeNull()

    wrapper.unmount()
    document.body.querySelectorAll('.popup-menu').forEach(el => el.remove())
  })

  it('omits the open-repository entry when the binding is incomplete', async () => {
    // A partial binding would yield a URL that 404s; hiding the entry is
    // better than rendering a dead link.
    state.binding.value = { platform: 'github', host: '', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        plugins: [makeI18n()],
        stubs: { LoadingIndicator: true, RefreshButton: true, ForgeDetail: true },
      },
      attachTo: document.body,
    })
    await flushPromises()

    await wrapper.find('.forge-repo-badge').trigger('click')
    await vi.waitFor(() => {
      const items = Array.from(document.body.querySelectorAll('.forge-repo-menu-item'))
      expect(items.length, 'only change + unbind remain').toBe(2)
    })
    expect(document.body.querySelector('.forge-repo-menu-item[href]')).toBeNull()

    wrapper.unmount()
    document.body.querySelectorAll('.popup-menu').forEach(el => el.remove())
  })

  it('actually renders the binding dialog when the button is clicked', async () => {
    // Regression: the dialog was mounted with `v-if="bindDialogOpen"` but no
    // `:open` prop. ModalDialog gates rendering on its own everOpened latch,
    // which only flips inside the props.open watcher — so the dialog never
    // appeared and the button looked dead. The shared globalOpts stubs
    // ModalDialog away, which is exactly why this slipped through, so this
    // case mounts the REAL component.
    state.binding.value = null
    state.isBound.value = false
    state.loading.value = false
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        plugins: [makeI18n()],
        stubs: {
          LoadingIndicator: true,
          RefreshButton: true,
          ForgeDetail: true,
          PopupMenu: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
        },
      },
      attachTo: document.body,
    })
    await flushPromises()

    // Nothing rendered before the click.
    expect(document.body.querySelector('.modal-overlay')).toBeNull()

    const button = wrapper.findAll('.forge-state .empty-state__action button')[0]
    expect(button.text()).toContain('Bind a repository')
    await button.trigger('click')

    // The dialog body must be in the DOM (ModalDialog teleports to body).
    await vi.waitFor(() => {
      expect(document.body.querySelector('.modal-overlay'), 'clicking Bind must open the dialog').not.toBeNull()
      expect(document.body.querySelector('.forge-bind-form')).not.toBeNull()
    })

    wrapper.unmount()
    document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
  })

  it('fallback card offers only manual binding (no suggestion button)', async () => {
    // The backend auto-binds official hosts, so the panel no longer renders a
    // "use detected repository" shortcut — the card is a fallback for cases
    // where nothing could be bound automatically.
    state.binding.value = null
    state.isBound.value = false
    state.loading.value = false
    state.items.value = []
    state.suggested.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    const buttons = wrapper.findAll('.forge-state .empty-state__action button')
    expect(buttons).toHaveLength(1)
    expect(buttons[0].text()).toContain('Bind a repository')
    // Even with a suggestion present, no shortcut button is rendered.
    expect(wrapper.text()).not.toContain('acme/widgets')
  })

  it('registers a back handler that closes the open detail view', async () => {
    // The edge-swipe gesture and the Android hardware back button both dispatch
    // through this registry, so a registered handler is what makes them work.
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'acme/widgets' },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()

    // On the list view there is nothing to go back to.
    expect(canNavigateBack()).toBe(false)

    await wrapper.find('.forge-row').trigger('click')
    expect(canNavigateBack()).toBe(true)

    expect(handleBackNavigation()).toBe(true)
    await wrapper.vm.$nextTick()
    // Detail closed -> the list header is visible again.
    expect(wrapper.find('.forge-header').exists()).toBe(true)
    expect(canNavigateBack()).toBe(false)
  })

  it('does not intercept back when the panel is inactive', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'acme/widgets' },
    ]
    // This test is specifically about an INACTIVE panel, so it must not use the
    // active-by-default helper.
    const wrapper = mount(ForgePanelContent, {
      props: { active: false, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()
    await wrapper.find('.forge-row').trigger('click')
    // Even with a detail open, an inactive tab must not swallow the back press.
    expect(canNavigateBack()).toBe(false)
  })

  it('shows the bound repository slug as a clickable switcher', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    const badge = wrapper.find('.forge-repo-badge')
    expect(badge.exists()).toBe(true)
    expect(badge.text()).toContain('acme/widgets')
  })

  it('opens the switcher menu with change and unbind actions', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    expect(wrapper.find('.forge-repo-menu-item').exists()).toBe(false)

    await wrapper.find('.forge-repo-badge').trigger('click')
    const items = wrapper.findAll('.forge-repo-menu-item')
    expect(items).toHaveLength(3)
    expect(items[0].text()).toContain('Change repository')
    expect(items[1].text()).toContain('Open repository')
    expect(items[2].text()).toContain('Unbind')
  })

  it('unbind calls the delete endpoint and refreshes', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = []
    mockLoadBinding.mockClear()
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()
    await wrapper.find('.forge-repo-badge').trigger('click')
    // Unbind is the last entry; the open-repository anchor sits before it.
    await wrapper.findAll('.forge-repo-menu-item')[2].trigger('click')
    await flushPromises()
    expect(mockDeleteBinding).toHaveBeenCalledTimes(1)
    // refresh() re-reads the binding so the unbound card takes over.
    expect(mockLoadBinding).toHaveBeenCalled()
  })

  it('shows the error card with a retry action on failure', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.error.value = { message: 'bad credentials', code: 'ForgeAuthFailed' }
    const wrapper = await mountOnIssues()
    await flushPromises()
    expect(wrapper.text()).toContain('Auth failed')
    expect(wrapper.text()).toContain('bad credentials')
    expect(wrapper.text()).toContain('Retry')
  })

  it('gives a not-found on an uncredentialed host its own error title', async () => {
    // Private repositories answer 404 rather than 403, so the platform's own
    // "Project Not Found" sends the user hunting for a typo in the repository
    // path when the real fix is to add a token. The server classifies that case
    // as ForgeNoCredential and the panel must surface a matching title.
    //
    // The assertion targets .forge-error-title specifically: the server's own
    // message (rendered below it) also mentions the token, so a text-contains
    // check on the whole card would pass even with the title mapping removed.
    state.binding.value = { platform: 'gitlab', host: 'gitlab.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.error.value = {
      message: 'gitlab has no access token configured for gitlab.com',
      code: 'ForgeNoCredential',
    }
    const wrapper = await mountOnIssues()
    await flushPromises()

    const title = wrapper.find('.forge-error-title')
    expect(title.exists()).toBe(true)
    expect(title.text()).toBe('Repository not accessible or no access token configured')
    expect(title.text()).not.toBe('Failed to load')
    // The server's message is still shown verbatim underneath the title.
    expect(wrapper.find('.forge-error-body').text()).toContain('gitlab.com')
  })

  it('opens the quote bar from the detail view with the same typed payload as the row', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', type: 'issue', number: 7, title: 'A bug', state: 'open', author: 'alice', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'acme/widgets' },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()

    // The detail only mounts once a row is opened.
    await wrapper.find('.forge-row').trigger('click')
    await wrapper.vm.$nextTick()

    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists(), 'the detail child must be mounted to test the passthrough').toBe(true)

    detail.vm.$emit('quote', { item: { type: 'issue', number: 7, title: 'A bug', url: 'u', slug: 'acme/widgets' } })

    // Same builder as the row: a generic `{url}` chip would render this as a
    // plain link, so the same issue produced two different cards depending on
    // where it was quoted.
    expect(mockOpenComposer).toHaveBeenCalledTimes(1)
    const ctx = mockOpenComposer.mock.calls[0][0] as {
      quote?: { filePath?: string; language?: string; url?: string }
    }
    expect(ctx.quote?.filePath).toBe('acme/widgets#7')
    expect(ctx.quote?.language).toBe('issue')
    expect(ctx.quote?.url).toBe('u')
  })
})

describe('ForgePanelContent unread rows', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    unreadCount.current!.value = 0
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', slug: 'a/b' }
    state.isBound.value = true
    state.error.value = null
  })

  it('marks only the unread rows and gives them an unread dot', async () => {
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 7, title: 'Seen', state: 'open', author: 'alice', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'a/b', unread: false },
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 8, title: 'New', state: 'open', author: 'bob', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'a/b', unread: true },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()

    const rows = wrapper.findAll('.forge-row')
    expect(rows).toHaveLength(2)
    // The user must be able to tell WHICH rows are new — that is the whole point
    // of the change.
    expect(rows[0].classes()).not.toContain('unread')
    expect(rows[1].classes()).toContain('unread')
    expect(rows[0].find('.forge-unread-dot').exists()).toBe(false)
    expect(rows[1].find('.forge-unread-dot').exists()).toBe(true)
  })

  it('marks the row read when it is opened', async () => {
    state.items.value = [
      { platform: 'github', host: 'github.com', owner: 'a', repo: 'b', type: 'issue', number: 8, title: 'New', state: 'open', author: 'bob', commentCount: 0, url: 'u', createdAt: '', updatedAt: '', slug: 'a/b', unread: true },
    ]
    const wrapper = await mountOnIssues()
    await flushPromises()

    await wrapper.find('.forge-row').trigger('click')

    // Opening the row is what marks it read.
    expect(state.markItemRead).toHaveBeenCalledTimes(1)
  })

  it('disables "mark all read" when nothing is unread', async () => {
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()

    const btn = wrapper.find('.clear-unread-btn')
    expect(btn.exists()).toBe(true)
    // Nothing unread: the action has nothing to do.
    expect(btn.attributes('disabled')).toBeDefined()
  })

  it('enables "mark all read" and calls the list when something is unread', async () => {
    unreadCount.current!.value = 3
    state.items.value = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()

    const btn = wrapper.find('.clear-unread-btn')
    expect(btn.attributes('disabled')).toBeUndefined()

    await btn.trigger('click')
    expect(state.markAllRead).toHaveBeenCalled()
  })
})

describe('ForgePanelContent unread tab', () => {
  // `ForgeDetail: true` in globalOpts is an ANONYMOUS stub, which
  // findComponent({name}) cannot match — name them so the detail view is
  // observable.
  // A FRESH i18n per describe: reusing the module-level `globalOpts` instance
  // across many mounts trips vue-i18n's devtools setup ("Need to install with
  // app.use function"). The other describes call makeI18n() the same way.
  const opts = {
    ...globalOpts,
    plugins: [makeI18n()],
    stubs: {
      ...globalOpts.stubs,
      ForgeDetail: { name: 'ForgeDetail', props: ['type', 'number'], template: '<div />' },
      ForgePipelineDetail: { name: 'ForgePipelineDetail', props: ['runId'], template: '<div />' },
      // The unread list is exercised in its own test file; here it is a stub so
      // the assertions stay about the host's tab and detail wiring.
      ForgeOverviewList: {
        name: 'ForgeOverviewList',
        props: ['active', 'projectPath'],
        emits: ['open-item'],
        template: '<div class="overview-stub" />',
      },
    },
  }

  beforeEach(() => {
    _resetHandlers()
    vi.clearAllMocks()
    state.items.value = []
    state.binding.value = { slug: 'acme/widgets' }
    state.suggested.value = null
    state.loading.value = false
    state.error.value = null
    state.isBound.value = true
    state.type.value = 'issue'
    state.state.value = 'open'
    state.mineFilter.value = 'all'
  })

  it('lands on the unread tab by default', async () => {
    // The panel opens on "what changed?", not on a category.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(wrapper.find('.overview-stub').exists()).toBe(true)
    // The unread tab is first, so it is the one marked active.
    expect(wrapper.findAll('.panel-tab')[0].classes()).toContain('active')
  })

  it('switching to the overview tab does NOT pass it to items.setType', async () => {
    // 'overview' is not an item type; feeding it to setType would corrupt the
    // issue/PR list's own state.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    // Go to Issues, then back to unread.
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()
    mockSetType.mockClear()

    await wrapper.findAll('.panel-tab')[0].trigger('click')
    await flushPromises()

    expect(mockSetType).not.toHaveBeenCalled()
    expect(wrapper.find('.overview-stub').exists()).toBe(true)
  })

  it('is only active when the panel is active AND the tab is selected', async () => {
    // The list must not keep fetching while the user is on the Issues tab.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ForgeOverviewList' }).props('active')).toBe(true)

    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ForgeOverviewList' }).exists()).toBe(false)
  })

  it('opens the item an unread row points at', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    wrapper.findComponent({ name: 'ForgeOverviewList' }).vm.$emit('open-item', {
      type: 'pr', number: 455, runId: 0, itemKey: 'pr/455',
    })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('number')).toBe(455)
    expect(detail.props('type')).toBe('pr')
  })

  it('routes a pipeline row to the pipeline detail by run id', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    wrapper.findComponent({ name: 'ForgeOverviewList' }).vm.$emit('open-item', {
      type: 'pipeline', number: 0, runId: 555, itemKey: 'pipeline/run:555',
    })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgePipelineDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('runId')).toBe(555)
  })

  it('opens a linked pull request in-panel when the pipeline detail emits open-pr', async () => {
    // The pipeline detail only knows the run, so the host owns the navigation:
    // switching to the PR tab and pointing the issue/PR detail at that number.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    // Get into the pipeline detail first, as a user would.
    wrapper.findComponent({ name: 'ForgeOverviewList' }).vm.$emit('open-item', {
      type: 'pipeline', number: 0, runId: 555, itemKey: 'pipeline/run:555',
    })
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ForgePipelineDetail' }).exists()).toBe(true)

    wrapper.findComponent({ name: 'ForgePipelineDetail' }).vm.$emit('open-pr', 455)
    await flushPromises()

    // The pipeline detail is gone and the PR detail is showing the linked PR.
    expect(wrapper.findComponent({ name: 'ForgePipelineDetail' }).exists()).toBe(false)
    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('type')).toBe('pr')
    expect(detail.props('number')).toBe(455)

    // The tab bar is hidden while a detail is open (the detail replaces the list
    // in place), so the selected tab is asserted after closing it: landing on
    // the PR list — not the Pipelines list — is what proves the switch happened.
    await detail.vm.$emit('back')
    await flushPromises()
    const tabs = wrapper.findAll('.panel-tab')
    expect(tabs).toHaveLength(4)
    expect(tabs[2].classes(), 'the PR tab must be the selected one').toContain('active')
    expect(tabs[3].classes()).not.toContain('active')
  })

  it('opens a pipeline in-panel when the PR detail emits open-pipeline', async () => {
    // The reverse of the linked-PR jump: the PR detail's CI section knows only
    // the run id, so the host switches to the Pipelines tab and opens it.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    // Get into a PR detail first, as a user would.
    wrapper.findComponent({ name: 'ForgeOverviewList' }).vm.$emit('open-item', {
      type: 'pr', number: 455, runId: 0, itemKey: 'pr/455',
    })
    await flushPromises()
    const prDetail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(prDetail.exists()).toBe(true)

    prDetail.vm.$emit('open-pipeline', 777)
    await flushPromises()

    expect(wrapper.findComponent({ name: 'ForgeDetail' }).exists()).toBe(false)
    const pipeDetail = wrapper.findComponent({ name: 'ForgePipelineDetail' })
    expect(pipeDetail.exists()).toBe(true)
    expect(pipeDetail.props('runId')).toBe(777)
    expect(mockPipelinesLoad).toHaveBeenCalled()

    // Closing lands on the Pipelines tab, not back on the PR list.
    await pipeDetail.vm.$emit('back')
    await flushPromises()
    const tabs = wrapper.findAll('.panel-tab')
    expect(tabs[3].classes(), 'the Pipelines tab must be the selected one').toContain('active')
  })

  it('header "mark all read" also clears the unread rows', async () => {
    // Without this the badge would hit zero while the unread rows kept their
    // dots — the list and the badge disagreeing, which is the bug this feature
    // exists to fix. The stub records clearLocal so the call is observable.
    unreadCount.current!.value = 3
    const cleared: string[] = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        ...opts,
        stubs: {
          ...opts.stubs,
          ForgeOverviewList: {
            name: 'ForgeOverviewList',
            props: ['active', 'projectPath'],
            emits: ['open-item'],
            template: '<div class="overview-stub" />',
            methods: { clearLocal() { cleared.push('cleared') }, reload() {} },
          },
        },
      },
    })
    await flushPromises()

    const btn = wrapper.find('.clear-unread-btn')
    expect(btn.attributes('disabled')).toBeUndefined()
    await btn.trigger('click')
    await flushPromises()

    expect(state.markAllRead).toHaveBeenCalled()
    expect(cleared).toEqual(['cleared'], 'the unread rows must be cleared too')
  })

  it('shows each tab its OWN glyph in the empty state', async () => {
    // A tab with nothing in it should still look like itself. The glyph comes
    // from the tab registry, so this also guards the class of bug where an icon
    // is referenced in the template but missing from the import list — vue-tsc
    // does not check that (strictTemplates is off), so the element silently
    // renders nothing.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    /** The empty state's glyph class, or '' when no icon rendered. */
    const emptyGlyph = () =>
      wrapper.find('.empty-state__icon').attributes('class') ?? ''

    // 动态 tab is the default; its list is stubbed, so drive the real list's
    // empty branch through the panel's own issue/pipeline tabs instead.
    // Issues (index 1) with an empty list.
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()
    expect(emptyGlyph(), 'issues empty state').toContain('circle-question-mark')

    // Pipelines (index 3).
    await wrapper.findAll('.panel-tab')[3].trigger('click')
    await flushPromises()
    expect(emptyGlyph(), 'pipeline empty state').toContain('activity')
  })

  it('gives the PR empty state the PR glyph, not the issue one', async () => {
    // The issue and PR lists share ONE empty state, so its glyph is derived from
    // items.type. That must be read at render time — hardcoding either glyph
    // would make one of the two tabs lie about which list is empty.
    //
    // items.type is a plain object in this harness (not a ref), so it cannot be
    // mutated after mount to force a re-render; preset it and then mount.
    state.type.value = 'pr'
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()

    expect(wrapper.find('.empty-state__icon').attributes('class')).toContain('git-pull-request')
  })

  it('passes active=false through the composite when the dock tab is inactive', async () => {
    // The composite is `props.active && activeTab === 'overview'`. The tab half is
    // covered above; without this the `active &&` half could be dropped silently
    // and the list would fetch while the whole panel is off-screen.
    const wrapper = mount(ForgePanelContent, {
      props: { active: false, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(wrapper.findComponent({ name: 'ForgeOverviewList' }).props('active')).toBe(false)
  })

  it('loads the pipeline list when opening a pipeline row', async () => {
    // Otherwise closing the detail lands on the Pipelines tab with an empty list
    // ("No matching pipelines") for a repository that has runs.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    mockPipelinesLoad.mockClear()

    wrapper.findComponent({ name: 'ForgeOverviewList' }).vm.$emit('open-item', {
      type: 'pipeline', number: 0, runId: 555, itemKey: 'pipeline/run:555',
    })
    await flushPromises()

    expect(mockPipelinesLoad).toHaveBeenCalled()
  })

  it('header refresh reloads the unread list, not an invisible one', async () => {
    // On the default unread tab the old code reloaded the issue/PR list, so the
    // button appeared dead.
    const reloaded: string[] = []
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: {
        ...opts,
        stubs: {
          ...opts.stubs,
          ForgeOverviewList: {
            name: 'ForgeOverviewList',
            props: ['active', 'projectPath'],
            emits: ['open-item'],
            template: '<div class="overview-stub" />',
            methods: { reload() { reloaded.push('reload') }, clearLocal() {} },
          },
        },
      },
    })
    await flushPromises()
    mockLoad.mockClear()

    // The header refresh button is the last one in the header row.
    const refresh = wrapper.findAll('.forge-header-actions button').at(-1)!
    await refresh.trigger('click')
    await flushPromises()

    // At least once (the click); mounting may add another. What matters is that
    // the VISIBLE list was reloaded and the invisible one was not.
    expect(reloaded.length).toBeGreaterThan(0)
    expect(mockLoad).not.toHaveBeenCalled()
  })
})

/**
 * The header refresh button must spin for whichever tab is on screen.
 *
 * Each tab's list owns its own `loading` flag (issues/PR, pipelines, activity),
 * so a button bound to only one of them looks dead on the other two — the user
 * clicks refresh, a request really runs, and nothing moves.
 */
describe('ForgePanelContent header refresh spin', () => {
  /** The activity list stub's loading flag, controllable from the test. */
  const overviewChild = { loading: false }

  const opts = {
    plugins: [makeI18n()],
    stubs: {
      LoadingIndicator: true,
      ModalDialog: true,
      ForgeDetail: true,
      ForgePipelineDetail: true,
      PopupMenu: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
      ForgeOverviewList: {
        name: 'ForgeOverviewList',
        props: ['active', 'projectPath'],
        emits: ['open-item'],
        template: '<div class="overview-stub" />',
        computed: { loading: () => overviewChild.loading },
        methods: { reload() {}, clearLocal() {} },
        expose: ['reload', 'clearLocal', 'loading'],
      },
      // Named stub so the loading prop the host computes is observable; an
      // anonymous `true` stub would render nothing to assert against.
      RefreshButton: {
        name: 'RefreshButton',
        props: ['loading'],
        emits: ['click'],
        template: '<button class="refresh-stub" :data-loading="String(!!loading)" />',
      },
    },
  }

  /** The header refresh button's rendered loading state. */
  function spinning(wrapper: ReturnType<typeof mount>): boolean {
    return wrapper.find('.refresh-stub').attributes('data-loading') === 'true'
  }

  beforeEach(() => {
    _resetHandlers()
    vi.clearAllMocks()
    state.items.value = []
    state.binding.value = { slug: 'acme/widgets' }
    state.loading.value = false
    state.error.value = null
    state.isBound.value = true
    pipelineState.loading.value = false
    pipelineState.error.value = null
    overviewChild.loading = false
  })

  it('spins for the issue/PR list while it is loading', async () => {
    state.loading.value = true
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()

    expect(spinning(wrapper)).toBe(true)
  })

  it('spins for the pipeline list while it is loading', async () => {
    // The regression: this tab's loader was invisible to the header button, so
    // clicking refresh on Pipelines spun nothing.
    pipelineState.loading.value = true
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[3].trigger('click')
    await flushPromises()

    expect(spinning(wrapper)).toBe(true)
  })

  it('spins for the activity list while it is loading', async () => {
    overviewChild.loading = true
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(spinning(wrapper)).toBe(true)
  })

  it('does not spin for a list that is not on screen', async () => {
    // The complement: the pipeline list loading in the background must not spin
    // the button while the Issues tab is showing.
    pipelineState.loading.value = true
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    await wrapper.findAll('.panel-tab')[1].trigger('click')
    await flushPromises()

    expect(spinning(wrapper)).toBe(false)
  })
})

/**
 * The bind dialog's pre-submit warning for non-official hosts.
 *
 * The server accepts any host, so an internal GitLab binds fine — which is the
 * point, but it also means nothing else would tell the user their token is
 * about to be sent to a host ClawBench does not vouch for. These tests pin that
 * the warning appears BEFORE submit, and only when it is actually warranted.
 *
 * Mounts the real ModalDialog (the shared globalOpts stubs it away), the same
 * way the dialog-rendering regression tests above do.
 */
describe('ForgePanelContent non-official host warning', () => {
  const warningOpts = {
    plugins: [makeI18n()],
    stubs: {
      LoadingIndicator: true,
      RefreshButton: true,
      ForgeDetail: true,
      PopupMenu: { props: ['show'], template: '<div v-if="show"><slot /></div>' },
    },
  }

  beforeEach(() => {
    _resetHandlers()
    vi.clearAllMocks()
    state.binding.value = null
    state.isBound.value = false
    state.loading.value = false
    state.items.value = []
    mockFetchRemotes.mockResolvedValue({ remotes: [] })
  })

  afterEach(() => {
    document.body.querySelectorAll('.modal-overlay').forEach(el => el.remove())
    document.body.querySelectorAll('.popup-menu').forEach(el => el.remove())
  })

  /** Mount the unbound panel and open the bind dialog. */
  async function openDialog() {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: warningOpts,
      attachTo: document.body,
    })
    await flushPromises()
    const button = wrapper.findAll('.forge-state .empty-state__action button')[0]
    await button.trigger('click')
    await flushPromises()
    return wrapper
  }

  it('warns while typing an internal GitLab URL, before submit', async () => {
    const wrapper = await openDialog()
    const input = document.body.querySelector('.forge-input') as HTMLInputElement
    expect(input, 'the manual URL input must be rendered').not.toBeNull()

    input.value = 'https://git.internal.corp:8443/acme/widgets.git'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    const warning = document.body.querySelector('.forge-bind-warning')
    expect(warning, 'a non-official host must warn before submit').not.toBeNull()
    expect(warning!.textContent).toContain('non-official host')
    // The bind button must stay enabled: this warns, it does not block.
    const submit = document.body.querySelector('.fbtn-primary') as HTMLButtonElement
    expect(submit.disabled, 'the warning must not block binding').toBe(false)

    wrapper.unmount()
  })

  it('does not warn for github.com', async () => {
    const wrapper = await openDialog()
    const input = document.body.querySelector('.forge-input') as HTMLInputElement

    input.value = 'https://github.com/acme/widgets.git'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    expect(document.body.querySelector('.forge-bind-warning')).toBeNull()

    wrapper.unmount()
  })

  it('warns for the scp remote form too', async () => {
    // `git remote -v` shows this form for most SSH clones; missing it would
    // silently skip the warning on a very common path.
    const wrapper = await openDialog()
    const input = document.body.querySelector('.forge-input') as HTMLInputElement

    input.value = 'git@git.internal.corp:acme/widgets.git'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    expect(document.body.querySelector('.forge-bind-warning')).not.toBeNull()

    wrapper.unmount()
  })

  it('hints on a non-official remote row, since rows bind on click', async () => {
    mockFetchRemotes.mockResolvedValue({
      remotes: [
        { name: 'origin', url: 'https://git.internal.corp/acme/widgets.git', platform: 'gitlab', host: 'git.internal.corp', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' },
        { name: 'upstream', url: 'https://github.com/acme/other.git', platform: 'github', host: 'github.com', owner: 'acme', repo: 'other', slug: 'acme/other' },
      ],
    })
    const wrapper = await openDialog()

    const rows = document.body.querySelectorAll('.forge-remote-row')
    expect(rows.length).toBe(2)
    // A row commits a binding on click, so the hint is the only pre-submit
    // signal available on this path.
    expect(rows[0].querySelector('.forge-remote-warning'), 'self-hosted row must hint').not.toBeNull()
    expect(rows[1].querySelector('.forge-remote-warning'), 'github.com row must not hint').toBeNull()

    wrapper.unmount()
  })

  it('shows the scheme badge only for remotes that state one', async () => {
    // An http-only internal instance looks identical to an https one otherwise,
    // so the row shows the scheme it actually resolved. An ssh remote states
    // none — that is not the same as https, and guessing it here would
    // contradict the server, which resolves the scheme from the credential hint.
    mockFetchRemotes.mockResolvedValue({
      remotes: [
        { name: 'origin', url: 'http://git.internal.corp/acme/widgets.git', platform: 'gitlab', host: 'git.internal.corp', scheme: 'http', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' },
        { name: 'upstream', url: 'git@git.internal.corp:acme/other.git', platform: 'gitlab', host: 'git.internal.corp', owner: 'acme', repo: 'other', slug: 'acme/other' },
      ],
    })
    const wrapper = await openDialog()

    const rows = document.body.querySelectorAll('.forge-remote-row')
    expect(rows.length).toBe(2)
    expect(rows[0].querySelector('.forge-remote-scheme')?.textContent).toBe('http')
    expect(rows[1].querySelector('.forge-remote-scheme'), 'an ssh remote states no scheme').toBeNull()

    wrapper.unmount()
  })

  it('forwards the remote scheme when binding from a row', async () => {
    // The scheme must reach the server, or an http-only instance would be
    // probed over https and fail with an opaque TLS error.
    mockFetchRemotes.mockResolvedValue({
      remotes: [
        { name: 'origin', url: 'http://git.internal.corp/acme/widgets.git', platform: 'gitlab', host: 'git.internal.corp', scheme: 'http', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' },
      ],
    })
    const wrapper = await openDialog()

    const row = document.body.querySelector('.forge-remote-row') as HTMLElement
    row.click()
    await flushPromises()

    expect(mockSetBinding).toHaveBeenCalledWith(
      expect.objectContaining({ host: 'git.internal.corp', scheme: 'http' }),
    )

    wrapper.unmount()
  })

  it('lets the platform picker override the remote inference', async () => {
    // A self-hosted host cannot say what it runs, so the server suggests
    // "GitLab" for anything that is not github.com. The user is the one who
    // knows it is Gitea, and their choice must reach the server — otherwise the
    // binding is created for the wrong API and every request 404s.
    mockFetchRemotes.mockResolvedValue({
      remotes: [
        { name: 'origin', url: 'https://git.internal.corp/acme/widgets.git', platform: 'gitlab', host: 'git.internal.corp', scheme: 'https', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' },
      ],
    })
    const wrapper = await openDialog()

    const select = document.body.querySelector('.forge-select') as HTMLSelectElement
    expect(select, 'the platform picker must be rendered').not.toBeNull()
    select.value = 'gitea'
    select.dispatchEvent(new Event('change'))
    await nextTick()

    const row = document.body.querySelector('.forge-remote-row') as HTMLElement
    row.click()
    await flushPromises()

    expect(mockSetBinding).toHaveBeenCalledWith(
      expect.objectContaining({ platform: 'gitea', host: 'git.internal.corp' }),
    )

    wrapper.unmount()
  })

  it('does not carry a cancelled platform picker into the next binding', async () => {
    // The picker outranks the remote's own inference, so a stale "gitea" from a
    // cancelled dialog would bind a github.com remote as Gitea.
    mockFetchRemotes.mockResolvedValue({
      remotes: [
        { name: 'origin', url: 'https://github.com/acme/widgets.git', platform: 'github', host: 'github.com', scheme: 'https', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' },
      ],
    })
    const wrapper = await openDialog()

    const select = document.body.querySelector('.forge-select') as HTMLSelectElement
    select.value = 'gitea'
    select.dispatchEvent(new Event('change'))
    await nextTick()

    ;(document.body.querySelector('.modal-close-btn') as HTMLElement).click()
    await flushPromises()

    const reopen = wrapper.findAll('.forge-state .empty-state__action button')[0]
    await reopen.trigger('click')
    await flushPromises()

    const row = document.body.querySelector('.forge-remote-row') as HTMLElement
    row.click()
    await flushPromises()

    expect(mockSetBinding).toHaveBeenCalledWith(
      expect.objectContaining({ platform: 'github', host: 'github.com' }),
    )

    wrapper.unmount()
  })

  it('sends the picked platform with a manual URL', async () => {
    mockFetchRemotes.mockResolvedValue({ remotes: [] })
    const wrapper = await openDialog()

    const select = document.body.querySelector('.forge-select') as HTMLSelectElement
    select.value = 'gitea'
    select.dispatchEvent(new Event('change'))
    await nextTick()

    const input = document.body.querySelector('.forge-input') as HTMLInputElement
    input.value = 'https://git.internal.corp/acme/widgets.git'
    input.dispatchEvent(new Event('input'))
    await nextTick()

    const submit = Array.from(document.body.querySelectorAll('button'))
      .find(b => b.textContent?.trim() === 'Bind') as HTMLElement
    submit.click()
    await flushPromises()

    expect(mockSetBinding).toHaveBeenCalledWith(
      expect.objectContaining({ url: 'https://git.internal.corp/acme/widgets.git', platform: 'gitea' }),
    )

    wrapper.unmount()
  })
})

/**
 * Notification deep-link: a clicked forge notification (or completion card)
 * publishes a target that the panel must open — including when the forge tab is
 * ALREADY active, where switchTab() is a no-op and the module-level ref change
 * is the only signal the panel gets.
 */
describe('ForgePanelContent forge deep-link', () => {
  const opts = {
    ...globalOpts,
    plugins: [makeI18n()],
    stubs: {
      ...globalOpts.stubs,
      ForgeDetail: { name: 'ForgeDetail', props: ['type', 'number'], template: '<div />' },
      ForgePipelineDetail: { name: 'ForgePipelineDetail', props: ['runId'], template: '<div />' },
      ForgeOverviewList: {
        name: 'ForgeOverviewList',
        props: ['active', 'projectPath'],
        emits: ['open-item'],
        template: '<div class="overview-stub" />',
      },
    },
  }

  beforeEach(() => {
    _resetHandlers()
    vi.clearAllMocks()
    clearPendingForgeTarget()
    state.items.value = []
    state.binding.value = { slug: 'acme/widgets' }
    state.suggested.value = null
    state.loading.value = false
    state.error.value = null
    state.isBound.value = true
    state.type.value = 'issue'
    state.state.value = 'open'
    state.mineFilter.value = 'all'
  })

  it('opens a PR target on mount when the panel was not mounted yet', async () => {
    // The target is published while the user has never opened the forge tab, so
    // the panel's lazy TabPanel mounts it afterwards — mount is the only chance
    // it gets to see the target.
    setPendingForgeTarget({ type: 'pr', number: 455, runId: 0, itemKey: 'pr/455' })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('type')).toBe('pr')
    expect(detail.props('number')).toBe(455)
  })

  it('opens a pipeline target by run id, not by its number', async () => {
    // A pipeline's number is always 0; routing on it would open run 0.
    setPendingForgeTarget({ type: 'pipeline', number: 0, runId: 555, itemKey: 'pipeline/run:555' })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgePipelineDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('runId')).toBe(555)
  })

  it('opens a target that arrives while the panel is already active', async () => {
    // The regression this guards: switchTab('forge') is a no-op when the tab is
    // already active, so nothing would ever look at the target without the ref
    // watcher.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()
    expect(wrapper.findComponent({ name: 'ForgeDetail' }).exists()).toBe(false)

    setPendingForgeTarget({ type: 'issue', number: 9, runId: 0, itemKey: 'issue/9' })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('type')).toBe('issue')
    expect(detail.props('number')).toBe(9)
  })

  it('opens a target that arrived while the panel was inactive, on activation', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: false, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    setPendingForgeTarget({ type: 'pr', number: 12, runId: 0, itemKey: 'pr/12' })
    await flushPromises()
    // Inactive: nothing should have opened yet.
    expect(wrapper.findComponent({ name: 'ForgeDetail' }).exists()).toBe(false)

    await wrapper.setProps({ active: true })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgeDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('number')).toBe(12)
  })

  it('consumes the target exactly once', async () => {
    setPendingForgeTarget({ type: 'pr', number: 455, runId: 0, itemKey: 'pr/455' })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(pendingForgeTarget.value).toBeNull()
    expect(consumePendingForgeTarget()).toBeNull()
  })

  it('leaves a target for ANOTHER project alone (the old panel is still mounted)', async () => {
    // handleOpenForge publishes the target BEFORE hotSwitchProject, because the
    // destination panel must not miss it. At that instant the previous project's
    // panel is still mounted and would see it first — consuming it there would
    // open the wrong project's repository and mark the wrong item read.
    //
    // The destination panel then gets it on its own mount: the project switch
    // replaces the keyed subtree, so a fresh instance consumes it. (That path is
    // covered by "opens a PR target on mount" above.)
    setPendingForgeTarget({
      projectPath: '/other',
      type: 'pr',
      number: 455,
      runId: 0,
      itemKey: 'pr/455',
    })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(wrapper.findComponent({ name: 'ForgeDetail' }).exists()).toBe(false)
    expect(mockMarkForgeRead).not.toHaveBeenCalled()
    // Still armed for the panel that will own it.
    expect(pendingForgeTarget.value?.itemKey).toBe('pr/455')
  })

  it('opens a target with no project attribution (same-project click)', async () => {
    setPendingForgeTarget({ type: 'pr', number: 455, runId: 0, itemKey: 'pr/455' })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(wrapper.findComponent({ name: 'ForgeDetail' }).exists()).toBe(true)
  })

  it('opens a cross-project target once the destination panel mounts', async () => {
    // The destination half of the gate: after hotSwitchProject, the new project's
    // panel mounts with projectPath === target.projectPath and must consume it.
    setPendingForgeTarget({
      projectPath: '/other',
      type: 'pipeline',
      number: 0,
      runId: 555,
      itemKey: 'pipeline/run:555',
    })

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/other' },
      global: opts,
    })
    await flushPromises()

    const detail = wrapper.findComponent({ name: 'ForgePipelineDetail' })
    expect(detail.exists()).toBe(true)
    expect(detail.props('runId')).toBe(555)
    expect(pendingForgeTarget.value).toBeNull()
  })

  it('marks the deep-linked item read with its opaque key', async () => {
    // A pipeline's key cannot be rebuilt from (type, number) — it must be sent
    // verbatim, or the run stays unread forever.
    setPendingForgeTarget({ type: 'pipeline', number: 0, runId: 555, itemKey: 'pipeline/run:555' })

    mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    expect(mockMarkForgeRead).toHaveBeenCalledWith('pipeline/run:555')
  })

  // The repository menu teleports to <body> with a fixed z-index and the dock
  // buttons use @click.stop, so its document-level outside-click handler never
  // fires on a tab switch. Without an explicit close it stays open over the
  // panel that replaced forge.
  it('closes the repository menu when the panel becomes inactive', async () => {
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    await wrapper.find('.forge-repo-badge').trigger('click')
    await flushPromises()
    expect(wrapper.vm.repoMenuOpen).toBe(true)

    await wrapper.setProps({ active: false })
    await flushPromises()
    expect(wrapper.vm.repoMenuOpen).toBe(false)
  })

  it('leaves the repository menu open when unrelated props change', async () => {
    // Guard against an over-eager watcher: a re-render triggered by something
    // other than the active flag must not dismiss an open menu.
    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: opts,
    })
    await flushPromises()

    await wrapper.find('.forge-repo-badge').trigger('click')
    await flushPromises()
    expect(wrapper.vm.repoMenuOpen).toBe(true)

    await wrapper.setProps({ projectPath: '/proj2' })
    await flushPromises()
    expect(wrapper.vm.repoMenuOpen).toBe(true)
  })
})

describe('ForgePanelContent — header buttons', () => {
  it('names its header buttons through tooltips', async () => {
    state.binding.value = { platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets' }
    state.isBound.value = true
    const wrapper = await mountOnIssues()
    await nextTick()

    // The buttons are icons only: `title` is the one place the wording lives,
    // and it is also what ActionBar copies into the "more" menu.
    const header = wrapper.find('.forge-header')
    const bar = wrapper.find('.forge-header-actions')
    expect(bar.classes()).not.toContain('ab--labels')
    // RefreshButton is stubbed (`true`) in this suite, so only the mark-all-read
    // button is in the DOM; assert that one explicitly.
    const clear = header.find('.clear-unread-btn')
    expect(clear.find('.action-label').exists()).toBe(false)
    expect(clear.attributes('title')).toBeTruthy()
  })
})

describe('ForgePanelContent — poll health', () => {
  // A failing background poll is invisible by construction: the lists come from
  // live reads and keep working, so without this banner the panel looks healthy
  // while event-triggered tasks silently never fire.
  it('shows the recorded poll failure', async () => {
    state.binding.value = {
      platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets',
      syncError: { error: 'list issue page 1: 502 Bad Gateway', occurredAt: '2026-11-20T10:00:00Z' },
    }
    state.isBound.value = true

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()

    expect(wrapper.find('.forge-sync-error').exists()).toBe(true)
    expect(wrapper.find('.forge-sync-error-reason').text()).toContain('502 Bad Gateway')
  })

  it('hides it when the last poll succeeded', async () => {
    state.binding.value = {
      platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets', slug: 'acme/widgets',
    }
    state.isBound.value = true

    const wrapper = mount(ForgePanelContent, {
      props: { active: true, projectPath: '/proj' },
      global: globalOpts,
    })
    await flushPromises()

    expect(wrapper.find('.forge-sync-error').exists()).toBe(false)
  })
})
