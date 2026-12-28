import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it } from 'vitest'

/**
 * SSH tab wiring in the terminal panel.
 *
 * These are orderings and gates with silent failure modes: get one wrong and
 * nothing errors — the user just gets a local shell where they asked for an
 * SSH one, or a button that does nothing on a remote tab.
 */
describe('SSH tabs — terminal panel wiring', () => {
  const vue = readFileSync(resolve(__dirname, '../TerminalPanelContent.vue'), 'utf8')
  const utils = readFileSync(resolve(__dirname, '../../../utils/terminalSessionUtils.ts'), 'utf8')
  const fontUtils = readFileSync(resolve(__dirname, '../../../utils/terminalFontUtils.ts'), 'utf8')

  it('the "+" button opens the add menu instead of creating a tab directly', () => {
    // Two `terminal-tab-add` buttons exist: one in the empty-state header and
    // one in the tabs bar. Assert on the tabs-bar button (the one that sits
    // before the "New-tab menu" comment) so the empty state's create button does
    // not leak into this slice.
    const tabBar = vue.indexOf('class="terminal-tab-bar"')
    const addBtn = vue.slice(
      vue.indexOf('class="terminal-tab-add"', tabBar),
      vue.indexOf('<!-- New-tab menu'),
    )
    expect(addBtn).toContain('@click="openAddMenu($event)"')
    expect(addBtn).not.toContain('@click="handleCreateTab"')
  })

  it('the add menu offers a local tab and an SSH connection', () => {
    const menu = vue.slice(vue.indexOf('<!-- New-tab menu'), vue.indexOf('<!-- SSH connect dialog'))
    expect(menu).toContain('data-action="new-local-tab"')
    expect(menu).toContain('data-action="new-ssh-tab"')
    expect(menu).toContain('@click="handleCreateTab"')
    expect(menu).toContain('@click="openSshDialog"')
  })

  it('mounts the SSH connect dialog and wires its connected event', () => {
    expect(vue).toContain('<SshConnectDialog')
    expect(vue).toContain('@connected="onSshConnected"')
    expect(vue).toContain("import SshConnectDialog from '@/components/terminal/SshConnectDialog.vue'")
  })

  it('creates an SSH tab with kind=ssh and the server session id', () => {
    // The tab creation moved into the shared openConnectedSessionTab helper
    // (SSH + serial + the connection-list menu all go through it); onSshConnected
    // delegates to it with kind='ssh'.
    const helper = vue.slice(
      vue.indexOf('async function openConnectedSessionTab'),
      vue.indexOf('// Tab three-dot menu'),
    )
    expect(helper).toContain("kind: 'ssh'")
    expect(helper).toContain('sessionId,')
    expect(helper).toContain("kind === 'ssh' ? { sshTarget: title }")
    const fn = vue.slice(vue.indexOf('async function onSshConnected'), vue.indexOf('// Tab three-dot menu'))
    expect(fn).toContain("openConnectedSessionTab('ssh', payload.sessionId, payload.title)")
  })

  it('asks the server for kind=ssh on the WS URL of an SSH tab only', () => {
    const fn = vue.slice(vue.indexOf('function getWsUrl'), vue.indexOf('// Theme'))
    expect(fn).toContain("if (kind === 'ssh') params.push('kind=ssh')")

    // The tab passes its kind through to the URL builder.
    const tabs = readFileSync(resolve(__dirname, '../../../composables/useTerminalTabs.ts'), 'utf8')
    expect(tabs).toContain('getWsUrl(resolvedCwd, term.cols, term.rows, kind)')
  })

  it('hides the open-current-dir button for SSH tabs as well as when probing is unsupported', () => {
    expect(vue).toContain("v-if=\"cwdProbeSupported === true && !isSshTab\"")
    expect(vue).toContain("const isSshTab = computed(() => activeTab.value?.kind === 'ssh')")
  })

  it('refuses drop-to-upload on an SSH tab (no local cwd to upload into)', () => {
    const fn = vue.slice(vue.indexOf('const terminalDropHandlers'), vue.indexOf('function openCurrentDirInFileManager'))
    expect(fn).toContain('if (isSshTab.value) return {}')
  })

  it('shows an SSH tab icon in the tab bar', () => {
    expect(vue).toContain("v-if=\"tab.kind === 'ssh'\" class=\"terminal-tab-kind\"")
  })

  it('maps ssh_* error codes to their own localized sentence in the error overlay', () => {
    expect(vue).toContain('const SSH_ERROR_KEYS')
    expect(vue).toContain('ssh_unreachable:')
    expect(vue).toContain('ssh_session_ended:')
    const fn = vue.slice(vue.indexOf('function getTabErrorMessage'), vue.indexOf('// Tab container ref management'))
    expect(fn).toContain('SSH_ERROR_KEYS[code]')
  })

  it('does not auto-reconnect after an SSH session has ended', () => {
    expect(utils).toContain("'ssh_session_ended'")
    // NO_RECONNECT_CODES is what useTerminalSession consults on an error frame.
    expect(utils).toMatch(/NO_RECONNECT_CODES = new Set\(\[[\s\S]*'ssh_session_ended'/)
  })

  it('does not offer the reconnect button for an ended SSH session', () => {
    expect(fontUtils).toContain("if (errorCode === 'ssh_session_ended') return false")
  })

  it('keeps the local tab menu path (a direct local tab) working from the empty state', () => {
    // The empty-state "create session" button calls handleCreateTab directly.
    expect(vue).toContain('data-action="create-first-tab" @click="handleCreateTab"')
  })
})

describe('SSH tabs — i18n keys reach the panel', () => {
  it('the panel references terminal.ssh* keys, not bare literals', () => {
    const vue = readFileSync(resolve(__dirname, '../TerminalPanelContent.vue'), 'utf8')
    expect(vue).toContain("t('terminal.sshMenuLabel')")
    expect(vue).toContain("t('terminal.localMenuLabel')")
    // The error-overlay map uses full i18n key paths.
    expect(vue).toContain("terminal.sshAuthFailed")
  })
})
