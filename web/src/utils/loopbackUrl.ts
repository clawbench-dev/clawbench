/**
 * 本机地址（回环主机）的识别与改写。
 *
 * 浏览器跑在客户端里，`127.0.0.1` 指的是**用户那台电脑**；而用户想看的页面
 * 常常长在服务端那台机器上（Vite、Jupyter、FastAPI…）。补法是复用项目里已有
 * 的端口映射：建一条 forward 映射，把地址改写成客户端本地监听的那个端口。
 *
 * 判定口径与 `internal/plugin/browser/loopback.go` 的 `parseLoopbackURL` 对齐：
 * 只认 http / https、回环主机，且**端口必须写出来**（没有端口的
 * `http://localhost/` 通常是服务端自己那个网页服务，不猜）。
 *
 * 纯函数，单独一个模块是为了能单测：真正建映射要走原生桥与注册表。
 */

/** 是不是「这台机器自己」的主机名（localhost / *.localhost / 127.x / ::1）。 */
export function isLoopbackHostname(hostname: string): boolean {
  const h = hostname.trim().toLowerCase().replace(/\.$/, '').replace(/^\[/, '').replace(/\]$/, '')
  if (!h) return false
  if (h === 'localhost' || h.endsWith('.localhost')) return true
  if (/^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h)) return true
  return isIPv6Loopback(h)
}

/** IPv6 回环：`::1` 以及它的完整写法 `0:0:0:0:0:0:0:1`。 */
function isIPv6Loopback(h: string): boolean {
  if (!h.includes(':')) return false
  const halves = h.split('::')
  if (halves.length > 2) return false
  const head = halves[0] ? halves[0].split(':') : []
  const tail = halves.length === 2 && halves[1] ? halves[1].split(':') : []
  const groups = [...head, ...tail]
  if (groups.length === 0) return false
  if (groups[groups.length - 1] !== '1') return false
  return groups.slice(0, -1).every((g) => /^0+$/.test(g))
}

/** 一个本机地址指向的目标：服务端那个端口，以及它用的协议。 */
export interface LoopbackTarget {
  port: number
  protocol: string
}

/**
 * 本机地址 → 目标端口与协议；不是本机地址（或没写端口）返回 null。
 */
export function parseLoopbackTarget(raw: string): LoopbackTarget | null {
  const text = raw.trim()
  if (!text) return null
  let u: URL
  try {
    u = new URL(text)
  } catch {
    return null
  }
  const protocol = u.protocol.replace(/:$/, '').toLowerCase()
  if (protocol !== 'http' && protocol !== 'https') return null
  if (!isLoopbackHostname(u.hostname)) return null
  const port = explicitPort(text)
  if (port === null || port <= 0 || port > 65535) return null
  return { port, protocol }
}

/**
 * 从原文里读「写出来的」端口。
 *
 * 不能用 `URL.port`：它会把协议默认端口吃掉，`http://127.0.0.1:80/` 的 port
 * 是空串，看起来就像「没写端口」——而端口写明了就该映射。
 */
function explicitPort(raw: string): number | null {
  const schemeAt = raw.indexOf('://')
  if (schemeAt < 0) return null
  const authority = raw.slice(schemeAt + 3).split(/[/?#]/, 1)[0] ?? ''
  const hostPort = authority.slice(authority.lastIndexOf('@') + 1)
  let portText: string
  if (hostPort.startsWith('[')) {
    const close = hostPort.indexOf(']')
    if (close < 0) return null
    const rest = hostPort.slice(close + 1)
    if (!rest.startsWith(':')) return null
    portText = rest.slice(1)
  } else {
    const colon = hostPort.lastIndexOf(':')
    if (colon < 0) return null
    portText = hostPort.slice(colon + 1)
  }
  if (!/^\d+$/.test(portText)) return null
  return Number(portText)
}

/**
 * 页面本身是从回环地址加载的吗——也就是「服务端和客户端在同一台机器上」。
 *
 * 与服务端那条路同一条判断：`internal/plugin/browser/loopback.go` 的
 * `sameMachine` 看 WS 订阅时记下的远端地址，这里看页面自己的 origin host。
 * 同机时 127.0.0.1 对两边是同一个东西，建映射多余且会把地址改坏。
 */
export function pageIsLoopbackOrigin(loc?: { hostname?: string }): boolean {
  const host = loc?.hostname
  if (!host) return false
  return isLoopbackHostname(host)
}

/**
 * 把地址换到客户端本地的那个监听端口上。
 *
 * 主机名写成 localhost：映射的客户端监听在 loopback 上，两者等价；localhost
 * 是看得懂的写法，出错时页面上那句「拒绝连接」也是对人说的。
 */
export function rewriteUrlToLocalPort(url: string, localPort: number): string {
  const u = new URL(url)
  u.hostname = 'localhost'
  u.port = String(localPort)
  return u.toString()
}
