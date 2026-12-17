import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const mockGet = vi.fn()
const mockPost = vi.fn()
const mockPut = vi.fn()
const mockPatch = vi.fn()
const mockDelete = vi.fn()

vi.mock('@/utils/api', () => ({
  apiGet: (...args: unknown[]) => mockGet(...args),
  apiPost: (...args: unknown[]) => mockPost(...args),
  apiPut: (...args: unknown[]) => mockPut(...args),
  apiPatch: (...args: unknown[]) => mockPatch(...args),
  apiDelete: (...args: unknown[]) => mockDelete(...args),
}))

const { mockAgents, mockLoadAgents } = vi.hoisted(() => ({
  mockAgents: { value: [] as Array<Record<string, unknown>> },
  mockLoadAgents: vi.fn(() => Promise.resolve()),
}))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ agents: mockAgents, loadAgents: mockLoadAgents }),
}))

// serverConfig says the general helper model is already set, so the
// 「还没配通用辅助模型」 reminder does not fire here — these tests are about the
// provider list and its own confirm flows. That reminder has its own test
// (helperModelReminderFlow); a second dialog here would make every
// `mockConfirm).toHaveBeenCalledTimes(1)` assertion count one too many.
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    serverConfig: { value: { helper_model: { provider_id: 7, model: 'gpt-4o-mini' } } },
    loadConfig: vi.fn(),
  }),
}))

const mockConfirm = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockConfirm, alert: vi.fn(), prompt: vi.fn(), state: { value: {} } }),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import ProviderSetting from '@/components/settings/ProviderSetting.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { back: '返回', close: '关闭' },
      settings: {
        items: {
          providerDesc: '模型提供商',
          agentModelSourceCustom: '自定义模型提供商',
          providerGroupOfficial: '官方 Token',
          providerEmptyCustom: '还没有自定义提供商',
          providerEmptyOfficial: '还没有官方 Token',
          providerUnused: '没有智能体在用',
          providerOfficialEndpoint: '官方端点',
          providerOfficialPickTitle: '添加官方 Token',
          providerOfficialPickHint: '选一个后端',
          providerOfficialNoBackends: '后端目录还没加载出来',
          providerOfficialAddTitle: '添加官方 Token',
          providerOfficialEditTitle: '编辑官方 Token',
          providerOfficialEnterpriseHint: '企业版要填地址',
          providerOfficialFixedEndpointHint: '只需要 Token',
          agentModelSourceOfficial: '{name} 官方 Token',
          providerName: '名称',
          providerNamePlaceholder: '例如 MiniMax',
          providerProtocol: '协议',
          providerBaseUrl: '端点地址',
          providerBaseUrlPlaceholder: 'https://api.example.com/v1',
          providerBaseUrlHint: '可留空',
          providerAuthLabel: '认证方式',
          providerKey: 'API Key',
          providerKeyKeep: '留空表示不修改',
          providerKeyStateSaved: '已保存',
          providerKeyStateMissing: '未配置',
          providerKeyReveal: '查看密钥',
          providerKeyHide: '隐藏密钥',
          providerClearKey: '清除已保存的密钥',
          providerClearKeyPending: '保存后将删除已保存的密钥',
          providerUndo: '撤销',
          providerKeySet: '已配置密钥',
          providerNoKey: '未配置密钥',
          providerNoBaseUrl: '未设置端点',
          providerUsedBy: '{count} 个智能体在用',
          providerModelCount: '{count} 个模型',
          providerNoModels: '未选择模型',
          providerDefaultModelValue: '默认 {model}',
          providerAuthAuto: '自动（推荐）',
          providerAuthUnsupported: '「{mode}」不适用于 {protocol}',
          providerPresetPlaceholder: '从预设选择',
          providerPresetTitle: '选择供应商',
          providerPresetSearch: '搜索',
          providerPresetNone: '不使用预设',
          providerPresetEmpty: '没有匹配的供应商',
          providerAdd: '添加提供商',
          providerAddTitle: '添加模型提供商',
          providerEditTitle: '编辑模型提供商',
          providerSave: '保存',
          providerCancel: '取消',
          providerEdit: '编辑',
          providerRemove: '删除',
          providerSectionConn: '连接',
          providerSectionCreds: '凭据',
          providerSectionModels: '模型',
          providerModelsLabel: '模型',
          providerModelsManage: '管理',
          providerModelsNone: '还没有选择模型',
          providerModelsSummary: '已选 {count} 个',
          providerModelsTitle: '选择可用模型',
          providerModelsDone: '完成',
          providerCreatedHint: '已创建，正在配置模型',
          providerTestConn: '测试连接',
          providerTestingConn: '测试中…',
          providerDeleteConfirm: '删除 {name}？',
          providerDeleteConfirmDetach: '删除 {name}？\n\n以下 {count} 个智能体正在引用它：\n{agents}',
          providerDeleteConfirmDetachUnnamed: '删除 {name}？有 {count} 个智能体正在引用它',
          providerTest: '测试',
          providerTesting: '测试中',
          providerTestHint: '诊断',
          providerTestOk: '连接正常，返回 {count} 个模型',
          providerTestFailed: '连接失败',
          providerCatalogUpdated: '预设目录：{date} 更新 · {count} 个厂商',
          providerCatalogMissing: '还没有预设目录',
          providerCatalogStale: '（可能已过期）',
          providerCatalogRefresh: '刷新目录',
          providerCatalogRefreshing: '刷新中',
          accountApplyTitle: '切换智能体到新提供商',
          accountApplyMessage: '要把现有的 {count} 个 {backend} 智能体都改用「{provider}」吗？',
          accountApplyConfirm: '全部切换',
          accountApplyCancel: '暂不',
          accountApplyDone: '已把 {count} 个智能体切换到「{provider}」',
          accountApplyFailed: '{count} 个智能体切换失败：{reason}',
          accountApplyButton: '应用到现有智能体',
          accountApplyNone: '所有 {backend} 智能体都已经在用这个账号了',
          accountApplyNoKey: '这个账号还没有密钥，先填好密钥再切换',
          accountApplyNoBackend: '这个账号还没关联后端，先在编辑里选一个再应用',
          accountAdd: '添加账号',
          codebuddyProtocolType: '协议类型',
          codebuddyDeploymentHint: '版本说明',
          codebuddyDeploymentPublic: '公有云账号',
          codebuddyDeploymentInternal: '中国版',
          codebuddyDeploymentIOA: 'iOA 版',
          codebuddyDeploymentDedicated: '专享版（企业域名）',
          codebuddyDeploymentSelfHosted: '私有化部署（企业域名）',
          codebuddyDomain: '企业域名',
          codebuddyDomainPlaceholder: 'https://your-company.example.com',
          codebuddyDomainHint: '域名说明',
          codebuddyKeyKeep: '已保存，留空表示不修改',
        },
      },
    },
  },
})

function mountSetting(providers: unknown[], catalog: unknown = {}) {
  mockGet.mockImplementation((url: string) => {
    if (url === '/api/providers') return Promise.resolve({ providers })
    if (url === '/api/providers/presets') return Promise.resolve({ presets: [{ id: 'p1', name: 'Preset One', protocol: 'openai', baseUrl: 'https://p1/v1' }] })
    if (url === '/api/catalog') return Promise.resolve(catalog)
    return Promise.resolve({})
  })
  return mount(ProviderSetting, {
    global: {
      plugins: [i18n],
      stubs: {
        // The real sheet teleports to <body>; render it inline so its fields
        // and buttons stay inside the wrapper.
        BottomSheet: {
          props: ['open', 'title'],
          template: '<div v-if="open" class="mock-dialog"><span class="mock-title">{{ title }}</span><slot name="header" /><slot /><slot name="footer" /></div>',
        },
      },
    },
  })
}

/** The dialog's own primary button — the toolbar's "add" button is also
 *  `.fbtn-primary`, so every form assertion has to be scoped to the dialog. */
function dialogSave(wrapper: ReturnType<typeof mountSetting>) {
  return wrapper.find('.mock-dialog [data-action="provider-save"]')
}

function openCreate(wrapper: ReturnType<typeof mountSetting>) {
  return wrapper.find('[data-action="provider-add"]').trigger('click')
}

function customRow(overrides: Record<string, unknown> = {}) {
  return {
    id: 1, name: 'MiniMax', protocol: 'anthropic', baseUrl: 'https://api.minimax.io/anthropic',
    authMode: 'auto', hasKey: true, agentCount: 0, ...overrides,
  }
}

function officialRow(overrides: Record<string, unknown> = {}) {
  return {
    id: 9, name: 'CodeBuddy 官方 Token', kind: 'official', protocol: 'private', backend: 'codebuddy',
    baseUrl: '', authMode: 'auto', hasKey: true, agentCount: 0, ...overrides,
  }
}

/** Create the CodeBuddy token through the picker, with `agents` already in the
 *  store, and return the mounted page once the save has settled. */
async function saveNewCodeBuddyToken(agents: Array<Record<string, unknown>>) {
  mockAgents.value = agents
  const created = {
    id: 12, name: '公司 CodeBuddy', kind: 'official', protocol: 'private', backend: 'codebuddy',
    baseUrl: '', deployment: '', authMode: 'auto', hasKey: true, agentCount: 0,
  }
  let list: unknown[] = []
  mockGet.mockImplementation((url: string) => {
    if (url === '/api/providers') return Promise.resolve({ providers: list })
    if (url === '/api/providers/presets') return Promise.resolve({ presets: [] })
    if (url === '/api/catalog') return Promise.resolve({})
    return Promise.resolve({})
  })
  mockPost.mockImplementation((url: string) => {
    if (url === '/api/providers') { list = [created]; return Promise.resolve(created) }
    return Promise.resolve({})
  })

  const wrapper = mount(ProviderSetting, {
    global: {
      plugins: [i18n],
      stubs: {
        BottomSheet: {
          props: ['open', 'title'],
          template: '<div v-if="open" class="mock-dialog"><slot /><slot name="footer" /></div>',
        },
      },
    },
  })
  await flushPromises()

  await wrapper.find('[data-action="provider-official-add"]').trigger('click')
  await flushPromises()
  await wrapper.find('[data-backend="codebuddy"]').trigger('click')
  await flushPromises()
  await wrapper.find('[data-role="account-name"]').setValue('公司 CodeBuddy')
  await wrapper.find('[data-role="account-key"]').setValue('ck-1')
  await wrapper.find('[data-action="account-save"]').trigger('click')
  await flushPromises()
  return wrapper
}

describe('ProviderSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockAgents.value = []
    mockConfirm.mockResolvedValue(true)
    mockPost.mockResolvedValue({})
    mockPut.mockResolvedValue({})
    mockPatch.mockResolvedValue({})
    mockDelete.mockResolvedValue(undefined)
    // The official-token editor's backend list and edition picker come from
    // GET /api/backends; without it there is nothing to pick.
    vi.stubGlobal('fetch', vi.fn(async () => ({
      ok: true,
      json: async () => ({
        backends: [
          {
            id: 'codebuddy',
            name: 'CodeBuddy',
            specialty: '',
            default_cmd: 'codebuddy',
            official_token: true,
            official_token_protocol: 'private',
            provider_deployments: [
              { value: '', needs_endpoint: false },
              { value: 'internal', needs_endpoint: false },
              { value: 'ioa', needs_endpoint: false },
              { value: 'cloudhosted', needs_endpoint: true },
              { value: 'selfhosted', needs_endpoint: true },
            ],
          },
          {
            id: 'claude',
            name: 'Claude Code',
            specialty: '',
            default_cmd: 'claude',
            official_token: true,
            official_token_protocol: 'anthropic',
          },
          { id: 'qoder', name: 'Qoder', specialty: '', default_cmd: 'qoder' },
        ],
      }),
    })))
  })

  it('groups the list by what the credential is, not by vendor', async () => {
    const wrapper = mountSetting([
      customRow(),
      officialRow(),
    ])
    await flushPromises()

    // No per-backend tabs: the only two kinds are "your endpoint" and "their
    // token", and they are the same two the agent's picker names.
    expect(wrapper.find('.provider-tab').exists()).toBe(false)
    expect(wrapper.find('[data-group="custom"]').text()).toContain('自定义模型提供商')
    expect(wrapper.find('[data-group="official"]').text()).toContain('官方 Token')

    expect(wrapper.findAll('[data-group="custom"] .provider-row')).toHaveLength(1)
    expect(wrapper.findAll('[data-group="official"] .provider-row')).toHaveLength(1)
    expect(wrapper.find('[data-group="official"] .provider-row').text()).toContain('CodeBuddy 官方 Token')
  })

  it('keeps an add entry in each group, empty or not', async () => {
    const wrapper = mountSetting([])
    await flushPromises()

    expect(wrapper.find('[data-group="custom"] .provider-empty').text()).toContain('还没有自定义提供商')
    expect(wrapper.find('[data-group="official"] .provider-empty').text()).toContain('还没有官方 Token')
    expect(wrapper.find('[data-action="provider-add"]').exists()).toBe(true)
    expect(wrapper.find('[data-action="provider-official-add"]').exists()).toBe(true)
  })

  it('opens the official editor for an official row and the generic form otherwise', async () => {
    const wrapper = mountSetting([customRow(), officialRow()])
    await flushPromises()

    await wrapper.find('.provider-row[data-provider-id="9"]').trigger('click')
    await flushPromises()
    // The generic form cannot express the owner backend (or the edition and
    // enterprise address), and its save would clear them.
    expect(wrapper.find('.mock-title').text()).toBe('编辑官方 Token')
    expect(wrapper.find('.provider-preset-trigger').exists()).toBe(false)

    await wrapper.find('[data-action="account-cancel"]').trigger('click')
    await wrapper.find('.provider-row[data-provider-id="1"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.mock-title').text()).toBe('编辑模型提供商')
  })

  it('keeps a private row that predates kind in the token group', async () => {
    // `kind` only exists since the split. Such a row is still an own-service
    // credential; the generic form would drop its fields and the save would be
    // refused for a missing backend.
    const wrapper = mountSetting([
      { id: 31, name: '公司旧账号', protocol: 'private', baseUrl: '', authMode: 'auto', hasKey: true, agentCount: 0 },
    ])
    await flushPromises()

    expect(wrapper.findAll('[data-group="custom"] .provider-row')).toHaveLength(0)
    const tokenRow = wrapper.find('[data-group="official"] .provider-row[data-provider-id="31"]')
    expect(tokenRow.exists()).toBe(true)
    expect(tokenRow.find('.provider-meta').text()).toContain('官方端点')

    // It cannot be saved until it names a backend, so the editor starts at the
    // backend list and adopts the choice.
    await tokenRow.trigger('click')
    await flushPromises()
    expect(wrapper.find('.mock-title').text()).toBe('添加官方 Token')
    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(true)
  })

  it('adds an official token by picking its backend first', async () => {
    const wrapper = mountSetting([])
    await flushPromises()

    await wrapper.find('[data-action="provider-official-add"]').trigger('click')
    await flushPromises()

    // The picker comes from the backend catalogue: a backend without the
    // capability is not offered, so the client carries no list of its own.
    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(true)
    expect(wrapper.find('[data-backend="claude"]').exists()).toBe(true)
    expect(wrapper.find('[data-backend="qoder"]').exists()).toBe(false)
  })

  it('shows where a provider points and who uses it, and nothing else', async () => {
    const wrapper = mountSetting([
      customRow({ agentCount: 2, models: ['MiniMax-M2', 'MiniMax-M3'], defaultModel: 'MiniMax-M2', agents: ['Writer', 'Reviewer'] }),
    ])
    await flushPromises()
    const row = wrapper.find('.provider-row[data-provider-id="1"]')

    expect(row.text()).toContain('MiniMax')
    expect(row.find('.provider-meta').text()).toBe(
      'https://api.minimax.io/anthropic · 2 个智能体在用 · 2 个模型',
    )
    expect(row.text()).toContain('已配置密钥')
    // Protocol and auth mode belong to the editor: they are what you change
    // when something is wrong, not what you scan for. The endpoint is the
    // identity, so a protocol is only visible as part of the URL.
    expect(row.find('.provider-meta').text()).not.toContain(' · anthropic')
    expect(row.text()).not.toContain('自动认证')
    expect(row.text()).not.toContain('默认 MiniMax-M2')
    // The brand tile is what makes a long list scannable.
    expect(row.find('.provider-icon-tile').exists()).toBe(true)
  })

  it('says so when a provider has no endpoint, no models or no users', async () => {
    const wrapper = mountSetting([
      customRow({ id: 2, name: 'Bare', baseUrl: '', hasKey: false, agentCount: 0, models: [] }),
    ])
    await flushPromises()
    const row = wrapper.find('.provider-row[data-provider-id="2"]')

    expect(row.text()).toContain('未设置端点')
    expect(row.text()).toContain('未选择模型')
    expect(row.text()).toContain('没有智能体在用')
    expect(row.text()).toContain('未配置密钥')
  })

  it('names an official token by its edition, or by the official endpoint', async () => {
    const wrapper = mountSetting([
      officialRow({ id: 9, deployment: 'selfhosted', baseUrl: 'https://cb.example.com', agentCount: 1 }),
      officialRow({ id: 10, name: 'Claude Code 官方 Token', protocol: 'anthropic', backend: '' }),
    ])
    await flushPromises()

    const enterprise = wrapper.find('.provider-row[data-provider-id="9"]')
    expect(enterprise.text()).toContain('私有化部署（企业域名）')
    expect(enterprise.text()).toContain('1 个智能体在用')
    // A token has no curated model list of its own.
    expect(enterprise.text()).not.toContain('个模型')

    const native = wrapper.find('.provider-row[data-provider-id="10"]')
    expect(native.text()).toContain('官方端点')
  })

  it('never renders a stored key, only the "key set" badge', async () => {
    const wrapper = mountSetting([customRow({ agentCount: 2 })])
    await flushPromises()
    expect(wrapper.text()).toContain('MiniMax')
    expect(wrapper.text()).toContain('已配置密钥')
    expect(wrapper.text()).toContain('2 个智能体在用')
    expect(wrapper.html()).not.toContain('sk-')
  })

  it('keeps the configuration form out of the list until it is opened', async () => {
    const wrapper = mountSetting([])
    await flushPromises()
    // The list page must not carry the form inline (that is what made the page
    // read as "list glued to a form").
    expect(wrapper.find('.mock-dialog').exists()).toBe(false)
    expect(wrapper.find('.provider-preset-trigger').exists()).toBe(false)

    await openCreate(wrapper)
    await flushPromises()
    expect(wrapper.find('.mock-dialog').exists()).toBe(true)
    expect(wrapper.find('.mock-dialog').text()).toContain('添加模型提供商')
  })

  it('creates a provider with the values typed in the dialog', async () => {
    mockPost.mockResolvedValue({
      id: 11, name: 'My Provider', protocol: 'anthropic', baseUrl: 'https://api.example.com/v1',
      authMode: 'auto', hasKey: true, agentCount: 0, models: [],
    })
    const wrapper = mountSetting([])
    await flushPromises()

    await openCreate(wrapper)
    await flushPromises()

    const dialog = wrapper.find('.mock-dialog')
    // Stable hooks: positional indexes silently shift when a field is inserted
    // (the key would land in the endpoint and the assertion would still pass).
    await dialog.find('[data-role="name"]').setValue('My Provider')
    await dialog.find('[data-role="base-url"]').setValue('https://api.example.com/v1')
    await dialog.find('[data-role="api-key"]').setValue('sk-secret')

    await dialogSave(wrapper).trigger('click')
    await flushPromises()

    expect(mockPost).toHaveBeenCalledWith('/api/providers', expect.objectContaining({
      name: 'My Provider',
      protocol: 'anthropic',
      baseUrl: 'https://api.example.com/v1',
      apiKey: 'sk-secret',
    }))
    // The provider exists now, so the dialog continues on the model view
    // instead of closing and making the user find the row and reopen it.
    expect(wrapper.find('.mock-dialog').exists()).toBe(true)
    expect(wrapper.find('.provider-created').exists()).toBe(true)
    expect(mockGet).toHaveBeenCalledWith('/api/providers')

    // The models view only offers a way back; the form's footer then says
    // "close" instead of "cancel", because the provider already exists.
    await wrapper.find('.provider-back').trigger('click')
    const cancel = wrapper.find('[data-action="provider-cancel"]')
    expect(cancel.text()).toBe('关闭')
    await cancel.trigger('click')
    await flushPromises()
    expect(wrapper.find('.mock-dialog').exists()).toBe(false)
  })

  it('applies a preset into the dialog and remembers its catalogue id', async () => {
    mockPost.mockResolvedValue({
      id: 12, name: 'Preset One', protocol: 'openai', baseUrl: 'https://p1/v1',
      authMode: 'auto', hasKey: true, agentCount: 0, models: [],
    })
    const wrapper = mountSetting([])
    await flushPromises()

    await openCreate(wrapper)
    await flushPromises()

    await wrapper.find('.provider-preset-trigger').trigger('click')
    await flushPromises()
    const row = wrapper.findAll('.preset-row').find(r => r.attributes('data-preset-id') === 'p1')
    expect(row).toBeDefined()
    await row!.trigger('click')
    await flushPromises()

    const dialog = wrapper.find('.mock-dialog')
    expect((dialog.find('[data-role="name"]').element as HTMLInputElement).value).toBe('Preset One')
    expect((dialog.find('[data-role="base-url"]').element as HTMLInputElement).value).toBe('https://p1/v1')

    await dialog.find('[data-role="api-key"]').setValue('sk-1')
    await dialogSave(wrapper).trigger('click')
    await flushPromises()
    expect(mockPost).toHaveBeenCalledWith('/api/providers', expect.objectContaining({
      name: 'Preset One',
      presetId: 'p1',
    }))
  })

  it('shows the catalogue age and count, and refreshes on demand', async () => {
    const wrapper = mountSetting([], {
      fetchedAt: '2026-10-31T00:00:00Z',
      providers: [{ id: 'anthropic' }, { id: 'openai' }],
      stale: false,
    })
    await flushPromises()

    // Assert the rendered sentence, not the digit: the date ("2026-…") already
    // contains a 2, so `toContain('2')` passed even when the count was 0.
    const catalog = wrapper.find('.provider-catalog-text')
    expect(catalog.text()).toContain('2 个厂商')
    const refresh = wrapper.find('.provider-catalog .icon-btn')
    expect(refresh.exists()).toBe(true)

    mockPost.mockResolvedValueOnce({})
    await refresh.trigger('click')
    await flushPromises()
    expect(mockPost).toHaveBeenCalledWith('/api/catalog', {})
  })

  it('editing opens the dialog prefilled and sends an empty apiKey (keep) unless clear is used', async () => {
    const wrapper = mountSetting([
      { id: 7, name: 'Existing', protocol: 'openai', baseUrl: 'https://x/v1', authMode: 'bearer', hasKey: true, agentCount: 0 },
    ])
    await flushPromises()

    // The whole row is the edit affordance; the two icon buttons on it stop
    // propagation, so this click cannot be mistaken for test/delete.
    await wrapper.find('.provider-row[data-provider-id="7"]').trigger('click')
    await flushPromises()

    const dialog = wrapper.find('.mock-dialog')
    expect(dialog.exists()).toBe(true)
    expect(dialog.text()).toContain('编辑模型提供商')
    expect((dialog.find('[data-role="name"]').element as HTMLInputElement).value).toBe('Existing')
    expect((dialog.find('[data-role="base-url"]').element as HTMLInputElement).value).toBe('https://x/v1')

    await dialogSave(wrapper).trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/7', expect.objectContaining({
      apiKey: '',
      clearApiKey: false,
    }))
  })

  it('keeps the dialog open with the server error when saving fails', async () => {
    const wrapper = mountSetting([])
    await flushPromises()

    mockPost.mockRejectedValueOnce(new Error('name already exists'))
    await openCreate(wrapper)
    await flushPromises()
    await wrapper.find('.mock-dialog').find('[data-role="name"]').setValue('Dup')
    await dialogSave(wrapper).trigger('click')
    await flushPromises()

    expect(wrapper.find('.mock-dialog').exists()).toBe(true)
    expect(wrapper.find('.mock-dialog').text()).toContain('name already exists')
  })

  it('turns a rejected auth mode into the sentence the form already shows', async () => {
    // The server answers ProviderInvalid + detail.field=authMode for a legacy
    // row whose mode the protocol cannot express. Its own reason names internal
    // identifiers, so the form re-words it from the values it already has.
    const wrapper = mountSetting([
      { id: 7, name: 'Existing', protocol: 'openai', baseUrl: 'https://x/v1', authMode: 'bearer', hasKey: true, agentCount: 0 },
    ])
    await flushPromises()
    await wrapper.find('.provider-row[data-provider-id="7"]').trigger('click')
    await flushPromises()

    mockPut.mockRejectedValueOnce(Object.assign(
      new Error('模型提供商配置无效：invalid provider: unknown auth mode'),
      { msgKey: 'ProviderInvalid', detail: { field: 'authMode' } },
    ))
    await dialogSave(wrapper).trigger('click')
    await flushPromises()

    const dialog = wrapper.find('.mock-dialog')
    expect(dialog.text()).toContain('「bearer」不适用于 openai')
    expect(dialog.text()).not.toContain('invalid provider')
  })

  it('drops a provider verdict once its configuration is edited', async () => {
    // A green "connection OK" that survived an endpoint change is worse than no
    // verdict at all: it claims the new configuration was tested.
    const wrapper = mountSetting([
      { id: 4, name: 'Retested', protocol: 'openai', baseUrl: 'https://x/v1', authMode: 'auto', hasKey: true, agentCount: 0 },
    ])
    await flushPromises()

    mockPost.mockResolvedValueOnce({ ok: true, models: ['m1', 'm2'] })
    await wrapper.find('.provider-row[data-provider-id="4"] [data-action="provider-test"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.provider-test-result--ok').exists()).toBe(true)

    await wrapper.find('.provider-row[data-provider-id="4"]').trigger('click')
    await flushPromises()
    await dialogSave(wrapper).trigger('click')
    await flushPromises()

    expect(wrapper.find('.provider-test-result--ok').exists()).toBe(false)
  })

  it('deletes only after confirmation', async () => {
    const wrapper = mountSetting([
      { id: 3, name: 'Gone', protocol: 'openai', baseUrl: 'https://x', authMode: 'auto', hasKey: false, agentCount: 0 },
    ])
    await flushPromises()

    const remove = () => wrapper.find('.provider-row[data-provider-id="3"] [data-action="provider-remove"]')

    mockConfirm.mockResolvedValueOnce(false)
    await remove().trigger('click')
    await flushPromises()
    expect(mockDelete).not.toHaveBeenCalled()

    mockConfirm.mockResolvedValueOnce(true)
    await remove().trigger('click')
    await flushPromises()
    expect(mockDelete).toHaveBeenCalledWith('/api/providers/3')
  })

  it('names the bound agents and detaches them instead of refusing the delete', async () => {
    // The old flow refused a referenced delete and sent the user off to unbind
    // each agent by hand. The confirmation now carries the list and the delete
    // clears the bindings server-side.
    const wrapper = mountSetting([
      {
        id: 6, name: 'Busy', protocol: 'openai', baseUrl: 'https://x', authMode: 'auto',
        hasKey: true, agentCount: 2, agents: ['甲智能体', '乙智能体'],
      },
    ])
    await flushPromises()

    mockConfirm.mockResolvedValueOnce(true)
    await wrapper.find('.provider-row[data-provider-id="6"] [data-action="provider-remove"]').trigger('click')
    await flushPromises()

    const message = String(mockConfirm.mock.calls[0][0])
    expect(message).toContain('甲智能体')
    expect(message).toContain('乙智能体')
    expect(message).toContain('2')
    expect(mockDelete).toHaveBeenCalledWith('/api/providers/6?detachAgents=1')
    expect(mockLoadAgents).toHaveBeenCalled()
  })

  it('does not open the editor when a row action is tapped', async () => {
    const wrapper = mountSetting([
      { id: 5, name: 'Tap', protocol: 'openai', baseUrl: 'https://x', authMode: 'auto', hasKey: true, agentCount: 0 },
    ])
    await flushPromises()

    await wrapper.find('.provider-row[data-provider-id="5"] [data-action="provider-test"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('.mock-dialog').exists()).toBe(false)
  })

  it('offers to move every agent of the backend onto the freshly saved token', async () => {
    const wrapper = await saveNewCodeBuddyToken([
      { id: 'cb-1', name: 'Writer', backend: 'codebuddy', providerId: null },
      { id: 'cb-2', name: 'Reviewer', backend: 'codebuddy', providerId: 3 },
      { id: 'cu-1', name: 'Cursor', backend: 'cursor', providerId: null },
    ])

    // One question, naming how many agents and which token — not a silent
    // change, and not one prompt per agent.
    expect(mockConfirm).toHaveBeenCalledTimes(1)
    expect(mockConfirm.mock.calls[0][0]).toContain('2 个 CodeBuddy')
    expect(mockConfirm.mock.calls[0][0]).toContain('公司 CodeBuddy')

    // Both CodeBuddy agents switch; the Cursor agent and the already-bound one
    // are left alone.
    expect(mockPatch).toHaveBeenCalledTimes(2)
    expect(mockPatch).toHaveBeenCalledWith('/api/agents', { id: 'cb-1', provider_id: 12 })
    expect(mockPatch).toHaveBeenCalledWith('/api/agents', { id: 'cb-2', provider_id: 12 })
    expect(mockPatch).not.toHaveBeenCalledWith('/api/agents', expect.objectContaining({ id: 'cu-1' }))
    // The agent list and the token's "used by N" line are both stale now.
    expect(mockLoadAgents).toHaveBeenCalledWith(true)
    expect(mockGet).toHaveBeenCalledWith('/api/providers')
    // The editor closed on save; the new row is what the page shows.
    expect(wrapper.find('.mock-dialog').exists()).toBe(false)
  })

  it('leaves the agents alone when the switch is declined', async () => {
    mockConfirm.mockResolvedValue(false)
    await saveNewCodeBuddyToken([
      { id: 'cb-1', name: 'Writer', backend: 'codebuddy', providerId: null },
    ])

    expect(mockConfirm).toHaveBeenCalledTimes(1)
    expect(mockPatch).not.toHaveBeenCalled()
  })

  it('does not ask when every agent of the backend already uses the token', async () => {
    await saveNewCodeBuddyToken([
      { id: 'cb-1', name: 'Writer', backend: 'codebuddy', providerId: 12 },
    ])

    expect(mockConfirm).not.toHaveBeenCalled()
    expect(mockPatch).not.toHaveBeenCalled()
  })

  it('seeds the row that was clicked after a cancelled create', async () => {
    const wrapper = mountSetting([
      officialRow({ deployment: 'selfhosted', baseUrl: 'https://cb.example.com' }),
    ])
    await flushPromises()

    // Open the create flow, back out, then open an existing row: the dialog is
    // reused, so the second open must seed from the clicked row, not from the
    // abandoned create.
    await wrapper.find('[data-action="provider-official-add"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-action="account-cancel"]').trigger('click')
    await flushPromises()

    await wrapper.find('.provider-row[data-provider-id="9"]').trigger('click')
    await flushPromises()

    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value).toBe('CodeBuddy 官方 Token')
    expect(wrapper.find<HTMLSelectElement>('[data-role="account-deployment"]').element.value).toBe('selfhosted')
  })

  it('never offers the bulk bind for a native-API token, and refuses silently only by design', async () => {
    // A Claude token writes a config file per agent, and the bulk path has no
    // consent step: the editor hides the button, and the flow refuses too.
    mockAgents.value = [
      { id: 'cl-1', name: 'Claude', backend: 'claude', providerId: null },
    ]
    const wrapper = mountSetting([officialRow({
      id: 40, name: 'Claude 官方 Token', protocol: 'anthropic', backend: 'claude',
    })])
    await flushPromises()

    await wrapper.find('.provider-row[data-provider-id="40"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-action="account-apply"]').exists()).toBe(false)
    expect(mockPatch).not.toHaveBeenCalled()
  })

  it('offers the bulk bind to a native-API token too, at the component level', async () => {
    // The bound side is what must stay narrow: the flow refuses a non-private
    // row even if a future UI change showed the button, so agents are never
    // moved onto a token that writes a config file without the consent step.
    mockAgents.value = [
      { id: 'cl-1', name: 'Claude', backend: 'claude', providerId: null },
    ]
    const wrapper = mountSetting([officialRow({
      id: 40, name: 'Claude 官方 Token', protocol: 'anthropic', backend: 'claude',
    })])
    await flushPromises()

    // Reach the flow directly: this is the same function the editor's apply
    // button and the post-save offer both call.
    const vm = wrapper.vm as unknown as {
      $: { setupState: { offerApplyToAgents: (id: number, opts?: { interactive?: boolean }) => Promise<void> } }
    }
    await vm.$.setupState.offerApplyToAgents(40, { interactive: true })
    await flushPromises()

    expect(mockPatch).not.toHaveBeenCalled()
    expect(mockConfirm).not.toHaveBeenCalled()
  })

  it('runs the same binding from the editor\'s apply button', async () => {
    mockAgents.value = [
      { id: 'cb-1', name: 'Writer', backend: 'codebuddy', providerId: null },
    ]
    const wrapper = mountSetting([officialRow()])
    await flushPromises()

    await wrapper.find('.provider-row[data-provider-id="9"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-action="account-apply"]').trigger('click')
    await flushPromises()

    expect(mockConfirm).toHaveBeenCalledTimes(1)
    expect(mockPatch).toHaveBeenCalledWith('/api/agents', { id: 'cb-1', provider_id: 9 })
  })
})
