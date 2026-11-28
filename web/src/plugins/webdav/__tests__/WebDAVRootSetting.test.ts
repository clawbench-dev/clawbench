import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import WebDAVRootSetting from '@/plugins/webdav/WebDAVRootSetting.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const setServerValue = vi.fn(async () => ({ needsRestart: false, changedColdFields: [], warnings: [] }))
let serverValues: Record<string, unknown> = {}

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: (key: string) => serverValues[key],
    setServerValue: (...a: unknown[]) => setServerValue(...(a as [])),
  }),
}))

// The picker itself is ProjectDialog in mode="pick"; here it is a stub that
// reports a path, because this test is about what the card does with the answer.
vi.mock('@/components/ProjectDialog.vue', () => ({
  default: {
    name: 'ProjectDialog',
    props: ['open', 'mode', 'initialPath', 'titleKey'],
    emits: ['close', 'pick'],
    template: '<div class="project-dialog-stub" />',
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      settings: {
        items: {
          webdavRootDesc: '以网络磁盘方式对外开放的目录。留空则什么都不共享。',
          webdavRootUnset: '还没有选择目录',
          webdavRootPick: '选择目录',
          webdavRootClear: '取消共享',
          webdavRootPickTitle: '选择要共享的目录',
          webdavMountHint: '挂载地址：{url}',
        },
      },
    },
  },
})

type FetchMock = ReturnType<typeof vi.fn>

function mountCard(fetchMock: FetchMock) {
  vi.stubGlobal('fetch', fetchMock)
  return mount(WebDAVRootSetting, { global: { plugins: [i18n] } })
}

/** A status response with the given resolved root. */
function statusResponse(root: string) {
  return {
    ok: true,
    json: async () => ({ enabled: true, root, read_only: true, url_path: '/dav/' }),
  }
}

describe('WebDAVRootSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    serverValues = {}
  })

  it('shows the root the SERVER resolved, not the config form value', async () => {
    // A relative or empty value in the form is not what is actually served; the
    // row must show the truth or it lies about what is published.
    serverValues = { 'webdav.root': 'relative/typo' }
    const fetchMock = vi.fn(async () => statusResponse('/srv/share'))
    const wrapper = mountCard(fetchMock)

    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/webdav/status')
    expect(wrapper.text()).toContain('/srv/share')
    expect(wrapper.text()).not.toContain('relative/typo')
  })

  it('shows the unset hint when nothing is shared', async () => {
    const fetchMock = vi.fn(async () => statusResponse(''))
    const wrapper = mountCard(fetchMock)

    await flushPromises()

    expect(wrapper.text()).toContain('还没有选择目录')
  })

  it('saves the picked path to webdav.root', async () => {
    const fetchMock = vi.fn(async () => statusResponse(''))
    const wrapper = mountCard(fetchMock)
    await flushPromises()

    const picker = wrapper.findComponent({ name: 'ProjectDialog' })
    // Picking must go through the dialog, never a text box: the car's spec
    // (settings.ts) is what removes every free-form path input.
    expect(picker.props('mode')).toBe('pick')
    picker.vm.$emit('pick', '/home/me/project')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('webdav.root', '/home/me/project')
  })

  it('does not write when the picked path is unchanged', async () => {
    const fetchMock = vi.fn(async () => statusResponse('/srv/share'))
    const wrapper = mountCard(fetchMock)
    await flushPromises()

    wrapper.findComponent({ name: 'ProjectDialog' }).vm.$emit('pick', '/srv/share')
    await flushPromises()

    expect(setServerValue).not.toHaveBeenCalled()
  })

  it('clears the root through the same field', async () => {
    const fetchMock = vi.fn(async () => statusResponse('/srv/share'))
    const wrapper = mountCard(fetchMock)
    await flushPromises()

    const clearBtn = wrapper.findAll('button').find((b) => b.text() === '取消共享')
    expect(clearBtn).toBeDefined()
    await clearBtn!.trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('webdav.root', '')
  })

  it('builds the mount URL from the origin the page was loaded from', async () => {
    const fetchMock = vi.fn(async () => statusResponse(''))
    const wrapper = mountCard(fetchMock)
    await flushPromises()

    // jsdom serves from http://localhost:3000. The point of the assertion is that
    // the URL is ABSOLUTE and ends at /dav/ — the user types it into Finder.
    expect(wrapper.text()).toContain(`${window.location.origin}/dav/`)
  })

  it('surfaces a save failure instead of silently dropping it', async () => {
    const fetchMock = vi.fn(async () => statusResponse(''))
    setServerValue.mockRejectedValueOnce(new Error('boom'))
    const wrapper = mountCard(fetchMock)
    await flushPromises()

    wrapper.findComponent({ name: 'ProjectDialog' }).vm.$emit('pick', '/x')
    await flushPromises()

    expect(wrapper.text()).toContain('boom')
  })
})
