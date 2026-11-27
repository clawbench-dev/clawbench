import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { attachVoiceBridge, VOICE_BRIDGE_KEY } from '../voiceBridge'
import { findVoiceTarget } from '../voiceTarget'

/**
 * iframe 里的输入框要能接语音，靠的是父侧一条"转发型宿主"。这里验的是那层
 * 转发的行为契约，不是具体某个应用：
 *
 *   - 没应答过的 iframe 不算目标（语音退回胶囊，文字不丢）；
 *   - 子页面推状态后，它就变成目标；
 *   - replace 会把文字转发进去，并让父侧立刻认为写好了。
 */

function makeFrame(): HTMLIFrameElement {
  const frame = document.createElement('iframe')
  document.body.appendChild(frame)
  return frame
}

/** 冒充 iframe 里的页面：按 sent 应答，或干脆不答。 */
function stubWindow(frame: HTMLIFrameElement, reply: (msg: Record<string, unknown>) => void): void {
  const win = frame.contentWindow as Window & { postMessage?: unknown }
  if (!win) return
  Object.defineProperty(win, 'postMessage', {
    configurable: true,
    value: (msg: Record<string, unknown>) => reply(msg),
  })
}

function dispatchFrom(frame: HTMLIFrameElement, data: Record<string, unknown>): void {
  window.dispatchEvent(new MessageEvent('message', { data, source: frame.contentWindow }))
}

describe('voiceBridge', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
    document.body.innerHTML = ''
  })

  it('没应答过的 iframe 不是语音目标', () => {
    const frame = makeFrame()
    document.body.appendChild(frame)
    const detach = attachVoiceBridge(frame)

    frame.focus()
    const target = findVoiceTarget(document)
    // 宿主存在但 alive() 为 false，所以 `createVoiceTarget` 应当返回 null。
    expect(target).toBeNull()
    detach()
  })

  it('子页面推状态之后，iframe 成为语音目标', () => {
    const frame = makeFrame()
    document.body.appendChild(frame)
    const detach = attachVoiceBridge(frame)

    // 子页面主动报："我的输入框有焦点，里面是 abc，光标在 3"。
    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply',
      ok: true,
      focused: true,
      value: 'abc',
      from: 3,
      to: 3,
    })

    frame.focus()
    const target = findVoiceTarget(document)
    expect(target).not.toBeNull()
    expect(target?.host.read()).toBe('abc')
    detach()
  })

  it('replace 把文字转发进 iframe，并乐观更新父侧缓存', () => {
    const frame = makeFrame()
    document.body.appendChild(frame)
    const detach = attachVoiceBridge(frame)

    const sent: Record<string, unknown>[] = []
    stubWindow(frame, (msg) => { sent.push(msg) })

    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply',
      ok: true,
      focused: true,
      value: 'abc',
      from: 3,
      to: 3,
    })

    frame.focus()
    const target = findVoiceTarget(document)
    expect(target).not.toBeNull()
    target!.host.replace(3, 3, '你好')

    const replaceMsg = sent.find((m) => m[VOICE_BRIDGE_KEY] === 'replace')
    expect(replaceMsg).toBeDefined()
    expect(replaceMsg!.text).toBe('你好')
    // 父侧的缓存立刻反映写入结果，下一句 partial 才不会从头算。
    expect(target!.host.read()).toBe('abc你好')
    detach()
  })

  it('别的窗口发来的消息不采信', () => {
    const frame = makeFrame()
    document.body.appendChild(frame)
    const detach = attachVoiceBridge(frame)
    const stranger = document.createElement('iframe')
    document.body.appendChild(stranger)

    // 来源不是我们盯着的那个 iframe：即使格式对也忽略。
    window.dispatchEvent(new MessageEvent('message', {
      data: { [VOICE_BRIDGE_KEY]: 'reply', ok: true, focused: true, value: 'spoof', from: 5, to: 5 },
      source: stranger.contentWindow,
    }))

    frame.focus()
    expect(findVoiceTarget(document)).toBeNull()
    detach()
  })

  it('卸载后不再是目标', () => {
    const frame = makeFrame()
    document.body.appendChild(frame)
    const detach = attachVoiceBridge(frame)

    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply',
      ok: true,
      focused: true,
      value: 'x',
      from: 1,
      to: 1,
    })
    frame.focus()
    expect(findVoiceTarget(document)).not.toBeNull()

    detach()
    expect(findVoiceTarget(document)).toBeNull()
  })
})
