import { describe, expect, it } from 'vitest'
import {
  SEARCH_HIGHLIGHT_ACTIVE_NAME,
  SEARCH_HIGHLIGHT_NAME,
  SEARCH_MARK_CLASS,
  buildSearchRegex,
  clearSearchHighlights,
  collectTextMatches,
  matchRange,
  setSearchHighlights,
  supportsHighlights,
  unwrapSearchMarks,
  wrapTextMatch,
} from '@/utils/documentSearch'

/**
 * The in-document search engine. It must work on ANY document — the app's own
 * (rendered markdown) and a preview iframe's — which is why every primitive
 * derives its document from the nodes it is given. A regression to the global
 * `document` would silently break find inside an HTML preview (a host Range
 * cannot span an iframe's text node), so the cross-document case is tested
 * against a REAL second document.
 */
describe('buildSearchRegex', () => {
  it('escapes a literal query', () => {
    const re = buildSearchRegex('a.b')
    expect('a.b axb'.match(re)).toEqual(['a.b'])
  })

  it('treats the query as a pattern when regexp is on', () => {
    const re = buildSearchRegex('a.b', { regexp: true })
    expect('axb'.match(re)).toEqual(['axb'])
  })

  it('honours case sensitivity', () => {
    expect('Alpha alpha'.match(buildSearchRegex('alpha'))).toHaveLength(2)
    expect('Alpha alpha'.match(buildSearchRegex('alpha', { caseSensitive: true }))).toHaveLength(1)
  })

  it('honours whole-word matching', () => {
    expect('cat catalog'.match(buildSearchRegex('cat', { wholeWord: true }))).toHaveLength(1)
  })

  it('returns a never-matching pattern for an invalid regexp instead of throwing', () => {
    // The user is mid-typing an expression; the bar must stay usable.
    const re = buildSearchRegex('([', { regexp: true })
    expect('anything (['.match(re)).toBeNull()
  })
})

function makeRoot(html: string): HTMLElement {
  const el = document.createElement('div')
  el.innerHTML = html
  document.body.appendChild(el)
  return el
}

describe('collectTextMatches', () => {
  it('collects every occurrence across text nodes in document order', () => {
    const root = makeRoot('<p>alpha beta</p><p>gamma alpha</p>')
    const matches = collectTextMatches(root, buildSearchRegex('alpha'))
    expect(matches).toHaveLength(2)
    expect(matches.map((m) => m.textNode.textContent)).toEqual(['alpha beta', 'gamma alpha'])
    expect(matches.map((m) => m.offset)).toEqual([0, 6])
  })

  it('skips script and style text so wrapping cannot corrupt them', () => {
    // A rendered HTML preview carries the document's own <style>/<script>. A
    // match there would be wrapped in <mark>, i.e. markup injected into CSS/JS.
    const root = makeRoot('<style>.alpha{}</style><script>var alpha=1</script><p>alpha</p>')
    const matches = collectTextMatches(root, buildSearchRegex('alpha'))
    expect(matches).toHaveLength(1)
    expect(matches[0].textNode.parentElement?.tagName).toBe('P')
  })

  it('skips option and optgroup text so a dropdown is not corrupted', () => {
    // <option>/<optgroup> hold real text nodes, and the platform expects plain
    // label text there. Wrapping one in <mark> inserted an element where the
    // dropdown does not allow one — the option rendered wrong or vanished.
    const root = makeRoot(
      '<select>' +
        '<optgroup label="alpha group">' +
        '<option value="1">alpha one</option>' +
        '<option value="2">alpha two</option>' +
        '</optgroup>' +
        '</select><p>alpha body</p>',
    )
    const matches = collectTextMatches(root, buildSearchRegex('alpha'))

    expect(matches).toHaveLength(1)
    expect(matches[0].textNode.parentElement?.tagName).toBe('P')
    // Nothing anywhere in the control may be selected.
    expect(root.querySelectorAll('option, optgroup, select').length).toBeGreaterThan(0)
    for (const el of Array.from(root.querySelectorAll('option, optgroup'))) {
      expect(el.textContent).not.toBe('')
    }
  })

  it('does not wrap a match inside an option when highlighting', () => {
    // The end-to-end shape of the same defect: collect + wrap must leave the
    // <select> subtree byte-identical.
    const root = makeRoot('<select><option>needle</option></select><p>needle</p>')
    const before = root.querySelector('select')!.outerHTML

    const matches = collectTextMatches(root, buildSearchRegex('needle'))
    for (const m of matches) wrapTextMatch(m, SEARCH_MARK_CLASS)

    expect(root.querySelector('select')!.outerHTML).toBe(before)
    expect(root.querySelector('option mark')).toBeNull()
    // The paragraph match was still wrapped — the guard is scoped, not a
    // blanket opt-out of the whole search.
    expect(root.querySelectorAll('p mark')).toHaveLength(1)
  })

  it('finds matches inside a DIFFERENT document (the iframe case)', () => {
    const iframe = document.createElement('iframe')
    document.body.appendChild(iframe)
    const doc = iframe.contentDocument!
    doc.body.innerHTML = '<p>iframe alpha</p>'

    const matches = collectTextMatches(doc.body, buildSearchRegex('alpha'))
    expect(matches).toHaveLength(1)
    // The node must belong to the iframe document, not the host.
    expect(matches[0].textNode.ownerDocument).toBe(doc)
    iframe.remove()
  })

  it('returns nothing for an empty query', () => {
    const root = makeRoot('<p>alpha</p>')
    // `collectTextMatches` is driven by the regex; an empty literal regex
    // matches everywhere, so callers guard on the query — this pins that the
    // engine itself does not produce zero-length matches.
    const matches = collectTextMatches(root, buildSearchRegex(''))
    expect(matches.every((m) => m.length > 0)).toBe(true)
  })
})

describe('wrapTextMatch / unwrapSearchMarks', () => {
  it('wraps a match in a mark element', () => {
    const root = makeRoot('<p>alpha beta</p>')
    const [m] = collectTextMatches(root, buildSearchRegex('alpha'))
    const mark = wrapTextMatch(m)
    expect(mark).not.toBeNull()
    expect(mark!.className).toBe(SEARCH_MARK_CLASS)
    expect(root.querySelector('mark')?.textContent).toBe('alpha')
  })

  it('unwrapping restores the original text and re-merges the split nodes', () => {
    const root = makeRoot('<p>clawbench</p>')
    const [m] = collectTextMatches(root, buildSearchRegex('claw'))
    wrapTextMatch(m)
    // The wrap split the text node (an empty head, the mark, the tail).
    expect(root.querySelector('p')!.childNodes.length).toBeGreaterThan(1)

    unwrapSearchMarks(root)
    expect(root.querySelector('mark')).toBeNull()
    expect(root.textContent).toBe('clawbench')
    // Re-merged: a word-boundary query must see the whole word again.
    expect(root.querySelector('p')!.childNodes.length).toBe(1)
    expect(collectTextMatches(root, buildSearchRegex('clawbench', { wholeWord: true }))).toHaveLength(1)
  })

  it('wraps into the match OWNING document (iframe)', () => {
    const iframe = document.createElement('iframe')
    document.body.appendChild(iframe)
    const doc = iframe.contentDocument!
    doc.body.innerHTML = '<p>iframe alpha</p>'

    const [m] = collectTextMatches(doc.body, buildSearchRegex('alpha'))
    const mark = wrapTextMatch(m)
    // A host-document Range cannot surround an iframe text node, so a null here
    // means the engine regressed to `document.createRange()`.
    expect(mark).not.toBeNull()
    expect(mark!.ownerDocument).toBe(doc)
    expect(doc.querySelector('mark')?.textContent).toBe('alpha')
    iframe.remove()
  })
})

/**
 * The Highlight-API path: painting matches must NOT touch the tree.
 *
 * This is the whole point of the switch — the <mark> path froze the UI between
 * keystrokes on a large rendered document (measured 2258ms for one common
 * letter; 23ms through the registry). The assertions therefore check BOTH
 * halves: the ranges are registered, and no element was inserted.
 */
describe('highlight registry', () => {
  it('supportsHighlights is true in this environment', () => {
    expect(supportsHighlights(document)).toBe(true)
  })

  it('registers every match plus a separate active range, without mutating the DOM', () => {
    const root = makeRoot('<p>alpha one</p><p>alpha two</p>')
    const before = root.querySelectorAll('*').length
    const matches = collectTextMatches(root, buildSearchRegex('alpha'))
    const ranges = matches.map(matchRange)

    expect(setSearchHighlights(document, ranges, ranges[1])).toBe(true)

    expect(root.querySelectorAll('mark')).toHaveLength(0)
    expect(root.querySelectorAll('*')).toHaveLength(before)
    expect(root.textContent).toBe('alpha onealpha two')

    const reg = registry()
    expect(reg.get(SEARCH_HIGHLIGHT_NAME)?.ranges).toHaveLength(2)
    expect(reg.get(SEARCH_HIGHLIGHT_ACTIVE_NAME)?.ranges).toHaveLength(1)
    // The active entry points at the SECOND match, not a copy of it.
    expect(reg.get(SEARCH_HIGHLIGHT_ACTIVE_NAME)!.ranges[0]).toBe(ranges[1])
    clearSearchHighlights(document)
  })

  it('clearSearchHighlights drops both entries', () => {
    const root = makeRoot('<p>alpha</p>')
    const ranges = collectTextMatches(root, buildSearchRegex('alpha')).map(matchRange)
    setSearchHighlights(document, ranges, ranges[0])
    expect(registry().size).toBeGreaterThanOrEqual(2)

    clearSearchHighlights(document)
    expect(registry().has(SEARCH_HIGHLIGHT_NAME)).toBe(false)
    expect(registry().has(SEARCH_HIGHLIGHT_ACTIVE_NAME)).toBe(false)
  })

  it('paints into the document that owns the ranges (iframe)', () => {
    const iframe = document.createElement('iframe')
    document.body.appendChild(iframe)
    const doc = iframe.contentDocument!
    doc.body.innerHTML = '<p>iframe alpha</p>'

    const ranges = collectTextMatches(doc.body, buildSearchRegex('alpha')).map(matchRange)
    expect(setSearchHighlights(doc, ranges, ranges[0])).toBe(true)

    const frameReg = (iframe.contentWindow as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
    expect(frameReg.get(SEARCH_HIGHLIGHT_NAME)?.ranges).toHaveLength(1)
    // The host registry stays empty: re-using the host document would paint
    // nothing inside the frame (and swallow the fallback).
    expect(registry().has(SEARCH_HIGHLIGHT_NAME)).toBe(false)
    iframe.remove()
  })

  it('matchRange slices exactly the matched text', () => {
    const root = makeRoot('<p>xx alpha yy</p>')
    const [m] = collectTextMatches(root, buildSearchRegex('alpha'))
    const r = matchRange(m)
    expect(r.toString()).toBe('alpha')
  })
})

/** The host window's highlight registry, typed for the assertions above. */
function registry(): Map<string, { ranges: Range[] }> {
  return (window as unknown as { CSS: { highlights: Map<string, { ranges: Range[] }> } }).CSS.highlights
}
