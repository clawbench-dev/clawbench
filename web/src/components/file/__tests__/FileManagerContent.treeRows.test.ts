/**
 * Tree mode must show the same right-hand row columns as the list view
 * (last-modified time + bookmark star), and the view-mode button must state
 * the mode it is currently in.
 */
import { describe, expect, it, vi } from 'vitest'
import { flushPromises } from '@vue/test-utils'
import { mocks, mountContent } from './fileManagerContent.setup'

const MODIFIED = '2025-03-04T12:00:00Z'
const TREE_FILES = ['web/src/main.ts', 'README.md']

function dirItems(path: string) {
  const prefix = path ? path + '/' : ''
  const items: Array<{ name: string; type: string; size: number; modified: string }> = []
  const seen = new Set<string>()
  for (const f of TREE_FILES) {
    if (!f.startsWith(prefix)) continue
    const rest = f.slice(prefix.length)
    const seg = rest.split('/')[0]
    if (seen.has(seg)) continue
    seen.add(seg)
    items.push({ name: seg, type: rest.includes('/') ? 'dir' : 'file', size: 10, modified: MODIFIED })
  }
  return items
}

/** The whole subtree as `/api/dir/tree` returns it (children inlined). */
const BULK_ITEMS = [
  {
    name: 'web',
    type: 'dir',
    modified: MODIFIED,
    children: [
      {
        name: 'src',
        type: 'dir',
        modified: MODIFIED,
        children: [{ name: 'main.ts', type: 'file', size: 10, modified: MODIFIED }],
      },
    ],
  },
  { name: 'README.md', type: 'file', size: 10, modified: MODIFIED },
]

function stubTreeFetch(bulk: { truncated: boolean; count?: number } = { truncated: false }) {
  vi.stubGlobal('fetch', vi.fn(async (url) => {
    const u = String(url)
    if (u.startsWith('/api/dir/tree?')) {
      const max = Number((u.split('max=')[1] || '').split('&')[0]) || 0
      const count = bulk.count ?? (bulk.truncated ? 3000 : 4)
      return {
        ok: true,
        json: async () => ({
          items: bulk.truncated || (max > 0 && count > max) ? [] : BULK_ITEMS,
          count,
          truncated: bulk.truncated || (max > 0 && count > max),
        }),
      }
    }
    if (u.startsWith('/api/dir?')) {
      const p = decodeURIComponent((u.split('path=')[1] || ''))
      return { ok: true, json: async () => ({ items: dirItems(p) }) }
    }
    return { ok: true, json: async () => ({ files: [] }) }
  }))
}

async function mountTreeView(bulk?: { truncated: boolean; count?: number }) {
  stubTreeFetch(bulk)
  mocks.mockLocalConfig.fileView = 'tree'
  const wrapper = mountContent()
  await flushPromises()
  return wrapper
}

describe('FileManagerContent — tree row columns', () => {
  it('shows size · modified time and the bookmark star on a tree file leaf', async () => {
    const wrapper = await mountTreeView()
    const leaf = wrapper.find('.file-tree .ft-leaf[data-path="README.md"]')
    expect(leaf.exists()).toBe(true)
    const meta = leaf.find('.file-meta')
    expect(meta.text()).toContain('10 B')
    expect(meta.text()).toContain('·')
    // A date (today → HH:mm, otherwise MM/DD) — not the empty string the tree
    // used to render, and not just the size.
    expect(meta.text().replace('10 B · ', '').length).toBeGreaterThan(0)
    expect(leaf.find('.file-fav-btn').exists()).toBe(true)
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('shows the modified time and the bookmark star on a tree directory row', async () => {
    const wrapper = await mountTreeView()
    const dir = wrapper.find('.file-tree .ftv-dir-row[data-path="web"]')
    expect(dir.exists()).toBe(true)
    expect(dir.find('.file-meta').exists()).toBe(true)
    expect(dir.find('.file-meta').text().length).toBeGreaterThan(0)
    expect(dir.find('.file-fav-btn').exists()).toBe(true)
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('clicking the star on a directory row bookmarks it without toggling the folder', async () => {
    const wrapper = await mountTreeView()
    const dir = wrapper.find('.file-tree .ftv-dir-row[data-path="web"]')
    expect(dir.attributes('aria-expanded')).toBe('false')
    await dir.find('.file-fav-btn').trigger('click')
    await flushPromises()
    expect(dir.attributes('aria-expanded')).toBe('false')
    expect(dir.find('.file-fav-btn').classes()).toContain('active')
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('the expand-all button opens every folder and then offers collapse', async () => {
    const wrapper = await mountTreeView()
    expect(wrapper.find('.file-tree .ftv-dir-row[data-path="web"]').attributes('aria-expanded')).toBe('false')
    const btn = wrapper.findAll('.toolbar-btn')
      .find(b => (b.attributes('title') || '') === '展开全部目录')
    expect(btn, 'expand-all button must exist in tree mode').toBeTruthy()
    await btn!.trigger('click')
    await flushPromises()
    await flushPromises()
    expect(wrapper.find('.file-tree .ftv-dir-row[data-path="web"]').attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('.file-tree .ftv-dir-row[data-path="web/src"]').attributes('aria-expanded')).toBe('true')

    const collapse = wrapper.findAll('.toolbar-btn')
      .find(b => (b.attributes('title') || '') === '折叠全部目录')
    expect(collapse, 'button must offer collapse after expanding').toBeTruthy()
    await collapse!.trigger('click')
    await flushPromises()
    expect(wrapper.find('.file-tree .ftv-dir-row[data-path="web"]').attributes('aria-expanded')).toBe('false')
    expect(wrapper.findAll('.toolbar-btn').some(b => (b.attributes('title') || '') === '展开全部目录')).toBe(true)
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('disables expand-all when the tree is bigger than the limit', async () => {
    const wrapper = await mountTreeView({ truncated: true, count: 500 })
    const btn = wrapper.findAll('.toolbar-btn')
      .find(b => (b.attributes('title') || '') === '文件太多（超过 500 项），不能全部展开')
    expect(btn, 'blocked button must explain why').toBeTruthy()
    expect(btn!.attributes('disabled')).toBeDefined()
    await btn!.trigger('click')
    await flushPromises()
    // Nothing expanded, nothing fetched beyond the probe.
    expect(wrapper.find('.file-tree .ftv-dir-row[data-path="web"]').attributes('aria-expanded')).toBe('false')
    // The probe asks the server for the configured limit (default 500).
    const probe = vi.mocked(fetch).mock.calls.map(c => String(c[0])).find(u => u.startsWith('/api/dir/tree?'))
    expect(probe).toContain('max=500')
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('re-probes and blocks when the limit setting is lowered', async () => {
    const wrapper = await mountTreeView()
    expect(wrapper.findAll('.toolbar-btn').some(b => (b.attributes('title') || '') === '展开全部目录')).toBe(true)

    // The limit is a setting; the open tree must follow it without a reload.
    mocks.mockLocalConfigProxy.current!.fileTreeExpandLimit = 2
    await flushPromises()
    const blocked = wrapper.findAll('.toolbar-btn')
      .find(b => (b.attributes('title') || '') === '文件太多（超过 2 项），不能全部展开')
    expect(blocked, 'button must follow the configured limit').toBeTruthy()
    expect(blocked!.attributes('disabled')).toBeDefined()
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('the collapse-all button closes every folder in a search-results tree', async () => {
    // Search results open fully by default, so "collapse all" must record an
    // explicit closed state — clearing the map would fall back to "expanded"
    // and the button would appear dead.
    const wrapper = await mountTreeView()
    mocks.searchState.results = [
      { name: 'main.ts', path: 'web/src/main.ts', type: 'file', matchedIndices: [0] },
    ]
    wrapper.vm._setSearchQuery('main')
    await flushPromises()
    const dir = () => wrapper.find('.file-tree .ftv-dir-row[data-path="web"]')
    expect(dir().attributes('aria-expanded')).toBe('true')
    const btn = wrapper.findAll('.toolbar-btn')
      .find(b => (b.attributes('title') || '') === '折叠全部目录')
    expect(btn, 'collapse-all button must exist').toBeTruthy()
    await btn!.trigger('click')
    await flushPromises()
    expect(dir().attributes('aria-expanded')).toBe('false')
    wrapper.unmount()
    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — view mode button state', () => {
  it('renders the glyph of the mode currently on and names the next mode in the title', async () => {
    stubTreeFetch()
    mocks.mockLocalConfig.fileView = 'list'
    const wrapper = mountContent()
    const btn = () => wrapper.find('.toolbar-btn[data-view-mode]')
    expect(btn().attributes('data-view-mode')).toBe('list')
    expect(btn().find('svg').classes()).toContain('lucide-layout-list')
    expect(btn().attributes('title')).toContain('图标视图')

    await btn().trigger('click')
    expect(btn().attributes('data-view-mode')).toBe('grid')
    expect(btn().find('svg').classes()).toContain('lucide-layout-grid')

    await btn().trigger('click')
    expect(btn().attributes('data-view-mode')).toBe('tree')
    expect(btn().find('svg').classes()).toContain('lucide-network')

    wrapper.unmount()
    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — archive row in tree view', () => {
  // The tree renders from its own node list, not from displayEntries, so the
  // context menu's `entryByPath` lookup finds nothing there. The archive flags
  // have to come from the tree node too, or 解压 never appears in tree mode.
  const TREE_WITH_ARCHIVE = [
    { name: 'bundle.zip', type: 'dir', archive: true, modified: MODIFIED },
    { name: 'README.md', type: 'file', size: 10, modified: MODIFIED },
  ]

  it('offers 解压 when right-clicking an archive row in tree mode', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url) => {
      const u = String(url)
      if (u.startsWith('/api/dir/tree?')) {
        return { ok: true, json: async () => ({ items: TREE_WITH_ARCHIVE, count: 2, truncated: false }) }
      }
      if (u.startsWith('/api/dir?')) {
        return { ok: true, json: async () => ({ items: TREE_WITH_ARCHIVE }) }
      }
      return { ok: true, json: async () => ({ files: [] }) }
    }))
    mocks.mockLocalConfig.fileView = 'tree'
    const wrapper = mountContent()
    await flushPromises()

    // Right-click on the row's NAME: only the icon and the name are the
    // entry's hit zone (the rest of the row is background, like Explorer).
    const rowName = wrapper.find('.file-tree .ftv-dir-row[data-path="bundle.zip"] .ftdr-dir-name')
    expect(rowName.exists()).toBe(true)
    await rowName.trigger('contextmenu')
    await flushPromises()

    expect(wrapper.vm.ctxMenu.entry.archive).toBe(true)
    expect(wrapper.find('[data-menu-item="extract"]').exists()).toBe(true)
    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('displays size and modified date on archive rows while plain directories show only date', async () => {
    const items = [
      { name: 'docs', type: 'dir', size: 0, modified: MODIFIED },
      { name: 'bundle.zip', type: 'dir', archive: true, size: 2048, modified: MODIFIED },
      { name: 'nodate.7z', type: 'dir', archive: true, size: 512 },
      { name: 'nosize.rar', type: 'dir', archive: true, modified: MODIFIED },
      { name: 'README.md', type: 'file', size: 10, modified: MODIFIED },
    ]
    vi.stubGlobal('fetch', vi.fn(async (url) => {
      const u = String(url)
      if (u.startsWith('/api/dir/tree?')) {
        return { ok: true, json: async () => ({ items, count: items.length, truncated: false }) }
      }
      if (u.startsWith('/api/dir?')) {
        return { ok: true, json: async () => ({ items }) }
      }
      return { ok: true, json: async () => ({ files: [] }) }
    }))
    mocks.mockLocalConfig.fileView = 'tree'
    const wrapper = mountContent()
    await flushPromises()

    const dirMeta = wrapper.find('.file-tree .ftv-dir-row[data-path="docs"] .file-meta').text()
    expect(dirMeta.length).toBeGreaterThan(0)
    expect(dirMeta).not.toContain('B')
    expect(dirMeta).not.toContain('·')

    const zipMeta = wrapper.find('.file-tree .ftv-dir-row[data-path="bundle.zip"] .file-meta').text()
    expect(zipMeta).toBe(`2.0 KB · ${dirMeta}`)

    const noDateMeta = wrapper.find('.file-tree .ftv-dir-row[data-path="nodate.7z"] .file-meta').text()
    expect(noDateMeta).toBe('512 B')

    const noSizeMeta = wrapper.find('.file-tree .ftv-dir-row[data-path="nosize.rar"] .file-meta').text()
    expect(noSizeMeta).toBe(dirMeta)

    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('keeps expanding an archive node to reveal virtual children with their sizes', async () => {
    const rootItems = [
      { name: 'bundle.zip', type: 'dir', archive: true, size: 2048, modified: MODIFIED },
    ]
    const innerItems = [
      { name: 'sub', type: 'dir', virtual: true, size: 0 },
      { name: 'inside.txt', type: 'file', virtual: true, size: 256 },
    ]
    vi.stubGlobal('fetch', vi.fn(async (url) => {
      const u = String(url)
      if (u.startsWith('/api/dir/tree?')) {
        return { ok: true, json: async () => ({ items: rootItems, count: 1, truncated: false }) }
      }
      if (u.startsWith('/api/dir?')) {
        const p = decodeURIComponent(u.split('path=')[1] || '')
        return { ok: true, json: async () => ({ items: p === 'bundle.zip' ? innerItems : rootItems }) }
      }
      return { ok: true, json: async () => ({ files: [] }) }
    }))
    mocks.mockLocalConfig.fileView = 'tree'
    const wrapper = mountContent()
    await flushPromises()

    const archiveRow = wrapper.find('.file-tree .ftv-dir-row[data-path="bundle.zip"]')
    expect(archiveRow.attributes('aria-expanded')).toBe('false')
    expect(archiveRow.find('.file-meta').text()).toContain('2.0 KB')

    await archiveRow.trigger('click')
    await flushPromises()

    expect(archiveRow.attributes('aria-expanded')).toBe('true')
    const virtualDir = wrapper.find('.file-tree .ftv-dir-row[data-path="bundle.zip/sub"]')
    expect(virtualDir.exists()).toBe(true)
    expect(virtualDir.find('.file-meta').exists()).toBe(false)

    const virtualFile = wrapper.find('.file-tree .ft-leaf[data-path="bundle.zip/inside.txt"]')
    expect(virtualFile.exists()).toBe(true)
    expect(virtualFile.find('.file-meta').text()).toBe('256 B')

    wrapper.unmount()
    vi.unstubAllGlobals()
  })

  it('keeps search result tree leaves showing file sizes while parent dirs show no size', async () => {
    const wrapper = await mountTreeView()
    mocks.searchState.results = [
      { name: 'main.ts', path: 'web/src/main.ts', type: 'file', size: 1024, modified: MODIFIED, matchedIndices: [0] },
    ]
    wrapper.vm._setSearchQuery('main')
    await flushPromises()

    const dir = wrapper.find('.file-tree .ftv-dir-row[data-path="web"]')
    expect(dir.exists()).toBe(true)
    expect(dir.find('.file-meta').exists()).toBe(false)

    const leaf = wrapper.find('.file-tree .ft-leaf[data-path="web/src/main.ts"]')
    expect(leaf.exists()).toBe(true)
    expect(leaf.find('.file-meta').text()).toContain('1.0 KB · ')

    wrapper.unmount()
    vi.unstubAllGlobals()
  })
})

describe('FileManagerContent — tree dir row right-click', () => {
  it('opens the entry menu when right-clicking a tree directory row', async () => {
    stubTreeFetch()
    mocks.mockLocalConfig.fileView = 'tree'
    const wrapper = mountContent()
    await flushPromises()

    const dirName = wrapper.find('.file-tree .ftdr-dir-name')
    expect(dirName.exists()).toBe(true)
    await dirName.trigger('contextmenu')
    await flushPromises()

    expect(wrapper.vm.ctxMenu.entry).not.toBeNull()
    expect(wrapper.vm.ctxMenu.entry.path).toBe('web')
    wrapper.unmount()
    vi.unstubAllGlobals()
  })
})
