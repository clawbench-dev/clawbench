import { localConfig } from '@/composables/useSettingsConfig'
import { readPanelState, writePanelState, type StatsRangeState } from '@/utils/panelState'

export type UsageRangeKey = '24h' | '7d' | '30d' | 'custom'

export interface UsageRange {
  rangeKey: UsageRangeKey
  customStart?: string
  customEnd?: string
}

/** The window the stats panels open with (设置 → 统计 → 默认时间范围). */
export function configuredStatsRange(): UsageRange {
  const key = localConfig.statsDefaultRange
  return { rangeKey: key === '7d' || key === '30d' ? key : '24h' }
}

/** Whether 记住上次选择 is on. One reader, so both panels and the tab agree. */
export function remembersStatsSelection(): boolean {
  return localConfig.statsRememberLast === true
}

/** The window a freshly loaded panel starts on. */
export function initialStatsRange(): UsageRange {
  if (remembersStatsSelection()) {
    const saved = readPanelState<StatsRangeState | null>('statsRange')
    if (saved && (saved.rangeKey === '24h' || saved.rangeKey === '7d' || saved.rangeKey === '30d')) {
      return { rangeKey: saved.rangeKey }
    }
    if (saved?.rangeKey === 'custom' && saved.customStart && saved.customEnd) {
      return { rangeKey: 'custom', customStart: saved.customStart, customEnd: saved.customEnd }
    }
  }
  return configuredStatsRange()
}

/** Persist the chosen window — a no-op while 记住上次选择 is OFF. */
export function rememberStatsRange(range: UsageRange): void {
  if (!remembersStatsSelection()) return
  if (range.rangeKey === 'custom') {
    if (!range.customStart || !range.customEnd) return
    writePanelState<StatsRangeState | null>('statsRange', {
      rangeKey: 'custom',
      customStart: range.customStart,
      customEnd: range.customEnd,
    })
    return
  }
  writePanelState<StatsRangeState | null>('statsRange', { rangeKey: range.rangeKey })
}
