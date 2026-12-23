import { afterEach, describe, expect, it, vi } from 'vitest'
import {
  blobToBase64,
  collectPseudoElementCss,
  inlineComputedStyles,
  logSnapshotFailure,
} from '@/utils/snapshotCapture.ts'

function fakeStyle(entries: Array<[string, string]>, content = '') {
  const style = entries.map(([p, v]) => ({ prop: p, value: v }))
  if (content) style.push({ prop: 'content', value: content })
  const api = {
    length: style.length,
    getPropertyValue: (p: string) => style.find((s) => s.prop === p)?.value ?? '',
    item: (i: number) => style[i]?.prop ?? '',
  }
  style.forEach((s, i) => {
    ;(api as unknown as Record<number, string>)[i] = s.prop
  })
  return api as unknown as CSSStyleDeclaration
}

afterEach(() => {
  vi.restoreAllMocks()
})

describe('inlineComputedStyles', () => {
  it('copies computed declarations, drops external urls, keeps data urls', () => {
    const src = document.createElement('div')
    const dst = document.createElement('div')
    vi.spyOn(window, 'getComputedStyle').mockReturnValue(fakeStyle([
      ['color', 'rgb(1, 2, 3)'],
      ['background-image', 'url(https://x.test/a.png)'],
      ['mask-image', 'url(data:image/png;base64,AAA)'],
      ['empty', ''],
    ]) as unknown as CSSStyleDeclaration)

    const count = inlineComputedStyles([[src, dst]])
    expect(count).toBe(2)
    const style = dst.getAttribute('style') || ''
    expect(style).toContain('color:rgb(1, 2, 3);')
    expect(style).toContain('mask-image:url(data:image/png;base64,AAA);')
    expect(style).not.toContain('background-image')
  })

  it('adds nowrap for single-line text and xmlns for inline svg', () => {
    const src = document.createElement('div')
    src.appendChild(document.createTextNode('hello'))
    const dst = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
    vi.spyOn(window, 'getComputedStyle').mockReturnValue(fakeStyle([['color', 'red']]) as unknown as CSSStyleDeclaration)
    vi.spyOn(document, 'createRange').mockReturnValue({
      selectNodeContents: () => {},
      getClientRects: () => [{ top: 10 }] as unknown as DOMRectList,
    } as unknown as Range)

    inlineComputedStyles([[src, dst]])
    expect(dst.getAttribute('style')).toContain('white-space:nowrap;')
    expect(dst.getAttribute('xmlns')).toBe('http://www.w3.org/2000/svg')
  })

  it('does not lock nowrap when text spans multiple lines', () => {
    const src = document.createElement('div')
    src.appendChild(document.createTextNode('hello world'))
    const dst = document.createElement('div')
    vi.spyOn(window, 'getComputedStyle').mockReturnValue(fakeStyle([['color', 'red']]) as unknown as CSSStyleDeclaration)
    vi.spyOn(document, 'createRange').mockReturnValue({
      selectNodeContents: () => {},
      getClientRects: () => [{ top: 0 }, { top: 20 }] as unknown as DOMRectList,
    } as unknown as Range)
    inlineComputedStyles([[src, dst]])
    expect(dst.getAttribute('style')).not.toContain('nowrap')
  })
})

describe('collectPseudoElementCss', () => {
  it('collects ::before and ::after rules with separate markers', () => {
    const src = document.createElement('div')
    const dst = document.createElement('div')
    const before = fakeStyle([['color', 'red']], '"A"')
    const after = fakeStyle([['color', 'blue'], ['background-image', 'url(https://x.test/b.png)']], '"B"')
    const none = fakeStyle([], 'none')
    const normal = fakeStyle([], 'normal')
    const spy = vi.spyOn(window, 'getComputedStyle')
    spy.mockImplementation(((_el: Element, pseudo?: string | null) => {
      if (pseudo === '::before') return before
      if (pseudo === '::after') return after
      return none
    }) as typeof window.getComputedStyle)

    const css = collectPseudoElementCss([[src, dst]])
    expect(css).toContain('data-snap-before="ps1"')
    expect(css).toContain('data-snap-after="ps2"')
    expect(css).toContain('[data-snap-before="ps1"]::before{color:red;')
    expect(css).not.toContain('background-image')

    // A pair whose pseudo styles have no content yields nothing.
    spy.mockImplementation((() => normal) as typeof window.getComputedStyle)
    const dst2 = document.createElement('div')
    expect(collectPseudoElementCss([[src, dst2]])).toBe('')
  })
})

describe('blobToBase64 and logSnapshotFailure', () => {
  it('encodes a blob payload without the data-uri prefix', async () => {
    const blob = new Blob(['abc'], { type: 'text/plain' })
    const b64 = await blobToBase64(blob)
    expect(b64).toBe('YWJj')
  })

  it('logs failures through appLog without throwing', () => {
    expect(() => logSnapshotFailure(new Error('x'))).not.toThrow()
  })
})
