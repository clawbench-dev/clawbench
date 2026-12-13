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

vi.mock('@/utils/clipboard', () => ({
  copyText: vi.fn((_text: string, done?: () => void) => done?.()),
}))

import ModelSourceSheet from '@/components/settings/ModelSourceSheet.vue'
import type { AgentRecord } from '@/composables/useAgents'

const BottomSheetStub = {
  props: ['open'],
  template: '<div v-if="open"><slot name="header" /><slot /></div>',
}

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { back: '返回', cancel: '取消' },
      chat: { contentBlocks: { loginCmdCopied: '已复制', copyLoginCmd: '复制命令' } },
      settings: {
        items: {
          agentModelSource: '模型来源',
          agentModelSourceLogin: '智能体侧登录',
          agentModelSourceLoginDesc: '用它自己的账号登录',
          agentModelSourceCustom: '自定义模型提供商',
          agentModelSourceCustomDesc: '用你配好的服务',
          agentModelSourceOfficial: '{name} 官方 Token',
          agentModelSourceOfficialDesc: '填 {name} 官方给的 Token',
          agentModelSourceOfficialGeneric: '官方 Token',
          agentModelSourceAcp: '由它自己的配置决定',
          agentModelSourceAcpNote: '由它自己的配置决定',
          agentModelSourceHowToLogin: '怎么登录',
          agentModelSourceUseLogin: '就用登录',
          agentModelSourcePickProvider: '选择模型提供商',
          agentModelSourceNewProvider: '＋ 新建提供商',
          agentModelSourceNoProviders: '还没有配好的提供商',
          agentModelSourceCustomForm: '新建模型提供商',
          agentModelSourceToken: 'Token',
          agentModelSourceTokenKeep: '已保存，留空表示不修改',
          agentModelSourceTokenPlaceholder: '粘贴 Token',
          agentModelSourceSaveUse: '保存并使用',
          agentModelSourceUnsupportedLogin: '没有登录方式',
          agentModelSourceUnsupportedCustom: '不能换服务地址',
          agentModelSourceUnsupportedCustomLogin: '只能用它自己的账号登录',
          agentModelSourceUnsupportedOfficial: '没有官方 Token',
          agentModelSourceDeployment: '版本',
          agentModelSourceDomain: '企业域名',
          providerName: '名称',
          providerNamePlaceholder: '例如 MiniMax',
          providerProtocol: '协议',
          providerBaseUrl: '地址',
          providerBaseUrlPlaceholder: 'https://...',
          providerKey: 'API Key',
          providerNoKey: '未配置密钥',
          codebuddyDeploymentPublic: '公有云账号',
          codebuddyDeploymentInternal: '中国版',
          codebuddyDeploymentIOA: 'iOA 版',
          codebuddyDeploymentDedicated: '专享版',
          codebuddyDeploymentSelfHosted: '私有化',
          codebuddyDomainPlaceholder: 'https://...',
        },
      },
    },
  },
})

const baseAgent = {
  id: 'a1',
  name: 'Claude',
  backend: 'claude',
  providerId: null,
  modelSources: { login: true, custom: true, official: true },
  officialTokenName: 'Claude',
  officialTokenProtocol: 'anthropic',
  loginHint: '运行 claude auth login',
  loginCmd: 'claude auth login',
  providerProtocols: ['anthropic'],
  supportsQRLogin: false,
} as AgentRecord

const providers = [
  { id: 1, name: 'MiniMax', protocol: 'anthropic', baseUrl: 'https://a', hasKey: true, kind: 'custom' },
  { id: 2, name: 'OpenRouter', protocol: 'anthropic', baseUrl: 'https://b', hasKey: true, kind: 'custom' },
]

function mountSheet(opts: {
  agent?: Partial<AgentRecord>
  providers?: typeof providers
  bindProvider?: ReturnType<typeof vi.fn>
} = {}) {
  const bindProvider = opts.bindProvider ?? vi.fn().mockResolvedValue(true)
  const wrapper = mount(ModelSourceSheet, {
    props: {
      open: true,
      agent: { ...baseAgent, ...(opts.agent ?? {}) } as AgentRecord,
      providers: opts.providers ?? providers,
      bindProvider,
    },
    global: {
      plugins: [i18n],
      stubs: { BottomSheet: BottomSheetStub, LoginQRButton: true },
    },
  })
  return { wrapper, bindProvider }
}

beforeEach(() => {
  mockPost.mockReset()
  mockPut.mockReset()
})

describe('ModelSourceSheet', () => {
  it('shows three sources and greys out the unsupported ones', () => {
    const { wrapper } = mountSheet({
      agent: {
        providerKeyOnly: true,
        modelSources: { login: true, custom: false, official: true },
      },
    })

    expect(wrapper.findAll('[data-source]')).toHaveLength(3)
    expect(wrapper.find('[data-source="custom"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-source="official"]').attributes('disabled')).toBeUndefined()
    expect(wrapper.text()).toContain('不能换服务地址')
  })

  it('explains how to sign in and only binds after confirming', async () => {
    const { wrapper, bindProvider } = mountSheet()

    await wrapper.find('[data-source="login"]').trigger('click')
    expect(wrapper.text()).toContain('运行 claude auth login')
    expect(wrapper.find('[data-role="ms-use-login"]').exists()).toBe(true)

    await wrapper.find('[data-role="ms-use-login"]').trigger('click')
    await flushPromises()

    expect(bindProvider).toHaveBeenCalledWith(null)
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  it('lists configured providers and binds the chosen one', async () => {
    const { wrapper, bindProvider } = mountSheet()

    await wrapper.find('[data-source="custom"]').trigger('click')
    expect(wrapper.text()).toContain('MiniMax')
    await wrapper.find('[data-provider="2"]').trigger('click')
    await flushPromises()

    expect(bindProvider).toHaveBeenCalledWith(2)
  })

  it('returns to the options after cancelling the inline form', async () => {
    // No compatible provider for this backend, so the option jumps straight to
    // the form; cancelling must not land on an empty list that only offers
    // "new" again.
    const { wrapper } = mountSheet({ providers: [] })

    await wrapper.find('[data-source="custom"]').trigger('click')
    expect(wrapper.text()).toContain('新建模型提供商')

    await wrapper.find('.ms-actions .ms-btn').trigger('click')
    expect(wrapper.text()).toContain('模型来源')
  })

  it('creates a provider inline when none is configured', async () => {
    mockPost.mockResolvedValue({ id: 9 })
    const { wrapper, bindProvider } = mountSheet({ providers: [] })

    await wrapper.find('[data-source="custom"]').trigger('click')
    await wrapper.find('[data-role="ms-provider-name"]').setValue('My GW')
    await wrapper.find('[data-role="ms-provider-url"]').setValue('https://gw/v1')
    await wrapper.find('[data-role="ms-provider-key"]').setValue('sk-1')
    await wrapper.find('[data-role="ms-provider-save"]').trigger('click')
    await flushPromises()

    expect(mockPost).toHaveBeenCalledWith('/api/providers', expect.objectContaining({
      kind: 'custom',
      name: 'My GW',
      protocol: 'anthropic',
      baseUrl: 'https://gw/v1',
      apiKey: 'sk-1',
    }))
    expect(bindProvider).toHaveBeenCalledWith(9)
  })

  it('creates the official token inline with the backend-specific name', async () => {
    mockPost.mockResolvedValue({ id: 11 })
    const { wrapper, bindProvider } = mountSheet({ providers: [] })

    await wrapper.find('[data-source="official"]').trigger('click')
    await wrapper.find('[data-role="ms-official-token"]').setValue('sk-ant')
    await wrapper.find('[data-role="ms-official-save"]').trigger('click')
    await flushPromises()

    expect(mockPost).toHaveBeenCalledWith('/api/providers', expect.objectContaining({
      kind: 'official',
      name: 'Claude 官方 Token',
      protocol: 'anthropic',
      apiKey: 'sk-ant',
    }))
    expect(bindProvider).toHaveBeenCalledWith(11)
  })

  it('keeps the stored official token when the box is left empty', async () => {
    mockPut.mockResolvedValue({ id: 7 })
    const official = {
      id: 7,
      name: 'Claude 官方 Token',
      protocol: 'anthropic',
      baseUrl: '',
      hasKey: true,
      kind: 'official',
    }
    const { wrapper, bindProvider } = mountSheet({ providers: [official] })

    await wrapper.find('[data-source="official"]').trigger('click')
    expect(wrapper.find('[data-role="ms-official-save"]').attributes('disabled')).toBeUndefined()
    await wrapper.find('[data-role="ms-official-save"]').trigger('click')
    await flushPromises()

    expect(mockPut).toHaveBeenCalledWith('/api/providers/7', expect.objectContaining({
      kind: 'official',
      apiKey: '',
    }))
    expect(bindProvider).toHaveBeenCalledWith(7)
  })
})
