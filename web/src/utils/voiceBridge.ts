/**
 * 让 iframe 里的输入框也能接语音输入。
 *
 * # 问题
 *
 * 语音输入按"光标在谁身上"决定文字往哪写（`voiceTarget.ts` 的 `findVoiceTarget`，
 * 只看 `document.activeElement`）。应用跑在 iframe 里时，父文档看到的焦点是那个
 * `<iframe>` 元素本身——既不是 input 也不是 textarea，也没注册过宿主，于是识别
 * 结果掉进"胶囊"缓冲，永远进不了应用自己的输入框。
 *
 * # 做法
 *
 * 在父文档里给 iframe 注册一个**转发型宿主**（`registerVoiceHost`），把读全文、
 * 读选区、替换这几件事用 postMessage 交给 iframe 里的页面。
 *
 * 为什么不能让 iframe 自己跟父页面说"我这里有焦点"：父文档的
 * `document.activeElement` 对 iframe 内部一无所知，这是浏览器的硬边界。所以只有
 * 一条路——父侧主动问，子侧如实回答。子侧的应答代码是平台公开的
 * `/clawbench-voice.js`，由应用自己在页面里引一行。
 *
 * # 同步接口 vs 异步消息
 *
 * `VoiceTargetHost` 是同步的（`read()` 直接返回值），而 postMessage 天生异步。
 * 这里用**"最近一次应答"的缓存**把它接起来：
 *
 *   - 父文档一拿到焦点（`focusin`）就向所有已挂桥的 iframe 发一次探测；
 *   - 子页面在"我的输入框获得焦点 / 内容变了"时也会主动推一次**状态**过来，
 *     不用等父侧问。
 *
 * 于是真正要写文字时（用户说完话），缓存早就是新的——写之前还会再问一次对齐。
 * 如果探测超时没有任何应答，宿主就报 `alive() === false`，语音退回胶囊：
 * 文字不会丢，只是没进那个框。
 *
 * # 安全
 *
 * iframe 是**不带 `allow-same-origin`** 的沙箱（见 `HostAppFrame.vue`），它的
 * `event.origin` 是字符串 "null"，不能用作判据。所以这里按**来源窗口 identity**
 * 判断（`event.source === frame.contentWindow`）：只有我们正盯着的那一个 iframe
 * 能应答，别的页面伪造不了。
 */
import { registerVoiceHost, type VoiceTargetHost } from './voiceTarget'

/** 一条请求等应答的上限。超过就当"这次没有目标"。 */
const REPLY_TIMEOUT_MS = 300

/** 父 → 子消息的标记字段。子页面用它区分自己的消息。 */
export const VOICE_BRIDGE_KEY = '__clawbenchVoice'

/**
 * 子页面转发上来的录音快捷键。
 *
 * 焦点在 iframe 里时，父文档收不到 keydown。子页面把功能键 / 组合键转过来，
 * 这里再以自定义事件广播给语音浮层；**不合成 KeyboardEvent 再 dispatch**——
 * 那会让平台上其它窗口级快捷键也跟着响应。
 */
export const VOICE_SHORTCUT_EVENT = 'clawbench-voice-shortcut'

export interface VoiceShortcutPress {
  phase: 'down' | 'up'
  key: string
  code: string
  ctrl: boolean
  alt: boolean
  shift: boolean
  meta: boolean
  repeat: boolean
}

type Kind = 'probe' | 'read' | 'replace' | 'select'

interface Reply {
  ok: boolean
  value?: string
  from?: number
  to?: number
  focused?: boolean
}

/** 一个 iframe 上的桥。 */
interface Bridge {
  frame: HTMLIFrameElement
  pending: Map<number, (r: Reply | null) => void>
  nextId: number
  /** 最近一次从子页面拿到的状态。空表示还从没应答过。 */
  state: { focused: boolean; value: string; from: number; to: number } | null
  /** 卸载：移除监听并注销宿主。两条路径（首次挂载 / 重复挂载）共用它。 */
  detach: () => void
}

const bridges = new WeakMap<HTMLIFrameElement, Bridge>()
/** 当前挂着的全部桥，用于广播焦点变化。 */
const liveBridges = new Set<Bridge>()

let installedFocusBroadcast = false

/**
 * 给一个 iframe 装上语音桥。返回卸载函数。
 *
 * **2026-12-10 之后没有调用方了。** 应用页面改同页渲染，页面里的输入框和平台的
 * 语音浮层在同一个文档里，不再需要父页面代问"那个 iframe 里有没有焦点、光标在
 * 哪"。
 *
 * 保留而不是删除的理由：页面脚本 `/clawbench-voice.js` 仍在对外提供（应用按
 * 文档引它），而它转发上来的快捷键仍然靠这里的 `VOICE_SHORTCUT_EVENT` 协议被
 * `VoiceOverlay` 接住。删掉这段之前要先确认页面侧那条路真的不需要桥了——那是
 * 另一件事，不在本次重构范围里。
 */
export function attachVoiceBridge(frame: HTMLIFrameElement): () => void {
  const existing = bridges.get(frame)
  // 重复挂载复用同一座桥，但卸载函数必须是**完整的**：只从集合里删掉、
  // 却留着 message 监听，会在每次 iframe 重建时多出一个永不消失的监听器。
  if (existing) return existing.detach

  const bridge: Bridge = { frame, pending: new Map(), nextId: 1, state: null, detach: () => {} }
  bridges.set(frame, bridge)
  liveBridges.add(bridge)

  const onMessage = (ev: MessageEvent) => {
    // origin 在沙箱里是 "null"，不能作判据；按来源窗口 identity 认人。
    if (ev.source !== frame.contentWindow) return
    const data = ev.data as Record<string, unknown> | null
    if (!data) return

    if (data[VOICE_BRIDGE_KEY] === 'shortcut') {
      const press = normalizeShortcut(data)
      if (press) {
        window.dispatchEvent(new CustomEvent<VoiceShortcutPress>(VOICE_SHORTCUT_EVENT, { detail: press }))
      }
      return
    }
    if (data[VOICE_BRIDGE_KEY] !== 'reply') return

    const reply = normalize(data)
    // 主动推送（没有 id）直接更新状态缓存；对问询的应答也更新。
    if (reply.focused !== undefined || reply.value !== undefined) {
      bridge.state = {
        focused: reply.focused === true,
        value: reply.value ?? bridge.state?.value ?? '',
        from: reply.from ?? bridge.state?.from ?? 0,
        to: reply.to ?? bridge.state?.to ?? 0,
      }
    }

    const id = Number(data.id)
    if (!Number.isFinite(id)) return
    const resolve = bridge.pending.get(id)
    if (!resolve) return
    bridge.pending.delete(id)
    resolve(reply)
  }
  window.addEventListener('message', onMessage)

  const unregisterHost = registerVoiceHost(frame, () => makeHost(bridge))

  // 用户点了 iframe 区域时，父文档只会看到"iframe 获得焦点"。这一刻起子页面的
  // 输入框才可能是活动元素，所以广播一次探测，让缓存尽快变成真的。
  installFocusBroadcast()

  bridge.detach = () => {
    window.removeEventListener('message', onMessage)
    unregisterHost()
    liveBridges.delete(bridge)
    bridges.delete(frame)
  }
  return bridge.detach
}

function normalize(data: Record<string, unknown>): Reply {
  return {
    ok: data.ok === true,
    value: typeof data.value === 'string' ? data.value : undefined,
    from: typeof data.from === 'number' ? data.from : undefined,
    to: typeof data.to === 'number' ? data.to : undefined,
    focused: typeof data.focused === 'boolean' ? data.focused : undefined,
  }
}

function normalizeShortcut(data: Record<string, unknown>): VoiceShortcutPress | null {
  const phase = data.phase === 'down' ? 'down' : data.phase === 'up' ? 'up' : null
  if (!phase || typeof data.key !== 'string' || !data.key) return null
  return {
    phase,
    key: data.key,
    code: typeof data.code === 'string' ? data.code : '',
    ctrl: data.ctrl === true,
    alt: data.alt === true,
    shift: data.shift === true,
    meta: data.meta === true,
    repeat: data.repeat === true,
  }
}

/**
 * 焦点一落到页面上就向所有 iframe 探测一次。
 *
 * 用捕获阶段监听：焦点事件不冒泡，但捕获能收到。
 */
function installFocusBroadcast(): void {
  if (installedFocusBroadcast) return
  installedFocusBroadcast = true
  document.addEventListener(
    'focusin',
    () => {
      for (const b of liveBridges) void send(b, 'probe')
    },
    true,
  )
}

function send(bridge: Bridge, kind: Kind, extra: Record<string, unknown> = {}): Promise<Reply | null> {
  const win = bridge.frame.contentWindow
  if (!win) return Promise.resolve(null)
  const id = bridge.nextId++
  return new Promise<Reply | null>((resolve) => {
    const timer = setTimeout(() => {
      bridge.pending.delete(id)
      // 超时不是错误：它只说明"这个 iframe 里没有人在写字"。把状态清成非聚焦，
      // 免得一次旧缓存让语音以为还能往一个已经不管谁的框里写。
      bridge.state = bridge.state ? { ...bridge.state, focused: false } : null
      resolve(null)
    }, REPLY_TIMEOUT_MS)
    bridge.pending.set(id, (r) => {
      clearTimeout(timer)
      resolve(r)
    })
    // 目标 origin 用 '*':沙箱 iframe 的 origin 是 "null"，而"只发给这一个
    // contentWindow"本身已经是收件人级别的限定。
    win.postMessage({ [VOICE_BRIDGE_KEY]: kind, id, ...extra }, '*')
  })
}

function makeHost(bridge: Bridge): VoiceTargetHost | null {
  if (!bridge.frame.contentWindow) return null

  return {
    read: () => bridge.state?.value ?? '',
    range: () => {
      const from = bridge.state?.from ?? 0
      return { from, to: bridge.state?.to ?? from }
    },
    // 同步问"是不是你拿着光标"只能读缓存，但缓存由两份东西喂：焦点广播的探测，
    // 以及子页面自己推的状态。真正决定写入前，`replace` 会带上完整参数，子页面
    // 会以它自己当下的选区为准——缓存只是用来判断"要不要把它当目标"。
    focused: () => bridge.state?.focused === true,
    replace: (from, to, text) => {
      if (bridge.state && typeof bridge.state.value === 'string') {
        // 乐观更新：父侧立刻按"写进去了"继续走，避免下一句 partial 又从头算。
        // 子页面拒收时会推一条 ok=false 的状态回来，下一次 focused() 就变 false。
        const next = bridge.state.value.slice(0, from) + text + bridge.state.value.slice(to)
        bridge.state = { focused: true, value: next, from: from + text.length, to: from + text.length }
      }
      void send(bridge, 'replace', { from, to, text })
      return true
    },
    select: (from, to) => {
      if (bridge.state) bridge.state = { ...bridge.state, from, to }
      void send(bridge, 'select', { from, to })
    },
    // 从没应答过的 iframe 不算可用目标：那多半是页面还没加载好，或者它没引
    // 那一行子侧代码。让它退回胶囊比往一个不存在的框里写更诚实。
    alive: () => bridge.frame.isConnected && bridge.state !== null,
    rect: () => bridge.frame.getBoundingClientRect(),
  }
}
