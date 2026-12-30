import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent } from 'vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k, locale: { value: 'en' } }),
  createI18n: (opts: any) => ({
    global: { t: (k: string) => k, locale: { value: opts?.locale ?? 'en' } },
    install() {},
  }),
}))

const { mockStore } = vi.hoisted(() => ({
  mockStore: {
    selectFile: vi.fn(),
    state: {
      projectRoot: '/proj',
      currentDir: '/proj/src',
      dirEntries: [
        { name: 'foo.ts', modified: '2025-01-01T00:00:00Z' },
      ],
    },
  },
}))

vi.mock('@/stores/app.ts', () => ({ store: mockStore }))

// The component now goes through the shared clipboard helper; mock it so the
// test controls success/failure without depending on jsdom's clipboard support.
const { mockCopyText } = vi.hoisted(() => ({ mockCopyText: vi.fn() }))
vi.mock('@/utils/clipboard', () => ({ copyText: mockCopyText }))

vi.mock('@/utils/fileType.ts', () => ({
  getFileType: (name: string) => ({
    label: 'TypeScript',
    isMarkdown: false,
    color: '#000',
  }),
  formatFileSize: (size: number) => `${size} B`,
}))

vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: defineComponent({
    name: 'BottomSheet',
    props: ['open', 'title'],
    emits: ['close'],
    template: '<div class="bs-stub" :data-open="String(open)"><slot name="header" /><slot /></div>',
  }),
}))

vi.mock('@/components/common/FileIcon.vue', () => ({
  default: defineComponent({
    name: 'FileIcon',
    props: ['path', 'isDir', 'size'],
    template: '<span class="file-icon-stub" />',
  }),
}))

import FileDetailsDrawer from '@/components/file/FileDetailsDrawer.vue'

const i18n = (require('vue-i18n') as any).createI18n({ legacy: false, locale: 'en' })

function mountDrawer(props: Record<string, unknown> = {}, provideData: Record<string, any> = {}) {
  return mount(FileDetailsDrawer, {
    props,
    global: {
      stubs: { Teleport: true },
      plugins: [i18n],
      provide: { toast: provideData.toast ?? null },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
})

describe('FileDetailsDrawer — mount', () => {
  it('mounts with null file', () => {
    const wrapper = mountDrawer({ file: null, open: true })
    expect(wrapper.exists()).toBe(true)
  })

  it('mounts with valid file', () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: 'src/foo.ts' },
      open: true,
    })
    expect(wrapper.exists()).toBe(true)
    expect(wrapper.find('.details-body').exists()).toBe(true)
  })

  it('emits close when bottom sheet closes', async () => {
    const wrapper = mountDrawer({ file: { name: 'foo.ts', path: 'src/foo.ts' }, open: true })
    const bs = wrapper.findComponent({ name: 'BottomSheet' })
    await bs.vm.$emit('close')
    expect(wrapper.emitted('close')).toBeTruthy()
  })
})

describe('FileDetailsDrawer — detailItems', () => {
  it('includes fileName, path, type rows', () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: 'src/foo.ts' },
      open: true,
    })
    expect(wrapper.text()).toContain('foo.ts')
    expect(wrapper.text()).toContain('/proj/src/foo.ts')
    expect(wrapper.text()).toContain('TypeScript')
  })

  it('includes link target row for symlinks', () => {
    const wrapper = mountDrawer({
      file: { name: 'link.ts', path: 'src/link.ts', isSymlink: true, linkTarget: '/target/path' },
      open: true,
    })
    expect(wrapper.text()).toContain('/target/path')
  })

  it('shows broken link label when symlink target missing', () => {
    const wrapper = mountDrawer({
      file: { name: 'link.ts', path: 'src/link.ts', isSymlink: true },
      open: true,
    })
    expect(wrapper.text()).toContain('file.details.brokenLink')
  })

  it('includes size row when size is provided', () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: 'src/foo.ts', size: 1024 },
      open: true,
    })
    expect(wrapper.text()).toContain('1024 B')
  })

  it('includes modified time when entry has modified date', () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: '/proj/src/foo.ts' },
      open: true,
    })
    expect(wrapper.text()).toContain('file.details.modifiedTime')
  })

  it('includes line count and char count when content is provided', () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: 'src/foo.ts', content: 'line1\nline2\nline3' },
      open: true,
    })
    expect(wrapper.text()).toContain('3')
    expect(wrapper.text()).toContain('17')
  })

  it('shows the encoding selector with the decoded charset for text files', async () => {
    const wrapper = mountDrawer({
      file: { name: 'foo.ts', path: 'src/foo.ts', content: 'x', encoding: 'GBK' },
      open: true,
    })
    const picker = wrapper.findComponent({ name: 'FileEncodingSelect' })
    expect(picker.exists()).toBe(true)
    expect(picker.props('detectedEncoding')).toBe('GBK')
  })

  it('omits the encoding row when no encoding was reported (binary / media)', () => {
    const wrapper = mountDrawer({
      file: { name: 'photo.png', path: 'src/photo.png' },
      open: true,
    })
    expect(wrapper.findComponent({ name: 'FileEncodingSelect' }).exists()).toBe(false)
  })

  it('remembers the picked encoding and re-reads the file', async () => {
    const { setEncodingProjectRoot, reloadEncodingPreferences, getPreferredEncoding } =
      await import('@/utils/fileEncoding')
    setEncodingProjectRoot('/proj')
    reloadEncodingPreferences()
    mockStore.selectFile = vi.fn().mockResolvedValue(true)
    const wrapper = mountDrawer({
      file: { name: 'gbk.txt', path: 'gbk.txt', content: 'x', encoding: 'GB18030' },
      open: true,
    })
    const picker = wrapper.findComponent({ name: 'FileEncodingSelect' })
    picker.vm.$emit('change', 'GBK')
    await flushPromises()
    expect(getPreferredEncoding('gbk.txt')).toBe('GBK')
    expect(mockStore.selectFile).toHaveBeenCalledWith('gbk.txt', false, false, false, false)
  })
})

describe('FileDetailsDrawer — copyValue (clickable text)', () => {
  it('copies via the shared clipboard helper and flashes the clicked text', async () => {
    // The dedicated button beside the value owns its own state via CopyButton;
    // this path is for clicking the TEXT itself, so it only flashes that
    // element. It no longer toasts — the flash is the feedback.
    mockCopyText.mockReset()
    mockCopyText.mockImplementation((_t: string, ok?: () => void) => ok?.())
    const wrapper = mountDrawer(
      { file: { name: 'foo.ts', path: 'src/foo.ts' }, open: true }
    )
    const vm = wrapper.vm as any
    const txt = document.createElement('span')
    const ev = { currentTarget: txt } as any
    vm.copyValue('value', ev)
    await flushPromises()
    expect(mockCopyText).toHaveBeenCalledWith('value', expect.any(Function))
    expect(txt.classList.contains('copied')).toBe(true)
  })

  it('does nothing without a value', async () => {
    const wrapper = mountDrawer(
      { file: { name: 'foo.ts', path: 'src/foo.ts' }, open: true }
    )
    const vm = wrapper.vm as any
    const txt = document.createElement('span')
    const ev = { currentTarget: txt } as any
    vm.copyValue('', ev)
    expect(txt.classList.contains('copied')).toBe(false)
  })
})
