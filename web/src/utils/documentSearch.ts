/**
 * In-document text search: query → regex, text-node match collection, and DOM
 * `<mark>` wrapping. Pure DOM primitives, no Vue.
 *
 * Extracted from PreviewSearchBar so the SAME engine can search a rendered
 * markdown body (host document) and a rendered HTML preview (the preview
 * iframe's own document). The only thing that differs between the two is which
 * document the nodes live in — every primitive below therefore derives its
 * document from the node it is given rather than assuming the app's `document`.
 * Using the host document to create a Range over an iframe's text node throws.
 */

export interface SearchQueryOptions {
  caseSensitive?: boolean
  regexp?: boolean
  wholeWord?: boolean
}

export interface TextMatch {
  textNode: Text
  offset: number
  length: number
}

/**
 * Highlight registry names, for the two modern call sites (PreviewSearchBar's
 * markdown preview and the HTML preview iframe).
 *
 * WHY NOT THE <mark> WRAPPING BELOW
 * ---------------------------------
 * Wrapping is a MUTATION PER MATCH: a one-character query in a 306 KB rendered
 * document produced 3741 `<mark>` elements plus a full tree re-flow, and the
 * next keystroke had to unwrap every one of them again. Measured on
 * docs/dev/docs_audit_2026_10_21.md: 991ms for "d", 6368ms for "da", and 2258ms
 * for a single common letter in a smaller file — the UI froze between
 * keystrokes. The Highlight API paints the same rectangles from Ranges without
 * touching the tree: the same one-character search measures 23ms.
 *
 * The wrapping primitives stay for the PDF text layer, which needs real
 * elements (its stylesheet targets them and the text is transparent over the
 * canvas) and whose per-page text is small.
 */
export const SEARCH_HIGHLIGHT_NAME = 'cb-search-match'

/** Registry entry carrying only the active (currently navigated-to) match. */
export const SEARCH_HIGHLIGHT_ACTIVE_NAME = 'cb-search-match-active'/** Marks we wrap matches in. Shared so callers can unwrap what we wrapped. */
export const SEARCH_MARK_CLASS = 'md-search-match'

/** The active (currently navigated-to) match additionally carries this class. */
export const SEARCH_MARK_ACTIVE_CLASS = 'md-search-match-active'

/**
 * Build the matching regex for a query.
 *
 * An invalid user-supplied regexp becomes a pattern that can never match rather
 * than throwing: the search bar must stay usable while the user is mid-typing
 * an expression.
 */
export function buildSearchRegex(q: string, opts: SearchQueryOptions = {}): RegExp {
  let source = opts.regexp ? q : q.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  if (opts.wholeWord) source = `\\b${source}\\b`
  try {
    return new RegExp(source, opts.caseSensitive ? 'g' : 'gi')
  } catch {
    return /(?!)/g
  }
}

/**
 * Elements whose text is code or chrome, not content.
 *
 * A rendered HTML preview carries the document's own `<style>` and `<script>`
 * blocks. Matching inside them would not merely highlight the wrong text — it
 * would WRAP them in `<mark>`, i.e. inject markup into the document's CSS/JS
 * and change how the preview renders. Markdown never had these tags, so this
 * guard is what makes the shared engine safe for HTML.
 *
 * The form-control entries are the same class of problem for a different
 * reason: `<option>`/`<optgroup>` hold real text nodes, and wrapping one in
 * `<mark>` puts an element where the platform expects plain label text — the
 * dropdown then renders wrong or empty. `<select>` is listed too so the whole
 * subtree is skipped rather than relying on each descendant being caught.
 * `<textarea>` was already excluded; `<input>` has no text children.
 */
const NON_CONTENT_TAGS = new Set([
  'SCRIPT', 'STYLE', 'NOSCRIPT', 'TEMPLATE', 'TITLE', 'TEXTAREA',
  'SELECT', 'OPTGROUP', 'OPTION',
])

function isContentTextNode(node: Text): boolean {
  const parent = node.parentElement
  if (!parent) return false
  for (let el: Element | null = parent; el; el = el.parentElement) {
    if (NON_CONTENT_TAGS.has(el.tagName)) return false
  }
  return true
}

/**
 * Every match of `re` inside `root`'s text nodes, in document order.
 *
 * `re` must be global (see buildSearchRegex); its lastIndex is reset per node so
 * the same instance can be reused across the walk.
 */
export function collectTextMatches(root: ParentNode, re: RegExp): TextMatch[] {
  const doc = (root as Node).ownerDocument ?? document
  const walker = doc.createTreeWalker(root as Node, NodeFilter.SHOW_TEXT, null)
  const out: TextMatch[] = []
  while (walker.nextNode()) {
    const textNode = walker.currentNode as Text
    if (!isContentTextNode(textNode)) continue
    const text = textNode.textContent || ''
    re.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = re.exec(text)) !== null) {
      if (m[0].length === 0) {
        re.lastIndex++
        continue
      }
      out.push({ textNode, offset: m.index, length: m[0].length })
    }
  }
  return out
}

/** One match as a Range, for the Highlight API. */
export function matchRange(match: TextMatch): Range {
  const doc = match.textNode.ownerDocument
  const range = doc.createRange()
  const end = Math.min(match.offset + match.length, match.textNode.textContent?.length || 0)
  range.setStart(match.textNode, match.offset)
  range.setEnd(match.textNode, end)
  return range
}

/**
 * The registry the paint goes through, or null when unsupported.
 *
 * The registry is `CSS.highlights` — ONE per WINDOW (it belongs to the CSS
 * namespace, not to a Document), and `Range`s from that window's document are
 * what it accepts. An iframe therefore has its own: reaching for the host's
 * `CSS.highlights` paints nothing inside the frame.
 *
 * (Measured the hard way: `document.highlights` does not exist in Chromium, so
 * probing it reports "unsupported" and every search silently takes the <mark>
 * fallback.)
 */
interface HighlightRegistryLike {
  set(name: string, highlight: unknown): void
  delete(name: string): void
  has(name: string): boolean
}

function registryFor(win: (Window & { Highlight?: unknown; CSS?: { highlights?: HighlightRegistryLike } }) | null | undefined): HighlightRegistryLike | null {
  const registry = win?.CSS?.highlights
  return typeof win?.Highlight === 'function' && registry ? registry : null
}

/** Whether `doc`'s window supports the Highlight API (Chromium 105+, Safari 17.2+). */
export function supportsHighlights(doc: Document | null | undefined = typeof document !== 'undefined' ? document : null): boolean {
  if (!doc) return false
  return registryFor(doc.defaultView as Parameters<typeof registryFor>[0]) !== null
}

/**
 * Repaint `all` and highlight `active` through the document's highlight
 * registry. Returns false when the document has no registry, so callers can
 * fall back to `<mark>` wrapping.
 *
 * Ranges (not matches) are passed in: the caller has already walked the text,
 * and reusing it to build the Ranges keeps this a pure "paint" step.
 */
export function setSearchHighlights(doc: Document, all: Range[], active: Range | null): boolean {
  const win = doc.defaultView as Window & { Highlight: new (...r: Range[]) => unknown }
  const registry = registryFor(doc.defaultView as Parameters<typeof registryFor>[0])
  if (!registry) return false
  if (all.length === 0) registry.delete(SEARCH_HIGHLIGHT_NAME)
  else registry.set(SEARCH_HIGHLIGHT_NAME, new win.Highlight(...all))
  if (active) registry.set(SEARCH_HIGHLIGHT_ACTIVE_NAME, new win.Highlight(active))
  else registry.delete(SEARCH_HIGHLIGHT_ACTIVE_NAME)
  return true
}

/** Drop both registry entries. Safe on a document without a registry. */
export function clearSearchHighlights(doc: Document): void {
  const registry = registryFor(doc.defaultView as Parameters<typeof registryFor>[0])
  if (!registry) return
  registry.delete(SEARCH_HIGHLIGHT_NAME)
  registry.delete(SEARCH_HIGHLIGHT_ACTIVE_NAME)
}

/**
 * Wrap one match in a `<mark class="...">`, returning the element (or null when
 * the range cannot be surrounded — e.g. a match spanning element boundaries).
 *
 * Must be called in REVERSE document order when wrapping many matches: each
 * wrap splits the text node, so offsets collected earlier stay valid only if
 * later ones are wrapped first.
 */
export function wrapTextMatch(
  match: TextMatch,
  className: string = SEARCH_MARK_CLASS,
): HTMLElement | null {
  const { textNode, offset, length } = match
  if (!textNode || !textNode.parentElement) return null
  const doc = textNode.ownerDocument
  if (!doc) return null
  try {
    const range = doc.createRange()
    const end = Math.min(offset + length, textNode.textContent?.length || 0)
    range.setStart(textNode, offset)
    range.setEnd(textNode, end)
    const mark = doc.createElement('mark')
    mark.className = className
    range.surroundContents(mark)
    return mark
  } catch {
    return null
  }
}

/**
 * Remove every `<mark class="...">` under `root`, restoring the original text.
 *
 * Adjacent text nodes are re-merged afterwards: unwrapping splits a node around
 * each mark ("clawbench" → "claw" + "bench"), and a word-boundary query would
 * then match a lone fragment it should not.
 */
export function unwrapSearchMarks(root: ParentNode, className: string = SEARCH_MARK_CLASS): void {
  const container = root as Element
  for (const mark of container.querySelectorAll<HTMLElement>(`mark.${className}`)) {
    const parent = mark.parentNode
    if (!parent) continue
    while (mark.firstChild) parent.insertBefore(mark.firstChild, mark)
    parent.removeChild(mark)
  }
  container.normalize?.()
}
