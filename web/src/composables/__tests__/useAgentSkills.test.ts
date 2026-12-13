import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises } from '@vue/test-utils'

const patchAgentField = vi.fn(async () => {})
vi.mock('@/composables/useSettingsConfig', () => ({
  patchAgentField: (...a: unknown[]) => patchAgentField(...(a as [])),
}))
vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

import { useAgentSkills } from '@/composables/useAgentSkills'

function row(over: Record<string, unknown> = {}) {
  return {
    name: 'demo',
    description: 'a demo skill',
    path: '/home/me/.claude/skills/demo/SKILL.md',
    source_kind: 'user',
    source_label: 'user dir',
    selected: false,
    ...over,
  }
}

function catalog(builtin: unknown[], others: unknown[], projectPath = '') {
  return { ok: true, json: async () => ({ builtin, others, project_path: projectPath }) } as unknown as Response
}

describe('useAgentSkills', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    patchAgentField.mockResolvedValue(undefined)
  })

  it('loads the catalogue for the current agent', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog(
      [row({ name: 'builtin-one', source_kind: 'own' })],
      [row({ name: 'user-skill' })],
      '/home/me/project',
    )))
    const agent = ref({ id: 'me', skillAllow: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.builtin.value).toHaveLength(1)
    expect(skills.rows.value).toHaveLength(1)
    expect(skills.projectPath.value).toBe('/home/me/project')
    expect(skills.loaded.value).toBe(true)
    expect(fetch).toHaveBeenCalledWith('/api/agents/me/skills')
  })

  it('reads the tick state from the agent, canonicalized', async () => {
    // The server canonicalizes names on save, so the agent (not the fetched
    // row) is the one source of truth for what is ticked.
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill' })])))
    const agent = ref({ id: 'me', skillAllow: ['/User-Skill'] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.rows.value[0].selected).toBe(true)
    expect(skills.selectedCount.value).toBe(1)
  })

  it('forces app skills on and locked', async () => {
    // App skills are injected regardless of the whitelist; an unchecked box
    // would claim the skill is off while it is on.
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'todo-guide', source_kind: 'app' })])))
    const agent = ref({ id: 'me', skillAllow: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.rows.value[0].selected).toBe(true)
    expect(skills.rows.value[0].locked).toBe(true)
  })

  it('sends the whole whitelist on toggle, canonicalized', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill' })])))
    const agent = ref({ id: 'me', skillAllow: ['/existing'] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    await skills.toggle('User-Skill', true)
    expect(patchAgentField).toHaveBeenCalledWith('me', 'skill_allow', ['existing', 'user-skill'])
  })

  it('removes a name when unticked', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill' })])))
    const agent = ref({ id: 'me', skillAllow: ['existing', 'user-skill'] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    await skills.toggle('user-skill', false)
    expect(patchAgentField).toHaveBeenCalledWith('me', 'skill_allow', ['existing'])
  })

  it('surfaces a load failure instead of an empty catalogue', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => ({ ok: false, status: 500 }) as unknown as Response))
    const agent = ref({ id: 'me', skillAllow: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.error.value).toBe('HTTP 500')
    expect(skills.loaded.value).toBe(false)
  })

  it('reloads on agent switch and drops the stale response', async () => {
    // Switching agents while a request is in flight: the old answer must not
    // paint the new agent's drawer.
    let resolveFirst: (r: Response) => void = () => {}
    const first = new Promise<Response>((resolve) => { resolveFirst = resolve })
    const fetchMock = vi.fn()
      .mockImplementationOnce(() => first)
      .mockImplementationOnce(async () => catalog([], [row({ name: 'second' })]))
    vi.stubGlobal('fetch', fetchMock)

    const agent = ref({ id: 'a', skillAllow: [] })
    const skills = useAgentSkills(agent)
    agent.value = { id: 'b', skillAllow: [] }
    await flushPromises()

    expect(skills.rows.value.map((s) => s.name)).toEqual(['second'])

    resolveFirst(catalog([], [row({ name: 'first' })]))
    await flushPromises()
    expect(skills.rows.value.map((s) => s.name)).toEqual(['second'])
  })
})
