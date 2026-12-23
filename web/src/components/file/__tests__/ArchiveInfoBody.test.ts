import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import ArchiveInfoBody from '@/components/file/ArchiveInfoBody.vue'
import { apiGet, apiPost } from '@/utils/api'
import { downloadFileByPath } from '@/utils/download'

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
  apiPost: vi.fn(),
}))

vi.mock('@/utils/download', () => ({
  downloadFileByPath: vi.fn(),
}))

const mockToastShow = vi.fn()
vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

import { createI18n } from 'vue-i18n'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  missingWarn: false,
  fallbackWarn: false,
  messages: { en: { file: { archiveInfo: { entryCount: '{n} files' } } } },
})

const FileIconStub = { name: 'FileIcon', props: ['path', 'size'], template: '<i class="file-icon" />' }

const listing = {
  name: 'bundle.zip',
  path: 'bundle.zip',
  format: 'zip',
  size: 2048,
  modified: '2025-03-04T12:00:00Z',
  truncated: false,
  entries: [
    { index: 0, name: 'notes/readme.txt', size: 12 },
    { index: 1, name: 'pic.png', size: 2048 },
  ],
}

function mountBody(props: Record<string, unknown> = {}) {
  return mount(ArchiveInfoBody, {
    props: { path: 'bundle.zip', name: 'bundle.zip', ...props },
    global: { plugins: [i18n], stubs: { FileIcon: FileIconStub } },
  })
}

const mockedGet = vi.mocked(apiGet)
const mockedPost = vi.mocked(apiPost)
const mockedDownload = vi.mocked(downloadFileByPath)

describe('ArchiveInfoBody', () => {
  beforeEach(() => {
    mockedGet.mockReset()
    mockedPost.mockReset()
    mockedDownload.mockReset()
    mockToastShow.mockReset()
  })

  it('shows the archive itself: name, size, modified time and entry count', async () => {
    mockedGet.mockResolvedValue(listing)
    const wrapper = mountBody()
    await flushPromises()

    expect(wrapper.find('.archive-info-name').text()).toBe('bundle.zip')
    const meta = wrapper.find('.archive-info-meta').text()
    expect(meta).toContain('2.0 KB')
    expect(meta).toContain('ARC')
    expect(wrapper.find('.archive-info-count').text()).toContain('2')
    // The archive itself is the default view — its contents are NOT listed.
    expect(wrapper.find('.archive-entry-row').exists()).toBe(false)
  })

  it('does not fetch the listing when the caller already supplied size and modified', async () => {
    const wrapper = mountBody({ size: 2048, modified: '2025-03-04T12:00:00Z' })
    await flushPromises()

    expect(mockedGet).not.toHaveBeenCalled()
    expect(wrapper.find('.archive-info-meta').text()).toContain('2.0 KB')
  })

  it('opens the archive contents only when the button is clicked', async () => {
    mockedGet.mockResolvedValue(listing)
    const onOpen = vi.fn()
    window.addEventListener('open-directory-from-context', onOpen)
    const wrapper = mountBody()
    await flushPromises()

    await wrapper.find('[data-action="open-contents"]').trigger('click')
    expect(onOpen).toHaveBeenCalledTimes(1)
    expect((onOpen.mock.calls[0][0] as CustomEvent).detail).toEqual({ path: 'bundle.zip' })
    window.removeEventListener('open-directory-from-context', onOpen)
  })

  it('downloads the archive file itself', async () => {
    mockedGet.mockResolvedValue(listing)
    const wrapper = mountBody()
    await flushPromises()

    await wrapper.find('[data-action="download"]').trigger('click')
    expect(mockedDownload).toHaveBeenCalledWith('bundle.zip', 'bundle.zip')
  })

  it('extracts via the API and toasts the destination', async () => {
    mockedGet.mockResolvedValue(listing)
    mockedPost.mockResolvedValue({ ok: true, dest: 'bundle', name: 'bundle' })
    const wrapper = mountBody()
    await flushPromises()

    await wrapper.find('[data-action="extract"]').trigger('click')
    await flushPromises()
    expect(mockedPost).toHaveBeenCalledWith(
      '/api/file/archive/extract',
      { path: 'bundle.zip' },
      expect.objectContaining({ timeoutMs: expect.any(Number) }),
    )
    expect(mockToastShow).toHaveBeenCalledWith(
      'file.archivePreview.extractDone',
      expect.objectContaining({ type: 'success' }),
    )
  })

  it('maps archive errors to localized keys', async () => {
    mockedGet.mockRejectedValueOnce(Object.assign(new Error('x'), { msgKey: 'ArchiveEncrypted' }))
    const encrypted = mountBody()
    await flushPromises()
    expect(encrypted.text()).toContain('file.archivePreview.encrypted')

    mockedGet.mockRejectedValueOnce(Object.assign(new Error('x'), { msgKey: 'ArchiveInvalid' }))
    const invalid = mountBody()
    await flushPromises()
    expect(invalid.text()).toContain('file.archivePreview.invalid')
  })

  it('reloads the info when the archive path changes', async () => {
    mockedGet.mockResolvedValueOnce(listing)
    const wrapper = mountBody()
    await flushPromises()
    expect(wrapper.find('.archive-info-name').text()).toBe('bundle.zip')

    mockedGet.mockResolvedValueOnce({ ...listing, name: 'other.zip', size: 4096 })
    await wrapper.setProps({ path: 'other.zip', name: undefined })
    await flushPromises()
    expect(wrapper.find('.archive-info-meta').text()).toContain('4.0 KB')
  })
})
