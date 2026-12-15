import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const mockApiGet = vi.fn()
const mockApiPost = vi.fn()
const mockApiPatch = vi.fn()
const mockApiDelete = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockApiGet(...args),
  apiPost: (...args: unknown[]) => mockApiPost(...args),
  apiPatch: (...args: unknown[]) => mockApiPatch(...args),
  apiDelete: (...args: unknown[]) => mockApiDelete(...args),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The wide/narrow switch drives the rail vs chip strip; stub it so each case
// states which layout it is testing.
const mockWide = { value: false }
vi.mock('@/composables/useWideScreenLayout', () => ({
  getWideScreenState: () => ({ isWideScreen: mockWide, leftTab: { value: 'browse' }, chatCollapsed: { value: false } }),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// BottomSheet teleports to body and owns drawer-stack/back-handler module
// state; the sheet's content sits in its default slot, which is what the
// tests care about.
vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: {
    props: ['open', 'title', 'size', 'auto', 'maximized', 'panelClass', 'backEvent'],
    template: '<div v-if="open" class="bs-stub"><slot /></div>',
  },
}))

import MarketSheet from '@/components/market/MarketSheet.vue'
import i18n from '@/i18n'
import { resetMarketsCache } from '@/composables/useMarkets'


const SOURCES = [
  { id: 'official', name: '官方 MCP 注册表', type: 'mcp-registry', url: 'https://registry.modelcontextprotocol.io', builtin: true, enabled: true, has_token: false },
  { id: 'corp', name: '公司内部', type: 'mcp-registry', url: 'https://mcp.corp.example', builtin: false, enabled: true, has_token: true },
]

function item(over: Record<string, unknown> = {}) {
  return {
    source_id: 'official',
    id: 'io.github.modelcontextprotocol/filesystem',
    name: 'Filesystem',
    publisher: 'modelcontextprotocol',
    description: '读写本地文件。',
    version: '1.2.0',
    icon: '',
    installs: 1200000,
    verified: true,
    categories: ['文件'],
    ...over,
  }
}

function detail(over: Record<string, unknown> = {}) {
  return {
    ...item(),
    homepage: '',
    license: 'MIT',
    mcp: {
      transport: 'stdio',
      command: 'npx',
      args: ['-y', '@modelcontextprotocol/server-filesystem@1.2.0'],
      url: '',
      env: [{ name: 'TOKEN', required: true, secret: true, description: '', default: '' }],
      headers: [],
      tools: 11,
      tool_names: ['read_file', 'write_file'],
      suggested_name: 'filesystem',
    },
    ...over,
  }
}

/** Route GETs by URL, the way the real endpoints shape their answers. */
function routeGet(overrides: { items?: unknown[]; detail?: unknown } = {}) {
  mockApiGet.mockImplementation((url: string) => {
    if (url === '/api/markets') {
      return Promise.resolve({ mcp: { sources: SOURCES }, skills: { sources: [] }, apps: { sources: [] } })
    }
    if (url.includes('/items?')) {
      return Promise.resolve({ items: overrides.items ?? [item()], next_cursor: '' })
    }
    if (url.includes('/item?')) {
      return Promise.resolve(overrides.detail ?? detail())
    }
    return Promise.resolve({})
  })
}

function mountSheet(props: Record<string, unknown> = {}) {
  return mount(MarketSheet, {
    props: { open: true, kind: 'mcp', installedNames: [], updates: [], ...props },
    global: { plugins: [i18n] },
  })
}

describe('MarketSheet', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetMarketsCache()
    mockWide.value = false
    routeGet()
  })

  it('lists the enabled sources and marks installed rows case-insensitively', async () => {
    const wrapper = mountSheet({ installedNames: ['FILESYSTEM'] })
    await flushPromises()

    expect(wrapper.findAll('[data-source-tab]')).toHaveLength(3) // all + 2 sources
    const row = wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]')
    expect(row.exists()).toBe(true)
    expect(row.find('[data-installed]').exists()).toBe(true)
  })

  it('treats an item as installed by its install_name, not only its title', async () => {
    routeGet({ items: [item({ name: 'Brave Search', install_name: 'brave-search' })] })
    const wrapper = mountSheet({ installedNames: ['brave-search'] })
    await flushPromises()

    const row = wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]')
    expect(row.find('[data-installed]').exists()).toBe(true)
  })

  it('seeds the MCP install name from install_name when no suggestion is given', async () => {
    const d = detail()
    d.mcp = { ...d.mcp!, suggested_name: '' }
    Object.assign(d, { name: 'Brave Search', install_name: 'brave-search' })
    routeGet({ detail: d })
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()
    // The name lives on the confirm view, where the clash is checked.
    await wrapper.find('[data-detail-install]').trigger('click')

    expect((wrapper.find('[data-install-name]').element as HTMLInputElement).value).toBe('brave-search')
  })

  it('does not offer skills-sh as a custom skill source (it is built-in only)', async () => {
    const wrapper = mountSheet({ kind: 'skills', startView: 'sources' })
    await flushPromises()
    const values = wrapper.findAll('[data-new-source-type] option').map((o) => (o.element as HTMLOptionElement).value)
    expect(values).toEqual(['claude-marketplace', 'clawbench-skill-index'])
  })

  it('requests the aggregate source by default and the chosen source after a click', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    expect(mockApiGet.mock.calls.some(([u]) => String(u).includes('source=all'))).toBe(true)

    await wrapper.find('[data-source-tab="corp"]').trigger('click')
    await flushPromises()
    expect(mockApiGet.mock.calls.some(([u]) => String(u).includes('source=corp'))).toBe(true)
  })

  it('shows the empty state with an add entry when no source is configured', async () => {
    mockApiGet.mockImplementation((url: string) => {
      if (url === '/api/markets') return Promise.resolve({ apps: { sources: [] }, skills: { sources: [] }, mcp: { sources: [] } })
      return Promise.resolve({ items: [], next_cursor: '' })
    })
    const wrapper = mountSheet({ kind: 'apps' })
    await flushPromises()

    expect(wrapper.find('[data-market-sources-empty]').exists()).toBe(true)
    expect(wrapper.find('[data-market-open]').exists()).toBe(false)
  })

  it('surfaces the server error text when browsing fails, and retries', async () => {
    mockApiGet.mockImplementation((url: string) => {
      if (url === '/api/markets') return Promise.resolve({ mcp: { sources: SOURCES } })
      if (url.includes('/items?')) return Promise.reject(new Error('连不上 official：timeout'))
      return Promise.resolve({})
    })
    const wrapper = mountSheet()
    await flushPromises()

    const err = wrapper.find('[data-market-error]')
    expect(err.exists()).toBe(true)
    expect(err.text()).toContain('连不上 official：timeout')

    routeGet()
    await err.find('button').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-market-error]').exists()).toBe(false)
  })

  it('shows what a stdio MCP server will run, and installs only after the required secret is filled', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('npx -y @modelcontextprotocol/server-filesystem@1.2.0')
    expect(wrapper.text()).toContain('read_file')

    // Detail → confirm.
    await wrapper.find('[data-detail-install]').trigger('click')
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()
    expect(mockApiPost).not.toHaveBeenCalled()

    await wrapper.find('[data-env="TOKEN"]').setValue('s3cret')
    mockApiPost.mockResolvedValueOnce({ ok: true, name: 'filesystem', version: '1.2.0', replaced: false })
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledTimes(1)
    const [url, body] = mockApiPost.mock.calls[0]
    expect(url).toBe('/api/markets/mcp/install')
    expect(body).toMatchObject({
      source_id: 'official',
      id: 'io.github.modelcontextprotocol/filesystem',
      name: 'filesystem',
      env: { TOKEN: 's3cret' },
      replace: false,
    })
    expect(wrapper.emitted('installed')).toHaveLength(1)
  })

  it('blocks install on a name clash until "replace" is ticked', async () => {
    const wrapper = mountSheet({ installedNames: ['filesystem'] })
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-detail-install]').trigger('click')

    expect(wrapper.find('[data-name-conflict]').exists()).toBe(true)
    await wrapper.find('[data-env="TOKEN"]').setValue('x')
    expect(wrapper.find('[data-confirm-install]').attributes('disabled')).toBeDefined()

    await wrapper.find('[data-install-replace]').setValue(true)
    mockApiPost.mockResolvedValueOnce({ ok: true, name: 'filesystem', version: '1.2.0', replaced: true })
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()
    expect(mockApiPost.mock.calls[0][1]).toMatchObject({ replace: true })
  })

  it('shows the server\'s install error verbatim and stays on the confirm view', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-detail-install]').trigger('click')
    await wrapper.find('[data-env="TOKEN"]').setValue('x')

    mockApiPost.mockRejectedValueOnce(new Error('runner npx not found on this machine'))
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()

    expect(wrapper.find('[data-install-error]').text()).toContain('runner npx not found')
    expect(wrapper.find('[data-confirm-install]').exists()).toBe(true)
    expect(wrapper.emitted('installed')).toBeUndefined()
  })

  it("offers the server's suggested name after a 409 clash", async () => {
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-detail-install]').trigger('click')
    await wrapper.find('[data-env="TOKEN"]').setValue('x')

    const clash = Object.assign(new Error('mcp server "filesystem" already exists'), {
      status: 409,
      detail: { suggested_name: 'filesystem-2' },
    })
    mockApiPost.mockRejectedValueOnce(clash)
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()

    const use = wrapper.find('[data-use-suggested-name]')
    expect(use.exists()).toBe(true)
    expect(use.text()).toContain('filesystem-2')
    await use.trigger('click')
    expect((wrapper.find('[data-install-name]').element as HTMLInputElement).value).toBe('filesystem-2')

    mockApiPost.mockResolvedValueOnce({ ok: true, name: 'filesystem-2', version: '1.2.0', replaced: false })
    await wrapper.find('[data-confirm-install]').trigger('click')
    await flushPromises()
    expect(mockApiPost.mock.calls.at(-1)![1]).toMatchObject({ name: 'filesystem-2' })
  })

  it('adds a custom source with name/type/url and reloads the list', async () => {
    const wrapper = mountSheet({ startView: 'sources' })
    await flushPromises()

    await wrapper.find('[data-new-source-name]').setValue('公司内部')
    await wrapper.find('[data-new-source-url]').setValue('https://mcp.corp.example')
    mockApiPost.mockResolvedValueOnce({ source: { ...SOURCES[1], id: 'custom-1' } })
    await wrapper.find('[data-add-source]').trigger('click')
    await flushPromises()

    expect(mockApiPost).toHaveBeenCalledWith('/api/markets/mcp/sources', {
      name: '公司内部',
      type: 'mcp-registry',
      url: 'https://mcp.corp.example',
      token: '',
    })
    expect(wrapper.emitted('sources-changed')).toHaveLength(1)
  })

  it('offers delete only for custom sources; built-ins can be toggled instead', async () => {
    const wrapper = mountSheet({ startView: 'sources' })
    await flushPromises()

    expect(wrapper.find('[data-source-delete="official"]').exists()).toBe(false)
    expect(wrapper.find('[data-source-delete="corp"]').exists()).toBe(true)
    expect(wrapper.find('[data-source-toggle="official"]').exists()).toBe(true)
    // A custom source has no "disabled" state server-side (PATCH enabled:false
    // deletes it), so it must not offer a switch that silently deletes it.
    expect(wrapper.find('[data-source-toggle="corp"]').exists()).toBe(false)
    // Built-ins reject name/url edits, so their pencil would only ever fail.
    expect(wrapper.find('[data-source-edit="official"]').exists()).toBe(false)
    expect(wrapper.find('[data-source-edit="corp"]').exists()).toBe(true)

    mockApiPatch.mockResolvedValueOnce({})
    await wrapper.find('[data-source-toggle="official"]').setValue(false)
    await flushPromises()
    expect(mockApiPatch).toHaveBeenCalledWith('/api/markets/mcp/sources/official', { enabled: false })
  })

  it('sends only the edited fields, and keeps the stored token when the field is empty', async () => {
    const wrapper = mountSheet({ startView: 'sources' })
    await flushPromises()

    await wrapper.find('[data-source-edit="corp"]').trigger('click')
    await wrapper.find('[data-source-edit-name]').setValue('公司市场')
    await flushPromises()
    mockApiPatch.mockResolvedValueOnce({})
    const save = wrapper.find('[data-source-row="corp"]').findAll('button').find((b) => b.attributes('class')?.includes('fbtn-primary'))
    await save!.trigger('click')
    await flushPromises()

    expect(mockApiPatch).toHaveBeenCalledWith('/api/markets/mcp/sources/corp', { name: '公司市场' })
  })

  it('builds the detail request with the opaque id in the query, not the path', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()

    const call = mockApiGet.mock.calls.find(([u]) => String(u).includes('/item?'))
    expect(call).toBeTruthy()
    const url = String(call![0])
    expect(url.startsWith('/api/markets/mcp/item?')).toBe(true)
    expect(url).toContain('source=official')
    expect(url).toContain('id=io.github.modelcontextprotocol')
  })

  it('renders an app detail whose index entry omits capabilities', async () => {
    routeGet({
      items: [item({ id: 'demo-app', name: '演示应用', source_id: 'official' })],
      detail: {
        ...item({ id: 'demo-app', name: '演示应用', source_id: 'official' }),
        app: { size: 444, sha256: 'x', capabilities: null, agents: 0, mcp: 0, skills: 0, min_platform_version: '0.100.0' },
      },
    })
    const base = mockApiGet.getMockImplementation()!
    mockApiGet.mockImplementation((url: string, ...rest: unknown[]) => {
      if (url === '/api/markets') {
        return Promise.resolve({ mcp: { sources: [] }, skills: { sources: [] }, apps: { sources: SOURCES } })
      }
      return base(url, ...rest)
    })
    const wrapper = mountSheet({ kind: 'apps' })
    await flushPromises()
    await wrapper.find('[data-item-id="demo-app"]').trigger('click')
    await flushPromises()

    // A null capabilities array must read as "no extra capability", not crash
    // the render (the server used to send null for an omitted index field).
    expect(wrapper.text()).toContain(i18n.global.t('settings.items.marketNoCapabilities'))
  })

  it('does not claim a skill has zero files before it is installed', async () => {
    routeGet({
      items: [item({ id: 'vercel-labs/skills/find-skills', name: 'find-skills', source_id: 'official' })],
      detail: {
        ...item({ id: 'vercel-labs/skills/find-skills', name: 'find-skills', source_id: 'official' }),
        skill: { files: 0, preview: '# find-skills', install_dir: '/tmp/skills/find-skills' },
      },
    })
    const base = mockApiGet.getMockImplementation()!
    mockApiGet.mockImplementation((url: string, ...rest: unknown[]) => {
      if (url === '/api/markets') {
        return Promise.resolve({ mcp: { sources: [] }, skills: { sources: SOURCES }, apps: { sources: [] } })
      }
      return base(url, ...rest)
    })
    const wrapper = mountSheet({ kind: 'skills' })
    await flushPromises()
    await wrapper.find('[data-item-id="vercel-labs/skills/find-skills"]').trigger('click')
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain(i18n.global.t('settings.items.marketSkillHintNoCount'))
    expect(text).not.toContain('共 0 个文件')
  })

  it('steps back one view on Escape, and closes only from the list', async () => {
    const wrapper = mountSheet()
    await flushPromises()
    await wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-detail-install]').exists()).toBe(true)

    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(wrapper.findAll('.market-row')).toHaveLength(1)

    document.body.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('filters as the user types, without waiting for Enter', async () => {
    vi.useFakeTimers()
    const wrapper = mountSheet()
    await flushPromises()
    const search = wrapper.find('input')
    await search.setValue('file')
    await vi.advanceTimersByTimeAsync(350)
    await flushPromises()

    const last = mockApiGet.mock.calls.at(-1)![0] as string
    expect(last).toContain('/items?')
    expect(last).toContain('q=file')
    wrapper.unmount()
    vi.useRealTimers()
  })
})

describe('MarketSheet phone row menu', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetMarketsCache()
    routeGet()
  })

  it('keeps a single "⋯" trigger on a narrow row', async () => {
    mockWide.value = false
    const wrapper = mountSheet()
    await flushPromises()
    const row = wrapper.find('[data-item-id="io.github.modelcontextprotocol/filesystem"]')
    expect(row.find('[data-row-menu]').exists()).toBe(true)
  })
})
