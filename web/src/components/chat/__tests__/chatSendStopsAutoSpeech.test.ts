import { describe, expect, it } from 'vitest'
import { readWebFile } from '@/testUtils/readWebFile'

/**
 * Wiring contract: sending a message stops the read-aloud that is playing.
 *
 * Issue #761: with auto-speech on, sending a new message while the previous
 * reply is still being read out loud left that reply talking. The new reply was
 * then appended to `autoQueue` (isBusy() was still true), so the user had to
 * sit through the old reply and heard two rounds overlap. Sending a message
 * means "the previous one is over".
 *
 * Source guard rather than a mount test: mounting ChatPanelContent pulls in the
 * whole chat tree (WS manager, store, session provider). The failure here is
 * silent — no throw, no toast, just the wrong audio — so a behavioural test of
 * the queue alone cannot see whether the panel ever calls the stop.
 */
const PANEL = readWebFile('src/components/chat/ChatPanelContent.vue').replace(/\r\n/g, '\n')

/** Source of a function, from its declaration to the next top-level `\n}`. */
function fnBody(decl: string): string {
  const start = PANEL.indexOf(decl)
  expect(start, `${decl} should exist in ChatPanelContent.vue`).toBeGreaterThanOrEqual(0)
  const end = PANEL.indexOf('\n}\n', start)
  expect(end, `${decl} should have a top-level closing brace`).toBeGreaterThan(start)
  return PANEL.slice(start, end)
}

// A local destructuring of `const autoSpeech = useAutoSpeech()` in an inner
// scope would shadow the panel-level one and bypass the wiring.
const LOCAL_SHIM = /const\s*\{[^}]*\bstopAudio\b[^}]*\}\s*=\s*autoSpeech\s*;?\s*\n\s*stopAudio\(\)/

describe('sendMessage stops read-aloud', () => {
  it('stops playback and clears the pending queue before dispatching the message', () => {
    const body = fnBody('async function sendMessage(text)')
    const stopAt = body.indexOf('autoSpeech.stopAudio()')
    expect(stopAt, 'sendMessage must call autoSpeech.stopAudio()').toBeGreaterThanOrEqual(0)
    expect(body, 'must call the panel-owned autoSpeech instance, not a shim').not.toMatch(LOCAL_SHIM)

    // Guarded sends (empty text, uploading file) are not "the user moved on" —
    // cutting playback there would stop the read-aloud for nothing. The stop
    // therefore has to sit AFTER those early returns.
    const uploadGuard = body.indexOf('return false')
    expect(uploadGuard, 'sendMessage should keep its validation guards').toBeGreaterThanOrEqual(0)
    expect(stopAt, 'stopAudio must run after the validation guards').toBeGreaterThan(uploadGuard)

    // 1. Composer send while the AI is generating (the enqueue branch).
    // 2. Composer send on an idle session (sendMessageNow goes out directly).
    // Both are the same user action and must both cut the old playback. Stop
    // once, before the split, so a future branch cannot forget it.
    const enqueueBranch = body.indexOf('await enqueueAndMaybeStart(')
    const directSend = body.indexOf('sendMessageNow(inputText')
    expect(enqueueBranch, 'the enqueue branch should exist').toBeGreaterThan(stopAt)
    expect(directSend, 'the direct-send branch should exist').toBeGreaterThan(stopAt)
  })

  it('does not cut playback on rejected sends', () => {
    const body = fnBody('async function sendMessage(text)')
    const uploadGuardLine = body.indexOf('chat.attach.uploading')
    expect(uploadGuardLine, 'the uploading-file guard should exist').toBeGreaterThanOrEqual(0)
    const stopAt = body.indexOf('autoSpeech.stopAudio()')
    expect(stopAt, 'stopAudio must come after the uploading-file guard').toBeGreaterThan(uploadGuardLine)
  })
})
