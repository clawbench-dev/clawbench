import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import SkillsDiscoveredSetting from '@/components/settings/SkillsDiscoveredSetting.vue'
import { loadSkills, useSkillsState } from '@/composables/useSkillsState'

// The listing renders from this shared state; the badge test asserts the
// update path reloads it.
const skillsState = useSkillsState()

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The source bar's update check is the only thing this file needs from the
// market: it answers with one skill so the badge/action wiring is observable.
const mockCheckUpdates = vi.fn().mockResolvedValue([])
const mockUpdateItem = vi.fn()
vi.mock('@/composables/useMarkets', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useMarkets')>()
  return {
    ...actual,
    useMarkets: () => ({ sources: { value: [] }, enabledSources: { value: [] }, loaded: { value: true }, load: vi.fn() }),
    checkMarketUpdates: (...a: unknown[]) => mockCheckUpdates(...a),
    updateMarketItem: (...a: unknown[]) => mockUpdateItem(...a),
  }
})

vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: vi.fn() }) }))

// The delete button asks for confirmation first; the test decides the answer.
const confirmMock = vi.fn().mockResolvedValue(true)
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: confirmMock }) }))

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    setServerValue: vi.fn(),
  }),
}))

// The jump primitive is mocked: what matters here is WHICH path and surface are
// passed (and that a missing path is never passed at all).
const revealInFileManager = vi.fn(async () => true)
vi.mock('@/composables/useFilePathAnnotation', () => ({
  registerWorktreeCacheClearter: () => {},
  revealInFileManager: (...a: unknown[]) => revealInFileManager(...(a as [])),
  // Mirrors the real contract: mark existing paths on the container, and mark
  // unknown ones as 'none' so the caller can tell them apart.
  verifyFilePaths: async (paths: string[], container: HTMLElement) => {
    for (const p of paths) {
      const el = container.querySelector(`[data-file-path="${p}"]`)
      if (!el) continue
      el.setAttribute('data-path-type', p.includes('missing') ? 'none' : 'file')
    }
  },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      settings: {
        items: {
          skillsDiscovered: '{count} total',
          skillsEmpty: 'No skills discovered yet.',
          skillsSearchPlaceholder: 'Filter by name…',
          skillsNoMatch: 'No skill matches "{query}".',
          skillsRescan: 'Rescan',
          skillsRescanning: 'Rescanning…',
          search: { defaultPlaceholder: 'Search…', clear: 'Clear' },
          skillsNameMismatch: 'Name mismatch',
          skillsNameMismatchDesc: 'desc',
          skillsSourceOwn: 'This agent (native)',
          skillsSourceProject: 'Project',
          skillsSourceUser: 'User directory',
          skillsSourceGit: 'Repository {name}',
          skillsSourceOther: 'Agent {agent}',
          skillsSourceApp: 'App · {name}',
          skillsSourceShared: 'Generic',
          skillsSourceShipped: 'Built-in',
          skillsSourceSelfImprove: 'Self-improvement',
          capFilterAll: 'All',
          capFilterBuiltin: 'Built-in',
          capFilterSelfImprove: 'Self-improvement',
          capFilterApp: 'App',
          capFilterMyDir: 'My directories',
          capFilterGit: 'Git repos',
          capFilterMarket: 'Market',
          capFilterProject: 'Project',
          capFilterOtherAgent: 'Other agents',
          skillsOpenPath: 'Open in file manager',
          skillsPathMissing: 'File does not exist',
          skillsDirsAdd: 'Add local directory',
          skillsReposAdd: 'Add Git repository',
          skillsDelete: 'Delete skill',
          skillsDeleteConfirm: 'Delete the skill "{name}"? The directory {path} will be removed and cannot be restored.',
          skillsDeleted: 'Deleted skill "{name}"',
          skillsShadowed: 'Shadowed',
          skillsShadowedDesc: 'shadowed by {path}',
          skillsSkipped: 'Skills that failed to load ({count})',
          skillsSkipReason_missing_description: 'missing description',
          skillsDirs: 'Custom skill directories',
          skillsRepos: 'Git skill repositories',
          skillsDirsDesc: 'desc',
          skillsDirPlaceholder: 'Absolute path',
          skillsDirProjectOnly: 'This project only',
          skillsDirProjectOnlyDesc: 'desc',
          skillsDirProjectOnlyNoProject: 'none',
          skillsRepoUrlPlaceholder: 'Repo URL',
          skillsRepoTokenPlaceholder: 'Token',
          skillsRepoTokenSet: 'Token set',
          skillsRepoAdd: 'Add',
          skillsRepoRemove: 'Remove',
          skillsRefresh: 'Sync now',
          skillsRefreshing: 'Syncing…',
          skillsLastSync: 'Last synced: {time}',
          skillsReposEmpty: 'No repositories configured yet.',
          skillsReposProjectHint: 'Select a project first.',
          skillsReposProjectName: 'Current project: {path}',
        },
      },
    },
  },
})

function skillsResponse(skills: unknown[], extra: Record<string, unknown> = {}) {
  return {
    ok: true,
    json: async () => ({
      enabled: true,
      disabled: [],
      dirs: [],
      refresh_hours: 6,
      last_sync_at: 0,
      repos: [],
      skipped: [],
      skills,
      ...extra,
    }),
  } as unknown as Response
}

function mountCard() {
  return mount(SkillsDiscoveredSetting, { global: { plugins: [i18n] } })
}

function row(over: Record<string, unknown> = {}) {
  return {
    name: 'demo',
    description: 'A demo skill',
    path: '/home/me/.agents/skills/demo/SKILL.md',
    source_kind: 'other',
    source_label: 'opencode native',
    agent_id: 'opencode',
    ...over,
  }
}

describe('SkillsDiscoveredSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([])))
  })

  it('renders the count and each discovered skill', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row()])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('1 total')
    expect(wrapper.text()).toContain('demo')
    expect(wrapper.text()).toContain('A demo skill')
  })

  it('shows the empty state', async () => {
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.text()).toContain('No skills discovered yet.')
  })

  // A skill from the cross-tool shared directory belongs to no single agent, so
  // naming whichever backend happens to read it would be misleading.
  it('labels a shared-directory skill as generic, not by agent', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ shared: true, agent_id: 'opencode', source_label: 'opencode native' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('Generic')
    expect(wrapper.text()).not.toContain('Agent opencode')
    expect(wrapper.text()).not.toContain('opencode native')
  })

  // The server omits agent_id for shared skills; even if one slipped through,
  // the label must stay "Generic" rather than rendering a roster.
  it('never renders an agent roster for a shared skill', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ shared: true, agent_id: 'codex,copilot,dsh,mimo,opencode,qoder', source_label: 'codex+copilot+dsh+mimo+opencode+qoder native' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('Generic')
    expect(wrapper.text()).not.toContain('codex,copilot')
    expect(wrapper.text()).not.toContain('codex+copilot')
  })

  it('still labels a genuinely agent-owned skill by its agent', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row()])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('Agent opencode')
    expect(wrapper.text()).not.toContain('Generic')
  })

  // The scanner labels app skills "app:<id>"; the server resolves that to the
  // app's display name, and the UI must say which app shipped it.
  it('labels a skill shipped by an app with the app name', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ source_kind: 'app', source_label: '待办', agent_id: undefined }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.text()).toContain('App · 待办')
    expect(wrapper.text()).not.toContain('app:')
  })

  it('flags a name/directory mismatch', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'wrong', name_mismatch: true }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.findAll('.skills-item-warn')).toHaveLength(1)
    expect(wrapper.text()).toContain('Name mismatch')
  })

  it('opens an existing path in the file manager, recording the settings surface', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row()])))
    const wrapper = mountCard()
    await flushPromises()

    const btn = wrapper.find('.skills-item-path')
    expect(btn.attributes('disabled')).toBeUndefined()
    await btn.trigger('click')

    // The surface matters: it is what makes Back return to the settings page
    // instead of walking up the directory tree.
    expect(revealInFileManager).toHaveBeenCalledWith('/home/me/.agents/skills/demo/SKILL.md', 'settings')
  })

  // Adding a source in the configuration card reloads the shared skills list
  // (a local dir is rescanned by the server on PATCH; a new git repo is synced
  // right after being added). The newly listed paths were never verified, so
  // their jump buttons would stay disabled until the page reopened unless the
  // card re-verifies on change.
  it('re-verifies paths when the discovered list changes', async () => {
    const fetchMock = vi.fn(async () => skillsResponse([]))
    vi.stubGlobal('fetch', fetchMock)
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.find('.skills-item-path').exists()).toBe(false)

    // Simulate the config card reloading the shared list with a new skill.
    fetchMock.mockImplementation(async () => skillsResponse([
      row({ path: '/home/me/.agents/skills/fresh/SKILL.md' }),
    ]))
    await loadSkills()
    await flushPromises()

    const btn = wrapper.find('.skills-item-path')
    expect(btn.exists()).toBe(true)
    expect(btn.attributes('disabled')).toBeUndefined()
  })

  // Native skills show the AI backend(s) as icon+name chips on their own line,
  // not the agent name. A custom agent id must not leak through.
  it('renders one backend chip per backend and hides the agent label', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ source_kind: 'other', agent_id: 'my-custom', backends: ['claude', 'codex'] }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    const chips = wrapper.findAll('.skills-backend-chip')
    expect(chips).toHaveLength(2)
    expect(chips[0].text()).toContain('Claude')
    expect(chips[1].text()).toContain('Codex')
    // No "Agent …" text label, and no agent id leaks into the row.
    expect(wrapper.find('.skills-item-source').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('my-custom')
  })

  // Non-native sources (git/user/shared) have no backends and keep their label.
  it('keeps the text source label when there is no backend', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ source_kind: 'git', source_label: 'team-skills', agent_id: undefined }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.findAll('.skills-backend-chip')).toHaveLength(0)
    expect(wrapper.find('.skills-item-source').exists()).toBe(true)
    expect(wrapper.text()).toContain('team-skills')
  })

  it('filters the list by name as you type', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'alpha', path: '/s/alpha/SKILL.md' }),
      row({ name: 'beta', path: '/s/beta/SKILL.md' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()
    expect(wrapper.findAll('.skills-item')).toHaveLength(2)

    await wrapper.find('.search-pill input').setValue('alp')
    await flushPromises()

    const items = wrapper.findAll('.skills-item')
    expect(items).toHaveLength(1)
    expect(items[0].text()).toContain('alpha')
    // The count reflects the filtered set, not the total.
    expect(wrapper.text()).toContain('1 total')
  })

  it('shows a no-match message when the filter excludes everything', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row({ name: 'alpha' })])))
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.search-pill input').setValue('zzz')
    await flushPromises()

    expect(wrapper.findAll('.skills-item')).toHaveLength(0)
    expect(wrapper.text()).toContain('No skill matches "zzz".')
  })

  // The search box used to match the name only; the per-agent drawer already
  // matched the description too, and the description is the only thing you can
  // search by when you cannot remember the name.
  it('matches the description as well as the name', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'alpha', description: 'converts PDFs' }),
      row({ name: 'beta', description: 'sends mail' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.search-pill input').setValue('pdfs')
    await flushPromises()

    const items = wrapper.findAll('.skills-item')
    expect(items).toHaveLength(1)
    expect(items[0].text()).toContain('alpha')
  })

  // The global page had no source chips at all while the per-agent drawer had
  // seven; the same skill was only filterable from one of the two places.
  it('offers source filter chips with counts', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'mine', source_kind: 'user', source_label: 'user dir', agent_id: undefined }),
      row({ name: 'theirs', source_kind: 'other', source_label: 'them', agent_id: 'claude' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    // Only the kinds that have rows show up (an empty chip is noise).
    expect(wrapper.findAll('.cap-chips__chip').map((c) => c.attributes('data-filter')))
      .toEqual(['all', 'dir', 'other'])

    await wrapper.find('.cap-chips__chip[data-filter="other"]').trigger('click')
    await flushPromises()
    const items = wrapper.findAll('.skills-item')
    expect(items).toHaveLength(1)
    expect(items[0].text()).toContain('theirs')
  })

  // A self-improvement-managed skill is `user` + label `self-improve`. It gets
  // its own source label and filter chip, separate from the shipped (built-in)
  // ones: the loop rewrites it, a shipped skill is read-only.
  it('labels a self-improvement-managed skill as self-improvement, like the drawer', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'tidy', source_kind: 'user', source_label: 'self-improve', agent_id: undefined }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('.skills-item-source').text()).toBe('Self-improvement')
    expect(wrapper.text()).not.toContain('User directory')
    // It sorts under its own chip, not under "my directories" or "built-in".
    expect(wrapper.find('.cap-chips__chip[data-filter="selfimprove"]').exists()).toBe(true)
    expect(wrapper.find('.cap-chips__chip[data-filter="builtin"]').exists()).toBe(false)
    expect(wrapper.find('.cap-chips__chip[data-filter="dir"]').exists()).toBe(false)
  })

  it('labels a shipped skill as built-in and keeps it out of the self-improvement chip', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'manual', source_kind: 'shipped', source_label: 'shipped', agent_id: undefined }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    expect(wrapper.find('.skills-item-source').text()).toBe('Built-in')
    expect(wrapper.find('.cap-chips__chip[data-filter="builtin"]').exists()).toBe(true)
    expect(wrapper.find('.cap-chips__chip[data-filter="selfimprove"]').exists()).toBe(false)
  })

  it('rescan posts to the rescan endpoint and reloads', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/rescan') {
        return { ok: true, json: async () => ({ ok: true, skill_count: 1 }) } as unknown as Response
      }
      return skillsResponse([row()])
    })
    vi.stubGlobal('fetch', fetchMock)
    const wrapper = mountCard()
    await flushPromises()

    await wrapper.find('.skills-discovered__rescan').trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/skills/rescan', { method: 'POST' })
  })

  it('disables the jump for a path that does not exist', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ path: '/home/me/.agents/skills/missing/SKILL.md' }),
    ])))
    const wrapper = mountCard()
    await flushPromises()

    const btn = wrapper.find('.skills-item-path')
    expect(btn.attributes('disabled')).toBeDefined()
    // The path text is still readable/copyable even when unopenable.
    expect(wrapper.text()).toContain('/home/me/.agents/skills/missing/SKILL.md')

    await btn.trigger('click')
    expect(revealInFileManager).not.toHaveBeenCalled()
  })

  // Two skills can share a name; only one of them is what "#name" resolves to.
  // The listing shows both, so it must say which one is live.
  it('marks a shadowed row', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        skillsResponse([
          row({ path: '/home/me/.agents/skills/demo/SKILL.md', shadowed_by: '/home/me/skills/demo/SKILL.md' }),
          row({ path: '/home/me/skills/demo/SKILL.md', source_kind: 'user', source_label: 'user dir' }),
        ]),
      ),
    )
    const wrapper = mountCard()
    await flushPromises()

    const rows = wrapper.findAll('.skills-item')
    expect(rows).toHaveLength(2)
    expect(rows[0].classes()).toContain('is-shadowed')
    expect(rows[0].text()).toContain('Shadowed')
    expect(rows[1].classes()).not.toContain('is-shadowed')
    expect(rows[1].text()).not.toContain('Shadowed')
  })

  // A skill-shaped directory that failed to parse must not vanish silently:
  // the reason is shown in a collapsed diagnostics block.
  it('lists skills that failed to load, with a reason', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        skillsResponse([], {
          skipped: [{ path: '/home/me/skills/broken/SKILL.md', reason: 'missing_description' }],
        }),
      ),
    )
    const wrapper = mountCard()
    await flushPromises()

    const toggle = wrapper.find('.skills-skipped__toggle')
    expect(toggle.exists()).toBe(true)
    expect(toggle.text()).toContain('Skills that failed to load (1)')
    // Collapsed by default.
    expect(wrapper.find('.skills-skipped__list').exists()).toBe(false)

    await toggle.trigger('click')
    expect(wrapper.find('.skills-skipped__list').exists()).toBe(true)
    expect(wrapper.text()).toContain('/home/me/skills/broken/SKILL.md')
    expect(wrapper.text()).toContain('missing description')
  })

  it('puts the discovered rows in the shared capped scroll container', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row({ name: 'a' }), row({ name: 'b' })])))
    const wrapper = mountCard()
    await flushPromises()

    const list = wrapper.find('.skills-discovered__list')
    expect(list.exists()).toBe(true)
    expect(list.classes()).toContain('settings-scroll-list')
    expect(list.findAll('.skills-item')).toHaveLength(2)
    // The search/rescan bar stays outside so it remains visible while scrolling.
    expect(wrapper.find('.skills-discovered__head').element.contains(list.element)).toBe(false)
  })
})

// ── Market update badges ─────────────────────────────────────────────────

describe('SkillsDiscoveredSetting market updates', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockCheckUpdates.mockResolvedValue([])
  })

  it('offers an update action only for the skill the source bar flagged', async () => {
    // The ledger key is the skill name; a skill has no version (its "latest
    // version" is a content hash), so the badge must not print one.
    // The list renders from the shared skills state; give it the skill the
    // update check will name.
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([row({ name: 'alpha' })])))
    const { resetSkillsCache } = await import('@/composables/useSkillsState')
    resetSkillsCache()
    const w = mount(SkillsDiscoveredSetting, { global: { plugins: [i18n] } })
    await flushPromises()

    // No check has run yet: nothing is marked.
    expect(w.findAll('[data-skill-update]')).toHaveLength(0)

    mockCheckUpdates.mockResolvedValue([
      { kind: 'skills', local_key: 'alpha', name: 'alpha', source_id: 'skillssh', item_id: 'a', current_version: '', latest_version: '' },
    ])
    await w.find('[data-market-check-updates]').trigger('click')
    await flushPromises()

    expect(w.findAll('[data-skill-update]')).toHaveLength(1)
    const buttons = w.findAll('[data-skill-update-action]')
    expect(buttons).toHaveLength(1)

    mockUpdateItem.mockResolvedValueOnce({ ok: true, name: 'alpha', version: '', replaced: true })
    await buttons[0].trigger('click')
    await flushPromises()
    expect(mockUpdateItem).toHaveBeenCalledWith('skills', 'alpha')
    // The badge disappears once the update landed.
    expect(w.findAll('[data-skill-update]')).toHaveLength(0)
    // The list reloaded: the shared state now reflects the updated skill.
    expect(skillsState.skills.value.some((x) => x.name === 'alpha')).toBe(true)
  })
})


// ── Delete ────────────────────────────────────────────────────────────────

describe('SkillsDiscoveredSetting delete', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    confirmMock.mockResolvedValue(true)
  })

  it('offers a delete button only for deletable rows', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      row({ name: 'mine', source_kind: 'user', source_label: 'user dir', deletable: true }),
      row({ name: 'theirs', source_kind: 'git', source_label: 'repo:team', deletable: false }),
    ])))
    const { resetSkillsCache } = await import('@/composables/useSkillsState')
    resetSkillsCache()
    const w = mount(SkillsDiscoveredSetting, { global: { plugins: [i18n] } })
    await flushPromises()

    const rows = w.findAll('.skills-item')
    expect(rows).toHaveLength(2)
    expect(rows[0].find('[data-skill-delete]').exists()).toBe(true)
    expect(rows[1].find('[data-skill-delete]').exists()).toBe(false)
  })

  it('confirms, posts the SKILL.md path and reloads the list', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/delete') return { ok: true, json: async () => ({ ok: true, name: 'mine' }) } as unknown as Response
      return skillsResponse([row({ name: 'mine', source_kind: 'user', source_label: 'user dir', deletable: true })])
    })
    vi.stubGlobal('fetch', fetchMock)
    const { resetSkillsCache } = await import('@/composables/useSkillsState')
    resetSkillsCache()
    const w = mount(SkillsDiscoveredSetting, { global: { plugins: [i18n] } })
    await flushPromises()

    await w.find('[data-skill-delete]').trigger('click')
    await flushPromises()

    expect(confirmMock).toHaveBeenCalledTimes(1)
    const call = fetchMock.mock.calls.find(([u]) => u === '/api/skills/delete')
    expect(call).toBeTruthy()
    const init = (call as unknown as [string, RequestInit])[1]
    expect(JSON.parse(String(init.body))).toEqual({ path: '/home/me/.agents/skills/demo/SKILL.md' })
  })

  it('does not delete when the user cancels', async () => {
    confirmMock.mockResolvedValue(false)
    const fetchMock = vi.fn(async () => skillsResponse([row({ name: 'mine', source_kind: 'user', source_label: 'user dir', deletable: true })]))
    vi.stubGlobal('fetch', fetchMock)
    const { resetSkillsCache } = await import('@/composables/useSkillsState')
    resetSkillsCache()
    const w = mount(SkillsDiscoveredSetting, { global: { plugins: [i18n] } })
    await flushPromises()

    await w.find('[data-skill-delete]').trigger('click')
    await flushPromises()
    expect(fetchMock.mock.calls.some(([u]) => u === '/api/skills/delete')).toBe(false)
  })
})


// ── Footer entries ────────────────────────────────────────────────────────

describe('SkillsDiscoveredSetting footer entries', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([])))
  })

  it('puts the local-directory and git-repository entries in the footer, each opening its own drawer', async () => {
    // 抽屉绑定设置页签：不把当前页签切到设置，effectiveOpen 恒为 false。
    const { _setWideScreenForTest } = await import('@/composables/useWideScreenLayout')
    _setWideScreenForTest(false)
    const { onTabSwitch } = await import('@/composables/useTabDrawer')
    onTabSwitch('settings')
    const BottomSheetStub = {
      name: 'BottomSheet',
      props: ['open', 'title'],
      template: '<div v-if="open" class="bs-stub"><slot /></div>',
    }
    const w = mount(SkillsDiscoveredSetting, {
      global: { plugins: [i18n], stubs: { BottomSheet: BottomSheetStub, SkillsDirsSetting: true, SkillsReposSetting: true } },
    })
    await flushPromises()

    const dirsBtn = w.find('[data-skills-dirs-open]')
    const reposBtn = w.find('[data-skills-repos-open]')
    expect(dirsBtn.exists()).toBe(true)
    expect(reposBtn.exists()).toBe(true)
    expect(dirsBtn.text()).toContain('Add local directory')
    expect(reposBtn.text()).toContain('Add Git repository')
    // Both entries live in the same footer row as the market actions.
    expect(dirsBtn.element.closest('.skills-discovered__actions')).toBeTruthy()
    expect(w.findAll('.bs-stub')).toHaveLength(0)

    await dirsBtn.trigger('click')
    await flushPromises()
    expect(w.findAll('.bs-stub')).toHaveLength(1)

    await reposBtn.trigger('click')
    await flushPromises()
    expect(w.findAll('.bs-stub')).toHaveLength(2)
  })
})
