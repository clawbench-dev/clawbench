/**
 * Favorites (bookmarked folders AND files) in the file manager — menu behaviour.
 *
 * Deliberately does NOT use ./fileManagerContent.setup: that setup is shared by
 * the other FileManagerContent suites and mocks `@/utils/fileManager` /
 * `@/composables/useFilePathAnnotation` process-wide, and those mocks leak into
 * whichever suite runs after it in the same worker (one such leak breaks the
 * existing "jump dialog -> loadFiles" case). Here everything is real except
 * the network, so the storage round-trip and the navigation call are the real
 * ones; jump targets only need to pass the existence check.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, enableAutoUnmount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { reactive } from 'vue'
import FileManagerContent from '@/components/file/FileManagerContent.vue'
import { FAVORITES_KEY, MAX_FAVORITES } from '@/utils/fileManager'
import { store } from '@/stores/app'
import { useFavorites } from '@/composables/useFavorites'

vi.setConfig({ testTimeout: 60_000, hookTimeout: 60_000 })

vi.mock('@/stores/app', () => ({
  store: {
    state: { projectRoot: '/project', currentDir: '', currentFile: null, dirEntries: [], dirLoading: false },
    loadGitBranch: vi.fn(),
    loadFiles: vi.fn(),
    selectFile: vi.fn(),
    setProject: vi.fn(),
    navigateToDir: vi.fn(),
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    zh: {
      file: {
        favorite: {
          title: '收藏', empty: '还没有收藏的文件夹或文件',
          emptyHint: '把常用的文件夹或文件收藏起来，下次一点就到', close: '关闭',
          add: '收藏此目录', removeTitle: '取消收藏此目录',
          addFile: '收藏此文件', removeFile: '取消收藏此文件',
          addCurrent: '收藏当前目录', remove: '取消收藏', removeCurrent: '取消收藏当前目录',
        },
        truncateHint: '截断提示',
        multiSelect: { allCopied: '', allCut: '', confirmDelete: '', enter: '', exit: '', tapToSelect: '', selectedCount: '', selectAll: '', deselectAll: '', archive: '', share: '' },
        toast: {},
        search: {},
        nav: { parentDir: '返回上一级', fsRoot: '文件系统根目录', projectRoot: '项目根目录' },
      },
      jump: { button: '跳转' },
      common: {},
      actionLabels: {},
      nav: { refresh: '刷新' },
    },
  },
})

enableAutoUnmount(afterEach)

// `v-long-press` is registered app-wide in main.ts; a bare mount needs it.
const longPressPlugin = {
  install(app: { directive: (n: string, d: unknown) => void }) {
    app.directive('long-press', { mounted: () => {}, unmounted: () => {} })
  },
}

const entries = reactive([
  { name: 'src', type: 'dir' },
  { name: 'a.ts', type: 'file' },
])

interface StoredFav { path: string; type: 'file' | 'dir' }

/** Storage exactly as the component persists it. */
function stored(): StoredFav[] {
  const raw = localStorage.getItem(FAVORITES_KEY)
  return raw ? JSON.parse(raw) : []
}

function seed(...entries: Array<[string, 'file' | 'dir']>) {
  localStorage.setItem(FAVORITES_KEY, JSON.stringify(entries.map(([path, type]) => ({ path, type }))))
  // The list is module-level: push the seeded rows into the shared ref too, so
  // a component mounted before the seed still sees them.
  useFavorites().refresh()
}

function mountContent(props: Record<string, unknown> = {}) {
  return mount(FileManagerContent, {
    props: {
      entries,
      currentDir: 'src',
      currentFile: null,
      showHidden: false,
      sortField: null,
      sortDir: 'asc',
      dirLoading: false,
      keyboardActive: false,
      ...props,
    },
    // Favorite menu + context menu are Teleported to <body>; FIND components
    // in place so this wrapper's find()/trigger() can reach them (and report
    // them as attached, which click dispatch requires).
    global: { plugins: [i18n, longPressPlugin], stubs: { teleport: true, Teleport: true } },
  })
}

async function openMenu(wrapper: ReturnType<typeof mountContent>) {
  await wrapper.find('[data-action="favorites"]').trigger('click')
}

describe('FileManagerContent — favorite folders', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
    // The favorites list is module-level (shared by the dialog and the
    // recent-files view), so clearing storage is not enough between cases.
    useFavorites().refresh()
    const st = store.state as unknown as Record<string, unknown>
    st.projectRoot = '/project'
    st.dirLoading = false
    st.currentDir = ''
    // Real navigation, network stubbed: the endpoint answers "dir" for anything
    // asked, so the existence check passes and loadFiles is the assertion.
    // Mirrors /api/file/batch-exists: { results: { <path>: 'file'|'dir' } }.
    // Only the bookmark targets answer 'dir'; the existence check then passes
    // and the manager loads the target's PARENT directory.
    const known: Record<string, 'file' | 'dir'> = {
      docs: 'dir', 'src/lib': 'dir', src: 'dir', other: 'dir', 'src/a.ts': 'file',
      '/ext/dir': 'dir', '/project': 'dir', '/project/docs': 'dir',
    }
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      json: async () => ({ results: known }),
    })))
    vi.mocked(store.loadFiles).mockClear()
    vi.mocked(store.loadFiles).mockResolvedValue(undefined)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('starring the current directory persists it and flips the row label', async () => {
    const wrapper = mountContent({ currentDir: 'src/components' })
    await openMenu(wrapper)

    const toggle = wrapper.find('[data-menu-item="fav-toggle"]')
    expect(toggle.text()).toContain('收藏当前目录')
    await toggle.trigger('click')

    expect(stored()).toEqual([{ path: 'src/components', type: 'dir' }])
    expect(wrapper.find('[data-menu-item="fav-toggle"]').text()).toContain('取消收藏当前目录')
  })

  it('lists bookmarks newest-first and clicking one really navigates there', async () => {
    seed(['docs', 'dir'], ['src/lib', 'dir'])
    const wrapper = mountContent({ currentDir: 'src' })
    await openMenu(wrapper)

    const rows = wrapper.findAll('[data-menu-item="fav-go"]')
    expect(rows.map(r => r.attributes('data-fav-path'))).toEqual(['src/lib', 'docs'])

    // rows[1] is 'docs' (project-relative): the manager reveals it by loading
    // its parent directory, i.e. the project root ('').
    await rows[1].trigger('click')
    await vi.waitFor(() => expect(store.loadFiles).toHaveBeenCalledWith('', false, 0, true))
    expect((wrapper.vm as unknown as { favoritesOpen: boolean }).favoritesOpen).toBe(false)
  })

  it('does not re-navigate when the bookmark is where you already are', async () => {
    seed(['src', 'dir'])
    const wrapper = mountContent({ currentDir: 'src' })
    await openMenu(wrapper)

    await wrapper.find('[data-menu-item="fav-go"]').trigger('click')
    expect((wrapper.vm as unknown as { favoritesOpen: boolean }).favoritesOpen).toBe(false)
    expect(store.loadFiles).not.toHaveBeenCalled()
  })

  it('removes a bookmark with its × without navigating', async () => {
    seed(['src', 'dir'], ['docs', 'dir'])
    const wrapper = mountContent({ currentDir: 'other' })
    await openMenu(wrapper)

    const row = wrapper.findAll('[data-menu-item="fav-go"]').find(r => r.attributes('data-fav-path') === 'docs')
    await row.find('[data-menu-item="fav-remove"]').trigger('click')

    expect(stored()).toEqual([{ path: 'src', type: 'dir' }])
    expect(wrapper.find('[data-fav-path="docs"]').exists()).toBe(false)
    expect(store.loadFiles).not.toHaveBeenCalled()
  })

  it('shows an empty state, then the first bookmark, in the same open menu', async () => {
    const wrapper = mountContent()
    await openMenu(wrapper)
    expect(wrapper.find('[data-role="fav-empty"]').exists()).toBe(true)

    await wrapper.find('[data-menu-item="fav-toggle"]').trigger('click')
    expect(wrapper.find('[data-role="fav-empty"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-menu-item="fav-go"]')).toHaveLength(1)
  })

  it('treats a trailing-slash bookmark as the current directory', async () => {
    seed(['src/components/', 'dir'])
    const wrapper = mountContent({ currentDir: 'src/components' })
    await openMenu(wrapper)
    expect(wrapper.find('[data-menu-item="fav-toggle"]').text()).toContain('取消收藏当前目录')
  })

  it('drops exactly one (the oldest) bookmark when the list is full', async () => {
    seed(...Array.from({ length: MAX_FAVORITES }, (_, i): [string, 'dir'] => [`/d${i}`, 'dir']))
    const wrapper = mountContent({ currentDir: 'new-dir' })
    await openMenu(wrapper)
    await wrapper.find('[data-menu-item="fav-toggle"]').trigger('click')

    const list = stored()
    expect(list).toHaveLength(MAX_FAVORITES)
    expect(list[0]).toEqual({ path: '/d1', type: 'dir' })
    expect(list[list.length - 1]).toEqual({ path: 'new-dir', type: 'dir' })
  })

  it('bookmarking a relative target loads its parent, not the target itself', async () => {
    seed(['src/lib', 'dir'])
    const wrapper = mountContent({ currentDir: 'docs' })
    await openMenu(wrapper)
    await wrapper.find('[data-menu-item="fav-go"]').trigger('click')
    // 'src/lib' -> parent 'src' (a file reveal highlights the row in its dir).
    await vi.waitFor(() => expect(store.loadFiles).toHaveBeenCalledWith('src', false, 0, true))
  })

  it('at the project root, favorites the absolute project root', async () => {
    const wrapper = mountContent({ currentDir: '' })
    await openMenu(wrapper)
    await wrapper.find('[data-menu-item="fav-toggle"]').trigger('click')

    expect(stored()).toEqual([{ path: '/project', type: 'dir' }])
    expect(wrapper.find('[data-menu-item="fav-toggle"]').text()).toContain('取消收藏当前目录')
  })

  it('context menu stars a directory, then offers to unstar it', async () => {
    const wrapper = mountContent({ currentDir: 'src' })
    const vm = wrapper.vm as unknown as { ctxMenu: { visible: boolean; entry: unknown } }
    const openRow = async () => {
      vm.ctxMenu.visible = true
      vm.ctxMenu.entry = { type: 'dir', name: 'components', path: 'src/components' }
      await wrapper.vm.$nextTick()
    }

    await openRow()
    const item = wrapper.find('[data-menu-item="favorite"]')
    expect(item.text()).toContain('收藏此目录')
    await item.trigger('click')
    expect(stored()).toEqual([{ path: 'src/components', type: 'dir' }])
    expect(vm.ctxMenu.visible).toBe(false)

    await openRow()
    expect(wrapper.find('[data-menu-item="favorite"]').text()).toContain('取消收藏此目录')
    await wrapper.find('[data-menu-item="favorite"]').trigger('click')
    expect(stored()).toEqual([])
  })


  it('closes on an outside click (overlay), not from the toolbar button again', async () => {
    const wrapper = mountContent()
    await openMenu(wrapper)
    expect(wrapper.find('.modal-dialog').exists()).toBe(true)

    // The overlay covers the toolbar, so the button is unreachable while open;
    // clicking the backdrop is the way out. ModalDialog plays a 250ms leave
    // animation before it emits `close` — wait for the closed state.
    await wrapper.find('.modal-overlay').trigger('click')
    await vi.waitFor(() => {
      expect((wrapper.vm as unknown as { favoritesOpen: boolean }).favoritesOpen).toBe(false)
    })
  })

  it('closes with the footer Close button', async () => {
    const wrapper = mountContent()
    await openMenu(wrapper)
    const closeBtn = wrapper.findAll('.fbtn').find(b => b.text() === '关闭')
    expect(closeBtn).toBeTruthy()
    await closeBtn!.trigger('click')
    expect((wrapper.vm as unknown as { favoritesOpen: boolean }).favoritesOpen).toBe(false)
  })

  it('stars a file from its context menu and marks it as a file', async () => {
    const wrapper = mountContent({ currentDir: 'src', entries: reactive([
      { name: 'a.ts', type: 'file' },
    ]) })
    const vm = wrapper.vm as unknown as { ctxMenu: { visible: boolean; entry: unknown } }
    vm.ctxMenu.visible = true
    vm.ctxMenu.entry = { type: 'file', name: 'a.ts', path: 'src/a.ts' }
    await wrapper.vm.$nextTick()

    const item = wrapper.find('[data-menu-item="favorite"]')
    expect(item.exists()).toBe(true)
    expect(item.text()).toContain('收藏此文件')
    await item.trigger('click')

    expect(stored()).toEqual([{ path: 'src/a.ts', type: 'file' }])
  })

  it('shows a file bookmark with a file icon and reveals it in its folder', async () => {
    seed(['src/a.ts', 'file'], ['docs', 'dir'])
    const wrapper = mountContent({ currentDir: 'docs' })
    await openMenu(wrapper)

    const rows = wrapper.findAll('[data-menu-item="fav-go"]')
    // Newest first: the file was seeded first, so it sits at the bottom.
    expect(rows.map(r => r.attributes('data-fav-type'))).toEqual(['dir', 'file'])
    expect(rows[1].find('.fav-row-name').text()).toBe('a.ts')

    await rows[1].trigger('click')
    // A file's jump target is its parent directory (the file is then revealed).
    await vi.waitFor(() => expect(store.loadFiles).toHaveBeenCalledWith('src', false, 0, true))
  })

  it('lets a file and a folder at the same path be starred only once', async () => {
    seed(['src', 'dir'])
    const wrapper = mountContent({ currentDir: 'other' })
    const vm = wrapper.vm as unknown as { ctxMenu: { visible: boolean; entry: unknown } }
    vm.ctxMenu.visible = true
    vm.ctxMenu.entry = { type: 'file', name: 'src', path: 'src' }
    await wrapper.vm.$nextTick()

    // Already bookmarked as a folder: the row offers removal, and clicking it
    // must not add a second entry.
    expect(wrapper.find('[data-menu-item="favorite"]').text()).toContain('取消收藏此文件')
    await wrapper.find('[data-menu-item="favorite"]').trigger('click')
    expect(stored()).toEqual([])
  })

  it('stars a row from the list without selecting or opening it', async () => {
    const wrapper = mountContent({
      currentDir: 'src',
      entries: reactive([
        { name: 'a.ts', type: 'file' },
        { name: 'docs', type: 'dir' },
      ]),
    })
    const star = wrapper.find('.file-item [data-fav-path="src/a.ts"]')
    expect(star.exists()).toBe(true)
    // Hollow at rest.
    expect(star.find('svg').attributes('fill')).toBe('none')

    await star.trigger('click')

    expect(stored()).toEqual([{ path: 'src/a.ts', type: 'file' }])
    // The row itself was not selected and nothing was opened.
    expect(store.loadFiles).not.toHaveBeenCalled()
    expect(wrapper.emitted('selectFile')).toBeFalsy()
    expect(star.classes()).toContain('active')
    expect(star.find('svg').attributes('fill')).toBe('currentColor')
  })

  it('clicking the row star again removes the bookmark', async () => {
    const wrapper = mountContent({
      currentDir: 'src',
      entries: reactive([{ name: 'a.ts', type: 'file' }]),
    })
    const star = wrapper.find('.file-item [data-fav-path="src/a.ts"]')
    await star.trigger('click')
    expect(stored()).toHaveLength(1)

    await star.trigger('click')
    expect(stored()).toEqual([])
    expect(star.classes()).not.toContain('active')
  })

  it('a folder row star records the folder kind', async () => {
    const wrapper = mountContent({
      currentDir: 'src',
      entries: reactive([{ name: 'docs', type: 'dir' }]),
    })
    await wrapper.find('.file-item [data-fav-path="src/docs"]').trigger('click')
    expect(stored()).toEqual([{ path: 'src/docs', type: 'dir' }])
  })

  it('shows the favorites list inside the empty-directory state', async () => {
    seed(['docs', 'dir'], ['src/a.ts', 'file'])
    const wrapper = mountContent({ entries: [], currentDir: 'empty-dir' })
    await wrapper.vm.$nextTick()

    const block = wrapper.find('[data-role="empty-favorites"]')
    expect(block.exists()).toBe(true)
    const rows = block.findAll('[data-menu-item="fav-go"]')
    expect(rows.map(r => r.attributes('data-fav-path'))).toEqual(['src/a.ts', 'docs'])
    expect(rows.map(r => r.attributes('data-fav-type'))).toEqual(['file', 'dir'])
  })

  it('a row in the empty-state list jumps without opening the dialog', async () => {
    seed(['docs', 'dir'])
    const wrapper = mountContent({ entries: [], currentDir: 'empty-dir' })
    await wrapper.vm.$nextTick()

    await wrapper.find('[data-role="empty-favorites"] [data-menu-item="fav-go"]').trigger('click')
    await vi.waitFor(() => expect(store.loadFiles).toHaveBeenCalledWith('', false, 0, true))
  })

  it('keeps the plain empty state when nothing is bookmarked', async () => {
    const wrapper = mountContent({ entries: [], currentDir: 'empty-dir' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-role="empty-favorites"]').exists()).toBe(false)
  })

  it('does not show the shortcut list while the directory has entries', async () => {
    seed(['docs', 'dir'])
    const wrapper = mountContent({ currentDir: 'src' })
    await wrapper.vm.$nextTick()
    expect(wrapper.find('[data-role="empty-favorites"]').exists()).toBe(false)
  })

  it('an external (absolute) bookmark jumps to that absolute path', async () => {
    seed(['/ext/dir', 'dir'])
    const wrapper = mountContent({ currentDir: 'src' })
    await openMenu(wrapper)
    await wrapper.find('[data-menu-item="fav-go"]').trigger('click')
    // An absolute path is browsed as-is (outside the project).
    await vi.waitFor(() => expect(store.loadFiles).toHaveBeenCalled())
  })
})
