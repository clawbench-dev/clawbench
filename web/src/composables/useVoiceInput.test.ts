import { describe, it, expect, vi, beforeEach, beforeAll } from 'vitest'

describe('useVoiceInput', () => {
  // Pay the module-graph transform once, outside any single test's budget.
  // `beforeEach` resets the module registry, so every case re-imports, but only
  // the FIRST import of the file is slow (it compiles the whole dependency
  // graph). Under full-suite load that cold start exceeded the 5s default and
  // failed `starts idle` — a timeout that said nothing about the behaviour
  // under test.
  beforeAll(async () => {
    await import('./useVoiceInput')
  }, 30000)

  beforeEach(() => {
    vi.resetModules()
  })

  it('starts idle', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    expect(v.state.value).toBe('idle')
  })

  it('setState transitions the state machine', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setState('recording')
    expect(v.state.value).toBe('recording')
    v.setState('transcribing')
    expect(v.state.value).toBe('transcribing')
    v.setState('done')
    expect(v.state.value).toBe('done')
  })

  // Chinese/Japanese/Korean do not separate words with spaces, so two CJK
  // fragments must stay glued. (This case used to be titled "concatenates
  // without inserting a separator", which was true for every script and is
  // exactly what ran English words together.)
  it('appendText joins two CJK fragments without a space', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setInputText('你好')
    v.appendText('世界')
    expect(v.inputText.value).toBe('你好世界')
  })

  // Regression: the buffered engine emits one transcript per audio segment and
  // appendText glued them verbatim, so dictating into a box that already had
  // text produced "Please reviewthe diff" in English.
  it('appendText separates two English fragments with a space', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setInputText('Please review')
    v.appendText('the diff')
    expect(v.inputText.value).toBe('Please review the diff')
  })

  it('appendText adds no space when the transcript opens with punctuation', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setInputText('hello')
    v.appendText(', world')
    expect(v.inputText.value).toBe('hello, world')
  })

  it('appendText adds no leading space when the box is empty', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.appendText('hello')
    expect(v.inputText.value).toBe('hello')
  })

  it('appendText keeps the existing text byte-for-byte (no trim)', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setInputText('hello ')
    v.appendText('world')
    expect(v.inputText.value).toBe('hello world')
  })

  it('appendText ignores empty text', async () => {
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    v.setInputText('你好')
    v.appendText('')
    expect(v.inputText.value).toBe('你好')
  })

  it('toggle with denied mic returns to idle', async () => {
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockRejectedValue(new Error('denied')) },
    })
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.toggle()
    expect(v.state.value).toBe('idle')
    expect(v.error.value).toBeTruthy()
  })

  it('reports a clear error when mediaDevices is missing (insecure context)', async () => {
    vi.stubGlobal('navigator', {}) // no mediaDevices → non-secure context
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.toggle()
    expect(v.state.value).toBe('idle')
    expect(v.error.value).toContain('HTTPS')
  })

  it('refuses to record when no engine is configured', async () => {
    // Nothing selected means there is nowhere to send the audio. Recording a
    // clip that can only fail is worse than one clear sentence pointing at the
    // setting, and the microphone is never opened.
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: '' } }
    const getUserMedia = vi.fn()
    vi.stubGlobal('navigator', { mediaDevices: { getUserMedia } })

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    expect(getUserMedia).not.toHaveBeenCalled()
    expect(v.state.value).toBe('idle')
    expect(v.error.value).toBeTruthy()
  })

  it('non-streaming release stops media tracks and nulls the stream', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: ((e: { data: { size: number } }) => void) | null = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '识别结果' }),
    }))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    v.stop()
    // Wait for the actual completion, not for a side effect that now happens
    // earlier (stop() releases the mic before the transcription finishes).
    await vi.waitFor(() => expect(v.state.value).toBe('idle'))
    expect(track.stop).toHaveBeenCalled()
    expect(v.isRecording.value).toBe(false)
  })

  it('returns to idle after non-streaming completion so recording can start again', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '识别结果' }),
    }))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    v.stop()
    // After completion state must be back to idle so a new recording can start.
    await vi.waitFor(() => expect(v.state.value).toBe('idle'))
    expect(track.stop).toHaveBeenCalled()
    // A second toggle must proceed (call getUserMedia again), not early-return.
    await v.start()
    expect(navigator.mediaDevices.getUserMedia).toHaveBeenCalledTimes(2)
  })

  it('does not echo the previous recording into a new non-streaming transcription', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    const texts = ['first recording', 'second recording']
    let call = 0
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockImplementation(() =>
      Promise.resolve({ ok: true, json: async () => ({ text: texts[call++] }) })
    ))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()

    // Recording 1 → "first recording"
    await v.start()
    v.stop()
    await vi.waitFor(() => expect(v.inputText.value).toBe('first recording'))

    // Recording 2 → must be a fresh transcription, NOT "first recording\nsecond recording"
    await v.start()
    v.stop()
    await vi.waitFor(() => expect(v.inputText.value).toBe('second recording'))
    expect(v.inputText.value).not.toContain('first recording')
  })

  it('start(prefix) keeps the text already in the input box and appends to it', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockImplementation(() =>
      Promise.resolve({ ok: true, json: async () => ({ text: '识别结果' }) })
    ))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()

    // Dictation must append to what the user already typed, not replace it.
    await v.start('已输入的文字')
    v.stop()
    await vi.waitFor(() => expect(v.inputText.value).toBe('已输入的文字识别结果'))
  })

  // ── dictating into a real field (any input/textarea, not just the chat box) ──

  /** A focused textarea with its caret where the caller wants it. */
  function makeField(value: string, caret = value.length): HTMLTextAreaElement {
    // One composer per test: it is found by attribute, so a leftover from an
    // earlier case would be the one that answers.
    document.querySelectorAll('[data-voice-chat-input]').forEach((n) => n.remove())
    const el = document.createElement('textarea')
    el.value = value
    document.body.appendChild(el)
    el.focus()
    el.setSelectionRange(caret, caret)
    return el
  }

  /**
   * A visible-but-unfocused chat composer: the global shortcut's fallback
   * destination when no writable field holds the caret.
   */
  function makeComposer(value = ''): HTMLTextAreaElement {
    document.querySelectorAll('[data-voice-chat-input]').forEach((n) => n.remove())
    const el = document.createElement('textarea')
    el.setAttribute('data-voice-chat-input', '')
    el.value = value
    document.body.appendChild(el)
    el.getBoundingClientRect = () => ({
      width: 600, height: 40,
      top: 0, left: 0, right: 600, bottom: 40, x: 0, y: 0,
      toJSON: () => ({}),
    }) as DOMRect
    return el
  }

  it('startGlobal with no caret dictates into the visible chat composer', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()
    const el = makeComposer('已输入')
    // Nothing is focused — the exact situation that used to open the capsule.
    expect(document.activeElement).not.toBe(el)

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.startGlobal()
    // Field mode, anchored to the composer, not the capsule buffer.
    expect(v.mode.value).toBe('field')
    expect(v.targetEl.value).toBe(el)
    // The composer takes the caret too, so Enter sends right after dictation.
    expect(document.activeElement).toBe(el)
    // The words land in the box at its caret, on top of what was already typed.
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '再说一句' }) })
    expect(el.value).toBe('已输入再说一句')
    v.cancel()
    expect(el.value).toBe('已输入')
  })

  it('startGlobal still uses the capsule when the composer is off screen', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    // Another tab keeps the composer mounted but hidden (v-show → 0×0).
    const el = makeComposer()
    el.getBoundingClientRect = () => ({
      width: 0, height: 0,
      top: 0, left: 0, right: 0, bottom: 0, x: 0, y: 0,
      toJSON: () => ({}),
    }) as DOMRect
    stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.startGlobal()
    expect(v.mode.value).toBe('buffer')
    expect(v.targetEl.value).toBeNull()
    v.cancel()
    expect(el.value).toBe('')
  })

  it('a focused writable field still wins over the composer', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const focused = makeField('别处的文字', 2)
    makeComposer('')
    stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.startGlobal()
    expect(v.mode.value).toBe('field')
    expect(v.targetEl.value).toBe(focused)
    v.cancel()
    expect(focused.value).toBe('别处的文字')
  })

  it('does not announce 「已写入」 when the engine recognised nothing', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '' }),
    }))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const el = makeField('原有内容')

    await v.startAt(el)
    v.stop()
    await vi.waitFor(() => expect(v.state.value).toBe('idle'))
    // The field is untouched and the "已写入" pill is not shown: there is
    // nothing to confirm.
    expect(el.value).toBe('原有内容')
    expect(v.targetEl.value).toBeNull()
    el.remove()
  })

  it('drops a late transcript when the composer consumed the text (message sent)', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    // Hold the response until after the box has been cleared, matching the
    // real send (the POST is in flight when clearInput() runs).
    let resolveFetch!: (v: unknown) => void
    vi.stubGlobal('fetch', vi.fn(() => new Promise((resolve) => { resolveFetch = resolve })))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const el = makeField('请看一下这个改动')

    await v.startAt(el)
    v.stop()
    // The message went out: the composer cleared and released the take. The
    // transcript arriving afterwards is the same sentence the user just sent —
    // writing it back makes the sent message look like it returned as a draft.
    el.value = ''
    v.consumeTarget(el)
    resolveFetch({ ok: true, json: async () => ({ text: '听写' }) })

    await vi.waitFor(() => expect(v.state.value).toBe('idle'))
    expect(el.value).toBe('')
    el.remove()
  })

  it('a streaming final after the send does not resurrect the message', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const el = makeField('')

    await v.startAt(el)
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '请看一下这个改动' }) })
    expect(el.value).toBe('请看一下这个改动')

    // Released, then sent before the engine's final arrived.
    v.stop()
    el.value = ''
    v.consumeTarget(el)
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'done', final: '请看一下这个改动' }) })

    expect(el.value).toBe('')
    expect(v.state.value).toBe('idle')
    el.remove()
  })

  it('leaves a dictation in another field alone when the composer is consumed', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const editor = makeField('')
    const composer = makeField('')

    await v.startAt(editor)
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '继续' }) })

    // A chat message went out while the editor was the dictation target.
    v.consumeTarget(composer)
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '继续写' }) })
    expect(editor.value).toBe('继续写')
    expect(composer.value).toBe('')

    v.cancel()
    editor.remove()
    composer.remove()
  })

  it('re-anchors streaming partials after the field was cleared (no resurrected prefix)', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const el = makeField('请看一下这个改动')

    await v.startAt(el)
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())

    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '听写' }) })
    expect(el.value).toBe('请看一下这个改动听写')

    // The message was sent: the box is empty, so the next revision must land
    // alone instead of rebuilding the sent text in front of it.
    el.value = ''
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '听写' }) })
    expect(el.value).toBe('听写')

    v.cancel()
    el.remove()
  })

  it('writes into the field at the caret and keeps the text on both sides', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    const el = makeField('前后', 1) // caret between 前 and 后

    await v.startAt(el)
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())

    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '中间' }) })
    expect(el.value).toBe('前中间后')
    // The recognition context is the text in front of the caret, not the whole box.
    expect(JSON.parse(env.getWS()!.send.mock.calls[0][0] as string).context).toBe('前')

    v.cancel()
    // Cancelling takes the dictation back out and restores the caret.
    expect(el.value).toBe('前后')
    el.remove()
  })

  // ── streaming (PCM + AudioWorklet) ───────────────────────────────

  interface FakeWS {
    readyState: number
    onopen: (() => void) | null
    onmessage: ((e: { data: string }) => void) | null
    onerror: (() => void) | null
    onclose: (() => void) | null
    send: ReturnType<typeof vi.fn>
    close: ReturnType<typeof vi.fn>
  }

  /** Installs fake WebSocket / AudioContext / AudioWorkletNode globals. */
  function stubStreamingEnv(initialReadyState = 1) {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })

    let wsInstance: FakeWS | undefined
    vi.stubGlobal('WebSocket', class {
      static CONNECTING = 0
      static OPEN = 1
      readyState = initialReadyState
      onopen: (() => void) | null = null
      onmessage: ((e: { data: string }) => void) | null = null
      onerror: (() => void) | null = null
      onclose: (() => void) | null = null
      send = vi.fn()
      close = vi.fn()
      constructor() { wsInstance = this as unknown as FakeWS }
    })

    const workletNode = {
      port: {
        onmessage: null as ((e: { data: ArrayBuffer | string }) => void) | null,
        postMessage: vi.fn(),
      },
      connect: vi.fn(),
      disconnect: vi.fn(),
    }
    // The real worklet answers a `flush` on the same channel, one render quantum
    // later; the take waits for that before tearing the graph down.
    workletNode.port.postMessage.mockImplementation((msg: unknown) => {
      if (msg === 'flush') workletNode.port.onmessage?.({ data: 'flushed' })
    })
    vi.stubGlobal('AudioWorkletNode', class {
      port = workletNode.port
      connect = workletNode.connect
      disconnect = workletNode.disconnect
    })
    const source = { connect: vi.fn(), disconnect: vi.fn() }
    vi.stubGlobal('AudioContext', class {
      sampleRate = 16000
      destination = {}
      audioWorklet = { addModule: vi.fn().mockResolvedValue(undefined) }
      createMediaStreamSource = vi.fn(() => source)
      close = vi.fn().mockResolvedValue(undefined)
    })
    vi.stubGlobal('URL', Object.assign(URL, {
      createObjectURL: vi.fn(() => 'blob:worklet'),
      revokeObjectURL: vi.fn(),
    }))

    return {
      getWS: () => wsInstance,
      workletNode,
      track,
    }
  }

  it('streaming start sends a start frame with the PCM format and typed text as context', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start('帮我总结')
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())

    const first = JSON.parse(env.getWS()!.send.mock.calls[0][0] as string)
    expect(first.type).toBe('start')
    expect(first.sampleRate).toBe(16000)
    expect(first.channels).toBe(1)
    expect(first.bits).toBe(16)
    // The text already in the box becomes recognition context.
    expect(first.context).toBe('帮我总结')
    v.cancel()
  })

  it('streaming forwards PCM frames as binary and ends with an end control', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    // Loud enough to clear the voice gate: a frame of near-zero samples is
    // silence and is deliberately NOT forwarded (see the gate tests below).
    const frame = new Int16Array(160).fill(8000).buffer
    env.workletNode.port.onmessage!({ data: frame })
    expect(env.getWS()!.send).toHaveBeenCalledWith(frame)

    await v.stop()
    const last = env.getWS()!.send.mock.calls.at(-1)![0] as string
    expect(JSON.parse(last)).toEqual({ type: 'end' })
    // Releasing the button must also release the microphone.
    expect(env.track.stop).toHaveBeenCalled()
    v.cancel()
  })

  // One take has one hand-over. The overlay's stop button and the release that
  // precedes it both call stop() (the mouse leaves the send button on the way to
  // the pill), and a second pass used to flush the audio again and send a second
  // `end` to a socket the server had already answered.
  it('sends a single end when stop() is called twice for one take', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    await v.stop()
    expect(v.state.value).toBe('transcribing')
    const callsAfterFirst = env.getWS()!.send.mock.calls.length

    // The second call must be a no-op: same socket, nothing left to hand over.
    await v.stop()
    expect(env.getWS()!.send.mock.calls.length).toBe(callsAfterFirst)

    const ends = env.getWS()!.send.mock.calls
      .map((c) => c[0])
      .filter((payload) => payload === JSON.stringify({ type: 'end' }))
    expect(ends).toHaveLength(1)
    v.cancel()
  })

  // The graph used to be built only after the socket opened, so the handshake
  // sat in front of the microphone: the first ~150 ms of speech — most of a
  // two-character utterance — was never captured at all.
  it('captures while the socket is still connecting and sends that audio once it opens', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv(0) // CONNECTING

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    const frame = new Int16Array(160).fill(8000).buffer
    env.workletNode.port.onmessage!({ data: frame })
    // There is no socket to write to yet; the frame must not be dropped.
    expect(env.getWS()!.send).not.toHaveBeenCalled()

    env.getWS()!.readyState = 1
    env.getWS()!.onopen!()
    const sent = env.getWS()!.send.mock.calls.map((c) => c[0])
    expect(JSON.parse(sent[0] as string).type).toBe('start')
    expect(sent[1]).toBe(frame)
    v.cancel()
  })

  // The samples for the last syllable are still inside the device buffer and
  // the audio graph when the button comes up. Releasing used to tear the graph
  // down at once, which is what lost the ending; the engine's own end window is
  // the server's job and is not part of this wait.
  it('keeps capturing briefly after the release so the last syllable gets out', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    // Speech that has already been heard.
    env.workletNode.port.onmessage!({ data: new Int16Array(160).fill(8000).buffer })

    const stopping = v.stop()
    // The button still feels released at once, even though audio is arriving.
    expect(v.state.value).toBe('transcribing')
    expect(v.isRecording.value).toBe(false)

    // Audio that was still in the pipeline must reach the engine, and no `end`
    // may go out ahead of it.
    const tail = new Int16Array(160).fill(6000).buffer
    env.workletNode.port.onmessage!({ data: tail })
    expect(env.getWS()!.send).toHaveBeenCalledWith(tail)
    expect(env.getWS()!.send.mock.calls.map((c) => c[0]))
      .not.toContain(JSON.stringify({ type: 'end' }))

    await stopping

    // No frame may be forwarded after the end marker, the marker is the last
    // thing sent, and the graph is down.
    const last = env.getWS()!.send.mock.calls.at(-1)![0] as string
    expect(JSON.parse(last)).toEqual({ type: 'end' })
    expect(env.workletNode.port.onmessage).toBeNull()
    expect(env.workletNode.disconnect).toHaveBeenCalled()
    expect(env.track.stop).toHaveBeenCalled()
    v.cancel()
  })

  it('does not wait when the user paused before releasing', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    env.workletNode.port.onmessage!({ data: new Int16Array(160).fill(8000).buffer })
    // Deliberate real wait: this simulates the user pausing for a while before
    // releasing, so the 150ms pipeline slack (PIPELINE_SLACK_MS) has already
    // elapsed and stop() must not add another wait. A condition cannot express
    // "time has passed".
    await new Promise((resolve) => setTimeout(resolve, 400))

    const started = Date.now()
    await v.stop()
    // 150 ms of pipeline slack would show up here; a pause must not add it.
    expect(Date.now() - started).toBeLessThan(120)
    const last = env.getWS()!.send.mock.calls.at(-1)![0] as string
    expect(JSON.parse(last)).toEqual({ type: 'end' })
    v.cancel()
  })

  it('stop() while the socket is still connecting releases the mic without sending anything', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv(0) // CONNECTING

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    await v.stop()

    expect(env.track.stop).toHaveBeenCalled()

    // The socket opens only after the button was released: it must not send a
    // start frame, and the microphone is already closed.
    env.getWS()!.onopen!()
    expect(env.getWS()!.send).not.toHaveBeenCalled()
    expect(v.state.value).toBe('idle')
    expect(v.isRecording.value).toBe(false)
  })

  it('drops a silent PCM frame instead of sending it to the engine', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true }, voice_gate: true } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    const sendsBefore = env.getWS()!.send.mock.calls.length
    // Pure silence: not a single sample above the floor.
    env.workletNode.port.onmessage!({ data: new Int16Array(160).buffer })
    expect(env.getWS()!.send.mock.calls.length).toBe(sendsBefore)
    v.cancel()
  })

  it('forwards a silent frame when the voice gate is switched off', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true }, voice_gate: false } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))

    const frame = new Int16Array(160).buffer
    env.workletNode.port.onmessage!({ data: frame })
    expect(env.getWS()!.send).toHaveBeenCalledWith(frame)
    v.cancel()
  })

  it('opens the microphone with the configured preprocessing constraints', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = {
      stt: {
        provider: 'doubao',
        doubao: { streaming: true },
        mic_echo_cancel: true,
        mic_noise_suppress: false,
        mic_auto_gain: true,
      },
    }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    const constraints = (navigator.mediaDevices.getUserMedia as ReturnType<typeof vi.fn>).mock.calls[0][0]
    expect(constraints.audio.echoCancellation).toBe(true)
    expect(constraints.audio.noiseSuppression).toBe(false)
    expect(constraints.audio.autoGainControl).toBe(true)
    v.cancel()
    void env
  })

  // Each engine keeps its own streaming switch: turning it on for one must not
  // switch the other on. Doubao can decode PCM, so a shared flag would open a
  // recogniser socket here; reading doubao.streaming (false) must not.
  it('reads the streaming flag of the selected engine, not a shared one', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = {
      stt: {
        provider: 'doubao',
        // A stale shared switch left behind by the old layout: the engine's own
        // section says off, and that is what must win.
        streaming: true,
        doubao: { streaming: false },
        vllm: { streaming: true },
      },
    }

    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    const wsCtor = vi.fn()
    vi.stubGlobal('WebSocket', class {
      static CONNECTING = 0
      static OPEN = 1
      constructor() { wsCtor() }
    })
    vi.stubGlobal('AudioContext', class {
      createMediaStreamSource() { return { connect: vi.fn() } }
      createAnalyser() { return { fftSize: 0, frequencyBinCount: 0, getByteTimeDomainData: vi.fn(), connect: vi.fn() } }
      close() { return Promise.resolve() }
    })
    vi.stubGlobal('MediaRecorder', class {
      static isTypeSupported = () => false
      ondataavailable: unknown = null
      onstop: unknown = null
      constructor() {}
      start() {}
      stop() {}
    })

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    expect(wsCtor).not.toHaveBeenCalled()
    v.cancel()
  })

  it('uses MediaRecorder when the provider cannot decode PCM, even with streaming on', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm', vllm: { streaming: true } } }

    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    const wsCtor = vi.fn()
    vi.stubGlobal('WebSocket', class {
      static CONNECTING = 0
      static OPEN = 1
      constructor() { wsCtor() }
    })
    const audioCtor = vi.fn()
    vi.stubGlobal('AudioContext', class {
      constructor() { audioCtor() }
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'recording'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '识别结果' }),
    }))

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    // Raw PCM is only meaningful to an engine that decodes it; sending it to
    // Whisper makes every request fail.
    expect(wsCtor).not.toHaveBeenCalled()
    // An AudioContext IS created on this path — but for the level meter that
    // decides whether the clip has any speech, not for PCM streaming. What must
    // not happen is a recogniser socket.
    expect(audioCtor).toHaveBeenCalled()

    v.stop()
    await vi.waitFor(() => expect(v.inputText.value).toBe('识别结果'))
  })

  it('uses the PCM stream when the provider is doubao and streaming is on', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    expect(env.getWS()).toBeDefined()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))
    v.cancel()
  })

  it('uses the PCM stream when the provider is alibaba and streaming is on', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'alibaba', alibaba: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    expect(env.getWS()).toBeDefined()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))
    v.cancel()
  })

  it('uses the PCM stream when the provider is tencent and streaming is on', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'tencent', tencent: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()

    expect(env.getWS()).toBeDefined()
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))
    v.cancel()
  })

  it('uploads a WAV for tencent with streaming off (its whole-file API rejects WebM)', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'tencent', tencent: { streaming: false } } }
    const env = stubStreamingEnv()
    const fetchMock = vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '识别结果' }),
    })
    vi.stubGlobal('fetch', fetchMock)

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    await vi.waitFor(() => expect(env.workletNode.port.onmessage).toBeTypeOf('function'))
    // One 100 ms frame of speech (RMS well above the standard threshold).
    env.workletNode.port.onmessage!({ data: new Int16Array(1600).fill(1000).buffer })
    await v.stop()
    await vi.waitFor(() => expect(v.state.value).toBe('idle'))

    expect(fetchMock).toHaveBeenCalledTimes(1)
    const body = fetchMock.mock.calls[0][1].body as FormData
    const file = body.get('file') as File
    expect(file.name).toBe('recording.wav')
    expect(file.type).toBe('audio/wav')
    // 44-byte header + one 1600-sample (3200-byte) frame.
    expect(file.size).toBe(44 + 3200)
    expect(v.inputText.value).toBe('识别结果')
  })

  it('partial messages replace the transcript while keeping the typed prefix', async () => {
    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'doubao', doubao: { streaming: true } } }
    const env = stubStreamingEnv()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start('前缀')
    env.getWS()!.onopen!()
    await vi.waitFor(() => expect(env.getWS()!.send).toHaveBeenCalled())

    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '你好' }) })
    expect(v.inputText.value).toBe('前缀你好')
    // A later revision replaces rather than appends.
    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'partial', text: '你好世界' }) })
    expect(v.inputText.value).toBe('前缀你好世界')

    env.getWS()!.onmessage!({ data: JSON.stringify({ type: 'done', final: '你好世界。' }) })
    expect(v.inputText.value).toBe('前缀你好世界。')
    expect(v.state.value).toBe('idle')
  })

  it('uses fallback MediaRecorder construction when webm is unsupported', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    const ctor = vi.fn()
    vi.stubGlobal('MediaRecorder', class {
      state = 'inactive'
      ondataavailable = null
      onstop = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive' }
      constructor(_s: unknown, opts: unknown) {
        ctor(opts)
      }
      static isTypeSupported = vi.fn(() => false)
    })

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }
    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    expect(ctor).toHaveBeenCalledWith(undefined)
  })

  it('begin() stops read-aloud once the microphone is open (#778)', async () => {
    const track = { stop: vi.fn() }
    const stream = { getTracks: () => [track] }
    vi.stubGlobal('navigator', {
      mediaDevices: { getUserMedia: vi.fn().mockResolvedValue(stream) },
    })
    vi.stubGlobal('MediaRecorder', class {
      state = 'inactive'
      ondataavailable: unknown = null
      onstop: (() => void) | null = null
      start() { this.state = 'recording' }
      stop() { this.state = 'inactive'; this.onstop?.() }
      static isTypeSupported = vi.fn(() => true)
    })
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({ text: '识别结果' }),
    }))

    const { serverConfig } = await import('./useSettingsConfig')
    serverConfig.value = { stt: { provider: 'vllm' } }

    // Spy on the real closure function by wrapping the module export before
    // useVoiceInput binds to it.
    vi.doMock('./useAutoSpeech', async (importOriginal) => {
      const actual = await importOriginal<typeof import('./useAutoSpeech')>()
      return {
        ...actual,
        useAutoSpeech: () => {
          const real = actual.useAutoSpeech()
          return { ...real, stopAudio: stopSpy }
        },
      }
    })
    const stopSpy = vi.fn()

    const { useVoiceInput } = await import('./useVoiceInput')
    const v = useVoiceInput()
    await v.start()
    expect(stopSpy, 'begin() must call autoSpeech.stopAudio()').toHaveBeenCalledTimes(1)
    expect(v.isRecording.value).toBe(true)
    v.stop()
    await vi.waitFor(() => expect(v.state.value).toBe('idle'))
    vi.doUnmock('./useAutoSpeech')
  })
})
