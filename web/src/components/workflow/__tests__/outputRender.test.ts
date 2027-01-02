import { describe, expect, it, vi } from 'vitest'

/**
 * 节点产出的渲染与长文折叠判定（概览时间轴与快照页「执行记录」共用一份）。
 *
 * 从 RunStructure.vue 抽出来之后单独钉一遍：阈值（>240 字 / >4 行）、
 * 渲染走 renderMarkdownHtml 的 skipEnhancements 档、按原文缓存。
 */
const renderMarkdownHtml = vi.hoisted(() => vi.fn((text: string, opts?: { skipEnhancements?: boolean }) =>
  `<p data-skip="${String(opts?.skipEnhancements)}">${text}</p>`))
vi.mock('@/composables/useMarkdownRenderer', () => ({ renderMarkdownHtml }))

import { isLongOutput, outputHtml } from '@/components/workflow/outputRender'

describe('isLongOutput', () => {
  it('folds only when the text is long or spans more than 4 lines', () => {
    expect(isLongOutput('')).toBe(false)
    expect(isLongOutput('短产出')).toBe(false)
    expect(isLongOutput('a'.repeat(240))).toBe(false)
    expect(isLongOutput('a'.repeat(241))).toBe(true)
    // 4 行（3 个换行）不折叠，5 行才折叠
    expect(isLongOutput('1\n2\n3\n4')).toBe(false)
    expect(isLongOutput('1\n2\n3\n4\n5')).toBe(true)
  })
})

describe('outputHtml', () => {
  it('renders with chat enhancements skipped and caches by the original text', () => {
    renderMarkdownHtml.mockClear()
    const a = outputHtml('第一段')
    const b = outputHtml('第一段')
    expect(a).toBe('<p data-skip="true">第一段</p>')
    expect(b).toBe(a)
    expect(renderMarkdownHtml).toHaveBeenCalledTimes(1)
    expect(renderMarkdownHtml).toHaveBeenCalledWith('第一段', { skipEnhancements: true })
  })

  it('renders an empty string once and still hits the cache', () => {
    renderMarkdownHtml.mockClear()
    expect(outputHtml('')).toBe('<p data-skip="true"></p>')
    expect(outputHtml('')).toBe('<p data-skip="true"></p>')
    expect(renderMarkdownHtml).toHaveBeenCalledTimes(1)
  })
})
