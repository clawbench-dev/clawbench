import { afterEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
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
    const block = wrapper.findAll('.pdf-trans-block')[0]
    expect(block.text()).toContain('翻译中')
    // 正在翻的那一段：有占位灰条（扫光由 .skeleton-block 承载）+ 小转圈，
    // 原文文字让位给占位条。
    expect(block.classes()).toContain('is-pending')
    expect(block.findAll('.pdf-trans-placeholder-line').length).toBeGreaterThanOrEqual(2)
    expect(block.find('.pdf-trans-busy .li-spinner').exists()).toBe(true)
    expect(block.find('.pdf-trans-zh').exists()).toBe(false)
  })

  it('turns the page label spinner on only for the page with a block in flight', () => {
    const wrapper = mountPanel({ pending: { 'p2-0': true } })
    const pages = wrapper.findAll('.pdf-trans-page')
    expect(pages[0].find('.pdf-trans-page-label .li-spinner').exists()).toBe(false)
    expect(pages[1].find('.pdf-trans-page-label .li-spinner').exists()).toBe(true)
  })

  it('shows a top status that says whether translation is still running or has stopped', () => {
    const running = mountPanel({ pending: { 'p1-0': true } })
    expect(running.find('.pdf-trans-status.is-translating').text()).toContain('翻译中')
    expect(running.find('.pdf-trans-status .li-spinner').exists()).toBe(true)
    // 顶部进度条只在「在翻」时出现
    expect(running.find('.busy-bar').exists()).toBe(true)

    const stopped = mountPanel({ translations: { 'p1-0': '译好了' } })
    expect(stopped.find('.pdf-trans-status.is-done').text()).toContain('已结束')
    expect(stopped.find('.pdf-trans-status .li-spinner').exists()).toBe(false)
    expect(stopped.find('.busy-bar').exists()).toBe(false)

    const failed = mountPanel({ failed: 1 })
    expect(failed.find('.pdf-trans-status.is-failed').text()).toContain('翻译失败')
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


  /**
   * 懒翻译：只把眼前看得见的块报给父组件（emit visible），父组件据此决定翻谁。
   * 修之前打开 PDF 就把整篇所有块串行逐块发给模型（100 段 = 100 次调用）。
   */
  describe('visible blocks reporting', () => {
    const origIO = globalThis.IntersectionObserver
    let callbacks: Array<(entries: Array<Record<string, unknown>>) => void>
    let observed: Element[]
    let unobserved: Element[]

    afterEach(() => {
      globalThis.IntersectionObserver = origIO
    })

    function installIO() {
      callbacks = []
      observed = []
      unobserved = []
      globalThis.IntersectionObserver = class {
        constructor(cb: (entries: Array<Record<string, unknown>>) => void) {
          callbacks.push(cb)
        }
        observe(el: Element) { observed.push(el) }
        unobserve(el: Element) { unobserved.push(el) }
        disconnect() {}
      } as unknown as typeof IntersectionObserver
    }

    function fireVisible(els: Element[], visible = true) {
      for (const cb of callbacks) {
        cb(els.map((target) => ({ target, isIntersecting: visible })))
      }
    }

    async function mountLazy(props = {}) {
      installIO()
      const wrapper = mountPanel(props)
      await nextTick()
      await nextTick()
      return wrapper
    }

    it('observes blocks but reports none until they enter the viewport', async () => {
      const wrapper = await mountLazy()
      // 3 块都被观察，但还没进视口 → 一条「眼前有什么」都不报。
      expect(observed.length).toBeGreaterThanOrEqual(3)
      expect(callbacks.length).toBeGreaterThan(0)
      expect(wrapper.emitted('visible')).toBeUndefined()
    })

    it('ignores a tall block that only barely intersects the viewport', async () => {
      const wrapper = await mountLazy()
      const tall = wrapper.findAll('.pdf-trans-block')[0].element
      // 块比面板还高：只有顶部边缘刚碰进视口（ratio 0.01，可见高度 10px）。
      for (const cb of callbacks) {
        cb([{
          target: tall,
          isIntersecting: true,
          intersectionRatio: 0.01,
          boundingClientRect: { height: 2000 },
          rootBounds: { height: 800 },
          intersectionRect: { height: 10 },
        }])
      }
      await nextTick()
      expect(wrapper.emitted('visible')).toBeUndefined()
    })

    it('reports the blocks in view, nearest to the viewport centre first', async () => {
      const wrapper = await mountLazy()
      const blocks = wrapper.findAll('.pdf-trans-block')
      // jsdom 不做布局：给每块一个盒子，第 2 块更靠近视口中心。
      const box = (el: Element, top: number) => {
        (el as HTMLElement).getBoundingClientRect = () => ({ top, height: 20, bottom: top + 20, left: 0, right: 100, width: 100, x: 0, y: top, toJSON: () => ({}) }) as DOMRect
      }
      box(blocks[0].element, 10)
      box(blocks[1].element, 90)
      box(blocks[2].element, 400)
      const body = wrapper.find('.pdf-trans-body').element as HTMLElement
      body.getBoundingClientRect = () => ({ top: 0, height: 200, bottom: 200, left: 0, right: 100, width: 100, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect

      fireVisible(blocks.map((b) => b.element))
      await nextTick()
      const emitted = wrapper.emitted('visible')
      expect(emitted).toBeTruthy()
      expect(emitted![emitted!.length - 1][0]).toEqual(['p1-1', 'p1-0', 'p2-0'])
    })

    it('drops a block from the report once it scrolls out of view', async () => {
      const wrapper = await mountLazy()
      const first = wrapper.findAll('.pdf-trans-block')[0].element
      const second = wrapper.findAll('.pdf-trans-block')[1].element
      fireVisible([first, second])
      await nextTick()
      expect(wrapper.emitted('visible')!.at(-1)![0]).toEqual(['p1-0', 'p1-1'])

      // 第一块滚出视口：只剩第二块。
      fireVisible([first], false)
      await nextTick()
      expect(wrapper.emitted('visible')!.at(-1)![0]).toEqual(['p1-1'])
    })

    it('keeps watching blocks that already have a translation (scrolling back must re-report them)', async () => {
      const wrapper = await mountLazy({ translations: { 'p1-0': '已译' } })
      // 已译好的块也要被观察：用户滚回来时父组件要能从名单里看到它。
      expect(observed.length).toBeGreaterThanOrEqual(3)
      const first = wrapper.findAll('.pdf-trans-block')[0].element
      fireVisible([first])
      await nextTick()
      expect(wrapper.emitted('visible')!.at(-1)![0]).toEqual(['p1-0'])
    })

    it('clears the visible report when the document is replaced', async () => {
      const wrapper = await mountLazy()
      fireVisible([wrapper.findAll('.pdf-trans-block')[0].element])
      await nextTick()
      expect(wrapper.emitted('visible')!.at(-1)![0]).toEqual(['p1-0'])

      // 换了一篇文档：旧的可见名单必须作废，否则会把上一份的块 id 报上去。
      await wrapper.setProps({
        pages: [{ page: 1, kind: 'text', blocks: [{ id: 'p1-0', text: 'New doc', page: 1 }] }],
      })
      await nextTick()
      await nextTick()
      expect(wrapper.emitted('visible')!.at(-1)![0]).toEqual([])
    })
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

  /**
   * 在 PDF 页面上点了一段原文 → 译文栏滚到它对应的那一段。
   *
   * 只滚译文栏自己的滚动区（写 scrollTop），不做平滑滚动；同一段连点两次
   * 也照样滚（靠 pickSeq 加一，而不是盯着 selectedId 变）。
   */
  describe('scrolling to the block picked on the page', () => {
    /** jsdom 没有布局：给滚动区和目标块一个真值的盒子。 */
    function stubGeometry(wrapper: ReturnType<typeof mountPanel>, blockTop: number) {
      const body = wrapper.find('.pdf-trans-body').element as HTMLElement
      Object.defineProperties(body, {
        clientHeight: { configurable: true, value: 400 },
        scrollHeight: { configurable: true, value: 2000 },
        clientTop: { configurable: true, value: 0 },
        scrollTop: { configurable: true, writable: true, value: 0 },
      })
      body.getBoundingClientRect = () => ({
        top: 0, left: 0, right: 400, bottom: 400, width: 400, height: 400, x: 0, y: 0,
        toJSON: () => ({}),
      }) as DOMRect
      for (const el of wrapper.findAll('.pdf-trans-block')) {
        const node = el.element as HTMLElement
        const isTarget = node.dataset.blockId === 'p2-0'
        const contentTop = isTarget ? blockTop : 0
        // 真 DOM 里块会跟着滚动一起走：top 是「内容里的位置 - 已经滚了多少」。
        node.getBoundingClientRect = () => {
          const top = contentTop - (body.scrollTop || 0)
          return {
            top, left: 0, right: 400, bottom: top + 40, width: 400, height: 40, x: 0, y: 0,
            toJSON: () => ({}),
          } as DOMRect
        }
      }
      return body
    }

    it('scrolls the rail to the block selected from the PDF page', async () => {
      const wrapper = mountPanel({ selectedId: 'p2-0', pickSeq: 1 })
      // 目标块的中心在滚动区顶部下方 1200px 处：滚到 1200 - 200 = 1000
      const body = stubGeometry(wrapper, 1180)
      await wrapper.setProps({ pickSeq: 2 })
      await nextTick()
      await nextTick()
      expect(body.scrollTop).toBe(1000)
    })

    it('scrolls again when the same block is picked twice', async () => {
      const wrapper = mountPanel({ selectedId: 'p2-0', pickSeq: 1 })
      const body = stubGeometry(wrapper, 1180)
      await wrapper.setProps({ pickSeq: 2 })
      await nextTick()
      await nextTick()
      expect(body.scrollTop).toBe(1000)

      // 用户把译文栏滚走了，又在页面上点了同一段：还要滚回来。
      body.scrollTop = 0
      await wrapper.setProps({ pickSeq: 3 })
      await nextTick()
      await nextTick()
      expect(body.scrollTop).toBe(1000)
    })

    it('does nothing when no block is selected', async () => {
      const wrapper = mountPanel({ selectedId: '', pickSeq: 1 })
      const body = stubGeometry(wrapper, 1180)
      await wrapper.setProps({ pickSeq: 2 })
      await nextTick()
      await nextTick()
      expect(body.scrollTop).toBe(0)
    })
  })
})
