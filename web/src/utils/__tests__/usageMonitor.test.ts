import { describe, expect, it } from 'vitest'
import { formatPercent, formatQuantity, formatRemaining, presentWindows, worstStatus, worstWindow } from '@/utils/usageMonitor'
import type { UsageSnapshot } from '@/composables/useUsageMonitors'

describe('usageMonitor formatting', () => {
  it('formats credits once on the denominator', () => {
    expect(formatQuantity({ used: 420, limit: 1000, unit: 'credits' })).toBe('420 / 1,000 credits')
  })

  it('formats money on both sides', () => {
    expect(formatQuantity({ used: 12.4, limit: 50, unit: 'usd' })).toBe('$12.40 / $50.00')
  })

  it('formats remaining and percent', () => {
    expect(formatRemaining({ remaining: 580, unit: 'credits' })).toBe('580 credits')
    expect(formatPercent(15.5)).toBe('15.5%')
    expect(formatPercent(42)).toBe('42%')
    expect(formatPercent(undefined)).toBe('—')
  })

  it('picks the tightest main window and includes extras for status', () => {
    const snap: UsageSnapshot = {
      monitorId: 1,
      windows: {
        '5h': { usedPercent: 42 },
        week: { usedPercent: 71 },
        month: null,
      },
      extras: [{ label: 'Opus 周窗口', usedPercent: 82 }],
    }
    expect(worstWindow(snap)?.kind).toBe('week')
    expect(worstWindow(snap, true)?.kind).toBe('Opus 周窗口')
    expect(worstStatus(snap)).toBe('warning')
  })

  it('keeps only the windows the source actually reported', () => {
    const snap: UsageSnapshot = {
      monitorId: 1,
      windows: { '5h': null, week: { usedPercent: 30 }, month: { usedPercent: 12 } },
    }
    expect(presentWindows(snap).map((w) => w.kind)).toEqual(['week', 'month'])
    expect(presentWindows(null)).toEqual([])
  })

  it('reports exhausted and missing states honestly', () => {
    const snap: UsageSnapshot = {
      monitorId: 1,
      windows: { '5h': { usedPercent: 100 }, week: null, month: null },
    }
    expect(worstStatus(snap)).toBe('exhausted')
    expect(worstStatus(null)).toBe('off')
  })
})
