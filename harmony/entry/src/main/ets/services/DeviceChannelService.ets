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
  private context?: common.UIAbilityContext;
  private prefs?: preferences.Preferences;
  private socket?: webSocket.WebSocket;
  private stopped: boolean = true;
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

  /** 命令通道当前是否连着。 */
  isConnected(): boolean {
    return !!this.socket && !this.stopped;
  }

  /**
   * 用一次性配对码登记本机。成功返回稳定设备 ID；失败抛出带原因的错误。
   */
  async pair(server: string, code: string, name: string): Promise<string> {
    const base = server.replace(/\/+$/, '');
    if (!base) throw new Error('没有服务器地址');
    if (!code) throw new Error('配对码为空');
    const request = http.createHttp();
    try {
      const response = await request.request(base + '/api/connections/pair', {
        method: http.RequestMethod.POST,
        header: { 'Content-Type': 'application/json' },
        extraData: JSON.stringify({ code, name, platform: 'harmonyos', kind: 'native' }),
        connectTimeout: 10000,
        readTimeout: 15000,
        usingCache: false,
        maxRedirects: 0,
        maxLimit: 65536,
        expectDataType: http.HttpDataType.STRING
      });
      if (response.responseCode !== 201) {
        throw new Error('配对码无效或已过期（HTTP ' + response.responseCode + '）');
      }
      const parsed = JSON.parse(String(response.result)) as {
        device?: { id?: string };
        credential?: string;
      };
      const deviceId = parsed.device?.id || '';
      const credential = parsed.credential || '';
      if (!deviceId || !credential) throw new Error('服务端返回的配对结果不完整');
      if (!this.prefs) throw new Error('本机存储尚未初始化');
      await this.prefs.put('server', base);
      await this.prefs.put('deviceId', deviceId);
      await this.prefs.put('credential', credential);
      await this.prefs.flush();
      this.restart();
      return deviceId;
    } catch (error) {
      const nativeCode = error ? (error as BusinessError).code : 0;
      if (nativeCode) {
        throw new Error('无法连接服务端（' + nativeCode + '）');
      }
      throw error instanceof Error ? error : new Error('配对失败');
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
      return;
    }
    this.connect();
  }

  restart(): void {
    this.stop();
    void this.startIfPaired();
  }

  stop(): void {
    this.stopped = true;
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
      AppLogBridge.log('I', 'DeviceChannel', 'device channel connected');
    });
    socket.on('message', (_err: BusinessError, data: string | ArrayBuffer) => {
      if (generation !== this.generation || typeof data !== 'string') return;
      void this.handleCommand(socket, data);
    });
    socket.on('close', () => this.scheduleReconnect(generation));
    socket.on('error', () => this.scheduleReconnect(generation));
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

  private async handleCommand(socket: webSocket.WebSocket, text: string): Promise<void> {
    let reply: string | null = null;
    try {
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
class AppLogBridge {
  static log(_level: string, _tag: string, _message: string): void {}
}
