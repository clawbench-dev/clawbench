import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { attachVoiceBridge, VOICE_BRIDGE_KEY, VOICE_SHORTCUT_EVENT } from '../voiceBridge'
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
    // 只清 DOM 不动焦点：body 被清空后 `document.activeElement` 仍指向那个被删掉的
    // iframe，下一条用例的 `frame.focus()` 就成了空操作，`findVoiceTarget` 永远拿不到
    // 目标——表现为"单独跑绿、整文件跑红"的顺序依赖。
    ;(document.activeElement as HTMLElement | null)?.blur?.()
    document.body.innerHTML = ''
  })

  it('子页面转发的快捷键会变成自定义事件，别的窗口伪造不了', () => {
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)
    const seen: unknown[] = []
    const onShortcut = (e: Event) => seen.push((e as CustomEvent).detail)
    window.addEventListener(VOICE_SHORTCUT_EVENT, onShortcut)

    const press = {
      [VOICE_BRIDGE_KEY]: 'shortcut',
      phase: 'down',
      key: 'F9',
      code: 'F9',
      ctrl: false,
      alt: false,
      shift: false,
      meta: false,
      repeat: false,
    }
    dispatchFrom(frame, press)
    expect(seen).toEqual([{
      phase: 'down',
      key: 'F9',
      code: 'F9',
      ctrl: false,
      alt: false,
      shift: false,
      meta: false,
      repeat: false,
    }])

    // 另一个窗口发同一条消息：不是这座桥的 iframe，不认。
    const other = makeFrame()
    window.dispatchEvent(new MessageEvent('message', { data: press, source: other.contentWindow }))
    expect(seen).toHaveLength(1)

    window.removeEventListener(VOICE_SHORTCUT_EVENT, onShortcut)
    detach()
  })

  it('畸形的快捷键消息被忽略', () => {
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)
    const seen: unknown[] = []
    const onShortcut = (e: Event) => seen.push((e as CustomEvent).detail)
    window.addEventListener(VOICE_SHORTCUT_EVENT, onShortcut)

    dispatchFrom(frame, { [VOICE_BRIDGE_KEY]: 'shortcut', phase: 'sideways', key: 'F9' })
    dispatchFrom(frame, { [VOICE_BRIDGE_KEY]: 'shortcut', phase: 'down' })
    expect(seen).toHaveLength(0)

    window.removeEventListener(VOICE_SHORTCUT_EVENT, onShortcut)
    detach()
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

  it('同一 frame 重复挂载返回同一个 detach，detach 可重复调用', () => {
    const frame = makeFrame()
    const detach1 = attachVoiceBridge(frame)
    const detach2 = attachVoiceBridge(frame)

    // 返回同一个函数 = 没有第二份监听器。每次 iframe 重建都多一个永不消失的
    // 监听器，正是这里刻意要避免的。
    expect(detach2).toBe(detach1)
    expect(() => {
      detach1()
      detach1()
    }).not.toThrow()

    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply',
      focused: true,
      value: 'x', from: 1, to: 1,
    })
    frame.focus()
    expect(findVoiceTarget(document)).toBeNull()
  })

  it('子页面报 focused:false 之后，宿主不再声称自己拿着光标', () => {
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)

    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply', ok: true, focused: true, value: 'abc', from: 3, to: 3,
    })
    frame.focus()
    const target = findVoiceTarget(document)
    expect(target).not.toBeNull()

    // 应用这边的输入框失焦（用户点了页面别处 / 框被收起）：它如实报 focused:false。
    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply', ok: false, focused: false, value: 'abc', from: 3, to: 3,
    })

    // 注意：`createVoiceTarget` 本身不判 `focused()`（光标可能在焦点刚离开的那一瞬
    // 被抓到），所以这里断言的是缓存——它才是"要不要把它当目标"的判据。
    const next = findVoiceTarget(document)
    expect(next).not.toBeNull()
    expect(next!.host.focused()).toBe(false)

    detach()
  })

  it('畸形消息不抛异常，也不改变状态', () => {
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)

    expect(() => {
      dispatchFrom(frame, { [VOICE_BRIDGE_KEY]: 'reply', focused: 'yes', value: 42, from: 'a', to: {}, id: 'x' })
      dispatchFrom(frame, { [VOICE_BRIDGE_KEY]: 'reply', id: 7 })
      dispatchFrom(frame, null as unknown as Record<string, unknown>)
    }).not.toThrow()

    expect(findVoiceTarget(document)).toBeNull()
    detach()
  })

  it('超时不应答：探测把状态清成非聚焦，退回胶囊', () => {
    vi.useFakeTimers()
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)
    stubWindow(frame, () => { /* 从不回应 */ })

    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply', focused: true, value: 'abc', from: 3, to: 3,
    })
    frame.focus()
    const target = findVoiceTarget(document)
    expect(target).not.toBeNull()

    // 用户说了话：宿主会发 replace 并等回执，没人回 ⇒ 300ms 后作废。
    target!.host.replace(3, 3, '你好')
    vi.advanceTimersByTime(400)
    // 微任务让 timeout 回调里的状态写回生效。
    return Promise.resolve().then(() => {
      expect(target!.host.focused()).toBe(false)
      detach()
      vi.useRealTimers()
    })
  })

  it('宿主对象在桥卸载及目标移除后仍然不会抛', () => {
    const frame = makeFrame()
    const detach = attachVoiceBridge(frame)
    dispatchFrom(frame, {
      [VOICE_BRIDGE_KEY]: 'reply', focused: true, value: 'abc', from: 3, to: 3,
    })
    frame.focus()
    const target = findVoiceTarget(document)!
    // 桥已卸、承载它的 iframe 也从文档里拿掉了（组件卸载）：此时若还有一次迟到的
    // 听写回调碰到这个宿主，它必须安静地失败，而不是把一个已销毁的界面炸掉。
    detach()
    frame.remove()

    expect(() => {
      target.host.replace(0, 3, 'x')
      target.host.select(0, 0)
      target.host.read()
      target.host.range()
    }).not.toThrow()
    expect(target.host.alive()).toBe(false)
  })
})
