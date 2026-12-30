import { ref, computed, watch } from 'vue'
import { apiGet, apiPost, apiPut, apiDelete } from '@/utils/api'
import { useAppMode } from './useAppMode.ts'
import { gt } from '@/composables/useLocale'
import { useToast } from '@/composables/useToast.ts'
import { tunnelStatusFromPorts as tunnelStatusFromPortsUtil, buildPortUrl, isReversePort, isBridgePort } from '@/utils/portForwardUtils.ts'
import type { PortDirection, PortSource, ForwardedPort, SerialSpec } from '@/utils/portForwardUtils.ts'
import { transportLabelKey } from '@/utils/tunnelTransport.ts'
import { store } from '@/stores/app'
import { useSettingsConfig } from './useSettingsConfig'
import {
  getNative,
  reconnectTunnel as nativeReconnectTunnel,
  listLanInterfaces as nativeListLanInterfaces,
  scanLanDevices as nativeScanLanDevices,
  supportsLanScan,
} from '@/utils/clawbenchNative'
import type { ClawBenchNative, LanInterface, LanScanDevice } from '@/utils/clawbenchNative'
import { appLog } from '@/utils/appLog'

/**
 * Extra mapping fields beyond the original (port, host, name, protocol,
 * direction) tuple: a bridge target (`targetKind=bridge` + the bridge's
 * `deviceId`) or a serial spec (`protocol=serial`).
 */
export interface PortMappingExtra {
  targetKind?: 'local' | 'bridge'
  deviceId?: string
  serial?: SerialSpec | null
  /** Optional preferred listening port for a new mapping (0/absent = auto). */
  localPort?: number
  /** Who created it: 'manual' (default) or 'auto' (reclaimed after 30 min idle). */
  source?: PortSource
}

const TAG = 'PortForward'

interface DetectedPort {
  port: number
  protocol: string
  processName: string
  processArgs: string
}

export interface SSHConnectionStats {
  connected: boolean
  clientCount: number
  activeChannels: number
  lastConnectedAt?: string
}

export interface SSHInfo {
  enabled: boolean
  host: string
  port: number
  username: string
  fingerprint: string
  command: string
  connectionStats: SSHConnectionStats | null
}

export type TunnelStatus = 'unknown' | 'ok' | 'disconnected' | 'degraded'

/**
 * Outcome of the one-shot link probe. `unsupported` means the host cannot run
 * one at all (web mode, or a bridge that predates the port primitives) — the
 * caller falls back to the plain health check instead of reporting a verdict.
 */
export type TunnelProbeVerdict = 'ok' | 'failed' | 'unsupported'

export type TunnelErrorType = 'auth' | 'network' | 'hostkey' | 'unknown' | ''

/**
 * Tunnel transport: which wire carries the forwards, or `''` when unknown.
 *
 * There is no `'both'` any more: the server-side switch is `ssh` | `h2`
 * (`port_forward.transport`), and every client follows the value the server
 * reports from /api/ssh/info. This type is only used for display.
 */
export type TunnelTransport = 'ssh' | 'h2' | ''

// Module-level shared state
const ports = ref<ForwardedPort[]>([])
const detectedPorts = ref<DetectedPort[]>([])
const loading = ref(false)
// Whether a user-triggered refresh (header button / panel open) is in flight.
// Kept separate from `loading` on purpose: `loading` blanks the list for a
// "loading" placeholder, which is right on first load but wrong for a refresh
// of an already-rendered list — the rows should stay put while the round runs.
const refreshing = ref(false)
const sshInfo = ref<SSHInfo | null>(null)
// Whether `/api/ssh/info/full` has answered at least once. `sshInfo === null`
// alone cannot be told apart from "the request failed", and the dock's gate
// treats the two differently: a failed load must not be read as "SSH is off"
// (that hid the proxy tab for the rest of the session — the value never
// retries, so only a page reload brought the tab back). It starts as resolved
// when a previous module instance already had an answer.
const sshInfoResolved = ref(false)
const tunnelStatus = ref<TunnelStatus>('unknown')
const tunnelMessage = ref('')
const tunnelChecking = ref(false)
const tunnelError = ref('')
const tunnelErrorType = ref<TunnelErrorType>('')

// The transport the server is configured to use ('ssh' | 'h2'), or '' when it
// cannot be determined yet. The server decides and the clients follow (see
// `port_forward.transport`), so this is read from the server config rather than
// from the host's own store — the two used to disagree.
const activeTransport = ref<TunnelTransport>('')

// True while probeTunnelLink() owns its temporary mapping — drives the probe
// button's spinner and disables it.
const probingTunnel = ref(false)

// Ports that are newly registered and waiting for SSH tunnel to become reachable.
// These show a yellow blinking dot instead of green/grey.
const connectingPorts = ref(new Set<number>())

// Pending bind watchdogs, keyed by localPort. Android's addForwardedPort is a
// synchronous void whose verdict arrives later through the
// `clawbench-port-forward-result` CustomEvent — but the native side does not
// always send one. When the service cannot be started at all (Android 12+
// rejects startForegroundService from the background, the Activity is gone, or
// the bind never reaches notifyPortForwardResult) nothing clears the pending
// flag, so the port spins "connecting" forever with no error and no retry.
// A watchdog turns that silence into a visible, actionable failure.
const pendingBindTimers = new Map<number, ReturnType<typeof setTimeout>>()

// Covers the worst honest path: 15s SSH connect + 2s post-bind reachability
// retry + the round-trip to the WebView. Anything slower than this is stuck,
// not slow.
const PENDING_BIND_TIMEOUT_MS = 25_000

// Whether the LOCAL listener for each localPort is actually accepting
// connections on this device. The server-side `active` flag probes the TARGET
// port on the server, so it stays green even when the local tunnel is dead —
// in app mode this map is the only honest source for the status dot.
// Empty in web mode (no native bridge to probe with), where `active` is used.
const localReachable = ref(new Map<number, boolean>())

// Port scan drawer state: whether a scan has ever completed (drives first-open auto-scan),
// the current scanning flag, and the open state of the scan drawer.
const scanDrawerOpen = ref(false)
const hasScanned = ref(false)
const scanning = ref(false)
// Non-empty when the last scan attempt failed. Kept separate from `hasScanned`
// so the UI can tell "the scan failed" apart from "the scan ran and found
// nothing" — both used to render the same empty state, which silently hid
// request failures (a 10s timeout on a busy host was indistinguishable from a
// genuinely empty port table).
const scanError = ref('')

/**
 * 装上「服务端请这台客户端代扫局域网」的事件监听。
 *
 * 服务端看不到客户端这边的网卡（手机在内网、服务端在公网），所以 AI 的
 * scan_lan_devices(where=client) 会在确认之后推一条 `lan_scan_command` 过来；
 * 这台设备扫完用鉴权过的 /api/proxy/lan-scan-result 交回。返回卸载函数。
 */
export function installLanScanListener(
  onEvent: (handler: (event: string, data: unknown) => void) => () => void,
): () => void {
  return onEvent((event, data) => {
    if (event !== 'lan_scan_command') return
    const cmd = data as { id?: string; cidr?: string } | null
    if (!cmd?.id) return
    void answerLanScanCommand(cmd.id, cmd.cidr || '')
  })
}

/** 扫完把结果交回服务端。交不回去也不要紧：服务端到点会报超时。 */
async function answerLanScanCommand(id: string, cidr: string): Promise<void> {
  try {
    const res = await nativeScanLanDevices(cidr)
    await apiPost('/api/proxy/lan-scan-result', { id, ok: true, result: res })
  } catch (e) {
    const message = e instanceof Error ? e.message : String(e)
    appLog.w(TAG, 'lan scan command failed', message)
    try {
      await apiPost('/api/proxy/lan-scan-result', { id, ok: false, error: message })
    } catch {
      // 同上：交不回去就交给服务端的超时。
    }
  }
}

// ── 局域网扫描（扫描抽屉的「局域网设备」段） ──────────────────────────
//
// 与服务端那段「服务器本机」是两件事：这里扫的是**用户手上这台设备**所在
// 网段里的其他机器（探测在桌面/安卓/鸿蒙的原生层做，网页端做不了）。
// 结果只留在界面上：不落库、不上报；只有用户点某一条，那一条才进服务端的
// 映射表（并且只能以反向映射进去——见 ProxyPanelContent 的预填）。
const lanInterfaces = ref<LanInterface[]>([])
// 选中的网段；空串 = 由宿主自己挑（通往服务器那张网卡，挑不到就退到第一张）。
const lanSubnet = ref('')
const lanDevices = ref<LanScanDevice[]>([])
const lanScanning = ref(false)
const lanHasScanned = ref(false)
const lanScanError = ref('')
// 结果不完整（总时长到点，或网段比 /24 宽只扫了前 254 台）。
const lanScanTruncated = ref(false)

// Port scans probe every listening port with a TLS handshake, so a host with
// 100+ ports can take far longer than the 10s default API timeout. The backend
// probes in parallel and bounds each handshake, but the ceiling still needs
// headroom for very busy hosts.
const SCAN_TIMEOUT_MS = 60_000

// Auto-refresh while the tunnel is unhealthy. Self-scheduling timeout rather
// than setInterval so the delay can grow: a failing round asks the native side
// to reconnect, which can take up to 15s (SSH connect) or 25s (fetchSSHPort +
// connect). A fixed 5s interval therefore produced rounds faster than they
// could finish — an unbounded queue on Android's single-threaded network
// executor, and (because each attempt takes the service lock) a main thread
// that could not run onDestroy() within Android's 5s input timeout → ANR.
let tunnelPollTimer: ReturnType<typeof setTimeout> | null = null
let tunnelPollActive = false
let tunnelPollFailures = 0
// Bumped by every start/stop. A round captures it when it is armed and refuses
// to re-arm if it changed: a round that was already awaiting when the poll was
// stopped and restarted must not fork a second chain, which would fire the
// reconnect twice as often (and can overlap two rounds, breaking the
// single-flight contract below).
let tunnelPollGeneration = 0

const TUNNEL_POLL_DELAYS_MS = [5_000, 15_000, 30_000, 60_000]

// Callback set by usePortForward() to handle port-forward-result events.
// We need this indirection because loadPorts() is defined inside usePortForward(),
// but the event listener is set up at module level.
//
// `reason` is optional (older hosts omit it; an absent value keeps the original
// "unreachable" copy). `requestedLocalPort` is the port the caller asked for,
// which differs from `localPort` when the listener had to bind a free neighbour
// — the callback re-keys the server registry in that case.
let onPortForwardResult: ((
  localPort: number,
  success: boolean,
  reason?: 'conflict' | 'unreachable',
  requestedLocalPort?: number,
) => void) | null = null

// Module-level listener for port forward result callbacks from Android native layer.
// The native BackgroundService calls notifyPortForwardResult() which dispatches
// a 'clawbench-port-forward-result' CustomEvent after each addPortForward completes.
// This replaces the old polling-based startPortConnectCheck approach.
let portForwardListenerInitialized = false

function ensurePortForwardListener() {
  if (portForwardListenerInitialized) return
  portForwardListenerInitialized = true

  window.addEventListener('clawbench-port-forward-result', ((e: CustomEvent) => {
    if (onPortForwardResult) {
      const { localPort, success, reason, requestedLocalPort } = e.detail
      onPortForwardResult(localPort, success, reason, requestedLocalPort)
    }
  }) as EventListener)
}

// Desktop (Electron) counterpart of the Android drift signal above. When a
// reconnect's rebuild re-binds a forward whose previous port is now taken, the
// listener lands on a different port than the server registry is keyed by. The
// main process relays `{ requested, actual }` and we re-key the registry here,
// exactly as the Android `clawbench-port-forward-result` path does.
let onPortRebound: ((requested: number, actual: number) => void) | null = null
let portReboundListenerInitialized = false

function ensurePortReboundListener() {
  if (portReboundListenerInitialized) return
  portReboundListenerInitialized = true

  window.addEventListener('clawbench-port-rebound', ((e: CustomEvent) => {
    const { requested, actual } = e.detail || {}
    if (onPortRebound && typeof requested === 'number' && typeof actual === 'number') {
      onPortRebound(requested, actual)
    }
  }) as EventListener)
}

// Server-side idle reaper reclaimed one or more auto-created mappings (they sat
// idle for 30 minutes). The registry entry is gone, but the local listener this
// device bound for it is not — so drop it and refresh instead of waiting for the
// next poll. The server broadcasts `port_mapping_reclaimed`; useGlobalEvents
// re-emits it as this window event.
// The listener is installed once per window and reads the handler off the window,
// not a module-level variable: tests re-import this module (vi.resetModules) and
// a module-level flag would install one more listener per import — every old one
// still firing its stale closure on each event.
const RECLAIMED_HANDLER = '__clawbenchPortReclaimedHandler'

function ensurePortReclaimedListener() {
  const host = window as unknown as Record<string, unknown>
  if (typeof host[RECLAIMED_HANDLER] !== 'function') {
    window.addEventListener('clawbench-port-mapping-reclaimed', ((e: CustomEvent) => {
      const handler = (window as unknown as Record<string, unknown>)[RECLAIMED_HANDLER] as
        ((localPorts: number[]) => void) | undefined
      const localPorts = (e.detail as { localPorts?: unknown } | null)?.localPorts
      if (handler && Array.isArray(localPorts)) {
        handler(localPorts.filter((p): p is number => typeof p === 'number'))
      }
    }) as EventListener)
    host[RECLAIMED_HANDLER] = null
  }
}

/** Returns true if any enabled port has an active backend (bridge mappings excluded). */
function hasActivePorts(): boolean {
  return effectivePorts().some(p => p.enabled && p.active && !isBridgePort(p))
}

// The app-mode flag is a module-level singleton ref, so reading it here keeps
// the module-level helpers below (effectivePorts, tunnelStatusFromPorts) in
// sync with the value usePortForward() exposes.
const { isAppMode } = useAppMode()

// Cold start, resume and a link tap may arrive together. Finish one registry
// read / native bind / server re-key before the next one reads those ports.
//
// A single hung operation (a network call without a timeout, a native bridge
// call that never settles) must not wedge the queue forever: every later port
// sync would otherwise sit behind it and the UI would never recover. Each
// operation therefore waits for its predecessor at most `timeoutMs`. If the
// predecessor is still stuck when that expires, the new operation runs against
// the tail instead of waiting any longer; when the stuck one eventually
// settles the chain continues from the tail. Callers of the stuck operation
// itself still get its real result.
const PORT_SYNC_TIMEOUT_MS = 15_000
let portSync: Promise<void> = Promise.resolve()
function serializePortSync<T>(operation: () => Promise<T>, timeoutMs = PORT_SYNC_TIMEOUT_MS): Promise<T> {
  const previous = portSync
  let timer: ReturnType<typeof setTimeout> | undefined
  const wait = new Promise<void>((resolve) => {
    timer = setTimeout(resolve, timeoutMs)
    // Waiting out a hung operation must not keep the process alive once the
    // queue has settled.
    ;(timer as { unref?: () => void }).unref?.()
  })
  const result = Promise.race([previous, wait]).then(operation)
  const tail = result.then(() => {}, () => {})
  portSync = tail
  void result.finally(() => clearTimeout(timer))
  return result
}

// Single-flight state for the reachability probe. Module-scoped on purpose: it
// protects the module-level `localReachable`, while usePortForward() is called
// from several places (the panel, App.vue's syncToNative, the localhost
// annotation handler). A closure-local flag would let two instances probe
// concurrently — each probe is a synchronous JS-bridge call that can take 500ms
// on Android, so overlapping rounds double the bridge load.
//
// A round requested while one is in flight is QUEUED, not dropped. Dropping it
// is what left a freshly created mapping red until a manual refresh: the first
// round runs from registerPort's fire-and-forget loadPorts BEFORE Android's
// async bind completes, records `false`, and the native success event's
// re-probe was discarded — so the stale `false` was what the dot rendered.
let probingReachability = false
let reprobeRequested = false

/**
 * Ports with their `active` flag corrected for the local device.
 *
 * The server computes `active` by probing the target port ON THE SERVER, which
 * says nothing about whether this device's tunnel listener exists. In app mode
 * we therefore override it with the locally probed result: a port is only
 * "active" when the local listener answers AND the server sees the target up.
 * `undefined` (never probed) falls back to the server's value.
 *
 * Web mode is untouched — there is no local tunnel to probe, and `active` is
 * already the right answer there.
 */
function effectivePorts(): ForwardedPort[] {
  if (!isAppMode.value || localReachable.value.size === 0) return ports.value
  return ports.value.map(p => {
    // A reverse mapping has no client-side listener to probe: its `active` flag
    // comes from the server-side bind, which is already the honest answer.
    // A bridge mapping is bound by the server too (never by this client).
    if (isReversePort(p) || isBridgePort(p)) return p
    const reachable = localReachable.value.get(p.localPort)
    if (reachable === undefined) return p
    return { ...p, active: reachable && p.active }
  })
}

// Sync enabled port count to global store for dock badge.
// Counts ENABLED ports (not just connected ones) so the badge stays visible
// even when the tunnel/backends are temporarily down.
watch(ports, () => {
  store.state.portForwardEnabledCount = ports.value.filter(p => p.enabled).length
}, { deep: true })

/**
 * Determines tunnel status from port state (delegates to pure utility).
 */
function tunnelStatusFromPorts(_hasPorts: boolean): 'ok' | 'degraded' {
  return tunnelStatusFromPortsUtil(effectivePorts())
}

/**
 * Manages port forwarding state: list of forwarded ports, CRUD operations,
 * auto-detection, and registration with Android native layer.
 */
export function usePortForward() {
  // Reads `port_forward.transport` from `/api/config` for the web health gate
  // (`tunnelTransportAllowsH2()`): the server config is the only place that
  // says whether an h2 path exists when the SSH listener is off. The native
  // clients no longer consume this value — Android decides via its local
  // switch and Electron is pinned to SSH — so nothing here is pushed to the
  // bridge any more.
  const { getServerValue } = useSettingsConfig()

  // Set up the callback for native port-forward-result events.
  // This needs to be inside usePortForward() because it calls loadPorts()
  // which is defined here. The module-level event listener dispatches to this callback.
  if (!onPortForwardResult) {
    onPortForwardResult = (
      localPort: number,
      success: boolean,
      reason?: 'conflict' | 'unreachable',
      requestedLocalPort?: number,
    ) => {
      const requested = requestedLocalPort ?? localPort
      // The native verdict landed — the watchdog has nothing left to decide.
      clearPendingBindTimer(requested)
      clearPendingBindTimer(localPort)
      // The listener may have moved to a free port when the requested one was
      // occupied. Re-key the server so DELETE/PUT/enable and the UI URL follow
      // it, exactly like the desktop path does from the bind result.
      if (success && localPort !== requested) {
        void (async () => {
          if (await rebindServerPort(requested, localPort)) {
            connectingPorts.value.delete(requested)
            connectingPorts.value.add(localPort)
            connectingPorts.value = new Set(connectingPorts.value)
            const toast = useToast()
            toast.show(gt('portForward.portRebound', { requested, port: localPort }), { icon: 'shuffle', type: 'info' })
          } else {
            // The server refused the new key; release the orphaned listener.
            removeNativeForward(localPort)
            reportForwardFailure(requested, 'conflict')
          }
          loadPorts(true)
        })()
        return
      }
      connectingPorts.value.delete(localPort)
      connectingPorts.value = new Set(connectingPorts.value)
      // Refresh port list to pick up the new active state from backend
      loadPorts(true)
      if (!success) {
        reportForwardFailure(localPort, reason)
      }
    }
  }

  // Desktop counterpart: a rebuild after reconnect re-bound a forward on a
  // different local port. Re-key the server registry and refresh so the UI URL,
  // delete and enable all follow the port that is actually listening.
  if (!onPortRebound) {
    onPortRebound = (requested: number, actual: number) => {
      clearPendingBindTimer(requested)
      clearPendingBindTimer(actual)
      void (async () => {
        if (await rebindServerPort(requested, actual)) {
          if (connectingPorts.value.delete(requested)) {
            connectingPorts.value.add(actual)
            connectingPorts.value = new Set(connectingPorts.value)
          }
          const toast = useToast()
          toast.show(gt('portForward.portRebound', { requested, port: actual }), { icon: 'shuffle', type: 'info' })
        } else {
          // The server refused the new key (another mapping took the port, or
          // the row was deleted): release the orphaned listener so it is not
          // left running with no registry entry.
          removeNativeForward(actual)
        }
        loadPorts(true)
      })()
    }
  }

  // Auto mappings reclaimed by the server's idle reaper: release this device's
  // local listeners for them and refresh the list.
  //
  // The listener is installed here rather than only in registerPort: an auto
  // mapping can arrive from the DB at startup (a previous run's), with no
  // registerPort call in this session at all — and that listener is exactly
  // what cleans up after it is reclaimed.
  ensurePortReclaimedListener()
  ;(window as unknown as Record<string, unknown>)[RECLAIMED_HANDLER] = (localPorts: number[]) => {
    void Promise.all(localPorts.map(lp => removeNativeForward(lp))).then(() => loadPorts(true))
  }

  async function fetchRegisteredPorts(): Promise<ForwardedPort[]> {
    const data = await apiGet<{ ports: ForwardedPort[] }>('/api/proxy/ports')
    if (!Array.isArray(data?.ports)) throw new Error('Invalid port registry response')
    return data.ports
  }

  /**
   * Ask the server to probe the targets of mappings and report what each speaks
   * (`{services: {<localPort>: 'http'|'https'|'ssh'|''}}`).
   *
   * On demand, not on every poll: a probe dials the target up to three times,
   * so it only runs when the mappings panel opens or the user refreshes. A
   * probe that fails is not an error here — the list just shows those ports as
   * plain TCP. The server caches answers by target address, so calling this
   * again is cheap until a new mapping appears; `force` re-probes everything
   * (the refresh button), which is how a target that was down when the panel
   * opened gets its badge once it comes up.
   */
  async function detectMappingServices(force = false): Promise<Record<string, string>> {
    try {
      const res = await apiPost<{ services?: Record<string, string> }>('/api/proxy/ports/detect-services', force ? { force: true } : {})
      return res?.services || {}
    } catch {
      return {}
    }
  }

  async function loadPorts(silent = false) {
    // Only a first load (nothing on screen yet) may show the skeleton. A reload
    // of an already-rendered list must keep the rows in place: the tunnel poll
    // re-reads the list every few seconds while the tunnel is down, and
    // swapping the rows for the placeholder on each round made the page flicker
    // exactly when the tunnel was unhealthy.
    if (!silent && ports.value.length === 0) loading.value = true
    try {
      ports.value = await fetchRegisteredPorts()
      // Clear connectingPorts when backend reports a port as active.
      // In web mode this is the ONLY path (no native callback).
      // In app mode this is a safety net: the native clawbench-port-forward-result
      // callback may arrive BEFORE connectingPorts.add() runs (the await in
      // registerPort yields to the event loop, allowing the CustomEvent to fire
      // while connectingPorts is still empty), so the delete is a no-op and the
      // port gets stuck yellow forever. Checking here on every loadPorts() ensures
      // the yellow dot always clears once the backend confirms the port is active.
      if (connectingPorts.value.size > 0) {
        let changed = false
        for (const p of ports.value) {
          if (p.active && connectingPorts.value.has(p.localPort)) {
            connectingPorts.value.delete(p.localPort)
            changed = true
          }
        }
        if (changed) {
          connectingPorts.value = new Set(connectingPorts.value)
        }
      }
      // Refresh local reachability so the status dots reflect THIS device's
      // tunnel rather than only the server's view of the target port.
      await refreshLocalReachability()
    } finally {
      if (!silent) loading.value = false
    }
  }

  /**
   * Probe each enabled port's LOCAL listener on this device and record the
   * result in `localReachable`.
   *
   * Sequential on purpose: on Android each probe crosses the JS bridge and can
   * take up to 500ms, so firing them all at once would stall the bridge. The
   * whole map is replaced each round, which also prunes ports that disappeared.
   * Web mode clears the map — there is no local tunnel to probe, and `active`
   * already reflects the right thing there.
   */
  async function refreshLocalReachability() {
    const native = getNative()
    if (!isAppMode.value || typeof native?.testPortReachable !== 'function') {
      if (localReachable.value.size > 0) localReachable.value = new Map()
      return
    }
    // Single-flight with a queued re-run. Probes are sequential and can take
    // 500ms each, while loadPorts() is called from a 5s poll; running rounds
    // concurrently would double the bridge load, so an overlapping request is
    // remembered and honoured as soon as the current round finishes. Dropping
    // it instead (the old behaviour) let a stale pre-bind result outlive the
    // success event's re-probe and stick as a red dot.
    if (probingReachability) {
      reprobeRequested = true
      return
    }
    probingReachability = true
    try {
      do {
        // Clear before the round: a request arriving during this round must
        // schedule the NEXT one, not be swallowed by a stale flag.
        reprobeRequested = false
        const next = new Map<number, boolean>()
        for (const p of ports.value) {
          // Reverse mappings have no local listener — probing would always fail
          // and paint every reverse entry as tunnel-down. Bridge mappings are
          // bound by the server as well.
          if (!p.enabled || isReversePort(p) || isBridgePort(p)) continue
          try {
            next.set(p.localPort, (await native.testPortReachable(p.localPort)) === true)
          } catch {
            next.set(p.localPort, false)
          }
        }
        localReachable.value = next
      } while (reprobeRequested)
    } finally {
      probingReachability = false
      reprobeRequested = false
    }
  }

  /**
   * Register a forward with the native layer and surface a hard failure.
   *
   * The bridge is heterogeneous and so are its success signals:
   *   - Current Electron: `AddForwardResult` — an explicit ok/reason, and the
   *     port actually bound (which may differ from `localPort` when it was
   *     already taken on this machine).
   *   - Legacy Electron: a bare boolean.
   *   - Android: `undefined` (a synchronous @JavascriptInterface void). Its
   *     verdict arrives later through the `clawbench-port-forward-result`
   *     CustomEvent, so an absent value is NOT success and NOT failure — the
   *     pending indicator must stay until the event lands.
   *
   * Only an explicit `false` (or `{ok:false}`) means failure: treating undefined
   * as failure would pop a false error on every Android call, and swallowing
   * false (the old behaviour) left a dead mapping looking healthy.
   *
   * Resolves to the port the listener actually bound (== `localPort` when it
   * did not move, or when the verdict is still pending), or null on failure.
   */
  async function addNativeForward(localPort: number, targetPort: number, host: string, direction?: PortDirection): Promise<number | null> {
    const native = getNative()
    const isReverse = direction === 'reverse'
    const method = isReverse ? native?.addReverseForwardedPort : native?.addForwardedPort
    if (!method) {
      if (isReverse) {
        // A host that predates ssh -R cannot publish reverse mappings at all.
        // That is a capability gap, not a failure: the panel shows the manual
        // `ssh -R` command instead, and a toast on every sync would be noise.
        return localPort
      }
      // A missing FORWARD method used to be reported as SUCCESS (`return
      // localPort`), so a host that predates the forward bridge — or one whose
      // @JavascriptInterface methods are invisible — left a mapping that looked
      // healthy while nothing listened. Report it like any other bind failure
      // and name the missing method, so the cause is visible in client.log.
      appLog.w(TAG, `native bridge has no addForwardedPort — cannot bind local port ${localPort}`)
      reportForwardFailure(localPort, 'bridge')
      return null
    }
    // For a reverse mapping the roles flip: `localPort` is the server-side bind
    // port and `targetPort` the local service to relay to.
    let raw: unknown
    try {
      raw = await Promise.resolve(method.call(native, localPort, targetPort, host || ''))
    } catch (e) {
      appLog.w(TAG, `native bind call threw for local port ${localPort}`, e)
      reportForwardFailure(localPort)
      return null
    }
    const outcome = classifyForwardResult(raw, localPort)

    if (outcome.kind === 'failure') {
      reportForwardFailure(localPort, outcome.reason)
      return null
    }
    if (outcome.kind === 'pending') {
      // Android: the CustomEvent will clear the indicator and re-key if needed.
      // Arm a watchdog in case it never arrives (see pendingBindTimers).
      armPendingBindTimer(localPort)
      return localPort
    }
    if (outcome.port !== localPort) {
      // The listener moved to a free port; re-key the server so DELETE/PUT/
      // enable and the UI URL follow it.
      const rebound = await rebindServerPort(localPort, outcome.port)
      if (rebound) {
        clearPendingBindTimer(localPort)
        connectingPorts.value.delete(localPort)
        connectingPorts.value.add(outcome.port)
        connectingPorts.value = new Set(connectingPorts.value)
        loadPorts(true)
        return outcome.port
      }
      // The server refused (another mapping took the port between our bind and
      // this call). Release the listener we just bound and report the conflict —
      // never leave a listener the registry does not know about.
      removeNativeForward(outcome.port, direction)
      reportForwardFailure(localPort, 'conflict')
      return null
    }
    // Bound on the requested port: mirror onPortForwardResult.
    clearPendingBindTimer(localPort)
    if (connectingPorts.value.delete(localPort)) {
      connectingPorts.value = new Set(connectingPorts.value)
    }
    loadPorts(true)
    return localPort
  }

  type ForwardOutcome =
    | { kind: 'success'; port: number }
    | { kind: 'pending' }
    | { kind: 'failure'; reason: 'conflict' | 'unreachable' }

  /**
   * Classify the native bind result.
   *
   * `undefined`/`null` is PENDING, not success: Android's method is a
   * synchronous void whose verdict arrives via the CustomEvent, so clearing the
   * pending indicator here would flash "connected" before the bind is known.
   */
  function classifyForwardResult(raw: unknown, requested: number): ForwardOutcome {
    if (raw === false) return { kind: 'failure', reason: 'unreachable' }
    if (raw === true) return { kind: 'success', port: requested }
    if (raw == null) return { kind: 'pending' }
    const r = raw as { ok?: boolean; port?: unknown; reason?: unknown }
    if (r.ok === false) {
      return { kind: 'failure', reason: r.reason === 'conflict' ? 'conflict' : 'unreachable' }
    }
    if (typeof r.port === 'number' && r.port > 0) return { kind: 'success', port: r.port }
    return { kind: 'success', port: requested }
  }

  /**
   * Move the server's registry key from `oldPort` to `newPort`.
   *
   * Returns false when the server refused (409 = another mapping took the port,
   * 404 = the mapping was deleted concurrently). The caller then releases the
   * listener rather than leaving it orphaned.
   */
  async function rebindServerPort(oldPort: number, newPort: number): Promise<boolean> {
    try {
      await apiPost('/api/proxy/ports/rebind', { localPort: oldPort, newLocalPort: newPort })
      return true
    } catch (e) {
      appLog.w(TAG, `rebind ${oldPort} -> ${newPort} failed`, e)
      return false
    }
  }

  /** Tear down a native forward of either direction. */
  function removeNativeForward(localPort: number, direction?: PortDirection): Promise<void> {
    const native = getNative()
    const method = direction === 'reverse' ? native?.removeReverseForwardedPort : native?.removeForwardedPort
    if (!method) return Promise.resolve()
    return Promise.resolve(method.call(native, localPort)).catch(() => {})
  }

  /** Cancel a pending-bind watchdog (the verdict arrived, one way or another). */
  function clearPendingBindTimer(localPort: number) {
    const timer = pendingBindTimers.get(localPort)
    if (timer !== undefined) {
      clearTimeout(timer)
      pendingBindTimers.delete(localPort)
    }
  }

  /**
   * Turn a silent pending bind into a reported failure.
   *
   * Only fires when nothing else settled the port: `connectingPorts` is still
   * waiting AND the local listener is not answering. Both halves matter — the
   * native success event may have been dropped while the listener came up
   * anyway, in which case reporting a failure would be a lie, and a port the
   * user removed meanwhile must not resurface as an error toast.
   *
   * Probes the listener directly instead of reading `localReachable`: that map
   * is only refreshed by loadPorts(), so at this point it may still hold the
   * pre-bind result (or nothing at all) and would report a healthy listener as
   * dead.
   */
  function armPendingBindTimer(localPort: number) {
    clearPendingBindTimer(localPort)
    pendingBindTimers.set(
      localPort,
      setTimeout(async () => {
        pendingBindTimers.delete(localPort)
        if (!connectingPorts.value.has(localPort)) return
        const native = getNative()
        let reachable = localReachable.value.get(localPort) === true
        if (typeof native?.testPortReachable === 'function') {
          try {
            reachable = (await native.testPortReachable(localPort)) === true
          } catch {
            // Probe failed — fall back to the cached answer.
          }
        }
        // Re-check after the await: the native verdict may have landed, or the
        // user may have removed the mapping, while the probe was in flight.
        if (!connectingPorts.value.has(localPort)) return
        if (reachable) {
          // Listener is up; only the event was lost. Clear the indicator.
          connectingPorts.value.delete(localPort)
          connectingPorts.value = new Set(connectingPorts.value)
          return
        }
        appLog.w(
          TAG,
          `bind for local port ${localPort} produced no native verdict within ${PENDING_BIND_TIMEOUT_MS}ms`,
        )
        reportForwardFailure(localPort)
      }, PENDING_BIND_TIMEOUT_MS),
    )
  }

  /**
   * Clear the pending indicator and tell the user the forward could not be set
   * up. `reason === 'conflict'` means the LOCAL port was occupied (retry on
   * another port); `'bridge'` means the native host has no forward method at
   * all (old or broken shell — retrying will not help); anything else is the
   * tunnel/target being unreachable — which is what the original copy was
   * written for and must not be shown for a client-side conflict.
   */
  function reportForwardFailure(localPort: number, reason?: 'conflict' | 'bridge' | 'unreachable') {
    clearPendingBindTimer(localPort)
    if (connectingPorts.value.delete(localPort)) {
      connectingPorts.value = new Set(connectingPorts.value)
    }
    const toast = useToast()
    if (reason === 'conflict') {
      toast.show(gt('portForward.portConflict'), { icon: 'blocked', type: 'error' })
      return
    }
    if (reason === 'bridge') {
      toast.show(gt('portForward.bridgeUnsupported'), { icon: 'blocked', type: 'error' })
      return
    }
    toast.show(gt('portForward.portUnreachable'), { icon: 'blocked', type: 'error' })
  }

  /**
   * The POST/PUT body for a mapping. `targetKind` / `deviceId` are always sent
   * so the server can tell a bridge mapping from a local one; `serial` only
   * when a serial spec is given (JSON.stringify drops undefined anyway, but the
   * key must not appear for non-serial mappings).
   */
  function buildMappingBody(port: number, host: string, name: string, protocol: string, direction: PortDirection, extra?: PortMappingExtra) {
    const targetKind = extra?.targetKind === 'bridge' ? 'bridge' : 'local'
    const body: Record<string, unknown> = {
      port,
      host,
      name,
      protocol,
      direction,
      targetKind,
      deviceId: targetKind === 'bridge' ? (extra?.deviceId || '') : '',
    }
    if (extra?.serial) body.serial = extra.serial
    if (extra?.localPort && extra.localPort > 0) body.localPort = extra.localPort
    if (extra?.source) body.source = extra.source
    return body
  }

  async function registerPort(port: number, name?: string, protocol?: string, host?: string, direction?: PortDirection, extra?: PortMappingExtra): Promise<number> {
    const { localPort, bound } = await registerAndBind(port, name, protocol, host, direction, extra)
    return bound ?? localPort
  }

  async function registerAndBind(port: number, name?: string, protocol?: string, host?: string, direction?: PortDirection, extra?: PortMappingExtra) {
    const result = await apiPost<{ localPort: number }>('/api/proxy/ports', buildMappingBody(port, host || '', name || '', protocol || 'http', direction || 'forward', extra))
    // PRIVILEGED PORT POLICY: localPort may differ from port when the target port is
    // privileged (< 1024) — the backend remaps it to >= 1024 for Android/non-root.
    // Do NOT change this to assume localPort === port.
    const localPort = result?.localPort ?? port
    // A bridge mapping is bound by the server itself (and pushed over the
    // device channel): the native layer must not try to bind it locally, and
    // there is no local listener to wait for.
    if (extra?.targetKind === 'bridge') {
      checkTunnelHealth(true).catch(() => {})
      return { localPort, bound: localPort }
    }
    // Mark as "connecting" BEFORE calling native or awaiting anything.
    // The native clawbench-port-forward-result callback can fire at any time
    // after addForwardedPort (it runs on a background thread and dispatches
    // via runOnUiThread + evaluateJavascript). If we add to connectingPorts
    // AFTER the callback arrives, the delete in onPortForwardResult is a
    // no-op and the port gets stuck yellow forever.
    ensurePortForwardListener()
    ensurePortReboundListener()
    connectingPorts.value.add(localPort)
    connectingPorts.value = new Set(connectingPorts.value)
    // Register with the native layer: pass localPort, targetPort, host.
    // Await it so we can return the port the listener ACTUALLY bound: when the
    // requested port is taken on this machine the desktop shell binds the next
    // free one and re-keys the server, and the caller (a localhost-URL click)
    // must open THAT port. Android reports through the CustomEvent instead, so
    // it returns the requested port here and self-corrects on the next load.
    const bound = isAppMode.value ? await addNativeForward(localPort, port, host || '', direction) : localPort
    // Recompute the tunnel verdict, not just the list. `tunnelStatus` is only
    // written by checkTunnelHealth(), and syncToNative() returns early when the
    // server had no enabled ports at startup — so without this the panel stayed
    // on 'unknown' after the first add: the Android background-permission tip
    // (gated on `tunnelStatus === 'ok'`) never appeared, and the status row
    // kept claiming it had not checked. Fire-and-forget: the caller awaits the
    // registration, not a health round-trip.
    checkTunnelHealth(true).catch(() => {})
    return { localPort, bound }
  }

  async function updatePort(localPort: number, port: number, host: string, name: string, protocol: string, direction?: PortDirection, extra?: PortMappingExtra) {
    const previous = ports.value.find(p => p.localPort === localPort)
    const body = buildMappingBody(port, host, name, protocol, direction || 'forward', extra)
    await apiPut('/api/proxy/ports', { localPort, ...body })
    // Re-sync native layer after update: remove old, add new with correct localPort.
    // Fire-and-forget: the caller awaits the server write, not the local bind.
    // Bridge mappings are bound by the server, so neither side touches native.
    if (isAppMode.value && previous?.targetKind !== 'bridge' && extra?.targetKind !== 'bridge') {
      await removeNativeForward(localPort, previous?.direction ?? direction)
      void addNativeForward(localPort, port, host || '', direction)
    }
    await Promise.all([loadPorts(true), loadSSHInfo()])
  }

  async function unregisterPort(localPort: number) {
    // Look up the direction BEFORE deleting, so the native teardown targets the
    // right mapping (forward and reverse have separate native maps).
    const existing = ports.value.find(p => p.localPort === localPort)
    await apiDelete(`/api/proxy/ports?port=${localPort}`)
    // A user-removed port must not resurface as a watchdog error toast.
    clearPendingBindTimer(localPort)
    connectingPorts.value.delete(localPort)
    connectingPorts.value = new Set(connectingPorts.value)
    if (isAppMode.value && existing?.targetKind !== 'bridge') {
      removeNativeForward(localPort, existing?.direction)
    }
    await Promise.all([loadPorts(true), loadSSHInfo()])
  }

  /**
   * Remove every registered mapping.
   *
   * Sequential on purpose: each unregisterPort() tears down this device's
   * native listener and then reloads the list, and on Android every bridge call
   * crosses the JSBridge — firing them all at once would flood it (the same
   * reason refreshLocalReachability probes one port at a time). The list is
   * captured up front so the reloads inside unregisterPort cannot change what
   * is being iterated, and a single failure does not abandon the rest.
   */
  async function unregisterAllPorts(): Promise<number> {
    const localPorts = ports.value.map(p => p.localPort)
    let removed = 0
    let failed = 0
    for (const localPort of localPorts) {
      try {
        await unregisterPort(localPort)
        removed++
      } catch (e) {
        failed++
        appLog.w(TAG, `unregister all: port ${localPort} failed`, e)
      }
    }
    if (failed > 0) {
      // Some deletions went through, so surface the partial result rather than
      // a bare "failed": the list has genuinely changed.
      throw new Error(`${failed}/${localPorts.length} failed`)
    }
    return removed
  }

  async function detectPorts() {
    scanning.value = true
    scanError.value = ''
    try {
      const data = await apiGet<{ ports: DetectedPort[] }>('/api/proxy/detect', { timeoutMs: SCAN_TIMEOUT_MS })
      detectedPorts.value = data.ports || []
      hasScanned.value = true
    } catch (e) {
      // Swallowed on purpose. Callers invoke this unawaited (handleOpenScan) or
      // from a @click handler (rescanPorts), so rethrowing would surface as an
      // unhandledrejection that main.ts only logs. The failure is reported
      // through scanError instead.
      //
      // hasScanned deliberately stays false: it gates the first-open auto-scan,
      // so setting it here would disable retries after a single failure.
      detectedPorts.value = []
      scanError.value = e instanceof Error ? e.message : String(e)
    } finally {
      scanning.value = false
    }
  }

  /** Enable or disable a forwarded port on the backend, then refresh the list.
   *  In app mode, also sync the native SSH tunnel so disabling actually stops
   *  forwarding (otherwise the native layer keeps counting it in the notification). */
  async function setServerPortEnabled(localPort: number, enabled: boolean) {
    await apiPut('/api/proxy/ports/enabled', { localPort, enabled })
    await loadPorts(true)
  }

  async function setPortEnabled(localPort: number, enabled: boolean) {
    await setServerPortEnabled(localPort, enabled)
    if (isAppMode.value) {
      const p = ports.value.find(x => x.localPort === localPort)
      // Bridge mappings are bound by the server — nothing for the native layer.
      if (p && p.targetKind !== 'bridge') {
        if (enabled) {
          void addNativeForward(p.localPort, p.port, p.host || '', p.direction)
        } else {
          removeNativeForward(localPort, p.direction)
        }
      }
    }
    // Enabling/disabling changes which ports count toward the verdict, so the
    // status must be recomputed — same reason as registerPort.
    checkTunnelHealth(true).catch(() => {})
  }

  /** Open the scan drawer, auto-running a scan the first time it is opened. */
  async function openScanDrawer() {
    scanDrawerOpen.value = true
    if (!hasScanned.value && !scanning.value) {
      await detectPorts()
    }
  }

  /** Close the scan drawer. */
  function closeScanDrawer() {
    scanDrawerOpen.value = false
  }

  /** Re-run a scan from within the drawer. */
  async function rescanPorts() {
    await detectPorts()
  }

  // ── 局域网扫描 ──────────────────────────────────────────────────────

  /** 这台宿主能不能扫局域网（网页端不能：发不出裸 TCP、也读不到网卡）。 */
  const lanScanSupported = computed(() => supportsLanScan())

  /** 读一遍本机可扫描的网卡；已选网段不在了就清空（空串 = 扫本机所有网卡）。 */
  async function loadLanInterfaces() {
    lanInterfaces.value = await nativeListLanInterfaces()
    if (lanSubnet.value && !lanInterfaces.value.some(i => i.cidr === lanSubnet.value)) {
      lanSubnet.value = ''
    }
  }

  /** 选中的网段（下拉）。空串表示扫这台设备的所有网卡。 */
  function setLanSubnet(cidr: string) {
    lanSubnet.value = cidr
  }

  /**
   * 扫一遍局域网。失败只写 lanScanError，不抛出——调用方都是 @click，
   * 抛出去就成了 unhandledrejection（与 detectPorts 同一条理由）。
   */
  async function scanLan() {
    if (lanScanning.value) return
    lanScanning.value = true
    lanScanError.value = ''
    try {
      const res = await nativeScanLanDevices(lanSubnet.value)
      lanDevices.value = res.devices || []
      lanScanTruncated.value = res.truncated === true
      lanHasScanned.value = true
    } catch (e) {
      lanDevices.value = []
      lanScanError.value = e instanceof Error ? e.message : String(e)
    } finally {
      lanScanning.value = false
    }
  }

  /**
   * Tear down native forwards that no longer match an enabled server mapping.
   *
   * `native.getForwardedPorts()` lists the forwards the host currently has:
   * Android returns `{ port, host, direction }`, HarmonyOS returns the stored
   * `TunnelMapping`s as `{ port, targetPort, host, direction }`. Both shapes
   * are accepted; a field the host does not report is simply not compared.
   */
  async function pruneNativeForwards(native: ClawBenchNative, enabled: ForwardedPort[], onlyPort?: number) {
    if (!native.getForwardedPorts) return
    let current: Array<{ port: number; host?: string; direction?: PortDirection; targetPort?: number }>
    try {
      current = JSON.parse(await native.getForwardedPorts())
    } catch {
      return // Older bridges can still accept individual binds.
    }
    if (!Array.isArray(current)) return
    for (const item of current) {
      if (!item?.port || (onlyPort !== undefined && item.port !== onlyPort)) continue
      const wanted = enabled.find(p => p.localPort === item.port && (p.direction || 'forward') === (item.direction || 'forward'))
      if (!wanted || (item.host !== undefined && (wanted.host || '127.0.0.1') !== (item.host || '127.0.0.1')) ||
          (item.targetPort !== undefined && wanted.port !== item.targetPort)) {
        await removeNativeForward(item.port, item.direction)
      }
    }
  }

  function syncToNative() {
    return serializePortSync(syncEnabledPorts)
  }

  async function syncEnabledPorts() {
    if (!isAppMode.value) return
    const native = getNative()
    if (!native || native.getCapabilities?.().tunnel === false) return
    await loadPorts()
    // Bridge mappings are bound by the server itself (and pushed over the
    // device channel): the native layer must never try to bind them. They are
    // also excluded from the "is there anything to forward natively" decision.
    const enabledPorts = ports.value.filter(p => p.enabled && p.targetKind !== 'bridge')
    await pruneNativeForwards(native, enabledPorts)
    if (enabledPorts.length === 0) {
      await native.stopBackgroundService?.()
      return
    }

    for (const p of enabledPorts) {
      // Host predates reverse forwarding — nothing to bind natively, and that is
      // not a failure (the manual ssh -R command is shown instead). A missing
      // FORWARD method is a failure and is reported by addNativeForward.
      if (isReversePort(p) && !native.addReverseForwardedPort) continue
      // Sequential: the native layer shares one SSH tunnel, and concurrent
      // connects used to cancel each other (each add cancelled the in-flight
      // one), leaving every mapping dead. Awaiting keeps them strictly ordered.
      // Route through the shared helper so a reconciliation that lands on a
      // different free port re-keys the server exactly like a fresh add does.
      await addNativeForward(p.localPort, p.port, p.host || '', p.direction)
    }
    // Re-probe now that the forwards have been (re)established, so the dots
    // reflect reality instead of the pre-sync state.
    await refreshLocalReachability()
    // Enabled ports exist (we returned early otherwise), so run a health check:
    // if the tunnel is down it arms the 5s poll, which asks the native layer to
    // reconnect. Secondary to the shell's own monitor, but it keeps recovery
    // working even if that monitor is not armed.
    await checkTunnelHealth()
  }
  /**
   * Fetch SSH tunnel connection info from server.
   *
   * Uses the authenticated endpoint: the public `/api/ssh/info` now returns only
   * {enabled, port} for the Android pre-login port probe. The web UI needs the
   * command, fingerprint and connection stats, so it must use the full one.
   */
  async function loadSSHInfo() {
    try {
      const data = await apiGet<SSHInfo>('/api/ssh/info/full')
      sshInfo.value = data
      // Even a null/undefined body means the endpoint answered: the shape is
      // known now, so the gate may read it.
    } catch {
      sshInfo.value = null
    } finally {
      sshInfoResolved.value = true
    }
  }

  /**
   * Whether the configured transport can carry traffic over h2, i.e. the tunnel
   * does NOT depend on the SSH listener.
   *
   * The server only stores 'h2' or 'ssh'; the retired 'both' is still treated
   * as h2 because that was its meaning ("h2 is available"). Anything else —
   * including a missing value before `/api/config` resolves, and a value from a
   * newer build this client cannot interpret — is treated as ssh-only: assuming
   * h2 would probe a transport the operator never enabled. The gate is an OR
   * with SSH, so a conservative false only skips the check when SSH is off too.
   */
  function tunnelTransportAllowsH2(): boolean {
    let raw: unknown
    try {
      raw = getServerValue('port_forward.transport')
    } catch {
      return false
    }
    return raw === 'h2' || raw === 'both'
  }

  /**
   * Refresh `activeTransport` from the server's configured transport.
   *
   * The transport is a SERVER setting (`port_forward.transport`) that the
   * clients follow, so this row reports the server's value. It used to read the
   * host's own preference first — that is precisely what the server-side switch
   * replaced: two sources could disagree (Android keeps a live h2 stream for
   * background WebSocket work, so a client configured for SSH was told
   * `隧道未连接（HTTP/2）`), and a client could keep dialing a wire the operator
   * had turned off.
   */
  async function refreshActiveTransport(): Promise<void> {
    activeTransport.value = tunnelTransportAllowsH2() ? 'h2' : 'ssh'
  }

  /**
   * Verify that the tunnel can come up with the CONFIGURED transport, without
   * leaving anything behind.
   *
   * There is no way to open a session "for its own sake": both hosts establish
   * the tunnel as part of binding a forward, and with zero mappings the native
   * service stays stopped on purpose. So the probe creates a TEMPORARY mapping
   * to a target that certainly listens on the server (the SSH tunnel port —
   * pinned on and inside `allowed_ports`), waits for its local listener, then
   * removes it. The server never learns about it (this is native-only; the
   * registry is not touched), so it cannot leak into the port list.
   *
   * The verdict is the tunnel's, not the target service's: the local listener
   * only exists once the session is up, which is exactly what is being tested.
   */
  async function probeTunnelLink(): Promise<TunnelProbeVerdict> {
    if (!isAppMode.value) return 'unsupported'
    const native = getNative()
    if (!native?.addForwardedPort || !native.removeForwardedPort || !native.testPortReachable) {
      return 'unsupported'
    }

    if (!sshInfo.value) await loadSSHInfo()
    const sshPort = sshInfo.value?.port ?? 0
    const targetPort = sshPort > 0
      ? sshPort
      : Number(location.port) || (location.protocol === 'https:' ? 443 : 80)

    // A random high port: nothing else on this device should hold it, and both
    // hosts rebind to a free one when it is taken (the actual port comes back
    // through the result event / the bind result below).
    const requested = 40000 + Math.floor(Math.random() * 20000)
    const state: { verdict: '' | 'ok' | 'failed' } = { verdict: '' }
    let actual = requested

    const onResult = (e: Event) => {
      const detail = (e as CustomEvent).detail as
        { localPort?: number; success?: boolean; requestedLocalPort?: number } | null
      // Only this probe's mapping: the event is global and a stale one for
      // another port would otherwise decide the verdict.
      if (!detail || detail.requestedLocalPort !== requested) return
      if (typeof detail.localPort === 'number' && detail.localPort > 0) actual = detail.localPort
      state.verdict = detail.success ? 'ok' : 'failed'
    }

    probingTunnel.value = true
    window.addEventListener('clawbench-port-forward-result', onResult as EventListener)
    try {
      const added = await native.addForwardedPort(requested, targetPort, '')
      // Electron answers with the bind verdict; Android is a void
      // @JavascriptInterface call and answers through the event above.
      if (added && typeof added === 'object') {
        if (added.ok === false) return 'failed'
        if (added.ok && added.port > 0) actual = added.port
      } else if (added === false) {
        return 'failed'
      }

      const deadline = Date.now() + PENDING_BIND_TIMEOUT_MS
      while (Date.now() < deadline) {
        if (state.verdict === 'ok') break
        if (state.verdict === 'failed') return 'failed'
        if (await native.testPortReachable(actual)) {
          state.verdict = 'ok'
          break
        }
        await new Promise(resolve => setTimeout(resolve, 400))
      }
      return state.verdict === 'ok' ? 'ok' : 'failed'
    } catch (err) {
      appLog.w(TAG, 'tunnel link probe failed', err)
      return 'failed'
    } finally {
      window.removeEventListener('clawbench-port-forward-result', onResult as EventListener)
      try {
        await native.removeForwardedPort(actual)
      } catch {
        // Best effort: the service stops itself once it has no mappings, so a
        // failed removal cannot leave a live listener behind for long.
      }
      probingTunnel.value = false
      // The probe may have come up on the newly configured wire — refresh the
      // label before the caller renders the verdict.
      await refreshActiveTransport()
    }
  }

  /**
   * Parenthesized transport annotation for status copy, or `''` when no single
   * wire is known.
   *
   * Only a concrete `'ssh'` / `'h2'` yields a label; `''` (unknown) stays empty
   * so the caller renders the neutral wording rather than guessing. The bracket
   * style lives in the `proxy.transportAnnotation` message so zh gets full-width
   * brackets and en half-width ones without a locale branch here.
   */
  function transportAnnotation(): string {
    const key = transportLabelKey(activeTransport.value)
    return key ? gt('proxy.transportAnnotation', { transport: gt(key) }) : ''
  }

  /**
   * Reactive view of `tunnelTransportAllowsH2()` for the UI.
   *
   * Reads through `getServerValue`, whose `serverConfig` ref is a real
   * dependency, so this recomputes when `/api/config` resolves — the same
   * reason the health gate can call the raw function synchronously inside an
   * async check. Used by the panel's "port forwarding unavailable" banner:
   * an h2-capable install forwards ports even with no SSH listener, so the
   * banner must not key off SSH alone.
   */
  const transportAllowsH2 = computed(() => tunnelTransportAllowsH2())

  /**
   * Check SSH tunnel health and determine status.
   *
   * `silent` suppresses the port list's loading state. Callers that recompute
   * the verdict after a mutation pass it: the list is already on screen, and
   * flashing "loading" over it on every add/disable is a visible regression.
   * The initial check and the manual retry keep the spinner (the user asked for
   * it, and the list is not yet trustworthy).
   */
  async function checkTunnelHealth(silent = false) {
    tunnelChecking.value = true
    // Keep the previous verdict during a silent recompute. The reset exists so
    // a stale verdict is not shown while a user-requested check runs, but a
    // post-mutation recompute would then blink the Android tip off and back on
    // (and flip the settings dot through 'checking') on every add/disable.
    if (!silent) {
      tunnelStatus.value = 'unknown'
    }
    tunnelMessage.value = ''
    tunnelError.value = ''
    tunnelErrorType.value = ''

    await Promise.all([loadPorts(silent), loadSSHInfo(), refreshActiveTransport()])

    const info = sshInfo.value
    // SSH not configured does NOT mean the tunnel is unavailable: an h2-only
    // install carries the same forwards over the main HTTP server without any
    // SSH listener. Skip only when neither wire can be used — otherwise the
    // whole health check (and with it the status banner and 5s recovery poll)
    // would be silently skipped on h2 installs.
    if (!info?.enabled && !tunnelTransportAllowsH2()) {
      tunnelChecking.value = false
      return
    }

    // In app mode: prefer native SSH tunnel status
    if (isAppMode.value) {
      const nativeConnected = await getNativeTunnelStatus()
      if (nativeConnected === true) {
        // Native says connected — trust it regardless of server-side connCount
        const hasPorts = ports.value.length > 0
        const status = tunnelStatusFromPorts(hasPorts)
        if (status === 'degraded') {
          tunnelStatus.value = 'degraded'
          tunnelMessage.value = gt('portForward.tunnelDegraded', { transport: transportAnnotation() })
          tunnelChecking.value = false
          startTunnelPoll()
          return
        }
        tunnelStatus.value = 'ok'
        tunnelChecking.value = false
        stopTunnelPoll()
        return
      } else if (nativeConnected === false) {
        // Query native layer for specific error details
        tunnelError.value = await getNativeTunnelError()
        tunnelErrorType.value = await getNativeTunnelErrorType()
        tunnelStatus.value = 'disconnected'
        tunnelMessage.value = gt('portForward.tunnelDisconnected', { transport: transportAnnotation() })
        tunnelChecking.value = false
        startTunnelPoll()
        return
      }
    }

    // Native status unavailable — fall back to server-side connection stats.
    // `info` can be null here (the SSH info fetch failed) while h2 still lets
    // the check proceed: those stats are SSH-only, so their absence is the
    // same as "no stats" below, not a reason to skip the h2 path above.
    const stats = info?.connectionStats
    if (!stats) {
      tunnelChecking.value = false
      return
    }

    if (!stats.connected) {
      // Server says disconnected, but check if any ports are actually active
      // (health check passes = tunnel is working despite connCount=0)
      if (hasActivePorts()) {
        tunnelStatus.value = 'ok'
        tunnelChecking.value = false
        stopTunnelPoll()
        return
      }
      tunnelStatus.value = 'disconnected'
      tunnelMessage.value = gt('portForward.tunnelDisconnected', { transport: transportAnnotation() })
      tunnelChecking.value = false
      startTunnelPoll()
      return
    }

    // SSH is connected — check if any ports have active backends
    const hasPorts = ports.value.length > 0
    if (tunnelStatusFromPorts(hasPorts) === 'degraded') {
      tunnelStatus.value = 'degraded'
      tunnelMessage.value = gt('portForward.tunnelDegraded', { transport: transportAnnotation() })
      tunnelChecking.value = false
      startTunnelPoll()
      return
    }

    tunnelStatus.value = 'ok'
    tunnelChecking.value = false
    stopTunnelPoll()
  }

  /**
   * User-triggered refresh for the port-forward panel: one round that reloads
   * the port list AND recomputes the tunnel verdict.
   *
   * Delegates to `checkTunnelHealth(true)` rather than calling `loadPorts`
   * directly: the health check always loads the ports (before its SSH/h2 gate)
   * and additionally refreshes the transport row, so a plain `loadPorts` would
   * leave the verdict and the transport stale. `silent` keeps the previous
   * verdict and the existing rows on screen instead of flashing a spinner.
   *
   * Guarded so a double-tap (or a refresh racing the 5s recovery poll) cannot
   * stack rounds — the button's `loading` state is driven by `refreshing`.
   *
   * `forceDetect` re-probes every target's service instead of reusing the
   * cached answer; only the refresh button asks for it (opening the panel
   * reuses the cache).
   */
  async function refreshPortForward(forceDetect = false) {
    if (refreshing.value) return
    refreshing.value = true
    try {
      // Probe in parallel with the round (the list load must start right away)
      // and paint the answer onto the rows afterwards, so a mapping the user
      // just added gets its badge in the same refresh.
      const [services] = await Promise.all([detectMappingServices(forceDetect), checkTunnelHealth(true)])
      if (services && Object.keys(services).length > 0) {
        ports.value = ports.value.map(p => {
          const kind = services[String(p.localPort)]
          return kind !== undefined && kind !== p.detectedProtocol
            ? { ...p, detectedProtocol: kind }
            : p
        })
      }
    } finally {
      refreshing.value = false
    }
  }

  /**
   * Query Android native layer for SSH tunnel connection status.
   * Returns true (connected), false (disconnected), or null (unavailable/not app mode).
   */
  async function getNativeTunnelStatus(): Promise<boolean | null> {
    if (!isAppMode.value) return null
    const native = getNative()
    if (!native || typeof native.isTunnelConnected !== 'function') return null
    try {
      const result = await native.isTunnelConnected()
      return typeof result === 'boolean' ? result : null
    } catch {
      return null
    }
  }

  /**
   * Query Android native layer for the last SSH tunnel error.
   * Returns the error message string, or empty string if no error.
   */
  async function getNativeTunnelError(): Promise<string> {
    if (!isAppMode.value) return ''
    const native = getNative()
    if (!native || typeof native.getTunnelError !== 'function') return ''
    try {
      const result = await native.getTunnelError()
      return typeof result === 'string' ? result : ''
    } catch {
      return ''
    }
  }

  /**
   * Query Android native layer for the last SSH tunnel error type.
   * Returns one of: 'auth', 'network', 'hostkey', 'unknown', or ''.
   */
  async function getNativeTunnelErrorType(): Promise<TunnelErrorType> {
    if (!isAppMode.value) return ''
    const native = getNative()
    if (!native || typeof native.getTunnelErrorType !== 'function') return ''
    try {
      const result = await native.getTunnelErrorType()
      if (typeof result === 'string' && ['auth', 'network', 'hostkey', 'unknown', ''].includes(result)) {
        return result as TunnelErrorType
      }
      return ''
    } catch {
      return ''
    }
  }

  /**
   * One poll round: read the tunnel's health and, if it is down while ports are
   * still wanted, ask the native side to reconnect.
   *
   * Returns `ok` when the tunnel is healthy again (the caller then stops
   * polling), `degraded` when the tunnel is up but no enabled port is
   * answering, and `down` when the tunnel itself is not usable.
   *
   * The distinction matters for the retry cadence: `degraded` means the wire is
   * fine and only the target service is not up yet, which resolves in seconds —
   * backing off there would delay recovery to 60s for no reason. Only `down`
   * backs off.
   *
   * MUST NOT be run concurrently with itself — the reconnect call alone can take
   * 15–25s.
   */
  async function runTunnelPollRound(): Promise<'ok' | 'degraded' | 'down'> {
    // Check native status first (fast, no network)
    const nativeConnected = await getNativeTunnelStatus()
    if (nativeConnected === true) {
      await loadPorts()
      const hasPorts = ports.value.length > 0
      if (tunnelStatusFromPorts(hasPorts) === 'ok') {
        tunnelStatus.value = 'ok'
        tunnelMessage.value = ''
        return 'ok'
      }
      tunnelStatus.value = 'degraded'
      tunnelMessage.value = gt('portForward.tunnelDegraded', { transport: transportAnnotation() })
      return 'degraded'
    }

    // Native reports the tunnel down while ports are still wanted: ask it to
    // reconnect. The desktop shell self-heals via its own monitor, but doing
    // it here too means recovery does not depend on that monitor being armed.
    // Only for an explicit `false` — `null` means "no native status", where a
    // reconnect call would be meaningless.
    if (nativeConnected === false && ports.value.some(p => p.enabled && !isBridgePort(p))) {
      // Single attempt per round: the next round is scheduled only after this
      // one settles, so a slow connect cannot stack calls on the native queue.
      await nativeReconnectTunnel()
      await loadPorts()
      return 'down'
    }

    // Fall back to server-side check
    await loadSSHInfo()
    const info = sshInfo.value
    const stats = info?.connectionStats
    if (stats?.connected) {
      // Re-check full health (ports + ssh)
      await loadPorts()
      const hasPorts = ports.value.length > 0
      if (tunnelStatusFromPorts(hasPorts) === 'ok') {
        tunnelStatus.value = 'ok'
        tunnelMessage.value = ''
        return 'ok'
      }
      tunnelStatus.value = 'degraded'
      tunnelMessage.value = gt('portForward.tunnelDegraded', { transport: transportAnnotation() })
      return 'degraded'
    }

    // Server says disconnected — still check if ports are actually active
    await loadPorts()
    if (hasActivePorts()) {
      tunnelStatus.value = 'ok'
      tunnelMessage.value = ''
      return 'ok'
    }
    return 'down'
  }

  /** Delay before the next round, backing off while the tunnel stays down. */
  function tunnelPollDelayMs(): number {
    const idx = Math.min(tunnelPollFailures, TUNNEL_POLL_DELAYS_MS.length - 1)
    return TUNNEL_POLL_DELAYS_MS[idx]
  }

  /**
   * Arm the next round. Never leaves two timers armed: any existing one is
   * cancelled first, and the round only re-arms if its generation is still the
   * live one.
   */
  function scheduleTunnelPollRound() {
    if (!tunnelPollActive) return
    const generation = tunnelPollGeneration
    if (tunnelPollTimer) clearTimeout(tunnelPollTimer)
    tunnelPollTimer = setTimeout(async () => {
      tunnelPollTimer = null
      // A stop→start straddling this await makes `tunnelPollActive` true again,
      // so the flag alone cannot tell "my chain is still live" from "someone
      // replaced it". Without the generation check this round would arm a
      // second chain alongside the new one.
      if (!tunnelPollActive || generation !== tunnelPollGeneration) return
      let outcome: 'ok' | 'degraded' | 'down' = 'down'
      let threw = false
      try {
        outcome = await runTunnelPollRound()
      } catch (e) {
        threw = true
        appLog.w(TAG, `tunnel poll round failed (consecutive failures: ${tunnelPollFailures + 1})`, e)
      }
      if (!tunnelPollActive || generation !== tunnelPollGeneration) return
      if (outcome === 'ok') {
        stopTunnelPoll()
        return
      }
      // Only a genuinely down tunnel backs off. `degraded` keeps the base
      // cadence so a target service that is still booting flips to ok within
      // seconds, and a thrown round is a transport/API blip rather than a
      // tunnel failure (counting it would back a flaky-but-healthy link off to
      // 60s).
      tunnelPollFailures = outcome === 'down' && !threw ? tunnelPollFailures + 1 : 0
      scheduleTunnelPollRound()
    }, tunnelPollDelayMs())
  }

  /**
   * Start polling tunnel health while it is unhealthy.
   *
   * Self-scheduling (not setInterval): the next round is armed only after the
   * previous one settled, and the delay steps 5s → 15s → 30s → 60s. A fixed 5s
   * interval with a 15–25s reconnect inside each round queued work faster than
   * it drained, which on Android starved the single-threaded executor and held
   * the service lock almost continuously (main thread → ANR).
   */
  function startTunnelPoll() {
    if (tunnelPollActive) return
    tunnelPollActive = true
    tunnelPollFailures = 0
    tunnelPollGeneration++
    scheduleTunnelPollRound()
  }

  /** Stop the tunnel health polling */
  function stopTunnelPoll() {
    tunnelPollActive = false
    tunnelPollFailures = 0
    tunnelPollGeneration++
    if (tunnelPollTimer) {
      clearTimeout(tunnelPollTimer)
      tunnelPollTimer = null
    }
  }

  /** Internal helper: actually open the port in sandbox or external browser */
  function doOpen(native: ClawBenchNative | undefined, localPort: number, protocol?: string, hostArg?: string, path?: string) {
    if (native?.openInSandbox) {
      Promise.resolve(native.openInSandbox(localPort, protocol === 'https' ? 'https' : 'http', hostArg || '', path || '')).catch(() => {})
    } else if (native?.openInBrowser) {
      Promise.resolve(native.openInBrowser(localPort, protocol === 'https' ? 'https' : 'http', hostArg || '', path || '')).catch(() => {})
    }
  }

  /** Open a forwarded port — in app mode opens sandbox browser, otherwise window.open.
   *  ALWAYS opens WebView immediately in app mode. BrowserActivity's tunnel-wait
   *  mechanism (30s polling at 500ms intervals) handles waiting for the SSH tunnel
   *  to become ready before loading the page.
   *  Used by localhost URL click handler where the user expects immediate WebView. */
  function openPort(localPort: number, protocol?: string, host?: string, path?: string) {
    if (isAppMode.value) {
      const native = getNative()
      doOpen(native, localPort, protocol, host || '', path)
    } else {
      window.open(buildPortUrl(localPort, protocol, path), '_blank')
    }
  }

  /** Open a forwarded port with reachability check and tunnel reconnect.
   *  Used by the port forwarding panel where the user expects feedback about
   *  whether the port is actually reachable before opening the WebView.
   *
   *  Flow:
   *  1. If port is reachable → open immediately
   *  2. If port is in connecting state → open directly (WebView will wait)
   *  3. If port is unreachable → attempt tunnel reconnect, then open or show error
   */
  async function openPortWithCheck(localPort: number, protocol?: string, host?: string, path?: string) {
    if (!isAppMode.value) {
      window.open(buildPortUrl(localPort, protocol, path), '_blank')
      return
    }

    const native = getNative()
    const hostArg = host || ''

    if (native?.testPortReachable) {
      // Port is in connecting state — open directly, BrowserActivity will wait
      if (connectingPorts.value.has(localPort)) {
        doOpen(native, localPort, protocol, hostArg, path)
        return
      }

      // Port is reachable — open immediately
      if (await native.testPortReachable(localPort)) {
        doOpen(native, localPort, protocol, hostArg, path)
        return
      }

      // Port unreachable — attempt tunnel reconnect
      const reconnected = await nativeReconnectTunnel()
      const toast = useToast()
      if (reconnected && (await native.testPortReachable(localPort))) {
        toast.show(gt('portForward.tunnelReconnected', { transport: transportAnnotation() }), { icon: 'link', type: 'success' })
        doOpen(native, localPort, protocol, hostArg, path)
        return
      }

      toast.show(gt('portForward.portUnreachable'), { icon: 'blocked', type: 'error' })
      return
    }

    // No testPortReachable (old APK) — open directly
    doOpen(native, localPort, protocol, hostArg, path)
  }

  /** Reconnect a specific forwarded port: test reachability, reconnect tunnel if needed.
   *  Used by the per-port reconnect button in the port forwarding panel.
   *  The caller tracks which ports are reconnecting and shows a spinning icon.
   *  Shows toast on success or failure.
   *  Uses reconnectTunnelAsync (non-blocking) to avoid ANR on Android. */
  async function reconnectPort(localPort: number) {
    const native = getNative()
    const toast = useToast()

    // Yield to let Vue render the spinning button before any bridge calls
    await new Promise(r => setTimeout(r, 50))

    if (isAppMode.value && native?.testPortReachable) {
      // Step 1: Test if the port is already reachable
      const reachable = await native.testPortReachable(localPort)
      if (reachable) {
        toast.show(gt('portForward.tunnelReconnected', { transport: transportAnnotation() }), { icon: 'link', type: 'success' })
        await loadPorts(true)
        return
      }

      // Step 2: Port unreachable — reconnect tunnel (non-blocking)
      const reconnected = await nativeReconnectTunnel()

      if (reconnected) {
        const reachableAfter = await native.testPortReachable(localPort)
        if (reachableAfter) {
          toast.show(gt('portForward.tunnelReconnected', { transport: transportAnnotation() }), { icon: 'link', type: 'success' })
        } else {
          toast.show(gt('portForward.portUnreachable'), { icon: 'blocked', type: 'error' })
        }
      } else {
        toast.show(gt('portForward.portUnreachable'), { icon: 'blocked', type: 'error' })
      }
    }

    // Refresh port list — spinning button stops when caller sees this resolve
    await loadPorts(true)
  }

  /**
   * Copy a reverse mapping's server-side address to the clipboard.
   *
   * Reverse mappings bind the server's loopback, so there is no browser to open
   * on this device — the useful action is handing the user the address to use in
   * a shell on the server host.
   */
  /** Open a forwarded port in external/system browser */
  function openInExternalBrowser(localPort: number, protocol?: string, host?: string) {
    if (isAppMode.value) {
      const native = getNative()
      if (native?.openInBrowser) {
        Promise.resolve(native.openInBrowser(localPort, protocol === 'https' ? 'https' : 'http', host || '', '')).catch(() => {})
      }
    } else {
      window.open(buildPortUrl(localPort, protocol), '_blank')
    }
  }

  async function ensureLocalListener(localPort: number): Promise<boolean> {
    if (!isAppMode.value) return false
    const native = getNative()
    if (!native) return false
    if (typeof native.testPortReachable === 'function') {
      try {
        if ((await native.testPortReachable(localPort)) === true) return true
      } catch {
        // 探测失败就继续往下建：建不起来时浏览器会报出真实原因。
      }
    }
    let mapping = ports.value.find(p => p.localPort === localPort && !isReversePort(p) && !isBridgePort(p))
    if (!mapping) {
      // 刚登记的映射可能还没进本地的列表（registerPort 里的 loadPorts 是
      // fire-and-forget 的）：拉一次再看，否则新建路径上这里会永远返回 false。
      try {
        await loadPorts(true)
      } catch {
        // 列表拉不到就按「没找到」处理，让调用方原样打开。
      }
      mapping = ports.value.find(p => p.localPort === localPort && !isReversePort(p) && !isBridgePort(p))
    }
    if (!mapping) return false
    const bound = await addNativeForward(mapping.localPort, mapping.port, mapping.host || '', mapping.direction)
    return bound !== null
  }

  /**
   * Ensure a port is registered for forwarding, registering it if needed.
   * Returns the localPort that was assigned (may differ from target port).
   * Idempotent: if already registered with the same (port, host), returns existing localPort.
   * If the existing port is currently disabled, it is re-enabled so the caller
   * (e.g. the localhost URL click handler) can actually open it.
   * Used by localhost URL click handler and the browser's loopback banner.
   * `_protocol` (the scheme in the URL) is only for building the address — the
   * mapping's protocol is the target kind, which is always `tcp` here.
   *
   * A mapping registered here is AUTO: the user clicked a link, not "add this
   * port for good", so it is reclaimed after 30 minutes idle. If they later add
   * the same port from the panel, the server promotes the entry to manual.
   */
  async function ensurePortRegistered(port: number, _protocol?: string, host?: string): Promise<number> {
    // Only forward mappings can satisfy a localhost URL click: a reverse entry
    // with a matching client-side port exposes it on the SERVER, not here.
    const existing = ports.value.find(p => p.port === port && p.host === (host || '') && !isReversePort(p) && !isBridgePort(p))
    if (existing) {
      if (!existing.enabled) {
        await setPortEnabled(existing.localPort, true)
      }
      return existing.localPort
    }
    // protocol 现在只表示目标类型（tcp / serial）；地址里写的 http / https 只用于拼地址。
    return registerPort(port, '', 'tcp', host, 'forward', { source: 'auto' })
  }

  return {
    ports,
    detectedPorts,
    loading,
    refreshing,
    isAppMode,
    sshInfo,
    sshInfoResolved,
    tunnelStatus,
    tunnelMessage,
    tunnelChecking,
    tunnelError,
    tunnelErrorType,
    activeTransport,
    probingTunnel,
    transportAllowsH2,
    connectingPorts,
    localReachable,
    scanDrawerOpen,
    hasScanned,
    scanning,
    scanError,
    lanInterfaces,
    lanSubnet,
    lanDevices,
    lanScanning,
    lanHasScanned,
    lanScanError,
    lanScanTruncated,
    lanScanSupported,
    loadLanInterfaces,
    setLanSubnet,
    scanLan,
    loadPorts,
    registerPort,
    updatePort,
    unregisterPort,
    unregisterAllPorts,
    setPortEnabled,
    detectPorts,
    openScanDrawer,
    closeScanDrawer,
    rescanPorts,
    syncToNative,
    loadSSHInfo,
    checkTunnelHealth,
    probeTunnelLink,
    refreshPortForward,
    detectMappingServices,
    refreshActiveTransport,
    transportAnnotation,
    openPort,
    openPortWithCheck,
    openInExternalBrowser,
    reconnectPort,
    ensurePortRegistered,
    ensureLocalListener,
  }
}
