import { describe, expect, it, vi, beforeEach } from 'vitest'
import { useGitHistoryView } from '@/composables/useGitHistoryView'

// ── Mocks ────────────────────────────────────────────────────

const { mockGitFetch, mockHandleDrillBackToCommits, mockNavigateToCommit } = vi.hoisted(() => ({
  mockGitFetch: vi.fn(),
  mockHandleDrillBackToCommits: vi.fn(),
  mockNavigateToCommit: vi.fn(),
}))

vi.mock('@/utils/gitApi', () => ({
  gitFetch: mockGitFetch,
  GitTimeoutError: class GitTimeoutError extends Error {
    constructor(url: string) { super(`git timeout ${url}`); this.name = 'GitTimeoutError' }
  },
  createSeqGuard: () => {
    let current: any = null
    let controller: AbortController | null = null
    return {
      token: () => {
        controller?.abort()
        controller = new AbortController()
        current = { __seqToken: true, signal: controller.signal }
        return current
      },
      isCurrent: (t: any) => t === current,
    }
  },
}))

vi.mock('@/utils/diff.ts', () => ({
  renderDiff: (s: string) => `<div>${s}</div>`,
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

vi.mock('@/composables/useCommitNavigation.ts', () => ({
  useCommitNavigation: () => ({
    navigateToCommit: mockNavigateToCommit,
    handleDrillBackToCommits: mockHandleDrillBackToCommits,
  }),
  consumePendingCommitNav: () => null,
  consumePendingCommitNavigation: () => null,
  consumePendingManageNavigation: () => false,
}))

/** Translation stub that returns the key, so assertions read as i18n keys. */
const t = (key: string) => key

function okJson(data: unknown) {
  return { ok: true, json: () => Promise.resolve(data) }
}

/** Build the composable with the drawer's call shape (no AbortSignal). */
function setup(opts: { mode?: string; filePath?: string } = {}) {
  return useGitHistoryView({
    t,
    mode: () => opts.mode ?? 'project',
    filePath: () => opts.filePath,
  })
}

/** Build the composable with GitHistoryContent's call shape (AbortSignal). */
function setupWithSignal(opts: { mode?: string } = {}) {
  return useGitHistoryView({
    t,
    mode: () => opts.mode ?? 'project',
    useAbortSignal: true,
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  mockGitFetch.mockReset()
  mockGitFetch.mockResolvedValue(okJson({ isGit: true, commits: [], hasMore: false }))
})

describe('useGitHistoryView — repository', () => {
  it('attaches the selected repository to every project-mode request', async () => {
    const v = useGitHistoryView({
      t,
      mode: () => 'project',
      repoRef: () => 'apps/web',
    })
    await v.loadProjectHistory()

    const urls = mockGitFetch.mock.calls.map(c => String(c[0]))
    expect(urls[0]).toBe('/api/git/project-history?repo=apps%2Fweb')
    expect(urls).toContain('/api/git/working-tree?repo=apps%2Fweb')
  })

  it('shares the query string with the branch ref', async () => {
    const v = useGitHistoryView({
      t,
      mode: () => 'project',
      repoRef: () => 'apps/web',
      branchRef: () => 'dev',
    })
    await v.loadProjectHistory()

    // Browsing another branch suppresses the working-tree request, so the
    // history URL is the one that has to carry both parameters.
    expect(String(mockGitFetch.mock.calls[0][0]))
      .toBe('/api/git/project-history?ref=dev&repo=apps%2Fweb')
  })

  it('omits the parameter for the project root', async () => {
    const v = setup()
    await v.loadProjectHistory()

    const urls = mockGitFetch.mock.calls.map(c => String(c[0]))
    expect(urls[0]).toBe('/api/git/project-history')
    expect(urls.some(u => u.includes('repo='))).toBe(false)
  })

  it('leaves file-mode requests alone — they address a project-relative path', async () => {
    const v = useGitHistoryView({
      t,
      mode: () => 'file',
      filePath: () => 'README.md',
      repoRef: () => 'apps/web',
    })
    await v.loadFileHistory('README.md')

    const urls = mockGitFetch.mock.calls.map(c => String(c[0]))
    expect(urls.length).toBeGreaterThan(0)
    expect(urls.every(u => !u.includes('repo='))).toBe(true)
  })
})

// ── Helpers ──────────────────────────────────────────────────

describe('useGitHistoryView — helpers', () => {
  it('fileTypeLabel returns i18n key for known types', () => {
    const v = setup()
    expect(v.fileTypeLabel('A', false)).toBe('git.fileType.added')
    expect(v.fileTypeLabel('M', true)).toContain('git.fileType.stagedPrefix')
    // Unknown types fall through to the raw type letter.
    expect(v.fileTypeLabel('Q', false)).toBe('Q')
  })

  it('badgeClass maps type to class name', () => {
    const v = setup()
    expect(v.badgeClass({ path: 'a', type: 'A' })).toBe('badge-A')
    expect(v.badgeClass({ path: 'a', type: 'M' })).toBe('badge-M')
    expect(v.badgeClass({ path: 'a', type: 'D' })).toBe('badge-D')
    expect(v.badgeClass({ path: 'a', type: 'R' })).toBe('badge-R')
    expect(v.badgeClass({ path: 'a', type: '?' })).toBe('badge-U')
    // Unknown type degrades to modified.
    expect(v.badgeClass({ path: 'a', type: 'Q' })).toBe('badge-M')
    expect(v.badgeClass({ path: 'a', type: 'M', staged: true })).toBe('badge-M badge-staged')
  })

  it('fileSplit separates the bare name from its parent directory', () => {
    const v = setup()
    expect(v.fileSplit({ path: 'web/src/foo.ts', type: 'M' })).toEqual({ name: 'foo.ts', dir: 'web/src' })
    expect(v.fileSplit({ path: 'README.md', type: 'A' })).toEqual({ name: 'README.md', dir: '' })
    // Untracked directories arrive with a trailing slash.
    expect(v.fileSplit({ path: 'newdir/', type: '?' })).toEqual({ name: 'newdir', dir: '' })
    expect(v.fileSplit(undefined)).toEqual({ name: '', dir: '' })
  })

  it('resetListState clears all list state', () => {
    const v = setup()
    v.commits.value = [{ sha: 'a', msg: 'm', date: '', author: '' }]
    v.error.value = 'oops'
    v.currentView.value = 'files'
    v.files.value = [{ path: 'x', type: 'M' }]
    v.hasLoadedMore.value = true

    v.resetListState()

    expect(v.commits.value).toEqual([])
    expect(v.error.value).toBe('')
    expect(v.currentView.value).toBe('commits')
    expect(v.files.value).toEqual([])
    expect(v.selectedSHA.value).toBeNull()
    expect(v.isGit.value).toBe(false)
    expect(v.hasLoadedMore.value).toBe(false)
  })
})

// ── Computed ─────────────────────────────────────────────────

describe('useGitHistoryView — computed', () => {
  it('selectedCommit returns the matching commit or null', () => {
    const v = setup()
    v.commits.value = [
      { sha: 'a', msg: 'A', date: '', author: '' },
      { sha: 'b', msg: 'B', date: '', author: '' },
    ]
    v.selectedSHA.value = 'b'
    expect(v.selectedCommit.value).toEqual({ sha: 'b', msg: 'B', date: '', author: '' })
    v.selectedSHA.value = 'missing'
    expect(v.selectedCommit.value).toBeNull()
  })

  it('selectedCommit resolves commits the host lists outside the history', () => {
    // Remote-only commits are rendered above the history, not in it — but
    // drilling into one must still find it, or the drill-down header renders
    // an empty commit.
    const v = useGitHistoryView({
      t,
      mode: () => 'project',
      extraCommits: () => [{ sha: 'remote', msg: 'R', date: '', author: '' }],
    })
    v.commits.value = [{ sha: 'local', msg: 'L', date: '', author: '' }]

    v.selectedSHA.value = 'remote'
    expect(v.selectedCommit.value).toEqual({ sha: 'remote', msg: 'R', date: '', author: '' })

    // A local commit still wins the normal path.
    v.selectedSHA.value = 'local'
    expect(v.selectedCommit.value).toEqual({ sha: 'local', msg: 'L', date: '', author: '' })

    v.selectedSHA.value = 'nowhere'
    expect(v.selectedCommit.value).toBeNull()
  })

  it('isWorkingTree is true only for HEAD', () => {
    const v = setup()
    v.selectedSHA.value = 'HEAD'
    expect(v.isWorkingTree.value).toBe(true)
    v.selectedSHA.value = 'abc'
    expect(v.isWorkingTree.value).toBe(false)
  })

  it('mode reflects the host mode reader', () => {
    expect(setup({ mode: 'file' }).mode.value).toBe('file')
    expect(setup({ mode: 'project' }).mode.value).toBe('project')
  })

  it('totalFileCount sums merge groups, else counts files', () => {
    const v = setup()
    v.mergeGroups.value = [
      { label: 'A', files: [{ path: 'x', type: 'M' }, { path: 'y', type: 'M' }] },
    ]
    expect(v.totalFileCount.value).toBe(2)
    v.mergeGroups.value = []
    v.files.value = [{ path: 'z', type: 'M' }]
    expect(v.totalFileCount.value).toBe(1)
  })

  it('hasStaged/hasUnstaged reflect the staged flag', () => {
    const v = setup()
    v.files.value = [{ path: 'a', type: 'M', staged: true }]
    expect(v.hasStaged.value).toBe(true)
    expect(v.hasUnstaged.value).toBe(false)
    v.files.value = [{ path: 'a', type: 'M', staged: false }]
    expect(v.hasStaged.value).toBe(false)
    expect(v.hasUnstaged.value).toBe(true)
  })

  it('workingTreeFileCount mirrors the working-tree list in project mode', () => {
    const v = setup()
    // Clean workspace → 0, so the row badge stays hidden.
    expect(v.workingTreeFileCount.value).toBe(0)

    v.wtFiles.value = [
      { path: 'a.ts', type: 'M' },
      { path: 'b.ts', type: 'A' },
      { path: 'c.ts', type: '?' },
    ]
    expect(v.workingTreeFileCount.value).toBe(3)

    // It tracks wtFiles, not the drilled-into `files` list.
    v.files.value = [{ path: 'other.ts', type: 'M' }]
    expect(v.workingTreeFileCount.value).toBe(3)
  })

  it('workingTreeFileCount is 1 in file mode (the viewed file itself)', () => {
    const v = setup({ mode: 'file', filePath: 'src/x.ts' })
    // File mode never populates wtFiles (it only asks hasUncommitted), yet the
    // working-tree entry represents exactly one changed file.
    v.wtFiles.value = []
    expect(v.workingTreeFileCount.value).toBe(1)
  })

  it('sortedFiles orders by file path', () => {
    const v = setup()
    v.files.value = [
      { path: 'web/src/b.ts', type: 'D' },
      { path: 'README.md', type: 'A' },
      { path: 'web/index.html', type: 'M' },
    ]
    expect(v.sortedFiles.value.map(f => f.path)).toEqual([
      'README.md', 'web/index.html', 'web/src/b.ts',
    ])
  })
})

// ── Navigation ───────────────────────────────────────────────

describe('useGitHistoryView — navigation', () => {
  it('drillBack("commits") resets selection state and reloads the list', () => {
    const v = setup()
    v.selectedSHA.value = 'abc123'
    v.currentView.value = 'files'

    v.drillBack('commits')

    expect(v.selectedSHA.value).toBeNull()
    expect(v.currentView.value).toBe('commits')
    expect(mockHandleDrillBackToCommits).toHaveBeenCalled()
  })

  it('drillBack("files") resets the file path and clears the diff', () => {
    const v = setup()
    v.selectedFilePath.value = 'src/foo.ts'
    v.currentView.value = 'diff'
    v.diffState.value = { loading: false, empty: false, html: '<div/>' }

    v.drillBack('files')

    expect(v.selectedFilePath.value).toBeNull()
    expect(v.currentView.value).toBe('files')
    expect(v.diffState.value.html).toBe('')
  })

  it('drillToFile sets the path and switches to the diff view', async () => {
    mockGitFetch.mockResolvedValue(okJson({ diff: 'sample diff' }))
    const v = setup()

    v.drillToFile({ path: 'src/foo.ts', type: 'M' })

    expect(v.selectedFilePath.value).toBe('src/foo.ts')
    expect(v.currentView.value).toBe('diff')
  })

  it('onCommitSelect for a non-HEAD commit loads that commit\'s files', async () => {
    mockGitFetch.mockResolvedValue(okJson([{ path: 'src/x', type: 'M' }]))
    const v = setup()

    v.onCommitSelect({ sha: 'abc123', msg: 'm', date: '', author: '' })
    await vi.waitFor(() => expect(v.files.value).toHaveLength(1))

    expect(v.currentView.value).toBe('files')
    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/commit-files?sha=abc123')
  })

  it('onCommitSelect for file mode switches to the diff view', async () => {
    mockGitFetch.mockResolvedValue(okJson({ diff: 'data', empty: false }))
    const v = setup({ mode: 'file', filePath: 'src/x.ts' })

    v.onCommitSelect({ sha: 'abc123', msg: 'm', date: '', author: '' })

    expect(v.currentView.value).toBe('diff')
  })
})

// ── loadProjectHistory ───────────────────────────────────────

describe('useGitHistoryView — loadProjectHistory', () => {
  it('prepends a working-tree entry when the working tree has changes', async () => {
    let call = 0
    mockGitFetch.mockImplementation(() => {
      call++
      if (call === 1) return Promise.resolve(okJson({ isGit: true, commits: [{ sha: 'a', msg: 'A', date: '', author: '' }], hasMore: false }))
      if (call === 2) return Promise.resolve(okJson({ files: [{ path: 'x', type: 'M' }] }))
      return Promise.resolve(okJson({}))
    })
    const v = setup()

    await v.loadProjectHistory()

    expect(v.commits.value[0].sha).toBe('HEAD')
    expect(v.commits.value[0].isWT).toBe(true)
    expect(v.commits.value).toHaveLength(2)
    // wtFiles is cached alongside the commits.
    expect(v.wtFiles.value).toEqual([{ path: 'x', type: 'M' }])
  })

  it('omits the working-tree entry when the workspace is clean', async () => {
    let call = 0
    mockGitFetch.mockImplementation(() => {
      call++
      if (call === 1) return Promise.resolve(okJson({ isGit: true, commits: [{ sha: 'a', msg: 'A', date: '', author: '' }], hasMore: false }))
      return Promise.resolve(okJson({ files: [] }))
    })
    const v = setup()

    await v.loadProjectHistory()

    expect(v.commits.value.map(c => c.sha)).toEqual(['a'])
  })

  it('handles an isGit=false response', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ isGit: false }))
    const v = setup()

    await v.loadProjectHistory()

    expect(v.isGit.value).toBe(false)
    expect(v.commits.value).toEqual([])
  })

  it('surfaces the server error message', async () => {
    mockGitFetch.mockResolvedValueOnce({ ok: false, json: () => Promise.resolve({ error: 'failed' }) })
    const v = setup()

    await v.loadProjectHistory()

    expect(v.error.value).toBe('failed')
  })

  it('surfaces a distinct message on timeout', async () => {
    const v = setup()
    const { GitTimeoutError } = await import('@/utils/gitApi')
    mockGitFetch.mockImplementationOnce(() => { throw new GitTimeoutError('url') })

    await v.loadProjectHistory()

    expect(v.error.value).toBe('git.history.loadTimeout')
  })

  it('surfaces a generic message on other failures', async () => {
    mockGitFetch.mockImplementationOnce(() => { throw new Error('net') })
    const v = setup()

    await v.loadProjectHistory()

    expect(v.error.value).toBe('git.history.loadError')
  })

  it('passes an AbortSignal when the host opts in, and omits it otherwise', async () => {
    const withSignal = setupWithSignal()
    await withSignal.loadProjectHistory()
    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history', expect.objectContaining({ signal: expect.anything() }))

    mockGitFetch.mockClear()
    mockGitFetch.mockResolvedValue(okJson({ isGit: true, commits: [], hasMore: false }))
    const without = setup()
    await without.loadProjectHistory()
    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history')
  })

  it('notifies the host after a successful load (git-state snapshot hook)', async () => {
    const onProjectHistoryLoaded = vi.fn()
    const v = useGitHistoryView({ t, mode: () => 'project', onProjectHistoryLoaded })
    mockGitFetch.mockImplementation((url: string) =>
      url.startsWith('/api/git/working-tree')
        ? Promise.resolve(okJson({ files: [] }))
        : Promise.resolve(okJson({ isGit: true, commits: [], hasMore: false }))
    )

    await v.loadProjectHistory()

    expect(onProjectHistoryLoaded).toHaveBeenCalledTimes(1)
  })
})

// ── loadFileHistory ──────────────────────────────────────────

describe('useGitHistoryView — loadFileHistory', () => {
  it('prepends a working-tree entry when the file has uncommitted changes', async () => {
    let call = 0
    mockGitFetch.mockImplementation(() => {
      call++
      if (call === 1) return Promise.resolve(okJson({ isGit: true, commits: [{ sha: 'a', msg: 'A', date: '', author: '' }] }))
      if (call === 2) return Promise.resolve(okJson({ hasUncommitted: true }))
      return Promise.resolve(okJson({}))
    })
    const v = setup({ mode: 'file', filePath: 'src/foo.ts' })

    await v.loadFileHistory('src/foo.ts')

    expect(v.commits.value[0].sha).toBe('HEAD')
    expect(v.isGit.value).toBe(true)
  })

  it('does not prepend a working-tree entry for a clean file', async () => {
    let call = 0
    mockGitFetch.mockImplementation(() => {
      call++
      if (call === 1) return Promise.resolve(okJson({ isGit: true, commits: [{ sha: 'a', msg: 'A', date: '', author: '' }] }))
      return Promise.resolve(okJson({ hasUncommitted: false }))
    })
    const v = setup({ mode: 'file', filePath: 'src/foo.ts' })

    await v.loadFileHistory('src/foo.ts')

    expect(v.commits.value.map(c => c.sha)).toEqual(['a'])
  })

  it('handles a non-git repository', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ isGit: false }))
    const v = setup({ mode: 'file', filePath: 'src/foo.ts' })

    await v.loadFileHistory('src/foo.ts')

    expect(v.isGit.value).toBe(false)
  })
})

// ── loadCommitFiles / loadDiff ───────────────────────────────

describe('useGitHistoryView — loadCommitFiles', () => {
  it('sets files from an array response', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson([{ path: 'a', type: 'M' }]))
    const v = setup()

    await v.loadCommitFiles('abc')

    expect(v.files.value).toHaveLength(1)
    expect(v.mergeGroups.value).toEqual([])
  })

  it('sets mergeGroups from a merge response', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ merge: true, groups: [{ label: 'main', files: [{ path: 'a', type: 'M' }] }] }))
    const v = setup()

    await v.loadCommitFiles('abc')

    expect(v.mergeGroups.value).toHaveLength(1)
    expect(v.files.value).toEqual([])
  })

  it('clears the list on a failed response', async () => {
    mockGitFetch.mockResolvedValueOnce({ ok: false, json: () => Promise.resolve({}) })
    const v = setup()
    v.files.value = [{ path: 'stale', type: 'M' }]

    await v.loadCommitFiles('abc')

    expect(v.files.value).toEqual([])
  })
})

describe('useGitHistoryView — loadDiff', () => {
  it('project mode renders the diff html', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ diff: '+added', empty: false }))
    const v = setup()
    v.selectedSHA.value = 'abc'
    v.selectedFilePath.value = 'src/foo.ts'

    await v.loadDiff()

    expect(v.diffState.value.html).toContain('added')
    expect(v.diffState.value.empty).toBe(false)
    expect(mockGitFetch).toHaveBeenCalledWith(expect.stringContaining('/api/git/file-diff'))
  })

  it('marks the diff empty when the server says so', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ empty: true }))
    const v = setup()
    v.selectedSHA.value = 'abc'
    v.selectedFilePath.value = 'src/foo.ts'

    await v.loadDiff()

    expect(v.diffState.value.empty).toBe(true)
  })

  it('marks the diff empty on a failed response', async () => {
    mockGitFetch.mockResolvedValueOnce({ ok: false, json: () => Promise.resolve({}) })
    const v = setup()
    v.selectedSHA.value = 'abc'
    v.selectedFilePath.value = 'src/foo.ts'

    await v.loadDiff()

    expect(v.diffState.value.empty).toBe(true)
  })

  it('file mode uses the per-file diff endpoint', async () => {
    mockGitFetch.mockResolvedValueOnce(okJson({ diff: 'data', empty: false }))
    const v = setup({ mode: 'file', filePath: 'src/main.ts' })
    v.selectedSHA.value = 'abc'

    await v.loadDiff()

    expect(mockGitFetch).toHaveBeenCalledWith(expect.stringContaining('/api/git/diff?path='))
  })
})

// ── loadMoreCommits / onSearch / onRefresh ───────────────────

describe('useGitHistoryView — loadMoreCommits', () => {
  it('skips when there is nothing more to load', async () => {
    const v = setup()
    v.hasMore.value = false

    await v.loadMoreCommits()

    expect(mockGitFetch).not.toHaveBeenCalledWith(expect.stringContaining('skip='))
  })

  it('fetches and appends commits, excluding the WT row from the offset', async () => {
    mockGitFetch.mockResolvedValue(okJson({ commits: [{ sha: 'new1', msg: 'n', date: '', author: '' }], hasMore: false }))
    const v = setup()
    v.commits.value = [
      { sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true },
      { sha: 'a', msg: 'A', date: '', author: '' },
    ]
    v.hasMore.value = true
    v.isGit.value = true

    await v.loadMoreCommits()

    expect(v.commits.value).toHaveLength(3)
    expect(v.hasMore.value).toBe(false)
    // Only the one real git commit counts toward the skip offset.
    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history?skip=1')
    expect(v.hasLoadedMore.value).toBe(true)
  })

  it('sets loadMoreError on a non-ok response and keeps hasMore true', async () => {
    mockGitFetch.mockResolvedValue({ ok: false, json: () => Promise.resolve({ error: 'boom' }) })
    const v = setup()
    v.commits.value = [{ sha: 'a', msg: 'A', date: '', author: '' }]
    v.hasMore.value = true
    v.isGit.value = true

    await v.loadMoreCommits()

    expect(v.loadMoreError.value).toBe('git.history.loadMoreError')
    expect(v.hasMore.value).toBe(true)
    expect(v.loadingMore.value).toBe(false)
    expect(v.commits.value).toHaveLength(1)
  })

  it('sets loadMoreError when the request throws', async () => {
    mockGitFetch.mockRejectedValue(new Error('network down'))
    const v = setup()
    v.commits.value = [{ sha: 'a', msg: 'A', date: '', author: '' }]
    v.hasMore.value = true
    v.isGit.value = true

    await v.loadMoreCommits()

    expect(v.loadMoreError.value).toBe('git.history.loadMoreError')
    expect(v.hasMore.value).toBe(true)
    expect(v.loadingMore.value).toBe(false)
  })

  it('clears loadMoreError after a successful page and on retry', async () => {
    const v = setup()
    v.commits.value = [{ sha: 'a', msg: 'A', date: '', author: '' }]
    v.hasMore.value = true
    v.isGit.value = true

    mockGitFetch.mockResolvedValue({ ok: false, json: () => Promise.resolve({}) })
    await v.loadMoreCommits()
    expect(v.loadMoreError.value).not.toBe('')

    mockGitFetch.mockResolvedValue(okJson({ commits: [{ sha: 'b', msg: 'B', date: '', author: '' }], hasMore: true }))
    await v.retryLoadMore()

    expect(v.loadMoreError.value).toBe('')
    expect(v.commits.value.map(c => c.sha)).toEqual(['a', 'b'])
    expect(v.hasMore.value).toBe(true)
  })

  it('clears loadMoreError on a full reload', async () => {
    const v = setup()
    v.loadMoreError.value = 'stale'
    mockGitFetch.mockResolvedValue(okJson({ isGit: true, commits: [], hasMore: false }))

    await v.loadProjectHistory()

    expect(v.loadMoreError.value).toBe('')
  })
})

describe('useGitHistoryView — onSearch', () => {
  it('does nothing for a blank query', async () => {
    const v = setup()

    await v.onSearch('   ')

    expect(mockGitFetch).not.toHaveBeenCalled()
  })

  it('does nothing in file mode', async () => {
    const v = setup({ mode: 'file', filePath: 'src/foo.ts' })
    v.isGit.value = true

    await v.onSearch('foo')

    expect(mockGitFetch).not.toHaveBeenCalled()
  })

  it('pages in the remaining commits so the filter covers full history', async () => {
    let call = 0
    mockGitFetch.mockImplementation(() => {
      call++
      if (call === 1) return Promise.resolve(okJson({ commits: [{ sha: 'b', msg: 'B', date: '', author: '' }], hasMore: true }))
      return Promise.resolve(okJson({ commits: [{ sha: 'c', msg: 'C', date: '', author: '' }], hasMore: false }))
    })
    const v = setup()
    v.isGit.value = true
    v.commits.value = [{ sha: 'a', msg: 'A', date: '', author: '' }]
    v.hasMore.value = true

    await v.onSearch('b')

    expect(v.commits.value.map(c => c.sha)).toEqual(['a', 'b', 'c'])
    expect(v.hasMore.value).toBe(false)
    expect(v.searchLoading.value).toBe(false)
  })
})

describe('useGitHistoryView — onRefresh', () => {
  it('refetches project history and resets the search/pagination state', async () => {
    const v = setup()
    v.commitSearch.value = 'query'
    v.hasLoadedMore.value = true
    mockGitFetch.mockClear()
    mockGitFetch.mockResolvedValue(okJson({ isGit: true, commits: [], hasMore: false }))

    await v.onRefresh()

    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history')
    expect(v.commitSearch.value).toBe('')
    expect(v.hasLoadedMore.value).toBe(false)
  })

  it('refetches file history when in file mode', async () => {
    const v = setup({ mode: 'file', filePath: 'src/foo.ts' })
    mockGitFetch.mockClear()
    mockGitFetch.mockResolvedValue(okJson({ isGit: true, commits: [] }))

    await v.onRefresh()

    expect(mockGitFetch).toHaveBeenCalledWith(expect.stringContaining('/api/git/history'))
  })
})

// ── Working-tree freshness (the regression this composable was extracted for) ──

describe('useGitHistoryView — working tree view stays fresh', () => {
  /** Route gitFetch so the workspace contents can change between calls. */
  function route(wt: { files: Array<Record<string, unknown>> }) {
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve(okJson({ isGit: true, commits: [], hasMore: false }))
      }
      if (url.startsWith('/api/git/working-tree')) {
        return Promise.resolve(okJson({ files: wt.files }))
      }
      return Promise.resolve(okJson([]))
    })
  }

  it('re-fetches the working tree when the WT row is selected (not the stale snapshot)', async () => {
    const wt = { files: [{ path: 'old.ts', type: 'M', staged: false }] }
    route(wt)
    const v = setup()
    await v.loadProjectHistory()

    // Workspace changes while the user is elsewhere.
    wt.files = [{ path: 'new.ts', type: 'A', staged: false }]

    v.onCommitSelect({ sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true })
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['new.ts']))

    expect(v.currentView.value).toBe('files')
  })

  it('reloadPreservingDrillDown refreshes the WT list instead of rendering blank', async () => {
    const wt = { files: [{ path: 'old.ts', type: 'M', staged: false }] }
    route(wt)
    const v = setup()
    await v.loadProjectHistory()

    v.onCommitSelect({ sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true })
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['old.ts']))

    // Workspace changes, then the host reloads on re-entry.
    wt.files = [{ path: 'changed.ts', type: 'M', staged: false }]
    await v.reloadPreservingDrillDown()

    expect(v.currentView.value).toBe('files')
    expect(v.files.value.map(f => f.path)).toEqual(['changed.ts'])
  })

  it('reloadPreservingDrillDown falls back to the commit list when the workspace is clean', async () => {
    const wt = { files: [{ path: 'old.ts', type: 'M', staged: false }] }
    route(wt)
    const v = setup()
    await v.loadProjectHistory()

    v.onCommitSelect({ sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true })
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['old.ts']))

    // Everything got committed → no working-tree row any more.
    wt.files = []
    await v.reloadPreservingDrillDown()

    expect(v.currentView.value).toBe('commits')
    expect(v.selectedSHA.value).toBeNull()
  })

  it('reloadPreservingDrillDown keeps a drill-down into a remote-only commit', async () => {
    // That commit is not in `commits` (it is listed above the history), so the
    // "is it still there" check has to consult the host's extra commits too —
    // otherwise every reload silently kicks the user back to the list.
    route({ files: [] })
    const v = useGitHistoryView({
      t,
      mode: () => 'project',
      extraCommits: () => [{ sha: 'remote', msg: 'R', date: '', author: '' }],
    })
    await v.loadProjectHistory()

    v.onCommitSelect({ sha: 'remote', msg: 'R', date: '', author: '' })
    expect(v.currentView.value).toBe('files')

    await v.reloadPreservingDrillDown()

    expect(v.currentView.value).toBe('files')
    expect(v.selectedSHA.value).toBe('remote')
  })

  it('reloadPreservingDrillDown leaves the commit-list view alone', async () => {
    route({ files: [] })
    const v = setup()
    await v.loadProjectHistory()
    expect(v.currentView.value).toBe('commits')

    await v.reloadPreservingDrillDown()

    expect(v.currentView.value).toBe('commits')
  })
})

describe('useGitHistoryView — files view refresh button', () => {
  function route(wt: { files: Array<Record<string, unknown>> }) {
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/project-history')) {
        return Promise.resolve(okJson({ isGit: true, commits: [], hasMore: false }))
      }
      if (url.startsWith('/api/git/working-tree')) {
        return Promise.resolve(okJson({ files: wt.files }))
      }
      return Promise.resolve(okJson([]))
    })
  }

  it('onFilesRefresh re-fetches the working tree and picks up new changes', async () => {
    const wt = { files: [{ path: 'a.ts', type: 'M', staged: false }] }
    route(wt)
    const v = setup()
    await v.loadProjectHistory()
    v.onCommitSelect({ sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true })
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['a.ts']))

    wt.files = [{ path: 'b.ts', type: 'A', staged: false }]
    v.onFilesRefresh()
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['b.ts']))
  })

  it('onFilesRefresh re-runs the commit-files load for an immutable commit', async () => {
    mockGitFetch.mockResolvedValue(okJson([{ path: 'c.ts', type: 'M' }]))
    const v = setup()
    v.selectedSHA.value = 'abc123'

    v.onFilesRefresh()

    await vi.waitFor(() => expect(mockGitFetch).toHaveBeenCalledWith('/api/git/commit-files?sha=abc123'))
  })

  it('keeps the existing list on screen while an in-place refresh is in flight', async () => {
    const wt = { files: [{ path: 'a.ts', type: 'M', staged: false }] }
    route(wt)
    const v = setup()
    await v.loadProjectHistory()
    v.onCommitSelect({ sha: 'HEAD', msg: 'wt', date: '', author: '', isWT: true })
    await vi.waitFor(() => expect(v.files.value.map(f => f.path)).toEqual(['a.ts']))

    // Hold the next working-tree response open.
    let release: (value: unknown) => void = () => {}
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/working-tree')) {
        return new Promise(resolve => {
          release = () => resolve(okJson({ files: wt.files }))
        })
      }
      return Promise.resolve(okJson([]))
    })

    v.onFilesRefresh()
    await vi.waitFor(() => expect(v.filesRefreshing.value).toBe(true))

    // The list is still rendered (no spinner, no empty state).
    expect(v.files.value.map(f => f.path)).toEqual(['a.ts'])
    expect(v.filesLoading.value).toBe(false)

    release(null)
    await vi.waitFor(() => expect(v.filesRefreshing.value).toBe(false))
  })
})

// ── Read-only branch view ────────────────────────────────────
// Browsing another branch sends ?ref= and must not describe the working tree:
// the uncommitted-changes row belongs to the checked-out branch, not to the one
// on screen.
describe('read-only branch view', () => {
  function setupRef(ref: string) {
    return useGitHistoryView({ t, mode: () => 'project', branchRef: () => ref })
  }

  it('sends the branch as ref and skips the working-tree lookup', async () => {
    const v = setupRef('feat/payments')
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/working-tree')) {
        return Promise.resolve(okJson({ files: [{ path: 'dirty.txt', type: 'M' }] }))
      }
      return Promise.resolve(okJson({
        isGit: true,
        commits: [{ sha: 'p1', msg: 'payment commit', date: '', author: '' }],
        hasMore: false,
      }))
    })

    await v.loadProjectHistory()

    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history?ref=feat%2Fpayments')
    expect(mockGitFetch.mock.calls.some(([url]) => String(url).startsWith('/api/git/working-tree'))).toBe(false)
    // No synthetic working-tree row: every entry is a real commit.
    expect(v.commits.value.map(c => c.sha)).toEqual(['p1'])
    expect(v.commits.value.some(c => c.isWT)).toBe(false)
  })

  it('carries the branch into pagination', async () => {
    const v = setupRef('feat/payments')
    mockGitFetch.mockResolvedValue(okJson({
      isGit: true,
      commits: [{ sha: 'p1', msg: 'one', date: '', author: '' }],
      hasMore: true,
    }))
    await v.loadProjectHistory()

    mockGitFetch.mockClear()
    mockGitFetch.mockResolvedValue(okJson({ commits: [], hasMore: false }))
    await v.loadMoreCommits()

    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history?skip=1&ref=feat%2Fpayments')
  })

  it('keeps the current-branch behaviour when no ref is set', async () => {
    const v = useGitHistoryView({ t, mode: () => 'project', branchRef: () => '' })
    mockGitFetch.mockImplementation((url: string) => {
      if (url.startsWith('/api/git/working-tree')) {
        return Promise.resolve(okJson({ files: [{ path: 'dirty.txt', type: 'M' }] }))
      }
      return Promise.resolve(okJson({ isGit: true, commits: [{ sha: 'c1', msg: 'one', date: '', author: '' }], hasMore: false }))
    })

    await v.loadProjectHistory()

    expect(mockGitFetch).toHaveBeenCalledWith('/api/git/project-history')
    expect(v.commits.value[0].isWT).toBe(true)
  })
})
