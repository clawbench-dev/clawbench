import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import FileViewer from '../FileViewer.vue'

const i18n = createI18n({
  legacy: false,
  locale: 'zh',
  messages: {
    zh: {
      file: {
        translate: {
          original: '原文',
          translation: '译文',
          retranslate: '重新翻译',
          failed: '翻译失败',
        },
        pdfTrans: {
          title: '译文',
          page: '第 {n} 页',
          noText: '没有文字',
          translating: '翻译中…',
          failed: '失败',
        },
        viewer: { binaryFile: '二进制', fileTooLarge: '太大', truncated: '截断' },
        header: { openAsText: '按文本打开', shareExternal: '分享', edit: '编辑' },
      },
      common: { download: '下载', close: '关闭', dragToResize: '拖动调整' },
    },
  },
})

const pdfFile = { name: 'doc.pdf', path: 'doc.pdf', isPdf: true, content: null }

const apiPost = vi.hoisted(() => vi.fn())
vi.mock('@/utils/api', () => ({ apiPost: (...a: unknown[]) => apiPost(...a) }))

const stubs = {
  FileHeader: {
    name: 'FileHeader',
    props: ['canTranslate'],
    emits: ['translate'],
    template: '<div class="file-header-stub"><button class="translate-btn" @click="$emit(\'translate\')" /></div>',
  },
  PdfPreview: true,
  // 用真组件：要验证内侧的宽度样式确实落在这个元素上。
  PdfTranslationPanel: {
    name: 'PdfTranslationPanel',
    props: ['pages', 'translations', 'pending', 'selectedId', 'loading', 'busy', 'filePath'],
    emits: ['pick', 'retranslate'],
    template: '<aside class="pdf-trans-panel-stub" />',
  },
  SplitDivider: {
    name: 'SplitDivider',
    props: ['orientation', 'title'],
    emits: ['dragmove'],
    template: '<div class="split-divider-stub" role="separator" />',
  },
  ImagePreview: true,
  AudioPreview: true,
  VideoPreview: true,
  OfficePreview: true,
  MarkdownPreview: true,
  CodeMirrorViewer: true,
  MilkdownEditor: true,
  TablePreviewBody: true,
  OpenApiPreview: true,
  DiffDrawer: true,
  TocDock: true,
  UnsupportedFileBody: true,
  PanelSkeleton: true,
  DrawioExportDialog: true,
}

function mountViewer(props = {}) {
  return mount(FileViewer, {
    props: {
      file: pdfFile,
      tocOpen: false,
      searchOpen: false,
      markdownViewMode: 'rendered',
      externalLoading: false,
      ...props,
    },
    global: { plugins: [i18n], stubs },
  })
}

/** 点一次头部的「翻译」，让译文栏打开（PDF 走 /api/fs/pdf-text）。 */
async function openTranslation(wrapper: ReturnType<typeof mountViewer>) {
  apiPost.mockResolvedValueOnce({ pages: [] })
  await wrapper.find('.translate-btn').trigger('click')
  await Promise.resolve()
  await Promise.resolve()
  await wrapper.vm.$nextTick()
}

describe('FileViewer — PDF 译文栏', () => {
  /**
   * PDF 的原文和译文已经并排放在页面里了，「原文 / 译文 / 重新翻译」那条切换栏
   * 是给「整篇替换成译文」的文件（markdown、代码、CSV…）用的，PDF 上放了反而
   * 多一排按钮，而且点了也不换内容。
   */
  it('does not show the original/translation switch bar for a PDF', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)
    expect(wrapper.find('.file-translate-bar').exists()).toBe(false)
  })

  it('still shows that bar for a non-PDF file with a translation', async () => {
    apiPost.mockResolvedValue({ translation: { text: '你好' } })
    const wrapper = mountViewer({
      file: { name: 'a.md', path: 'a.md', content: '# hi' },
    })
    await wrapper.find('.translate-btn').trigger('click')
    await Promise.resolve()
    await Promise.resolve()
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.file-translate-bar').exists()).toBe(true)
  })

  /**
   * 原页和译文中间是一条可拖的分隔条，复用全站同一个 SplitDivider
   * （TOC dock、会议侧栏都在用），不是自己画一条线。
   */
  it('puts the shared SplitDivider between the page and the translation rail', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    const divider = wrapper.findComponent({ name: 'SplitDivider' })
    expect(divider.exists()).toBe(true)
    expect(divider.props('orientation')).toBe('horizontal')
  })

  it('resizes the translation rail when the divider is dragged', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    // jsdom 不做布局，getBoundingClientRect 全是 0 —— 给这条 splitter 一个真值的盒子。
    const split = wrapper.find('.pdf-trans-split').element as HTMLElement
    split.getBoundingClientRect = () => ({ right: 1000, left: 0, width: 1000, top: 0, bottom: 600, height: 600, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect

    const divider = wrapper.findComponent({ name: 'SplitDivider' })
    // 指针落在 x=700 → 译文栏宽 = 1000 - 700 = 300
    divider.vm.$emit('dragmove', 700)
    await wrapper.vm.$nextTick()

    const panel = wrapper.find('.pdf-trans-panel-stub')
    expect((panel.element as HTMLElement).style.width).toBe('300px')
  })

  it('clamps the drag so the page keeps a readable width', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    const split = wrapper.find('.pdf-trans-split').element as HTMLElement
    split.getBoundingClientRect = () => ({ right: 1000, left: 0, width: 1000, top: 0, bottom: 600, height: 600, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect

    const divider = wrapper.findComponent({ name: 'SplitDivider' })
    // 拖到最左：译文栏不能吃掉原页，留 280px
    divider.vm.$emit('dragmove', 0)
    await wrapper.vm.$nextTick()
    expect((wrapper.find('.pdf-trans-panel-stub').element as HTMLElement).style.width).toBe('720px')

    // 拖到最右：译文栏不能窄到看不见
    divider.vm.$emit('dragmove', 1000)
    await wrapper.vm.$nextTick()
    expect((wrapper.find('.pdf-trans-panel-stub').element as HTMLElement).style.width).toBe('240px')
  })
})
