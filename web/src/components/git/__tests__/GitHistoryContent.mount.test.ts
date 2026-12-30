import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref, defineComponent } from 'vue'
import GitHistoryContent from '@/components/git/GitHistoryContent.vue'
import { useToast } from '@/composables/useToast'
import { GIT_TIMEOUT_MS } from '@/utils/gitApi'

// ── Mocks ────────────────────────────────────────────────────
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
  createI18n: (options?: Record<string, unknown>) => ({
    global: { locale: 'en' },
    install: () => {},
  }),
}))

const { mockLoadGitBranch, mockGitFetch, mockGitState, mockRevealInFileManager } = vi.hoisted(() => ({
  mockLoadGitBranch: vi.fn().mockResolvedValue(undefined),
  mockGitFetch: vi.fn(),
  mockRevealInFileManager: vi.fn(),
  // Shared mutable store state so tests can simulate the workspace changing
  // between tab activations (loadGitBranch updates these in production).
  mockGitState: {
    projectRoot: '/project',
    gitBranch: 'main',
    gitHead: 'abc',
    gitDirty: false,
    gitWorkingTreeChangeCount: 0,
  },
}))
// Spy on the origin-recording reveal helper. The point of the host wiring is
// *which* helper it calls and with what source — the helper's own event
// contract is covered in useFilePathAnnotation.test.ts.
vi.mock('@/composables/useFilePathAnnotation.ts', () => ({
  registerWorktreeCacheClearter: () => {},
  revealInFileManager: mockRevealInFileManager,
}))
// gitFetch is what GitHistoryContent actually uses for its git API calls
// (project-history, working-tree, commit-files, …). Mock it so mounting does
// not fire real network requests in jsdom; ok:false short-circuits
// loadProjectHistory into its error branch.
vi.mock('@/utils/gitApi', () => ({
  gitFetch: mockGitFetch,
  // Mirrors the real constant: the fetch test asserts the caller asks for a
  // longer budget than the default read timeout.
  GIT_TIMEOUT_MS: 10_000,
  GitTimeoutError: class GitTimeoutError extends Error {},
  createSeqGuard: () => {
    let current: { __seqToken: true; signal: AbortSignal } | null = null
    let controller: AbortController | null = null
    return {
      token: () => {
        controller?.abort()
        controller = new AbortController()
        current = { __seqToken: true, signal: controller.signal }
        return current
      },
      isCurrent: (t: { __seqToken: true }) => t === current,
    }
  },
}))
vi.mock('@/stores/app', () => ({
  store: {
    state: mockGitState,
    loadGitBranch: mockLoadGitBranch,
    loadFiles: vi.fn().mockResolvedValue(undefined),
  },
}))

// Child components
vi.mock('@/components/git/GitCommitList.vue', () => ({
  default: defineComponent({
    name: 'GitCommitList',
    props: ['branches', 'currentBranch', 'viewBranch', 'mode', 'fetching', 'divergence', 'repos', 'repo'],
    emits: ['change-branch', 'change-repo', 'select', 'search', 'load-more', 'refresh', 'manage', 'fetch'],
    template: '<div class="commit-list-stub"><slot /></div>',
  }),
}))
vi.mock('@/components/git/GitManageContent.vue', () => ({
  default: { template: '<div class="manage-stub"><slot /></div>' },
}))
vi.mock('@/components/git/GitCommitMeta.vue', () => ({
  default: {
    props: ['commit', 'isWorkingTree', 'filePath'],
    emits: ['open-file', 'reveal-file'],
    // Mirror the real component: file actions only exist when a path is given.
    // In split view both panes mount at once; the files pane has no path, so
    // without this guard it would render a second, duplicate pair of buttons.
    template: '<div class="commit-meta-stub">'
      + '<template v-if="filePath">'
      + '<button class="meta-open-file" @click="$emit(\'open-file\', filePath)" />'
      + '<button class="meta-reveal-file" @click="$emit(\'reveal-file\', filePath)" />'
      + '</template>'
      + '</div>',
  },
}))
vi.mock('@/components/git/GitDiffView.vue', () => ({
  default: { template: '<div class="diff-view-stub" />' },
}))
vi.mock('@/components/git/GitBreadcrumb.vue', () => ({
  default: { template: '<div class="breadcrumb-stub" />' },
}))
vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { template: '<div class="loading-stub" />' },
}))
vi.mock('@/components/common/FileIcon.vue', () => ({
  default: { template: '<div class="file-icon-stub" />' },
}))
vi.mock('lucide-vue-next', () => ({
  Plus: { template: '<div />' },
  Minus: { template: '<div />' },
  ChevronRight: { template: '<div />' },
  Folder: { template: '<div />' },
  ChevronUp: { template: '<div />' },
  ChevronDown: { template: '<div />' },
  LoaderCircle: { template: '<div />' },
  FileText: { template: '<div />' },
  RefreshCw: { template: '<svg />' },
  RotateCw: { template: '<svg />' },
  RotateCcw: { template: '<svg />' },
  CheckCircle2: { template: '<svg />' },
  Network: { template: '<svg />' },
  FolderTree: { template: '<svg />' },
  List: { template: '<svg />' },
}))
vi.mock('@/composables/useBackHandler', () => ({
  usePanelBack: vi.fn(),
  registerBackHandler: vi.fn(() => () => {}),
}))
vi.mock('@/composables/useCommitNavigation', () => ({
  useCommitNavigation: () => ({
    navigateToCommit: vi.fn(),
    handleDrillBackToCommits: vi.fn(),
    fetchCommitInfo: vi.fn(),
  }),
  consumePendingCommitNav: vi.fn().mockReturnValue(null),
  pendingCommitNav: ref(null),
  consumePendingCommitNavigation: vi.fn().mockReturnValue(null),
  pendingSha: ref(null),
  consumePendingManageNavigation: vi.fn().mockReturnValue(null),
  pendingManageView: ref(false),
}))
vi.mock('@/composables/useDiffNavigation', () => ({
  useDiffNavigation: () => ({
    navigableFiles: { value: [] },
    total: { value: 0 },
    index: { value: -1 },
    goToFile: vi.fn(),
    prev: vi.fn(),
    next: vi.fn(),
  }),
}))

// gitFetch default: all git API calls fail fast so loadProjectHistory and
// friends short-circuit — this test only exercises the git-badge refresh.
beforeEach(() => {
  vi.clearAllMocks()
  // The view-mode / split-ratio preferences persist in localStorage. Without
  // clearing it, one test's click changes the DEFAULT the next test starts
  // from: the "switch back to the tree" case began on `list` (left behind by
  // the previous case) and so ended on `list` after two clicks, failing for a
  // reason that had nothing to do with the component.
  localStorage.clear()
  mockGitFetch.mockResolvedValue({ ok: false })
  mockLoadGitBranch.mockClear()
  mockLoadGitBranch.mockResolvedValue(undefined)
  Object.assign(mockGitState, {
    projectRoot: '/project',
    gitBranch: 'main',
    gitHead: 'abc',
    gitDirty: false,
    gitWorkingTreeChangeCount: 0,
  })
})

/**
 * Route gitFetch by endpoint so a test can serve a realistic history + working
 * tree. Returns a mutable `wt` holder so the workspace contents can change
 * between calls (simulating edits while the user is on another tab).
 */
function routeGitFetch(init: {
  commits?: Array<Record<string, unknown>>
  wt?: Array<Record<string, unknown>>
}) {
  const wt = { files: init.wt ?? [] }
  const commits = init.commits ?? [
    { sha: 'c0ffee1', msg: 'first', date: '2026-01-01T00:00:00Z', author: 'a' },
  ]
  mockGitFetch.mockImplementation((url: string) => {
    if (url.startsWith('/api/git/project-history')) {
      return Promise.resolve({ ok: true, json: async () => ({ isGit: true, commits, hasMore: false }) })
    }
    if (url.startsWith('/api/git/working-tree')) {
      return Promise.resolve({ ok: true, json: async () => ({ files: wt.files }) })
    }
    return Promise.resolve({ ok: false, json: async () => ({}) })
  })
  return { wt, commits }
}

/** Make loadGitBranch mirror the real store: it writes the fetched values into state. */
function stubLoadGitBranch(overrides: Partial<typeof mockGitState>) {
  mockLoadGitBranch.mockImplementation(async () => {
    Object.assign(mockGitState, overrides)
    return { isGit: true, ...mockGitState }
  })
}

describe('GitHistoryContent dock badge refresh', () => {
  it('refreshes git branch/change state on mount (first open of history tab)', async () => {
    // TabPanel mounts this component with active already true — the
    // props.active watch never fires, so onMounted must refresh git state.
    mockLoadGitBranch.mockResolvedValue({
      isGit: true, branch: 'main', head: 'abc', dirty: true, changeCount: 5,
    })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: {
        stubs: { Teleport: { template: '<div><slot /></div>' } },
      },
    })
    await flushPromises()
    expect(mockLoadGitBranch).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })

  it('skips the mount refresh when mounted inactive (project hot-switch rebuild)', async () => {
    // hotSwitchProject rebuilds the component tree while history is not the
    // active tab — the mount refresh would duplicate App.vue's own sync.
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: false },
      global: {
        stubs: { Teleport: { template: '<div><slot /></div>' } },
      },
    })
    await flushPromises()
    expect(mockLoadGitBranch).not.toHaveBeenCalled()

    // Activating the tab picks it up via the props.active watch.
    await wrapper.setProps({ active: true })
    await flushPromises()
    expect(mockLoadGitBranch).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})

describe('GitHistoryContent — repository selection', () => {
  /** Serve the repo listing plus a minimal history for every repository. */
  function routeRepos(repos: Array<{ path: string; name: string }>) {
    mockGitFetch.mockImplementation((url: string) => {
      const ok = (body: unknown) => Promise.resolve({ ok: true, json: async () => body })
      if (url.startsWith('/api/git/repos')) return ok({ repos })
      if (url.startsWith('/api/git/project-history')) {
        return ok({
          isGit: true,
          commits: [{ sha: 'c0ffee1', msg: 'first', date: '2026-01-01T00:00:00Z', author: 'a' }],
          hasMore: false,
        })
      }
      if (url.startsWith('/api/git/working-tree')) return ok({ files: [] })
      return Promise.resolve({ ok: false, json: async () => ({}) })
    })
  }

  function mountActive() {
    return mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
  }

  it('opens the first nested repository when the project root is not a repository', async () => {
    routeRepos([
      { path: 'apps/web', name: 'web' },
      { path: 'apps/api', name: 'api' },
    ])
    const wrapper = mountActive()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    expect(list.props('repo')).toBe('apps/web')
    expect(list.props('repos')).toHaveLength(2)

    // The history request has to address that repository, not the project root.
    const urls = mockGitFetch.mock.calls.map(c => c[0] as string)
    expect(urls).toContain('/api/git/project-history?repo=apps%2Fweb')
    wrapper.unmount()
  })

  it('keeps the project root when the root itself is a repository', async () => {
    routeRepos([
      { path: '.', name: 'workspace' },
      { path: 'apps/web', name: 'web' },
    ])
    const wrapper = mountActive()
    await flushPromises()

    expect(wrapper.findComponent({ name: 'GitCommitList' }).props('repo')).toBe('')
    const urls = mockGitFetch.mock.calls.map(c => c[0] as string)
    expect(urls).toContain('/api/git/project-history')
    expect(urls.some(u => u.includes('repo='))).toBe(false)
    wrapper.unmount()
  })

  it('reloads the history, branches and comparison for the picked repository', async () => {
    routeRepos([
      { path: '.', name: 'workspace' },
      { path: 'apps/web', name: 'web' },
    ])
    const wrapper = mountActive()
    await flushPromises()
    mockGitFetch.mockClear()

    wrapper.findComponent({ name: 'GitCommitList' }).vm.$emit('change-repo', 'apps/web')
    await flushPromises()

    const urls = mockGitFetch.mock.calls.map(c => c[0] as string)
    expect(urls).toContain('/api/git/project-history?repo=apps%2Fweb')
    expect(urls).toContain('/api/git/branches?repo=apps%2Fweb')
    expect(urls).toContain('/api/git/divergence?repo=apps%2Fweb')
    wrapper.unmount()
  })

  it('resets the search and pagination state of the repository that was left', async () => {
    routeRepos([
      { path: '.', name: 'workspace' },
      { path: 'apps/web', name: 'web' },
    ])
    const wrapper = mountActive()
    await flushPromises()
    const vm = wrapper.vm as any
    vm.hasLoadedMore = true

    wrapper.findComponent({ name: 'GitCommitList' }).vm.$emit('change-repo', 'apps/web')
    await flushPromises()

    // The extra pages and the query belong to the previous repository; keeping
    // them would filter the new history down to nothing.
    expect(vm.hasLoadedMore).toBe(false)
    wrapper.unmount()
  })

  it('labels a nested repository with its own branch, never the project root branch', async () => {
    Object.assign(mockGitState, { gitBranch: 'root-branch' })
    mockGitFetch.mockImplementation((url: string) => {
      const ok = (body: unknown) => Promise.resolve({ ok: true, json: async () => body })
      if (url.startsWith('/api/git/repos')) return ok({ repos: [{ path: 'apps/web', name: 'web' }] })
      // A repository with no commits reports no current branch.
      if (url.startsWith('/api/git/branches')) return ok({ refView: true, branches: [], currentBranch: '' })
      if (url.startsWith('/api/git/project-history')) return ok({ isGit: true, commits: [], hasMore: false })
      return ok({})
    })

    const wrapper = mountActive()
    await flushPromises()

    expect(wrapper.findComponent({ name: 'GitCommitList' }).props('currentBranch')).toBe('')
    wrapper.unmount()
  })

  it('refreshes a nested repository when the tab is re-entered', async () => {
    routeRepos([{ path: 'apps/web', name: 'web' }])
    const wrapper = mountActive()
    await flushPromises()
    mockGitFetch.mockClear()

    // The store only tracks the project root, so a nested repository cannot be
    // compared against it — re-entering has to reload rather than show a list
    // that may be stale after a commit made elsewhere.
    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flushPromises()

    const urls = mockGitFetch.mock.calls.map(c => c[0] as string)
    expect(urls).toContain('/api/git/project-history?repo=apps%2Fweb')
    wrapper.unmount()
  })

  it('ignores a slow branch response from the repository that was left', async () => {
    const releases: Array<(body: unknown) => void> = []
    mockGitFetch.mockImplementation((url: string) => {
      const ok = (body: unknown) => Promise.resolve({ ok: true, json: async () => body })
      if (url.startsWith('/api/git/repos')) {
        return ok({ repos: [{ path: '.', name: 'root' }, { path: 'a', name: 'a' }, { path: 'b', name: 'b' }] })
      }
      if (url.startsWith('/api/git/branches')) {
        return new Promise(resolve => {
          releases.push(body => resolve({ ok: true, json: async () => body }))
        })
      }
      return ok({})
    })

    const wrapper = mountActive()
    await flushPromises()
    wrapper.findComponent({ name: 'GitCommitList' }).vm.$emit('change-repo', 'a')
    await flushPromises()
    // The skeleton replaces the list while the new repository loads, so the
    // wrapper has to be looked up again.
    wrapper.findComponent({ name: 'GitCommitList' }).vm.$emit('change-repo', 'b')
    await flushPromises()

    // Answer out of order: the newest request first, then the one it replaced.
    releases[2]?.({ currentBranch: 'b-branch', refView: true, branches: [] })
    await flushPromises()
    releases[1]?.({ currentBranch: 'a-branch', refView: true, branches: [] })
    await flushPromises()

    expect((wrapper.vm as any).repoCurrentBranch).toBe('b-branch')
    wrapper.unmount()
  })

  it('goes back to the project root when the root entry is picked', async () => {
    routeRepos([
      { path: '.', name: 'workspace' },
      { path: 'apps/web', name: 'web' },
    ])
    const wrapper = mountActive()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    list.vm.$emit('change-repo', 'apps/web')
    await flushPromises()
    mockGitFetch.mockClear()

    // The listing spells the root ".", the requests spell it as "no parameter".
    // Re-find the list: the full-screen skeleton replaces it while the new
    // repository's history loads, so the wrapper above now points at a
    // destroyed instance.
    wrapper.findComponent({ name: 'GitCommitList' }).vm.$emit('change-repo', '.')
    await flushPromises()

    const urls = mockGitFetch.mock.calls.map(c => c[0] as string)
    expect(urls).toContain('/api/git/project-history')
    expect(urls.some(u => u.includes('repo='))).toBe(false)
    wrapper.unmount()
  })
})

describe('GitHistoryContent — files view rendering', () => {
  async function showFilesView(files: Array<{ path: string; type: string; staged?: boolean }>) {
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: {
        stubs: { Teleport: { template: '<div><slot /></div>' } },
      },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    vm.error = ''
    vm.loading = false
    vm.selectedSHA = 'abc123'
    vm.currentView = 'files'
    vm.files = files
    vm.mergeGroups = []
    await flushPromises()
    return wrapper
  }

  it('renders each change file as a tree with foldable directories', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])
    // The change list opens FULLY by default: only a handful of files are in
    // play, so folding them would just be noise. The leaf's bare name replaces
    // the old two-line layout.
    expect(wrapper.find('.gft-dir-name').text()).toBe('web')
    const item = wrapper.find('.gft-file')
    expect(item.find('.git-file-name').text()).toBe('foo.ts')
    expect(wrapper.text()).not.toContain('web/src/foo.ts')
    wrapper.unmount()
  })

  // Same invariant as the mobile drawer: the meta panel scrolls WITH the list.
  // A long commit message must never squeeze the list out of the page.
  it('keeps the commit meta panel inside the scrolling body', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])

    // The meta component is stubbed here; what matters is where its host sits.
    expect(wrapper.find('.drilldown-body .commit-meta-stub').exists()).toBe(true)
    const outside = [...wrapper.find('.drilldown-page').element.children]
    expect(outside.some(el => el.classList.contains('commit-meta-stub'))).toBe(false)
    wrapper.unmount()
  })

  it('renders a root-level file as a bare leaf node', async () => {
    const wrapper = await showFilesView([{ path: 'README.md', type: 'A', staged: false }])
    expect(wrapper.find('.gft-dir').exists()).toBe(false)
    const item = wrapper.find('.gft-file')
    expect(item.find('.git-file-name').text()).toBe('README.md')
    wrapper.unmount()
  })

  it('shows an untracked file with a text badge, as before the color-dot change', async () => {
    const wrapper = await showFilesView([{ path: 'scratch.txt', type: '?', staged: false }])
    const item = wrapper.find('.gft-file')
    expect(item.find('.git-file-type-badge').exists()).toBe(true)
    expect(wrapper.text()).toContain('git.fileType.untracked')
    expect(item.find('.gft-untracked-dot').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders a single view-toggle button and defaults to the tree', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])
    const toggle = wrapper.find('.ghs-view-btn')
    expect(toggle.exists()).toBe(true)
    expect((wrapper.vm as any).isTreeView).toBe(true)
    // ONE button, not a segmented pair: the two modes are mutually exclusive
    // and the header has no other segmented control, so a pair read as an
    // odd one out. The glyph shows the mode you are IN (a lone icon has no
    // label to contradict it, so "what you would get" reads as "what you
    // have"). The accessible name says what pressing does ("switch to …");
    // there is no `aria-pressed` — this is a two-state cycle, not an on/off
    // switch, so "pressed" would call the flat list "disabled".
    expect(wrapper.findAll('.ghs-view-btn').length).toBe(1)
    expect(toggle.attributes('data-view')).toBe('tree')
    expect(toggle.attributes('title')).toBe('git.history.switchToListView')
    expect(toggle.attributes('aria-label')).toBe('git.history.switchToListView')
    expect(toggle.attributes('aria-pressed')).toBeUndefined()
    // Tree mode folds shared directories.
    expect(wrapper.find('.gft-dir').exists()).toBe(true)
    wrapper.unmount()
  })

  it('switches to the flat list: bare rows with a directory line, no tree nodes', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])
    await wrapper.find('.ghs-view-btn').trigger('click')
    await flushPromises()

    const vm = wrapper.vm as any
    expect(vm.isTreeView).toBe(false)
    expect(wrapper.find('.gft-dir').exists()).toBe(false)
    const row = wrapper.find('.gft-file')
    expect(row.exists()).toBe(true)
    // Flat rows keep the shared row component but show the directory as a
    // second line instead of folding it into tree nodes.
    expect(row.find('.git-file-name').text()).toBe('foo.ts')
    expect(row.find('.git-file-dir').text()).toBe('web/src')
    // The glyph names the mode that is on screen; the label names the switch.
    expect(wrapper.find('.ghs-view-btn').attributes('data-view')).toBe('list')
    expect(wrapper.find('.ghs-view-btn').attributes('title')).toBe('git.history.switchToTreeView')
    expect(wrapper.find('.ghs-view-btn').attributes('aria-label')).toBe('git.history.switchToTreeView')
    expect(wrapper.find('.ghs-view-btn').attributes('aria-pressed')).toBeUndefined()
    wrapper.unmount()
  })

  it('switches back to the tree and persists the choice', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])
    await wrapper.find('.ghs-view-btn').trigger('click')
    await flushPromises()
    await wrapper.find('.ghs-view-btn').trigger('click')
    await flushPromises()

    const vm = wrapper.vm as any
    expect(vm.isTreeView).toBe(true)
    expect(wrapper.find('.gft-dir').exists()).toBe(true)
    wrapper.unmount()
  })
})

describe('GitHistoryContent — split file list + diff (project mode)', () => {
  async function showFilesView(files: Array<{ path: string; type: string; staged?: boolean }>) {
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    vm.error = ''
    vm.loading = false
    vm.selectedSHA = 'abc123'
    vm.currentView = 'files'
    vm.files = files
    vm.mergeGroups = []
    await flushPromises()
    return wrapper
  }

  it('renders both panes simultaneously so a wide panel can show them side by side', async () => {
    const wrapper = await showFilesView([{ path: 'web/src/foo.ts', type: 'M', staged: false }])
    const detail = wrapper.find('.git-history-detail')
    expect(detail.exists()).toBe(true)
    expect(detail.classes()).toContain('is-project-mode')
    expect(detail.classes()).toContain('show-files')
    // Both panes are mounted; CSS (container query) decides whether they sit
    // side by side or one at a time. This keeps the same DOM in both layouts.
    expect(wrapper.find('.ghs-files').exists()).toBe(true)
    expect(wrapper.find('.ghs-diff').exists()).toBe(true)
    wrapper.unmount()
  })

  it('loads a diff and highlights the picked file without leaving the files view', async () => {
    const wrapper = await showFilesView([
      { path: 'a.ts', type: 'M', staged: false },
      { path: 'b.ts', type: 'M', staged: false },
    ])
    const files = wrapper.findAll('.gft-file')
    expect(files.length).toBe(2)
    await files[1].trigger('click')
    await flushPromises()

    const vm = wrapper.vm as any
    expect(vm.selectedFilePath).toBe('b.ts')
    expect(wrapper.find('.gft-file.is-selected .git-file-name').text()).toBe('b.ts')
    expect(wrapper.find('.git-history-detail').classes()).toContain('show-diff')
    expect(wrapper.find('.ghs-diff').exists()).toBe(true)
    wrapper.unmount()
  })
})

// Regression: entering the working-tree view after the workspace changed used
// to render an empty list. `loadProjectHistory()` clears files/wtFiles but
// leaves `currentView` on 'files', and the WT view was a pure cache read.
describe('GitHistoryContent — working tree view stays fresh', () => {
  function mountActive() {
    return mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
  }

  it('re-fetches the working tree when the WT row is selected (not the stale snapshot)', async () => {
    const { wt } = routeGitFetch({ wt: [{ path: 'old.ts', type: 'M', staged: false }] })
    const wrapper = mountActive()
    await flushPromises()
    const vm = wrapper.vm as any

    // Workspace changes while the user is elsewhere.
    wt.files = [{ path: 'new.ts', type: 'A', staged: false }]

    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()

    expect(vm.currentView).toBe('files')
    expect(vm.files.map((f: any) => f.path)).toEqual(['new.ts'])
    expect(wrapper.find('.gft-file .git-file-name').text()).toBe('new.ts')
    wrapper.unmount()
  })

  it('re-entering the tab on the working-tree view refreshes instead of rendering blank', async () => {
    const { wt } = routeGitFetch({ wt: [{ path: 'old.ts', type: 'M', staged: false }] })
    const wrapper = mountActive()
    await flushPromises()
    const vm = wrapper.vm as any
    stubLoadGitBranch({ gitDirty: true, gitWorkingTreeChangeCount: 1 })

    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()
    expect(vm.files.map((f: any) => f.path)).toEqual(['old.ts'])

    // Leave the tab, change the workspace, come back.
    await wrapper.setProps({ active: false })
    wt.files = [{ path: 'changed.ts', type: 'M', staged: false }]
    stubLoadGitBranch({ gitDirty: true, gitWorkingTreeChangeCount: 2 })
    await wrapper.setProps({ active: true })
    await flushPromises()

    expect(vm.currentView).toBe('files')
    expect(vm.files.map((f: any) => f.path)).toEqual(['changed.ts'])
    // The list is rendered, not the empty state.
    expect(wrapper.find('.git-history-empty').exists()).toBe(false)
    expect(wrapper.find('.gft-file .git-file-name').text()).toBe('changed.ts')
    wrapper.unmount()
  })

  it('falls back to the commit list when the workspace becomes clean', async () => {
    const { wt } = routeGitFetch({ wt: [{ path: 'old.ts', type: 'M', staged: false }] })
    const wrapper = mountActive()
    await flushPromises()
    const vm = wrapper.vm as any

    // 1st re-entry: workspace is dirty → the working-tree row exists and the
    // refresh is recorded, so lastGitState now holds dirty/1.
    stubLoadGitBranch({ gitDirty: true, gitWorkingTreeChangeCount: 1 })
    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flushPromises()

    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()
    expect(vm.currentView).toBe('files')

    // 2nd re-entry: everything got committed → no working-tree row any more.
    wt.files = []
    stubLoadGitBranch({ gitDirty: false, gitWorkingTreeChangeCount: 0 })
    await wrapper.setProps({ active: false })
    await wrapper.setProps({ active: true })
    await flushPromises()

    expect(vm.currentView).toBe('commits')
    expect(vm.selectedSHA).toBeNull()
    wrapper.unmount()
  })
})

describe('GitHistoryContent — files view refresh button', () => {
  it('renders a refresh button in the files-view header', async () => {
    routeGitFetch({ wt: [{ path: 'a.ts', type: 'M', staged: false }] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()

    const btn = wrapper.find('.drilldown-header .drilldown-refresh-btn')
    expect(btn.exists()).toBe(true)
    wrapper.unmount()
  })

  it('the refresh button re-fetches the working tree and picks up new changes', async () => {
    const { wt } = routeGitFetch({ wt: [{ path: 'a.ts', type: 'M', staged: false }] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()

    wt.files = [{ path: 'b.ts', type: 'A', staged: false }]
    await wrapper.find('.drilldown-header .drilldown-refresh-btn').trigger('click')
    await flushPromises()

    expect(vm.files.map((f: any) => f.path)).toEqual(['b.ts'])
    expect(wrapper.find('.gft-file .git-file-name').text()).toBe('b.ts')
    wrapper.unmount()
  })

  it('spins (and disables) while the in-place working-tree refresh is in flight', async () => {
    const { wt } = routeGitFetch({ wt: [{ path: 'a.ts', type: 'M', staged: false }] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()

    // Hold the working-tree response open so the in-flight state is observable.
    let release: (v: unknown) => void = () => {}
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/working-tree')) {
        return new Promise(resolve => {
          release = () => resolve({ ok: true, json: async () => ({ files: wt.files }) })
        })
      }
      return Promise.resolve({ ok: false, json: async () => ({}) })
    })

    vm.onFilesRefresh()
    await flushPromises()

    const btn = wrapper.find('.drilldown-header .drilldown-refresh-btn')
    expect(btn.attributes('disabled')).toBeDefined()
    // The existing list stays on screen during the refresh (no empty state).
    expect(wrapper.find('.gft-file').exists()).toBe(true)

    release(null)
    await flushPromises()
    expect(wrapper.find('.drilldown-header .drilldown-refresh-btn').attributes('disabled')).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps a commit\'s file list on screen while refreshing it in place', async () => {
    routeGitFetch({ wt: [] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any

    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve({ ok: true, json: async () => ({ isGit: true, commits: [{ sha: 'c0ffee1', msg: 'first', date: '2026-01-01T00:00:00Z', author: 'a' }], hasMore: false }) })
      }
      if (url.startsWith('/api/git/commit-files')) {
        return Promise.resolve({ ok: true, json: async () => [{ path: 'a.ts', type: 'M', staged: false }] })
      }
      return Promise.resolve({ ok: true, json: async () => ({}) })
    })
    vm.onCommitSelect({ sha: 'c0ffee1', msg: 'first' })
    await flushPromises()
    expect(wrapper.find('.gft-file').exists()).toBe(true)

    // Hold the refresh response open: the old rows must stay (no skeleton).
    let release: (v: unknown) => void = () => {}
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/commit-files')) {
        return new Promise(resolve => {
          release = () => resolve({ ok: true, json: async () => [{ path: 'b.ts', type: 'A', staged: false }] })
        })
      }
      return Promise.resolve({ ok: true, json: async () => ({}) })
    })
    vm.onFilesRefresh()
    await flushPromises()
    expect(wrapper.find('.git-history-loading--skeleton').exists()).toBe(false)
    expect(wrapper.find('.gft-file').exists()).toBe(true)

    release(null)
    await flushPromises()
    expect(vm.files.map((f: any) => f.path)).toEqual(['b.ts'])
    expect(wrapper.find('.git-history-loading--skeleton').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps the old file list when an in-place commit refresh fails', async () => {
    routeGitFetch({ wt: [] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any

    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/commit-files')) {
        return Promise.resolve({ ok: true, json: async () => [{ path: 'a.ts', type: 'M', staged: false }] })
      }
      return Promise.resolve({ ok: true, json: async () => ({}) })
    })
    vm.onCommitSelect({ sha: 'c0ffee1', msg: 'first' })
    await flushPromises()
    expect(vm.files.map((f: any) => f.path)).toEqual(['a.ts'])

    mockGitFetch.mockResolvedValue({ ok: false, json: async () => ({}) })
    vm.onFilesRefresh()
    await flushPromises()

    // A failed refresh must not turn the list into "this commit changed nothing".
    expect(vm.files.map((f: any) => f.path)).toEqual(['a.ts'])
    expect(wrapper.find('.git-history-empty').exists()).toBe(false)
    wrapper.unmount()
  })
})

// The commit-meta panel delegates both row actions to its host, because the
// same panel also renders inside the mobile file-history sheet (where the
// origin is the file-viewer stack, not the history tab). The host must forward
// them rather than letting the panel navigate on its own.
describe('GitHistoryContent — commit meta file annotation', () => {
  async function mountInDiffView() {
    routeGitFetch({ wt: [{ path: 'a.ts', type: 'M', staged: false }] })
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    // The file rows only render in the diff view, where the meta panel is
    // handed the selected file path.
    vm.onCommitSelect({ sha: 'HEAD', isWT: true })
    await flushPromises()
    vm.drillToFile({ path: 'a.ts', type: 'M', staged: false })
    await flushPromises()
    return wrapper
  }

  it('forwards the meta panel open-file event to the host open-file emit', async () => {
    const wrapper = await mountInDiffView()
    const metaBtn = wrapper.find('.commit-meta-stub .meta-open-file')
    expect(metaBtn.exists()).toBe(true)
    await metaBtn.trigger('click')

    expect(wrapper.emitted('open-file')).toEqual([['a.ts']])
    wrapper.unmount()
  })

  it('routes reveal through the origin-recording directory jump, not the bare primitive', async () => {
    const wrapper = await mountInDiffView()
    const metaBtn = wrapper.find('.commit-meta-stub .meta-reveal-file')
    expect(metaBtn.exists()).toBe(true)
    await metaBtn.trigger('click')

    // `source: 'history'` is what makes the jump record a return origin; without
    // it Back would walk up the directory tree instead of returning here.
    expect(mockRevealInFileManager).toHaveBeenCalledTimes(1)
    expect(mockRevealInFileManager).toHaveBeenCalledWith('a.ts', 'history')
    wrapper.unmount()
  })

  it('prefixes the repository path when opening and revealing a nested file', async () => {
    // The panel shows paths relative to the repository it reads, but the file
    // viewer resolves them against the project root — an unprefixed path would
    // open a different file (or nothing) at the same relative location.
    mockGitFetch.mockImplementation((url: string) => {
      const ok = (body: unknown) => Promise.resolve({ ok: true, json: async () => body })
      if (url.startsWith('/api/git/repos')) return ok({ repos: [{ path: 'apps/web', name: 'web' }] })
      if (url.startsWith('/api/git/project-history')) {
        return ok({
          isGit: true,
          commits: [{ sha: 'c0ffee1', msg: 'first', date: '2026-01-01T00:00:00Z', author: 'a' }],
          hasMore: false,
        })
      }
      if (url.startsWith('/api/git/working-tree')) {
        return ok({ files: [{ path: 'src/a.ts', type: 'M' }] })
      }
      return Promise.resolve({ ok: false, json: async () => ({}) })
    })

    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    const vm = wrapper.vm as any
    // Root is not a repository, so the nested one is selected automatically.
    expect(vm.gitRepo).toBe('apps/web')

    vm.drillToFile({ path: 'src/a.ts', type: 'M', staged: false })
    await flushPromises()

    await wrapper.find('.commit-meta-stub .meta-open-file').trigger('click')
    expect(wrapper.emitted('open-file')).toEqual([['apps/web/src/a.ts']])

    await wrapper.find('.commit-meta-stub .meta-reveal-file').trigger('click')
    expect(mockRevealInFileManager).toHaveBeenCalledWith('apps/web/src/a.ts', 'history')
    wrapper.unmount()
  })
})

describe('GitHistoryContent — read-only branch view', () => {
  function mountContent() {
    return mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: {
        stubs: { Teleport: { template: '<div><slot /></div>' } },
      },
    })
  }

  /** Serve the branch list plus a one-commit history for any branch. */
  function routeBranchFetch() {
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/branches')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({ isGit: true, refView: true, branches: [{ name: 'main' }, { name: 'feat/x' }] }),
        })
      }
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({ isGit: true, commits: [{ sha: 'p1', msg: 'P', date: '', author: '' }], hasMore: false }),
        })
      }
      if (url.startsWith('/api/git/working-tree')) {
        return Promise.resolve({ ok: true, json: async () => ({ files: [] }) })
      }
      if (url.startsWith('/api/git/divergence')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({
            hasUpstream: true,
            upstream: 'origin/main',
            ahead: ['p1'],
            behind: [{ sha: 'r1', msg: 'Remote', date: '', author: '' }],
            aheadCount: 1,
            behindCount: 1,
                  }),
        })
      }
      return Promise.resolve({ ok: false, json: async () => ({}) })
    })
  }

  it('loads the branch list and passes it to the list chrome', async () => {
    routeBranchFetch()
    const wrapper = mountContent()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    expect(list.props('branches')).toEqual([{ name: 'main' }, { name: 'feat/x' }])
    expect(list.props('currentBranch')).toBe('main')
    expect(list.props('viewBranch')).toBe('')
    wrapper.unmount()
  })

  it('loads the divergence and hands the commits to the list', async () => {
    // The counters alone cannot mark rows or name the remote commits; the
    // detail payload is what the list renders from.
    routeBranchFetch()
    const wrapper = mountContent()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    expect(list.props('divergence').upstream).toBe('origin/main')
    expect(list.props('divergence').ahead).toEqual(['p1'])
    expect(list.props('divergence').behind[0].sha).toBe('r1')
    wrapper.unmount()
  })

  it('asks for the divergence of the branch being viewed', async () => {
    routeBranchFetch()
    const wrapper = mountContent()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    await list.vm.$emit('change-branch', 'feat/x')
    await flushPromises()

    // Encoded, because a branch name may contain a slash. The request carries
    // an abort signal so a slow response cannot overwrite a newer one.
    expect(mockGitFetch).toHaveBeenCalledWith(
      '/api/git/divergence?ref=feat%2Fx',
      expect.objectContaining({ signal: expect.anything() }),
    )
    wrapper.unmount()
  })

  it('hides the picker when the server cannot read other branches', async () => {
    // An older binary ignores ?ref= and would answer with the current branch's
    // commits, so a picker there would mislabel history. The flag is the guard.
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/branches')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({ isGit: true, branches: [{ name: 'main' }, { name: 'feat/x' }] }),
        })
      }
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({ isGit: true, commits: [{ sha: 'c1', msg: 'C', date: '', author: '' }], hasMore: false }),
        })
      }
      return Promise.resolve({ ok: true, json: async () => ({ files: [] }) })
    })

    const wrapper = mountContent()
    await flushPromises()

    expect(wrapper.findComponent({ name: 'GitCommitList' }).props('branches')).toEqual([])
    wrapper.unmount()
  })

  it('reloads the history of the picked branch and stops describing the workspace', async () => {
    routeBranchFetch()
    const wrapper = mountContent()
    await flushPromises()

    mockGitFetch.mockClear()
    const list = wrapper.findComponent({ name: 'GitCommitList' })
    list.vm.$emit('change-branch', 'feat/x')
    await flushPromises()

    expect(list.props('viewBranch')).toBe('feat/x')
    expect(mockGitFetch).toHaveBeenCalledWith(
      '/api/git/project-history?ref=feat%2Fx',
      expect.objectContaining({ signal: expect.anything() }),
    )
    // The uncommitted-changes row belongs to the checked-out branch only.
    expect(mockGitFetch.mock.calls.some(([url]) => String(url).startsWith('/api/git/working-tree'))).toBe(false)
    wrapper.unmount()
  })

  it('going back clears the branch view and reloads the current branch', async () => {
    routeBranchFetch()
    const wrapper = mountContent()
    await flushPromises()

    const list = wrapper.findComponent({ name: 'GitCommitList' })
    list.vm.$emit('change-branch', 'feat/x')
    await flushPromises()

    mockGitFetch.mockClear()
    list.vm.$emit('change-branch', '')
    await flushPromises()

    expect(list.props('viewBranch')).toBe('')
    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history', expect.anything())
    expect(mockGitFetch.mock.calls.some(([url]) => String(url).startsWith('/api/git/working-tree'))).toBe(true)
    wrapper.unmount()
  })
})

// ── Fetch from remotes ──────────────────────────────────────
// The handler is the only place that knows the fetch endpoint exists; the child
// toolbar only emits `fetch`. These pin the request shape (POST, long timeout)
// and that both outcomes refresh the numbers the toolbar shows.
describe('fetch from remotes', () => {
  function routeWithFetch(fetchBody: Record<string, unknown>) {
    const calls: Array<{ url: string; opts?: Record<string, unknown> }> = []
    mockGitFetch.mockImplementation((url: string, opts?: Record<string, unknown>) => {
      if (url === '/api/git/fetch') {
        calls.push({ url, opts })
        return Promise.resolve({ ok: true, json: async () => fetchBody })
      }
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve({
          ok: true,
          json: async () => ({
            isGit: true,
            commits: [{ sha: 'c0ffee1', msg: 'first', date: '2026-01-01T00:00:00Z', author: 'a' }],
            hasMore: false,
          }),
        })
      }
      return Promise.resolve({ ok: false, json: async () => ({}) })
    })
    return calls
  }

  async function mountAndFetch() {
    const wrapper = mount(GitHistoryContent, {
      props: { mode: 'project', active: true },
      global: { stubs: { Teleport: { template: '<div><slot /></div>' } } },
    })
    await flushPromises()
    await (wrapper.vm as any).onFetch()
    await flushPromises()
    return wrapper
  }

  it('posts to the fetch endpoint with a budget longer than the read timeout', async () => {
    const calls = routeWithFetch({ success: true, summary: 'From github.com:org/repo' })
    const toast = useToast()
    toast.dismiss()

    await mountAndFetch()

    expect(calls).toHaveLength(1)
    expect(calls[0].opts).toMatchObject({ method: 'POST' })
    // A fetch waits on the remote; the default 10s would abort a slow one.
    expect((calls[0].opts as { timeoutMs?: number }).timeoutMs).toBeGreaterThan(GIT_TIMEOUT_MS)
    expect(toast.message.value).toBe('From github.com:org/repo')
    expect(mockLoadGitBranch).toHaveBeenCalled()
  })

  it("shows git's own explanation when the fetch fails", async () => {
    routeWithFetch({
      success: false,
      error: 'fetch_failed',
      errorDetail: 'fatal: unable to access: Could not resolve host.',
    })
    const toast = useToast()
    toast.dismiss()

    await mountAndFetch()

    // A generic "fetch failed" would hide the reason the user has to act on
    // (bad credentials, unreachable host).
    expect(toast.message.value).toContain('Could not resolve host')
    // The branch state is still refreshed: a failed fetch may still have moved
    // some remotes.
    expect(mockLoadGitBranch).toHaveBeenCalled()
  })
})
