import { beforeAll, describe, expect, it, vi } from 'vitest'
import i18n from '@/i18n'
import {
  attachHtmlInspector,
  buildElementQuote,
  buildElementSelector,
  describeElement,
  elementAnchorInHost,
} from '@/utils/htmlInspect'

// The quote labels are localized; pin Chinese so the assertions below read as
// the shipped zh copy.
beforeAll(() => { i18n.global.locale.value = 'zh' })

/** A detached document with real element semantics (no layout in jsdom). */
function makeDocument(html: string): Document {
  const doc = document.implementation.createHTMLDocument('inspect-test')
  doc.body.innerHTML = html
  return doc
}

function fakeWindow(doc: Document, extra: Record<string, unknown> = {}): Window {
  // A real EventTarget so `dispatchEvent('resize')` reaches the inspector's
  // listener; the inspector only ever adds/removes, never re-dispatches.
  return Object.assign(new EventTarget(), {
    document: doc,
    frameElement: null,
    innerWidth: 800,
    innerHeight: 600,
    ...extra,
  }) as unknown as Window
}

describe('buildElementSelector', () => {
  it('uses the id when present', () => {
    const doc = makeDocument('<div id="hero"><h2 class="title big">Hi</h2></div>')
    const h2 = doc.querySelector('h2')!
    expect(buildElementSelector(h2)).toBe('body > div#hero > h2.title.big')
  })

  it('falls back to nth-child when the element has no id or class', () => {
    const doc = makeDocument('<ul><li>a</li><li>b</li></ul>')
    const second = doc.querySelectorAll('li')[1]
    expect(buildElementSelector(second)).toBe('body > ul > li:nth-child(2)')
  })

  it('omits nth-child when the element is an only child', () => {
    const doc = makeDocument('<div><p>only</p></div>')
    expect(buildElementSelector(doc.querySelector('p')!)).toBe('body > div > p')
  })

  it('names the document root', () => {
    const doc = makeDocument('')
    expect(buildElementSelector(doc.documentElement)).toBe('html')
  })
})

describe('describeElement', () => {
  it('builds a short label from the last two segments and the size', () => {
    const doc = makeDocument('<main><section class="hero"><h2 class="title">Hi</h2></section></main>')
    const h2 = doc.querySelector('h2')!
    const identity = describeElement(h2)
    expect(identity.selector).toBe('body > main > section.hero > h2.title')
    expect(identity.shortLabel).toBe('section.hero > h2.title · 0×0')
    expect(identity.tag).toBe('h2')
    expect(identity.text).toBe('Hi')
  })

  it('truncates long text and HTML', () => {
    const doc = makeDocument(`<div id="long">${'x'.repeat(500)}</div>`)
    const identity = describeElement(doc.querySelector('#long')!)
    expect(identity.text.length).toBeLessThanOrEqual(201)
    expect(identity.text.endsWith('…')).toBe(true)
    expect(identity.html.length).toBeLessThanOrEqual(301)
  })
})

describe('buildElementQuote', () => {
  it('names the source, selector, size, text and HTML', () => {
    const doc = makeDocument('<section class="hero"><h2 class="title">让创意落地</h2></section>')
    const quote = buildElementQuote('web/landing/index.html', doc.querySelector('h2')!)

    expect(quote.filePath).toBe('web/landing/index.html')
    expect(quote.language).toBe('html')
    expect(quote.startLine).toBe(0)
    expect(quote.endLine).toBe(0)
    expect(quote.text).toContain('来源：web/landing/index.html')
    expect(quote.text).toContain('元素：body > section.hero > h2.title')
    expect(quote.text).toContain('尺寸：0 × 0')
    expect(quote.text).toContain('文本：让创意落地')
    expect(quote.text).toContain('HTML：<h2 class="title">让创意落地</h2>')
  })

  it('omits the text line for an element with no visible text', () => {
    const doc = makeDocument('<div id="empty"></div>')
    const quote = buildElementQuote('a.html', doc.querySelector('#empty')!)
    expect(quote.text).not.toContain('文本：')
  })
})

describe('elementAnchorInHost', () => {
  it('maps the element top edge through the frame scale', () => {
    const frame = {
      getBoundingClientRect: () => ({ left: 100, top: 50, width: 400, height: 300 }),
    }
    const win = { frameElement: frame, innerWidth: 800, innerHeight: 600 } as unknown as Window
    const el = {
      getBoundingClientRect: () => ({ left: 100, top: 100, width: 200, height: 20 }),
    } as unknown as Element

    const rect = elementAnchorInHost(win, el)
    expect(rect).not.toBeNull()
    // Scale = 400/800 = 0.5 (the app's UI zoom makes the frame smaller than its
    // internal viewport, and the mapping must divide that out).
    expect(rect!.left).toBe(150)
    expect(rect!.top).toBe(100)
    expect(rect!.width).toBe(100)
  })

  it('returns null when the frame has no box yet', () => {
    const frame = { getBoundingClientRect: () => ({ left: 0, top: 0, width: 0, height: 0 }) }
    const win = { frameElement: frame, innerWidth: 800, innerHeight: 600 } as unknown as Window
    const el = { getBoundingClientRect: () => ({ left: 0, top: 0, width: 10, height: 10 }) } as unknown as Element
    expect(elementAnchorInHost(win, el)).toBeNull()
  })
})

describe('attachHtmlInspector', () => {
  it('selects the clicked element, blocks the page click, and quotes it', () => {
    const doc = makeDocument('<div id="hero"><h2 class="title">Hi</h2></div>')
    const h2 = doc.querySelector('h2')!
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => h2

    const onSelect = vi.fn()
    const onAnchor = vi.fn()
    const onExit = vi.fn()
    const win = fakeWindow(doc)
    const inspector = attachHtmlInspector(win, () => 'web/index.html', { onSelect, onAnchor, onExit })

    const event = new MouseEvent('click', { clientX: 10, clientY: 10, bubbles: true, cancelable: true })
    h2.dispatchEvent(event)

    expect(event.defaultPrevented).toBe(true)
    expect(onSelect).toHaveBeenCalledTimes(1)
    const selection = onSelect.mock.calls[0][0]
    expect(selection.quote.filePath).toBe('web/index.html')
    expect(selection.quote.text).toContain('元素：body > div#hero > h2.title')
    expect(selection.contextLabel).toContain('div#hero > h2.title')

    inspector.dispose()
  })

  it('climbs to the parent and stops at body', () => {
    const doc = makeDocument('<div id="outer"><section id="inner"><span>x</span></section></div>')
    const span = doc.querySelector('span')!
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => span

    const onSelect = vi.fn()
    const inspector = attachHtmlInspector(fakeWindow(doc), () => 'a.html', {
      onSelect,
      onAnchor: vi.fn(),
      onExit: vi.fn(),
    })
    span.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))

    inspector.selectParent()
    expect(onSelect.mock.calls[1][0].quote.text).toContain('元素：body > div#outer > section#inner')

    inspector.selectParent()
    expect(onSelect.mock.calls[2][0].quote.text).toContain('元素：body > div#outer')

    // body itself is a legitimate selection (the whole page); one more step
    // would be `html`, which has no quotable identity, so the walk stops.
    inspector.selectParent()
    expect(onSelect).toHaveBeenCalledTimes(4)
    expect(onSelect.mock.calls[3][0].quote.text).toContain('元素：body\n')
    inspector.selectParent()
    expect(onSelect).toHaveBeenCalledTimes(4)

    inspector.dispose()
  })

  it('leaves Escape to the host and removes every node on dispose', () => {
    const doc = makeDocument('<div>hi</div>')
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => doc.body

    const onExit = vi.fn()
    const onSelect = vi.fn()
    const inspector = attachHtmlInspector(fakeWindow(doc), () => 'a.html', {
      onSelect,
      onAnchor: vi.fn(),
      onExit,
    })

    expect(doc.querySelector('[data-clawbench-inspect-box]')).not.toBeNull()
    expect(doc.querySelector('[data-clawbench-inspect-style]')).not.toBeNull()

    doc.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    expect(onExit).toHaveBeenCalledTimes(1)

    inspector.dispose()
    expect(doc.querySelector('[data-clawbench-inspect-box]')).toBeNull()
    expect(doc.querySelector('[data-clawbench-inspect-label]')).toBeNull()
    expect(doc.querySelector('[data-clawbench-inspect-style]')).toBeNull()

    // Listeners are gone: a click after dispose must not reach the callback.
    doc.body.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))
    expect(onSelect).not.toHaveBeenCalled()
  })


  it('reports a fresh anchor on scroll, resize and on demand', () => {
    const doc = makeDocument('<div id="card">card</div>')
    const card = doc.querySelector('#card')!
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => card

    const onAnchor = vi.fn()
    const win = fakeWindow(doc)
    const inspector = attachHtmlInspector(win, () => 'a.html', {
      onSelect: vi.fn(),
      onAnchor,
      onExit: vi.fn(),
    })
    card.dispatchEvent(new MouseEvent('click', { bubbles: true, cancelable: true }))

    onAnchor.mockClear()
    doc.dispatchEvent(new Event('scroll'))
    expect(onAnchor).toHaveBeenCalledTimes(1)

    win.dispatchEvent(new Event('resize'))
    expect(onAnchor).toHaveBeenCalledTimes(2)

    inspector.refreshAnchor()
    expect(onAnchor).toHaveBeenCalledTimes(3)

    // After clearing there is no locked element to re-anchor.
    inspector.clearSelection()
    inspector.refreshAnchor()
    expect(onAnchor).toHaveBeenCalledTimes(3)

    inspector.dispose()
  })

  it('blocks presses and form submits so the page never reacts', () => {
    const doc = makeDocument('<form id="f"><button type="submit">go</button></form>')
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => doc.body
    const inspector = attachHtmlInspector(fakeWindow(doc), () => 'a.html', {
      onSelect: vi.fn(),
      onAnchor: vi.fn(),
      onExit: vi.fn(),
    })

    const down = new MouseEvent('pointerdown', { bubbles: true, cancelable: true })
    doc.body.dispatchEvent(down)
    expect(down.defaultPrevented).toBe(true)

    const mouseDown = new MouseEvent('mousedown', { bubbles: true, cancelable: true })
    doc.body.dispatchEvent(mouseDown)
    expect(mouseDown.defaultPrevented).toBe(true)

    const submit = new Event('submit', { bubbles: true, cancelable: true })
    doc.querySelector('form')!.dispatchEvent(submit)
    expect(submit.defaultPrevented).toBe(true)

    inspector.dispose()
  })

  it('ignores a tap that moved (a scroll) but selects a stationary tap', () => {
    const doc = makeDocument('<div id="card">card</div>')
    const card = doc.querySelector('#card')!
    ;(doc as unknown as { elementFromPoint: () => Element }).elementFromPoint = () => card

    const onSelect = vi.fn()
    const inspector = attachHtmlInspector(fakeWindow(doc), () => 'a.html', {
      onSelect,
      onAnchor: vi.fn(),
      onExit: vi.fn(),
    })

    // jsdom has no TouchEvent constructor; a plain Event carrying the fields the
    // handler reads is enough to drive the decision.
    const scrollStart = new Event('touchstart', { bubbles: true, cancelable: true })
    Object.assign(scrollStart, { touches: [{ clientX: 10, clientY: 10 }] })
    const scrollMove = new Event('touchmove', { bubbles: true, cancelable: true })
    Object.assign(scrollMove, { touches: [{ clientX: 40, clientY: 10 }] })
    const scrollEnd = new Event('touchend', { bubbles: true, cancelable: true })
    Object.assign(scrollEnd, { changedTouches: [{ clientX: 40, clientY: 10 }] })

    doc.dispatchEvent(scrollStart)
    doc.dispatchEvent(scrollMove)
    doc.dispatchEvent(scrollEnd)
    expect(onSelect).not.toHaveBeenCalled()

    const tapStart = new Event('touchstart', { bubbles: true, cancelable: true })
    Object.assign(tapStart, { touches: [{ clientX: 10, clientY: 10 }] })
    const tapEnd = new Event('touchend', { bubbles: true, cancelable: true })
    Object.assign(tapEnd, { changedTouches: [{ clientX: 10, clientY: 10 }] })

    doc.dispatchEvent(tapStart)
    doc.dispatchEvent(tapEnd)
    expect(onSelect).toHaveBeenCalledTimes(1)

    // A cancelled touch (the browser took over for scrolling) is never a tap.
    const cancelStart = new Event('touchstart', { bubbles: true, cancelable: true })
    Object.assign(cancelStart, { touches: [{ clientX: 10, clientY: 10 }] })
    doc.dispatchEvent(cancelStart)
    doc.dispatchEvent(new Event('touchcancel', { bubbles: true, cancelable: true }))
    doc.dispatchEvent(new Event('touchend', { bubbles: true, cancelable: true }))
    expect(onSelect).toHaveBeenCalledTimes(1)

    inspector.dispose()
  })
})
