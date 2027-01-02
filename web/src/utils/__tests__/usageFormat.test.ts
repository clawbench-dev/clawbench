import { describe, it, expect } from 'vitest'
import { formatCompactCount, formatCompactCredit, formatTailCost } from '@/utils/usageFormat'

describe('formatCompactCredit', () => {
  it('keeps a turn\'s fractional credit instead of rounding it away', () => {
    // The token formatter rounds to an integer; doing that here would render
    // nearly every CodeBuddy turn as "0" or "3", destroying the figure the
    // per-message tail exists to show.
    expect(formatCompactCredit(0.01)).toBe('0.01')
    expect(formatCompactCredit(2.79)).toBe('2.79')
    expect(formatCompactCredit(3.89)).toBe('3.89')
  })

  it('uses the same K/M/B tiers as tokens for large values', () => {
    expect(formatCompactCredit(999)).toBe('999')
    expect(formatCompactCredit(1_200)).toBe('1.2K')
    expect(formatCompactCredit(14_965.51)).toBe('15.0K')
    expect(formatCompactCredit(2_500_000)).toBe('2.5M')
  })

  it('returns a placeholder for non-numbers', () => {
    expect(formatCompactCredit(Number.NaN)).toBe('—')
  })
})

describe('formatTailCost', () => {
  it('keeps the cents of an ordinary turn', () => {
    expect(formatTailCost(0.42)).toBe('$0.42')
    expect(formatTailCost(2.5)).toBe('$2.50')
  })

  it('does not round a sub-cent turn down to a free-looking $0.00', () => {
    // ACP turns routinely cost fractions of a cent; "$0.00" would read as
    // "this turn cost nothing".
    expect(formatTailCost(0.005)).toBe('$0.005')
    expect(formatTailCost(0.0004)).toBe('$0.0004')
    expect(formatTailCost(0.00001)).toBe('<$0.0001')
  })

  it('renders nothing for zero or missing cost', () => {
    expect(formatTailCost(0)).toBe('')
    expect(formatTailCost(Number.NaN)).toBe('')
  })
})

describe('formatCompactCount', () => {
  it('keeps small counts verbatim', () => {
    expect(formatCompactCount(0)).toBe('0')
    expect(formatCompactCount(999)).toBe('999')
  })

  it('rounds at the tier boundary instead of printing 1000.0K', () => {
    // The tier is chosen from the ROUNDED value: 999.7 must render as 1.0K, and
    // 999,950 as 1.0M, never "1000.0K" or "1,000".
    expect(formatCompactCount(999.7)).toBe('1.0K')
    expect(formatCompactCount(999_950)).toBe('1.0M')
    expect(formatCompactCount(999_500_000)).toBe('1.0B')
  })

  it('uses K/M/B tiers', () => {
    expect(formatCompactCount(1_200)).toBe('1.2K')
    expect(formatCompactCount(5_000_000)).toBe('5.0M')
    expect(formatCompactCount(2_500_000_000)).toBe('2.5B')
  })
})
