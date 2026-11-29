import { describe, expect, it } from 'vitest'
import { countItemMatches, locatePageMatch } from '../pdfTextSearch'
import { buildSearchRegex } from '../documentSearch'

describe('countItemMatches', () => {
  it('counts every occurrence inside and across items', () => {
    const re = buildSearchRegex('beta')
    expect(countItemMatches(['alpha beta', 'beta gamma'], re)).toBe(2)
  })

  it('is case-insensitive unless asked otherwise', () => {
    expect(countItemMatches(['Beta'], buildSearchRegex('beta'))).toBe(1)
    expect(countItemMatches(['Beta'], buildSearchRegex('beta', { caseSensitive: true }))).toBe(0)
  })

  it('skips zero-length matches instead of hanging or inflating the count', () => {
    // `x*` matches the empty string at every position; those cannot be
    // highlighted, so only the real `x` occurrences are counted.
    expect(countItemMatches(['axbxc'], buildSearchRegex('x*', { regexp: true }))).toBe(2)
  })

  it('returns 0 for a missing or empty page', () => {
    expect(countItemMatches(undefined, buildSearchRegex('a'))).toBe(0)
    expect(countItemMatches([], buildSearchRegex('a'))).toBe(0)
  })

  it('does not carry lastIndex between items', () => {
    const re = buildSearchRegex('ab')
    expect(countItemMatches(['ab', 'ab', 'ab'], re)).toBe(3)
  })
})

describe('locatePageMatch', () => {
  const counts = [0, 2, 0, 3] // 5 matches: 2 on page 1, 3 on page 3

  it('maps a global index onto its page and local index', () => {
    expect(locatePageMatch(counts, 0)).toEqual({ page: 1, localIndex: 0 })
    expect(locatePageMatch(counts, 1)).toEqual({ page: 1, localIndex: 1 })
    expect(locatePageMatch(counts, 2)).toEqual({ page: 3, localIndex: 0 })
    expect(locatePageMatch(counts, 4)).toEqual({ page: 3, localIndex: 2 })
  })

  it('skips empty pages', () => {
    expect(locatePageMatch(counts, 3)).toEqual({ page: 3, localIndex: 1 })
  })

  it('returns null outside the document', () => {
    expect(locatePageMatch(counts, 5)).toBeNull()
    expect(locatePageMatch(counts, -1)).toBeNull()
    expect(locatePageMatch([], 0)).toBeNull()
  })
})
