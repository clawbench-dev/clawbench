import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The desktop device channel is the main-process half of "this desktop is a
 * bridge the server can address automatically". The failure modes that no type
 * checker sees:
 *   - the channel authenticates with the login session cookie (and a stable
 *     per-install local_id), never a Bearer credential or a pairing code;
 *   - a command type beyond the two allowed ones is executed;
 *   - pairing IPC leaks or stores a credential.
 */
describe('desktop device channel', () => {
  const src = readWebFile('desktop/src/main/deviceChannel.ts')
  const bridge = readWebFile('desktop/src/main/bridge.ts')
  const preload = readWebFile('desktop/src/preload/index.ts')

  it('authenticates with the login session cookie and a stable local id', () => {
    expect(src).toContain('headers: { Cookie: cookie }')
    expect(src).not.toMatch(/Authorization:\s*`Bearer/)
    expect(src).toContain('/api/connections/device/ws')
    expect(src).toContain("getCookieHeaderForUrl(base + '/api/connections/device/ws')")
    expect(src).toContain('export function buildDeviceWsUrl')
    expect(src).toContain("url.searchParams.set('local_id'")
    expect(src).toContain("url.searchParams.set('capabilities'")
    // tcp_listen: this desktop can also bind local listeners for forward
    // bridge mappings, so its capability string carries that bit too.
    expect(src).toContain("export const DEVICE_CAPABILITIES = 'tcp_probe,lan_scan,tcp_stream,port_scan,tcp_listen'")
  })

  it('keeps the local id stable across connections', () => {
    expect(src).toContain("getStore().get('deviceLocalId')")
    expect(src).toContain('randomUUID()')
    expect(src).toContain("getStore().set('deviceLocalId', id)")
    expect(src).toContain('export function ensureLocalId')
    expect(src).toContain('export function readLocalId')
  })

  it('handles probe, scan, list_interfaces and listen_ports — nothing else', () => {
    expect(src).toContain("if (cmd.type === 'probe')")
    expect(src).toContain("if (cmd.type === 'scan')")
    expect(src).toContain("if (cmd.type === 'listen_ports')")
    expect(src).toContain('listLocalPorts()')
    // Read-only NIC listing so the UI can ask WHICH interface to scan first.
    expect(src).toContain("if (cmd.type === 'list_interfaces')")
    expect(src).toContain('listLanInterfaces()')
    expect(src).toContain("error: 'unsupported command'")
    expect(src).not.toMatch(/exec\(|spawn\(|execFile\(/)
  })

  it('exposes pair/status/unpair through IPC without returning a credential', () => {
    expect(bridge).toContain("ipcMain.handle('native:device-pair'")
    expect(bridge).toContain("ipcMain.handle('native:device-status'")
    expect(bridge).toContain("ipcMain.handle('native:device-unpair'")
    expect(preload).toContain('devicePair:')
    // Pairing is automatic: the legacy entry point returns the local id only
    // and never talks to /api/connections/pair or stores a credential.
    const pairFn = src.slice(src.indexOf('export async function pairDevice'), src.indexOf('export function deviceStatus'))
    expect(pairFn).toContain('return { deviceId: localId }')
    expect(pairFn).not.toMatch(/credential\s*:/)
    expect(src).not.toContain('writeDeviceConfig')
  })

  it('starts the channel at boot', () => {
    expect(bridge).toContain('initDeviceChannel()')
    expect(src).toContain('export function initDeviceChannel')
  })

  it('reconnects on server change and stops when the server is removed', () => {
    expect(src).toContain('export function onServerChanged')
    expect(src).toContain('void start()')
    expect(bridge).toContain('onDeviceServerChanged(target)')
    expect(bridge).toContain('onDeviceServerChanged(url)')
    const removeFn = bridge.slice(bridge.indexOf("ipcMain.handle('native:remove-server'"), bridge.indexOf("ipcMain.handle('native:set-ssh-password'"))
    expect(removeFn).toContain("onDeviceServerChanged('')")
  })

  it('guards the async cookie lookup with a generation so a restart cannot double-connect', () => {
    expect(src).toContain('let generation = 0')
    expect(src).toContain('const gen = ++generation')
    expect(src).toContain('if (stopped || gen !== generation) return')
    // start() closes a still-open socket first (no two channels at once).
    expect(src).toContain('const prev = socket')
  })

  it('pins a remembered self-signed certificate instead of skipping verification', () => {
    // The check MUST run on secureConnect: `checkServerIdentity` is never
    // called when rejectUnauthorized is false, so the previous form accepted
    // every certificate (see deviceChannelPin.test.ts).
    expect(src).toContain('trustedFingerprintFor(base)')
    expect(src).toContain("socket.once('secureConnect'")
    expect(src).toContain('getPeerCertificate')
    expect(src).toContain('fingerprintMatches(pin,')
    // The comment may explain why that hook is useless; the CODE must not use it.
    expect(src).not.toMatch(/checkServerIdentity\s*:/)
    expect(src).toContain('new Agent({ connect: pinnedConnector(')
  })
})
