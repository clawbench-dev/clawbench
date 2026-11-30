import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import WebDAVConnectionSetting from '@/plugins/webdav/WebDAVConnectionSetting.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const setServerValue = vi.fn(async () => ({ needsRestart: false, changedColdFields: [], warnings: [] }))
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ setServerValue: (...a: unknown[]) => setServerValue(...(a as [])) }),
}))

const toastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: toastShow }),
}))

const copyText = vi.fn((_text: string, ok?: () => void) => ok?.())
vi.mock('@/utils/clipboard', () => ({ copyText: (...a: unknown[]) => copyText(...(a as [string, () => void])) }))

const openExternalUrl = vi.fn()
vi.mock('@/utils/externalLink', () => ({
  openExternalUrl: (...a: unknown[]) => openExternalUrl(...(a as [string])),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      common: { copy: '复制', cancel: '取消', save: '保存' },
      settings: {
        items: {
          webdavConnectionDesc: '在访达或资源管理器里添加网络磁盘时，填下面这三项。',
          webdavConnAddress: '挂载地址',
          webdavConnUsername: '用户名',
          webdavConnPassword: '密码',
          webdavFixed: '固定',
          webdavCopyAddress: '复制挂载地址',
          webdavOpen: '打开',
          webdavOpenInBrowser: '在浏览器里打开',
          webdavOpenNeedsRoot: '还没有选择共享目录',
          webdavCopyUsername: '复制用户名',
          webdavCopyPassword: '复制密码',
          webdavCopied: '已复制',
          webdavCopyFailed: '复制失败，请手动选中',
          webdavRevealPassword: '显示密码',
          webdavHidePassword: '隐藏密码',
          webdavEditPassword: '修改',
          webdavRegenerate: '随机生成',
          webdavPasswordAuto: '自动生成',
          webdavPasswordCustom: '我自己设的',
          webdavPasswordEmpty: '还没有密码，开启共享时会自动生成一个',
          webdavPasswordMetaAuto: '开启共享时自动生成。',
          webdavPasswordMetaCustom: '你自己设置的密码。',
          webdavPasswordEditorHint: '留空保存会恢复成自动生成的密码。',
          webdavPasswordSaved: '密码已保存',
          webdavMountHowTo: '访达：⌘K 输入挂载地址。',
        },
      },
    },
  },
})

type Status = {
  root?: string
  username?: string
  password?: string
  password_auto?: boolean
  has_password?: boolean
  url_path?: string
}

function statusResponse(overrides: Status = {}) {
  return {
    ok: true,
    json: async () => ({
      enabled: true,
      root: '/srv/share',
      read_only: true,
      url_path: '/dav/',
      username: 'clawbench',
      password: 's3cret',
      password_auto: false,
      has_password: true,
      ...overrides,
    }),
  }
}

function mountCard(overrides: Status = {}) {
  const fetchMock = vi.fn(async () => statusResponse(overrides))
  vi.stubGlobal('fetch', fetchMock)
  return { wrapper: mount(WebDAVConnectionSetting, { global: { plugins: [i18n] } }), fetchMock }
}

describe('WebDAVConnectionSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('shows the mount address built from the origin the page was loaded from', async () => {
    const { wrapper } = mountCard()
    await flushPromises()
    expect(wrapper.find('[data-webdav-address]').text()).toBe(`${window.location.origin}/dav/`)
  })

  it('opens the mount address in a browser', async () => {
    const { wrapper } = mountCard()
    await flushPromises()

    await wrapper.find('[data-webdav-open]').trigger('click')
    expect(openExternalUrl).toHaveBeenCalledWith(`${window.location.origin}/dav/`)
  })

  it('disables the open button while no directory is shared', async () => {
    const { wrapper } = mountCard({ root: '' })
    await flushPromises()

    const btn = wrapper.find('[data-webdav-open]')
    expect(btn.attributes('disabled')).toBeDefined()
    await btn.trigger('click')
    expect(openExternalUrl).not.toHaveBeenCalled()
  })

  it('shows the fixed username without any way to edit it', async () => {
    const { wrapper } = mountCard()
    await flushPromises()

    expect(wrapper.find('[data-webdav-username]').text()).toBe('clawbench')
    expect(wrapper.text()).toContain('固定')
    // The only inputs are the password editor's (hidden until opened): the
    // username must never be editable.
    expect(wrapper.findAll('input')).toHaveLength(0)
  })

  it('masks the password by default and reveals it on demand', async () => {
    const { wrapper } = mountCard({ password: 's3cret', has_password: true })
    await flushPromises()

    const pwd = wrapper.find('[data-webdav-password]')
    expect(pwd.text()).not.toContain('s3cret')
    expect(pwd.text()).toBe('•'.repeat('s3cret'.length))

    await wrapper.find('[data-webdav-reveal]').trigger('click')
    expect(wrapper.find('[data-webdav-password]').text()).toBe('s3cret')
  })

  it('copies the address, the username and the password', async () => {
    const { wrapper } = mountCard({ password: 's3cret' })
    await flushPromises()

    const addressBtn = wrapper.findAll('button').find((b) => b.attributes('aria-label') === '复制挂载地址')
    await addressBtn!.trigger('click')
    expect(copyText).toHaveBeenLastCalledWith(`${window.location.origin}/dav/`, expect.any(Function), expect.any(Function))

    const usernameBtn = wrapper.findAll('button').find((b) => b.attributes('aria-label') === '复制用户名')
    await usernameBtn!.trigger('click')
    expect(copyText).toHaveBeenLastCalledWith('clawbench', expect.any(Function), expect.any(Function))

    await wrapper.find('[data-webdav-copy-password]').trigger('click')
    expect(copyText).toHaveBeenLastCalledWith('s3cret', expect.any(Function), expect.any(Function))
    expect(toastShow).toHaveBeenCalled()
  })

  it('labels the password source: generated vs user-set', async () => {
    const generated = mountCard({ password_auto: true }).wrapper
    await flushPromises()
    expect(generated.find('[data-webdav-password-source]').text()).toBe('自动生成')

    const custom = mountCard({ password_auto: false }).wrapper
    await flushPromises()
    expect(custom.find('[data-webdav-password-source]').text()).toBe('我自己设的')
  })

  it('shows the empty state and hides the copy controls when no password exists', async () => {
    const { wrapper } = mountCard({ password: '', has_password: false })
    await flushPromises()

    expect(wrapper.find('[data-webdav-password-empty]').text()).toContain('还没有密码')
    expect(wrapper.find('[data-webdav-copy-password]').exists()).toBe(false)
    expect(wrapper.find('[data-webdav-reveal]').exists()).toBe(false)
  })

  it('saves a typed password through webdav.password and reloads the status', async () => {
    const { wrapper, fetchMock } = mountCard()
    await flushPromises()

    await wrapper.find('[data-webdav-edit]').trigger('click')
    await wrapper.find('input').setValue('my-own-secret')
    await wrapper.find('[data-webdav-save]').trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('webdav.password', 'my-own-secret')
    expect(fetchMock).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-webdav-editor]').exists()).toBe(false)
    expect(toastShow).toHaveBeenCalled()
  })

  it('sends an empty password when the field is cleared, so the server regenerates', async () => {
    const { wrapper } = mountCard()
    await flushPromises()

    await wrapper.find('[data-webdav-edit]').trigger('click')
    await wrapper.find('input').setValue('   ')
    await wrapper.find('[data-webdav-save]').trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('webdav.password', '')
  })

  it('fills a 24-character password from the lookalike-free alphabet', async () => {
    const { wrapper } = mountCard()
    await flushPromises()

    await wrapper.find('[data-webdav-edit]').trigger('click')
    await wrapper.find('[data-webdav-regenerate]').trigger('click')

    const value = (wrapper.find('input').element as HTMLInputElement).value
    expect(value).toHaveLength(24)
    expect(value).toMatch(/^[a-km-zA-HJ-NP-Z2-9]+$/)
  })

  it('closes without writing when the password was not changed', async () => {
    const { wrapper } = mountCard({ password: 's3cret', password_auto: true })
    await flushPromises()

    await wrapper.find('[data-webdav-edit]').trigger('click')
    await wrapper.find('[data-webdav-save]').trigger('click')
    await flushPromises()

    // Re-saving the same value would flip the source chip from 自动生成 to
    // 我自己设的 for no reason.
    expect(setServerValue).not.toHaveBeenCalled()
    expect(wrapper.find('[data-webdav-editor]').exists()).toBe(false)
  })

  it('surfaces a save failure inside the card', async () => {
    setServerValue.mockRejectedValueOnce(new Error('boom'))
    const { wrapper } = mountCard()
    await flushPromises()

    await wrapper.find('[data-webdav-edit]').trigger('click')
    await wrapper.find('input').setValue('new-secret')
    await wrapper.find('[data-webdav-save]').trigger('click')
    await flushPromises()

    expect(wrapper.text()).toContain('boom')
    expect(wrapper.find('[data-webdav-editor]').exists()).toBe(true)
  })
})
