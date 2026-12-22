/**
 * The desktop device channel's stream data plane (tcp_stream).
 *
 * A stream frame is `stream_*` (disjoint from the probe/scan commands). The
 * channel dials the endpoint the server registered, answers stream_ready, then
 * pumps bytes as base64 stream_data frames with credit-based backpressure.
 *
 * These tests drive the real handlers against a real local TCP echo server and
 * a fake socket that captures the frames the channel would send.
 */
import { describe, expect, it, beforeEach, afterEach } from 'vitest'
import net from 'node:net'
import { _deviceChannelInternals } from './deviceChannel'

type Frame = Record<string, unknown>

/** A fake DeviceSocket that records every frame the channel sends. */
function fakeSocket(): { frames: Frame[]; socket: Record<string, unknown> } {
  const frames: Frame[] = []
  const socket = {
    readyState: 1,
    send(data: string): void {
      frames.push(JSON.parse(data) as Frame)
    },
    close(): void {},
    addEventListener(): void {},
  }
  return { frames, socket }
}

function waitFor(frames: Frame[], pred: (f: Frame) => boolean, ms = 2000): Promise<Frame> {
  const start = Date.now()
  return new Promise((resolve, reject) => {
    const tick = (): void => {
      const hit = frames.find(pred)
      if (hit) return resolve(hit)
      if (Date.now() - start > ms) return reject(new Error(`frame not seen in ${ms}ms: ${JSON.stringify(frames)}`))
      setTimeout(tick, 10)
    }
    tick()
  })
}

describe('deviceChannel stream data plane', () => {
  let server: net.Server
  let port: number

  beforeEach(async () => {
    server = net.createServer((sock) => {
      sock.on('data', (chunk) => sock.write(chunk)) // echo
    })
    await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()))
    port = (server.address() as net.AddressInfo).port
  })

  afterEach(async () => {
    _deviceChannelInternals.setActiveSocketForTest(null)
    await new Promise<void>((resolve) => server.close(() => resolve()))
  })

  it('opens a tcp stream, echoes bytes both ways and returns credit', async () => {
    const { frames, socket } = fakeSocket()
    _deviceChannelInternals.setActiveSocketForTest(socket as never)

    _deviceChannelInternals.handleStreamFrame({
      type: 'stream_open', stream_id: 's1', protocol: 'ssh',
      host: '127.0.0.1', port,
    })

    const ready = await waitFor(frames, (f) => f.type === 'stream_ready')
    expect(ready.ok).toBe(true)
    expect(ready.stream_id).toBe('s1')

    // Device → server: the echo server's answer comes back as a base64 frame.
    _deviceChannelInternals.handleStreamFrame({
      type: 'stream_data', stream_id: 's1', data: Buffer.from('ping').toString('base64'),
    })
    const data = await waitFor(frames, (f) => f.type === 'stream_data')
    expect(Buffer.from(String(data.data), 'base64').toString()).toBe('ping')

    // The consumed bytes are handed back as credit.
    const credit = await waitFor(frames, (f) => f.type === 'stream_credit')
    expect(credit.bytes).toBe(4)

    _deviceChannelInternals.handleStreamFrame({ type: 'stream_close', stream_id: 's1' })
    expect(_deviceChannelInternals.activeStreamCount()).toBe(0)
  })

  it('refuses a serial open: the desktop does not declare the serial capability', async () => {
    const { frames, socket } = fakeSocket()
    _deviceChannelInternals.setActiveSocketForTest(socket as never)

    _deviceChannelInternals.handleStreamFrame({
      type: 'stream_open', stream_id: 's2', protocol: 'serial',
      params: { port: '/dev/ttyUSB0' },
    })
    const ready = await waitFor(frames, (f) => f.type === 'stream_ready')
    expect(ready.ok).toBe(false)
    expect(ready.error).toBe('unsupported')
    expect(_deviceChannelInternals.activeStreamCount()).toBe(0)
  })

  it('reports a dial failure as stream_ready ok=false', async () => {
    const { frames, socket } = fakeSocket()
    _deviceChannelInternals.setActiveSocketForTest(socket as never)

    // Port 1 is almost certainly closed: the dial fails.
    _deviceChannelInternals.handleStreamFrame({
      type: 'stream_open', stream_id: 's3', protocol: 'ssh',
      host: '127.0.0.1', port: 1,
    })
    const ready = await waitFor(frames, (f) => f.type === 'stream_ready')
    expect(ready.ok).toBe(false)
  })
})
