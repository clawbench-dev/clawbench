import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import VoiceOverlay from '../VoiceOverlay.vue'
import i18n from '@/i18n'
import { useVoiceInput } from '@/composables/useVoiceInput'
import { serverConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'

/**
 * Dictating into ANOTHER application (desktop shell, Windows).
 *
 * The shell owns the OS-level hotkey and types the transcript into whatever
 * window has focus, so the page's only job is: answer the shell's toggle with
 * the existing voice pipeline, and hand the finished text over instead of
 * writing it into one of our own fields. That hand-over is what these cases
 * pin — if it regresses, dictated words land in ClawBench's composer while the
 * user is typing in Notepad.
 */
describe('VoiceOverlay — cross-application dictation', () => {
  let wrapper: ReturnType<typeof mount> | null = null
  const sendText = vi.fn(async () => ({ ok: true as boolean }))
  const setPhase = vi.fn()

  beforeEach(() => {
    serverConfig.value = { stt: { provider: 'vllm' } }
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
      json: async () => ({ text: '打进别的程序' }),
    }))
    // The desktop shell's bridge: the overlay reports the take phase and hands
    // the transcript over through these two.
    sendText.mockClear()
    setPhase.mockClear()
    vi.stubGlobal('ClawBenchNative', {
      isNativeApp: () => true,
      isDesktopApp: () => true,
      getHostPlatform: () => 'electron',
      sendCrossAppVoiceText: sendText,
      setCrossAppVoicePhase: setPhase,
    })
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = null
    useToast().dismiss()
    document.body.innerHTML = ''
    vi.unstubAllGlobals()
  })

  function mountOverlay() {
    wrapper = mount(VoiceOverlay, { global: { plugins: [i18n] }, attachTo: document.body })
    return wrapper
  }

  /** The shell pressed the OS-level hotkey while another app had focus. */
  function shellHotkey(phase: 'toggle' | 'inApp' = 'toggle') {
    window.dispatchEvent(new CustomEvent('clawbench-voice-hotkey', { detail: { phase } }))
  }

  it('starts a take on the shell toggle and hands the text over instead of writing a field', async () => {
    mountOverlay()
    // A focused field of ours must NOT receive the words: the user is typing
    // somewhere else, and the shell is the one typing.
    const el = document.createElement('textarea')
    el.value = '原样'
    document.body.appendChild(el)
    el.focus()

    shellHotkey('toggle')
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))

    // The OS reports only the press, so the same event ends the take.
    shellHotkey('toggle')
    await vi.waitFor(() => expect(sendText).toHaveBeenCalledWith('打进别的程序'))
    expect(el.value).toBe('原样')
  })

  it('reports the take phase so the pill over the other window can show it', async () => {
    mountOverlay()
    shellHotkey('toggle')
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))
    expect(setPhase).toHaveBeenCalledWith('recording')

    shellHotkey('toggle')
    await vi.waitFor(() => expect(setPhase).toHaveBeenLastCalledWith('idle'))
  })

  it('keeps the words in the capsule when the shell refuses to type them', async () => {
    // The user alt-tabbed back into ClawBench while speaking, so the shell
    // refuses — the transcript must stay somewhere copyable.
    sendText.mockResolvedValueOnce({ ok: false })
    mountOverlay()
    shellHotkey('toggle')
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))
    shellHotkey('toggle')

    await vi.waitFor(() => expect(useVoiceInput().draftPending.value).toBe(true))
    expect(useVoiceInput().inputText.value).toBe('打进别的程序')
  })

  it('does not report a pill for an ordinary in-app dictation', async () => {
    // An in-app take already has its own pill/capsule on screen; a second
    // indicator over another window would be noise.
    mountOverlay()
    window.dispatchEvent(new KeyboardEvent('keydown', { code: 'F9', key: 'F9' }))
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))
    expect(setPhase).not.toHaveBeenCalledWith('recording')
  })

  it('treats the one press right after focus returns as an in-app take', async () => {
    // The OS key was still bound for that press, so the page never saw the key
    // itself; it must still dictate (into the field), not do nothing.
    mountOverlay()
    const el = document.createElement('textarea')
    el.value = ''
    document.body.appendChild(el)
    el.focus()

    shellHotkey('inApp')
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))
    window.dispatchEvent(new KeyboardEvent('keyup', { code: 'F9', key: 'F9' }))

    await vi.waitFor(() => expect(el.value).toBe('打进别的程序'))
    expect(sendText).not.toHaveBeenCalled()
  })

  it('opens the microphone once when toggles arrive while it is still opening', async () => {
    // A held global key used to arrive as a ~30/s stream of toggles. While
    // getUserMedia is pending the state is still 'idle', so each one started
    // another capture — dozens of live microphones, and the page froze.
    let release!: (s: unknown) => void
    const opened = new Promise((resolve) => { release = resolve })
    const getUserMedia = vi.fn().mockReturnValue(opened)
    const nav = navigator as unknown as { mediaDevices: { getUserMedia: unknown } }
    nav.mediaDevices.getUserMedia = getUserMedia
    mountOverlay()

    shellHotkey('toggle')
    shellHotkey('toggle')
    shellHotkey('toggle')
    await Promise.resolve()
    expect(getUserMedia).toHaveBeenCalledTimes(1)

    release({ getTracks: () => [{ stop: vi.fn() }] })
    await vi.waitFor(() => expect(useVoiceInput().state.value).toBe('recording'))
    expect(getUserMedia).toHaveBeenCalledTimes(1)
    useVoiceInput().cancel()
  })
})
