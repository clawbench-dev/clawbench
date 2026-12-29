import { describe, expect, it } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import en from '@/i18n/locales/en'
import RichTextBlock from '../RichTextBlock.vue'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { configureMarkedRenderer } from '@/utils/markedConfig'
import { splitTableBlocks } from '@/utils/tableBlockSplit'

configureMarkedRenderer()

const i18n = createI18n({ legacy: false, locale: 'en', messages: { en } })

function tableBlock(table: string): string {
  return '<div class="table-block-wrapper word-wrap">'
    + '<div class="table-block-header"><span class="table-block-label">Table</span></div>'
    + `<div class="table-wrap">${table}</div></div>`
}

const NUMERIC = '<table><thead><tr><th>region</th><th>q1</th></tr></thead>'
  + '<tbody><tr><td>East</td><td>10</td></tr><tr><td>West</td><td>5</td></tr></tbody></table>'

const TEXT = '<table><thead><tr><th>name</th><th>city</th></tr></thead>'
  + '<tbody><tr><td>ann</td><td>paris</td></tr><tr><td>bob</td><td>berlin</td></tr></tbody></table>'

function mountBlock(html: string, streaming = false) {
  return mount(RichTextBlock, {
    props: { html, streaming },
    global: { plugins: [i18n], stubs: { teleport: true } },
    attachTo: document.body,
  })
}

describe('RichTextBlock', () => {
  it('keeps rendered formulas and single plain values when a Markdown table becomes interactive', async () => {
    const md = [
      '| 过程 | 熵变 $\\Delta S_{\\text{气}}$ |',
      '| --- | --- |',
      '| $T_r=400\\text{ K}$（可逆） | $0$ |',
      '| &lt;b&gt; $\\sqrt{4}$ | $-19.14$ |',
      '| `$x$` | $+25.52$ |',
    ].join('\n')
    const html = renderMarkdownHtml(md)
    const wrapper = mountBlock(html, true)
    expect(wrapper.findAll('table .katex')).toHaveLength(6)
    await wrapper.setProps({ streaming: false })
    expect(wrapper.findAll('.dt-grid .katex')).toHaveLength(6)
    expect(wrapper.find('th .katex-html').exists()).toBe(true)
    expect(wrapper.find('td .sqrt svg path[d]').exists()).toBe(true)
    expect(wrapper.find('td b').exists()).toBe(false)
    const table = splitTableBlocks(html, true).find(s => s.kind === 'table')
    expect(table?.rows.map(r => r[1])).toEqual(['0', '-19.14', '+25.52'])
    wrapper.unmount()
  })

  it('renders a numeric table through the shared DataTable', () => {
    const wrapper = mountBlock(`<p>before</p>${tableBlock(NUMERIC)}<p>after</p>`)
    expect(wrapper.find('.dt').exists()).toBe(true)
    expect(wrapper.findAll('.dt-grid tbody tr')).toHaveLength(2)
    // 表头栏也在组件里（标题就是简单表/数据表的切换器）
    expect(wrapper.find('.dt-head').exists()).toBe(true)
    expect(wrapper.text()).toContain('before')
    expect(wrapper.text()).toContain('after')
    wrapper.unmount()
  })

  it('renders a text table through the same control, in simple mode', () => {
    const wrapper = mountBlock(tableBlock(TEXT))
    expect(wrapper.find('.dt').exists()).toBe(true)
    expect(wrapper.find('.dt').classes()).not.toContain('is-data')
    expect(wrapper.find('.dt-bar').exists()).toBe(false)
    wrapper.unmount()
  })

  it('keeps table-cell links clickable after the turn settles', async () => {
    const md = [
      '| 项目 | 链接 |',
      '| --- | --- |',
      '| A | https://example.com/a |',
      '| B | [文档](https://example.com/doc) |',
      '| C | github.com/foo/bar |',
    ].join('\n')
    const html = renderMarkdownHtml(md)
    const wrapper = mountBlock(html, true)
    expect(wrapper.findAll('table .md-external-link')).toHaveLength(3)
    await wrapper.setProps({ streaming: false })

    const links = wrapper.findAll('.dt-grid .md-external-link')
    expect(links).toHaveLength(3)
    expect(links.map(l => l.attributes('data-href'))).toEqual([
      'https://example.com/a',
      'https://example.com/doc',
      'https://github.com/foo/bar',
    ])
    expect(links[1].text()).toBe('文档')

    // 排序 / 筛选 / 复制读的是纯文本 rows，不夹带链接标记
    const table = splitTableBlocks(html, true).find(s => s.kind === 'table')
    expect(table?.rows.map(r => r[1])).toEqual([
      'https://example.com/a',
      '文档',
      'github.com/foo/bar',
    ])
    wrapper.unmount()
  })

  it('keeps links clickable when a Markdown table becomes interactive', async () => {
    const md = [
      '| [Docs](https://example.com/h) | link |',
      '| --- | --- |',
      '| A | see https://example.com/a?x=1&y=2 now |',
      '| B | [**doc** $x^2$](https://example.com/doc "the title") |',
      '| C | http://localhost:5173/app |',
      '| D | plain |',
    ].join('\n')
    const html = renderMarkdownHtml(md)
    const wrapper = mountBlock(html, true)
    const hrefs = () => wrapper.findAll('table .md-external-link').map(a => a.attributes('data-href'))
    const expected = [
      'https://example.com/h',
      'https://example.com/a?x=1&y=2',
      'https://example.com/doc',
      'http://localhost:5173/app',
    ]
    expect(hrefs()).toEqual(expected)
    await wrapper.setProps({ streaming: false })
    expect(wrapper.find('.dt-grid').exists()).toBe(true)
    expect(hrefs()).toEqual(expected)

    const doc = wrapper.find('.md-external-link[title="the title"]')
    expect(doc.attributes()).toMatchObject({ role: 'link', tabindex: '0' })
    expect(doc.text()).toContain('doc')
    expect(doc.find('.katex').exists()).toBe(true)

    // Sorting, filtering and copying still work on plain text.
    const table = splitTableBlocks(html, true).find(s => s.kind === 'table')
    expect(table?.headers).toEqual(['Docs', 'link'])
    expect(table?.rows.map(r => r[1])).toEqual([
      'see https://example.com/a?x=1&y=2 now', 'doc x^2', 'http://localhost:5173/app', 'plain',
    ])
    wrapper.unmount()
  })

  it('takes only an external address and a title over from a link', () => {
    const wrapper = mountBlock(tableBlock('<table><thead><tr><th>a</th></tr></thead><tbody>'
      + '<tr><td><span class="md-external-link" data-href="javascript:alert(1)">bad</span></td></tr>'
      + '<tr><td><span class="md-external-link" data-href="https://e.test/&quot; onclick=&quot;x" onclick="x" style="color:red">&lt;b&gt;ok</span></td></tr>'
      + '</tbody></table>'))
    const links = wrapper.findAll('.dt-grid .md-external-link')
    expect(links).toHaveLength(1)
    expect(Object.keys(links[0].attributes()).sort()).toEqual(['class', 'data-href', 'role', 'tabindex'])
    expect(links[0].text()).toBe('<b>ok')
    expect(wrapper.find('.dt-grid b').exists()).toBe(false)
    expect(wrapper.findAll('.dt-grid td')[0].text()).toBe('bad')
    wrapper.unmount()
  })

  it('does not split while streaming', () => {
    const wrapper = mountBlock(tableBlock(NUMERIC), true)
    expect(wrapper.find('.dt').exists()).toBe(false)
    expect(wrapper.find('table').exists()).toBe(true)
    wrapper.unmount()
  })
})
