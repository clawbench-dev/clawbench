import { afterEach, describe, expect, it, vi } from 'vitest'

const renderMarkdownHtml = vi.hoisted(() => vi.fn())

vi.mock('@/composables/useMarkdownRenderer.ts', () => ({ renderMarkdownHtml }))

import { clearCommitMessageCache, renderCommitMessageHtml } from '@/utils/commitMessage'

/**
 * A commit body is Markdown by convention, and it is shown in two places (the
 * chat hash card and the history panel) that must agree. These tests pin the
 * contract both of them rely on.
 */

afterEach(() => {
  clearCommitMessageCache()
  renderMarkdownHtml.mockReset()
})

describe('renderCommitMessageHtml', () => {
  it('renders through the shared markdown pipeline', () => {
    renderMarkdownHtml.mockReturnValue('<p><strong>why</strong></p>')

    expect(renderCommitMessageHtml('**why**')).toBe('<p><strong>why</strong></p>')
    expect(renderMarkdownHtml).toHaveBeenCalledTimes(1)
  })

  it('skips the annotation passes, so a hash inside a body is not a new card', () => {
    renderMarkdownHtml.mockReturnValue('')

    renderCommitMessageHtml('see a3d2761')

    // Annotating hashes here would let a click open another commit card on top
    // of the one showing the body.
    expect(renderMarkdownHtml).toHaveBeenCalledWith('see a3d2761', {
      skipEnhancements: true,
      wrapTables: false,
    })
  })

  it('leaves sanitising to the pipeline default (a commit body is untrusted)', () => {
    renderMarkdownHtml.mockReturnValue('')

    renderCommitMessageHtml('<script>alert(1)</script>')

    const options = renderMarkdownHtml.mock.calls[0][1] as Record<string, unknown>
    expect(options.sanitize).toBeUndefined()
  })

  it('returns an empty string for an empty or whitespace-only body', () => {
    expect(renderCommitMessageHtml('')).toBe('')
    expect(renderCommitMessageHtml('   \n\n ')).toBe('')
    expect(renderMarkdownHtml).not.toHaveBeenCalled()
  })

  it('renders each distinct body once', () => {
    renderMarkdownHtml.mockReturnValue('<p>x</p>')

    renderCommitMessageHtml('same body')
    renderCommitMessageHtml('same body')

    expect(renderMarkdownHtml).toHaveBeenCalledTimes(1)
    // A different body is a different render.
    renderCommitMessageHtml('other body')
    expect(renderMarkdownHtml).toHaveBeenCalledTimes(2)
  })

  it('falls back to escaped plain text instead of an empty card', () => {
    renderMarkdownHtml.mockImplementation(() => { throw new Error('boom') })

    const html = renderCommitMessageHtml('a < b && c > d')

    expect(html).toContain('&lt;')
    expect(html).toContain('&amp;&amp;')
    expect(html).not.toContain('<b')
  })

  it('drops the cache on request', () => {
    renderMarkdownHtml.mockReturnValue('<p>x</p>')
    renderCommitMessageHtml('body')
    renderCommitMessageHtml('body')
    expect(renderMarkdownHtml).toHaveBeenCalledTimes(1)

    clearCommitMessageCache()
    renderCommitMessageHtml('body')

    expect(renderMarkdownHtml).toHaveBeenCalledTimes(2)
  })
})
