import { describe, expect, it } from 'vitest'
import { decideModelInitFailure, modelInitFailureKey } from '../modelInitNotice'

describe('modelInitFailureKey', () => {
  it('is empty without a reason', () => {
    expect(modelInitFailureKey('a', '', 1)).toBe('')
  })

  it('scopes the reason to the agent', () => {
    expect(modelInitFailureKey('a', 'boom', 1)).not.toBe(modelInitFailureKey('b', 'boom', 1))
  })

  it('scopes the reason to one attempt', () => {
    expect(modelInitFailureKey('a', 'boom', 1)).not.toBe(modelInitFailureKey('a', 'boom', 2))
  })
})

describe('decideModelInitFailure', () => {
  it('shows a settled reason', () => {
    const d = decideModelInitFailure({
      agentId: 'a', pending: false, reason: 'boom', attempt: 1, dismissedKey: '',
    })
    expect(d.show).toBe('boom')
  })

  it('never shows anything while a probe is running', () => {
    const d = decideModelInitFailure({
      agentId: 'a', pending: true, reason: 'boom', attempt: 1, dismissedKey: '',
    })
    expect(d.show).toBe('')
  })

  it('keeps a dismissed verdict hidden for the same attempt', () => {
    const d = decideModelInitFailure({
      agentId: 'a', pending: false, reason: 'boom', attempt: 1, dismissedKey: 'a|1|boom',
    })
    expect(d.show).toBe('')
  })

  it('clears the notice once the attempt settles cleanly', () => {
    const d = decideModelInitFailure({
      agentId: 'a', pending: false, reason: '', attempt: 1, dismissedKey: 'a|1|boom',
    })
    expect(d.show).toBe('')
  })

  it('ignores an empty agent id', () => {
    const d = decideModelInitFailure({
      agentId: '', pending: false, reason: 'boom', attempt: 1, dismissedKey: '',
    })
    expect(d.show).toBe('')
  })

  // The bug this guards: the dismissal was remembered across attempts, so a
  // retry that failed with the SAME message (auth errors are deterministic)
  // produced no notice at all — the user saw the mask lift and nothing else.
  it('re-shows the same reason after a new attempt starts', () => {
    // Attempt 1 failed and was dismissed.
    const dismissed = decideModelInitFailure({
      agentId: 'a', pending: false, reason: 'boom', attempt: 1, dismissedKey: '',
    })
    expect(dismissed.show).toBe('boom')

    // Attempt 2 starts: the dismissal must be forgotten.
    const started = decideModelInitFailure({
      agentId: 'a', pending: true, reason: 'boom', attempt: 2,
      dismissedKey: modelInitFailureKey('a', 'boom', 1),
    })
    expect(started.dismissedKey).toBe('')

    // Attempt 2 fails the same way: it must be reported again.
    const failedAgain = decideModelInitFailure({
      agentId: 'a', pending: false, reason: 'boom', attempt: 2, dismissedKey: started.dismissedKey,
    })
    expect(failedAgain.show).toBe('boom')
  })

  // The fast-failure case: the probe died before the client ever saw
  // `pending=true`, so nothing cleared the dismissal. The attempt counter in
  // the key is what still makes the second identical failure visible.
  it('re-shows the same reason when the new attempt was never observed as pending', () => {
    const d = decideModelInitFailure({
      agentId: 'a', pending: false, reason: 'boom', attempt: 2,
      dismissedKey: modelInitFailureKey('a', 'boom', 1),
    })
    expect(d.show).toBe('boom')
  })
})
