/**
 * Data loading for the terminal's "connections" surfaces: the connection list
 * popup, the empty-state recent list, and the connect dialogs.
 *
 * Two kinds of saved target exist:
 *   - SSH connections (`/api/ssh-connections`, installation-wide records)
 *   - serial services (a `serial` protocol service registered on a device that
 *     declares the `serial` capability)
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

export interface SerialServiceOption {
  deviceId: string
  deviceName: string
  serviceId: string
  name: string
  target?: string
}

interface DeviceItem {
  id: string
  name: string
  capabilities?: string[]
  online?: boolean
}

interface ServiceItem {
  id: string
  name: string
  protocol: string
  target?: string
  enabled?: boolean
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

/** Every enabled serial service on a device that can open serial ports. */
export async function loadSerialServices(): Promise<SerialServiceOption[]> {
  let devices: DeviceItem[]
  try {
    const res = await apiGet<{ devices: DeviceItem[] }>('/api/connections/devices')
    devices = (res.devices ?? []).filter((d) => (d.capabilities ?? []).includes('serial'))
  } catch (e) {
    appLog.w('terminalConnections', 'loading devices failed', e)
    return []
  }
  const out: SerialServiceOption[] = []
  for (const d of devices) {
    try {
      const svc = await apiGet<{ services: ServiceItem[] }>(
        `/api/connections/services?device_id=${encodeURIComponent(d.id)}`,
      )
      for (const s of svc.services ?? []) {
        if (s.protocol !== 'serial' || s.enabled === false) continue
        out.push({ deviceId: d.id, deviceName: d.name, serviceId: s.id, name: s.name, target: s.target })
      }
    } catch (e) {
      appLog.w('terminalConnections', 'loading services failed', e)
    }
  }
  return out
}
