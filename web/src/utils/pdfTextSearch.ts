/**
 * Find-in-PDF index helpers.
 *
 * A PDF preview only has selectable text where the text layer has been built
 * (i.e. the pages currently rendered). Searching must still cover the whole
 * document, so matches are counted against a per-page text index built from
 * `getTextContent()` — cheap, no DOM — and the `<mark>` highlights are applied
 * afterwards to whichever pages happen to be rendered.
 *
 * Both helpers are pure so the counting/locating rules can be tested without
 * pdf.js or a DOM.
 */

/**
 * Count non-overlapping matches of `re` across one page's text items.
 *
 * Items are searched individually (not joined) because a `<mark>` can only be
 * wrapped inside a single text-layer span: a phrase split across two items is
 * not highlightable, so counting it would produce a counter the highlights
 * could never reach.
 *
 * `re` must be global (see `buildSearchRegex`); its `lastIndex` is reset per
 * item so one instance can be reused across pages.
 */
export function countItemMatches(items: string[] | undefined, re: RegExp): number {
  if (!items || items.length === 0) return 0
  let count = 0
  for (const text of items) {
    re.lastIndex = 0
    let m: RegExpExecArray | null
    while ((m = re.exec(text)) !== null) {
      // Zero-length matches (e.g. `x*` in regexp mode) are skipped, not counted:
      // they cannot be highlighted, and counting them would produce a total the
      // <mark> pass can never reach. Advancing lastIndex also stops the loop.
      if (m[0].length === 0) {
        re.lastIndex++
        continue
      }
      count++
    }
  }
  return count
}

/**
 * Map a global match index onto the page it lives on and its index within that
 * page. `counts` is indexed by page number, so `counts[0]` is unused.
 *
 * Returns null when the index falls outside every page (stale index after the
 * query changed).
 */
export function locatePageMatch(
  counts: number[],
  index: number,
): { page: number; localIndex: number } | null {
  if (index < 0) return null
  let seen = 0
  for (let page = 1; page < counts.length; page++) {
    const n = counts[page] || 0
    if (index < seen + n) return { page, localIndex: index - seen }
    seen += n
  }
  return null
}
