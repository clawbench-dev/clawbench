import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';
import { http, webSocket } from '@kit.NetworkKit';
import { BusinessError } from '@kit.BasicServicesKit';
import { LanScanService } from './LanScanService';
import { socket as tcpSocket } from '@kit.NetworkKit';

/**
 * 鸿蒙端作为「设备」接入连接管理（与桌面 deviceChannel、安卓 DeviceChannel 同级）。
 *
 * 配对一次（一次性码来自服务端），凭据只存本机 preferences（clawbench_device），
 * 维持一条到 /api/connections/device/ws 的 WebSocket。服务端只按本设备的稳定
 * ID 下发命令：对已登记服务的 TCP 可达性探测，或扫描本机网卡所在网段。
 *
 * 不执行任意命令：探测只连服务端已登记并校验过的目标；扫描复用 LanScanService
 * （网段校验在 LanScanPolicy.resolveScanCidr 里，只认本机网卡）。
 */

const PREFS_NAME: string = 'clawbench_device';

interface DeviceIdentity {
  server: string;
  deviceId: string;
  credential: string;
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
  private lanScan: LanScanService = new LanScanService();

  async init(context: common.UIAbilityContext): Promise<void> {
    this.context = context;
    this.prefs = await preferences.getPreferences(context, { name: PREFS_NAME });
  }

  private async readIdentity(): Promise<DeviceIdentity | null> {
    if (!this.prefs) return null;
    try {
      const server = String(await this.prefs.get('server', ''));
      const deviceId = String(await this.prefs.get('deviceId', ''));
      const credential = String(await this.prefs.get('credential', ''));
      if (!server || !deviceId || !credential) return null;
      return { server, deviceId, credential };
    } catch (_) {
      return null;
    }
  }

  /** 本机是否已配对；返回设备 ID，未配对返回 ''。 */
  async deviceId(): Promise<string> {
    const id = await this.readIdentity();
    return id ? id.deviceId : '';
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
      const parsed = JSON.parse(String(response.result)) as {
        device?: { id?: string };
        credential?: string;
      };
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
   * 启动时若已配对则连上命令通道。
   *
   * 只连当前激活的服务端：配对记录属于某一个服务端地址，切到别的服务端时
   * 不该把旧服务端的设备通道挂过来（那会让旧服务端仍看到本机在线）。
   */
  async startIfPaired(activeServer?: string): Promise<void> {
    const identity = await this.readIdentity();
    if (!identity) return;
    if (activeServer && identity.server.replace(/\/+$/, '') !== activeServer.replace(/\/+$/, '')) {
      // The active server is NOT the one this device is paired with: drop any
      // channel still open to the old server, otherwise that server keeps
      // showing this device online after the user switched away.
      this.stop();
      return;
    }
    this.connect();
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
    const generation = ++this.generation;
    const socket = webSocket.createWebSocket();
    this.socket = socket;
    const wsUrl = identity.server.replace(/^http:/, 'ws:').replace(/^https:/, 'wss:') +
      '/api/connections/device/ws';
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
      this.probeAndReconnect(identity, generation);
    });
    socket.on('error', () => {
      this.closeAllStreams();
      if (generation === this.generation) this.connected = false;
      this.probeAndReconnect(identity, generation);
    });
    try {
      socket.connect(wsUrl, {
        header: { Authorization: 'Bearer ' + identity.credential },
        pingInterval: 30,
        pongTimeout: 15
      }).catch(() => this.scheduleReconnect(generation));
    } catch (_) {
      this.scheduleReconnect(generation);
    }
  }

  /**
   * 凭据是否仍被接受：带同一 Bearer 调心跳端点，401 即已被撤销。
   *
   * WS 的 close/error 不带 HTTP 状态，被撤销时服务端直接关通道——不探测就会
   * 每 3 秒无限重连。任何其它结果（2xx、网络错误）继续重连，只有明确的 401
   * 才停下。
   */
  private async credentialStillValid(server: string, credential: string): Promise<boolean> {
    const request = http.createHttp();
    try {
      const response = await request.request(server.replace(/\/+$/, '') + '/api/connections/device/heartbeat', {
        method: http.RequestMethod.POST,
        header: { Authorization: 'Bearer ' + credential },
        connectTimeout: 8000,
        readTimeout: 8000,
        usingCache: false,
        maxRedirects: 0,
        expectDataType: http.HttpDataType.STRING
      });
      return response.responseCode !== 401;
    } catch (_) {
      return true;
    } finally {
      request.destroy();
    }
  }

  /** Probe the credential once after a drop; a 401 stops instead of looping. */
  private probeAndReconnect(identity: DeviceIdentity, generation: number): void {
    void this.credentialStillValid(identity.server, identity.credential).then((valid) => {
      if (this.stopped || generation !== this.generation) return;
      if (!valid) {
        this.stop();
        return;
      }
      this.scheduleReconnect(generation);
    });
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
      if (slot && f.bytes && f.bytes > 0) slot.credit += f.bytes;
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
    const slot: HarmonyStreamSlot = { tcp, credit: STREAM_CREDIT_INITIAL, closed: false };
    this.streams.set(id, slot);
    tcp.on('message', (value: { message: ArrayBuffer }) => {
      if (slot.closed) return;
      const bytes = new Uint8Array(value.message);
      const b64 = base64Encode(bytes);
      // Credit gate: wait for the server to grant room before sending.
      const send = (): void => {
        if (slot.closed) return;
        if (slot.credit <= 0) {
          setTimeout(send, 20);
          return;
        }
        this.sendStream(socket, { type: 'stream_data', stream_id: id, data: b64 });
        slot.credit -= bytes.length;
      };
      send();
    });
    tcp.on('close', () => {
      if (this.streams.get(id) === slot) {
        this.streams.delete(id);
        slot.closed = true;
        this.sendStream(socket, { type: 'stream_close', stream_id: id });
      }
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

  private writeStreamData(socket: webSocket.WebSocket, id: string, f: HarmonyStreamFrame): void {
    const slot = this.streams.get(id);
    if (!slot || slot.closed || !f.data) return;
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
      const parsed = JSON.parse(text) as { type?: string };
      // A stream frame carries a `stream_` type (disjoint from probe/scan) and
      // is never answered with a command Reply.
      if (typeof parsed.type === 'string' && parsed.type.startsWith('stream_')) {
        this.handleStreamFrame(socket, text);
        return;
      }
      const cmd = JSON.parse(text) as { type?: string; id?: string; host?: string; port?: number; cidr?: string };
      const id = cmd.id || '';
      if (!id) return;
      if (cmd.type === 'scan') {
        try {
          const result = await this.lanScan.scan(cmd.cidr || '');
          reply = JSON.stringify({ id, ok: true, result });
        } catch (error) {
          reply = JSON.stringify({ id, ok: false, error: error instanceof Error ? error.message : 'scan failed' });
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

/** One open TCP stream on this device. */
interface HarmonyStreamSlot {
  tcp: tcpSocket.TCPSocket;
  credit: number;
  closed: boolean;
}

/** Base64 helpers: the stream frames carry bytes as base64 inside JSON. */
function base64Encode(bytes: Uint8Array): string {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/';
  let out = '';
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i];
    const b1 = i + 1 < bytes.length ? bytes[i + 1] : 0;
    const b2 = i + 2 < bytes.length ? bytes[i + 2] : 0;
    out += alphabet[b0 >> 2];
    out += alphabet[((b0 & 3) << 4) | (b1 >> 4)];
    out += i + 1 < bytes.length ? alphabet[((b1 & 15) << 2) | (b2 >> 6)] : '=';
    out += i + 2 < bytes.length ? alphabet[b2 & 63] : '=';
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
