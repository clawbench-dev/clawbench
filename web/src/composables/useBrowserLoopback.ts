/**
 * 内置浏览器打开「本机地址」（127.0.0.1 / localhost）时的判定。
 *
 * 浏览器跑在客户端里，`127.0.0.1` 指的是**用户这台设备**；而用户想看的东西
 * 常常长在服务端那台机器上。所以打开本机地址时要分三种情况：
 *
 *  - 已经有一条覆盖这个端口的正向映射 → 直接改写到映射的本机监听端口打开；
 *  - 还没有 → 先按原地址打开（默认不映射），并在页面上给一条可关闭的横幅问
 *    用户要不要建一条（横幅在本组件里渲染，这里只出判定）；
 *  - 用户点过「不用」→ 这个端口在本次打开期间不再问。
 *
 * 两条不需要处理的边界：
 *  - 页面本身就是从回环地址加载的（服务端与客户端同机）：127.0.0.1 对两边
 *    是同一个东西，不建映射、也不问；
 *  - 宿主没有隧道能力（老壳）：映射建了也没人监听，原样打开。
 *
 * 这里只做纯判定；真正建映射与改写地址由调用方经 usePortForward 完成。
 */

import { parseLoopbackTarget, rewriteUrlToLocalPort } from '@/utils/loopbackUrl'
import { isBridgePort, isReversePort } from '@/utils/portForwardUtils'
import type { ForwardedPort } from '@/utils/portForwardUtils'

export interface LoopbackOffer {
  /** 目标端口（地址里写的那个）。 */
  port: number
  protocol: string
  /** 用户当初要打开的地址（改写前的）。 */
  url: string
  /** 地址里写的那段 `host:port`，横幅文案里显示用。 */
  address: string
}

export type LoopbackDecision =
  | { kind: 'none' }
  | { kind: 'rewrite'; url: string }
  | { kind: 'offer'; offer: LoopbackOffer }

/** 用户点过「不用」的端口：本次打开期间不再问（模块级，重新挂载面板也记得）。 */
const declinedPorts = new Set<number>()

export function declineLoopbackPort(port: number): void {
  declinedPorts.add(port)
}

export function isLoopbackPortDeclined(port: number): boolean {
  return declinedPorts.has(port)
}

/** 测试用：清掉「不用」的记忆。 */
export function _resetLoopbackDeclinedForTest(): void {
  declinedPorts.clear()
}

/**
 * 一条启用中的正向、指向本机、且不是桥接器的映射。
 *
 * 停用的映射不算「覆盖这个端口」：它没在监听，改写过去只会「拒绝连接」，
 * 而且会挡掉横幅（用户连问一句都没有机会）。
 */
function isLocalForward(p: ForwardedPort): boolean {
  return p.enabled !== false && !isReversePort(p) && !isBridgePort(p) && (p.host || '') === ''
}

/**
 * 找出覆盖这个端口的那条映射。
 *
 * 只按**目标端口**（`p.port`）命中：地址里的端口说的是「服务端那个端口」，
 * 改写就是把它换成本机监听端口。按 `localPort` 命中会把「用户本机 3001 上
 * 自己的服务」错认成「映射到 3000 的那条」，还会把地址原样交回去。
 */
export function findLoopbackMapping(ports: ForwardedPort[], port: number): ForwardedPort | null {
  return ports.find(p => isLocalForward(p) && p.port === port) || null
}

/**
 * 决定「要在浏览器里打开的这个地址」该怎么处理。
 *
 * `existing` 是覆盖该端口的映射（没有就传 null）；`sameMachine` 表示页面本身
 * 就是从回环地址加载的；`tunnelSupported` 为 false 表示宿主没有隧道能力。
 */
export function decideLoopbackOpen(
  url: string,
  ctx: { appMode: boolean; sameMachine: boolean; tunnelSupported: boolean; existing: ForwardedPort | null },
): LoopbackDecision {
  if (!ctx.appMode || ctx.sameMachine || !ctx.tunnelSupported) return { kind: 'none' }
  const target = parseLoopbackTarget(url)
  if (!target) return { kind: 'none' }
  if (ctx.existing) {
    // 已有的映射（手动建的，或聊天里点链接时自动建的）直接用，不问。
    return { kind: 'rewrite', url: rewriteUrlToLocalPort(url, ctx.existing.localPort) }
  }
  if (isLoopbackPortDeclined(target.port)) return { kind: 'none' }
  const address = url.replace(/^https?:\/\//i, '').split(/[/?#]/, 1)[0] || ''
  return {
    kind: 'offer',
    offer: { port: target.port, protocol: target.protocol, url, address },
  }
}
