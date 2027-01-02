import type { UsageSnapshot, UsageWindow } from '@/composables/useUsageMonitors'

export type WindowKind = '5h' | 'week' | 'month'

export const WINDOW_KINDS: WindowKind[] = ['5h', 'week', 'month']

/** How long the header capsule / phone panel stays on one monitor before
 *  flipping to the next enabled one. */
export const USAGE_ROTATION_MS = 5000

/** Windows the source actually reported. A window the provider does not expose
 *  is left out of the UI entirely rather than shown as "not provided". */
export function presentWindows(snapshot: UsageSnapshot | null | undefined): Array<{ kind: WindowKind; win: UsageWindow }> {
  const out: Array<{ kind: WindowKind; win: UsageWindow }> = []
  for (const kind of WINDOW_KINDS) {
    const win = snapshot?.windows?.[kind]
    if (win) out.push({ kind, win })
  }
  return out
}

export function windowStatus(w: UsageWindow | null | undefined): 'ok' | 'warning' | 'exhausted' | 'unlimited' | 'missing' {
  if (!w) return 'missing'
  if (w.status === 'unlimited') return 'unlimited'
  if (w.status === 'exhausted') return 'exhausted'
  const pct = w.usedPercent
  if (pct == null) return w.status === 'warning' ? 'warning' : 'ok'
  if (pct >= 100) return 'exhausted'
  if (pct >= 80) return 'warning'
  return 'ok'
}

export function worstWindow(snapshot: UsageSnapshot | null | undefined, includeExtras = false): { kind: string; win: UsageWindow } | null {
  if (!snapshot) return null
  const entries: Array<{ kind: string; win: UsageWindow }> = []
  for (const kind of WINDOW_KINDS) {
    const win = snapshot.windows?.[kind]
    if (win && win.usedPercent != null) entries.push({ kind, win })
  }
  if (includeExtras) {
    for (const win of snapshot.extras ?? []) {
      if (win.usedPercent != null) entries.push({ kind: win.label || 'extra', win })
    }
  }
  if (!entries.length) return null
  entries.sort((a, b) => (b.win.usedPercent ?? 0) - (a.win.usedPercent ?? 0))
  return entries[0]
}

export function worstStatus(snapshot: UsageSnapshot | null | undefined): 'ok' | 'warning' | 'exhausted' | 'off' {
  const w = worstWindow(snapshot, true)
  if (!w) return 'off'
  const st = windowStatus(w.win)
  if (st === 'exhausted') return 'exhausted'
  if (st === 'warning') return 'warning'
  return 'ok'
}

export function formatPercent(v: number | null | undefined): string {
  if (v == null || !Number.isFinite(v)) return '—'
  const rounded = Math.round(v * 10) / 10
  return `${Number.isInteger(rounded) ? rounded : rounded.toFixed(1)}%`
}

function formatNumber(v: number): string {
  return new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(v)
}

function unitLabel(unit: string | undefined): string {
  switch (unit) {
    case 'credits': return ' credits'
    case 'tokens': return ' tokens'
    case 'requests': return ''
    case 'usd': return ''
    case 'cny': return ''
    default: return unit ? ` ${unit}` : ''
  }
}

function moneyPrefix(unit: string | undefined): string {
  if (unit === 'usd') return '$'
  if (unit === 'cny') return '¥'
  return ''
}

export function formatAmount(v: number, unit?: string): string {
  const prefix = moneyPrefix(unit)
  if (prefix) return `${prefix}${new Intl.NumberFormat(undefined, { minimumFractionDigits: 2, maximumFractionDigits: 2 }).format(v)}`
  if (unit === 'requests') return `${formatNumber(v)} requests`
  return `${formatNumber(v)}${unitLabel(unit)}`
}

/** "420 / 1,000 credits" or "$12.40 / $50.00". Empty when no count is present. */
export function formatQuantity(w: UsageWindow | null | undefined): string {
  if (!w) return ''
  if (w.used == null && w.limit == null) return ''
  if (w.used != null && w.limit != null) {
    const money = moneyPrefix(w.unit)
    if (money) return `${formatAmount(w.used, w.unit)} / ${formatAmount(w.limit, w.unit)}`
    return `${formatNumber(w.used)} / ${formatAmount(w.limit, w.unit)}`
  }
  if (w.limit != null) return formatAmount(w.limit, w.unit)
  if (w.used != null) return formatAmount(w.used, w.unit)
  return ''
}

export function formatRemaining(w: UsageWindow | null | undefined): string {
  if (!w || w.remaining == null) return ''
  return formatAmount(w.remaining, w.unit)
}

export function resetText(resetsAt: string | undefined, t: (key: string, params?: Record<string, unknown>) => string): string {
  if (!resetsAt) return t('usageMonitor.resetUnknown')
  const ts = Date.parse(resetsAt)
  if (!Number.isFinite(ts)) return t('usageMonitor.resetUnknown')
  const diff = ts - Date.now()
  if (diff <= 0) return t('usageMonitor.resetNow')
  const mins = Math.floor(diff / 60000)
  if (mins < 1) return t('usageMonitor.resetNow')
  if (mins < 60) return t('usageMonitor.resetInMinutes', { n: mins })
  const hours = Math.floor(mins / 60)
  if (hours < 24) return t('usageMonitor.resetInHours', { h: hours, m: mins % 60 })
  const days = Math.floor(hours / 24)
  return t('usageMonitor.resetInDays', { d: days, h: hours % 24 })
}
