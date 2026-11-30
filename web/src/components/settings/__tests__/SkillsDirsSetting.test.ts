import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import SkillsDirsSetting from '@/components/settings/SkillsDirsSetting.vue'

vi.mock('@/utils/appLog', () => ({
  appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() },
}))

// The local-directory card owns skills.dirs. The git-repo card is covered by
// SkillsReposSetting.test.ts.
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
          skillsDirProjectOnly: 'This project only',
          skillsDirProjectOnlyDesc: 'Only the current project sees it.',
          skillsDirProjectOnlyNoProject: 'Select a project first to scope it to one project.',
          skillsReposProjectName: 'Current project: {path}',
          skillsRepos: 'Git skill repositories',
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
  project?: { id: number; path: string; dirs?: string[] },
) {
  return {
    ok: true,
    json: async () => ({
      enabled: true,
      dirs: ['/tmp/skills'],
      refresh_hours: 6,
      last_sync_at: lastSyncAt,
      repos,
      skills,
      project_id: project?.id,
      project_path: project?.path,
      project_dirs: project?.dirs ?? [],
    }),
  } as unknown as Response
}

function mountSetting() {
  return mount(SkillsDirsSetting, { global: { plugins: [i18n] } })
}

describe('SkillsDirsSetting', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    serverValues = { 'skills.enabled': true }
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse()))
  })

  it('renders one row per configured directory', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse()))
    const wrapper = mountSetting()
    await flushPromises()

    // The fixture reports a single resolved dir.
    expect(wrapper.findAll('.skills-dir')).toHaveLength(1)
    expect((wrapper.find('.skills-dir .skills-input').element as HTMLInputElement).value).toBe('/tmp/skills')
  })

  it('adds a directory by patching the whole array', async () => {
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-dir-add input').setValue('/tmp/more')
    await wrapper.find('.skills-dir-add .fbtn-primary').trigger('click')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('skills.dirs', ['/tmp/skills', '/tmp/more'])
  })

  it('removes a directory by patching the remaining array', async () => {
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-dir .fbtn').trigger('click')
    await flushPromises()

    // Removing the only entry sends an empty array; the server keeps it empty
    // (there is no default directory to fall back to), so the row stays gone.
    expect(setServerValue).toHaveBeenCalledWith('skills.dirs', [])
  })

  it('edits a directory in place and sends the full array', async () => {
    const wrapper = mountSetting()
    await flushPromises()

    const input = wrapper.find('.skills-dir .skills-input')
    await input.setValue('/tmp/renamed')
    await input.trigger('change')
    await flushPromises()

    expect(setServerValue).toHaveBeenCalledWith('skills.dirs', ['/tmp/renamed'])
  })

  // The two cards persist different keys (skills.dirs vs skills.repos). They
  // used to share one error ref, so a directory validation failure painted the
  // error inside the git-repo card too.
  it('surfaces a save failure inside this card only', async () => {
    setServerValue.mockRejectedValueOnce(new Error('must be an absolute path'))
    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.find('.skills-dir-add input').setValue('relative/path')
    await wrapper.find('.skills-dir-add .fbtn-primary').trigger('click')
    await flushPromises()

    expect(wrapper.find('.skills-error').exists()).toBe(true)
    expect(wrapper.text()).toContain('must be an absolute path')
  })

  // One flat list with a per-row scope switch: global dirs first, then this
  // project's, which show the switch on and inert (moving an entry back to
  // global is a remove + add, not a silent flip).
  it('renders global and project dirs in one list with the scope switch on', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([], [], 0, {
      id: 7,
      path: '/work/alpha',
      dirs: ['/tmp/mine'],
    })))
    const wrapper = mountSetting()
    await flushPromises()

    const rows = wrapper.findAll('.skills-dir')
    expect(rows).toHaveLength(2)
    expect((rows[0].find('.skills-input').element as HTMLInputElement).value).toBe('/tmp/skills')
    expect((rows[1].find('.skills-input').element as HTMLInputElement).value).toBe('/tmp/mine')
    expect(wrapper.text()).toContain('Current project: alpha')

    const switches = rows.map(r => r.find('.skills-scope input').element as HTMLInputElement)
    expect(switches[0].checked).toBe(false)
    expect(switches[0].disabled).toBe(false)
    expect(switches[1].checked).toBe(true)
    // Both directions stay usable: the switch is the only way to change a
    // row's scope, so a project row must not be locked to "project only".
    expect(switches[1].disabled).toBe(false)
  })

  // The add row's switch is how a directory joins the current project: it must
  // go to the scoped endpoint, never into the global skills.dirs array.
  it('adds a project-scoped dir when the add-row switch is on', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/project-dirs') {
        return { ok: true, json: async () => ({ ok: true, dirs: [] }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', dirs: [] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    const addRow = wrapper.find('.skills-dir-add')
    await addRow.findAll('input')[0].setValue('/tmp/mine')
    await addRow.find('.skills-scope input').setValue(true)
    await addRow.find('.fbtn-primary').trigger('click')
    await flushPromises()

    const put = fetchMock.mock.calls.find(c => c[0] === '/api/skills/project-dirs')
    expect(put).toBeTruthy()
    expect((put![1] as RequestInit).method).toBe('PUT')
    expect(JSON.parse(String((put![1] as RequestInit).body))).toEqual({ dirs: ['/tmp/mine'] })
    expect(setServerValue).not.toHaveBeenCalledWith('skills.dirs', expect.anything())
  })

  // Removing a project row must go through the scoped endpoint; the global
  // list is a different owner.
  it('removes a project dir through the scoped endpoint', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/project-dirs') {
        return { ok: true, json: async () => ({ ok: true, dirs: [] }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', dirs: ['/tmp/mine'] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.findAll('.skills-dir')[1].find('.fbtn').trigger('click')
    await flushPromises()

    const put = fetchMock.mock.calls.find(c => c[0] === '/api/skills/project-dirs')
    expect(put).toBeTruthy()
    expect(JSON.parse(String((put![1] as RequestInit).body))).toEqual({ dirs: [] })
    expect(setServerValue).not.toHaveBeenCalled()
  })

  // The switch must LOOK like a switch. Rendering only the hidden checkbox left
  // a bare label next to the field, which reads as text rather than a control
  // (the user reported exactly that).
  it('renders a visible switch track for every scope toggle', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => skillsResponse([], [], 0, {
      id: 7,
      path: '/work/alpha',
      dirs: ['/tmp/mine'],
    })))
    const wrapper = mountSetting()
    await flushPromises()

    expect(wrapper.findAll('.skills-scope .settings-item__switch-track')).toHaveLength(3)
    for (const label of wrapper.findAll('.skills-scope')) {
      expect(label.find('.settings-item__switch').exists()).toBe(true)
    }
  })

  // Flipping a project row back to global is the only way to fix a wrong
  // scope, so it must reach BOTH endpoints: out of the project list first,
  // then into the global one.
  it('moves a project dir back to global when its switch is turned off', async () => {
    const fetchMock = vi.fn(async (url: string) => {
      if (url === '/api/skills/project-dirs') {
        return { ok: true, json: async () => ({ ok: true, dirs: [] }) } as unknown as Response
      }
      return skillsResponse([], [], 0, { id: 7, path: '/work/alpha', dirs: ['/tmp/mine'] })
    })
    vi.stubGlobal('fetch', fetchMock)

    const wrapper = mountSetting()
    await flushPromises()

    await wrapper.findAll('.skills-dir')[1].find('.skills-scope input').setValue(false)
    await flushPromises()

    const put = fetchMock.mock.calls.find(c => c[0] === '/api/skills/project-dirs')
    expect(put).toBeTruthy()
    expect(JSON.parse(String((put![1] as RequestInit).body))).toEqual({ dirs: [] })
    expect(setServerValue).toHaveBeenCalledWith('skills.dirs', ['/tmp/skills', '/tmp/mine'])
  })

  // Without a selected project there is nothing to scope to: the switch is
  // inert and the card says why.
  it('disables the scope switch when no project is selected', async () => {
    const wrapper = mountSetting()
    await flushPromises()

    const addSwitch = wrapper.find('.skills-dir-add .skills-scope input')
    expect((addSwitch.element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.text()).toContain('Select a project first to scope it to one project.')
  })
})
