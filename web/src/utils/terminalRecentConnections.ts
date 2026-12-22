/**
 * Recently used terminal connections (SSH + serial), remembered per DEVICE.
 *
 * The empty terminal page offers one-click reconnect, and the connection list
 * puts "what I used last" at hand. SSH connections already carry a
 * `last_connected_at` timestamp on the server, but serial services have no
 * such column, and the list wants ONE unified order across both kinds — so the
 * record lives in browser storage (like the open-tab record in
 * terminalProjectTabs.ts: it describes this device's habits, not the install).
 *
 * Records are validated on read: storage is user-editable and crosses version
 * boundaries, and a malformed entry would break the empty state's first render.
 */

export type RecentConnectionKind = 'ssh' | 'serial'

export interface RecentConnection {
  /** "ssh" (a saved ssh_connections row) or "serial" (a device serial service). */
  kind: RecentConnectionKind
  /** SSH connection id, or `${deviceId}:${serviceId}` for a serial service. */
  id: string
  /** Display name (the saved connection name / the serial service name). */
  name: string
  /** Secondary line: user@host:port, or the device name + serial target. */
  target: string
  /** Serial only: the device that owns the serial port. */
  deviceId?: string
  /** Serial only: the registered serial service on that device. */
  serviceId?: string
  /** Milliseconds since epoch of the last successful connect. */
  ts: number
}

const STORAGE_KEY = 'clawbench-terminal-recent-connections'

/** How many entries the empty page / list keep. Enough to cover a workday. */
export const MAX_RECENT_CONNECTIONS = 6

function isRecentConnection(value: unknown): value is RecentConnection {
  if (!value || typeof value !== 'object') return false
  const r = value as Record<string, unknown>
  if (r.kind !== 'ssh' && r.kind !== 'serial') return false
  if (typeof r.id !== 'string' || !r.id) return false
  if (typeof r.name !== 'string' || typeof r.target !== 'string') return false
  if (typeof r.ts !== 'number' || !Number.isFinite(r.ts)) return false
  if (r.kind === 'serial') {
    if (typeof r.deviceId !== 'string' || !r.deviceId) return false
    if (typeof r.serviceId !== 'string' || !r.serviceId) return false
  }
  return true
}

/** The remembered connections, newest first. Never throws. */
export function readRecentConnections(): RecentConnection[] {
  try {
    const raw = localStorage.getItem(STORAGE_KEY)
    if (!raw) return []
    const parsed: unknown = JSON.parse(raw)
    if (!Array.isArray(parsed)) return []
    return parsed.filter(isRecentConnection).slice(0, MAX_RECENT_CONNECTIONS)
  } catch {
    return []
  }
}

/**
 * Remember one connection (newest first, de-duplicated by kind + id, capped).
 * Returns the new list so a caller can update its reactive copy directly.
 * Storage failures are swallowed: losing the recent list must not break a
 * connection that has already succeeded.
 */
export function rememberRecentConnection(entry: Omit<RecentConnection, 'ts'>): RecentConnection[] {
  const next: RecentConnection[] = [
    { ...entry, ts: Date.now() },
    ...readRecentConnections().filter((r) => !(r.kind === entry.kind && r.id === entry.id)),
  ].slice(0, MAX_RECENT_CONNECTIONS)
  try {
    localStorage.setItem(STORAGE_KEY, JSON.stringify(next))
  } catch { /* storage unavailable — the in-memory list still works this session */ }
  return next
}

/** Forget the whole list (used by tests and any future "clear" action). */
export function clearRecentConnections(): void {
  try {
    localStorage.removeItem(STORAGE_KEY)
  } catch { /* ignore */ }
}
