import { describe, it, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'
import { useFileTreeData } from '@/composables/useFileTreeData'

function mockFiles(files: { rel: string; size?: number }[], ok = true) {
  vi.stubGlobal('fetch', vi.fn(async () => ({
    ok,
    json: async () => ({ files }),
  })))
}

describe('useFileTreeData', () => {
  beforeEach(() => vi.unstubAllGlobals())

  it('loads files and folds them into a tree', async () => {
    mockFiles([
      { rel: 'web/src/main.ts', size: 10 },
      { rel: 'README.md', size: 5 },
    ])
    const tree = useFileTreeData(ref(true))
    await tree.load('')
    expect(tree.roots.value.map(n => n.name)).toEqual(['web', 'README.md'])
    expect(tree.loading.value).toBe(false)
    expect(tree.error.value).toBe('')
  })

  it('keeps empty directories returned by the API', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      json: async () => ({
        files: [{ rel: 'src/main.ts', size: 1 }],
        dirs: [{ rel: 'src/empty' }, { rel: 'node_modules/pkg' }],
      }),
    })))
    const tree = useFileTreeData(ref(false))
    await tree.load('')
    const src = tree.roots.value.find(n => n.name === 'src')!
    expect(src.children.map(n => n.name)).toContain('empty')
    expect(tree.roots.value.map(n => n.name)).not.toContain('node_modules')
  })

  it('prunes noise directories and hidden files when hidden is off', async () => {
    mockFiles([
      { rel: 'node_modules/pkg/index.js', size: 1 },
      { rel: '.git/config', size: 1 },
      { rel: '.env', size: 1 },
      { rel: 'src/main.ts', size: 1 },
    ])
    const tree = useFileTreeData(ref(false))
    await tree.load('')
    const names = tree.roots.value.map(n => n.name)
    expect(names).toEqual(['src'])
  })

  it('keeps hidden files when hidden is on', async () => {
    mockFiles([{ rel: '.env', size: 1 }, { rel: 'src/a.ts', size: 1 }])
    const tree = useFileTreeData(ref(true))
    await tree.load('')
    expect(tree.roots.value.map(n => n.name).sort()).toEqual(['.env', 'src'])
  })

  it('keeps every file without a client-side cap (server may flag truncation)', async () => {
    const files = Array.from({ length: 5010 }, (_, i) => ({ rel: `dir/f${i}.ts`, size: 1 }))
    mockFiles(files)
    const tree = useFileTreeData(ref(true))
    await tree.load('')
    expect(tree.truncated.value).toBe(false)
    expect(tree.roots.value[0].count).toBe(5010)
  })

  it('reports a load error when the request fails', async () => {
    mockFiles([], false)
    const tree = useFileTreeData(ref(true))
    await tree.load('')
    expect(tree.error.value).toBe('loadError')
    expect(tree.loading.value).toBe(false)
  })

  it('ignores a stale response from an earlier directory', async () => {
    let resolveFirst: ((v: unknown) => void) | undefined
    vi.stubGlobal('fetch', vi.fn()
      .mockImplementationOnce(() => new Promise(res => { resolveFirst = res }))
      .mockImplementationOnce(async () => ({ ok: true, json: async () => ({ files: [{ rel: 'new.ts', size: 1 }] }) })))
    const tree = useFileTreeData(ref(true))
    const first = tree.load('old')
    const second = tree.load('new')
    resolveFirst?.({ ok: true, json: async () => ({ files: [{ rel: 'old.ts', size: 1 }] }) })
    await Promise.all([first, second])
    expect(tree.roots.value.map(n => n.name)).toEqual(['new.ts'])
  })
})
