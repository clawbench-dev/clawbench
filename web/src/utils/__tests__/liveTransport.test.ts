import { describe, it, expect } from 'vitest'
import {
  actualTransportFromStats,
  connectionAttempts,
  normalizePriority,
  normalizeTransportPref,
  transportForAttempt,
  transportLabelKey,
  turnIceServer,
  turnURL,
} from '../liveTransport'

const TURN = {
  host: 'meet.example.com',
  port: 20010,
  username: '1700000000:tok',
  credential: 'secret',
}

function stats(entries: Array<Record<string, unknown>>) {
  return {
    forEach(cb: (s: Record<string, unknown>) => void) {
      for (const e of entries) cb(e)
    },
  }
}

describe('turnURL / turnIceServer', () => {
  it('uses the configured host and TCP transport', () => {
    expect(turnURL(TURN)).toBe('turn:meet.example.com:20010?transport=tcp')
    expect(turnIceServer(TURN)).toEqual({
      urls: ['turn:meet.example.com:20010?transport=tcp'],
      username: '1700000000:tok',
      credential: 'secret',
    })
  })

  it('falls back to the page hostname when the server did not configure one', () => {
    expect(turnURL({ ...TURN, host: '' }, '192.168.1.5')).toBe('turn:192.168.1.5:20010?transport=tcp')
  })

  it('returns null when the account is absent or incomplete', () => {
    expect(turnURL(null)).toBeNull()
    expect(turnURL({ ...TURN, port: 0 })).toBeNull()
    expect(turnURL({ ...TURN, credential: '' })).toBeNull()
    expect(turnURL({ ...TURN, host: '' })).toBeNull()
  })

  it('brackets IPv6 hosts', () => {
    expect(turnURL({ ...TURN, host: '2001:db8::1' })).toBe('turn:[2001:db8::1]:20010?transport=tcp')
  })
})

describe('connectionAttempts', () => {
  it('TCP first tries TCP-relay only, then UDP/direct', () => {
    const list = connectionAttempts('tcp', TURN)
    expect(list.map((a) => a.label)).toEqual(['tcp', 'udp'])
    expect(list[0].rtcConfig).toEqual({
      iceServers: [turnIceServer(TURN)],
      iceTransportPolicy: 'relay',
    })
    expect(list[1].rtcConfig).toEqual({ iceServers: [], iceTransportPolicy: 'all' })
  })

  it('UDP first tries direct/UDP, then TCP relay', () => {
    const list = connectionAttempts('udp', TURN)
    expect(list.map((a) => a.label)).toEqual(['udp', 'tcp'])
  })

  it('without a relay account it goes straight to UDP in either preference', () => {
    expect(connectionAttempts('tcp', null).map((a) => a.label)).toEqual(['udp'])
    expect(connectionAttempts('udp', null).map((a) => a.label)).toEqual(['udp'])
  })

  it('keeps base ICE servers on the UDP attempt', () => {
    const base = [{ urls: 'stun:stun.example.org' }]
    const list = connectionAttempts('tcp', TURN, undefined, base)
    expect(list[0].rtcConfig).toEqual({ iceServers: [turnIceServer(TURN)], iceTransportPolicy: 'relay' })
    expect(list[1].rtcConfig).toEqual({ iceServers: base, iceTransportPolicy: 'all' })
  })
})

describe('transportForAttempt', () => {
  it('marks a successful TCP attempt as relayed and not a fallback', () => {
    expect(transportForAttempt('tcp', 'tcp')).toEqual({
      protocol: 'tcp',
      relayed: true,
      fallback: false,
      preferred: 'tcp',
    })
  })

  it('marks UDP after a TCP preference as a fallback', () => {
    expect(transportForAttempt('udp', 'tcp')).toEqual({
      protocol: 'udp',
      relayed: false,
      fallback: true,
      preferred: 'tcp',
    })
  })

  it('marks TCP after a UDP preference as a fallback', () => {
    expect(transportForAttempt('tcp', 'udp').fallback).toBe(true)
  })
})

describe('actualTransportFromStats', () => {
  it('reads the selected pair through the transport entry', () => {
    const out = actualTransportFromStats(
      stats([
        { id: 't1', type: 'transport', selectedCandidatePairId: 'p1' },
        { id: 'p1', type: 'candidate-pair', state: 'succeeded', localCandidateId: 'c1' },
        { id: 'p2', type: 'candidate-pair', state: 'succeeded', localCandidateId: 'c2' },
        { id: 'c1', type: 'local-candidate', protocol: 'udp', relayProtocol: 'tcp', candidateType: 'relay' },
        { id: 'c2', type: 'local-candidate', protocol: 'udp', candidateType: 'host' },
      ]),
    )
    expect(out).toEqual({ protocol: 'tcp', relayed: true })
  })

  it('prefers a nominated succeeded pair when no transport entry names one', () => {
    const out = actualTransportFromStats(
      stats([
        { id: 'p1', type: 'candidate-pair', state: 'succeeded', localCandidateId: 'c1' },
        { id: 'p2', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'c2' },
        { id: 'c1', type: 'local-candidate', protocol: 'udp', relayProtocol: 'tcp', candidateType: 'relay' },
        { id: 'c2', type: 'local-candidate', protocol: 'udp', candidateType: 'host' },
      ]),
    )
    expect(out).toEqual({ protocol: 'udp', relayed: false })
  })

  it('reads relayProtocol on a relay candidate, not protocol', () => {
    // A TURN-relayed candidate reports protocol: 'udp' for the server's own hop
    // to the peer, even when the browser reached the relay over TCP. Reading
    // `protocol` labelled every TCP-relayed connection "UDP 中转" and, since it
    // disagreed with a TCP preference, permanently "已降级".
    const out = actualTransportFromStats(
      stats([
        { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'c1' },
        {
          id: 'c1',
          type: 'local-candidate',
          protocol: 'udp',
          relayProtocol: 'tcp',
          candidateType: 'relay',
        },
      ]),
    )
    expect(out).toEqual({ protocol: 'tcp', relayed: true })
  })

  it('reports a relay candidate with a UDP relay hop as udp relayed', () => {
    const out = actualTransportFromStats(
      stats([
        { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'c1' },
        {
          id: 'c1',
          type: 'local-candidate',
          protocol: 'udp',
          relayProtocol: 'udp',
          candidateType: 'relay',
        },
      ]),
    )
    expect(out).toEqual({ protocol: 'udp', relayed: true })
  })

  it('reports unknown when a relay candidate carries no relayProtocol', () => {
    // Safari / WebKit does not report relayProtocol ("FIXME: Support
    // relayProtocol"). Falling back to `protocol` there would answer 'udp' for
    // every relay candidate — the very wrong answer this function avoids. The
    // callers substitute the attempt label for 'unknown'.
    const out = actualTransportFromStats(
      stats([
        { id: 'p1', type: 'candidate-pair', state: 'succeeded', nominated: true, localCandidateId: 'c1' },
        { id: 'c1', type: 'local-candidate', protocol: 'udp', candidateType: 'relay' },
      ]),
    )
    expect(out).toEqual({ protocol: 'unknown', relayed: true })
  })

  it('reports unknown when there is no candidate pair yet', () => {
    expect(actualTransportFromStats(stats([]))).toEqual({ protocol: 'unknown', relayed: false })
  })
})

describe('labels and normalization', () => {
  it('normalizes unknown values to the defaults', () => {
    expect(normalizeTransportPref('udp')).toBe('udp')
    expect(normalizeTransportPref('weird')).toBe('tcp')
    expect(normalizePriority('quality')).toBe('quality')
    expect(normalizePriority(undefined)).toBe('latency')
  })

  it('maps a status to the right label key', () => {
    expect(transportLabelKey(transportForAttempt('tcp', 'tcp'))).toBe('liveShare.transport.tcpRelay')
    expect(transportLabelKey(transportForAttempt('udp', 'tcp'))).toBe('liveShare.transport.udpDirect')
    expect(transportLabelKey(null)).toBe('liveShare.transport.unknown')
  })
})
