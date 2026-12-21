import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * The desktop device channel is the main-process half of "this desktop is a
 * device the server can address". The failure modes that no type checker sees:
 *   - the credential is forwarded to the renderer (it must stay in the main
 *     process; the renderer only sees pair/status/unpair results);
 *   - a command type beyond the two allowed ones is executed;
 *   - the socket does not carry the Bearer credential.
 */
describe('desktop device channel', () => {
  const src = readWebFile('desktop/src/main/deviceChannel.ts')
  const bridge = readWebFile('desktop/src/main/bridge.ts')
  const preload = readWebFile('desktop/src/preload/index.ts')

  it('sends the device credential only as a Bearer header', () => {
    expect(src).toContain('Authorization: `Bearer ${credential}`')
    expect(src).toContain('wsOptions(base, cfg.credential)')
    expect(src).toContain('/api/connections/device/ws')
  })

  it('handles only probe and scan commands', () => {
    expect(src).toContain("if (cmd.type === 'probe')")
    expect(src).toContain("if (cmd.type === 'scan')")
    expect(src).toContain("error: 'unsupported command'")
    expect(src).not.toMatch(/exec\(|spawn\(|execFile\(/)
  })

  it('exposes pair/status/unpair through IPC without returning the credential', () => {
    expect(bridge).toContain("ipcMain.handle('native:device-pair'")
    expect(bridge).toContain("ipcMain.handle('native:device-status'")
    expect(bridge).toContain("ipcMain.handle('native:device-unpair'")
    expect(preload).toContain('devicePair:')
    // pairDevice resolves only the device id; the credential stays in the store.
    expect(src).toMatch(/return \{ deviceId: data\.device\.id \}/)
    const pairFn = src.slice(src.indexOf('export async function pairDevice'), src.indexOf('export function deviceStatus'))
    expect(pairFn).not.toMatch(/return \{[^}]*credential/)
    expect(pairFn).toContain('writeDeviceConfig({ deviceId: data.device.id, credential: data.credential, server: base.replace(')
  })

  it('starts the channel at boot when already paired', () => {
    expect(bridge).toContain('initDeviceChannel()')
    expect(src).toContain('export function initDeviceChannel')
  })

  it('only connects to the server it was paired with', () => {
    // A credential issued by server A must not be presented to server B: the
    // channel records its server, checks it before dialing, and drops the old
    // socket when the user switches servers.
    expect(src).toContain('export function onServerChanged')
    expect(src).toContain('pairedServer() !== base.replace')
    expect(src).toContain("server: base.replace(/\\/+$/, '')")
    expect(bridge).toContain('onDeviceServerChanged(target)')
    expect(bridge).toContain('onDeviceServerChanged(url)')
    // Removing the active server clears serverUrl — the channel must stop too,
    // or the socket keeps talking to the deleted server.
    const removeFn = bridge.slice(bridge.indexOf("ipcMain.handle('native:remove-server'"), bridge.indexOf("ipcMain.handle('native:set-ssh-password'"))
    expect(removeFn).toContain("onDeviceServerChanged('')")
  })

  it('declares itself a native client device when pairing', () => {
    expect(src).toContain("kind: 'native'")
  })

  it('guards the async close probe with a generation so a restart cannot double-connect', () => {
    // probeCredential resolves asynchronously; a restart() in between bumps the
    // generation and the stale probe must do nothing (otherwise it schedules a
    // second connect loop while a fresh socket is already open).
    expect(src).toContain('let generation = 0')
    expect(src).toContain('const gen = ++generation')
    expect(src).toContain('if (stopped || gen !== generation) return')
    // start() closes a still-open socket first (no two channels at once).
    expect(src).toContain('const prev = socket')
  })

  it('pins a remembered self-signed certificate instead of skipping verification', () => {
    // A self-signed server is reachable only when the user already accepted
    // that exact certificate: its remembered SHA-256 is pinned and a changed
    // certificate is rejected. With no remembered fingerprint the default
    // verification applies (never "trust anything").
    //
    // The check MUST run on secureConnect: `checkServerIdentity` is never
    // called when rejectUnauthorized is false, so the previous form accepted
    // every certificate (see deviceChannelPin.test.ts, which pins the
    // behaviour against a real TLS handshake).
    expect(src).toContain('trustedFingerprintFor(base)')
    expect(src).toContain("socket.once('secureConnect'")
    expect(src).toContain('getPeerCertificate')
    expect(src).toContain('fingerprintMatches(pin,')
    // The comment may explain why that hook is useless; the CODE must not use it.
    expect(src).not.toMatch(/checkServerIdentity\s*:/)
    expect(src).toContain('new Agent({ connect: pinnedConnector(')
  })
})
