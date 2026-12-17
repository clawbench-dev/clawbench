import { describe, expect, it, beforeEach } from 'vitest'
import {
  useSessionIdentity,
  reconcileThinkingEffort,
  updateThinkingEffortState,
  clearThinkingEffortState,
  currentAgentId,
  currentModelId,
} from '@/composables/useSessionIdentity.ts'
import { resetAgents, useAgents } from '@/composables/useAgents.ts'

/**
 * Issue #552 — the effort shown in the chat must be what the next turn will
 * actually run, not whatever the agent reported for itself.
 *
 * Two inputs compete:
 *   1. the agent's configured DEFAULT (Settings / the drawer's star),
 *   2. the agent's own per-model default (OpenCode says "low" for most),
 *   3. the user's explicit pick for THIS session (userPicked=true).
 *
 * The rule under test: (3) wins when present; otherwise (1) beats (2). Before
 * the fix (2) was treated as (3), so a session could never leave the agent's
 * low default and the configured preference never applied.
 *
 * What is deliberately NOT an input any more: a level chosen in ANOTHER
 * conversation. That pick belongs to its own session, and remembering it on the
 * agent is what made "I changed one chat and every other chat changed too".
 */

function installAgent(preferred?: string) {
  const agents = useAgents()
  resetAgents()
  // The agent list is populated from the server in production; here we inject
  // the exact fields the lookup reads.
  ;(agents.agents as unknown as { value: Array<Record<string, unknown>> }).value = [{
    id: 'opencode',
    name: 'OpenCode',
    backend: 'opencode',
    models: [],
    thinkingEffort: '',
    preferredThinkingEffort: preferred || '',
  }]
}

beforeEach(() => {
  clearThinkingEffortState()
  currentAgentId.value = 'opencode'
  currentModelId.value = 'glm-5.3'
})

describe('reconcileThinkingEffort', () => {
  it('adopts the agent-reported level when there is no configured default', () => {
    installAgent()
    reconcileThinkingEffort('low', [{ id: 'low', name: 'Low' }, { id: 'max', name: 'Max' }], 'opencode', 'glm-5.3', false)
    const { currentThinkingEffort } = useSessionIdentity()
    expect(currentThinkingEffort.value).toBe('low')
  })

  it('prefers the agent default over the level the agent reports for itself', () => {
    installAgent('max')
    reconcileThinkingEffort('low', [{ id: 'low', name: 'Low' }, { id: 'max', name: 'Max' }], 'opencode', 'glm-5.3', false)
    const { currentThinkingEffort, currentThinkingEffortName } = useSessionIdentity()
    expect(currentThinkingEffort.value).toBe('max')
    expect(currentThinkingEffortName.value).toBe('Max')
  })

  it('lets an explicit session pick win over everything', () => {
    installAgent('max')
    reconcileThinkingEffort('medium', [{ id: 'medium', name: 'Medium' }, { id: 'max', name: 'Max' }], 'opencode', 'glm-5.3', true)
    const { currentThinkingEffort } = useSessionIdentity()
    expect(currentThinkingEffort.value).toBe('medium',
      'a user pick recorded for this session is authoritative')
  })

  it('still resolves the display name for an explicit pick with no level list', () => {
    installAgent()
    updateThinkingEffortState('high', [])
    reconcileThinkingEffort('high', [], 'opencode', 'glm-5.3', true)
    const { currentThinkingEffortName } = useSessionIdentity()
    expect(currentThinkingEffortName.value).toBe('high')
  })
})

describe('agent default lookup (getEffectiveThinkingEffortForModel)', () => {
  it('reads the configured default for any model', () => {
    installAgent('high')
    const agents = useAgents()
    expect(agents.getEffectiveThinkingEffortForModel('opencode', 'glm-5.3')).toBe('high')
    expect(agents.getEffectiveThinkingEffortForModel('opencode', 'deepseek-v4-pro')).toBe('high')
  })

  it('is empty when nothing is configured', () => {
    installAgent()
    const agents = useAgents()
    expect(agents.getEffectiveThinkingEffortForModel('opencode', 'glm-5.3')).toBe('')
  })
})

describe('reconcileThinkingEffort — level-list edge cases', () => {
  it('keeps the level list when the event carries only currentId', () => {
    // A thinking_effort_update with just currentId is a supported shape. The
    // previous implementation called clear(), which also wipes `available`, and
    // updateAvailable([]) is a no-op — so the picker went EMPTY until the next
    // full event. Only the SELECTION may be cleared here.
    installAgent()
    updateThinkingEffortState('high', [{ id: 'high', name: 'High' }, { id: 'max', name: 'Max' }])

    reconcileThinkingEffort('low', [], 'opencode', 'glm-5.3', false)

    const { availableThinkingEfforts } = useSessionIdentity()
    expect(availableThinkingEfforts.value.map(l => l.id)).toEqual(['high', 'max'])
  })

  it('ignores a configured default the model does not offer', () => {
    // The Settings default is not model-aware: "low" is valid for glm-5.3 but
    // deepseek-v4-pro offers only high/max/default. The backend drops such a
    // default instead of sending it, so showing it here would put the chip back
    // out of sync with what the agent runs.
    installAgent('low')
    reconcileThinkingEffort('high', [{ id: 'high', name: 'High' }, { id: 'max', name: 'Max' }], 'opencode', 'deepseek-v4-pro', false)

    const { currentThinkingEffort } = useSessionIdentity()
    expect(currentThinkingEffort.value).toBe('high',
      'an unoffered default must yield to the agent-reported value')
  })

  it('still prefers a configured default the model does offer', () => {
    installAgent('max')
    reconcileThinkingEffort('low', [{ id: 'low', name: 'Low' }, { id: 'max', name: 'Max' }], 'opencode', 'glm-5.3', false)

    const { currentThinkingEffort } = useSessionIdentity()
    expect(currentThinkingEffort.value).toBe('max')
  })
})
