/**
 * One-click connect for saved terminal targets (SSH connections + serial
 * services). Used by the connection list, the empty state's recent list, and
 * the connect dialogs.
 *
 * Each function posts to the connect endpoint, maps a machine errcode to a
 * localized sentence, and resolves with the new server session id — the caller
 * then opens a tab for it. A failure throws an Error whose message is already
 * the sentence to show the user.
 */
import i18n from '@/i18n'
import { apiPost } from '@/utils/api'

export interface ConnectResult {
  sessionId: string
  title: string
}

interface ConnectResponse {
  ok: boolean
  sessionId?: string
  errcode?: string
  error?: string
}

const SSH_ERROR_KEYS: Record<string, string> = {
  ssh_unreachable: 'terminal.sshUnreachable',
  ssh_auth_failed: 'terminal.sshAuthFailed',
  ssh_key_invalid: 'terminal.sshKeyInvalid',
  ssh_handshake_failed: 'terminal.sshHandshakeFailed',
  ssh_host_key_changed: 'terminal.sshHostKeyChanged',
  ssh_session_ended: 'terminal.sshSessionEnded',
  session_limit: 'terminal.sshSessionLimit',
}

const SERIAL_ERROR_KEYS: Record<string, string> = {
  serial_device_offline: 'terminal.serialDeviceOffline',
  device_offline: 'terminal.serialDeviceOffline',
  serial_unsupported: 'terminal.serialUnsupported',
  serial_refused: 'terminal.serialRefused',
  serial_busy: 'terminal.serialBusy',
}

function localizedError(map: Record<string, string>, code: string | undefined, fallbackKey: string): Error {
  return new Error(i18n.global.t(map[code ?? ''] || fallbackKey))
}

/** Connect a saved SSH connection (the server reads its address + credential). */
export async function connectSshById(connectionId: string, title: string): Promise<ConnectResult> {
  const res = await apiPost<ConnectResponse>('/api/terminal/ssh/connect', { connection_id: connectionId })
  if (!res.ok || !res.sessionId) throw localizedError(SSH_ERROR_KEYS, res.errcode, 'terminal.sshSessionFailed')
  return { sessionId: res.sessionId, title }
}

/** Open a serial mapping (the server relays 127.0.0.1:<localPort> to its serial line). */
export async function connectSerialMapping(localPort: number, title: string): Promise<ConnectResult> {
  const res = await apiPost<ConnectResponse>('/api/terminal/serial/connect', {
    local_port: localPort,
  })
  if (!res.ok || !res.sessionId) throw localizedError(SERIAL_ERROR_KEYS, res.errcode, 'terminal.serialRefused')
  return { sessionId: res.sessionId, title }
}
