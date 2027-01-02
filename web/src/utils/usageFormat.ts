/**
 * Compact number formatting shared by chat message tails and the stats tab.
 * Zero-dependency leaf module so it stays on the first-paint path.
 */

/** Compact token count: 999.5K, 1.0M, 1.0B. */
export function formatCompactCount(v: number): string {
  const n = Math.round(v)
  // Tier chosen from the ROUNDED scaled value so near-boundary numbers cannot
  // render as "1000.0K" or "1,000". Same edges as the backend.
  if (n >= 999_500_000) return `${(n / 1e9).toFixed(1)}B`
  if (n >= 999_950) return `${(n / 1e6).toFixed(1)}M`
  if (n >= 999.5) return `${(n / 1e3).toFixed(1)}K`
  return n.toLocaleString('en-US')
}

/**
 * Compact credit figure for the per-message "this turn cost" tail.
 *
 * Same K/M/B edges as formatCompactCount, but WITHOUT its integer rounding:
 * a turn's credit is routinely fractional (0.01 … 3.89), so rounding to an
 * integer would render most CodeBuddy turns as "0" or "3" and erase the very
 * number the tail exists to show. Two decimals are kept below the K tier and
 * the large tiers match the token formatter so both numbers on one row are
 * compacted the same way.
 */
export function formatCompactCredit(v: number): string {
  if (v == null || Number.isNaN(v)) return '—'
  const abs = Math.abs(v)
  if (abs >= 999_500_000) return `${(v / 1e9).toFixed(1)}B`
  if (abs >= 999_950) return `${(v / 1e6).toFixed(1)}M`
  if (abs >= 999.5) return `${(v / 1e3).toFixed(1)}K`
  return v.toLocaleString('en-US', { maximumFractionDigits: 2 })
}

/**
 * Money figure for the per-message "this turn cost" tail (backends that bill in
 * money rather than credits).
 *
 * Two decimals are the familiar shape, but a single turn routinely costs a few
 * cents or less — "$0.00" would claim the turn was free. Below one cent the
 * figure keeps up to four decimals (trailing zeros trimmed), and below that it
 * says so explicitly rather than rounding to zero.
 */
export function formatTailCost(v: number): string {
  if (v == null || Number.isNaN(v) || v <= 0) return ''
  if (v >= 0.01) return `$${v.toFixed(2)}`
  if (v >= 0.0001) return `$${v.toFixed(4).replace(/0+$/, '')}`
  return '<$0.0001'
}
