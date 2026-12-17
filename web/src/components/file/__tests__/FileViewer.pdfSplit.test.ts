import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { readFileSync } from 'fs'
import { resolve } from 'path'
import { createI18n } from 'vue-i18n'
import FileViewer from '../FileViewer.vue'
import { syncServerFeatures } from '@/composables/useFeatureFlags'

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
          needVisionModel: '这一页是图片，需要配置一个能看图的模型。',
          noModel: '还没有配置辅助模型，请先到「设置」里配置。',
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
const apiPostForm = vi.hoisted(() => vi.fn())
const pageImageBlob = vi.hoisted(() => vi.fn())
const highlightBlock = vi.hoisted(() => vi.fn())
vi.mock('@/utils/api', () => ({
  apiPost: (...a: unknown[]) => apiPost(...a),
  apiPostForm: (...a: unknown[]) => apiPostForm(...a),
}))

const stubs = {
  FileHeader: {
    name: 'FileHeader',
    props: ['canTranslate'],
    emits: ['translate'],
    template: '<div class="file-header-stub"><button class="translate-btn" @click="$emit(\'translate\')" /></div>',
  },
  PdfPreview: {
    name: 'PdfPreview',
    props: ['blocks'],
    emits: ['pick-block'],
    methods: {
      pageImageBlob: (...a: unknown[]) => pageImageBlob(...a),
      clearHighlight: vi.fn(),
      highlightBlock: (...a: unknown[]) => highlightBlock(...a),
    },
    template: '<div class="pdf-preview-stub" />',
  },
  // 用真组件：要验证内侧的宽度样式确实落在这个元素上。
  PdfTranslationPanel: {
    name: 'PdfTranslationPanel',
    props: ['pages', 'translations', 'pending', 'selectedId', 'pickSeq', 'loading', 'filePath', 'failed'],
    emits: ['pick', 'close', 'visible', 'need-page'],
    template: '<aside class="pdf-trans-panel-stub"><button class="panel-close" @click="$emit(\'close\')" /></aside>',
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

/** 让组件级 useI18n() 的 locale 读到指定语言（组件级 i18n 才有 locale，只装插件没有）。 */
const i18nLocaleOverride = vi.hoisted(() => ({ value: '' }))
const realI18n = vi.hoisted(() => ({ useI18n: null as null | (() => unknown) }))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  realI18n.useI18n = actual.useI18n
  return {
    ...actual,
    useI18n: (...args: unknown[]) => {
      const base = (actual.useI18n as (...a: unknown[]) => { t: (k: string) => string; locale: { value: string } })(...args)
      return { ...base, locale: { get value() { return i18nLocaleOverride.value || base.locale.value }, set value(v: string) { base.locale.value = v } } }
    },
  }
})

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

  /**
   * 图片页（扫描件）抽不出文字：前端把页面渲染成图片发给后端认字，
   * 认出来的原文当成这一页唯一的一块，再走普通翻译。修之前这一页的
   * blocks 是空的，译文栏里只有页码、下面一片空白。
   */
  it('recognizes an image page and translates the recognized text', async () => {
    pageImageBlob.mockReset()
    apiPostForm.mockReset()
    pageImageBlob.mockResolvedValueOnce(new Blob(['png'], { type: 'image/png' }))
    apiPostForm.mockResolvedValueOnce({ text: 'Scanned page text' })
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({ pages: [{ page: 1, kind: 'image', blocks: [] }] })
    apiPost.mockResolvedValueOnce({ translation: { text: '扫描页文字' } })

    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()
    // 图片页懒认字：译文栏滚到那一页时才 emit need-page。
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('need-page', 1)
    await flushPromises()
    // 认字完成后这一页有了第 0 块：译文栏看到它进入视口后 emit visible 要译文。
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('visible', ['p1-0'])
    await flushPromises()
    await flushPromises()

    expect(pageImageBlob).toHaveBeenCalledWith(1)
    expect(apiPostForm).toHaveBeenCalledWith(
      '/api/fs/pdf-page-text',
      expect.any(FormData),
      expect.any(Object),
    )
    expect(apiPost).toHaveBeenCalledWith(
      '/api/ai/translate',
      expect.objectContaining({ text: 'Scanned page text' }),
      expect.any(Object),
    )
    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    const pages = panel.props('pages') as Array<{ blocks?: Array<{ text: string }> }>
    expect(pages[0].blocks?.[0]?.text).toBe('Scanned page text')
    expect(panel.props('translations')).toMatchObject({ 'p1-0': '扫描页文字' })
  })

  it('shows the backend reason on an image page when no vision model is configured', async () => {
    pageImageBlob.mockReset()
    apiPostForm.mockReset()
    pageImageBlob.mockResolvedValueOnce(new Blob(['png'], { type: 'image/png' }))
    const err = Object.assign(new Error('need vision'), { msgKey: 'PdfTransNeedVisionModel' })
    apiPostForm.mockRejectedValueOnce(err)
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({ pages: [{ page: 1, kind: 'image', blocks: [] }] })

    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('need-page', 1)
    await flushPromises()
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    const pages = panel.props('pages') as Array<{ error?: string }>
    expect(pages[0].error).toContain('能看图')
    // 认字失败就不该再拿空文本去翻译
    expect(apiPost).toHaveBeenCalledTimes(1)
  })

  it('opens with cached translations already in place without asking again', async () => {
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({
      pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'Hello', page: 1 }] }],
      translations: { 'p1-0': '你好' },
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    expect(panel.props('translations')).toEqual({ 'p1-0': '你好' })
    expect(apiPost).toHaveBeenCalledTimes(1)
    expect(apiPost.mock.calls[0][1]).toMatchObject({ path: 'doc.pdf', targetLang: 'zh' })
  })


  /**
   * 切到别的文件：A 的译文栏状态与在飞的请求必须一起作废。修之前切文件
   * 只清 translateLang，译文栏还挂着 A 的段落，A 的延迟响应还会写进 B 的 map。
   */
  it('drops a PDF translation in flight when the file changes (late reply must not land on the new file)', async () => {
    apiPost.mockReset()
    let resolveA: (v: unknown) => void = () => {}
    let resolveBlock: (v: unknown) => void = () => {}
    apiPost.mockImplementation((url: string, body: { path?: string; targetLang?: string }) => {
      if (url === '/api/fs/pdf-text') {
        if (body.path === 'a.pdf') {
          return new Promise((r) => { resolveA = r })
        }
        return Promise.resolve({ pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'B doc', page: 1 }] }] })
      }
      return new Promise((r) => { resolveBlock = r })
    })

    const aFile = { name: 'a.pdf', path: 'a.pdf', isPdf: true, content: null }
    const bFile = { name: 'b.pdf', path: 'b.pdf', isPdf: true, content: null }
    const wrapper = mountViewer({ file: aFile })
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()

    // A's /pdf-text resolves: rail opens, A has one block.
    resolveA({ pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'A doc', page: 1 }] }] })
    await flushPromises()
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)

    // Ask for a block translation while on A (visible block report from the panel).
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('visible', ['p1-0'])
    await flushPromises()

    // Switch to B before A's block reply lands.
    await wrapper.setProps({ file: bFile })
    await flushPromises()

    // The rail state is reset for the new file: no A paragraphs, no pending.
    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    expect(panel.exists()).toBe(false)

    // Now the stale reply for A arrives: it must not show up anywhere.
    resolveBlock({ translation: { text: 'A 的译文' } })
    await flushPromises()
    expect(panel.exists()).toBe(false)
    // Only the two /pdf-text calls (A and none for B yet) and A's one block call.
    const blockCalls = apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate')
    expect(blockCalls).toHaveLength(1)
  })

  it('drops in-flight blocks of the previous file when switching (nothing leaks into B)', async () => {
    apiPost.mockReset()
    const pending: Array<(v: unknown) => void> = []
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') {
        return Promise.resolve({
          pages: [{ page: 1, kind: 'text', blocks: [
            { id: 'p1-0', text: 'A0', page: 1 },
            { id: 'p1-1', text: 'A1', page: 1 },
            { id: 'p1-2', text: 'A2', page: 1 },
          ] }],
        })
      }
      return new Promise((r) => { pending.push(r) })
    })

    const aFile = { name: 'a.pdf', path: 'a.pdf', isPdf: true, content: null }
    const bFile = { name: 'b.pdf', path: 'b.pdf', isPdf: true, content: null }
    const wrapper = mountViewer({ file: aFile })
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    // 三块都在眼前：并发上限 2，第三块不排队，等前两块翻完再问一次「现在该翻谁」。
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('visible', ['p1-0', 'p1-1', 'p1-2'])
    await flushPromises()
    const before = apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate').length
    expect(before).toBe(2)

    await wrapper.setProps({ file: bFile })
    await flushPromises()
    // Drain the two in-flight requests: nothing must be sent against the new file.
    for (const r of pending.splice(0)) r({ translation: { text: 'x' } })
    await flushPromises()
    await flushPromises()
    expect(apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate').length).toBe(before)
  })

  it('resets the PDF rail when a new file is opened after A finished', async () => {
    apiPost.mockReset()
    apiPost.mockImplementation((url: string, body: { path?: string }) => {
      if (url === '/api/fs/pdf-text') {
        return Promise.resolve({ pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: body.path ?? '', page: 1 }] }] })
      }
      return Promise.resolve({ translation: { text: '译文' } })
    })
    const aFile = { name: 'a.pdf', path: 'a.pdf', isPdf: true, content: null }
    const bFile = { name: 'b.pdf', path: 'b.pdf', isPdf: true, content: null }
    const wrapper = mountViewer({ file: aFile })
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)

    await wrapper.setProps({ file: bFile })
    await flushPromises()
    // Closed for the new file: nothing of A's rail remains.
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(false)
  })

  it('does not request block translations just because a text document opened', async () => {
    apiPost.mockReset()
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') {
        return Promise.resolve({
          pages: [{ page: 1, kind: 'text', blocks: [
            { id: 'p1-0', text: 'First paragraph of the paper', page: 1 },
            { id: 'p1-1', text: 'Second paragraph of the paper', page: 1 },
          ] }],
        })
      }
      return Promise.resolve({ translation: { text: '译文' } })
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()

    // Lazy: the panel reports which blocks are in view via `visible`; nothing is
    // translated on open.
    const blockCalls = apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate')
    expect(blockCalls).toHaveLength(0)

    // A visible block gets translated once.
    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    panel.vm.$emit('visible', ['p1-0'])
    await flushPromises()
    const afterFirst = apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate')
    expect(afterFirst.filter((c) => (c[1] as { text: string }).text.startsWith('First'))).toHaveLength(1)
    expect(panel.props('translations')).toMatchObject({ 'p1-0': '译文' })

    // Reporting the same block again does not re-send it.
    panel.vm.$emit('visible', ['p1-0'])
    await flushPromises()
    const afterSecond = apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate')
    expect(afterSecond.filter((c) => (c[1] as { text: string }).text.startsWith('First'))).toHaveLength(1)
  })

  /**
   * 没有队列之后的新规矩：眼前这一屏翻完了，就顺着当前页往下/往上各 3 页续翻，
   * 翻完这 6 页就停 —— 不再往后找，也不记住扫过的段。
   */
  it('continues 3 pages down and up from the page in view, then stops', async () => {
    apiPost.mockReset()
    const pages = Array.from({ length: 12 }, (_, i) => ({
      page: i + 1,
      kind: 'text',
      blocks: [{ id: `p${i + 1}-0`, text: `Paragraph on page ${i + 1}`, page: i + 1 }],
    }))
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') return Promise.resolve({ pages })
      return Promise.resolve({ translation: { text: '译文' } })
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()

    // 用户停在第 6 页：可见块报上来。
    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    panel.vm.$emit('visible', ['p6-0'])
    await flushPromises()
    await flushPromises()
    await flushPromises()

    const translated = apiPost.mock.calls
      .filter((c) => c[0] === '/api/ai/translate')
      .map((c) => (c[1] as { text: string }).text)
    // 第 6 页往下/往上各 3 页：3..9 页全翻。
    for (const n of [3, 4, 5, 6, 7, 8, 9]) {
      expect(translated).toContain(`Paragraph on page ${n}`)
    }
    // 第 2 页和第 10 页在范围外：不翻。
    expect(translated).not.toContain('Paragraph on page 2')
    expect(translated).not.toContain('Paragraph on page 10')
  })

  /**
   * 用户滚动时，翻完手上的先翻「眼睛现在正看着的那段」，而不是继续按顺序往下：
   * 这是「扫过去的段不该排在用户正看的段前面」那条要求。
   */
  it('prefers the block the reader is looking at over one further down the page range', async () => {
    apiPost.mockReset()
    const resolvers: Array<() => void> = []
    const pages = [
      { page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'One', page: 1 }] },
      { page: 2, kind: 'text', blocks: [{ id: 'p2-0', text: 'Two', page: 2 }] },
      { page: 3, kind: 'text', blocks: [{ id: 'p3-0', text: 'Three', page: 3 }] },
    ]
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') return Promise.resolve({ pages })
      return new Promise((resolve) => {
        resolvers.push(() => resolve({ translation: { text: '译文' } }))
      })
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    // 眼前只有第 1 页那段：开始翻它（并发 2，但只有一块可翻）。
    panel.vm.$emit('visible', ['p1-0'])
    await flushPromises()
    expect(apiPost.mock.calls.filter((c) => c[0] === '/api/ai/translate')).toHaveLength(1)

    // 翻完这段的同一时刻，用户滚到了第 3 页：下一段必须是第 3 页的，不是第 2 页的。
    panel.vm.$emit('visible', ['p3-0'])
    await flushPromises()
    for (const r of resolvers.splice(0)) r()
    await flushPromises()
    await flushPromises()
    const texts = apiPost.mock.calls
      .filter((c) => c[0] === '/api/ai/translate')
      .map((c) => (c[1] as { text: string }).text)
    expect(texts[0]).toBe('One')
    expect(texts[1]).toBe('Three')
  })

  it('folds the rail when the pdftrans feature is switched off while it is open', async () => {
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({
      pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'Hello world', page: 1 }] }],
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)

    // The server reports the switch turned off (e.g. from another tab).
    syncServerFeatures([{ id: 'pdftrans', enabled: false } as never])
    await flushPromises()
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(false)
    syncServerFeatures([])
  })

  it('translates a Chinese text with a Chinese UI into English, not back into Chinese', async () => {
    apiPost.mockReset()
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') {
        return Promise.resolve({
          pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: '本文提出了一种新的注意力机制', page: 1 }] }],
        })
      }
      return Promise.resolve({ translation: { text: '译文' } })
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('visible', ['p1-0'])
    await flushPromises()
    const blockCall = apiPost.mock.calls.find((c) => c[0] === '/api/ai/translate')
    expect(blockCall).toBeTruthy()
    expect((blockCall![1] as { targetLang: string }).targetLang).toBe('en')
  })

  it('translates an English-UI PDF whose text is English into Chinese, not back into English', async () => {
    // 英文界面 + 英文原文：源语言与界面语言相同 → 翻成另一个界面语言（zh）。
    apiPost.mockReset()
    apiPost.mockImplementation((url: string) => {
      if (url === '/api/fs/pdf-text') {
        return Promise.resolve({
          pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'This is an English paper about attention.', page: 1 }] }],
        })
      }
      return Promise.resolve({ translation: { text: '译文' } })
    })
    i18nLocaleOverride.value = 'en'
    try {
      const wrapper = mountViewer()
      await wrapper.find('.translate-btn').trigger('click')
      await flushPromises()
      wrapper.findComponent({ name: 'PdfTranslationPanel' }).vm.$emit('visible', ['p1-0'])
      await flushPromises()
      const blockCall = apiPost.mock.calls.find((c) => c[0] === '/api/ai/translate')
      expect(blockCall).toBeTruthy()
      expect((blockCall![1] as { targetLang: string }).targetLang).toBe('zh')
    } finally {
      i18nLocaleOverride.value = ''
    }
  })

  it('stacks page above translation when the container is narrow and splits side by side when wide', async () => {
    const origRO = globalThis.ResizeObserver
    let roCallback: (() => void) | undefined
    class FakeResizeObserver {
      constructor(cb: () => void) { roCallback = cb }
      observe() {}
      disconnect() {}
    }
    globalThis.ResizeObserver = FakeResizeObserver as unknown as typeof ResizeObserver
    try {
      const wrapper = mountViewer()
      const content = wrapper.find('.file-viewer-content').element as HTMLElement
      let width = 400
      content.getBoundingClientRect = () => ({ right: width, left: 0, width, top: 0, bottom: 800, height: 800, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
      roCallback?.()
      await wrapper.vm.$nextTick()

      await openTranslation(wrapper)
      const divider = wrapper.findComponent({ name: 'SplitDivider' })
      expect(divider.props('orientation')).toBe('vertical')

      const split = wrapper.find('.pdf-trans-split').element as HTMLElement
      split.getBoundingClientRect = () => ({ right: 400, left: 0, width: 400, top: 0, bottom: 800, height: 800, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
      // 拖到 y=500 → 译文栏高 = 800 - 500 = 300
      divider.vm.$emit('dragmove', 500)
      await wrapper.vm.$nextTick()
      expect((wrapper.find('.pdf-trans-panel-stub').element as HTMLElement).style.height).toBe('300px')

      // 拖到最下：译文栏不能窄到看不见
      divider.vm.$emit('dragmove', 800)
      await wrapper.vm.$nextTick()
      expect((wrapper.find('.pdf-trans-panel-stub').element as HTMLElement).style.height).toBe('140px')

      // 同一个窗口把面板拉宽（或宽屏桌面）→ 自动改回左右分栏
      width = 900
      roCallback?.()
      await wrapper.vm.$nextTick()
      expect(divider.props('orientation')).toBe('horizontal')
    } finally {
      globalThis.ResizeObserver = origRO
    }
  })

  it('keeps the stacked layout from pushing the translation rail out of view (CSS contract)', () => {
    const src = readFileSync(resolve(__dirname, '../FileViewer.vue'), 'utf8')
    const style = src.slice(src.indexOf('<style scoped>'))
    expect(style).toMatch(/\.pdf-trans-split > :first-child\s*\{[^}]*min-height:\s*0/)
    expect(style).toMatch(/\.pdf-trans-split\.is-stacked\s*\{[^}]*flex-direction:\s*column/)
    expect(style).toMatch(/\.pdf-trans-split\.is-stacked > \.pdf-trans-panel\s*\{[^}]*min-height:\s*0/)
    expect(style).not.toMatch(/@media \(max-width: 720px\)/)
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

  /**
   * 译文栏右上角的关闭按钮。
   *
   * 关掉只是把栏收起来：译文留着（服务端按内容缓存，下次点翻译直接铺上），
   * 页面上那个框要跟着撤掉——它是点栏里某一段画的，栏没了它就没有对应物了。
   */
  it('hides the translation rail when its close button is clicked', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)

    await wrapper.find('.panel-close').trigger('click')
    await wrapper.vm.$nextTick()

    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(false)
    // 关掉之后不该还留着上一份译文：重新打开时由服务端缓存铺回来
    const preview = wrapper.findComponent({ name: 'PdfPreview' })
    expect(preview.exists()).toBe(true)
  })

  it('re-opens the rail on a second click after it was closed', async () => {
    const wrapper = mountViewer()
    await openTranslation(wrapper)
    await wrapper.find('.panel-close').trigger('click')
    await wrapper.vm.$nextTick()
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(false)

    await openTranslation(wrapper)
    expect(wrapper.find('.pdf-trans-panel-stub').exists()).toBe(true)
  })

  /**
   * 反向联动：在左边 PDF 页面上单击一段原文 → 右边译文栏滚到对应那一段。
   *
   * 传给 PdfPreview 的必须是当前文档的段落（它靠这份名单和点击位置算出
   * 「点中了哪一段」）；译文栏没开时不传，单击页面就什么都不做。
   */
  it('hands the paragraphs to PdfPreview only while the rail is open', async () => {
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({
      pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'Hello', page: 1 }] }],
    })
    const wrapper = mountViewer()
    // 栏没开：不传段落
    expect(wrapper.findComponent({ name: 'PdfPreview' }).props('blocks')).toEqual([])

    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()
    const blocks = wrapper.findComponent({ name: 'PdfPreview' }).props('blocks') as Array<{ id: string }>
    expect(blocks.map((b) => b.id)).toEqual(['p1-0'])
  })

  it('frames the paragraph clicked on the PDF page (same box as the other direction) without scrolling the page away', async () => {
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({
      pages: [{ page: 1, kind: 'text', blocks: [
        { id: 'p1-0', text: 'First', page: 1 },
        { id: 'p1-1', text: 'Second', page: 1 },
      ] }],
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()

    const preview = wrapper.findComponent({ name: 'PdfPreview' })
    highlightBlock.mockClear()

    preview.vm.$emit('pick-block', { id: 'p1-1', page: 1 })
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    expect(panel.props('selectedId')).toBe('p1-1')
    expect(panel.props('pickSeq')).toBe(1)
    // 页面上同样要框出这一段（和点译文那一下一致），但不许把页面滚走
    expect(highlightBlock).toHaveBeenCalledWith({ id: 'p1-1', page: 1 }, { scroll: false })
  })

  it('counts each click on the page so the same paragraph can be picked twice', async () => {
    apiPost.mockReset()
    apiPost.mockResolvedValueOnce({
      pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'First', page: 1 }] }],
    })
    const wrapper = mountViewer()
    await wrapper.find('.translate-btn').trigger('click')
    await flushPromises()
    await flushPromises()

    const preview = wrapper.findComponent({ name: 'PdfPreview' })
    preview.vm.$emit('pick-block', { id: 'p1-0', page: 1 })
    await flushPromises()
    preview.vm.$emit('pick-block', { id: 'p1-0', page: 1 })
    await flushPromises()

    const panel = wrapper.findComponent({ name: 'PdfTranslationPanel' })
    expect(panel.props('pickSeq')).toBe(2)
    expect(panel.props('selectedId')).toBe('p1-0')
  })
})
