import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import SkillsReposSetting from '@/components/settings/SkillsReposSetting.vue'
import { useSkillsState } from '@/composables/useSkillsState'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The git-repo card owns skills.repos (write-only tokens) and the manual sync
// button. The local-directory card is covered by SkillsDirsSetting.test.ts.
const setServerValue = vi.fn(async () => ({ needsRestart: false, changedColdFields: [], warnings: [] }))
let serverValues: Record<string, unknown> = {}

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    getServerValueWithDefault: (key: string) => serverValues[key],
    setServerValue: (...a: unknown[]) => setServerValue(...(a as [])),
  }),
}))

vi.mock('@/components/common/LoadingIndicator.vue', () => ({
  default: { name: 'LoadingIndicator', template: '<span class="li" />' },
}))

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  messages: {
    en: {
      settings: {
        items: {
          skillsEnabled: 'Enable skill injection',
          skillsEnabledDesc: 'desc',
          skillsDirs: 'Custom skill directories',
          skillsDirsDesc: 'desc',
          skillsDirPlaceholder: 'Absolute path',
          skillsRepos: 'Git skill repositories',
          skillsReposEmpty: 'No repositories configured yet.',
          skillsRepoProjectOnly: 'This project only',
          skillsRepoProjectOnlyDesc: 'Only the current project sees it.',
          skillsReposProjectHint: 'Select a project first.',
          skillsReposProjectName: 'Current project: {path}',
          skillsRepoUrlPlaceholder: 'Repo URL',
          skillsRepoTokenPlaceholder: 'Token',
          skillsRepoTokenSet: 'Token set',
          skillsRepoAdd: 'Add',
          skillsRepoRemove: 'Remove',
          skillsRefresh: 'Sync now',
          skillsRefreshing: 'Syncing…',
          skillsLastSync: 'Last synced: {time}',
          skillsDiscovered: '{count} skills discovered',
          skillsEmpty: 'No skills discovered yet.',
          skillsNameMismatch: 'Name mismatch',
          skillsNameMismatchDesc: 'desc',
          skillsSourceOwn: 'This agent (native)',
          skillsSourceProject: 'Project',
          skillsSourceUser: 'User directory',
          skillsSourceGit: 'Repository {name}',
          skillsSourceOther: 'Agent {agent}',
        },
      },
    },
  },
})

function skillsResponse(
  repos: unknown[] = [],
  skills: unknown[] = [],
  lastSyncAt = 0,
  project?: { id: number; path: string; repos: unknown[] },
) {
  return {
    ok: true,
    json: async () => ({
      enabled: true,
      dirs: ['/tmp/skills'],
      refresh_hours: 6,
      last_sync_at: lastSyncAt,
      repos,
      project_id: project?.id,
      project_path: project?.path,
      project_repos: project?.repos ?? [],
      skills,
    }),
  } as unknown as Response
}

function mountSetting() {
  return mount(SkillsReposSetting, { global: { plugins: [i18n] } })
}

describe('SkillsReposSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    serverValues = { 'skills.enabled': true }
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse()))
  })

  it('renders configured repos', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/org/skills.git', slug: 'skills-1234', has_token: true }],
      [],
      1700000000,
    )))
    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.text()).toContain('https://github.com/org/skills.git')
    expect(wrapper.text()).toContain('Last synced')
    // has_token renders a badge but never a value.
    expect(wrapper.find('.skills-repo-badge').exists()).toBe(true)
    // The discovered listing lives in its own component/card now.
    expect(wrapper.find('.skills-item').exists()).toBe(false)
  })

  // The URL alone is long and gets ellipsized on narrow screens (issue #794),
  // so each row also shows a readable, untruncated "host/org/repo" name.
  it('shows a readable repo name above the URL', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      { url: 'https://github.com/org/skills.git', slug: 'skills-1234', has_token: false },
      { url: 'git@github.com:team/tools.git', slug: 'tools-99', has_token: false },
      { url: 'https://git.example.com:8443/a/b/', slug: 'b-1', has_token: false },
      { url: 'ssh://me@git.example.com:22/x/y.git', slug: 'y-1', has_token: false },
      { url: 'git@host:/abs/repo.git', slug: 'repo-1', has_token: false },
    ])))
    const wrapper = mountSetting()
    await flushPromises()

    const names = wrapper.findAll('.skills-repo-name').map(n => n.text())
    expect(names).toEqual([
      'github.com/org/skills',
      'github.com/team/tools',
      'git.example.com:8443/a/b',
      'me@git.example.com:22/x/y',
      'host/abs/repo',
    ])
    // The raw URL is still shown underneath, untouched.
    expect(wrapper.findAll('.skills-repo-url').map(n => n.text())).toEqual([
      'https://github.com/org/skills.git',
      'git@github.com:team/tools.git',
      'https://git.example.com:8443/a/b/',
      'ssh://me@git.example.com:22/x/y.git',
      'git@host:/abs/repo.git',
    ])
    // The ellipsized URL keeps a tooltip so the full address is reachable on
    // a phone-sized screen too.
    expect(wrapper.findAll('.skills-repo-url')[0].attributes('title')).toBe('https://github.com/org/skills.git')
  })

  it('adds a repo by patching the whole array', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/a/one.git', slug: 'one-1', has_token: false }],
    )))
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-repo-add input').setValue('https://github.com/b/two.git')
    await wrapper.find('.skills-repo-add .fbtn-primary').trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('skills.repos', [
      { url: 'https://github.com/a/one.git', slug: 'one-1', token: '' },
      { url: 'https://github.com/b/two.git', slug: '', token: '' },
    ])
  })

  // Adding a repo has no local checkout yet: the config PATCH only persists it
  // (the server deliberately keeps network IO out of the config write lock), so
  // the card must kick a sync itself or the new remote stays undiscovered until
  // the periodic worker runs hours later.
  it('triggers a sync immediately after adding a repo', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/refresh') {
        return { ok: true, json: async () => ({ ok: true, skill_count: 1, errors: {} }) } as unknown as Response
      }
      return skillsResponse()
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-repo-add input').setValue('https://github.com/b/two.git')
    await wrapper.find('.skills-repo-add .fbtn-primary').trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/skills/refresh', { method: 'POST' })
  })

  // A save the server rejected must not start a sync: there is nothing new to
  // clone, and the user is already looking at the validation error.
  it('does not sync when the repo list fails to save', async () => {
    setServerValue.mockRejectedValueOnce(new Error('repo save failed'))
    const fetchMock = vi.fn(async () => skillsResponse())
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-repo-add input').setValue('https://github.com/b/two.git')
    await wrapper.find('.skills-repo-add .fbtn-primary').trigger('click')
    await flushPromises()

    expect(fetchMock).not.toHaveBeenCalledWith('/api/skills/refresh', expect.anything())
    expect(wrapper.text()).toContain('repo save failed')
  })

  it('removes a repo by patching the remaining array', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([
      { url: 'https://github.com/a/one.git', slug: 'one-1', has_token: false },
      { url: 'https://github.com/b/two.git', slug: 'two-2', has_token: false },
    ])))
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.findAll('.skills-repo .fbtn')[0].trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('skills.repos', [
      { url: 'https://github.com/b/two.git', slug: 'two-2', token: '' },
    ])
  })

  it('never pre-fills a stored token', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/a/one.git', slug: 'one-1', has_token: true }],
    )))
    const wrapper = mountSetting()
    await flushPromises()

    // The server never returns the token, so the field must start empty.
    const input = wrapper.find('.skills-repo .skills-input')
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('sends a typed per-row token with the next patch', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/a/one.git', slug: 'one-1', has_token: true }],
    )))
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-repo .skills-input').setValue('new-token')
    await wrapper.find('.skills-repo-add input').setValue('https://github.com/b/two.git')
    await wrapper.find('.skills-repo-add .fbtn-primary').trigger('click')
    await flushPromises()

    const call = setServerValue.mock.calls.find(c => c[0] === 'skills.repos')
    expect(call).toBeTruthy()
    const payload = call![1] as Array<{ url: string; token: string }>
    expect(payload[0]).toEqual({ url: 'https://github.com/a/one.git', slug: 'one-1', token: 'new-token' })
  })

  it('posts to the refresh endpoint and surfaces per-repo errors', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/refresh') {
        return { ok: true, json: async () => ({ ok: false, skill_count: 1, errors: { broken: 'clone failed' } }) } as unknown as Response
      }
      return skillsResponse()
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    const refreshBtn = wrapper.findAll('.skills-sync .fbtn')[0]
    await refreshBtn.trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/skills/refresh', { method: 'POST' })
    expect(wrapper.text()).toContain('clone failed')
  })

  // Without a selected project there is nothing to scope a repo to, so the
  // scope switch is inert and the card explains why. There is only ONE list and
  // ONE add row now — no separate global/project sections.
  it('explains that a project must be selected before a repo can be scoped to it', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse()))

    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.text()).toContain('Select a project first.')
    expect(wrapper.findAll('.skills-repo-add')).toHaveLength(1)
    const scopeSwitch = wrapper.find('.skills-repo-add .skills-scope input')
    expect((scopeSwitch.element as HTMLInputElement).disabled).toBe(true)
  })

  it('renders global and project repos in one list, with the scope switch on', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/org/global.git', slug: 'global-1', has_token: false }],
      [],
      0,
      {
        id: 7,
        path: '/work/alpha',
        repos: [{ url: 'https://github.com/org/project.git', slug: 'project-2', has_token: false }],
      },
    )))

    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.text()).toContain('https://github.com/org/project.git')
    expect(wrapper.text()).toContain('Current project: alpha')
    expect(wrapper.text()).not.toContain('Select a project first.')
    // One flat list: two rows, the project one's switch on and STILL usable —
    // flipping back to global is the only way to change a row's scope.
    const rows = wrapper.findAll('.skills-repo')
    expect(rows).toHaveLength(2)
    const inputs = rows.map(r => r.find('.skills-scope input').element as HTMLInputElement)
    expect(inputs[0].checked).toBe(false)
    expect(inputs[0].disabled).toBe(false)
    expect(inputs[1].checked).toBe(true)
    expect(inputs[1].disabled).toBe(false)
  })

  // The switch must LOOK like a switch: only the hidden checkbox was rendered
  // before, so the row showed a bare label instead of a control.
  it('renders a visible switch track for every scope toggle', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse(
      [{ url: 'https://github.com/org/global.git', slug: 'global-1', has_token: false }],
      [],
      0,
      { id: 7, path: '/work/alpha', repos: [] },
    )))
    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.findAll('.skills-scope .settings-item__switch-track')).toHaveLength(2)
    for (const label of wrapper.findAll('.skills-scope')) {
      expect(label.find('.settings-item__switch').exists()).toBe(true)
    }
  })

  // Flipping the switch on the add row is how a repo joins the current
  // project: the entry must go to the scoped endpoint, never into the global
  // skills.repos array.
  it('adds a project-scoped repo when the add-row switch is on', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/project-repos') {
        return { ok: true, json: async () => ({ ok: true, repos: [] }) } as unknown as Response
      }
      if (url === '/api/skills/refresh?scope=project') {
        return { ok: true, json: async () => ({ ok: true, skill_count: 1, errors: {} }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', repos: [] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    const addRow = wrapper.find('.skills-repo-add')
    await addRow.findAll('input')[0].setValue('https://github.com/b/two.git')
    await addRow.findAll('input')[1].setValue('secret')
    await addRow.find('.skills-scope input').setValue(true)
    await addRow.find('.fbtn-primary').trigger('click')
    await flushPromises()

    const put = fetchMock.mock.calls.find(c => c[0] === '/api/skills/project-repos')
    expect(put).toBeTruthy()
    expect(JSON.parse(String((put![1] as RequestInit).body))).toEqual({
      repos: [{ url: 'https://github.com/b/two.git', slug: '', token: 'secret' }],
    })
    expect(setServerValue).not.toHaveBeenCalledWith('skills.repos', expect.anything())
    expect(fetchMock).toHaveBeenCalledWith('/api/skills/refresh?scope=project', { method: 'POST' })
  })

  // Sync follows what the user is looking at: with a project selected the
  // project's repos are pulled too, so a repo they just added there is cloned
  // without a second click.
  it('syncs the project scope when a project is selected', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/refresh?scope=project') {
        return { ok: true, json: async () => ({ ok: true, skill_count: 1, errors: {} }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', repos: [] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.findAll('.skills-sync .fbtn')[0].trigger('click')
    await flushPromises()

    expect(fetchMock).toHaveBeenCalledWith('/api/skills/refresh?scope=project', { method: 'POST' })
  })

  // The project list is written through its own endpoint: the config PATCH only
  // owns the global array, and sending a project's repos there would need every
  // other project's list in the payload.
  it('saves a project repo through the scoped endpoint and syncs that scope', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/project-repos') {
        return { ok: true, json: async () => ({ ok: true, repos: [] }) } as unknown as Response
      }
      if (url === '/api/skills/refresh?scope=project') {
        return { ok: true, json: async () => ({ ok: true, skill_count: 1, errors: {} }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', repos: [] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    const projectAdd = wrapper.find('.skills-repo-add')
    await projectAdd.findAll('input')[0].setValue('https://github.com/b/two.git')
    await projectAdd.find('.skills-scope input').setValue(true)
    await projectAdd.find('.fbtn-primary').trigger('click')
    await flushPromises()

    const put = fetchMock.mock.calls.find(c => c[0] === '/api/skills/project-repos')
    expect(put).toBeTruthy()
    expect((put![1] as RequestInit).method).toBe('PUT')
    expect(JSON.parse(String((put![1] as RequestInit).body))).toEqual({
      repos: [{ url: 'https://github.com/b/two.git', slug: '', token: '' }],
    })
    // setServerValue writes the GLOBAL array; a project repo must never go there.
    expect(setServerValue).not.toHaveBeenCalledWith('skills.repos', expect.anything())
    expect(fetchMock).toHaveBeenCalledWith('/api/skills/refresh?scope=project', { method: 'POST' })
  })

  // Isolated from the directory card's error state (they used to share one ref).
  //
  // useSkillsState is a MODULE-LEVEL singleton, so an earlier test's failure
  // would still be set here. Reset the two error refs rather than weakening the
  // assertion — the point is that THIS card shows nothing when its own save did
  // not fail.
  it('shows no error when nothing failed in this card', async () => {
    const { reposError, syncError, dirsError } = useSkillsState()
    reposError.value = ''
    syncError.value = ''
    // A directory-card error must not appear here at all.
    dirsError.value = 'directory card failed'

    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.find('.skills-error').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('directory card failed')
  })

})
