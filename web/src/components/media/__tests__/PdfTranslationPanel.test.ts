import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import PdfTranslationPanel from '../PdfTranslationPanel.vue'
import en from '@/i18n/locales/en'
import zh from '@/i18n/locales/zh'

const i18n = createI18n({ legacy: false, locale: 'zh', messages: { en, zh } })

const PAGES = [
  {
    page: 1,
    kind: 'text',
    blocks: [
      { id: 'p1-0', text: 'Attention Is All You Need', page: 1, x: 211, x2: 400, y: 630, y2: 647 },
      { id: 'p1-1', text: 'Provided proper attribution…', page: 1, x: 125, x2: 487, y: 710, y2: 722 },
    ],
  },
  {
    page: 2,
    kind: 'text',
    blocks: [
      { id: 'p2-0', text: 'Recurrent neural networks…', page: 2, x: 108, x2: 504, y: 642, y2: 696 },
    ],
  },
]

function mountPanel(props = {}) {
  return mount(PdfTranslationPanel, {
    props: {
      pages: PAGES,
      translations: {},
      pending: {},
      selectedId: '',
      loading: false,
      filePath: 'papers/attention.pdf',
      ...props,
    },
    global: { plugins: [i18n] },
  })
}

describe('PdfTranslationPanel', () => {
  it('renders one block per paragraph, grouped by page', () => {
    const wrapper = mountPanel()
    expect(wrapper.findAll('.pdf-trans-page')).toHaveLength(2)
    expect(wrapper.findAll('.pdf-trans-block')).toHaveLength(3)
  })

  it('shows the translation when there is one, otherwise the original text', () => {
    const wrapper = mountPanel({
      translations: { 'p1-0': '注意力就是你所需要的一切' },
    })
    const blocks = wrapper.findAll('.pdf-trans-block')
    expect(blocks[0].find('.pdf-trans-zh').text()).toBe('注意力就是你所需要的一切')
    // 默认不显示原文，只显示译文
    expect(blocks[0].find('.pdf-trans-en').exists()).toBe(false)
    // 还没翻的那一块显示原文，不是空白
    expect(blocks[1].text()).toContain('Provided proper attribution')
  })

  it('hides the original under every translation by default, and the switch reveals it', async () => {
    const wrapper = mountPanel({
      translations: { 'p1-0': '注意力就是你所需要的一切' },
    })
    expect(wrapper.findAll('.pdf-trans-en')).toHaveLength(0)
    const checkbox = wrapper.find('.pdf-trans-orig-toggle input[type="checkbox"]')
    expect((checkbox.element as HTMLInputElement).checked).toBe(false)

    await checkbox.setValue(true)
    const first = wrapper.findAll('.pdf-trans-block')[0]
    expect(first.find('.pdf-trans-en').exists()).toBe(true)
    expect(first.find('.pdf-trans-en').text()).toBe('Attention Is All You Need')

    await checkbox.setValue(false)
    expect(wrapper.findAll('.pdf-trans-en')).toHaveLength(0)
  })

  it('shows a placeholder while a block is being translated', () => {
    const wrapper = mountPanel({ pending: { 'p1-0': true } })
    expect(wrapper.findAll('.pdf-trans-block')[0].text()).toContain('翻译中')
  })

  /**
   * 这次的核心：译文栏必须被划选菜单认得。
   *
   * useQuoteQuestion's quotableContainer is a WHITELIST of selectors; a region
   * that is not in it (or lacks data-quotable) produces no bar at all. This
   * test asserts the two things the quote system needs: the attribute, and the
   * file path that becomes the quote card's label.
   */
  it('is a quotable region so a drag surfaces the 讨论/引用 menu', () => {
    const wrapper = mountPanel()
    const body = wrapper.find('.pdf-trans-body')
    expect(body.exists()).toBe(true)
    expect(body.attributes('data-quotable')).toBeDefined()
    expect(body.attributes('data-quotable')).not.toBe('false')
    expect(body.attributes('data-file-path')).toBe('papers/attention.pdf')
  })

  it('emits pick with the clicked block (so the PDF can highlight it)', async () => {
    const wrapper = mountPanel()
    await wrapper.findAll('.pdf-trans-block')[0].trigger('click')
    const emitted = wrapper.emitted('pick')
    expect(emitted).toBeTruthy()
    expect(emitted![0][0]).toMatchObject({ id: 'p1-0', page: 1 })
  })

  it('marks the selected block', () => {
    const wrapper = mountPanel({ selectedId: 'p2-0' })
    const selected = wrapper.findAll('.pdf-trans-block.is-selected')
    expect(selected).toHaveLength(1)
    expect(selected[0].text()).toContain('Recurrent neural networks')
  })

  it('shows the empty message when the document has no text', () => {
    const wrapper = mountPanel({ pages: [] })
    expect(wrapper.find('.pdf-trans-empty').exists()).toBe(true)
    expect(wrapper.findAll('.pdf-trans-block')).toHaveLength(0)
  })

  it('does not leave an image page blank — shows progress or the reason it failed', () => {
    const pending = mountPanel({ pages: [{ page: 1, kind: 'image', blocks: [] }] })
    expect(pending.find('.pdf-trans-note').text()).toContain('翻译中')

    const failed = mountPanel({
      pages: [{ page: 1, kind: 'image', blocks: [], error: '这一页是图片，需要配置一个能看图的模型。' }],
    })
    expect(failed.find('.pdf-trans-note').text()).toContain('能看图')
  })

  it('renders the recognized text of an image page as a normal block', () => {
    const wrapper = mountPanel({
      pages: [{
        page: 1,
        kind: 'image',
        blocks: [{ id: 'p1-0', text: 'Scanned text', page: 1 }],
      }],
    })
    expect(wrapper.findAll('.pdf-trans-block')).toHaveLength(1)
    expect(wrapper.find('.pdf-trans-note').exists()).toBe(false)
    expect(wrapper.find('.pdf-trans-block').text()).toContain('Scanned text')
  })

  it('has a close button in the header that emits close', async () => {
    const wrapper = mountPanel()
    const btn = wrapper.find('.pdf-trans-close')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('aria-label')).toBe('关闭')

    await btn.trigger('click')
    expect(wrapper.emitted('close')).toBeTruthy()
  })

  /**
   * 图片页的译文是模型认出来再翻的，模型被要求用 Markdown 排版（标题、列表、
   * 表格）。译文栏必须把它渲染成 HTML——照搬源码会把 `##` 和 `|` 显示出来。
   */
  it('renders the translation as Markdown, not as raw source', () => {
    const wrapper = mountPanel({
      translations: { 'p1-0': '## 标题\n\n- 第一项\n- 第二项' },
    })
    const zh = wrapper.findAll('.pdf-trans-block')[0].find('.pdf-trans-zh')
    expect(zh.find('h2').exists()).toBe(true)
    expect(zh.find('h2').text()).toBe('标题')
    expect(zh.findAll('li')).toHaveLength(2)
    // 源码里的 ## 和 - 不该原样留在文本里
    expect(zh.text()).not.toContain('##')
  })

  it('keeps the untranslated source as plain text, not Markdown', () => {
    const wrapper = mountPanel()
    const zh = wrapper.findAll('.pdf-trans-block')[0].find('.pdf-trans-zh')
    // 还没翻的块显示原文：原文里的 # 就是字符本身，不该变成标题
    expect(zh.find('h2').exists()).toBe(false)
    expect(zh.text()).toContain('Attention Is All You Need')
  })

  it('keeps the original in the compare row as plain text', async () => {
    const wrapper = mountPanel({ translations: { 'p1-0': '**译文**' } })
    const checkbox = wrapper.find('.pdf-trans-orig-toggle input[type="checkbox"]')
    await checkbox.setValue(true)
    const first = wrapper.findAll('.pdf-trans-block')[0]
    // 译文按 Markdown 渲染（** → 粗体），原文仍是纯文本
    expect(first.find('.pdf-trans-zh strong').exists()).toBe(true)
    expect(first.find('.pdf-trans-en').text()).toBe('Attention Is All You Need')
  })
})
