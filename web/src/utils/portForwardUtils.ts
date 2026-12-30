/**
 * Pure utility functions for port forwarding logic.
 * Extracted from usePortForward for testability.
 */

/** Port forwarding direction. `forward` = ssh -L (server → local), `reverse` = ssh -R (local → server). */
export type PortDirection = 'forward' | 'reverse'

/**
 * Who created the mapping. `manual` mappings stay until the user deletes them;
 * `auto` ones (created when a localhost link in chat is clicked, or when the
 * browser is told to open a server-local URL) are reclaimed after 30 minutes idle.
 */
export type PortSource = 'manual' | 'auto'

/**
 * Serial port spec carried by a `protocol === 'serial'` mapping. Field names
 * follow the wire contract (`dataBits`, `stopBits`, `keepSecs`).
 */
export interface SerialSpec {
  port?: string
  usb?: { vid?: number; pid?: number }
  baud: number
  dataBits: number
  parity: string
  stopBits: number
  flow: string
  keepSecs?: number
}

export interface ForwardedPort {
  port: number
  localPort: number
  host: string
  name: string
  /** What kind of target: 'tcp' (an ordinary TCP endpoint) or 'serial'. */
  protocol: string
  /**
   * What the target was probed to speak: 'http' / 'https' / 'ssh', or empty
   * when it is serial, was never probed, or the probe did not recognize it.
   * Drives the badge and how the port is opened — never how bytes are moved.
   */
  detectedProtocol?: string
  /** Omitted by older backends; treat as 'forward'. */
  direction?: PortDirection
  /** Omitted by older backends; treat as 'manual'. */
  source?: PortSource
  /** `local` (this client / server loopback) or `bridge` (a registered bridge). */
  targetKind?: 'local' | 'bridge'
  /** The bridge that dials the target when `targetKind === 'bridge'`. */
  deviceId?: string
  /** Present when `protocol === 'serial'`. */
  serial?: SerialSpec
  active: boolean
  enabled: boolean
}

/** True when the port is an ssh -R mapping (local service exposed to the server). */
export function isReversePort(p: ForwardedPort): boolean {
  return p.direction === 'reverse'
}

/** True when the mapping was created automatically and can be reclaimed when idle. */
export function isAutoPort(p: ForwardedPort): boolean {
  return p.source === 'auto'
}

/**
 * True when the mapping is carried by a bridge (the server binds the port
 * itself and pushes the stream over the device channel): it never rides the
 * tunnel, and the native clients must not try to bind it locally.
 */
export function isBridgePort(p: ForwardedPort): boolean {
  return p.targetKind === 'bridge'
}

/**
 * Returns the subset of ports that are enabled (user-controlled forwarding active).
 * Disabled ports are excluded from tunnel health determination.
 */
export function enabledPorts(ports: ForwardedPort[]): ForwardedPort[] {
  return ports.filter(p => p.enabled)
}

/**
 * Check if any enabled port has an active backend.
 */
export function hasActivePort(ports: ForwardedPort[]): boolean {
  return enabledPorts(ports).some(p => p.active)
}

/**
 * Determines tunnel status from port state.
 * `hasPorts` indicates whether there are any enabled registered ports.
 * When there are enabled ports but none is active, the tunnel is degraded.
 * When there are no enabled ports, or at least one is active, the tunnel is OK.
 *
 * Bridge mappings are excluded: the server binds and pushes them itself, so
 * their state says nothing about the tunnel (a working bridge mapping must not
 * make a healthy tunnel read "degraded", nor a bridge-only install look broken).
 */
export function tunnelStatusFromPorts(ports: ForwardedPort[]): 'ok' | 'degraded' {
  const tunnelPorts = ports.filter(p => !isBridgePort(p))
  const hasPorts = enabledPorts(tunnelPorts).length > 0
  const anyActive = hasActivePort(tunnelPorts)
  if (hasPorts && !anyActive) return 'degraded'
  return 'ok'
}

/**
 * True when the host cannot forward ports, or the SSH listener is off AND the
 * configured transport cannot carry the forwards over h2.
 *
 * This is the ONE expression behind every "port mapping is unavailable" gate in
 * the UI — the dock tab filter, the force-switch watcher, the localhost-URL
 * annotation/click guards and the panel's warning banner. It lives here, not in
 * each call site, precisely so those gates cannot drift apart.
 *
 * Since the SSH listener became unconditional (ApplyDefaults pins
 * `port_forward.enabled`) and the server transport is pinned to `both`, the
 * h2 alternative normally keeps forwarding available on a capable host. The
 * listener may still fail to bind (ClearSSHServer retracts the reference, and
 * `/api/ssh/info` then reports enabled:false), so callers must keep both server
 * transports and the host capability in the decision.
 *
 * `sshEnabled` is the tri-state from `/api/ssh/info`. `undefined`/`null` means
 * "not loaded yet" and must NOT read as disabled — only an explicit `false`
 * counts, otherwise the gate would flash on every load.
 *
 * `sshLoaded` says whether that answer actually arrived. A failed request
 * leaves `sshEnabled` null too, and there the conservative choice is the
 * opposite one: the value will not retry on its own, so reading "unknown" as
 * disabled hid the proxy tab for the whole session (only a reload brought it
 * back after SSH recovered). The rule matches `useFeatureFlags` — a request
 * that never landed reads as ON. Pass `true` (the default) when the caller only
 * has the value and cannot tell the two cases apart.
 *
 * `transportAllowsH2` is the caller's read of the server's
 * `port_forward.transport` (see usePortForward's `transportAllowsH2`).
 *
 * `hostTunnelSupported` is the native host's tunnel capability. An explicit
 * false disables forwarding regardless of server configuration; true preserves
 * the behavior of existing callers and hosts that predate capability reporting.
 */
export function portForwardUnavailable(
  sshEnabled: boolean | null | undefined,
  transportAllowsH2: boolean,
  hostTunnelSupported: boolean = true,
  sshLoaded: boolean = true,
): boolean {
  // A request that never landed is not evidence of anything: keep the feature
  // reachable rather than hiding its only entry point until the page reloads.
  if (!sshLoaded) return !hostTunnelSupported
  return !hostTunnelSupported || (sshEnabled === false && !transportAllowsH2)
}

/**
 * The scheme to open a forwarded port with: https only when the server's
 * on-demand probe recognized the target as speaking TLS. Everything else —
 * plain HTTP, SSH, an unrecognized service, or a not-yet-probed target — is
 * opened as http, and an SSH target is not opened in a browser at all.
 */
export function schemeForService(service?: string): 'http' | 'https' {
  return service === 'https' ? 'https' : 'http'
}

/**
 * Build the URL for opening a forwarded port.
 * Uses localhost since it's the local listening address.
 * Omits the port number when it's the default for the protocol (80 for http, 443 for https).
 *
 * `service` is the server-detected service type (see ForwardedPort.detectedProtocol),
 * not the mapping's stored protocol kind (tcp / serial).
 */
export function buildPortUrl(localPort: number, service?: string, path?: string): string {
  const scheme = schemeForService(service)
  // Omit port if it's the default for the protocol
  if ((scheme === 'http' && localPort === 80) || (scheme === 'https' && localPort === 443)) {
    return `${scheme}://localhost${path || '/'}`
  }
  return `${scheme}://localhost:${localPort}${path || '/'}`
}

/**
 * Build the server-side address of a reverse mapping, for the user to reach from
 * a shell on the server host (e.g. `curl http://127.0.0.1:9000`).
 *
 * Always 127.0.0.1: reverse mappings bind the server's loopback only, so the
 * address is only meaningful on the server itself. Omits the port when it is the
 * default for the protocol.
 */
export function buildServerAddress(serverPort: number, service?: string): string {
  const scheme = schemeForService(service)
  if ((scheme === 'http' && serverPort === 80) || (scheme === 'https' && serverPort === 443)) {
    return `${scheme}://127.0.0.1`
  }
  return `${scheme}://127.0.0.1:${serverPort}`
}

/** Result of sshInstallHint: how to obtain a local `ssh` client per OS. */
export type SshInstallHint =
  | { kind: 'windows'; url: string }              // Download page
  | { kind: 'mac'; noInstall: true }              // Preinstalled
  | { kind: 'linux'; command: string }            // Package-manager install command
  | null                                          // Unknown platform — no hint

const WINDOWS_OPENSSH_URL = 'https://learn.microsoft.com/windows-server/administration/openssh/openssh_install_firstuse'

/**
 * Resolves the platform-specific hint for getting an `ssh` client on the machine
 * that runs the manual SSH tunnel command (web mode only; tunnel guide is hidden
 * in app mode). Pass the static UA booleans so the function stays pure/testable:
 *   windows → official OpenSSH download/install page
 *   mac     → OpenSSH is bundled with macOS, nothing to install
 *   linux   → distro-agnostic apt/yum fallback install command
 */
export function sshInstallHint(opts: {
  windows: boolean
  macDesktop: boolean
  linuxDesktop: boolean
}): SshInstallHint {
  if (opts.windows) return { kind: 'windows', url: WINDOWS_OPENSSH_URL }
  if (opts.macDesktop) return { kind: 'mac', noInstall: true }
  if (opts.linuxDesktop) return { kind: 'linux', command: 'sudo apt install openssh-client || sudo yum install openssh-clients' }
  return null
}
