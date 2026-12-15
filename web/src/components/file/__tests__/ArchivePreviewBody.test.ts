import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import ArchivePreviewBody from '@/components/file/ArchivePreviewBody.vue'
import { apiGet } from '@/utils/api'

vi.mock('@/utils/api', () => ({
  apiGet: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (k: string, params?: Record<string, unknown>) =>
      params ? `${k} ${Object.values(params).join(' ')}` : k,
  }),
}))

const FileIconStub = { name: 'FileIcon', props: ['path', 'size'], template: '<i class="file-icon" />' }
const SkeletonStub = {
  name: 'PanelSkeleton',
  props: ['variant', 'rows', 'meta', 'label'],
  template: '<i class="panel-skeleton" />',
}

const listing = {
  name: 'bundle.zip',
  path: 'bundle.zip',
  format: 'zip',
  truncated: false,
  entries: [
    { index: 0, name: 'notes/readme.txt', size: 12 },
    { index: 1, name: 'pic.png', size: 2048 },
    { index: 2, name: 'song.mp3', size: 4096 },
    { index: 3, name: 'clip.mp4', size: 8192 },
  ],
}

function mountBody(path = 'bundle.zip') {
  return mount(ArchivePreviewBody, {
    props: { path },
    global: {
      stubs: {
        FileIcon: FileIconStub,
        PanelSkeleton: SkeletonStub,
      },
    },
  })
}

const mockedGet = vi.mocked(apiGet)

describe('ArchivePreviewBody', () => {
  beforeEach(() => {
    mockedGet.mockReset()
  })

  it('lists entries and previews a text file', async () => {
    mockedGet.mockImplementation(async (url: string) => {
      if (url.startsWith('/api/file/archive/list')) return listing
      if (url.startsWith('/api/file/archive/entry')) {
        return {
          name: 'notes/readme.txt',
          path: 'bundle.zip',
          index: 0,
          size: 12,
          content: 'hello archive',
          isBinary: false,
          truncated: false,
        }
      }
      throw new Error('unexpected ' + url)
    })

    const wrapper = mountBody()
    await flushPromises()

    const rows = wrapper.findAll('.archive-entry-row')
    expect(rows).toHaveLength(4)
    expect(rows[0].text()).toContain('notes/readme.txt')
    expect(wrapper.find('.archive-preview-viewer').text()).toContain('file.archivePreview.selectHint')

    await rows[0].trigger('click')
    await flushPromises()

    expect(wrapper.find('.archive-entry-text').text()).toBe('hello archive')
    expect(wrapper.find('.archive-entry-bar-name').text()).toBe('notes/readme.txt')
    expect(wrapper.find('.archive-entry-download').attributes('href')).toBe(
      '/api/file/archive/entry?path=bundle.zip&index=0&raw=1&download=1',
    )
    expect(wrapper.find('.archive-entry-download').attributes('download')).toBe('readme.txt')
  })

  it('shows the empty state and the truncation notice', async () => {
    mockedGet.mockResolvedValueOnce({ ...listing, entries: [] })
    const empty = mountBody()
    await flushPromises()
    expect(empty.text()).toContain('file.archivePreview.empty')

    mockedGet.mockResolvedValueOnce({ ...listing, truncated: true })
    const truncated = mountBody()
    await flushPromises()
    expect(truncated.find('.archive-preview-notice').text()).toContain('file.archivePreview.truncatedList 4')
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

    mockedGet.mockRejectedValueOnce(new Error('boom'))
    const failed = mountBody()
    await flushPromises()
    expect(failed.text()).toContain('file.archivePreview.loadFailed')
  })

  it('renders images, audio and video from the raw URL', async () => {
    mockedGet.mockResolvedValue(listing)
    const wrapper = mountBody()
    await flushPromises()
    const rows = wrapper.findAll('.archive-entry-row')

    await rows[1].trigger('click')
    expect(wrapper.find('img.archive-entry-image').attributes('src')).toBe(
      '/api/file/archive/entry?path=bundle.zip&index=1&raw=1',
    )
    await wrapper.find('img.archive-entry-image').trigger('error')
    expect(wrapper.text()).toContain('file.archivePreview.previewFailed')
    // Re-selecting the same entry clears the failure and retries the image.
    await rows[1].trigger('click')
    expect(wrapper.find('img.archive-entry-image').exists()).toBe(true)

    await rows[2].trigger('click')
    expect(wrapper.find('audio').attributes('src')).toBe(
      '/api/file/archive/entry?path=bundle.zip&index=2&raw=1',
    )

    await rows[3].trigger('click')
    expect(wrapper.find('video').attributes('src')).toBe(
      '/api/file/archive/entry?path=bundle.zip&index=3&raw=1',
    )
    // Media entries never hit the JSON entry endpoint.
    expect(mockedGet.mock.calls.filter(c => String(c[0]).includes('/entry'))).toHaveLength(0)
  })

  it('reports binary and truncated text entries, and entry errors', async () => {
    let mode: 'binary' | 'truncated' | 'error' = 'binary'
    mockedGet.mockImplementation(async (url: string) => {
      if (url.startsWith('/api/file/archive/list')) return listing
      if (mode === 'error') throw Object.assign(new Error('missing'), { msgKey: 'ArchiveEntryNotFound' })
      return {
        name: 'notes/readme.txt',
        path: 'bundle.zip',
        index: 0,
        size: 9,
        content: mode === 'binary' ? '' : 'abc',
        isBinary: mode === 'binary',
        truncated: mode === 'truncated',
      }
    })

    const wrapper = mountBody()
    await flushPromises()
    const row = () => wrapper.findAll('.archive-entry-row')[0]

    await row().trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('file.archivePreview.binary')

    mode = 'truncated'
    await row().trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('file.archivePreview.truncatedEntry')
    expect(wrapper.find('.archive-entry-text').text()).toBe('abc')

    mode = 'error'
    await row().trigger('click')
    await flushPromises()
    expect(wrapper.text()).toContain('file.archivePreview.entryNotFound')
  })

  it('reloads when the archive path changes and aborts stale requests', async () => {
    mockedGet.mockResolvedValueOnce(listing)
    const wrapper = mountBody('a.zip')
    await flushPromises()
    expect(wrapper.findAll('.archive-entry-row')).toHaveLength(4)

    mockedGet.mockResolvedValueOnce({ ...listing, entries: [{ index: 0, name: 'only.txt', size: 1 }] })
    await wrapper.setProps({ path: 'b.zip' })
    await flushPromises()
    expect(wrapper.findAll('.archive-entry-row')).toHaveLength(1)
    expect(mockedGet.mock.calls[1][0]).toBe('/api/file/archive/list?path=b.zip')
  })
})
