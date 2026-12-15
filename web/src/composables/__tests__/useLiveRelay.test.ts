import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { openRelay, relayConnectURL, relayPublishDefaults } from '../useLiveRelay'
import { SETTINGS_KEY_PREFIX } from '@/utils/settingsStorage'

/**
 * A relayed meeting's data channel, reduced to the one event this file needs.
 *
 * `Room` is a stub: `openRelay` only constructs it, registers handlers on it and
 * connects, so the real SDK (and a real relay) is not part of what is being
 * tested here.
 */
const lk = vi.hoisted(() => ({
  connect: vi.fn(async (..._args: unknown[]) => undefined),
  rooms: [] as unknown[],
}))

vi.mock('livekit-client', () => {
  class Room {
    on = vi.fn()
    connect = (...args: unknown[]) => lk.connect(...args)
    disconnect = vi.fn()
    name = 'room-1'
    localParticipant = {}
    constructor() {
      lk.rooms.push(this)
    }
  }
  const RoomEvent = {
    TrackSubscribed: 'trackSubscribed',
    TrackUnsubscribed: 'trackUnsubscribed',
    DataReceived: 'dataReceived',
    ActiveSpeakersChanged: 'activeSpeakersChanged',
    Disconnected: 'disconnected',
    ConnectionStateChanged: 'connectionStateChanged',
  }
  const ConnectionState = { Disconnected: 'disconnected' }
  return { Room, RoomEvent, ConnectionState }
})

/** The handler `openRelay` registered for one event. */
function handlerFor(room: unknown, event: string): (...args: unknown[]) => void {
  const on = (room as { on: { mock: { calls: Array<[string, (...a: unknown[]) => void]> } } }).on
  const found = on.mock.calls.find(([name]) => name === event)
  if (!found) throw new Error(`no handler for ${event}`)
  return found[1]
}

/**
 * Where the page points the relay client.
 *
 * Always this page's own origin: the relay is plain ws:// with no certificate,
 * and an https page may not open a plain socket. The server proxies the
 * handshake under /livekit; media never comes through here.
 */

beforeEach(() => {
  lk.connect.mockReset()
  lk.connect.mockResolvedValue(undefined)
  lk.rooms.length = 0
})

afterEach(() => {
  vi.unstubAllGlobals()
  localStorage.clear()
})

/**
 * The SDK's defaults are 1080p / 15 fps / 2.5 Mbps for a screen share. A relayed
 * meeting must publish at the quality the user chose instead, or the relay path
 * silently stays the worst-looking one.
 */
describe('openRelay base ICE servers', () => {
  it('keeps base ICE servers on the fallback UDP attempt, not the TCP relay attempt', async () => {
    const base = [{ urls: 'stun:stun.example.org' }]
    lk.connect.mockRejectedValueOnce(new Error('tcp timeout')).mockResolvedValueOnce(undefined)
    await openRelay('https://relay.example.com', 'tok', {}, {
      pref: 'tcp',
      turn: { host: 'relay.example.com', port: 20010, username: 'u', credential: 'p' },
      baseIceServers: base,
    })
    expect(lk.connect.mock.calls[0][2]).toMatchObject({
      rtcConfig: {
        iceServers: [{ urls: ['turn:relay.example.com:20010?transport=tcp'], username: 'u', credential: 'p' }],
        iceTransportPolicy: 'relay',
      },
    })
    expect(lk.connect.mock.calls[1][2]).toMatchObject({
      rtcConfig: { iceServers: base, iceTransportPolicy: 'all' },
    })
  })
})

describe('relayPublishDefaults', () => {
  it('publishes the screen at the chosen quality', () => {
    localStorage.setItem(SETTINGS_KEY_PREFIX + 'liveScreenBitrate', JSON.stringify('8'))
    localStorage.setItem(SETTINGS_KEY_PREFIX + 'liveScreenFps', JSON.stringify('24'))

    expect(relayPublishDefaults().screenShareEncoding).toEqual({
      maxBitrate: 8_000_000,
      maxFramerate: 24,
    })
  })

  it('publishes the camera with the camera settings, not the screen ones', () => {
    localStorage.setItem(SETTINGS_KEY_PREFIX + 'liveScreenBitrate', JSON.stringify('12'))
    localStorage.setItem(SETTINGS_KEY_PREFIX + 'liveCameraBitrate', JSON.stringify('1.5'))
    localStorage.setItem(SETTINGS_KEY_PREFIX + 'liveCameraFps', JSON.stringify('15'))

    expect(relayPublishDefaults().videoEncoding).toEqual({ maxBitrate: 1_500_000, maxFramerate: 15 })
  })
})

describe('relayConnectURL', () => {
  it('uses this origin’s /livekit path over https', () => {
    vi.stubGlobal('location', { protocol: 'https:', host: 'clawbench.example.com:20000' })

    expect(relayConnectURL()).toBe('wss://clawbench.example.com:20000/livekit')
  })

  it('follows a plain-http page to a plain socket', () => {
    vi.stubGlobal('location', { protocol: 'http:', host: '10.0.0.5:20000' })

    expect(relayConnectURL()).toBe('ws://10.0.0.5:20000/livekit')
  })
})

/**
 * Who sent a data frame.
 *
 * The SDK's event carries the sender twice: the resolved `RemoteParticipant`
 * (absent until this client has processed that participant's join) and the
 * packet's own `participantIdentity` (always present). A viewer's FIRST frame is
 * the chat-history request it sends the moment its room connects — i.e. exactly
 * when the participant object may still be missing. Reading only the participant
 * dropped that request: the publisher refuses an unattributed frame, so a member
 * joining a relayed meeting late saw an empty chat panel.
 */
describe('relay data attribution', () => {
  const payload = new TextEncoder().encode('{"t":"chat-history-req"}')

  it('falls back to the packet identity while the participant is unknown', async () => {
    const onData = vi.fn()
    const room = await openRelay('ws://relay', 'token', { onData })
    const received = handlerFor(room, 'dataReceived')

    // What the SDK emits for a frame that arrived before the join update.
    received(payload, undefined, 0, undefined, 0, 'viewer:v7')

    expect(onData).toHaveBeenCalledWith(payload, 'viewer:v7')
  })

  it('prefers the resolved participant when it is there', async () => {
    const onData = vi.fn()
    const room = await openRelay('ws://relay', 'token', { onData })
    const received = handlerFor(room, 'dataReceived')

    received(payload, { identity: 'viewer:v7' }, 0, undefined, 0, 'viewer:v7')

    expect(onData).toHaveBeenCalledWith(payload, 'viewer:v7')
  })
})


describe('transport attempts', () => {
  const TURN = {
    host: 'meet.example.com',
    port: 20010,
    username: 'u',
    credential: 'p',
  }

  it('tries the TCP relay first and falls back to UDP when it fails', async () => {
    lk.connect.mockRejectedValueOnce(new Error('tcp timeout')).mockResolvedValueOnce(undefined)
    const onTransport = vi.fn()

    const room = await openRelay('ws://relay', 'token', { onTransport }, { pref: 'tcp', turn: TURN })

    expect(room).toBe(lk.rooms[1])
    expect(lk.connect).toHaveBeenCalledTimes(2)
    expect(lk.connect.mock.calls[0][2]).toMatchObject({
      rtcConfig: {
        iceServers: [
          {
            urls: ['turn:meet.example.com:20010?transport=tcp'],
            username: 'u',
            credential: 'p',
          },
        ],
        iceTransportPolicy: 'relay',
      },
    })
    expect(lk.connect.mock.calls[1][2]).toMatchObject({
      rtcConfig: { iceServers: [], iceTransportPolicy: 'all' },
    })
    expect(onTransport).toHaveBeenCalledWith({
      protocol: 'udp',
      relayed: false,
      fallback: true,
      preferred: 'tcp',
    })
  })

  it('tries UDP first and falls back to the TCP relay when UDP fails', async () => {
    lk.connect.mockRejectedValueOnce(new Error('udp blocked')).mockResolvedValueOnce(undefined)
    const onTransport = vi.fn()

    await openRelay('ws://relay', 'token', { onTransport }, { pref: 'udp', turn: TURN })

    expect(lk.connect).toHaveBeenCalledTimes(2)
    expect(lk.connect.mock.calls[0][2]).toMatchObject({
      rtcConfig: { iceServers: [], iceTransportPolicy: 'all' },
    })
    expect(lk.connect.mock.calls[1][2]).toMatchObject({
      rtcConfig: { iceTransportPolicy: 'relay' },
    })
    expect(onTransport).toHaveBeenCalledWith({
      protocol: 'tcp',
      relayed: true,
      fallback: true,
      preferred: 'udp',
    })
  })

  it('goes straight to UDP when no relay account was provided', async () => {
    const onTransport = vi.fn()
    await openRelay('ws://relay', 'token', { onTransport }, { pref: 'tcp' })
    expect(lk.connect).toHaveBeenCalledTimes(1)
    expect(lk.connect.mock.calls[0][2]).toMatchObject({
      rtcConfig: { iceServers: [], iceTransportPolicy: 'all' },
    })
    expect(onTransport).toHaveBeenCalledWith({
      protocol: 'udp',
      relayed: false,
      fallback: true,
      preferred: 'tcp',
    })
  })
})
