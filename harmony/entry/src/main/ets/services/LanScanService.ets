import { connection, socket } from '@kit.NetworkKit';
import { LanInterface, LanScanResult, markDefault, scanLan } from '../models/LanScanPolicy';

/**
 * 局域网设备扫描的平台层（鸿蒙）。
 *
 * 纯逻辑（地址计算、端口清单、探测循环）在 models/LanScanPolicy.ts，单测在
 * harmony/tests/lan-scan.test.mjs；这里只做两件碰系统 API 的事：列网卡、
 * 发一条 TCP 拨号。
 *
 * 与安卓端一样，探测不能在 UI 线程上同步做：一次扫描最多 15 秒。
 */

/** 把 IPv4 地址与前缀长度拼成网段写法（与 LanScanPolicy.normalizeCidr 同一口径）。 */
function cidrFromAddress(raw: string, prefix: number): string {
  const parts = raw.split('.').map(part => Number(part));
  if (parts.length !== 4 || parts.some(n => !Number.isInteger(n) || n < 0 || n > 255)) return '';
  if (prefix <= 0 || prefix > 32) return '';
  const value = ((parts[0] << 24) | (parts[1] << 16) | (parts[2] << 8) | parts[3]) >>> 0;
  const mask = prefix >= 32 ? 0xffffffff : (~((1 << (32 - prefix)) - 1)) >>> 0;
  const base = (value & mask) >>> 0;
  const baseText = [(base >>> 24) & 0xff, (base >>> 16) & 0xff, (base >>> 8) & 0xff, base & 0xff].join('.');
  return `${baseText}/${prefix}`;
}

/** 一条 TCP 拨号：连上即返回 true，超时或失败返回 false。 */
function tcpDial(host: string, port: number, timeoutMs: number): Promise<boolean> {
  return new Promise((resolve) => {
    const tcp = socket.constructTCPSocketInstance();
    let settled = false;
    const finish = (ok: boolean): void => {
      if (settled) return;
      settled = true;
      clearTimeout(timer);
      try {
        tcp.close();
      } catch (err) {
        // 关闭失败不影响结论（连接已经断开或从未建立）。
      }
      resolve(ok);
    };
    const timer = setTimeout(() => finish(false), timeoutMs + 200);
    tcp.connect({
      address: { address: host, port, family: 1 },
      timeout: timeoutMs
    }).then(() => finish(true)).catch(() => finish(false));
  });
}

export class LanScanService {
  /**
   * 列本机可扫描的网卡。
   *
   * 拿不到任何网卡不是错误（设备没联网），返回空数组即可——调用方据此回一句
   * 「没有可扫描的网段」。
   */
  async listInterfaces(): Promise<LanInterface[]> {
    const out: LanInterface[] = [];
    try {
      const nets = connection.getAllNetsSync();
      for (const net of nets) {
        try {
          const props = await connection.getConnectionProperties(net);
          const name = props.interfaceName ?? '';
          for (const link of props.linkAddresses ?? []) {
            const raw = link?.address?.address ?? '';
            // family: 1 = IPv4, 2 = IPv6
            if (!raw || link.address.family !== 1) continue;
            if (raw.startsWith('127.') || raw.startsWith('169.254.')) continue;
            const cidr = cidrFromAddress(raw, link.prefixLength);
            if (!cidr) continue;
            out.push({ name, ip: raw, cidr, default: false });
          }
        } catch (err) {
          // 单张网卡读属性失败只跳过它，不让整次列举失败。
        }
      }
    } catch (err) {
      return [];
    }
    markDefault(out);
    return out;
  }

  /**
   * 扫本机局域网（空串 = 本机所有网卡所在的网段，结果合并；否则只扫该网段）。
   *
   * 鸿蒙端的 TLS 判定固定为 false：这里没有「对一个已连上的 socket 继续做 TLS
   * 握手」的现成原语，所以除已知非 HTTP 端口外一律记 http。其余三端会分出
   * https——这是本地图扫描已知的端差异，不影响「这台设备开着哪个端口」的结论。
   */
  async scan(cidr: string): Promise<LanScanResult> {
    const interfaces = await this.listInterfaces();
    return await scanLan(cidr, interfaces, {
      dial: tcpDial,
      probe: async (): Promise<boolean> => false
    });
  }
}
