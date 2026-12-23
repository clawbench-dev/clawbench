import { beforeEach, describe, expect, it, vi } from 'vitest'

// The renderer list is fetched once and cached, so the fetch is the thing under
// test: mocked here, asserted per case.
vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
}))

import { apiGet } from '@/utils/api'
import {
  cardBinding,
  getCardSpec,
  getRendererByBinding,
  invalidateRenderers,
  loadRenderers,
  renderersEpoch,
  renderersLoaded,
  resolveCardDecl,
  resolveToolRenderer,
  toolBinding,
} from '@/utils/renderers'

const CARD_ENTRY = {
  binding: 'card:todo',
  tag: 'todo',
  app: 'todo-app',
  title: '待办',
  icon: 'clock',
  entry: 'card.js',
  presentation: 'inline',
  attributes: [{ name: 'id', required: true, type: 'number' }],
}

const TOOL_ENTRY = {
  binding: 'tool:acme/deploy',
  app: 'acme-app',
  presentation: 'expand',
  entry: 'deploy-tool.js',
  version: '17',
}

const WILDCARD_ENTRY = {
  binding: 'tool:acme/*',
  app: 'acme-app',
  presentation: 'inline',
  entry: 'tool.js',
}

/** A promise plus its resolver, for the "old response must not win" case. */
function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => { resolve = r })
  return { promise, resolve }
}

describe('renderers — 加载与缓存', () => {
  beforeEach(() => {
    vi.mocked(apiGet).mockReset()
    invalidateRenderers()
  })

  it('从 /api/apps/_renderers 拉清单并按 binding 建索引', async () => {
    vi.mocked(apiGet).mockResolvedValue({ renderers: [CARD_ENTRY, TOOL_ENTRY, WILDCARD_ENTRY] })
    expect(renderersLoaded()).toBe(false)

    const index = await loadRenderers()

    expect(apiGet).toHaveBeenCalledWith('/api/apps/_renderers')
    expect([...index.keys()].sort()).toEqual(['card:todo', 'tool:acme/*', 'tool:acme/deploy'])
    expect(renderersLoaded()).toBe(true)
    expect(getRendererByBinding('card:todo')).toMatchObject({ tag: 'todo', app: 'todo-app' })
    expect(getRendererByBinding('tool:acme/deploy')).toMatchObject({ app: 'acme-app' })
  })

  it('第二次调用直接用缓存，不再发请求', async () => {
    vi.mocked(apiGet).mockResolvedValue({ renderers: [CARD_ENTRY] })
    await loadRenderers()
    await loadRenderers()
    expect(vi.mocked(apiGet)).toHaveBeenCalledTimes(1)
  })

  it('invalidateRenderers 让 epoch 前进并重新拉一次', async () => {
    vi.mocked(apiGet).mockResolvedValue({ renderers: [CARD_ENTRY] })
    await loadRenderers()
    const epochBefore = renderersEpoch.value

    invalidateRenderers()

    expect(renderersEpoch.value).toBe(epochBefore + 1)
    expect(renderersLoaded()).toBe(false)
    expect(getCardSpec('todo')).toBeNull()

    vi.mocked(apiGet).mockResolvedValue({ renderers: [] })
    await loadRenderers()
    expect(vi.mocked(apiGet)).toHaveBeenCalledTimes(2)
    expect(getCardSpec('todo')).toBeNull()
  })

  it('失效之前发出的旧响应不会盖掉新缓存', async () => {
    const old = deferred<{ renderers: unknown[] }>()
    const fresh = deferred<{ renderers: unknown[] }>()
    vi.mocked(apiGet).mockReturnValueOnce(old.promise as never).mockReturnValueOnce(fresh.promise as never)

    const first = loadRenderers()
    invalidateRenderers()
    const second = loadRenderers()

    // The newer request answers first with the current list...
    fresh.resolve({ renderers: [{ ...CARD_ENTRY, tag: 'fresh', binding: 'card:fresh' }] })
    await second
    // ...and the older one, answering late, must not overwrite it.
    old.resolve({ renderers: [CARD_ENTRY] })
    await first

    expect(getCardSpec('fresh')).not.toBeNull()
    expect(getCardSpec('todo')).toBeNull()
  })

  it('没有 binding 的条目被跳过（并留一行日志）', async () => {
    vi.mocked(apiGet).mockResolvedValue({ renderers: [{ tag: 'todo', app: 'a' }, CARD_ENTRY] })
    const index = await loadRenderers()
    expect([...index.keys()]).toEqual(['card:todo'])
  })

  it('503 / 401 不算失败：缓存为空，不抛错', async () => {
    vi.mocked(apiGet).mockRejectedValue(Object.assign(new Error('off'), { status: 503 }))
    const index = await loadRenderers()
    expect(index.size).toBe(0)
    expect(renderersLoaded()).toBe(true)
    expect(getCardSpec('todo')).toBeNull()
  })

  it('其它错误也退回空表，不把聊天打挂', async () => {
    vi.mocked(apiGet).mockRejectedValue(new Error('boom'))
    const index = await loadRenderers()
    expect(index.size).toBe(0)
    expect(renderersLoaded()).toBe(true)
  })
})

describe('renderers — 按 binding 查（卡片）', () => {
  beforeEach(async () => {
    vi.mocked(apiGet).mockReset()
    invalidateRenderers()
    vi.mocked(apiGet).mockResolvedValue({ renderers: [CARD_ENTRY] })
    await loadRenderers()
  })

  it('getCardSpec 命中 card:<tag>', () => {
    expect(getCardSpec('todo')?.app).toBe('todo-app')
    expect(getCardSpec('Todo')?.tag, '大小写不敏感').toBe('todo')
  })

  it('没声明的标签、空标签都返回 null', () => {
    expect(getCardSpec('nope')).toBeNull()
    expect(getCardSpec('')).toBeNull()
  })

  it('原型上的名字不会命中原型', () => {
    for (const name of ['constructor', '__proto__', 'toString', 'hasOwnProperty']) {
      expect(getCardSpec(name), `${name} must not resolve`).toBeNull()
      expect(getRendererByBinding(cardBinding(name)), `${name} must not resolve by binding`).toBeNull()
    }
  })

  it('卡片与工具绑定互不干扰', () => {
    // A card tag that happens to be spelled like a tool binding must not be
    // reached through the tool path, and vice versa.
    expect(getRendererByBinding('tool:todo')).toBeNull()
    expect(getCardSpec('tool:acme/deploy')).toBeNull()
  })

  it('resolveCardDecl 读出呈现方式与外壳信息，缺省 inline', () => {
    expect(resolveCardDecl('todo')).toEqual({ title: '待办', icon: 'clock', presentation: 'inline' })
    expect(resolveCardDecl('nope')).toBeNull()
  })

  it('resolveCardDecl 把声明成 expand 的卡片原样读出来', async () => {
    vi.mocked(apiGet).mockResolvedValue({
      renderers: [{ ...CARD_ENTRY, presentation: 'expand' }],
    })
    invalidateRenderers()
    await loadRenderers()
    expect(resolveCardDecl('todo')?.presentation).toBe('expand')
  })
})

describe('renderers — 工具的 binding 匹配（两级 + 服务器通配兜底）', () => {
  beforeEach(async () => {
    vi.mocked(apiGet).mockReset()
    invalidateRenderers()
    vi.mocked(apiGet).mockResolvedValue({
      renderers: [
        TOOL_ENTRY,
        // A wildcard for a DIFFERENT server: it must never catch acme's tools.
        WILDCARD_ENTRY,
        { binding: 'tool:other/*', app: 'other-app', presentation: 'expand', entry: 'tool.js' },
        // A bare (built-in-style) tool entry: only a bare tool name may reach it.
        { binding: 'tool:Bash', app: 'acme-app', presentation: 'expand', entry: 'bash.js' },
      ],
    })
    await loadRenderers()
  })

  it('① tool:<server>/<tool> 优先于通配', () => {
    expect(resolveToolRenderer('mcp__acme__deploy')?.entry).toBe('deploy-tool.js')
  })

  it('② 点名的没命中时退到 tool:<server>/*', () => {
    expect(resolveToolRenderer('mcp__acme__create_todo')?.entry).toBe('tool.js')
  })

  it('Qoder 那种 "<tool> (<server> MCP Server)" 写法一样解析', () => {
    expect(resolveToolRenderer('deploy (acme MCP Server)')?.entry).toBe('deploy-tool.js')
  })

  it('带服务器的名字不会落到内置/裸名那条 tool:<name> 上', () => {
    // mcp__acme__Bash is acme's Bash, not the platform's.
    expect(resolveToolRenderer('mcp__acme__Bash')?.entry).toBe('tool.js')
    expect(resolveToolRenderer('mcp__acme__Bash')?.binding).toBe('tool:acme/*')
  })

  it('别的服务器的通配规则不会套到 acme 上', () => {
    expect(resolveToolRenderer('mcp__nobody__deploy')).toBeNull()
  })

  it('裸名只认点名的 tool:<名字>，不按服务器通配猜', () => {
    expect(resolveToolRenderer('Bash')?.binding).toBe('tool:Bash')
    // `deploy` exists only as tool:acme/deploy — a bare name has no server, so
    // applying acme's declaration would be guessing.
    expect(resolveToolRenderer('deploy')).toBeNull()
  })

  it('空名与原型上的名字都不命中', () => {
    expect(resolveToolRenderer('')).toBeNull()
    for (const name of ['constructor', '__proto__', 'toString']) {
      expect(resolveToolRenderer(name), `${name} must not resolve`).toBeNull()
    }
  })

  it('toolBinding 拼出的写法与清单接口一致', () => {
    expect(toolBinding('acme', 'deploy')).toBe('tool:acme/deploy')
    expect(toolBinding('acme', '*')).toBe('tool:acme/*')
  })
})
