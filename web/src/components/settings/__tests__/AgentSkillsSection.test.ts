import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import AgentSkillsSection from '@/components/settings/AgentSkillsSection.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const patchAgentField = vi.fn(async () => {})
vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    patchAgentField: (...a: unknown[]) => patchAgentField(...(a as [])),
  }),
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      settings: {
        items: {
          skillsAgentGlobalOffDesc: 'default nothing',
          skillsAgentCount: 'Selected {selected} / {total} available',
          skillsAgentSearchPlaceholder: 'search',
          skillsAgentBuiltin: 'Built-in skills ({count})',
          skillsAgentBuiltinHint: 'builtin hint',
          skillsAgentOthers: 'Other skills ({count})',
          skillsAgentOthersHint: 'others hint',
          skillsAgentLocked: 'loaded by agent',
          skillsAgentLockedDesc: 'locked desc',
          skillsAgentEmpty: 'nothing yet',
          skillsAgentNoneMatch: 'no match {query}',
          skillsAgentError: 'Save failed: {message}',
          skillsAgentNoProjectHint: 'select a project',
          skillsSourceOwn: 'This agent',
          skillsSourceUser: 'User directory',
          skillsSourceProject: 'Project',
          skillsSourceGit: 'Repo {name}',
          skillsSourceOther: 'Agent {agent}',
          skillsSourceApp: 'App · {name}',
          skillsSourceShared: 'Generic',
        },
      },
    },
  },
})

function row(over: Record<string, unknown> = {}) {
  return {
    name: 'demo',
    description: 'a demo skill',
    path: '/home/me/.claude/skills/demo/SKILL.md',
    source_kind: 'claude',
    source_label: 'user dir',
    selected: false,
    ...over,
  }
}

function catalog(builtin: unknown[], others: unknown[], projectPath = '') {
  return { ok: true, json: async () => ({ builtin, others, project_path: projectPath }) } as unknown as Response
}

function mountCard(skillAllow: string[] = []) {
  return mount(AgentSkillsSection, {
    props: { agent: { id: 'me', skillAllow } },
    global: {
      plugins: [i18n],
      stubs: {
        SearchInput: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: `<input class="q" :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`,
        },
        LoadingIndicator: { template: '<span class="li" />' },
      },
    },
  })
}

describe('AgentSkillsSection', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('lists built-in skills read-only and others with tick boxes', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog(
      [row({ name: 'builtin-one', source_kind: 'own' })],
      [row({ name: 'user-skill', source_kind: 'user' }), row({ name: 'theirs', source_kind: 'other', source_label: 'them' })],
    )))
    const wrapper = mountCard(['user-skill'])
    await flushPromises()

    expect(wrapper.text()).toContain('Built-in skills (1)')
    expect(wrapper.text()).toContain('Other skills (2)')
    // One tick box per OTHER row only — a built-in skill has none.
    const boxes = wrapper.findAll('input[type="checkbox"]')
    expect(boxes).toHaveLength(2)
    expect((boxes[0].element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.text()).toContain('Selected 1 / 2 available')
  })

  // Long installs must not push the rest of the agent page off-screen: the
  // rows sit in the shared capped scroll container, while the count/search stay
  // outside so they remain visible.
  it('puts the rows in the shared capped scroll container', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog(
      [row({ name: 'builtin-one', source_kind: 'own' })],
      [row({ name: 'user-skill', source_kind: 'user' })],
    )))
    const wrapper = mountCard()
    await flushPromises()

    const list = wrapper.find('.agent-skills__list')
    expect(list.exists()).toBe(true)
    expect(list.classes()).toContain('settings-scroll-list')
    expect(list.findAll('input[type="checkbox"]')).toHaveLength(1)
    expect(wrapper.find('.agent-skills__toolbar').element.contains(list.element)).toBe(false)
  })

  it('sends the whole whitelist on tick, canonicalized', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill', source_kind: 'user' })])))
    const wrapper = mountCard(['/existing'])
    await flushPromises()

    await wrapper.find('input[type="checkbox"]').setValue(true)
    await flushPromises()

    expect(patchAgentField).toHaveBeenCalledWith('me', 'skill_allow', ['existing', 'user-skill'])
  })

  it('removes a name when unticked', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'user-skill', source_kind: 'user' })])))
    const wrapper = mountCard(['user-skill'])
    await flushPromises()

    await wrapper.find('input[type="checkbox"]').setValue(false)
    await flushPromises()

    expect(patchAgentField).toHaveBeenCalledWith('me', 'skill_allow', [])
  })

  it('explains why project skills are missing when no project is selected', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row()])))
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.text()).toContain('select a project')

    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row()], '/home/me/project')))
    const withProject = mountCard()
    await flushPromises()
    expect(withProject.text()).not.toContain('select a project')
  })

  it('labels a project skill as project', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [
      row({ name: 'proj-one', source_kind: 'project', source_label: 'project' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('Project')
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(true)
  })

  it('disables a locked row (the agent loads it itself)', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [row({ name: 'shared-one', locked: true, shared: true })])))
    const wrapper = mountCard()
    await flushPromises()

    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.text()).toContain('loaded by agent')
  })

  // App skills bypass the per-agent whitelist: filterByAllow always injects
  // them. An unchecked box would claim the skill is off while it is on.
  it('shows an app skill as on and locked, naming the app', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog([], [
      row({ name: 'todo-guide', source_kind: 'app', source_label: '待办' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).checked).toBe(true)
    expect((box.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.text()).toContain('App · 待办')
    expect(wrapper.text()).toContain('Selected 1 / 1 available')
  })

  it('filters by name and description', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => catalog(
      [row({ name: 'beta', description: 'zzz' })],
      [row({ name: 'alpha', description: 'find me' }), row({ name: 'gamma', description: 'other' })],
    )))
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.q').setValue('find')
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('alpha')
    expect(wrapper.text()).not.toContain('gamma')
    // A built-in row that does not match is hidden too.
    expect(wrapper.text()).not.toContain('beta')
  })
})
