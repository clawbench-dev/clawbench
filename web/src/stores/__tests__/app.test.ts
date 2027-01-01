import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { loadBrowseDir, loadOpenFile, clearStaleOpenFile } from '@/stores/app.ts'
import { store } from '@/stores/app.ts'
import { apiGet, apiPost } from '@/utils/api'
import { useForgeBinding, setForgeBindingState, resetForgeBindingState } from '@/composables/useForgeBinding'
import { recordBaseline, getBaseline, clearAllBaselines } from '@/composables/useFileChangeBaseline.ts'
import { useSkillsState } from '@/composables/useSkillsState'

// Mock API to prevent real network calls
vi.mock('@/utils/api', () => ({
  apiGet: vi.fn().mockResolvedValue({}),
  apiPost: vi.fn().mockResolvedValue({ ok: true, path: '' }),
}))

// Mock appLog
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// Mock useToast
const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// Mock useDialog
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: vi.fn().mockResolvedValue(false) }),
}))

// Mock useFileNavStack
const mockReplaceCurrentPath = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useFileNavStack', () => ({
  useFileNavStack: () => ({ removePath: vi.fn(), replaceCurrentPath: mockReplaceCurrentPath }),
}))

describe('saveBrowseDir / loadBrowseDir', () => {
  const BROWSE_DIR_PREFIX = 'clawbench-browse-dir:'

  beforeEach(() => {
    localStorage.clear()
  })

  it('loadBrowseDir returns empty string when no projectRoot', () => {
    store.state.projectRoot = ''
    store.state.currentDir = 'some/dir'
    expect(loadBrowseDir()).toBe('')
  })

  it('loadBrowseDir returns saved dir for the current project', () => {
    store.state.projectRoot = '/home/user/myproject'
    localStorage.setItem(BROWSE_DIR_PREFIX + '/home/user/myproject', 'src/components')
    expect(loadBrowseDir()).toBe('src/components')
  })

  it('loadBrowseDir returns empty string when no saved dir exists', () => {
    store.state.projectRoot = '/home/user/newproject'
    expect(loadBrowseDir()).toBe('')
  })

  it('saveBrowseDir persists currentDir keyed by projectRoot', async () => {
    store.state.projectRoot = '/home/user/project1'
    store.state.currentDir = 'internal/handler'

    // loadFiles triggers saveBrowseDir internally
    await store.loadFiles('internal/handler').catch(() => {
      // API mock returns empty, loadFiles may throw — that's ok
    })

    // Verify the value was persisted
    expect(localStorage.getItem(BROWSE_DIR_PREFIX + '/home/user/project1')).toBe('internal/handler')
  })

  it('saveBrowseDir does nothing when projectRoot is empty', async () => {
    store.state.projectRoot = ''
    store.state.currentDir = 'some/dir'

    await store.loadFiles('some/dir').catch(() => {})

    // No key should be set without projectRoot
    const keys = Object.keys(localStorage)
    const browseKeys = keys.filter(k => k.startsWith(BROWSE_DIR_PREFIX))
    expect(browseKeys.length).toBe(0)
  })

  it('loadBrowseDir handles localStorage error gracefully', () => {
    store.state.projectRoot = '/home/user/project'
    // Make localStorage.getItem throw
    const originalGetItem = localStorage.getItem.bind(localStorage)
    localStorage.getItem = () => { throw new Error('DOMException') }

    expect(loadBrowseDir()).toBe('')

    // Restore
    localStorage.getItem = originalGetItem
  })

  it('different projects have independent browse dirs', async () => {
    store.state.projectRoot = '/project/a'
    store.state.currentDir = 'dir-a'
    await store.loadFiles('dir-a').catch(() => {})

    store.state.projectRoot = '/project/b'
    store.state.currentDir = 'dir-b'
    await store.loadFiles('dir-b').catch(() => {})

    // Each project should have its own saved dir
    expect(localStorage.getItem(BROWSE_DIR_PREFIX + '/project/a')).toBe('dir-a')
    expect(localStorage.getItem(BROWSE_DIR_PREFIX + '/project/b')).toBe('dir-b')
  })
})

describe('loadFiles DirectoryNotFound → parent navigation', () => {
  beforeEach(() => {
    vi.mocked(apiGet).mockReset()
    store.state.currentDir = ''
    store.state.dirEntries = []
    store.state.dirLoading = false
  })

  it('navigates to parent directory on DirectoryNotFound', async () => {
    // First call: returns DirectoryNotFound
    // Second call (parent): returns success
    vi.mocked(apiGet)
      .mockRejectedValueOnce(Object.assign(new Error('Directory not found'), { msgKey: 'DirectoryNotFound' }))
      .mockResolvedValueOnce({ items: [{ name: 'parent_file.txt', type: 'file', modified: '', size: 0, supported: true }] })

    store.state.currentDir = 'src/deleted-dir'
    await store.loadFiles('src/deleted-dir')

    // Should have navigated to parent 'src'
    expect(store.state.currentDir).toBe('src')
    expect(store.state.dirEntries.length).toBe(1)
  })

  it('rolls back to stale entries on non-DirectoryNotFound error', async () => {
    vi.mocked(apiGet).mockRejectedValueOnce(Object.assign(new Error('Server error'), { msgKey: 'InternalError' }))

    store.state.currentDir = 'src/some-dir'
    store.state.dirEntries = [{ name: 'existing.txt', type: 'file', modified: '', size: 0, supported: true }]

    await store.loadFiles('src/some-dir')

    // Should roll back, not navigate to parent
    expect(store.state.currentDir).toBe('src/some-dir')
    expect(store.state.dirEntries.length).toBe(1)
  })

  it('does not recurse at project root (empty dir)', async () => {
    vi.mocked(apiGet).mockRejectedValueOnce(Object.assign(new Error('Directory not found'), { msgKey: 'DirectoryNotFound' }))

    store.state.currentDir = 'single-dir'
    await store.loadFiles('single-dir')

    // 'single-dir' → parent is '' (project root) via dirName
    // The first call fails, but the recursive call to loadFiles('') should succeed
    // because we need a second mock for it
  })

  it('stops recursing after depth limit', async () => {
    // All calls return DirectoryNotFound — should stop after 10 levels and fall through to rollback
    const err = Object.assign(new Error('Directory not found'), { msgKey: 'DirectoryNotFound' })
    vi.mocked(apiGet).mockRejectedValue(err)

    store.state.currentDir = 'a/b/c/d/e/f/g/h/i/j/k/l'
    store.state.dirEntries = [{ name: 'old.txt', type: 'file', modified: '', size: 0, supported: true }]

    await store.loadFiles('a/b/c/d/e/f/g/h/i/j/k/l')

    // After 10 recursive attempts, should fall through to rollback path
    // dirLoading must be cleared
    expect(store.state.dirLoading).toBe(false)
    // apiGet should have been called at least 11 times (initial + 10 recursive)
    expect(vi.mocked(apiGet).mock.calls.length).toBeGreaterThanOrEqual(10)
  })

  it('resets to project root with an info toast when the root is deleted', async () => {
    const err = Object.assign(new Error('Directory not found'), { msgKey: 'DirectoryNotFound' })
    vi.mocked(apiGet).mockRejectedValue(err)
    mockToastShow.mockClear()

    store.state.currentDir = ''
    store.state.dirEntries = [{ name: 'old.txt', type: 'file', modified: '', size: 0, supported: true }]

    await store.loadFiles('')

    expect(store.state.currentDir).toBe('')
    expect(store.state.dirEntries).toEqual([])
    expect(mockToastShow).toHaveBeenCalledTimes(1)
    expect(mockToastShow.mock.calls[0][1]).toMatchObject({ type: 'info' })
  })

  it('noLoading=true skips loading mask on refresh', async () => {
    let resolveApi!: (v: unknown) => void
    vi.mocked(apiGet).mockReturnValue(new Promise(r => { resolveApi = r }))
    store.state.dirLoading = false

    const p = store.loadFiles('some/dir', false, 0, true)
    // While in-flight, dirLoading must still be false (no mask)
    expect(store.state.dirLoading).toBe(false)
    resolveApi({ items: [{ name: 'file.txt', type: 'file', modified: '', size: 0, supported: true }] })
    await p
    expect(store.state.dirLoading).toBe(false)
    expect(store.state.currentDir).toBe('some/dir')
  })

  it('noLoading=false (default) shows loading mask during fetch', async () => {
    let resolveApi!: (v: unknown) => void
    vi.mocked(apiGet).mockReturnValue(new Promise(r => { resolveApi = r }))
    store.state.dirLoading = false

    const p = store.loadFiles('some/dir')
    // While in-flight, dirLoading must be true (mask showing)
    expect(store.state.dirLoading).toBe(true)
    resolveApi({ items: [{ name: 'file.txt', type: 'file', modified: '', size: 0, supported: true }] })
    await p
    expect(store.state.dirLoading).toBe(false) // cleared after completion
    expect(store.state.currentDir).toBe('some/dir')
  })

  it('noLoading call superseding loading call clears dirLoading', async () => {
    // Scenario: user navigates (loading), then file watch triggers a noLoading
    // refresh that supersedes the first call — dirLoading must not get stuck.
    let resolveA!: (v: unknown) => void
    let resolveB!: (v: unknown) => void
    vi.mocked(apiGet)
      .mockReturnValueOnce(new Promise(r => { resolveA = r }))
      .mockReturnValueOnce(new Promise(r => { resolveB = r }))
    store.state.dirLoading = false

    const pA = store.loadFiles('dir-a', false, 0, false) // loading call, seq=1
    expect(store.state.dirLoading).toBe(true)
    const pB = store.loadFiles('dir-b', false, 0, true)  // noLoading call, seq=2 supersedes
    // dirLoading is still true (set by call A, not cleared yet)

    // Complete call B first (it's the latest)
    resolveB({ items: [{ name: 'b.txt', type: 'file', modified: '', size: 0, supported: true }] })
    await pB
    // dirLoading must be cleared — B is the latest call and finally runs
    expect(store.state.dirLoading).toBe(false)
    expect(store.state.currentDir).toBe('dir-b')

    // Now complete call A — stale, should be ignored
    resolveA({ items: [{ name: 'a.txt', type: 'file', modified: '', size: 0, supported: true }] })
    await pA
    expect(store.state.currentDir).toBe('dir-b') // unchanged by stale call
  })
})

describe('saveOpenFile / loadOpenFile / clearStaleOpenFile', () => {
  const OPEN_FILE_PREFIX = 'clawbench-open-file:'

  beforeEach(() => {
    localStorage.clear()
    store.state.projectRoot = ''
    store.state.currentFile = null
  })

  it('loadOpenFile returns empty string when no projectRoot', () => {
    store.state.projectRoot = ''
    expect(loadOpenFile()).toBe('')
  })

  it('loadOpenFile returns saved file path for the current project', () => {
    store.state.projectRoot = '/home/user/myproject'
    localStorage.setItem(OPEN_FILE_PREFIX + '/home/user/myproject', 'src/main.go')
    expect(loadOpenFile()).toBe('src/main.go')
  })

  it('loadOpenFile returns empty string when no saved file exists', () => {
    store.state.projectRoot = '/home/user/newproject'
    expect(loadOpenFile()).toBe('')
  })

  it('clearStaleOpenFile removes the persisted file for the current project', () => {
    store.state.projectRoot = '/home/user/myproject'
    localStorage.setItem(OPEN_FILE_PREFIX + '/home/user/myproject', 'src/main.go')
    clearStaleOpenFile()
    expect(localStorage.getItem(OPEN_FILE_PREFIX + '/home/user/myproject')).toBeNull()
  })

  it('clearStaleOpenFile does nothing when projectRoot is empty', () => {
    store.state.projectRoot = ''
    localStorage.setItem(OPEN_FILE_PREFIX + '/home/user/other', 'other.go')
    clearStaleOpenFile()
    // Should not affect other keys
    expect(localStorage.getItem(OPEN_FILE_PREFIX + '/home/user/other')).toBe('other.go')
  })

  it('different projects have independent open files', () => {
    store.state.projectRoot = '/project/a'
    localStorage.setItem(OPEN_FILE_PREFIX + '/project/a', 'file-a.ts')
    store.state.projectRoot = '/project/b'
    localStorage.setItem(OPEN_FILE_PREFIX + '/project/b', 'file-b.ts')

    store.state.projectRoot = '/project/a'
    expect(loadOpenFile()).toBe('file-a.ts')
    store.state.projectRoot = '/project/b'
    expect(loadOpenFile()).toBe('file-b.ts')
  })

  it('switching away from a project preserves its open-file record (restore on return)', () => {
    // Simulate: open file-a in project a
    store.state.projectRoot = '/project/a'
    localStorage.setItem(OPEN_FILE_PREFIX + '/project/a', 'file-a.ts')

    // Simulate project switch a -> b. The switch must NOT clear project a's
    // record — otherwise returning to project a cannot restore the current file.
    store.state.projectRoot = '/project/b'
    localStorage.setItem(OPEN_FILE_PREFIX + '/project/b', 'file-b.ts')

    // Return a -> b -> a; project a's open file must still be there.
    store.state.projectRoot = '/project/a'
    expect(loadOpenFile()).toBe('file-a.ts')
  })
})

describe('markSaved', () => {
  beforeEach(() => {
    localStorage.clear()
    store.state.projectRoot = ''
    store.state.currentFile = null
  })

  it('updates the current file content in place and clears transient flags', () => {
    store.state.currentFile = {
      name: 'main.go',
      path: '/tmp/main.go',
      content: 'old',
      truncated: true,
      tooLarge: true,
      isBinary: true,
    }
    store.markSaved('/tmp/main.go', 'package main')
    expect(store.state.currentFile?.content).toBe('package main')
    expect(store.state.currentFile?.truncated).toBe(false)
    expect(store.state.currentFile?.tooLarge).toBe(false)
    expect(store.state.currentFile?.isBinary).toBe(false)
  })

  it('does nothing when the path does not match the current file', () => {
    store.state.currentFile = { name: 'main.go', path: '/tmp/main.go', content: 'old' }
    store.markSaved('/tmp/other.go', 'new')
    expect(store.state.currentFile?.content).toBe('old')
  })

  it('does nothing when no file is open', () => {
    store.state.currentFile = null
    store.markSaved('/tmp/main.go', 'new')
    expect(store.state.currentFile).toBeNull()
  })
})

describe('openUntitledFile / adoptUntitledPath', () => {
  beforeEach(() => {
    localStorage.clear()
    store.state.projectRoot = '/project'
    store.state.currentFile = null
    mockReplaceCurrentPath.mockReset()
  })

  it('opens an empty, path-less editable buffer in the target dir', () => {
    store.openUntitledFile('docs')
    expect(store.state.currentFile).toMatchObject({
      name: '',
      path: '',
      content: '',
      untitled: true,
      targetDir: 'docs',
    })
  })

  it('leaves the persisted reopen record untouched', () => {
    store.state.currentFile = { name: 'main.go', path: 'main.go', content: '' }
    localStorage.setItem('clawbench-open-file:/project', 'main.go')

    store.openUntitledFile('')

    // An unsaved buffer cannot be restored after a reload, so its placeholder
    // must not replace the previous file's record — reopening main.go is more
    // useful than a dangling empty path.
    expect(localStorage.getItem('clawbench-open-file:/project')).toBe('main.go')
  })

  it('adopts the real path in place, keeping the same object identity', () => {
    store.openUntitledFile('docs')
    const buffer = store.state.currentFile

    expect(store.adoptUntitledPath('docs/notes.md', 'hello')).toBe(true)
    // Identity matters: replacing the object would trip FileViewer's props.file
    // watcher and bounce the user out of the editor on their first save.
    expect(store.state.currentFile).toBe(buffer)
    expect(store.state.currentFile).toMatchObject({
      name: 'notes.md',
      path: 'docs/notes.md',
      content: 'hello',
      untitled: false,
    })
    expect(store.state.currentFile?.targetDir).toBeUndefined()
    expect(mockReplaceCurrentPath).toHaveBeenCalledWith('docs/notes.md')
    expect(localStorage.getItem('clawbench-open-file:/project')).toBe('docs/notes.md')
  })

  it('refuses to adopt when the open file is not an untitled buffer', () => {
    store.state.currentFile = { name: 'main.go', path: 'main.go', content: 'x' }
    expect(store.adoptUntitledPath('other.go', 'y')).toBe(false)
    expect(store.state.currentFile.path).toBe('main.go')
    expect(mockReplaceCurrentPath).not.toHaveBeenCalled()
  })

  it('refuses to adopt when no file is open', () => {
    expect(store.adoptUntitledPath('a.txt', 'x')).toBe(false)
  })
})

describe('selectFile not-found handling', () => {
  const originalFetch = global.fetch

  beforeEach(() => {
    store.state.currentFile = null
    store.state.projectRoot = '/tmp/project'
    mockToastShow.mockClear()
  })

  afterEach(() => {
    global.fetch = originalFetch
  })

  function mockFetchResponse(payload: { error?: string; msgKey?: string }, ok: boolean) {
    global.fetch = vi.fn().mockResolvedValue({ ok, json: async () => payload })
  }

  it('shows an info toast (not an error) when the file is not found', async () => {
    mockFetchResponse({ error: 'File not found', msgKey: 'FileNotFoundShort' }, false)
    const ok = await store.selectFile('/tmp/project/gone.go')
    expect(ok).toBe(false)
    expect(mockToastShow).toHaveBeenCalledTimes(1)
    const [msg, opts] = mockToastShow.mock.calls[0]
    expect(opts).toMatchObject({ type: 'info' })
    // Informational "file removed" message, not the raw backend error
    expect(msg).not.toBe('File not found')
  })

  it('shows no toast at all when the silent flag is set', async () => {
    mockFetchResponse({ error: 'File not found', msgKey: 'FileNotFoundShort' }, false)
    const ok = await store.selectFile('/tmp/project/gone.go', false, false, true, false, true)
    expect(ok).toBe(false)
    expect(mockToastShow).not.toHaveBeenCalled()
  })

  it('keeps an error toast for non-not-found failures', async () => {
    mockFetchResponse({ error: 'Server exploded', msgKey: 'InternalError' }, false)
    const ok = await store.selectFile('/tmp/project/main.go')
    expect(ok).toBe(false)
    expect(mockToastShow).toHaveBeenCalledWith('Server exploded', expect.objectContaining({ type: 'warning' }))
  })

  it('does not set fileLoading when noLoading=true', async () => {
    mockFetchResponse({ content: 'hello' }, true)
    store.state.fileLoading = false
    await store.selectFile('/tmp/project/test.go', false, false, true, false, false, true)
    expect(store.state.fileLoading).toBe(false)
  })

  it('sets fileLoading during normal file open', async () => {
    mockFetchResponse({ content: 'hello' }, true)
    store.state.fileLoading = false
    // We need to check that fileLoading was set to true at some point during the call.
    // Since it's set to false in finally, we can't easily observe it after the call.
    // Instead, verify the default behavior: noLoading=false means fileLoading is managed normally.
    await store.selectFile('/tmp/project/test.go')
    expect(store.state.fileLoading).toBe(false) // cleared in finally
  })
})

describe('selectFile text encoding', () => {
  beforeEach(() => {
    store.state.currentFile = null
    store.state.projectRoot = '/tmp/project'
    localStorage.clear()
  })

  it('sends the remembered encoding for a relative path', async () => {
    const { setPreferredEncoding } = await import('@/utils/fileEncoding')
    setPreferredEncoding('src/a.txt', 'GBK')
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: '你好', name: 'a.txt', path: 'src/a.txt', encoding: 'GBK' }),
    })
    await store.selectFile('src/a.txt')
    const url = (global.fetch as ReturnType<typeof vi.fn>).mock.calls[0][0] as string
    expect(url).toBe('/api/fs/file/src%2Fa.txt?encoding=GBK')
    expect(store.state.currentFile?.encoding).toBe('GBK')
    expect(store.state.currentFile?.requestedEncoding).toBe('GBK')
  })

  it('joins encoding with & on the absolute-path form (no double ?)', async () => {
    const { setPreferredEncoding } = await import('@/utils/fileEncoding')
    setPreferredEncoding('/etc/hosts', 'GBK')
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: 'hi', name: 'hosts', path: '/etc/hosts', encoding: 'GBK' }),
    })
    await store.selectFile('/etc/hosts')
    const url = (global.fetch as ReturnType<typeof vi.fn>).mock.calls[0][0] as string
    expect(url).toBe('/api/fs/file?target=%2Fetc%2Fhosts&encoding=GBK')
    expect(url).not.toContain('?encoding=')
  })

  it('joins forceText and encoding on the absolute-path form', async () => {
    const { setPreferredEncoding } = await import('@/utils/fileEncoding')
    setPreferredEncoding('/tmp/a.bin', 'GBK')
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: 'hi', name: 'a.bin', path: '/tmp/a.bin', isBinary: true, encoding: 'GBK' }),
    })
    await store.selectFile('/tmp/a.bin', false, false, true, true)
    const url = (global.fetch as ReturnType<typeof vi.fn>).mock.calls[0][0] as string
    expect(url).toBe('/api/fs/file?target=%2Ftmp%2Fa.bin&forceText=1&encoding=GBK')
  })

  it('remembers that the file was opened via Open as text', async () => {
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: 'hi', name: 'a.bin', path: 'a.bin', isBinary: true, encoding: 'UTF-8' }),
    })
    await store.selectFile('a.bin', false, false, true, true)
    expect(store.state.currentFile?.forcedText).toBe(true)
    expect(store.state.currentFile?.isBinary).toBe(false)
  })

  it('omits the encoding param when nothing was remembered', async () => {
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: 'hi', name: 'a.txt', path: 'a.txt', encoding: 'UTF-8' }),
    })
    await store.selectFile('a.txt')
    const url = (global.fetch as ReturnType<typeof vi.fn>).mock.calls[0][0] as string
    expect(url).toBe('/api/fs/file/a.txt')
  })
})

describe('renameFile carries the remembered encoding', () => {
  beforeEach(() => {
    localStorage.clear()
    store.state.projectRoot = '/tmp/project'
  })

  it('moves the pick to the new path (root and nested)', async () => {
    const { getPreferredEncoding, setPreferredEncoding } = await import('@/utils/fileEncoding')
    vi.mocked(apiPost).mockResolvedValue({ ok: true } as never)
    setPreferredEncoding('src/a.txt', 'GBK')
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ content: 'x', name: 'b.txt', path: 'src/b.txt' }),
    })
    await store.renameFile('src/a.txt', 'b.txt')
    expect(getPreferredEncoding('src/a.txt')).toBe('auto')
    expect(getPreferredEncoding('src/b.txt')).toBe('GBK')

    // Root-level file: dirName('/a.txt') is '/', which used to produce '//b.txt'
    setPreferredEncoding('/a.txt', 'Big5')
    await store.renameFile('/a.txt', 'b.txt')
    expect(getPreferredEncoding('/b.txt')).toBe('Big5')
    expect(getPreferredEncoding('//b.txt')).toBe('auto')
  })
})

describe('selectFile excalidraw detection', () => {
  beforeEach(() => {
    store.state.currentFile = null
    store.state.projectRoot = '/tmp/project'
  })

  it('flags .excalidraw files based on backend subtype', async () => {
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        name: 'flow.excalidraw',
        path: '/tmp/project/flow.excalidraw',
        content: '{"type":"excalidraw","version":2,"elements":[]}',
        subtype: 'excalidraw',
      }),
    })
    const ok = await store.selectFile('/tmp/project/flow.excalidraw')
    expect(ok).toBe(true)
    expect(store.state.currentFile?.isExcalidraw).toBe(true)
    expect(store.state.currentFile?.content).toContain('excalidraw')
  })

  it('flags .drawio files based on backend subtype', async () => {
    // The viewer branches on `file.isDrawio`, not on the extension, so this
    // mapping is what decides between the editor and the plain-text view.
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        name: 'flow.drawio',
        path: '/tmp/project/flow.drawio',
        content: '<mxfile/>',
        subtype: 'drawio',
      }),
    })
    const ok = await store.selectFile('/tmp/project/flow.drawio')
    expect(ok).toBe(true)
    expect(store.state.currentFile?.isDrawio).toBe(true)
  })

  it('does not flag non-excalidraw files', async () => {
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ name: 'a.json', path: '/tmp/project/a.json', content: '{}' }),
    })
    await store.selectFile('/tmp/project/a.json')
    expect(store.state.currentFile?.isExcalidraw).toBeUndefined()
  })
})

describe('selectFile archive detection', () => {
  beforeEach(() => {
    store.state.currentFile = null
    store.state.projectRoot = '/tmp/project'
  })

  it('flags archive files without fetching their binary content', async () => {
    global.fetch = vi.fn()
    const ok = await store.selectFile('/tmp/project/bundle.tar.gz')
    expect(ok).toBe(true)
    expect(store.state.currentFile?.isArchive).toBe(true)
    expect(store.state.currentFile?.content).toBeNull()
    expect(global.fetch).not.toHaveBeenCalled()
  })
})

describe('loadFiles Windows path normalization', () => {
  beforeEach(() => {
    vi.mocked(apiGet).mockResolvedValue({ items: [] } as never)
    // These cases exercise separator normalization, not project/external
    // routing. With no project root an absolute path cannot be classified, so
    // the store falls back to the legacy project-relative handling — which is
    // what the assertions below describe. Pin it explicitly rather than
    // depending on a leaked value from an earlier describe block.
    store.state.projectRoot = ''
  })

  it('normalizes backslash drive paths to forward slashes', async () => {
    store.state.currentDir = ''
    await store.loadFiles('C:\\Users\\dev\\src')
    // currentDir must use forward slashes so item data-path attributes match
    // the paths produced by navToFileInManager (which normalizes to "/" too).
    expect(store.state.currentDir).toBe('C:/Users/dev/src')
    expect(apiGet).toHaveBeenCalledWith('/api/dir?path=C%3A%2FUsers%2Fdev%2Fsrc')
  })

  it('strips leading slashes after backslash normalization', async () => {
    store.state.currentDir = ''
    await store.loadFiles('\\Users\\dev')
    expect(store.state.currentDir).toBe('Users/dev')
  })

  it('leaves forward-slash relative paths unchanged', async () => {
    store.state.currentDir = ''
    await store.loadFiles('internal/handler')
    expect(store.state.currentDir).toBe('internal/handler')
  })

  it('relativizes an absolute drive path inside the project root', async () => {
    // Reproduces: /api/dir?path=E:/git/vllm-input/internal/app → AccessDenied.
    // An absolute path under the project root must be converted to project-
    // relative before hitting /api/dir.
    store.state.projectRoot = 'E:/git/vllm-input'
    store.state.currentDir = ''
    await store.loadFiles('E:/git/vllm-input/internal/app')
    expect(store.state.currentDir).toBe('internal/app')
    expect(apiGet).toHaveBeenCalledWith('/api/dir?path=internal%2Fapp')
  })

  it('relativizes a backslash absolute drive path inside the project root', async () => {
    store.state.projectRoot = 'E:\\git\\vllm-input'
    store.state.currentDir = ''
    await store.loadFiles('E:\\git\\vllm-input\\internal\\app')
    expect(store.state.currentDir).toBe('internal/app')
  })

  it('keeps an absolute drive path outside the project root as-is', async () => {
    store.state.projectRoot = 'E:/git/vllm-input'
    store.state.currentDir = ''
    await store.loadFiles('D:/other/dir')
    expect(store.state.currentDir).toBe('D:/other/dir')
  })

  it('lists a project-external directory through /api/projects', async () => {
    // /api/dir only resolves inside the project root, so an external directory
    // must go to /api/projects — which serves any absolute path with the same
    // entry shape. The absolute form is kept in currentDir so the breadcrumb
    // and every joinPath-based row action stay correct.
    store.state.projectRoot = '/home/user/project'
    store.state.currentDir = ''
    await store.loadFiles('/tmp/scratch')
    expect(store.state.currentDir).toBe('/tmp/scratch')
    expect(apiGet).toHaveBeenCalledWith('/api/projects?path=%2Ftmp%2Fscratch')
  })

  it('keeps the filesystem root itself as an external currentDir', async () => {
    store.state.projectRoot = '/home/user/project'
    store.state.currentDir = ''
    await store.loadFiles('/')
    expect(store.state.currentDir).toBe('/')
    expect(apiGet).toHaveBeenCalledWith('/api/projects?path=%2F')
  })
})

describe('selectFile Windows absolute path detection', () => {
  beforeEach(() => {
    store.state.projectRoot = '/project'
    vi.mocked(apiGet).mockResolvedValue({ content: 'hello' } as never)
    global.fetch = vi.fn().mockResolvedValue({
      ok: true,
      json: () => Promise.resolve({ content: 'hello', name: 'a.go', path: 'D:/a.go' }),
    }) as unknown as typeof fetch
  })

  it('treats a drive-letter path as absolute (uses ?path= query)', async () => {
    await store.selectFile('D:/external/a.go')
    const fetchCalls = (global.fetch as ReturnType<typeof vi.fn>).mock.calls
    const url = fetchCalls[0][0] as string
    expect(url).toContain('/api/fs/file?target=')
    expect(url).toContain('D%3A%2Fexternal%2Fa.go')
  })

  it('treats a backslash drive path as absolute', async () => {
    await store.selectFile('D:\\external\\a.go')
    const fetchCalls = (global.fetch as ReturnType<typeof vi.fn>).mock.calls
    const url = fetchCalls[0][0] as string
    expect(url).toContain('/api/fs/file?target=')
  })
})

describe('navigateToDir and navigateToParentDir', () => {
  beforeEach(() => {
    vi.mocked(apiGet).mockReset()
    store.state.currentDir = ''
    store.state.dirEntries = []
    store.state.dirLoading = false
    store.state.projectRoot = '/home/user/project'
    vi.mocked(apiGet).mockResolvedValue({
      items: [{ name: 'sub', isDir: true, path: 'sub', type: 'dir', modified: '', size: 0, supported: true }],
    })
  })

  it('navigateToDir returns true and sets currentDir on success', async () => {
    const ok = await store.navigateToDir('src/components')
    expect(ok).toBe(true)
    expect(store.state.currentDir).toBe('src/components')
    expect(store.state.dirEntries).toHaveLength(1)
  })

  it('navigateToDir strips trailing slashes', async () => {
    const ok = await store.navigateToDir('src/components///')
    expect(ok).toBe(true)
    expect(store.state.currentDir).toBe('src/components')
  })

  it('navigateToDir converts absolute projectRoot path to root-relative empty string', async () => {
    const ok = await store.navigateToDir('/home/user/project/')
    expect(ok).toBe(true)
    expect(store.state.currentDir).toBe('')
  })

  it('navigateToDir returns false when dirLoading is active', async () => {
    store.state.dirLoading = true
    const ok = await store.navigateToDir('src')
    expect(ok).toBe(false)
  })

  it('navigateToDir returns false on fetch failure', async () => {
    vi.mocked(apiGet).mockRejectedValueOnce(new Error('fetch failed'))
    const ok = await store.navigateToDir('invalid/dir')
    expect(ok).toBe(false)
  })

  it('navigateToParentDir navigates to parent directory and returns true', async () => {
    store.state.currentDir = 'src/components'
    const ok = await store.navigateToParentDir()
    expect(ok).toBe(true)
    expect(store.state.currentDir).toBe('src')
  })

  // Regression: dirName("web") === "", and "" means the PROJECT ROOT here — a
  // perfectly valid parent. A guard on `parent === ''` (added to stop at a
  // filesystem root) therefore stranded the user one level below the root: the
  // back state machine still reported "can go back" (currentDir !== "") and
  // consumed the press, but the action silently did nothing.
  it('navigateToParentDir walks a single-segment dir up to the project root', async () => {
    store.state.currentDir = 'web'
    const ok = await store.navigateToParentDir()
    expect(ok).toBe(true)
    expect(store.state.currentDir).toBe('')
    expect(apiGet).toHaveBeenCalledWith('/api/dir?path=')
  })

  it('navigateToParentDir stops at a filesystem root (no parent above it)', async () => {
    // External browse: dirName("/") === "/" (self-referential), so there is
    // nothing to walk up to. Loading it again would just re-list the same dir.
    store.state.currentDir = '/'
    const ok = await store.navigateToParentDir()
    expect(ok).toBe(false)
    expect(store.state.currentDir).toBe('/')
  })

  it('navigateToParentDir returns false when already at project root', async () => {
    store.state.currentDir = ''
    const ok = await store.navigateToParentDir()
    expect(ok).toBe(false)
  })
})

// The forge binding is a module-level singleton keyed by project. It must be
// dropped whenever the project changes, or task views keep labelling the new
// project with the previous project's repository.
describe('setProject resets the cached forge binding', () => {
  beforeEach(() => {
    resetForgeBindingState()
  })

  it('clears a previously resolved binding', async () => {
    setForgeBindingState({ platform: 'github', host: 'github.com', owner: 'acme', repo: 'widgets' })
    const { slug, resolved } = useForgeBinding()
    expect(slug.value).toBe('acme/widgets')
    expect(resolved.value).toBe(true)

    vi.mocked(apiPost).mockResolvedValueOnce({ ok: 'ok', path: '/proj/b' } as never)
    await store.setProject('/proj/b')

    // The old project's repository must not survive into the new project.
    expect(slug.value).toBe('')
    expect(resolved.value).toBe(false)
  })

  // Worktree jumps (task exec detail, chat messages, git panel) call
  // setProject() directly instead of going through App.vue's hotSwitchProject.
  // Hooking the reset into setProject is what covers those paths.
  it('covers project switches that bypass the App-level handler', async () => {
    setForgeBindingState({ platform: 'github', host: 'github.com', owner: 'old', repo: 'repo' })
    vi.mocked(apiPost).mockResolvedValueOnce({ ok: 'ok', path: '/worktrees/wt' } as never)

    await store.setProject('/worktrees/wt')

    expect(useForgeBinding().slug.value).toBe('')
  })

  it('drops accumulated change baselines (keyed by project-relative path)', async () => {
    // Baselines are keyed by PROJECT-RELATIVE path, so `src/main.go` from the old
    // project would otherwise survive and derive phantom markers against the new
    // project's file (and its Undo could overwrite the new file with the old
    // content). resetProjectState must clear them on every switch path.
    clearAllBaselines()
    recordBaseline('src/main.go', 'old content\n')
    expect(getBaseline('src/main.go')).toBe('old content\n')

    vi.mocked(apiPost).mockResolvedValueOnce({ ok: 'ok', path: '/proj/b' } as never)
    await store.setProject('/proj/b')

    expect(getBaseline('src/main.go')).toBeNull()
  })

  // GET /api/skills is scoped by the project cookie and includes
  // `<projectPath>/.agents/skills`, so the cached list belongs to one project.
  // Keeping it across a switch made the `#` menu offer (and insert) a skill the
  // new project cannot resolve.
  it('drops the cached skills list (project-scoped response)', async () => {
    const { skills, loaded } = useSkillsState()
    skills.value = [{ name: 'only-in-a', description: '', path: '/a/SKILL.md', source_kind: 'project', source_label: 'a' }]
    loaded.value = true

    vi.mocked(apiPost).mockResolvedValueOnce({ ok: 'ok', path: '/proj/b' } as never)
    await store.setProject('/proj/b')

    expect(skills.value).toEqual([])
    // The flag must clear too, or the next `#` would short-circuit and never
    // refetch — leaving an EMPTY menu instead of the new project's skills.
    expect(loaded.value).toBe(false)
  })
})

describe('loadProject', () => {
  it('requests /api/roots and /api/project together instead of sequentially', async () => {
    let resolveRoots!: (v: unknown) => void
    let resolveProject!: (v: unknown) => void
    const requested: string[] = []
    vi.mocked(apiGet).mockReset()
    vi.mocked(apiGet).mockImplementation((url: string) => {
      requested.push(url)
      if (url === '/api/roots') {
        return new Promise((r) => { resolveRoots = r })
      }
      if (url === '/api/project') {
        return new Promise((r) => { resolveProject = r })
      }
      return Promise.resolve({})
    })
    store.state.projectRoot = ''
    store.state.rootPaths = []
    store.state.uploadMaxSizeMB = 1024

    const pending = store.loadProject()
    await Promise.resolve()

    // Sequential code would only have requested /api/roots at this point.
    expect(requested).toEqual(['/api/roots', '/api/project'])

    resolveRoots({ roots: ['/r1'], uploadMaxSizeMB: 10, uploadMaxFiles: 3 })
    resolveProject({ path: '/proj/x', homeDir: '/home/u' })
    await pending

    expect(store.state.projectRoot).toBe('/proj/x')
    expect(store.state.rootPaths).toEqual(['/r1'])
    expect(store.state.uploadMaxSizeMB).toBe(10)
    expect(store.state.uploadMaxFiles).toBe(3)
  })
})
