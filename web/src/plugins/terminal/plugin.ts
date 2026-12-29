import { SquareTerminal as TerminalIcon, SquareTerminal } from 'lucide-vue-next'
import { store } from '@/stores/app'
import { useTerminalStatus } from '@/composables/useTerminalStatus'
import type { DockPlugin } from '@/composables/dockPluginTypes'

const { platformSupported } = useTerminalStatus()

/**
 * Terminal.
 *
 * `available` is the HOST capability only (does this OS support a PTY). The
 * server feature switch is a separate axis (`/api/features` → featureDisabled):
 * gating availability on the runtime `enabled` flag conflated "switched off"
 * with "cannot run here", which greyed the row out and hid its switch with a
 * "needs Linux / macOS" reason after any device turned the feature off.
 *
 * `leaveWhenUnavailable` keeps the platform-unsupported case on the tab so the
 * panel can render its dedicated "unsupported" empty state.
 */
export default {
  id: 'terminal',
  order: 60,
  titleKey: 'terminal.title',
  descriptionKey: 'settings.dockPlugins.desc.terminal',
  group: 'project',
  closable: true,
  feature: 'terminal.enabled',
  capability: 'terminal',
  settingsCategory: 'terminal',
  icon: TerminalIcon,
  settingsPage: {
    group: 'dockModules',
    icon: SquareTerminal,
    kind: 'group',
  },
  badge: () => ({ count: store.state.terminalSessionCount }),
  available: () => platformSupported.value !== false,
  leaveWhenUnavailable: () => platformSupported.value !== false,
  unavailableReasonKey: 'settings.dockPlugins.unavailable.terminal',
  // Clicking the dock entry means "open a terminal", not "open the terminal at
  // the directory the file manager asked for" — the file manager's own
  // `open-terminal` action sets that request, and it must not leak into a later
  // plain click.
  onClick: (_host, extras) => extras.terminal.clearCwd(),
  panel: {
    load: () => import('@/components/terminal/TerminalPanelContent.vue'),
    props: (_host, extras) => ({
      requestedCwd: extras.terminal.requestedCwd,
      platformUnsupported: extras.terminal.platformUnsupported,
      pendingCommand: extras.terminal.pendingCommand,
      pendingSerial: extras.terminal.pendingSerial,
    }),
    on: (_host, extras) => ({
      'cwd-handled': extras.terminal.clearCwd,
      'command-handled': extras.terminal.clearCommand,
      'serial-handled': extras.terminal.clearSerial,
    }),
  },
} satisfies DockPlugin
