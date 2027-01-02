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
      common: { done: 'Done', close: 'Close' },
      settings: {
        items: {
          skillsAgentSection: 'Skills',
          skillsAgentDrawerDesc: 'drawer desc',
          skillsAgentCountDrawer: '{selected} of {total} skills enabled',
          skillsAgentSearchPlaceholder: 'search',
          skillsAgentNative: 'Native to this agent ({count})',
          skillsAgentNativeHint: 'native hint',
          skillsAgentLocked: 'loaded by agent',
          skillsAgentLockedDesc: 'locked desc',
          skillsAgentEmpty: 'nothing yet',
          skillsAgentNoneMatch: 'no match {query}',
          skillsAgentFilterEmpty: 'empty filter',
          skillsAgentError: 'Save failed: {message}',
          skillsAgentNoProjectHint: 'select a project',
          skillsAgentAppOverwriteHint: 'overwritten on upgrade',
          capFilterAll: 'All',
          capFilterBuiltin: 'Built-in',
          capFilterSelfImprove: 'Self-improvement',
          capFilterApp: 'App',
          capFilterMyDir: 'My directories',
          capFilterGit: 'Git repos',
          capFilterMarket: 'Market',
          capFilterProject: 'Project',
          capFilterOtherAgent: 'Other agents',
          capFilterSelectAll: 'Select all {count}',
          capFilterSelectNone: 'Clear {count}',
          skillsSourceOwn: 'This agent',
          skillsSourceUser: 'User directory',
          skillsSourceProject: 'Project',
          skillsSourceGit: 'Repo {name}',
          skillsSourceOther: 'Agent {agent}',
          skillsSourceApp: 'App · {name}',
          skillsSourceShipped: 'Built-in',
          skillsSourceSelfImprove: 'Self-improvement',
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

function chips(wrapper: ReturnType<typeof mountDrawer>) {
  return wrapper.findAll('.cap-chips__chip')
}

describe('AgentSkillsDrawer', () => {
  it('lists native skills read-only and others with tick boxes', () => {
    const wrapper = mountDrawer({
      builtin: [row({ name: 'builtin-one', source_kind: 'own' })],
      others: [row({ name: 'user-skill', selected: true }), row({ name: 'theirs', source_kind: 'other', source_label: 'them' })],
      selectedCount: 1,
    })

    expect(wrapper.text()).toContain('Native to this agent (1)')
    // One tick box per OTHER row only — a native skill has none.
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

  it('shows an app skill as tickable (default on, not locked) and names the app', async () => {
    const wrapper = mountDrawer({
      others: [row({ name: 'todo-guide', source_kind: 'app', source_label: '待办', selected: true })],
      selectedCount: 1,
    })
    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).checked).toBe(true)
    expect((box.element as HTMLInputElement).disabled).toBe(false)
    expect(wrapper.text()).toContain('App · 待办')
    await box.setValue(false)
    expect(wrapper.emitted('toggle')?.[0]).toEqual(['todo-guide', false])
  })

  it('labels shipped skills and groups them under the built-in filter', async () => {
    const wrapper = mountDrawer({
      others: [row({ name: 'factory', source_kind: 'shipped', source_label: 'shipped', selected: true })],
      selectedCount: 1,
    })
    expect(wrapper.text()).toContain('Built-in')
    await wrapper.find('.cap-chips__chip[data-filter="builtin"]').trigger('click')
    expect(wrapper.text()).toContain('factory')
  })

  it('gives self-improvement skills their own label and filter chip', async () => {
    const wrapper = mountDrawer({
      others: [row({ name: 'tidy', source_kind: 'user', source_label: 'self-improve', selected: true })],
      selectedCount: 1,
    })
    expect(wrapper.text()).toContain('Self-improvement')
    expect(wrapper.find('.cap-chips__chip[data-filter="builtin"]').exists()).toBe(false)
    await wrapper.find('.cap-chips__chip[data-filter="selfimprove"]').trigger('click')
    expect(wrapper.text()).toContain('tidy')
  })

  it('shows the app-overwrite hint only for app agents', () => {
    const plain = mountDrawer({ others: [row()] })
    expect(plain.text()).not.toContain('overwritten on upgrade')
    const app = mountDrawer({ others: [row()], appAgent: true })
    expect(app.text()).toContain('overwritten on upgrade')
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
    // A native row that does not match is hidden too.
    expect(wrapper.text()).not.toContain('beta')
  })

  it('offers source filter chips with counts and hides empty ones', async () => {
    const wrapper = mountDrawer({
      builtin: [row({ name: 'builtin-one', source_kind: 'own' })],
      others: [
        row({ name: 'mine', source_kind: 'user', source_label: 'user dir' }),
        row({ name: 'theirs', source_kind: 'other', source_label: 'them' }),
      ],
      selectedCount: 0,
    })

    expect(chips(wrapper).map((c) => c.attributes('data-filter'))).toEqual(['all', 'dir', 'other'])
    await wrapper.find('.cap-chips__chip[data-filter="other"]').trigger('click')
    expect(wrapper.text()).toContain('theirs')
    expect(wrapper.text()).not.toContain('mine')
    // Native rows only show under "all".
    expect(wrapper.text()).not.toContain('builtin-one')
  })

  it('bulk-ticking acts on the currently filtered rows only', async () => {
    const wrapper = mountDrawer({
      others: [
        row({ name: 'a', source_kind: 'other', source_label: 'claude' }),
        row({ name: 'b', source_kind: 'other', source_label: 'claude' }),
        row({ name: 'c', source_kind: 'user', source_label: 'user dir' }),
      ],
      selectedCount: 0,
    })
    await wrapper.find('.cap-chips__chip[data-filter="other"]').trigger('click')
    expect(wrapper.find('[data-action="select-visible"]').text()).toContain('Select all 2')
    await wrapper.find('[data-action="select-visible"]').trigger('click')
    expect(wrapper.emitted('bulk')?.[0]).toEqual([['a', 'b'], true])

    await wrapper.find('[data-action="clear-visible"]').trigger('click')
    expect(wrapper.emitted('bulk')?.[1]).toEqual([['a', 'b'], false])
  })

  it('skips locked rows when bulk-ticking', async () => {
    const wrapper = mountDrawer({
      others: [row({ name: 'a', source_kind: 'other' }), row({ name: 'locked', source_kind: 'other', locked: true })],
      selectedCount: 0,
    })
    await wrapper.find('[data-action="select-visible"]').trigger('click')
    expect(wrapper.emitted('bulk')?.[0]).toEqual([['a'], true])
  })

  it('explains why project skills are missing when no project is selected', () => {
    const wrapper = mountDrawer({ others: [row()], projectPath: '' })
    expect(wrapper.text()).toContain('select a project')

    const withProject = mountDrawer({ others: [row()], projectPath: '/home/me/project' })
    expect(withProject.text()).not.toContain('select a project')
  })

  it('shows the empty catalogue message and the no-match message', async () => {
    const empty = mountDrawer()
    expect(empty.text()).toContain('nothing yet')
    empty.unmount()

    const filtered = mountDrawer({ others: [row({ name: 'on-one', selected: true })], selectedCount: 1 })
    await filtered.find('.q').setValue('zzz')
    expect(filtered.text()).toContain('no match zzz')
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

  // 快照页里抽屉只读：能看清单，但勾不动、也不发 toggle/bulk。
  it('readonly: boxes and bulk buttons are disabled, nothing is emitted', async () => {
    const wrapper = mountDrawer({ others: [row({ name: 'user-skill' })], readonly: true })
    const box = wrapper.find('input[type="checkbox"]')
    expect((box.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.find('[data-action="select-visible"]').attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-action="clear-visible"]').attributes('disabled')).toBeDefined()
    await wrapper.find('[data-action="select-visible"]').trigger('click')
    expect(wrapper.emitted('bulk')).toBeFalsy()
    expect(wrapper.emitted('toggle')).toBeFalsy()
    const done = wrapper.find('[data-action="capability-done"]')
    expect(done.text()).toBe('Close')
    expect(done.classes()).not.toContain('fbtn-primary')
  })
})
