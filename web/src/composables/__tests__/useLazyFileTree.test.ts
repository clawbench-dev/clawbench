import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { useLazyFileTree } from '@/composables/useLazyFileTree'

interface Item {
  name: string
  type: string
  size?: number
  archive?: boolean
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

  it('lists an absolute project-external directory through /api/projects', async () => {
    const calls: string[] = []
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      calls.push(String(url))
      return {
        ok: true,
        json: async () => ({ items: [{ name: 'outside.txt', type: 'file', size: 1 }] }),
      }
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('/tmp/outside')
    // /api/dir only resolves inside the project root — the flat list view
    // routes absolute paths to /api/projects, so the tree must do the same or
    // external browsing fails in tree mode only.
    expect(calls.length).toBe(1)
    expect(calls[0]).toBe('/api/projects?path=%2Ftmp%2Foutside')
    expect(tree.roots.value.map(n => n.name)).toEqual(['outside.txt'])
    expect(tree.error.value).toBe('')
  })

  it('keeps an expanded external directory absolute', async () => {
    const calls: string[] = []
    vi.stubGlobal('fetch', vi.fn(async (url: string) => {
      calls.push(String(url))
      const body = String(url).includes('%2Ftmp%2Foutside%2Fsub')
        ? [{ name: 'deep.txt', type: 'file', size: 1 }]
        : [{ name: 'sub', type: 'dir' }]
      return { ok: true, json: async () => ({ items: body }) }
    }))
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('/tmp/outside')
    const sub = tree.roots.value[0]
    await tree.ensureLoaded(sub)
    const deep = calls.find(c => c.includes('sub'))
    expect(deep).toBe('/api/projects?path=%2Ftmp%2Foutside%2Fsub')
    expect(sub.children.map(n => n.path)).toEqual(['sub/deep.txt'])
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

  it('keeps the size and archive flag of an archive node (a file on disk)', async () => {
    mockDir({
      '': [
        { name: 'bundle.zip', type: 'file', archive: true, size: 2048 },
        { name: 'plain', type: 'dir' },
      ],
    })
    const tree = useLazyFileTree(ref(true))
    await tree.loadRoot('')
    const zip = tree.roots.value[0]
    expect(zip.isDir).toBe(false)
    expect(zip.archive).toBe(true)
    expect(zip.size).toBe(2048)
    expect(zip.file?.size).toBe(2048)
    expect(tree.roots.value[1].size).toBeUndefined()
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
})
