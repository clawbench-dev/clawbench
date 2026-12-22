import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { useLazyFileTree } from '@/composables/useLazyFileTree'

interface Item {
  name: string
  type: string
  size?: number
  modified?: string
  archive?: boolean
  virtual?: boolean
}

/** Stub /api/dir so each ?path= returns the mapped direct children. */
function mockDir(map: Record<string, Item[]>, ok = true) {
  const calls: string[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    calls.push(String(url))
    const p = decodeURIComponent(String(url).split('path=')[1] || '')
    return { ok, json: async () => ({ items: map[p] || [] }) }
  }))
  return calls
}

describe('useLazyFileTree', () => {
  beforeEach(() => vi.unstubAllGlobals())

  it('loads only the first level; directories start unloaded', async () => {
    mockDir({
      '': [
        { name: 'web', type: 'dir' },
        { name: 'README.md', type: 'file', size: 5 },
      ],
    })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    expect(tree.roots.value.map(n => n.name)).toEqual(['web', 'README.md'])
    const web = tree.roots.value[0]
    expect(web.isDir).toBe(true)
    expect(web.loaded).toBe(false)
    expect(web.children).toEqual([])
    expect(tree.roots.value[1].loaded).toBe(true) // files are "loaded" leaves
    expect(tree.loading.value).toBe(false)
    expect(tree.error.value).toBe('')
  })

  it('fetches children on demand and keys paths relative to the tree root', async () => {
    const calls = mockDir({
      '': [{ name: 'web', type: 'dir' }],
      web: [{ name: 'src', type: 'dir' }],
      'web/src': [{ name: 'main.ts', type: 'file', size: 1 }],
    })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const web = tree.roots.value[0]
    await tree.ensureLoaded(web)
    expect(web.loaded).toBe(true)
    expect(web.children.map(n => n.name)).toEqual(['src'])
    expect(web.children[0].path).toBe('web/src')
    // Idempotent: a second expand must not re-fetch.
    await tree.ensureLoaded(web)
    expect(calls.filter(c => c.endsWith('path=web')).length).toBe(1)
  })

  it('joins the tree root when a sub-tree directory is expanded', async () => {
    const calls = mockDir({
      docs: [{ name: 'guide', type: 'dir' }],
      'docs/guide': [{ name: 'intro.md', type: 'file', size: 2 }],
    })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('docs')
    const guide = tree.roots.value[0]
    expect(guide.path).toBe('guide')
    await tree.ensureLoaded(guide)
    // Request path is rootDir-joined, while the node path stays relative.
    expect(calls.some(c => c.includes('path=docs%2Fguide'))).toBe(true)
    expect(guide.children[0].path).toBe('guide/intro.md')
  })

  it('prunes noise directories and hidden entries when hidden is off', async () => {
    mockDir({
      '': [
        { name: 'node_modules', type: 'dir' },
        { name: '.git', type: 'dir' },
        { name: '.env', type: 'file' },
        { name: 'src', type: 'dir' },
      ],
    })
    const tree = useLazyFileTree(ref(false))
    await tree.loadRoot('')
    expect(tree.roots.value.map(n => n.name)).toEqual(['src'])
  })

  it('ignores non-lazy nodes (loaded is undefined)', async () => {
    const calls = mockDir({ '': [] })
    const tree = useLazyFileTree(ref(true))
    const plain = { path: 'x', name: 'x', isDir: true, children: [], loading: false }
    await tree.ensureLoaded(plain as never)
    expect(calls.length).toBe(0)
  })

  it('leaves a directory unloaded (and not stuck loading) when the fetch fails', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      if (String(url).includes('path=web')) return { ok: false, json: async () => ({}) }
      return { ok: true, json: async () => ({ items: [{ name: 'web', type: 'dir' }] }) }
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const web = tree.roots.value[0]
    await tree.ensureLoaded(web)
    expect(web.loaded).toBe(false)
    expect(web.loading).toBe(false)
  })

  it('clear resets the roots', async () => {
    mockDir({ '': [{ name: 'a', type: 'dir' }] })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    tree.clear()
    expect(tree.roots.value).toEqual([])
  })

  it('whenReady resolves only after the in-flight root load finishes', async () => {
    let resolveFetch!: (v: unknown) => void
    vi.stubGlobal('fetch', vi.fn(() => new Promise(r => { resolveFetch = r })))
    const tree = useLazyFileTree(ref(true))
    const load = tree.loadRoot('')
    let ready = false
    const waited = tree.whenReady().then(() => { ready = true })
    expect(ready).toBe(false)
    resolveFetch({ ok: true, json: async () => ({ items: [{ name: 'a', type: 'dir' }] }) })
    await load
    await waited
    expect(ready).toBe(true)
    expect(tree.roots.value.map(n => n.name)).toEqual(['a'])
  })

  it('shares one in-flight fetch between concurrent expand requests', async () => {
    let resolveFetch!: (v: unknown) => void
    const calls: string[] = []
    vi.stubGlobal('fetch', vi.fn((url: string) => {
      calls.push(String(url))
      if (String(url).endsWith('path=')) {
        return Promise.resolve({ ok: true, json: async () => ({ items: [{ name: 'web', type: 'dir' }] }) })
      }
      return new Promise(r => { resolveFetch = r })
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const web = tree.roots.value[0]
    const first = tree.ensureLoaded(web)
    // A second caller (the bulk expand walk) must wait for the same request,
    // not resolve early with an empty `children` and move on.
    const second = tree.ensureLoaded(web)
    let secondDone = false
    second.then(() => { secondDone = true })
    await Promise.resolve()
    expect(secondDone).toBe(false)
    expect(calls.filter(c => c.includes('path=web')).length).toBe(1)
    resolveFetch({ ok: true, json: async () => ({ items: [{ name: 'src', type: 'dir' }] }) })
    await Promise.all([first, second])
    expect(web.loaded).toBe(true)
    expect(web.children.map(n => n.name)).toEqual(['src'])
  })

  it('fetchFullTree returns the whole subtree with every folder already loaded', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      if (String(url).startsWith('/api/dir/tree?')) {
        return {
          ok: true,
          json: async () => ({
            items: [
              { name: 'web', type: 'dir', children: [
                { name: 'src', type: 'dir', children: [{ name: 'main.ts', type: 'file', size: 3 }] },
              ] },
              { name: 'README.md', type: 'file', size: 5 },
            ],
            count: 4,
            truncated: false,
          }),
        }
      }
      return { ok: true, json: async () => ({ items: [{ name: 'web', type: 'dir' }] }) }
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('docs')
    const bulk = await tree.fetchFullTree(3000)
    expect(bulk.count).toBe(4)
    expect(bulk.truncated).toBe(false)
    const web = bulk.nodes[0]
    expect(web.path).toBe('web')
    expect(web.loaded).toBe(true)
    expect(web.children[0].path).toBe('web/src')
    expect(web.children[0].children[0].path).toBe('web/src/main.ts')
    expect(bulk.nodes[1].loaded).toBe(true)

    tree.replaceRoots(bulk.nodes)
    expect(tree.roots.value.map(n => n.path)).toEqual(['web', 'README.md'])
  })

  it('currentEpoch advances on loadRoot and clear (bulk loads can abort)', async () => {
    mockDir({ '': [] })
    const tree = useLazyFileTree(ref(true))
    const e0 = tree.currentEpoch()
    await tree.loadRoot('')
    const e1 = tree.currentEpoch()
    expect(e1).toBeGreaterThan(e0)
    tree.clear()
    expect(tree.currentEpoch()).toBeGreaterThan(e1)
  })

  it('preserves size on archive directory nodes while omitting it on plain directories', async () => {
    mockDir({
      '': [
        { name: 'docs', type: 'dir', size: 0 },
        { name: 'bundle.zip', type: 'dir', archive: true, size: 2048, modified: '2025-03-04T12:00:00Z' },
        { name: 'README.md', type: 'file', size: 128 },
      ],
      'bundle.zip': [
        { name: 'nested', type: 'dir', virtual: true, size: 0 },
        { name: 'inside.txt', type: 'file', virtual: true, size: 64 },
      ],
    })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const [docs, archive, readme] = tree.roots.value

    expect(docs.isDir).toBe(true)
    expect(docs.size).toBeUndefined()
    expect(docs.file).toBeUndefined()

    expect(archive.isDir).toBe(true)
    expect(archive.archive).toBe(true)
    expect(archive.size).toBe(2048)
    expect(archive.file).toBeUndefined()

    expect(readme.isDir).toBe(false)
    expect(readme.size).toBe(128)
    expect(readme.file?.size).toBe(128)

    // Expanding an archive keeps working and populates virtual children.
    await tree.ensureLoaded(archive)
    expect(archive.loaded).toBe(true)
    expect(archive.children.map(n => n.name)).toEqual(['nested', 'inside.txt'])
    expect(archive.children[0].size).toBeUndefined()
    expect(archive.children[0].virtual).toBe(true)
    expect(archive.children[1].size).toBe(64)
    expect(archive.children[1].file?.size).toBe(64)
  })

  it('preserves archive size in fetchFullTree bulk responses and omits plain directory size', async () => {
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      if (String(url).startsWith('/api/dir/tree?')) {
        return {
          ok: true,
          json: async () => ({
            items: [
              { name: 'docs', type: 'dir', size: 0, children: [] },
              {
                name: 'bundle.7z',
                type: 'dir',
                archive: true,
                size: 4096,
                modified: '2025-03-04T12:00:00Z',
                children: [{ name: 'a.txt', type: 'file', virtual: true, size: 32 }],
              },
            ],
            count: 3,
            truncated: false,
          }),
        }
      }
      return { ok: true, json: async () => ({ items: [] }) }
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const bulk = await tree.fetchFullTree(3000)

    const [docs, archive] = bulk.nodes
    expect(docs.size).toBeUndefined()
    expect(archive.isDir).toBe(true)
    expect(archive.archive).toBe(true)
    expect(archive.size).toBe(4096)
    expect(archive.file).toBeUndefined()
    expect(archive.children[0].size).toBe(32)
    expect(archive.children[0].file?.size).toBe(32)
  })
})
