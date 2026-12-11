import { describe, expect, it } from 'vitest'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

/**
 * The auth_required banner's "run in terminal" action.
 *
 * The panel itself cannot be mounted in jsdom (xterm + ResizeObserver), so this
 * pins the parts that would silently break the feature:
 *   - the command must wait for a connected shell (`sendInput` drops otherwise);
 *   - the request must be flushed when the panel mounts already active, and
 *     when it becomes active after the click;
 *   - the hand-off must be cleared once spent, or it replays on next open.
 */
const read = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')
const panel = read('../terminal/TerminalPanelContent.vue')

describe('terminal pending command hand-off', () => {
  it('accepts the command as a prop and reports it spent', () => {
    expect(panel).toMatch(/pendingCommand\?:\s*string \| null/)
    expect(panel).toMatch(/'command-handled':\s*\[\]/)
  })

  it('never types the command before the shell is connected', () => {
    // inputToTerminal() appends the newline; it must only run behind the
    // connection check, never on a raw sendInput().
    expect(panel).toMatch(/if \(await waitForConnected\(tab\)\) inputToTerminal\(command\)/)
    expect(panel).not.toMatch(/sendInput\(props\.pendingCommand/)
  })

  it('always opens a new tab instead of typing into the active one', () => {
    // The active tab may have a foreground process; a fresh tab guarantees a
    // prompt. Reusing it would feed the login command to that process.
    expect(panel).toMatch(/const tab = tabManager\.createTab\(\)/)
    expect(panel).not.toMatch(/let tab = activeTab\.value/)
  })

  it('flushes both on mount and when the panel becomes active', () => {
    expect(panel).toMatch(/void runPendingCommand\(\)/)
    expect(panel).toMatch(/\[\(\) => props\.pendingCommand, \(\) => props\.active\]/)
  })

  it('clears the hand-off even when it could not run', () => {
    // The emit lives in `finally`: a failed connection must not leave the
    // request armed for the next activation.
    expect(panel).toMatch(/finally \{[\s\S]{0,200}emit\('command-handled'\)/)
  })
})
