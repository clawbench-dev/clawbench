/**
 * Data loading for the terminal's "connections" surfaces: the connection list
 * popup, the empty-state recent list, and the connect dialogs.
 *
 * Two kinds of saved target exist:
 *   - SSH connections (`/api/ssh-connections`, installation-wide records)
 *   - serial mappings (`/api/proxy/ports` rows with `protocol === 'serial'` —
 *     the server listens on their local port and relays to the serial line)
 *
 * Both loaders swallow failures and return an empty list: a missing saved
 * target is not an error for a list that also offers "create new".
 */
import { apiGet } from '@/utils/api'
import { appLog } from '@/utils/appLog'

export interface SavedSshConnection {
  id: string
  name: string
  host: string
  port: number
  username: string
  auth: 'password' | 'key'
  has_secret: boolean
  last_connected_at?: string
}

export interface SerialMappingOption {
  /** The mapping's local port (the address the serial terminal connects to). */
  localPort: number
  name: string
  /** Human-readable target (`/dev/ttyUSB0 · 115200 8N1`). */
  target?: string
}

interface ForwardedPortRow {
  localPort: number
  name?: string
  protocol?: string
  enabled?: boolean
  serial?: {
    port?: string
    usb?: { vid?: number; pid?: number }
    baud?: number
    dataBits?: number
    parity?: string
    stopBits?: number
  }
}

/** Every saved SSH connection (installation-wide), in the server's order. */
export async function loadSavedSshConnections(): Promise<SavedSshConnection[]> {
  try {
    const res = await apiGet<{ items: SavedSshConnection[] }>('/api/ssh-connections')
    return res.items ?? []
  } catch (e) {
    appLog.w('terminalConnections', 'loading saved ssh connections failed', e)
    return []
  }
}

function serialTarget(row: ForwardedPortRow): string | undefined {
  const s = row.serial
  if (!s) return undefined
  const path = s.port || (s.usb ? `usb:${s.usb.vid ?? '?'}:${s.usb.pid ?? '?'}` : '')
  if (!path) return undefined
  const parity = String(s.parity || 'none')[0].toUpperCase()
  return `${path} · ${s.baud ?? 115200} ${s.dataBits ?? 8}${parity}${s.stopBits ?? 1}`
}

/** Every enabled serial mapping (protocol === 'serial') in the server's order. */
export async function loadSerialMappings(): Promise<SerialMappingOption[]> {
  try {
    const res = await apiGet<{ ports: ForwardedPortRow[] }>('/api/proxy/ports')
    return (res.ports ?? [])
      .filter((p) => p.protocol === 'serial' && p.enabled !== false)
      .map((p) => ({
        localPort: p.localPort,
        name: p.name || `#${p.localPort}`,
        target: serialTarget(p),
      }))
  } catch (e) {
    appLog.w('terminalConnections', 'loading serial mappings failed', e)
    return []
  }
}
