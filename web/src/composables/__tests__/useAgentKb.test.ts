import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises } from '@vue/test-utils'

const patchAgentFields = vi.fn(async () => {})
vi.mock('@/composables/useSettingsConfig', () => ({
  patchAgentFields: (...a: unknown[]) => patchAgentFields(...(a as [])),
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import { useAgentKb } from '@/composables/useAgentKb'

function row(over: Record<string, unknown> = {}) {
  return {
    id: 1,
    name: '产品手册',
    scope: 'global',
    description: '',
    doc_count: 3,
    selected: false,
    ...over,
  }
}

function listing(collections: unknown[], projectPath = '') {
  return { ok: true, json: async () => ({ collections, project_path: projectPath }) } as unknown as Response
}

describe('useAgentKb', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    patchAgentFields.mockResolvedValue(undefined)
  })

  it('loads the collection list for the current agent', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => listing([
      row({ id: 1, selected: true }),
      row({ id: 2, name: '项目资料', scope: 'project', selected: false }),
    ], '/home/me/project')))

    const agent = ref({ id: 'me', kbCollections: { picked: [], unpicked: [] } })
    const kb = useAgentKb(agent)
    await flushPromises()

    expect(kb.rows.value).toHaveLength(2)
    expect(kb.projectPath.value).toBe('/home/me/project')
    expect(kb.loaded.value).toBe(true)
    expect(kb.selectedCount.value).toBe(1)
    expect(fetch).toHaveBeenCalledWith('/api/agents/me/kb-collections')
  })

  it('trusts the server tick state', async () => {
    // 服务端按统一判据算 selected；前端只显示，不自己推。
    vi.stubGlobal('fetch', vi.fn(async () => listing([
      row({ id: 1, selected: true }),
      row({ id: 2, selected: false }),
    ])))
    const agent = ref({ id: 'me' })
    const kb = useAgentKb(agent)
    await flushPromises()
    expect(kb.rows.value.map((c) => c.selected)).toEqual([true, false])
  })

  it('sends the two explicit lists when unticking a collection', async () => {
    // 取消 id=2：进 unpicked，不进 picked（与后端 CollectionPicked 同构）。
    vi.stubGlobal('fetch', vi.fn(async () => listing([
      row({ id: 1, selected: true }),
      row({ id: 2, selected: true }),
    ])))
    const agent = ref({ id: 'me', kbCollections: { picked: [], unpicked: [] } })
    const kb = useAgentKb(agent)
    await flushPromises()

    await kb.toggle(2, false)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      kb_collections: { picked: [], unpicked: [2] },
    })
  })

  it('moves an id from unpicked back into picked when re-ticking', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => listing([row({ id: 2, selected: false })])))
    const agent = ref({ id: 'me', kbCollections: { picked: [], unpicked: [2] } })
    const kb = useAgentKb(agent)
    await flushPromises()

    await kb.toggle(2, true)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      kb_collections: { picked: [2], unpicked: [] },
    })
  })

  it('bulk-applies to the given ids only', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => listing([
      row({ id: 1, selected: false }),
      row({ id: 2, selected: false }),
      row({ id: 3, selected: false }),
    ])))
    const agent = ref({ id: 'me', kbCollections: { picked: [], unpicked: [] } })
    const kb = useAgentKb(agent)
    await flushPromises()

    await kb.bulk([1, 2], true)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      kb_collections: { picked: [1, 2], unpicked: [] },
    })
  })

  it('ignores a stale response after switching agents', async () => {
    // 切换智能体时，旧请求的结果不能画到新智能体上。
    let resolveFirst: (r: Response) => void = () => {}
    const first = new Promise<Response>((res) => { resolveFirst = res })
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => first)
      .mockImplementationOnce(async () => listing([row({ id: 9, name: '新智能体的库', selected: true })]))
    vi.stubGlobal('fetch', fetchMock)

    const agent = ref({ id: 'old' })
    const kb = useAgentKb(agent)
    agent.value = { id: 'new' } as never
    await flushPromises()
    expect(kb.rows.value).toHaveLength(1)
    expect(kb.rows.value[0].id).toBe(9)

    // 旧请求这时才回来，不能覆盖。
    resolveFirst(listing([row({ id: 1, name: '旧智能体的库', selected: true })]))
    await flushPromises()
    expect(kb.rows.value).toHaveLength(1)
    expect(kb.rows.value[0].id).toBe(9)
  })

  it('keeps the save error visible after reloading the list', async () => {
    // 保存失败 → 重新读列表让勾选框回到服务端状态，但错误提示不能被
    // load() 的「清错误」顺手抹掉（否则用户只看到勾选框悄悄弹回去）。
    vi.stubGlobal('fetch', vi.fn(async () => listing([row({ id: 1, selected: true })])))
    patchAgentFields.mockRejectedValueOnce(new Error('网络断了'))

    const agent = ref({ id: 'me', kbCollections: { picked: [], unpicked: [] } })
    const kb = useAgentKb(agent)
    await flushPromises()

    await kb.toggle(1, false)
    expect(kb.error.value).toContain('网络断了')
  })
})
