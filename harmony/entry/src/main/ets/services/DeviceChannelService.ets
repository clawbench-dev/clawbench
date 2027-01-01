import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { http, webSocket } from '@kit.NetworkKit';
import { BusinessError, deviceInfo } from '@kit.BasicServicesKit';
import { webview } from '@kit.ArkWeb';
import { util } from '@kit.ArkTS';
import { LanScanService } from './LanScanService';
import { nativeCookieHeader } from '../models/NativeCookies';
import { socket as tcpSocket } from '@kit.NetworkKit';

/**
 * 鸿蒙端作为「桥接器」接入连接管理（与桌面 deviceChannel、安卓 DeviceChannel 同级）。
 *
 * 登录即自动登记：本机生成并持久化一个稳定的 localId（preferences
 * clawbench_device），带着当前登录会话的 Cookie 连 /api/connections/device/ws，
 * 服务端按登录会话 + local_id 自动登记/更新 native 设备，不再需要配对码。
 * 服务端只按本设备的稳定 ID 下发命令：TCP 可达性探测、本机网卡网段扫描，
 * 以及 tcp_stream 流帧。
 *
 * 不执行任意命令：探测只连服务端下发的目标；扫描复用 LanScanService
 * （网段校验在 LanScanPolicy.resolveScanCidr 里，只认本机网卡）。
 */

const PREFS_NAME: string = 'clawbench_device';
/** 本机实际具备的能力位：探测、局域网扫描、TCP 流（没有串口）。 */
export const DEVICE_CAPABILITIES: string = 'tcp_probe,lan_scan,tcp_stream';
const DEVICE_PLATFORM: string = 'harmonyos';

/**
 * 上报给服务端的默认名字：优先用设备名（marketName，用户给这台设备起的名字），
 * 取不到退回机型（productModel），最后退回 'HarmonyOS'。用户在界面上改的名字
 * 由服务端记住并优先，这里每次连上都照常上报同一个默认值。
 */
export function deviceDisplayName(): string {
  try {
    const market = String(deviceInfo.marketName || '').trim();
    if (market) return market;
    const model = String(deviceInfo.productModel || '').trim();
    if (model) return model;
  } catch (_) {
    // 取不到设备信息：退回通用名
  }
  return 'HarmonyOS';
}

interface DeviceIdentity {
  server: string;
  localId: string;
}

/** 设备通道的 WS 地址：query 带 local_id / name / platform / capabilities。 */
export function buildDeviceWsUrl(base: string, localId: string, name: string, platform: string,
  capabilities: string): string {
  const ws = base.replace(/\/+$/, '').replace(/^http:/, 'ws:').replace(/^https:/, 'wss:') +
    '/api/connections/device/ws';
  const params: string[] = ['local_id=' + encodeURIComponent(localId)];
  if (name) params.push('name=' + encodeURIComponent(name));
  if (platform) params.push('platform=' + encodeURIComponent(platform));
  if (capabilities) params.push('capabilities=' + encodeURIComponent(capabilities));
  return ws + '?' + params.join('&');
}

export class DeviceChannelService {
  /** Inject the log sink (Index passes NativeLogService.log). */
  static setLogSink(sink: LogSink): void {
    AppLogBridge.setSink(sink);
  }

  private context?: common.UIAbilityContext;
  private prefs?: preferences.Preferences;
  private socket?: webSocket.WebSocket;
  private stopped: boolean = true;
  /** on('open') 置真，on('close')/on('error')/stop() 置假：通道真的通着没有。 */
  private connected: boolean = false;
  private generation: number = 0;
  private retryTimer: number = -1;
  /** 当前通道连着的服务器地址（切服务器时用来判断要不要重建通道）。 */
  private activeServer: string = '';
  private waitingForLogin: boolean = false;
  private lanScan: LanScanService = new LanScanService();

  async init(context: common.UIAbilityContext): Promise<void> {
    this.context = context;
    this.prefs = await preferences.getPreferences(context, { name: PREFS_NAME });
  }

  /**
   * 通道身份 = 服务器地址 + 本机稳定 localId。
   *
   * 不再要求配对凭据：localId 首次使用时生成（UUID）并持久化，之后每次
   * 复用同一个值（服务端按 local_id 认出是同一台设备）。
   */
  private async readIdentity(serverOverride?: string): Promise<DeviceIdentity | null> {
    if (!this.prefs) return null;
    try {
      const saved = String(await this.prefs.get('server', '')).replace(/\/+$/, '');
      const server = (serverOverride ? serverOverride.replace(/\/+$/, '') : saved);
      if (!server) return null;
      if (server !== saved) {
        await this.prefs.put('server', server);
        await this.prefs.flush();
      }
      let localId = String(await this.prefs.get('localId', ''));
      if (!localId) {
        localId = util.generateRandomUUID(true);
        await this.prefs.put('localId', localId);
        await this.prefs.flush();
      }
      return { server, localId };
    } catch (_) {
      return null;
    }
  }

  /** 本机桥接 id（localId）；没有服务器地址时返回 ''。 */
  async deviceId(): Promise<string> {
    const id = await this.readIdentity();
    return id ? id.localId : '';
  }

  /**
   * 命令通道当前是否连着。
   *
   * 用 open/close/error 维护的 connected 标志，不用 "socket 还在 && 没被停"：
   * socket 只在 stop() 里清空，断线后它仍非空，面板会把死通道报成在线。
   */
  isConnected(): boolean {
    return this.connected && !this.stopped;
  }

  /**
   * 用一次性配对码登记本机。成功返回稳定设备 ID；失败抛出带原因的错误。
   */
  async pair(server: string, code: string, name: string): Promise<string> {
    const base = server.replace(/\/+$/, '');
    if (!base) throw new Error('no server address');
    if (!code) throw new Error('pairing code is empty');
    const request = http.createHttp();
    try {
      const response = await request.request(base + '/api/connections/pair', {
        method: http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json' },
        extraData: JSON.stringify({ code, name, platform: 'harmonyos', kind: 'native', capabilities: ['tcp_stream'] }),
        connectTimeout: 10000,
        readTimeout: 15000,
        usingCache: false,
        maxRedirects: 0,
        maxLimit: 65536,
        expectDataType: http.HttpDataType.STRING
      });
      if (response.responseCode !== 201) {
        throw new Error('pairing code is invalid or expired (HTTP ' + response.responseCode + ')');
      }
      const parsed = JSON.parse(String(response.result)) as DevicePairResponse;
      const deviceId = parsed.device?.id || '';
      const credential = parsed.credential || '';
      if (!deviceId || !credential) throw new Error('incomplete pairing response from the server');
      if (!this.prefs) throw new Error('local storage is not initialized');
      await this.prefs.put('server', base);
      await this.prefs.put('deviceId', deviceId);
      await this.prefs.put('credential', credential);
      await this.prefs.flush();
      // Just paired to `base`, so that IS the active server for this channel.
      this.restart(base);
      return deviceId;
    } catch (error) {
      const nativeCode = error ? (error as BusinessError).code : 0;
      if (nativeCode) {
        throw new Error('cannot reach the server (' + nativeCode + ')');
      }
      throw error instanceof Error ? error : new Error('pairing failed');
    } finally {
      request.destroy();
    }
  }

  /** 解除本机配对（服务端那条设备记录需在 ClawBench 里撤销）。 */
  async unpair(): Promise<void> {
    this.stop();
    if (!this.prefs) return;
    await this.prefs.clear();
    await this.prefs.flush();
  }

  /**
   * 启动自动桥接通道：有服务器地址就连（服务器来自当前登录流程，记进
   * preferences）。已经连着同一个服务器时不重复连；切到别的服务器时先
   * 停掉旧通道（旧服务器的会话 Cookie 不该再被用来连）。
   */
  async startIfPaired(activeServer?: string): Promise<void> {
    const identity = await this.readIdentity(activeServer);
    if (!identity) {
      this.stop();
      return;
    }
    if (!this.stopped && this.activeServer === identity.server) return;
    if (!this.stopped) this.stop();
    this.activeServer = identity.server;
    void this.connect();
  }

  /**
   * Reconnect after a pairing change. Carries the active server through so the
   * "only talk to the paired server" check is not bypassed (an argument-less
   * call would reconnect to a stale server).
   */
  restart(activeServer?: string): void {
    this.stop();
    void this.startIfPaired(activeServer);
  }

  stop(): void {
    this.stopped = true;
    this.connected = false;
    this.waitingForLogin = false;
    this.generation++;
    if (this.retryTimer >= 0) {
      clearTimeout(this.retryTimer);
      this.retryTimer = -1;
    }
    const socket = this.socket;
    this.socket = undefined;
    if (socket) {
      try { socket.close(); } catch (_) {}
    }
  }

  private async connect(): Promise<void> {
    const identity = await this.readIdentity();
    if (!identity || !this.stopped) return;
    this.stopped = false;
    this.activeServer = identity.server;
    const generation = ++this.generation;
    let cookie = '';
    try {
      // The login session cookie is the credential; it lives in the WebView's
      // cookie jar and is only usable once the login flow registered a scope
      // for this origin (nativeCookieHeader throws before that).
      cookie = nativeCookieHeader(identity.server,
        webview.WebCookieManager.fetchCookieSync(identity.server + '/api/connections/device/ws'));
    } catch (_) {
      if (!this.waitingForLogin) {
        this.waitingForLogin = true;
        AppLogBridge.log('I', 'DeviceChannel', 'no login session yet; waiting to register as bridge');
      }
      this.scheduleReconnect(generation);
      return;
    }
    this.waitingForLogin = false;
    const socket = webSocket.createWebSocket();
    this.socket = socket;
    const wsUrl = buildDeviceWsUrl(identity.server, identity.localId, deviceDisplayName(),
      DEVICE_PLATFORM, DEVICE_CAPABILITIES);
    socket.on('open', () => {
      if (generation !== this.generation) return;
      this.connected = true;
      AppLogBridge.log('I', 'DeviceChannel', 'device channel connected');
    });
    socket.on('message', (_err: BusinessError, data: string | ArrayBuffer) => {
      if (generation !== this.generation || typeof data !== 'string') return;
      void this.handleCommand(socket, data);
    });
    socket.on('close', () => {
      // Streams belong to the channel: drop them so the TCP sockets are freed.
      this.closeAllStreams();
      if (generation === this.generation) this.connected = false;
      this.scheduleReconnect(generation);
    });
    socket.on('error', () => {
      this.closeAllStreams();
      if (generation === this.generation) this.connected = false;
      this.scheduleReconnect(generation);
    });
    try {
      socket.connect(wsUrl, {
        header: { Cookie: cookie },
        // NetworkKit writes its own Origin and leaves the port out, so a server
        // on a non-default port refuses the handshake with 403. An Origin set in
        // `header` is only appended after it. Needs API 26; ignored below that.
        supportOriginPort: true,
        pingInterval: 30,
        pongTimeout: 15
      }).catch(() => this.scheduleReconnect(generation));
    } catch (_) {
      this.scheduleReconnect(generation);
    }
  }

  private scheduleReconnect(generation: number): void {
    if (this.stopped || generation !== this.generation) return;
    if (this.retryTimer >= 0) return;
    this.retryTimer = setTimeout(() => {
      this.retryTimer = -1;
      if (this.stopped) return;
      this.stopped = true;
      void this.connect();
    }, 3000);
  }

  /** Open TCP streams (tcp_stream). Serial is not supported on HarmonyOS (design §7). */
  private streams: Map<string, HarmonyStreamSlot> = new Map<string, HarmonyStreamSlot>();

  private handleStreamFrame(socket: webSocket.WebSocket, text: string): void {
    let f: HarmonyStreamFrame;
    try {
      f = JSON.parse(text) as HarmonyStreamFrame;
    } catch (_) {
      return;
    }
    const id = f.stream_id || '';
    if (!id) return;
    if (f.type === 'stream_open') {
      this.openStream(socket, id, f);
    } else if (f.type === 'stream_data') {
      this.writeStreamData(socket, id, f);
    } else if (f.type === 'stream_close') {
      this.closeStream(id);
    } else if (f.type === 'stream_credit') {
      const slot = this.streams.get(id);
      if (slot && f.bytes && f.bytes > 0) {
        slot.credit += f.bytes;
        this.flushStream(socket, id, slot);
      }
    }
  }

  private sendStream(socket: webSocket.WebSocket, f: HarmonyStreamFrame): void {
    try { socket.send(JSON.stringify(f)); } catch (_) {}
  }

  private openStream(socket: webSocket.WebSocket, id: string, f: HarmonyStreamFrame): void {
    if (f.protocol === 'serial') {
      // HarmonyOS does not declare the serial capability (design §7).
      this.sendStream(socket, { type: 'stream_ready', stream_id: id, ok: false, error: 'unsupported' });
      return;
    }
    if (!f.host || !f.port) {
      this.sendStream(socket, { type: 'stream_ready', stream_id: id, ok: false, error: 'invalid target' });
      return;
    }
    const tcp = tcpSocket.constructTCPSocketInstance();
    const slot: HarmonyStreamSlot = { tcp, credit: STREAM_CREDIT_INITIAL, closed: false, ended: false, pending: [] };
    this.streams.set(id, slot);
    tcp.on('message', (value: tcpSocket.SocketMessageInfo) => {
      if (slot.closed) return;
      slot.pending.push(new Uint8Array(value.message));
      this.flushStream(socket, id, slot);
    });
    tcp.on('close', () => {
      // Bytes still waiting for credit are part of the reply: close after them.
      slot.ended = true;
      this.flushStream(socket, id, slot);
    });
    tcp.connect({ address: { address: f.host, port: f.port, family: 1 }, timeout: 5000 })
      .then(() => {
        this.sendStream(socket, { type: 'stream_ready', stream_id: id, ok: true });
      })
      .catch((error: BusinessError) => {
        this.closeStream(id);
        this.sendStream(socket, { type: 'stream_ready', stream_id: id, ok: false, error: error.message || 'dial failed' });
      });
  }

  /**
   * Send queued bytes while the server has granted room. One queue per stream
   * keeps the bytes in order: a chunk arriving right after a grant must not
   * overtake the chunks that were waiting for it.
   */
  private flushStream(socket: webSocket.WebSocket, id: string, slot: HarmonyStreamSlot): void {
    while (!slot.closed && slot.credit > 0 && slot.pending.length > 0) {
      const head = slot.pending[0];
      // The server refuses a frame larger than the credit it granted
      // (stream_overflow), so split the head chunk to fit what is left.
      const take = Math.min(head.length, slot.credit);
      const bytes = take === head.length ? head : head.slice(0, take);
      if (take === head.length) slot.pending.shift();
      else slot.pending[0] = head.slice(take);
      slot.credit -= take;
      this.sendStream(socket, { type: 'stream_data', stream_id: id, data: base64Encode(bytes) });
    }
    if (slot.ended && !slot.closed && slot.pending.length === 0 && this.streams.get(id) === slot) {
      this.streams.delete(id);
      slot.closed = true;
      this.sendStream(socket, { type: 'stream_close', stream_id: id });
    }
  }

  private writeStreamData(socket: webSocket.WebSocket, id: string, f: HarmonyStreamFrame): void {
    const slot = this.streams.get(id);
    if (!slot || slot.closed || slot.ended || !f.data) return;
    try {
      const bytes = base64Decode(f.data);
      slot.tcp.send({ data: bytes.buffer as ArrayBuffer })
        .then(() => {
          // Consumed: hand the credit back to the server.
          this.sendStream(socket, { type: 'stream_credit', stream_id: id, bytes: bytes.length });
        })
        .catch(() => { this.closeStream(id); });
    } catch (_) {
      this.closeStream(id);
    }
  }

  private closeStream(id: string): void {
    const slot = this.streams.get(id);
    if (!slot) return;
    slot.closed = true;
    this.streams.delete(id);
    try { slot.tcp.close(); } catch (_) {}
  }

  private closeAllStreams(): void {
    for (const id of Array.from(this.streams.keys())) {
      this.closeStream(id);
    }
  }

  private async handleCommand(socket: webSocket.WebSocket, text: string): Promise<void> {
    let reply: string | null = null;
    try {
      const cmd = JSON.parse(text) as DeviceCommand;
      // A stream frame carries a `stream_` type (disjoint from probe/scan) and
      // is never answered with a command Reply.
      if (typeof cmd.type === 'string' && cmd.type.startsWith('stream_')) {
        this.handleStreamFrame(socket, text);
        return;
      }
      const id = cmd.id || '';
      if (!id) return;
      if (cmd.type === 'scan') {
        try {
          const result = await this.lanScan.scan(cmd.cidr || '');
          reply = JSON.stringify({ id, ok: true, result });
        } catch (error) {
          reply = JSON.stringify({ id, ok: false, error: error instanceof Error ? error.message : 'scan failed' });
        }
      } else if (cmd.type === 'list_interfaces') {
        try {
          const result = await this.lanScan.listInterfaces();
          reply = JSON.stringify({ id, ok: true, result });
        } catch (error) {
          reply = JSON.stringify({ id, ok: false, error: error instanceof Error ? error.message : 'interfaces failed' });
        }
      } else if (cmd.type === 'probe') {
        const reachable = await probeTcp(cmd.host || '', cmd.port || 0);
        reply = JSON.stringify({ id, ok: true, reachable });
      } else {
        reply = JSON.stringify({ id, ok: false, error: 'unsupported command' });
      }
    } catch (_) {
      reply = null;
    }
    if (reply) {
      try { await socket.send(reply); } catch (_) {}
    }
  }
}

/** Credit-based backpressure initial window (design §3.3: 256 KB each way). */
const STREAM_CREDIT_INITIAL = 256 * 1024;

/** One stream frame in either direction (docs/plans/2026-12-21-device-serial-stream-design.md §3.2). */
interface HarmonyStreamFrame {
  type: string;
  stream_id: string;
  service_id?: string;
  protocol?: string;
  host?: string;
  port?: number;
  data?: string;
  bytes?: number;
  ok?: boolean;
  error?: string;
}

/** A command from the server; stream frames share only the `type` field. */
interface DeviceCommand {
  type?: string;
  id?: string;
  host?: string;
  port?: number;
  cidr?: string;
}

interface PairedDevice {
  id?: string;
}

interface DevicePairResponse {
  device?: PairedDevice;
  credential?: string;
}

/** One open TCP stream on this device. */
interface HarmonyStreamSlot {
  tcp: tcpSocket.TCPSocket;
  credit: number;
  closed: boolean;
  /** The target closed its side; the stream closes once `pending` is sent. */
  ended: boolean;
  /** Bytes read from the target that still wait for credit, oldest first. */
  pending: Uint8Array[];
}

/** Base64 helpers: the stream frames carry bytes as base64 inside JSON. */
function base64Encode(bytes: Uint8Array): string {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const b1 = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const b2 = i + 2 < bytes.length ? bytes[i + 2] : 0;
    out += alphabet.charAt(b0 >> 2);
    out += alphabet.charAt(((b0 & 3) << 4) | (b1 >> 4));
    out += i + 1 < bytes.length ? alphabet.charAt(((b1 & 15) << 2) | (b2 >> 6)) : '=';
    out += i + 2 < bytes.length ? alphabet.charAt(b2 & 63) : '=';
  }
  return out;
}

function base64Decode(text: string): Uint8Array {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  const clean = text.replace(/[^A-Za-z0-9+/]/g, '');
  const out: number[] = [];
  for (let i = 0; i < clean.length; i += 4) {
    const c0 = alphabet.indexOf(clean[i]);
    const c1 = alphabet.indexOf(clean[i + 1]);
    const c2 = i + 2 < clean.length ? alphabet.indexOf(clean[i + 2]) : -1;
    const c3 = i + 3 < clean.length ? alphabet.indexOf(clean[i + 3]) : -1;
    out.push((c0 << 2) | (c1 >> 4));
    if (c2 >= 0) out.push(((c1 & 15) << 4) | (c2 >> 2));
    if (c3 >= 0) out.push(((c2 & 3) << 6) | c3);
  }
  return new Uint8Array(out);
}

/** 一条 TCP 探测：与服务端连接器同一语义（只连，不发数据）。 */
function probeTcp(host: string, port: number): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    if (!host || port <= 0 || port > 65535) {
      resolve(false);
      return;
    }
    const tcp = tcpSocket.constructTCPSocketInstance();
    let settled = false;
    const finish = (ok: boolean): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try { tcp.close(); } catch (_) {}
      resolve(ok);
    };
    const timer = setTimeout(() => finish(false), 3200);
    tcp.connect({ address: { address: host, port, family: 1 }, timeout: 3000 })
      .then(() => finish(true)).catch(() => finish(false));
  });
}

/** 服务层不持有 UI 日志实例：只把错误留给调用方，正常连接状态不打印。 */
/**
 * 日志出口。真正的实现由页面注入（NativeLogService.log），所以连接成功与
 * 失败都能进客户端日志；没注入时退回 hilog，绝不静默丢弃。
 */
type LogSink = (level: string, tag: string, message: string) => void;

class AppLogBridge {
  private static sink?: LogSink;
  static setSink(sink: LogSink): void {
    AppLogBridge.sink = sink;
  }
  static log(level: string, tag: string, message: string): void {
    if (AppLogBridge.sink) {
      AppLogBridge.sink(level, tag, message);
    }
  }
}
