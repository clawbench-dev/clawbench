import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

const { mockLoadAgents, mockGetAgentAcpState, mockPatchAgentField, mockToastShow } =
  vi.hoisted(() => ({
    mockLoadAgents: vi.fn().mockResolvedValue(undefined),
    mockGetAgentAcpState: vi.fn(),
    mockPatchAgentField: vi.fn().mockResolvedValue(undefined),
    mockToastShow: vi.fn(),
  }))

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ loadAgents: mockLoadAgents }),
  getAgentAcpState: mockGetAgentAcpState,
}))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({ patchAgentField: mockPatchAgentField }),
}))

vi.mock('@/composables/useToast', () => ({
  useToast: () => ({ show: mockToastShow }),
}))

// The self-test composable is mocked so the assertions cover the WIRING
// (button → run(agentId) → rendered rows), not the HTTP layer.
const mockSelfTestRun = vi.fn().mockResolvedValue(undefined)
const mockSelfTestRunDeep = vi.fn().mockResolvedValue(undefined)
const mockSelfTestState = {
  testing: { value: false },
  result: { value: null as unknown },
  deepResult: { value: null as unknown },
  error: { value: '' },
}
vi.mock('@/composables/useAgentSelfTest', () => ({
  useAgentSelfTest: () => ({
    testing: mockSelfTestState.testing,
    result: mockSelfTestState.result,
    deepResult: mockSelfTestState.deepResult,
    error: mockSelfTestState.error,
    run: mockSelfTestRun,
    runDeep: mockSelfTestRunDeep,
    clear: vi.fn(),
  }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { close: 'Close', save: 'Save' },
      settings: {
        items: {
          agentAboutSection: 'About this agent',
          agentSessionCountLabel: 'Sessions',
          agentSessionCountDesc: 'Conversations using this agent',
          agentSessionCount: '{count} sessions',
          agentTaskCountLabel: 'Tasks',
          agentTaskCountDesc: 'Tasks using this agent',
          agentTaskCount: '{count} tasks',
          agentAcpCommand: 'ACP Command',
          agentAcpCommandDesc: 'The command that starts the ACP service',
          agentAcpCommandDescBuiltin: 'Provided by the built-in backend, so it is read-only here',
          agentAcpCommandWarning: 'The command runs with the server privileges',
          agentCapabilitiesTitle: 'AI backend capabilities',
          agentCapabilitiesIntro: 'Intro',
          agentCapabilitiesBackend: 'Backend',
          agentCapabilitiesCommand: 'ACP command',
          agentCapabilitiesSession: 'Session capabilities',
          agentCapabilitiesTransport: 'MCP transports',
          agentCapabilitiesLoad: 'Load existing sessions',
          agentCapabilitiesList: 'List sessions',
          agentCapabilitiesFork: 'Fork sessions',
          agentCapabilitiesDelete: 'Delete sessions',
          agentCapabilitiesSupported: 'Supported',
          agentCapabilitiesUnsupported: 'Not supported',
          agentCapabilitiesUnprobed: 'Not probed',
          agentCapabilitiesBuiltin: 'Built-in agent has none',
          agentSelfTestSection: 'Integration test',
          agentSelfTest: 'Run Integration Test',
          agentSelfTestRunning: 'Testing…',
          agentSelfTestDeep: 'Run a Real Turn',
          agentSelfTestDeepHint: 'Costs credit',
          agentSelfTestDeepReply: 'Reply: {reply}',
          agentSelfTestDeepMeta: 'transport {transport} · stop {stopReason} · {ms}ms',
          agentSelfTestSummary: '{passed} passed, {warned} warning(s), {failed} failed',
          agentSelfTestStatusOk: 'OK',
          agentSelfTestStatusWarn: 'WARN',
          agentSelfTestStatusFail: 'FAIL',
          agentSelfTestCheck: { enabled: 'Enabled', transport: 'Transport', acp_command: 'ACP command' },
        },
      },
    },
  },
})

const baseAgent = {
  id: 'a1',
  name: 'Claude',
  backend: 'claude',
  acpCommand: 'claude --acp',
  sessionCount: 3,
  taskCount: 2,
  backendHasSpec: true,
}

import AgentAboutDrawer from '@/components/settings/AgentAboutDrawer.vue'

function mountDrawer(overrides: Record<string, unknown> = {}) {
  return mount(AgentAboutDrawer, {
    props: { open: true, agent: { ...baseAgent, ...overrides } },
    global: { plugins: [i18n] },
  })
}

describe('AgentAboutDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSelfTestState.testing.value = false
    mockSelfTestState.result.value = null
    mockSelfTestState.deepResult.value = null
    mockSelfTestState.error.value = ''
    mockGetAgentAcpState.mockReturnValue(null)
  })

  afterEach(() => {
    document.body.querySelectorAll('.bs-overlay').forEach((el) => el.remove())
  })

  // ─── Usage counts ──────────────────────────────
  it('renders session and task counts from the agent record', () => {
    const w = mountDrawer()
    const text = document.body.textContent || ''
    expect(text).toContain('3 sessions')
    expect(text).toContain('2 tasks')
  })

  it('renders zero counts when the fields are absent', () => {
    mountDrawer({ sessionCount: undefined, taskCount: undefined })
    const text = document.body.textContent || ''
    expect(text).toContain('0 sessions')
    expect(text).toContain('0 tasks')
  })

  // The number alone cannot answer "which conversations?", and the answer spans
  // projects, so the row is a drill-down that leaves this sheet for the page.
  it('emits openSessions when the session row is clicked', async () => {
    const w = mountDrawer()
    const row = document.body.querySelector('[data-action="agent-sessions"]') as HTMLButtonElement
    expect(row).toBeTruthy()
    row.click()
    expect(w.emitted('openSessions')).toHaveLength(1)
  })

  // Tasks have their own page and no cross-project list, so this row must NOT
  // become clickable by accident.
  it('leaves the task count as a plain row', () => {
    mountDrawer()
    const row = document.body.querySelector('[data-role="agent-task-count"]')
    expect(row).toBeTruthy()
    expect(row!.tagName).toBe('DIV')
  })

  // ─── ACP command ──────────────────────────────

  it('renders a spec-backed agent\'s command as read-only text', () => {
    mountDrawer()
    const block = document.body.querySelector('[data-role="agent-acp-command"]')
    expect(block).toBeTruthy()
    expect(block!.textContent).toContain('claude --acp')
    // No input: discovery owns this column for a spec-backed agent, so an
    // editable field would silently revert on the next rescan.
    expect(document.body.querySelector('[data-role="acp-command-input"]')).toBeNull()
  })

  it('keeps a spec-less agent\'s command editable and saves it', async () => {
    const w = mountDrawer({ backend: 'custom-acp', backendHasSpec: false, acpCommand: 'trae acp' })
    const input = document.body.querySelector('[data-role="acp-command-input"]') as HTMLInputElement
    expect(input).toBeTruthy()

    input.value = 'trae acp --verbose'
    input.dispatchEvent(new Event('input'))
    await flushPromises()

    const save = document.body.querySelector('[data-action="acp-command-save"]') as HTMLButtonElement
    save.click()
    await flushPromises()
    expect(mockPatchAgentField).toHaveBeenCalledWith('a1', 'acp_command', 'trae acp --verbose')
    w.unmount()
  })

  it('keeps the command block for a custom agent whose command is empty', () => {
    // Without it there would be no way to make the agent runnable.
    mountDrawer({ backend: 'custom-acp', backendHasSpec: false, acpCommand: '' })
    expect(document.body.querySelector('[data-role="acp-command-input"]')).toBeTruthy()
  })

  it('hides the command block for an agent that has no command and no custom backend', () => {
    mountDrawer({ acpCommand: '' })
    expect(document.body.querySelector('[data-role="agent-acp-command"]')).toBeNull()
  })

  it('always shows the trust caution', () => {
    // The command runs with the server's privileges, so the caution has to be
    // readable BEFORE the user types anything.
    mountDrawer()
    expect(document.body.textContent).toContain('runs with the server privileges')
  })

  // ─── Capability snapshot ──────────────────────

  it('re-reads the snapshot when opened and renders it', async () => {
    // The page loaded a stale snapshot: fork not probed yet.
    mockGetAgentAcpState.mockReturnValue({
      loadSession: true,
      listSessions: true,
      forkSession: false,
      forkSessionProbed: false,
      deleteSession: false,
      deleteSessionProbed: true,
      mcpHTTP: true,
      mcpSSE: false,
    })
    // Opening the sheet forces a fresh /api/agents read; simulate the probe
    // having settled in the meantime.
    mockLoadAgents.mockImplementation(async () => {
      mockGetAgentAcpState.mockReturnValue({
        loadSession: true,
        listSessions: true,
        forkSession: true,
        forkSessionProbed: true,
        deleteSession: false,
        deleteSessionProbed: true,
        mcpHTTP: true,
        mcpSSE: false,
      })
    })

    mountDrawer()
    await flushPromises()

    expect(mockLoadAgents).toHaveBeenCalledWith(true)
    const status = (key: string) =>
      document.body.querySelector(`[data-capability="${key}"] .agent-caps__status`)?.textContent || ''
    // The fork bit must come from the refreshed snapshot, not the stale one.
    expect(status('fork')).toContain('Supported')
    expect(status('delete')).toContain('Not supported')
    expect(status('mcp-sse')).toContain('Not supported')
  })

  // ─── Integration self-test ────────────────────

  it('runs the self-test for the agent on screen', async () => {
    mountDrawer()
    const buttons = document.body.querySelectorAll('.agent-about__selftest-btn')
    expect(buttons.length).toBe(2)
    ;(buttons[0] as HTMLButtonElement).click()
    expect(mockSelfTestRun).toHaveBeenCalledWith('a1')
  })

  it('renders one row per check with its status label', async () => {
    mockSelfTestState.result.value = {
      agentId: 'a1',
      ok: false,
      passed: 1,
      warned: 1,
      failed: 1,
      checks: [
        { key: 'enabled', status: 'ok' },
        { key: 'transport', status: 'warn', detail: 'Effective transport: cli' },
        { key: 'acp_command', status: 'fail', detail: 'No models available' },
      ],
    }
    mountDrawer()
    await flushPromises()

    const rows = document.body.querySelectorAll('.agent-about__selftest-check')
    expect(rows).toHaveLength(3)
    expect(rows[0].querySelector('.agent-about__selftest-status')?.textContent).toBe('OK')
    expect(rows[1].querySelector('.agent-about__selftest-status')?.textContent).toBe('WARN')
    expect(rows[2].querySelector('.agent-about__selftest-status')?.textContent).toBe('FAIL')

    // The status class is what colours the label, so losing it would leave a
    // "FAIL" that looks identical to "OK".
    expect(rows[0].classList.contains('agent-about__selftest-check--ok')).toBe(true)
    expect(rows[1].classList.contains('agent-about__selftest-check--warn')).toBe(true)
    expect(rows[2].classList.contains('agent-about__selftest-check--fail')).toBe(true)
    expect(document.body.querySelector('.agent-about__selftest-result--fail')).toBeTruthy()
    expect(document.body.textContent).toContain('Effective transport: cli')
  })

  it('shows the request error when the self-test call fails', async () => {
    mockSelfTestState.error.value = 'Agent not found'
    mountDrawer()
    await flushPromises()
    expect(document.body.querySelector('.agent-about__selftest-error')?.textContent).toContain('Agent not found')
    expect(document.body.querySelector('.agent-about__selftest-result')).toBeNull()
  })

  it('shows the blocking checks alongside a REFUSED deep run', async () => {
    // A refusal populates `result` but never a successful deep result, so both
    // the error and the rows must be on screen together.
    mockSelfTestState.error.value = 'The configuration checks failed'
    mockSelfTestState.result.value = {
      agentId: 'a1', ok: false, passed: 1, warned: 0, failed: 1,
      checks: [{ key: 'acp_command', status: 'fail', detail: 'Executable "nope" was not found' }],
    }
    mountDrawer()
    await flushPromises()

    expect(document.body.querySelector('.agent-about__selftest-error')).toBeTruthy()
    expect(document.body.querySelector('.agent-about__selftest-result')?.textContent)
      .toContain('Executable "nope" was not found')
  })

  it('runs a real turn from the deep button', async () => {
    mountDrawer()
    const buttons = document.body.querySelectorAll('.agent-about__selftest-btn')
    ;(buttons[1] as HTMLButtonElement).click()
    expect(mockSelfTestRunDeep).toHaveBeenCalledWith('a1')
    // The cheap run must not also fire — the two are deliberately separate.
    expect(mockSelfTestRun).not.toHaveBeenCalled()
  })

  it('shows the model reply and turn metadata after a deep run', async () => {
    mockSelfTestState.deepResult.value = {
      reply: 'Hello! I am a mock ACP agent.',
      transport: 'acp-stdio',
      stopReason: 'end_turn',
      durationMs: 4123,
    }
    mountDrawer()
    await flushPromises()

    const deep = document.body.querySelector('.agent-about__selftest-deep')
    expect(deep).toBeTruthy()
    expect(deep!.textContent).toContain('Hello! I am a mock ACP agent.')
    expect(deep!.textContent).toContain('acp-stdio')
    expect(deep!.textContent).toContain('end_turn')
    expect(deep!.textContent).toContain('4123ms')
  })
})
