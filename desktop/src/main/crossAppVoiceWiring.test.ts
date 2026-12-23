import { describe, it, expect } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * Wiring guards for cross-application voice dictation.
 *
 * `crossAppVoice.ts` imports `electron` at module scope, so no unit test can
 * load it (the same constraint `floatingWiring.test.ts` documents). Its failure
 * modes are all silent: a bridge method under a different name is a switch that
 * does nothing, a preload that never forwards the channel means the global key
 * fires into the void, and a resource missing from `electron-builder.yml` makes
 * the pill load fail only in the packaged build.
 *
 * The decisions themselves are covered by `crossAppVoicePolicy.test.ts`; this
 * file asserts that the pieces are connected.
 */

const repoRoot = resolve(__dirname, '../../..')

function readRepoFile(rel: string): string {
  return readFileSync(resolve(repoRoot, rel), 'utf8')
}

const PRELOAD = 'desktop/src/preload/index.ts'
const MAIN = 'desktop/src/main/crossAppVoice.ts'
const INDEX = 'desktop/src/main/index.ts'
const BUILDER = 'desktop/electron-builder.yml'
const NATIVE_CONTRACT = 'web/src/utils/clawbenchNative.ts'
const SETTINGS_MAP = 'web/src/components/settings/settingsFieldMap.ts'
const SETTINGS_CONFIG = 'web/src/composables/useSettingsConfig.ts'
const OVERLAY = 'web/src/components/voice/VoiceOverlay.vue'
const VOICE_INPUT = 'web/src/composables/useVoiceInput.ts'
const PILL_HTML = 'desktop/assets/dictation.html'

describe('the shell registers and releases the global key', () => {
  it('is registered at startup and released on quit', () => {
    const index = readRepoFile(INDEX)
    expect(index).toContain('registerCrossAppVoice(ipcMain)')
    expect(index).toContain('unregisterCrossAppVoice()')
  })

  it('binds the key only while another window has focus', () => {
    // An OS-level capture while our own window is focused swallows the key
    // before the page's listener sees it — the in-app dictation would break.
    const main = readRepoFile(MAIN)
    expect(main).toContain("win.on('focus'")
    expect(main).toContain("win.on('blur'")
    expect(main).toContain('mainFocused: mainFocused()')
  })

  it('releases the key when the feature is switched off', () => {
    const main = readRepoFile(MAIN)
    expect(main).toContain('releaseAccelerator()')
    expect(main).toContain("phase: 'stop'")
  })
})

describe('the renderer and the shell speak the same channels', () => {
  it('the preload forwards the hotkey and the refusal as window events', () => {
    const preload = readRepoFile(PRELOAD)
    // Same CustomEvent convention as every other main → renderer push: the
    // renderer listens on the window, never on IPC directly.
    expect(preload).toContain("ipcRenderer.on('clawbench-voice-hotkey'")
    expect(preload).toContain("new CustomEvent('clawbench-voice-hotkey'")
    expect(preload).toContain("ipcRenderer.on('clawbench-voice-global-failed'")
    expect(preload).toContain("new CustomEvent('clawbench-voice-global-failed'")
  })

  it('the preload exposes every bridge member the web app calls', () => {
    const preload = readRepoFile(PRELOAD)
    for (const member of [
      'setCrossAppVoiceEnabled',
      'setCrossAppVoiceShortcut',
      'getCrossAppVoiceState',
      'sendCrossAppVoiceText',
      'setCrossAppVoicePhase',
    ]) {
      expect(preload, `${member} must exist in the preload`).toContain(`${member}:`)
    }
    for (const channel of [
      'native:cross-app-voice-enabled-set',
      'native:cross-app-voice-shortcut-set',
      'native:cross-app-voice-state-get',
      'native:cross-app-voice-text',
      'native:cross-app-voice-phase',
    ]) {
      expect(preload, channel).toContain(channel)
      expect(readRepoFile(MAIN), channel).toContain(channel)
    }
  })

  it('the web app declares the members on the shared bridge contract', () => {
    const contract = readRepoFile(NATIVE_CONTRACT)
    expect(contract).toMatch(/setCrossAppVoiceEnabled\?\(/)
    expect(contract).toMatch(/setCrossAppVoiceShortcut\?\(/)
    expect(contract).toMatch(/sendCrossAppVoiceText\?\(/)
    expect(contract).toMatch(/setCrossAppVoicePhase\?\(/)
  })

  it('the overlay answers the shell hotkey with the existing voice pipeline', () => {
    const overlay = readRepoFile(OVERLAY)
    // The transcript is typed by the shell, so the take must run in external
    // mode — otherwise the words would land in ClawBench's own composer.
    expect(overlay).toContain("'clawbench-voice-hotkey'")
    expect(overlay).toContain('startExternal()')
    // The global key is a toggle (the OS reports only the press), so the same
    // event has to be able to stop a running take.
    expect(overlay).toContain('void stop()')
  })

  it('the one press that lands right after focus returns is an in-app take', () => {
    // The OS key is still bound for that press, so the page never saw the key
    // itself; without this branch the press would do nothing at all.
    const main = readRepoFile(MAIN)
    expect(main).toContain("phase: 'inApp'")
    expect(readRepoFile(OVERLAY)).toContain("phase === 'inApp'")
  })

  it('the overlay reports the take phase so the pill can show it', () => {
    const overlay = readRepoFile(OVERLAY)
    expect(overlay).toContain('setCrossAppVoicePhase')
    expect(overlay).toContain("m === 'external'")
  })

  it('an external take hands the transcript to the shell instead of the capsule', () => {
    const voice = readRepoFile(VOICE_INPUT)
    expect(voice).toContain("'external'")
    expect(voice).toContain('sendCrossAppVoiceText')
    // A refusal must not lose the words: they stay in the capsule to be copied.
    expect(voice).toContain('keepAsDraft')
  })
})

describe('the feature has a reachable on/off switch', () => {
  it('the settings row is a local switch on the speech-recognition page', () => {
    const map = readRepoFile(SETTINGS_MAP)
    const row = map.match(/\{[^{}]*key:\s*'crossAppVoice'[^{}]*\}/)
    expect(row, 'crossAppVoice row not found in settingsFieldMap').not.toBeNull()
    expect(row![0]).toContain("type: 'switch'")
    expect(row![0]).toContain("source: 'local'")
    // Not androidOnly / appOnly: the row is a property of the desktop shell,
    // and the browser shows it (the shell answers 'unsupported' there).
    expect(row![0]).not.toContain('androidOnly')
    expect(row![0]).not.toContain('appOnly')
  })

  it('the switch writes to the shell, and a refusal is surfaced', () => {
    const config = readRepoFile(SETTINGS_CONFIG)
    expect(config).toContain('setCrossAppVoiceEnabled')
    expect(config).toContain('crossAppVoiceUnsupported')
    expect(config).toContain('crossAppVoice: false')
  })

  it('the configured recording shortcut is mirrored to the shell', () => {
    const config = readRepoFile(SETTINGS_CONFIG)
    expect(config).toContain('syncCrossAppVoiceToNative')
    expect(config).toContain('setCrossAppVoiceShortcut')
    // Changing the binding in the panel has to reach the shell too, not only
    // the next page load.
    expect(readRepoFile(SETTINGS_MAP)).toContain('setCrossAppVoiceShortcut')
  })
})

describe('the pill ships with the app', () => {
  it('is listed as an extraResource', () => {
    const builder = readRepoFile(BUILDER)
    expect(builder).toContain('from: assets/dictation.html')
    expect(builder).toContain('to: dictation.html')
  })

  it('its document and preload are self-contained', () => {
    const html = readRepoFile(PILL_HTML)
    // No remote content, no forms, no navigation — it floats over another
    // application's window.
    expect(html).toContain("default-src 'none'")
    expect(html).toContain('DictationHost')
    // The pill reports readiness: the window is created by the first hotkey
    // press, so the first state push can land before the document is up.
    expect(html).toContain('host.ready()')
    expect(readRepoFile('desktop/src/preload/dictation.ts')).toContain("ipcRenderer.send('dictation:ready')")
  })

  it('the shell accepts the pill readiness handshake', () => {
    expect(readRepoFile(MAIN)).toContain("ipcMain.on('dictation:ready'")
  })
})
