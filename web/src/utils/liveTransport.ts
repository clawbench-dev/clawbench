/**
 * Meeting transport helpers: the TCP relay account, the ordered connection
 * attempts, and reading the path a connection actually settled on.
 *
 * Kept free of Vue and of the LiveKit SDK so the same logic is unit-testable
 * and shared by both topologies (peer-to-peer and relay).
 *
 * "TCP first" means the first attempt offers ONLY the TURN relay candidate over
 * TCP and forces relay-only candidates. If it cannot connect within the timeout,
 * the caller reconnects with the next attempt (plain UDP/direct). "UDP first"
 * is the reverse order. When the server did not hand out a relay account, the
 * TCP attempt is skipped and UDP is used immediately.
 */

export type TransportPref = 'tcp' | 'udp'
export type QualityPriority = 'latency' | 'quality'
export type TransportProtocol = 'tcp' | 'udp' | 'unknown'

/** One participant's ephemeral TURN account (from the server). */
export interface TurnInfo {
  host?: string
  port: number
  username: string
  credential: string
}

export interface AttemptConfig {
  /** Which path this attempt tries to use. */
  label: 'tcp' | 'udp'
  rtcConfig: RTCConfiguration
}

/** What a connection is actually using, as shown in the UI. */
export interface ActualTransport {
  protocol: TransportProtocol
  /** True when media goes through the embedded TURN relay. */
  relayed: boolean
  /** True when this is not the preferred path (TCP↔UDP fallback). */
  fallback: boolean
  preferred: TransportPref
}

/** How long one attempt may take before falling back. */
export const TRANSPORT_ATTEMPT_TIMEOUT_MS = 5000

export function normalizeTransportPref(raw: unknown): TransportPref {
  return raw === 'udp' ? 'udp' : 'tcp'
}

export function normalizePriority(raw: unknown): QualityPriority {
  return raw === 'quality' ? 'quality' : 'latency'
}

/** The TURN URL for one attempt: client→relay is TCP, as TURN normally does. */
export function turnURL(turn: TurnInfo | null | undefined, hostFallback?: string): string | null {
  if (!turn || !turn.port || !turn.username || !turn.credential) return null
  const host = String(turn.host || hostFallback || '').trim()
  if (!host) return null
  const bracketed = host.includes(':') && !host.startsWith('[') ? `[${host}]` : host
  return `turn:${bracketed}:${turn.port}?transport=tcp`
}

/** Build the RTCIceServer entry for the TCP relay, or null when unusable. */
export function turnIceServer(
  turn: TurnInfo | null | undefined,
  hostFallback?: string,
): RTCIceServer | null {
  const url = turnURL(turn, hostFallback)
  if (!url || !turn) return null
  return { urls: [url], username: turn.username, credential: turn.credential }
}

/**
 * The attempts for one connection, in order.
 *
 * A TCP attempt forces relay-only candidates and only carries the TURN account,
 * so no direct UDP candidate can sneak in and "win" while we are pretending to
 * prefer TCP. The UDP attempt carries no ICE servers at all: direct first, which
 * is what a LAN meeting or a relay meeting with a reachable LiveKit uses.
 */
export function connectionAttempts(
  pref: TransportPref,
  turn: TurnInfo | null | undefined,
  hostFallback?: string,
  baseIceServers: RTCIceServer[] = [],
): AttemptConfig[] {
  const ice = turnIceServer(turn, hostFallback)
  const tcpAttempt: AttemptConfig | null = ice
    ? {
        label: 'tcp',
        rtcConfig: {
          iceServers: [ice],
          iceTransportPolicy: 'relay',
        },
      }
    : null
  const udpAttempt: AttemptConfig = {
    label: 'udp',
    rtcConfig: { iceServers: [...baseIceServers], iceTransportPolicy: 'all' },
  }
  if (pref === 'udp') {
    return tcpAttempt ? [udpAttempt, tcpAttempt] : [udpAttempt]
  }
  return tcpAttempt ? [tcpAttempt, udpAttempt] : [udpAttempt]
}

/** The actual path for a successful attempt (relay attempt = TCP via relay). */
export function transportForAttempt(
  attempt: 'tcp' | 'udp',
  preferred: TransportPref,
  relayed = attempt === 'tcp',
): ActualTransport {
  return {
    protocol: attempt,
    relayed,
    fallback: attempt !== preferred,
    preferred,
  }
}

/** A stats-report-shaped object: the browser's RTCStatsReport or a Map. */
export interface StatsReportLike {
  forEach: (cb: (stat: Record<string, unknown>) => void) => void
}

/**
 * Read the selected candidate pair out of a stats report.
 *
 * The UI must show the path that actually won, not repeat the setting back.
 * Prefers the transport's selectedCandidatePairId; falls back to any succeeded
 * (nominated first) pair for older browsers / fake reports.
 */
export function actualTransportFromStats(report: StatsReportLike): {
  protocol: TransportProtocol
  relayed: boolean
} {
  const byId = new Map<string, Record<string, unknown>>()
  let selectedId = ''
  const pairs: Array<Record<string, unknown>> = []
  report.forEach((stat) => {
    if (typeof stat.id === 'string') byId.set(stat.id, stat)
    if (stat.type === 'transport' && typeof stat.selectedCandidatePairId === 'string') {
      selectedId = stat.selectedCandidatePairId
    }
    if (stat.type === 'candidate-pair') pairs.push(stat)
  })

  let pair = selectedId ? byId.get(selectedId) : undefined
  if (!pair) pair = pairs.find((p) => p.state === 'succeeded' && p.nominated === true)
  if (!pair) pair = pairs.find((p) => p.state === 'succeeded')

  const localId = typeof pair?.localCandidateId === 'string' ? pair.localCandidateId : ''
  const local =
    (localId ? byId.get(localId) : undefined) ??
    (pair?.localCandidate && typeof pair.localCandidate === 'object'
      ? (pair.localCandidate as Record<string, unknown>)
      : undefined)
  const proto = String(local?.protocol ?? '').toLowerCase()
  const type = String(local?.candidateType ?? '').toLowerCase()
  const relayed = type === 'relay'
  // For a relay candidate `protocol` is the TURN server's own hop to the peer,
  // which TURN always runs over UDP — so reading it makes every TCP-relayed
  // connection look like UDP (and, since it disagrees with a TCP preference,
  // permanently "degraded"). The browser→relay hop is the one the user chose
  // and it lives in `relayProtocol`.
  //
  // When the browser does not report it (Safari / WebKit: "FIXME: Support
  // relayProtocol"), answer `unknown` rather than falling back to `protocol`:
  // that fallback is always 'udp' for a relay candidate, i.e. exactly the wrong
  // answer this function exists to avoid. Both callers already substitute the
  // attempt label for `unknown`, which is the truthier answer.
  const relayProto = String(local?.relayProtocol ?? '').toLowerCase()
  const effective = relayed ? relayProto : proto
  return {
    protocol: effective === 'tcp' ? 'tcp' : effective === 'udp' ? 'udp' : 'unknown',
    relayed,
  }
}

/** i18n key suffix for a status label. */
export function transportLabelKey(status: ActualTransport | null | undefined): string {
  if (!status || status.protocol === 'unknown') return 'liveShare.transport.unknown'
  if (status.protocol === 'tcp') return 'liveShare.transport.tcpRelay'
  return status.relayed ? 'liveShare.transport.udpRelay' : 'liveShare.transport.udpDirect'
}

/** Whether the connection should try the next attempt. */
export function hasNextAttempt(attempts: readonly AttemptConfig[], index: number): boolean {
  return index + 1 < attempts.length
}
