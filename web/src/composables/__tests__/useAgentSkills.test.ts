import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises } from '@vue/test-utils'

const patchAgentFields = vi.fn(async () => {})
vi.mock('@/composables/useSettingsConfig', () => ({
  patchAgentFields: (...a: unknown[]) => patchAgentFields(...(a as [])),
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
    patchAgentFields.mockResolvedValue(undefined)
  })

  it('loads the catalogue for the current agent', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog(
      [row({ name: 'builtin-one', source_kind: 'own' })],
      [row({ name: 'user-skill', selected: true })],
      '/home/me/project',
    )))
    const agent = ref({ id: 'me', skillAllow: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.builtin.value).toHaveLength(1)
    expect(skills.rows.value).toHaveLength(1)
    expect(skills.projectPath.value).toBe('/home/me/project')
    expect(skills.loaded.value).toBe(true)
    expect(skills.selectedCount.value).toBe(1)
    expect(fetch).toHaveBeenCalledWith('/api/agents/me/skills')
  })

  it('trusts the server tick state (including app skills, which are not forced)', async () => {
    // The server computes `selected` with the one decision rule; an app skill
    // is simply default-on, so the user can untick it.
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [
      row({ name: 'todo-guide', source_kind: 'app', source_label: '待办', selected: true }),
      row({ name: 'scanned', source_kind: 'other', source_label: 'claude', selected: false }),
    ])))
    const agent = ref({ id: 'me', skillAllow: [], skillUnpicked: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    expect(skills.rows.value[0].selected).toBe(true)
    expect(skills.rows.value[0].locked).toBeUndefined()
    expect(skills.rows.value[1].selected).toBe(false)
    expect(skills.selectedCount.value).toBe(1)
  })

  it('sends both lists on toggle, canonicalized, then reloads the catalogue', async () => {
    const fetchMock = vi.fn(async () => catalog([], [row({ name: 'user-skill', selected: true })]))
    vi.stubGlobal('fetch', fetchMock)
    const agent = ref({ id: 'me', skillAllow: ['existing'], skillUnpicked: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()
    fetchMock.mockClear()

    await skills.toggle('User-Skill', true)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      skill_allow: ['existing', 'user-skill'],
      skill_unpicked: [],
    })
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('moves an unticked name into skill_unpicked and out of skill_allow', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill', selected: true })])))
    const agent = ref({ id: 'me', skillAllow: ['existing', 'user-skill'], skillUnpicked: [] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    await skills.toggle('user-skill', false)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      skill_allow: ['existing'],
      skill_unpicked: ['user-skill'],
    })
  })

  it('re-ticking a previously unpicked name clears it from skill_unpicked', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill', selected: false })])))
    const agent = ref({ id: 'me', skillAllow: [], skillUnpicked: ['user-skill'] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    await skills.toggle('user-skill', true)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      skill_allow: ['user-skill'],
      skill_unpicked: [],
    })
  })

  it('bulk-ticks the given names in one patch', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [
      row({ name: 'a' }),
      row({ name: 'b' }),
    ])))
    const agent = ref({ id: 'me', skillAllow: [], skillUnpicked: ['b'] })
    const skills = useAgentSkills(agent)
    await flushPromises()

    await skills.bulk(['A', 'b'], true)
    expect(patchAgentFields).toHaveBeenCalledWith('me', {
      skill_allow: ['a', 'b'],
      skill_unpicked: [],
    })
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
