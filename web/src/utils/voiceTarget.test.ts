import { describe, it, expect, beforeEach, afterEach } from 'vitest'
import {
  createVoiceTarget,
  findChatVoiceTarget,
  findVoiceTarget,
  registerVoiceHost,
  removeVoiceText,
  textBeforeTarget,
  voiceSurfaceVisible,
  writeVoiceText,
  type VoiceTargetHost,
} from './voiceTarget'

function textarea(value: string, start = value.length, end = start): HTMLTextAreaElement {
  const el = document.createElement('textarea')
  el.value = value
  document.body.appendChild(el)
  el.focus()
  el.setSelectionRange(start, end)
  return el
}

describe('voiceTarget', () => {
  beforeEach(() => { document.body.innerHTML = '' })
  afterEach(() => { document.body.innerHTML = '' })

  it('writes at the caret and leaves the text on both sides alone', () => {
    const el = textarea('前后', 1)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '中间')
    expect(el.value).toBe('前中间后')
    // The caret follows the transcript, so a second utterance continues after it.
    expect(el.selectionStart).toBe(3)
  })

  it('replaces the transcript on every partial instead of appending', () => {
    const el = textarea('', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '你好')
    writeVoiceText(t, '你好世界')
    expect(el.value).toBe('你好世界')
  })

  it('replaces a selection with the first write', () => {
    const el = textarea('keep this', 5, 9) // "this"
    const t = createVoiceTarget(el)!
    writeVoiceText(t, 'that')
    expect(el.value).toBe('keep that')
  })

  it('puts the replaced selection back on cancel', () => {
    const el = textarea('keep this', 5, 9)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, 'that')
    removeVoiceText(t)
    expect(el.value).toBe('keep this')
    expect(el.selectionStart).toBe(5)
  })

  it('re-anchors when the field was cleared under it (message sent)', () => {
    const el = textarea('发送前的话', 5)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '听写')
    expect(el.value).toBe('发送前的话听写')

    el.value = ''
    writeVoiceText(t, '新的听写')
    expect(el.value).toBe('新的听写')
  })

  // Someone correcting a word with the arrow keys while the recogniser is still
  // revising is the normal way to use this: every rewrite ends with the caret
  // after the transcript, so dragging it back made the next keystroke land in
  // the wrong place — and the final text of a take arrives right after the
  // button is released, which is exactly when people start editing.
  it('keeps the caret where the user moved it', () => {
    const el = textarea('', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '你好世界')
    expect(el.selectionStart).toBe(4)

    // Left twice: the user is positioning the caret inside their own text.
    el.setSelectionRange(2, 2)
    writeVoiceText(t, '你好世界啊')
    expect(el.value).toBe('你好世界啊')
    expect(el.selectionStart).toBe(2)
  })

  it('keeps a caret that sits before the transcript', () => {
    const el = textarea('结尾', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '听写')
    expect(el.value).toBe('听写结尾')

    el.setSelectionRange(0, 0)
    writeVoiceText(t, '听写完成')
    expect(el.value).toBe('听写完成结尾')
    expect(el.selectionStart).toBe(0)
  })

  it('shifts a caret that sits after the transcript', () => {
    const el = textarea('', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '听写')
    // The user typed their own words after the dictation and stayed there.
    el.value = '听写尾注'
    el.setSelectionRange(6, 6)
    writeVoiceText(t, '听写完成')
    expect(el.value).toBe('听写完成尾注')
    expect(el.selectionStart).toBe(6) // still after 尾注, not dragged back into the transcript
  })

  // Typing in front of the transcript used to make the next partial splice a
  // second copy of everything at the caret.
  it('follows the transcript when the user typed in front of it', () => {
    const el = textarea('', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '你好')
    el.value = '前缀你好'
    el.setSelectionRange(2, 2)
    writeVoiceText(t, '你好世界')
    expect(el.value).toBe('前缀你好世界')
  })

  it('does not duplicate when the same words appear twice around the transcript', () => {
    const el = textarea('', 0)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '好')
    // Ambiguous: "好" is no longer uniquely locatable, so continuing from the
    // caret is the only safe answer — but it must not repeat the transcript.
    el.value = '好'
    el.setSelectionRange(1, 1)
    writeVoiceText(t, '好呀')
    expect(el.value).toBe('好呀')
  })

  it('does not delete the user\'s own edit when cancelling', () => {
    const el = textarea('abc', 3)
    const t = createVoiceTarget(el)!
    writeVoiceText(t, '听写')
    // The user edited the dictated text itself — it is theirs now, so cancel
    // must not splice the range out from under them.
    el.value = 'abc听'
    removeVoiceText(t)
    expect(el.value).toBe('abc听')
  })

  it('dispatches an input event so v-model sees the change', () => {
    const el = textarea('', 0)
    const seen: string[] = []
    el.addEventListener('input', () => seen.push(el.value))
    writeVoiceText(createVoiceTarget(el)!, '你好')
    expect(seen).toEqual(['你好'])
  })

  it('refuses password, read-only and disabled fields', () => {
    const pwd = document.createElement('input')
    pwd.type = 'password'
    document.body.appendChild(pwd)

    const ro = textarea('x')
    ro.readOnly = true

    const disabled = textarea('y')
    disabled.disabled = true

    expect(createVoiceTarget(pwd)).toBeNull()
    expect(createVoiceTarget(ro)).toBeNull()
    expect(createVoiceTarget(disabled)).toBeNull()
  })

  it('refuses number inputs (no selection API) and the terminal', () => {
    const num = document.createElement('input')
    num.type = 'number'
    document.body.appendChild(num)
    expect(createVoiceTarget(num)).toBeNull()

    const term = document.createElement('div')
    term.className = 'xterm'
    const inner = document.createElement('textarea')
    term.appendChild(inner)
    document.body.appendChild(term)
    inner.focus()
    expect(findVoiceTarget()).toBeNull()
    // The touch mic button resolves the focused element directly instead of
    // going through `findVoiceTarget`, so the terminal has to be refused here
    // too — otherwise tapping the terminal pops a mic that dictates into the
    // shell prompt.
    expect(createVoiceTarget(inner)).toBeNull()
  })

  it('refuses anything marked data-voice-ignore', () => {
    const el = textarea('x')
    el.setAttribute('data-voice-ignore', '')
    expect(createVoiceTarget(el)).toBeNull()
  })

  it('finds the focused field', () => {
    const el = textarea('hello', 5)
    expect(findVoiceTarget()?.el).toBe(el)
  })

  it('reports the text in front of the caret as recognition context', () => {
    const el = textarea('前中间后', 3)
    expect(textBeforeTarget(createVoiceTarget(el)!)).toBe('前中间')
  })

  it('caps the recognition context so a whole file is never uploaded', () => {
    const el = textarea(`${'x'.repeat(5000)}尾巴`, 5002)
    expect(textBeforeTarget(createVoiceTarget(el)!)).toHaveLength(200)
  })

  /**
   * CodeMirror and friends: focus sits on a contenteditable child, so the only
   * way in is a host registered for the editor box. This fake stands in for
   * that editor — the point is that the caret arithmetic works against it.
   */
  function registeredEditor(initial: string, caret = initial.length) {
    const container = document.createElement('div')
    container.className = 'cm-editor'
    const content = document.createElement('div')
    // jsdom does not implement the `contentEditable` property, so the attribute
    // has to be set explicitly for the div to be focusable here.
    content.setAttribute('contenteditable', 'true')
    container.appendChild(content)
    document.body.appendChild(container)
    let doc = initial
    let sel = { from: caret, to: caret }
    const host: VoiceTargetHost = {
      read: () => doc,
      range: () => sel,
      focused: () => document.activeElement === content,
      replace: (from, to, text) => {
        doc = doc.slice(0, from) + text + doc.slice(to)
        sel = { from: from + text.length, to: from + text.length }
        return true
      },
      select: (from, to) => { sel = { from, to } },
      alive: () => container.isConnected,
    }
    const unregister = registerVoiceHost(container, () => host)
    return { container, content, unregister, doc: () => doc, selection: () => sel }
  }

  it('writes into a registered editor at its caret, and cancels back out', () => {
    const editor = registeredEditor('const a = 1\n')
    const t = createVoiceTarget(editor.content)!
    // The editor box is the anchor (the pill must not hug the text flow).
    expect(t.el).toBe(editor.container)

    writeVoiceText(t, '// 注释')
    expect(editor.doc()).toBe('const a = 1\n// 注释')

    // Streaming partials rewrite the same range instead of appending.
    writeVoiceText(t, '// 注释完成')
    expect(editor.doc()).toBe('const a = 1\n// 注释完成')

    removeVoiceText(t)
    expect(editor.doc()).toBe('const a = 1\n')
    expect(editor.selection()).toEqual({ from: 12, to: 12 })
  })

  it('finds a registered editor from the focused node inside it', () => {
    const editor = registeredEditor('abc', 1)
    editor.content.focus()
    expect(findVoiceTarget()?.el).toBe(editor.container)
  })

  it('ignores a registered editor that reports itself unavailable', () => {
    const container = document.createElement('div')
    const content = document.createElement('div')
    content.setAttribute('contenteditable', 'true')
    container.appendChild(content)
    document.body.appendChild(container)
    // Read-only / disabled: the factory answers null.
    registerVoiceHost(container, () => null)
    expect(createVoiceTarget(content)).toBeNull()
  })

  it('stops resolving once the editor unregisters', () => {
    const editor = registeredEditor('abc')
    expect(createVoiceTarget(editor.content)).not.toBeNull()
    editor.unregister()
    expect(createVoiceTarget(editor.content)).toBeNull()
  })

  it('a host that reports itself dead is not a target', () => {
    // iframe 语音桥在嵌入页面应答过之前就是这种状态：宿主存在，但此刻够不到。
    // 把它当目标会把听写写进一个会静默丢弃的地方——比退回胶囊更糟。
    const container = document.createElement('div')
    const content = document.createElement('div')
    content.setAttribute('contenteditable', 'true')
    container.appendChild(content)
    document.body.appendChild(container)

    let alive = false
    registerVoiceHost(container, () => ({
      read: () => 'abc',
      range: () => ({ from: 3, to: 3 }),
      focused: () => true,
      replace: () => true,
      select: () => {},
      alive: () => alive,
    }))

    expect(createVoiceTarget(content)).toBeNull()

    alive = true
    expect(createVoiceTarget(content)).not.toBeNull()
  })

  /**
   * The chat composer is the default destination when no caret can take the
   * text: dictating with nothing focused used to land in the capsule, which
   * the user then had to copy into the box by hand.
   */
  describe('chat composer fallback', () => {
    /** A visible composer. jsdom lays nothing out, so the box is faked. */
    function composer(value = '', visible = true): HTMLTextAreaElement {
      const el = document.createElement('textarea')
      el.setAttribute('data-voice-chat-input', '')
      el.value = value
      document.body.appendChild(el)
      el.getBoundingClientRect = () => ({
        width: visible ? 600 : 0,
        height: visible ? 40 : 0,
        top: 0, left: 0, right: visible ? 600 : 0, bottom: visible ? 40 : 0,
        x: 0, y: 0,
        toJSON: () => ({}),
      }) as DOMRect
      return el
    }

    it('resolves the composer even though nothing has focus', () => {
      const el = composer('已有')
      expect(document.activeElement).not.toBe(el)
      const t = findChatVoiceTarget()!
      expect(t.el).toBe(el)
      // The caret is at the end of what is already typed: dictation continues
      // the sentence instead of overwriting it.
      expect(t.start).toBe(2)
      writeVoiceText(t, '接着说的话')
      expect(el.value).toBe('已有接着说的话')
    })

    it('is not offered while the composer is off screen', () => {
      // v-show keeps the composer mounted on another tab; zero size is the only
      // honest signal that nobody can see where the text is going.
      composer('', false)
      expect(findChatVoiceTarget()).toBeNull()
      expect(voiceSurfaceVisible(document.querySelector('[data-voice-chat-input]'))).toBe(false)
    })

    it('is not offered when the composer is disabled', () => {
      composer('').disabled = true
      expect(findChatVoiceTarget()).toBeNull()
    })

    it('is not offered when no composer is mounted at all', () => {
      expect(findChatVoiceTarget()).toBeNull()
    })

    it('does not hijack focus: the caret stays where the user left it', () => {
      const other = textarea('别处', 0)
      const el = composer('')
      findChatVoiceTarget()
      expect(document.activeElement).toBe(other)
      expect(el.value).toBe('')
    })
  })
})
