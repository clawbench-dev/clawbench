import { describe, expect, it, vi } from 'vitest'

vi.mock('@/stores/app', () => ({
  store: { state: { terminalSessionCount: 0 } },
}))

vi.mock('@/composables/useTerminalStatus', () => ({
  useTerminalStatus: () => ({
    terminalRuntimeEnabled: { value: true },
    platformSupported: { value: true },
  }),
}))

import plugin from '@/plugins/terminal/plugin'

const host = {
  projectPath: '/proj',
  isWideScreen: true,
  openFile: vi.fn(),
  openSettingsCategory: vi.fn(),
  openTab: vi.fn(),
}

/**
 * The auth_required banner hands the login command to the terminal panel
 * through the plugin contract, so this pins both directions: the prop that
 * carries it down and the event that clears it once sent.
 */
describe('terminal dock plugin — command hand-off', () => {
  it('forwards pendingCommand and clears it on command-handled', () => {
    const clearCommand = vi.fn()
    const extras = {
      terminal: {
        requestedCwd: null,
        clearCwd: vi.fn(),
        pendingCommand: 'cmdc login',
        clearCommand,
        platformUnsupported: false,
      },
    }

    const props = plugin.panel.props(host as never, extras as never)
    expect(props.pendingCommand).toBe('cmdc login')

    const on = plugin.panel.on(host as never, extras as never)
    expect(on['command-handled']).toBe(clearCommand)
  })
})
