import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Wiring contract: starting a dictation stops the read-aloud (issue #778).
 *
 * #761 covered sending a text message and free-dialog has its own barge-in at
 * the VAD, but holding the global shortcut (F9) opened the microphone while the
 * previous reply kept playing — the user could not hear themselves over it, and
 * the speaker output leaked back into the microphone.
 *
 * Source guard rather than a mount test: the failure is silent (no throw, no
 * toast, just audio that keeps talking), and the audio engine carries
 * module-level state that a partly mocked instance cannot observe faithfully.
 */
const SOURCE = readWebFile('src/composables/useVoiceInput.ts')

/** Source of a function, from its declaration to the next top-level `\n  }`. */
function fnBody(decl: string): string {
  const start = SOURCE.indexOf(decl)
  expect(start, `${decl} should exist in useVoiceInput.ts`).toBeGreaterThanOrEqual(0)
  const end = SOURCE.indexOf('\n  }\n', start)
  expect(end, `${decl} should have a top-level closing brace`).toBeGreaterThan(start)
  return SOURCE.slice(start, end)
}

describe('starting dictation stops read-aloud', () => {
  it('begin() stops playback after the microphone opened and the take survives', () => {
    const body = fnBody('async function begin(')
    const stopAt = body.indexOf('useAutoSpeech().stopAudio()')
    expect(stopAt, 'begin() must call autoSpeech.stopAudio()').toBeGreaterThanOrEqual(0)

    // Only a take that actually records may cut the playback: pressing the key
    // and releasing it while the permission prompt is open must not.
    const openMicAt = body.indexOf('await acquireMic(')
    const releasedAt = body.indexOf('if (stopRequested || cancelled)')
    expect(openMicAt, 'begin() should open the microphone').toBeGreaterThanOrEqual(0)
    expect(releasedAt, 'begin() should check for a release during the wait').toBeGreaterThanOrEqual(0)
    expect(stopAt, 'stopAudio must come after the microphone opened').toBeGreaterThan(openMicAt)
    expect(stopAt, 'a released take must not cut the playback').toBeGreaterThan(releasedAt)

    // Still armed (not cancelled) by the time it stops: silence here would mean
    // stopping for a take that will never record.
    const before = body.slice(0, stopAt)
    expect(before, 'the take must not be cancelled before stopAudio').not.toMatch(/\bcancelled\s*=\s*true/)
  })

  it('every entry point goes through begin()', () => {
    // The four public starts (toggle/toggleAt are the button gestures); a new
    // one that bypasses begin() would open the microphone without the stop.
    const goesThroughBegin = (body: string) => /await (begin|start|startAt)\(/u.test(body) || /\bstartAt\(el\)/.test(body)
    for (const decl of [
      'async function start(',
      'async function startAt(',
      'async function startGlobal(',
      'async function toggle(',
      'async function toggleAt(',
    ]) {
      expect(goesThroughBegin(fnBody(decl)), `${decl} must delegate to begin()`).toBe(true)
    }
  })
})
