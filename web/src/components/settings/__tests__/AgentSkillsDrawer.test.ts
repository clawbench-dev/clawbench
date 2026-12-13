import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'

import AgentSkillsDrawer from '@/components/settings/AgentSkillsDrawer.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      common: { done: 'Done' },
      settings: {
        items: {
          skillsAgentSection: 'Skills',
          skillsAgentDrawerDesc: 'drawer desc',
          skillsAgentGlobalOffDesc: 'default nothing',
          skillsAgentCountDrawer: '{selected} of {total} skills enabled',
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
          skillsAgentFilterAll: 'All',
          skillsAgentFilterOn: 'Enabled',
          skillsAgentFilterOff: 'Off',
          skillsAgentFilterEmpty: 'empty filter',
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
    source_kind: 'user',
    source_label: 'user dir',
    selected: false,
    ...over,
  }
}

function mountDrawer(over: Record<string, unknown> = {}) {
  return mount(AgentSkillsDrawer, {
    props: {
      open: true,
      builtin: [],
      others: [],
      projectPath: '',
      loaded: true,
      loading: false,
      saving: false,
      error: '',
      selectedCount: 0,
      ...over,
    },
    global: {
      plugins: [i18n],
      stubs: {
        BottomSheet: {
          template: '<div class="bs-stub"><slot name="header" /><slot /><slot name="footer" /></div>',
        },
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

describe('AgentSkillsDrawer', () => {
  it('lists built-in skills read-only and others with tick boxes', () => {
    const wrapper = mountDrawer({
      builtin: [row({ name: 'builtin-one', source_kind: 'own' })],
      others: [row({ name: 'user-skill', selected: true }), row({ name: 'theirs', source_kind: 'other', source_label: 'them' })],
      selectedCount: 1,
    })

    expect(wrapper.text()).toContain('Built-in skills (1)')
    expect(wrapper.text()).toContain('Other skills (2)')
    // One tick box per OTHER row only — a built-in skill has none.
    const boxes = wrapper.findAll('input[type="checkbox"]')
    expect(boxes).toHaveLength(2)
    expect((boxes[0].element as HTMLInputElement).checked).toBe(true)
    expect(wrapper.text()).toContain('1 of 2 skills enabled')
  })

  it('emits toggle with the row name and new state', async () => {
    const wrapper = mountDrawer({ others: [row({ name: 'user-skill' })], selectedCount: 0 })
    await wrapper.find('input[type="checkbox"]').setValue(true)
    expect(wrapper.emitted('toggle')?.[0]).toEqual(['user-skill', true])
  })

  it('disables a locked row (the agent loads it itself)', () => {
    const wrapper = mountDrawer({ others: [row({ name: 'shared-one', locked: true, shared: true })], selectedCount: 0 })
    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.text()).toContain('loaded by agent')
  })

  it('shows an app skill as on and locked, naming the app', () => {
    const wrapper = mountDrawer({
      others: [row({ name: 'todo-guide', source_kind: 'app', source_label: '待办', selected: true, locked: true })],
      selectedCount: 1,
    })
    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).checked).toBe(true)
    expect((box.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.text()).toContain('App · 待办')
  })

  it('filters by name and description', async () => {
    const wrapper = mountDrawer({
      builtin: [row({ name: 'beta', description: 'zzz', source_kind: 'own' })],
      others: [row({ name: 'alpha', description: 'find me' }), row({ name: 'gamma', description: 'other' })],
      selectedCount: 0,
    })

    await wrapper.find('.q').setValue('find')
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(1)
    expect(wrapper.text()).toContain('alpha')
    expect(wrapper.text()).not.toContain('gamma')
    // A built-in row that does not match is hidden too.
    expect(wrapper.text()).not.toContain('beta')
    // The group heading counts what is on screen, not the whole catalogue.
    expect(wrapper.text()).toContain('Other skills (1)')
  })

  it('narrows the list with the enabled/off filters', async () => {
    const wrapper = mountDrawer({
      builtin: [row({ name: 'builtin-one', source_kind: 'own' })],
      others: [row({ name: 'on-one', selected: true }), row({ name: 'off-one' })],
      selectedCount: 1,
    })

    await wrapper.find('.seg-btn[data-filter="on"]').trigger('click')
    expect(wrapper.text()).toContain('on-one')
    expect(wrapper.text()).not.toContain('off-one')
    // Built-in rows are neither enabled nor off, so they drop out too.
    expect(wrapper.text()).not.toContain('builtin-one')
    expect(wrapper.text()).toContain('Other skills (1)')

    await wrapper.find('.seg-btn[data-filter="off"]').trigger('click')
    expect(wrapper.text()).toContain('off-one')
    expect(wrapper.text()).not.toContain('on-one')

    await wrapper.find('.seg-btn[data-filter="all"]').trigger('click')
    expect(wrapper.text()).toContain('builtin-one')
  })

  it('explains why project skills are missing when no project is selected', () => {
    const wrapper = mountDrawer({ others: [row()], projectPath: '' })
    expect(wrapper.text()).toContain('select a project')

    const withProject = mountDrawer({ others: [row()], projectPath: '/home/me/project' })
    expect(withProject.text()).not.toContain('select a project')
  })

  it('shows the empty catalogue message and the filter-empty message', async () => {
    const empty = mountDrawer()
    expect(empty.text()).toContain('nothing yet')
    empty.unmount()

    const filtered = mountDrawer({ others: [row({ name: 'on-one', selected: true })], selectedCount: 1 })
    await filtered.find('.seg-btn[data-filter="off"]').trigger('click')
    expect(filtered.text()).toContain('empty filter')
  })

  it('shows a loading state instead of the list', () => {
    const wrapper = mountDrawer({ loading: true, others: [row()] })
    expect(wrapper.find('.li').exists()).toBe(true)
    expect(wrapper.findAll('input[type="checkbox"]')).toHaveLength(0)
  })

  it('shows the save error', () => {
    const wrapper = mountDrawer({ error: 'boom', others: [row()] })
    expect(wrapper.text()).toContain('Save failed: boom')
  })
})
