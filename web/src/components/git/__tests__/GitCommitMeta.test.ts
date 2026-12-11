import { describe, expect, it, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string) => k, locale: { value: 'en' } }),
  createI18n: () => ({
    global: { locale: { value: 'en' } },
    install() {},
  }),
}))

vi.mock('@/composables/useFilePathAnnotation.ts', () => ({
  FILE_OPEN_ICON_SVG: '<svg class="file-open-icon"></svg>',
  // The shared markdown pipeline registers a worktree-cache clearer on import;
  // this module is mocked here, so the hook has to exist as a no-op.
  registerWorktreeCacheClearter: () => {},
}))

vi.mock('@/composables/useCommitDetailPopover.ts', () => ({
  fetchCommitDetail: vi.fn(() => Promise.resolve(null)),
}))

import GitCommitMeta from '@/components/git/GitCommitMeta.vue'

function mountMeta(props: Record<string, unknown>) {
  return mount(GitCommitMeta, { props })
}

describe('GitCommitMeta — file path rows', () => {
  it('renders file name + path rows when filePath is present', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
      filePath: 'web/src/foo.ts',
    })
    const rows = wrapper.findAll('.diff-meta-row')
    const fileRow = rows[0]
    const pathRow = rows[1]
    expect(fileRow.find('.diff-meta-label').text()).toBe('git.commitMeta.file')
    expect(fileRow.find('.diff-meta-value').text()).toBe('foo.ts')
    expect(pathRow.find('.diff-meta-label').text()).toBe('git.commitMeta.path')
    expect(pathRow.find('.diff-meta-value').text()).toBe('web/src/foo.ts')
    // Default panel still carries the commit identity (the change list keeps
    // it); only the diff header opts out via showCommitInfo=false.
    expect(rows[2].find('.diff-meta-label').text()).toBe('SHA')
  })

  it('hides the commit identity in the diff header (showCommitInfo=false)', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
      filePath: 'web/src/foo.ts',
      showCommitInfo: false,
    })
    const rows = wrapper.findAll('.diff-meta-row')
    expect(rows).toHaveLength(2) // file + path only
    expect(wrapper.text()).not.toContain('SHA')
  })

  it('renders nothing in the diff header before a file is selected', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
      showCommitInfo: false,
    })
    expect(wrapper.find('.diff-meta-panel').exists()).toBe(false)
  })

  it('shows the commit identity on the change list (no file selected)', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
    })
    const labels = wrapper.findAll('.diff-meta-label').map(l => l.text())
    expect(labels).toEqual([
      'SHA',
      'git.commitMeta.author',
      'git.commitMeta.time',
      'git.commitMeta.description',
    ])
  })

  it('shows file rows for working-tree meta too', () => {
    const wrapper = mountMeta({
      commit: { isWT: true },
      isWorkingTree: true,
      filePath: 'README.md',
    })
    const fileRows = wrapper.findAll('.diff-meta-row')
    expect(fileRows).toHaveLength(3) // file + path + description
    expect(fileRows[0].find('.diff-meta-value').text()).toBe('README.md')
    expect(fileRows[1].find('.diff-meta-value').text()).toBe('README.md')
    expect(fileRows[2].find('.diff-meta-label').text()).toBe('git.commitMeta.description')
  })

  it('omits file rows when filePath is empty', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
    })
    expect(wrapper.find('.diff-meta-file-name').exists()).toBe(false)
    expect(wrapper.find('.diff-meta-file-path').exists()).toBe(false)
    expect(wrapper.text()).toContain('SHA')
  })
})

describe('GitCommitMeta — file annotations', () => {
  const PATH = 'docs/spec/core/chat-flow.md'

  function mountWithPath(filePath = PATH) {
    return mountMeta({
      commit: { sha: 'a313de64deadbeef', author: 'xulongzhe', date: new Date().toISOString(), msg: 'feat' },
      filePath,
    })
  }

  it('emits open-file with the path when the file-name row is clicked', async () => {
    const wrapper = mountWithPath()
    await wrapper.find('.diff-meta-file-name').trigger('click')
    expect(wrapper.emitted('open-file')).toEqual([[PATH]])
  })

  it('emits reveal-file with the path when the path row is clicked', async () => {
    const wrapper = mountWithPath()
    await wrapper.find('.diff-meta-file-path').trigger('click')
    expect(wrapper.emitted('reveal-file')).toEqual([[PATH]])
    // The row must not open the file — that is the other row's action.
    expect(wrapper.emitted('open-file')).toBeFalsy()
  })

  it('renders an explicit button per row, each wired to its own action', async () => {
    const wrapper = mountWithPath()
    const buttons = wrapper.findAll('.diff-meta-open-btn')
    expect(buttons).toHaveLength(2)

    // The buttons repeat the row actions so the affordance is discoverable
    // without hovering the label.
    await buttons[0].trigger('click')
    expect(wrapper.emitted('open-file')).toEqual([[PATH]])
    expect(wrapper.emitted('reveal-file')).toBeFalsy()

    await buttons[1].trigger('click')
    expect(wrapper.emitted('reveal-file')).toEqual([[PATH]])
    // Neither action ran twice.
    expect(wrapper.emitted('open-file')).toHaveLength(1)
  })

  it('renders an icon inside each button', () => {
    const wrapper = mountWithPath()
    expect(wrapper.findAll('.diff-meta-open-btn svg')).toHaveLength(2)
  })

  it('uses the same jump icon for both rows', () => {
    const wrapper = mountWithPath()
    const [fileIcon, pathIcon] = wrapper.findAll('.diff-meta-open-btn svg').map(s => s.html())
    // Both rows jump somewhere, so they share the shared file-open glyph rather
    // than one of them inventing a folder icon.
    expect(fileIcon).toBe(pathIcon)
    expect(fileIcon).toContain('file-open-icon')
  })

  it('does not render annotation rows without a file path', () => {
    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: new Date().toISOString(), msg: 'fix' },
    })
    expect(wrapper.find('.diff-meta-annotation').exists()).toBe(false)
    expect(wrapper.find('.diff-meta-open-btn').exists()).toBe(false)
  })
})

describe('GitCommitMeta — commit body and line counts', () => {
  it('shows the message body and the totals once the detail lands', async () => {
    const { fetchCommitDetail } = await import('@/composables/useCommitDetailPopover')
    vi.mocked(fetchCommitDetail).mockResolvedValueOnce({
      sha: 'abc1234567',
      subject: 'fix: x',
      body: '第一段\n\n第二段',
      author: 'me',
      date: '2026-12-07T09:11:00+08:00',
      refs: [],
      parents: ['def'],
      isMerge: false,
      files: [],
      totalFiles: 3,
      added: 12,
      deleted: 4,
    })

    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: '2026-12-07T09:11:00+08:00', msg: 'fix: x' },
    })
    await flushPromises()

    expect(fetchCommitDetail).toHaveBeenCalledWith('abc1234567')
    expect(wrapper.find('.diff-meta-body').text()).toContain('第一段')
    expect(wrapper.text()).toContain('git.commitMeta.fileCount')
    expect(wrapper.find('.diff-meta-add').text()).toBe('+12')
    expect(wrapper.find('.diff-meta-del').text()).toBe('-4')
  })

  it('renders the message body as Markdown, not as literal text', async () => {
    const { fetchCommitDetail } = await import('@/composables/useCommitDetailPopover')
    vi.mocked(fetchCommitDetail).mockResolvedValueOnce({
      sha: 'abc1234567',
      subject: 'fix: x',
      body: '**重要**\n\n- 一\n- 二\n\n`code`',
      author: 'me',
      date: '2026-12-07T09:11:00+08:00',
      refs: [],
      parents: ['def'],
      isMerge: false,
      files: [],
      totalFiles: 0,
      added: 0,
      deleted: 0,
    })

    const wrapper = mountMeta({
      commit: { sha: 'abc1234567', author: 'me', date: '2026-12-07T09:11:00+08:00', msg: 'fix: x' },
    })
    await flushPromises()

    const body = wrapper.find('.diff-meta-body')
    expect(body.find('strong').text()).toBe('重要')
    expect(body.findAll('li')).toHaveLength(2)
    expect(body.find('code').text()).toBe('code')
    // The markdown source must not survive as visible text.
    expect(body.text()).not.toContain('**')
  })

  it('uses the same renderer the commit card uses', async () => {
    // One helper, two surfaces: a second pipeline is how the card and the panel
    // end up disagreeing about what a commit body looks like.
    const src = readFileSync(resolve(__dirname, '../../git/GitCommitMeta.vue'), 'utf-8')
    expect(src).toMatch(/from '@\/utils\/commitMessage\.ts'/)
    const card = readFileSync(resolve(__dirname, '../../git/CommitDetailContent.vue'), 'utf-8')
    expect(card).toMatch(/from '@\/utils\/commitMessage\.ts'/)
  })

  it('does not fetch anything for the working tree row', async () => {
    const { fetchCommitDetail } = await import('@/composables/useCommitDetailPopover')
    vi.mocked(fetchCommitDetail).mockClear()

    mountMeta({ commit: { isWT: true }, isWorkingTree: true })

    expect(fetchCommitDetail).not.toHaveBeenCalled()
  })

  it('drops a reply that arrives after the selection moved on', async () => {
    const { fetchCommitDetail } = await import('@/composables/useCommitDetailPopover')
    let resolveFirst: (v: unknown) => void = () => {}
    vi.mocked(fetchCommitDetail).mockImplementationOnce(() => new Promise((r) => { resolveFirst = r as (v: unknown) => void }))
    vi.mocked(fetchCommitDetail).mockResolvedValueOnce(null)

    const wrapper = mountMeta({ commit: { sha: 'first1', author: 'me', date: '', msg: 'one' } })
    await wrapper.setProps({ commit: { sha: 'second2', author: 'me', date: '', msg: 'two' } })

    resolveFirst({
      sha: 'first1', subject: 'one', body: 'stale body', author: 'me', date: '',
      refs: [], parents: [], isMerge: false, files: [], totalFiles: 0, added: 0, deleted: 0,
    })
    await flushPromises()

    expect(wrapper.find('.diff-meta-body').exists()).toBe(false)
  })
})
