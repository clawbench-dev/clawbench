import { describe, expect, it, vi, beforeEach } from 'vitest'
import { ref, nextTick } from 'vue'

/**
 * SSH tabs (P1). These pin the wiring that makes an SSH tab behave like a
 * remote shell rather than a local one:
 *
 *   1. the tab carries the kind it was seeded with (default: local);
 *   2. an SSH tab's WebSocket URL asks the server for kind=ssh, so a reconnect
 *      to a session that is GONE is refused instead of starting a local shell;
 *   3. the tab snapshot persists kind + target, so a project switch or reload
 *      reattaches to the SSH session instead of opening a local shell.
 */

const mockSessionStore: Array<{
  connectionState: ReturnType<typeof ref<string>>
  sessionId: ReturnType<typeof ref<string>>
  errorMessage: ReturnType<typeof ref<string>>
  errorCode: ReturnType<typeof ref<string>>
  currentCwd: ReturnType<typeof ref<string>>
  connect: ReturnType<typeof vi.fn>
  disconnect: ReturnType<typeof vi.fn>
  sendClose: ReturnType<typeof vi.fn>
  sendInput: ReturnType<typeof vi.fn>
  sendResize: ReturnType<typeof vi.fn>
  setCallbacks: ReturnType<typeof vi.fn>
}> = []

const wsUrlsSeen: string[] = []

vi.mock('@/composables/useTerminalSession', () => ({
  useTerminalSession: (getWsUrl: () => string) => {
    // The session composable calls getWsUrl when it builds the WS URL; here we
    // only need the builder's output for the tab's own kind.
    const session = {
      connectionState: ref('disconnected'),
      sessionId: ref(''),
      errorMessage: ref(''),
      errorCode: ref(''),
      currentCwd: ref(''),
      connect: vi.fn(async () => {
        wsUrlsSeen.push(getWsUrl())
      }),
      disconnect: vi.fn(),
      sendClose: vi.fn(),
      sendInput: vi.fn(),
      sendResize: vi.fn(),
      setCallbacks: vi.fn(),
      hasConnectedOnce: ref(false),
      wsOpen: ref(false),
      sendCommand: vi.fn(),
      sendReplayDone: vi.fn(),
      reset: vi.fn(),
    }
    mockSessionStore.push(session)
    return session
  },
}))

// jsdom has no real xterm renderer; stub the terminal so the tab can be built.
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    cols = 80
    rows = 24
    element = null
    textarea = null
    loadAddon = vi.fn()
    onData = vi.fn()
    onResize = vi.fn()
    onSelectionChange = vi.fn()
    attachCustomKeyEventHandler = vi.fn()
    dispose = vi.fn()
    focus = vi.fn()
    write = vi.fn()
    reset = vi.fn()
    open = vi.fn()
    options = {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit = vi.fn() } }))
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }))

import { useTerminalTabs } from '@/composables/useTerminalTabs'

const defaultErrorMessages = {
  shellStartFailed: 'shell',
  websocketFailed: 'ws',
  platformUnsupported: 'platform',
}

function makeManager(restore?: { tabs: Array<Record<string, unknown>>; activeIndex: number } | null) {
  const getWsUrl = (cwd?: string, cols?: number, rows?: number, kind?: 'local' | 'ssh') => {
    const params: string[] = []
    if (cwd) params.push(`cwd=${cwd}`)
    if (cols && cols > 0) params.push(`cols=${cols}`)
    if (rows && rows > 0) params.push(`rows=${rows}`)
    if (kind === 'ssh') params.push('kind=ssh')
    const q = params.length ? `?${params.join('&')}` : ''
    return `ws://localhost:8080/api/terminal/ws${q}`
  }
  return useTerminalTabs(getWsUrl, {
    fontSize: ref(14),
    getXtermTheme: () => ({}),
    errorMessages: defaultErrorMessages,
    toast: vi.fn(),
    restore: restore as never,
  })
}

beforeEach(() => {
  mockSessionStore.length = 0
  wsUrlsSeen.length = 0
})

describe('SSH tabs — kind on the tab', () => {
  it('defaults to a local tab', () => {
    const mgr = makeManager()
    const tab = mgr.createTab('/home/dev')
    expect(tab.kind).toBe('local')
    expect(tab.sshTarget).toBe('')
  })

  it('carries kind=ssh and the target when seeded as SSH', () => {
    const mgr = makeManager()
    const tab = mgr.createTab('', {
      sessionId: 'sess-1', title: 'dev@192.168.1.20', kind: 'ssh', sshTarget: 'dev@192.168.1.20',
    })
    expect(tab.kind).toBe('ssh')
    expect(tab.sshTarget).toBe('dev@192.168.1.20')
    expect(tab.sessionId).toBe('sess-1')
  })

  it('asks the server for kind=ssh in the WS URL of an SSH tab', async () => {
    const mgr = makeManager()
    const tab = mgr.createTab('', { kind: 'ssh', sessionId: 'sess-1' })
    await tab.session.connect()
    expect(wsUrlsSeen[0]).toContain('kind=ssh')
  })

  it('does NOT put kind=ssh in a local tab URL (unchanged behaviour)', async () => {
    const mgr = makeManager()
    const tab = mgr.createTab('/home/dev')
    await tab.session.connect()
    expect(wsUrlsSeen[0]).not.toContain('kind=ssh')
  })

  it('persists kind and target in the snapshot and restores them', () => {
    const mgr = makeManager()
    mgr.createTab('', { sessionId: 's1', title: 'dev@host', kind: 'ssh', sshTarget: 'dev@host' })
    mgr.createTab('/home/dev')
    const snap = mgr.snapshotTabs()

    expect(snap.tabs[0].kind).toBe('ssh')
    expect(snap.tabs[0].sshTarget).toBe('dev@host')
    // A local tab keeps the old record shape: no kind field at all.
    expect(snap.tabs[1].kind).toBeUndefined()

    const restored = makeManager(snap as never)
    expect(restored.tabs.value[0].kind).toBe('ssh')
    expect(restored.tabs.value[0].sshTarget).toBe('dev@host')
    expect(restored.tabs.value[1].kind).toBe('local')
  })

  it('a restored SSH tab still asks for kind=ssh after a project switch', async () => {
    const mgr = makeManager()
    mgr.createTab('', { sessionId: 's1', title: 'dev@host', kind: 'ssh', sshTarget: 'dev@host' })
    const snap = mgr.snapshotTabs()

    const restored = makeManager(snap as never)
    await restored.tabs.value[0].session.connect()
    expect(wsUrlsSeen[0]).toContain('kind=ssh')
  })
})

describe('SSH tabs — a record from an older build stays valid', () => {
  it('a saved tab without a kind restores as a local tab', () => {
    const restored = makeManager({
      tabs: [{ sessionId: 'old-1', cwd: '/home/dev', title: 'dev' }],
      activeIndex: 0,
    })
    expect(restored.tabs.value[0].kind).toBe('local')
  })
})

describe('serial tabs — title stays the mapping name', () => {
  it('a serial tab keeps its seeded title when the server reports a cwd', () => {
    const mgr = makeManager()
    const tab = mgr.createTab('', { sessionId: 's1', title: '串口测试', kind: 'serial' })
    const callbacks = mockSessionStore[0].setCallbacks.mock.calls[0][0] as {
      onStatus: (s: { running: boolean; cwd: string; sessionId?: string }) => void
    }
    callbacks.onStatus({ running: true, cwd: '/home/loadmin', sessionId: 's1' })
    expect(tab.title).toBe('串口测试')
  })

  it('a local tab still follows its cwd', () => {
    const mgr = makeManager()
    const tab = mgr.createTab('/home/loadmin')
    const callbacks = mockSessionStore[0].setCallbacks.mock.calls[0][0] as {
      onStatus: (s: { running: boolean; cwd: string; sessionId?: string }) => void
    }
    callbacks.onStatus({ running: true, cwd: '/tmp', sessionId: 's1' })
    expect(tab.title).toBe('tmp')
  })
})
