import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const mockPost = vi.fn()
const mockPut = vi.fn()

vi.mock('@/utils/api', () => ({
  apiPost: (...args: unknown[]) => mockPost(...args),
  apiPut: (...args: unknown[]) => mockPut(...args),
}))

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import OfficialTokenDialog from '@/components/settings/OfficialTokenDialog.vue'
import type { BackendInfo } from '@/composables/useBackendCatalog'
import type { ProviderRow } from '@/components/settings/ProviderFormDialog.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { back: '返回' },
      settings: {
        items: {
          providerName: '名称',
          providerKey: 'API Key',
          providerKeyStateSaved: '已保存',
          providerKeyStateMissing: '未配置',
          providerKeyHide: '隐藏密钥',
          providerKeyReveal: '查看密钥',
          providerSave: '保存',
          providerCancel: '取消',
          accountAdd: '添加',
          providerOfficialPickTitle: '添加官方 Token',
          providerOfficialPickHint: '选一个后端，用它官方发的 Token。',
          providerOfficialNoBackends: '后端目录还没加载出来，稍后再试。',
          providerOfficialAddTitle: '添加官方 Token',
          providerOfficialEditTitle: '编辑官方 Token',
          providerOfficialEnterpriseHint: '企业版和自建要填自己的服务地址。',
          providerOfficialFixedEndpointHint: '走厂商的官方端点，只需要 Token。',
          agentModelSourceOfficial: '{name} 官方 Token',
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
          accountApplyButton: '应用到现有智能体',
        },
      },
    },
  },
})

/** The edition list the server sends for CodeBuddy. The form must render THIS,
 *  not a list of its own: a backend without editions gets no picker. */
const CODEBUDDY_DEPLOYMENTS = [
  { value: '', needs_endpoint: false },
  { value: 'internal', needs_endpoint: false },
  { value: 'ioa', needs_endpoint: false },
  { value: 'cloudhosted', needs_endpoint: true },
  { value: 'selfhosted', needs_endpoint: true },
]

/** The catalogue as `GET /api/backends` sends it: two backends accept an
 *  official token (one own-service, one native), the third does not. */
const BACKENDS: BackendInfo[] = [
  {
    id: 'codebuddy',
    name: 'CodeBuddy',
    specialty: '',
    default_cmd: 'codebuddy',
    official_token: true,
    official_token_protocol: 'private',
    provider_deployments: CODEBUDDY_DEPLOYMENTS,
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
]

function row(overrides: Partial<ProviderRow> = {}): ProviderRow {
  return {
    id: 7,
    name: 'CodeBuddy 官方 Token',
    kind: 'official',
    protocol: 'private',
    backend: 'codebuddy',
    baseUrl: '',
    authMode: 'auto',
    hasKey: true,
    agentCount: 0,
    ...overrides,
  }
}

const BottomSheetStub = {
  props: ['open', 'title'],
  template: '<div v-if="open" class="mock-dialog"><span class="mock-title">{{ title }}</span><slot name="header" /><slot /><slot name="footer" /></div>',
}

function mountDialog(provider: ProviderRow | null = null, backend = provider?.backend ?? '', backends = BACKENDS) {
  return mount(OfficialTokenDialog, {
    props: { open: true, provider, backend, backends },
    global: { plugins: [i18n], stubs: { BottomSheet: BottomSheetStub } },
  })
}

/** Walk the create flow up to the form: open the picker and choose a backend. */
async function choose(wrapper: ReturnType<typeof mountDialog>, backend: string) {
  await wrapper.find(`[data-backend="${backend}"]`).trigger('click')
  await flushPromises()
}

beforeEach(() => {
  mockPost.mockReset()
  mockPut.mockReset()
})

describe('OfficialTokenDialog', () => {
  it('offers only the backends that accept an official token', () => {
    const wrapper = mountDialog()
    expect(wrapper.find('.mock-title').text()).toBe('添加官方 Token')
    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(true)
    expect(wrapper.find('[data-backend="claude"]').exists()).toBe(true)
    // A backend without the capability has no row to pick.
    expect(wrapper.find('[data-backend="qoder"]').exists()).toBe(false)
  })

  it('says so when the catalogue has not loaded', () => {
    const wrapper = mountDialog(null, '', [])
    expect(wrapper.text()).toContain('后端目录还没加载出来')
  })

  it('names the token after the backend and shows the hosted edition by default', async () => {
    const wrapper = mountDialog()
    await choose(wrapper, 'codebuddy')

    expect(wrapper.find('.mock-title').text()).toBe('添加官方 Token')
    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value).toBe('CodeBuddy 官方 Token')
    const select = wrapper.find<HTMLSelectElement>('[data-role="account-deployment"]')
    expect(select.element.value).toBe('')
    expect(wrapper.find('[data-role="account-domain"]').exists()).toBe(false)
  })

  it('asks for the company domain only for the enterprise editions', async () => {
    const wrapper = mountDialog()
    await choose(wrapper, 'codebuddy')
    const select = wrapper.find('[data-role="account-deployment"]')

    await select.setValue('cloudhosted')
    expect(wrapper.find('[data-role="account-domain"]').exists()).toBe(true)

    await select.setValue('internal')
    expect(wrapper.find('[data-role="account-domain"]').exists()).toBe(false)
  })

  it('stores an own-service token as a private row owned by its backend', async () => {
    mockPost.mockResolvedValue({ id: 12 })
    const wrapper = mountDialog()
    await choose(wrapper, 'codebuddy')

    await wrapper.find('[data-role="account-name"]').setValue('公司 CodeBuddy')
    await wrapper.find('[data-role="account-deployment"]').setValue('selfhosted')
    await wrapper.find('[data-role="account-domain"]').setValue('https://cb.example.com')
    await wrapper.find('[data-role="account-key"]').setValue('ck-1')
    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPost).toHaveBeenCalledWith('/api/providers', {
      name: '公司 CodeBuddy',
      protocol: 'private',
      kind: 'official',
      backend: 'codebuddy',
      deployment: 'selfhosted',
      baseUrl: 'https://cb.example.com',
      apiKey: 'ck-1',
    })
    expect(wrapper.emitted('saved')).toEqual([[12]])
  })

  it('stores a native-API token with its protocol and its owner backend', async () => {
    // A Claude token is an ordinary anthropic provider; the backend it names is
    // what keeps it from being bound to a different vendor's agent.
    mockPost.mockResolvedValue({ id: 13 })
    const wrapper = mountDialog()
    await choose(wrapper, 'claude')

    expect(wrapper.find('[data-role="account-deployment"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="account-domain"]').exists()).toBe(false)
    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value).toBe('Claude Code 官方 Token')

    await wrapper.find('[data-role="account-key"]').setValue('sk-ant-1')
    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPost).toHaveBeenCalledWith('/api/providers', expect.objectContaining({
      protocol: 'anthropic',
      kind: 'official',
      backend: 'claude',
      baseUrl: '',
    }))
  })

  it('cannot save an enterprise edition without a usable address', async () => {
    const wrapper = mountDialog()
    await choose(wrapper, 'codebuddy')
    await wrapper.find('[data-role="account-deployment"]').setValue('cloudhosted')
    await wrapper.find('[data-role="account-key"]').setValue('ck-1')

    const save = wrapper.find('[data-action="account-save"]')
    expect(save.attributes('disabled')).toBeDefined()

    // A bare host is not a URL; the CLI needs a scheme.
    await wrapper.find('[data-role="account-domain"]').setValue('cb.example.com')
    expect(save.attributes('disabled')).toBeDefined()

    await wrapper.find('[data-role="account-domain"]').setValue('https://cb.example.com')
    expect(save.attributes('disabled')).toBeUndefined()
  })

  it('edits an existing token in place and keeps the stored key', async () => {
    mockPut.mockResolvedValue({ id: 7 })
    const wrapper = mountDialog(row({ deployment: 'cloudhosted', baseUrl: 'https://cb.example.com' }))

    expect(wrapper.find('.mock-title').text()).toBe('编辑官方 Token')
    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value).toBe('CodeBuddy 官方 Token')
    expect(wrapper.find<HTMLSelectElement>('[data-role="account-deployment"]').element.value).toBe('cloudhosted')

    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/7', {
      name: 'CodeBuddy 官方 Token',
      protocol: 'private',
      kind: 'official',
      backend: 'codebuddy',
      deployment: 'cloudhosted',
      baseUrl: 'https://cb.example.com',
      apiKey: '',
    })
  })

  it('keeps a native-API token on its own protocol and backend', async () => {
    mockPut.mockResolvedValue({ id: 8 })
    const wrapper = mountDialog(row({
      id: 8, name: 'Claude Code 官方 Token', protocol: 'anthropic', backend: 'claude', baseUrl: '',
    }))

    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/8', expect.objectContaining({
      protocol: 'anthropic',
      backend: 'claude',
    }))
  })

  it('drops the address when switching back to a fixed-host edition', async () => {
    mockPut.mockResolvedValue({ id: 7 })
    const wrapper = mountDialog(row({ deployment: 'selfhosted', baseUrl: 'https://cb.example.com' }))

    await wrapper.find('[data-role="account-deployment"]').setValue('internal')
    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/7', expect.objectContaining({
      deployment: 'internal',
      baseUrl: '',
    }))
  })

  // The edition list arrives from a separate request. Before it lands (or if it
  // fails), saving must not wipe the edition and address already stored.
  it('keeps the stored edition and address when the catalogue has not loaded', async () => {
    mockPut.mockResolvedValue({ id: 7 })
    const wrapper = mountDialog(
      row({ deployment: 'selfhosted', baseUrl: 'https://cb.example.com' }),
      'codebuddy',
      [],
    )

    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/7', expect.objectContaining({
      deployment: 'selfhosted',
      baseUrl: 'https://cb.example.com',
    }))
  })

  it('goes back to the backend list when creating, but not when editing', async () => {
    const create = mountDialog()
    await choose(create, 'codebuddy')
    const back = create.find('.ot-back')
    expect(back.exists()).toBe(true)
    await back.trigger('click')
    expect(create.find('[data-backend="claude"]').exists()).toBe(true)

    // An existing row already knows its backend; there is nothing to pick.
    const edit = mountDialog(row())
    expect(edit.find('.ot-back').exists()).toBe(false)
  })

  it('offers the bulk apply only for a saved own-service token', async () => {
    // Nothing to bind before the row exists.
    expect(mountDialog().find('[data-action="account-apply"]').exists()).toBe(false)

    const wrapper = mountDialog(row())
    const apply = wrapper.find('[data-action="account-apply"]')
    expect(apply.exists()).toBe(true)
    await apply.trigger('click')
    expect(wrapper.emitted('apply')).toEqual([[7]])

    // A native-API token writes a config file per agent, and the bulk path has
    // no consent step — it is bound from the agent page instead.
    expect(mountDialog(row({ protocol: 'anthropic', backend: 'claude' }))
      .find('[data-action="account-apply"]').exists()).toBe(false)
  })

  it('asks for a backend before editing a token that predates the owner field', async () => {
    // Rows created before the split carry no backend; the save would be refused
    // until one is chosen, so the picker comes first and the row keeps its name.
    const wrapper = mountDialog(row({ id: 21, name: '公司旧账号', backend: '' }))

    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(true)
    await choose(wrapper, 'codebuddy')

    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value).toBe('公司旧账号')

    mockPut.mockResolvedValue({ id: 21 })
    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()
    expect(mockPut).toHaveBeenCalledWith('/api/providers/21', expect.objectContaining({
      protocol: 'private',
      backend: 'codebuddy',
    }))
  })

  it('asks for a backend on a native-protocol token that has no owner', async () => {
    // The server refuses an official token without an owner, so an old row of
    // either protocol starts at the picker and adopts the choice.
    const wrapper = mountDialog(row({ id: 22, protocol: 'anthropic', backend: '' }))
    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(true)

    await choose(wrapper, 'claude')
    mockPut.mockResolvedValue({ id: 22 })
    await wrapper.find('[data-action="account-save"]').trigger('click')
    await flushPromises()
    expect(mockPut).toHaveBeenCalledWith('/api/providers/22', expect.objectContaining({
      protocol: 'anthropic',
      kind: 'official',
      backend: 'claude',
    }))
  })

  it('opens a custom endpoint directly even without an owner', async () => {
    // A custom row was never a token: it has nothing to adopt.
    const wrapper = mountDialog(row({
      id: 30, name: 'Gateway', kind: 'custom', protocol: 'openai', backend: '',
    }))
    expect(wrapper.find('[data-backend="codebuddy"]').exists()).toBe(false)
    expect(wrapper.find('[data-role="account-name"]').exists()).toBe(true)
  })

  it('numbers the default name past the ones already in use', async () => {
    const wrapper = mount(OfficialTokenDialog, {
      props: {
        open: true,
        provider: null,
        backend: '',
        backends: BACKENDS,
        takenNames: ['Claude Code 官方 Token', 'Claude Code 官方 Token 2'],
      },
      global: { plugins: [i18n], stubs: { BottomSheet: BottomSheetStub } },
    })
    await choose(wrapper, 'claude')

    expect(wrapper.find<HTMLInputElement>('[data-role="account-name"]').element.value)
      .toBe('Claude Code 官方 Token 3')
  })

  it('shows whether a key is stored without ever rendering it', () => {
    const wrapper = mountDialog(row({ hasKey: false }))
    expect(wrapper.text()).toContain('未配置')
    expect(wrapper.find<HTMLInputElement>('[data-role="account-key"]').element.value).toBe('')
  })
})
