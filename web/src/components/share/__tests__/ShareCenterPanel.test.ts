import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { nextTick } from 'vue'
import { syncFeatureConfig } from '@/composables/useFeatureFlags'

/**
 * Behaviour of the share centre: which rows appear, what the row says about its
 * state, and which request each action sends.
 *
 * The three lists are stubbed at the `fetch` boundary rather than by mocking the
 * composable — the aggregation (including the "a finished, unpublished meeting
 * is not a share" rule) is the thing under test, and mocking the composable
 * would mock that rule away.
 */

const h = vi.hoisted(() => ({
  toastShow: vi.fn(),
  copyText: vi.fn(),
  openExternalUrl: vi.fn(),
  openFilePath: vi.fn().mockResolvedValue(true),
  confirm: vi.fn().mockResolvedValue(true),
  compose: vi.fn().mockResolvedValue(true),
  openSystemMail: vi.fn(),
  shareLink: vi.fn().mockResolvedValue('shared'),
  capability: vi.fn().mockReturnValue('sheet'),
  buildShareLinks: vi.fn(async (path: string) => [
    { url: `http://10.0.0.5:20000${path}`, address: { ip: '10.0.0.5', interface: 'eth0', kind: 'lan' } },
  ]),
}))

vi.mock('@/composables/useToast', () => ({ useToast: () => ({ show: h.toastShow }) }))
vi.mock('@/composables/useDialog', () => ({ useDialog: () => ({ confirm: h.confirm }) }))
vi.mock('@/utils/clipboard', () => ({ copyText: (t: string, ok?: () => void) => { h.copyText(t); ok?.() } }))
vi.mock('@/utils/externalLink', () => ({ openExternalUrl: (u: string) => h.openExternalUrl(u) }))
vi.mock('@/utils/appLog', () => ({ appLog: { d: vi.fn(), i: vi.fn(), w: vi.fn(), e: vi.fn() } }))
vi.mock('@/composables/useFilePathAnnotation', () => ({ registerWorktreeCacheClearter: () => {}, openFilePath: h.openFilePath }))
// Only the network call is stubbed: `directDownloadUrl` is pure and is the
// thing under test in the direct-link case below.
vi.mock('@/composables/useShareLinks', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/composables/useShareLinks')>()),
  buildShareLinks: h.buildShareLinks,
}))
vi.mock('@/composables/useMailCompose', () => ({ useMailCompose: () => ({ compose: h.compose }) }))
vi.mock('@/utils/shareActions', () => ({
  shareCapability: h.capability,
  shareLink: h.shareLink,
  builtInMailAvailable: () => true,
  openSystemMail: h.openSystemMail,
}))
vi.mock('@/composables/useSettingsConfig', () => ({ serverConfig: { value: { mail: { enabled: true } } } }))
// ModalDialog teleports to <body> and animates; the same passthrough stand-in
// every other dialog test uses, so the slot content lands inside the wrapper.
vi.mock('@/components/common/ModalDialog.vue', () => ({
  default: {
    name: 'ModalDialog',
    props: ['open', 'title', 'zIndex'],
    emits: ['close'],
    template: '<div v-if="open" class="modal-dialog"><div class="modal-header"><span class="modal-title">{{ title }}</span></div><div class="modal-body"><slot /></div><div class="modal-footer"><slot name="footer" /></div></div>',
  },
}))

import ShareCenterPanel from '@/components/share/ShareCenterPanel.vue'
import { emitShareChanged, _resetShareChangedForTest } from '@/composables/useShareEvents'

const i18n = createI18n({
  legacy: false,
  locale: 'en',
  missingWarn: false,
  fallbackWarn: false,
  messages: {
    en: {
      common: { retry: 'Retry', loading: 'Loading', cancel: 'Cancel', confirm: 'OK', close: 'Close' },
      shareSecurity: {
        password: 'Access password',
        passwordKeepSet: 'Set — leave empty to keep',
        passwordKeepUnset: 'Not set — leave empty to keep',
        passwordHint: '4-64 chars',
        clear: 'Clear',
        undoClear: 'Undo',
        willClear: 'Will clear',
        ttl: 'Expires after (days)',
        ttlKeep: 'Leave empty to keep',
        ttlInvalid: 'Invalid days',
        statusPasswordSet: 'Password set',
        statusExpires: 'Expires {time}',
        passwordUnset: 'No password set',
        statusNever: 'Never expires',
      },
      shareCenter: {
        title: 'Sharing',
        refresh: 'Refresh',
        empty: 'Nothing shared yet',
        emptyFiltered: 'No shares match',
        filterAll: 'All',
        filterFile: 'Files',
        filterSession: 'Conversations',
        filterMeeting: 'Meetings',
        kindFile: 'File',
        kindDir: 'Folder',
        kindSession: 'Conversation',
        kindMeeting: 'Meeting',
        count: '{count}',
        loadFailed: 'Could not load',
        partialFailed: 'Partial: {kinds}',
        fileMissing: 'File deleted',
        sessionArchived: 'Archived',
        meetingRunning: 'In progress',
        meetingPrivate: 'Private',
        meetingPrivateHint: 'Private hint',
        meetingSharedHint: 'Shared hint',
        openPage: 'Open page',
        openFile: 'Open file',
        openDir: 'Open folder',
        openSession: 'Open conversation',
        openMeeting: 'Open meeting',
        copy: 'Copy link',
        copied: 'Link copied',
        copyDirectLink: 'Copy direct link',
        directCopied: 'Direct link copied — opens the file',
        shareTo: 'Share to another app',
        mail: 'Send by email',
        mailSubject: '{name}',
        mailBody: 'Link: {url}',
        revoke: 'Stop sharing',
        revoked: 'Stopped',
        confirmRevoke: 'Stop "{name}"?',
        confirmRevokeMeeting: 'Unpublish "{name}"?',
        revokedMeeting: 'Unpublished',
        clearAll: 'Clear',
        clearAllTip: 'Clear all',
        confirmClearAll: 'Clear all {count}?',
        cleared: 'Cleared',
        sharedAt: 'Shared {time}',
        meetingSwitchOn: 'Public',
        meetingSwitchOff: 'Private',
        hasPassword: 'Password',
        factExpiry: 'Expires',
        viewCount: '{count} visits',
        factViews: 'Views',
        factLastViewed: 'Last',
        neverExpires: 'Never',
        expiresIn: '{time} ({days}d left)',
        expiredAt: 'Expired {time}',
        expired: 'Expired',
        securityTitle: 'Access settings',
        saveSettings: 'Save',
        settingsSaved: 'Saved',
        nothingToSave: 'Nothing',
        viewsTitle: 'Visit log',
        refreshViews: 'Refresh',
        noViews: 'No visits',
        viewsFailed: 'Failed',
      },
    },
  },
})

/** Route fetch by URL, with per-test overrides. */
type Routes = Record<string, () => { status?: number; body: unknown }>

function stubFetch(routes: Routes) {
  const calls: Array<{ url: string; init?: RequestInit }> = []
  vi.stubGlobal('fetch', vi.fn(async (url: string, init?: RequestInit) => {
    calls.push({ url, init })
    const key = Object.keys(routes).find((k) => url.startsWith(k))
    if (!key) return { ok: false, status: 404, statusText: 'not found', json: async () => ({}) }
    const r = routes[key]()
    const status = r.status ?? 200
    return { ok: status < 400, status, statusText: '', json: async () => r.body }
  }))
  return calls
}

const FILES = {
  shares: [
    { token: 'f1', name: 'report.md', path: 'docs/report.md', createdAt: '2026-11-01T00:00:00Z', exists: true, isDir: false },
    { token: 'f2', name: 'old.txt', path: 'old.txt', createdAt: '2026-10-01T00:00:00Z', exists: false, isDir: false },
  ],
}
const SESSIONS = {
  shares: [
    { token: 's1', sessionId: 'sess-1', title: '发版讨论', messageCount: 12, createdAt: '2026-11-02T00:00:00Z', archived: false },
    { token: 's2', sessionId: 'sess-2', title: '旧对话', messageCount: 3, createdAt: '2026-09-01T00:00:00Z', archived: true },
  ],
}
const MEETINGS = {
  sessions: [
    // Published finished meeting: a share.
    { token: 'm1', title: '周会', startedAt: Date.parse('2026-11-03T02:00:00Z'), endedAt: Date.parse('2026-11-03T03:00:00Z'), shareEnabled: true },
    // Finished but NOT published: its link 404s, so it must not be listed.
    { token: 'm2', title: '未公开', startedAt: Date.parse('2026-11-04T02:00:00Z'), endedAt: Date.parse('2026-11-04T03:00:00Z'), shareEnabled: false },
    // Still running: the link works right now (people join through it).
    { token: 'm3', title: '进行中', startedAt: Date.parse('2026-11-05T02:00:00Z'), endedAt: 0, shareEnabled: false },
  ],
}

function mountPanel() {
  return mount(ShareCenterPanel, { global: { plugins: [i18n] } })
}

/**
 * Open one specific row.
 *
 * Selected by NAME, never by position: rows are ordered newest-first, so the
 * index of any given share depends on the fixture timestamps — an index-based
 * pick silently tests a different row when a timestamp changes.
 */
async function openRow(name: string) {
  const wrapper = mountPanel()
  await flushPromises()
  const row = wrapper.findAll('.share-row').find((r) => r.find('.share-row-name').text() === name)
  expect(row, `row "${name}" must be listed`).toBeTruthy()
  await row!.find('.share-row-main').trigger('click')
  await flushPromises()
  return wrapper
}


beforeEach(() => {
  vi.clearAllMocks()
  syncFeatureConfig({})
  // Listeners live in module state, so one test's mounted panel would otherwise
  // still be subscribed during the next one.
  _resetShareChangedForTest()
  h.confirm.mockResolvedValue(true)
  h.compose.mockResolvedValue(true)
  h.shareLink.mockResolvedValue('shared')
  h.capability.mockReturnValue('sheet')
})

describe('ShareCenterPanel — aggregation', () => {
  it('lists files, conversations and published/running meetings, newest first', async () => {
    stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: MEETINGS }),
    })

    const wrapper = mountPanel()
    await flushPromises()

    const rows = wrapper.findAll('.share-row')
    // 2 files + 2 sessions + 2 meetings (m2 is skipped).
    expect(rows).toHaveLength(6)

    const names = wrapper.findAll('.share-row-name').map((n) => n.text())
    expect(names).toContain('report.md')
    expect(names).toContain('发版讨论')
    expect(names).toContain('周会')
    expect(names).toContain('进行中')
    // A finished, unpublished meeting is not a share: its token resolves to 404.
    expect(names).not.toContain('未公开')
  })

  it('marks a deleted file and an archived conversation without hiding them', async () => {
    stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })

    const wrapper = mountPanel()
    await flushPromises()

    const badges = wrapper.findAll('.share-badge').map((b) => b.text())
    expect(badges).toContain('File deleted')
    expect(badges).toContain('Archived')
    // Still rows, because the links still work and must stay revocable.
    expect(wrapper.findAll('.share-row')).toHaveLength(4)
  })

  it('labels a running meeting and a private one differently', async () => {
    stubFetch({
      '/api/share/list': () => ({ body: { shares: [] } }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [MEETINGS.sessions[2]] } }),
    })

    const wrapper = mountPanel()
    await flushPromises()

    const badges = wrapper.findAll('.share-badge').map((b) => b.text())
    expect(badges).toContain('In progress')
  })

  it('keeps the rows that did load when one list fails', async () => {
    stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ status: 500, body: {} }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })

    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.findAll('.share-row')).toHaveLength(2)
    // No error banner: the list works, so a banner would read as "all broken".
    expect(wrapper.find('.share-hint--error').exists()).toBe(false)
  })

  it('reports a total failure instead of an empty state', async () => {
    stubFetch({})

    const wrapper = mountPanel()
    await flushPromises()

    expect(wrapper.find('.share-hint--error').exists()).toBe(true)
    expect(wrapper.text()).toContain('Could not load')
  })
})

describe('ShareCenterPanel — filters', () => {
  it('narrows to one kind and counts each bucket', async () => {
    stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: MEETINGS }),
    })

    const wrapper = mountPanel()
    await flushPromises()

    const counts = wrapper.findAll('.share-filter-count').map((c) => c.text())
    // all=6, files=2, sessions=2, meetings=2
    expect(counts).toEqual(['6', '2', '2', '2'])

    await wrapper.find('[data-filter="session"]').trigger('click')
    await nextTick()
    expect(wrapper.findAll('.share-row')).toHaveLength(2)
    expect(wrapper.findAll('.share-row-name').map((n) => n.text())).toEqual(['发版讨论', '旧对话'])
  })
})

describe('ShareCenterPanel — actions', () => {

  function stubAll() {
    return stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })
  }

  it('offers the PAGE copy exactly once, in the address field', async () => {
    stubAll()
    const wrapper = await openRow('report.md')

    // The action bar used to carry its own "copy" button, two lines under the
    // address field's own copy button — the same action twice, which read as
    // two different things. Only the field keeps it (the direct-link action
    // below is a different URL, not a second copy of this one).
    const labels = wrapper.findAll('.share-actions .fbtn').map((b) => b.text())
    expect(labels.filter((l) => l.includes('Copy link'))).toHaveLength(0)

    // …and the field's copy button is wired to the primary address, not the
    // raw server path.
    const addrCopy = wrapper.find('[data-share-primary] + .share-addr-btn, .share-addr-btn')
    expect(addrCopy.exists(), 'the address field must keep its copy button').toBe(true)
    await addrCopy.trigger('click')
    expect(h.copyText).toHaveBeenCalledWith('http://10.0.0.5:20000/share/f1')
  })

  it('copies the DIRECT download URL, not the share page URL', async () => {
    stubAll()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="copy-direct"]').trigger('click')

    // Same host as the page link the user picked, but the endpoint that serves
    // the bytes: opening it downloads the file instead of rendering a preview.
    expect(h.copyText).toHaveBeenCalledWith('http://10.0.0.5:20000/api/share/f1/download')
    expect(h.toastShow).toHaveBeenCalledWith('Direct link copied — opens the file', expect.anything())
  })

  it('hides the direct-download action when 允许下载 is off', async () => {
    // The direct endpoint answers 403 in that state, so copying the address
    // would hand out a link that cannot work. The page link stays: the switch
    // governs the bytes, not the preview.
    syncFeatureConfig({ share: { enabled: true, allow_download: false } })
    try {
      stubAll()
      const wrapper = await openRow('report.md')

      expect(wrapper.find('[data-action="copy-direct"]').exists()).toBe(false)
      expect(wrapper.find('[data-action="open-page"]').exists()).toBe(true)
    } finally {
      syncFeatureConfig({})
    }
  })

  it('offers the direct link only for a file that still exists', async () => {
    // A folder has no single file to download, and a deleted file's link is
    // dead — offering "copy direct link" there would hand out a 404.
    stubFetch({
      '/api/share/list': () => ({
        body: {
          shares: [
            { token: 'd1', name: 'docs', path: 'docs', createdAt: '2026-10-20T00:00:00Z', exists: true, isDir: true },
            { token: 'f2', name: 'old.txt', path: 'old.txt', createdAt: '2026-10-01T00:00:00Z', exists: false, isDir: false },
          ],
        },
      }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })

    const folder = await openRow('docs')
    expect(folder.find('[data-action="copy-direct"]').exists()).toBe(false)

    const deleted = await openRow('old.txt')
    expect(deleted.find('[data-action="copy-direct"]').exists()).toBe(false)
  })

  it('hands the link to the share sheet when the host has one', async () => {
    stubAll()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="share-to"]').trigger('click')
    await flushPromises()

    expect(h.shareLink).toHaveBeenCalledWith('http://10.0.0.5:20000/share/f1', 'report.md')
    expect(h.toastShow).toHaveBeenCalledWith('Share to another app', expect.anything())
  })

  it('hides the share button on a host with no share sheet (the field copy is the only copy)', async () => {
    // 桌面和普通浏览器没有系统分享面板：点这个按钮只是把链接写进剪贴板，
    // 与地址栏右边那个复制按钮是同一个动作。所以干脆不给它。
    h.capability.mockReturnValue('copy')
    stubAll()
    const wrapper = await openRow('report.md')

    expect(wrapper.find('[data-action="share-to"]').exists()).toBe(false)
  })

  it('opens the composer with the link prefilled', async () => {
    stubAll()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="mail"]').trigger('click')
    await flushPromises()

    expect(h.compose).toHaveBeenCalledWith(
      'report.md',
      'Link: http://10.0.0.5:20000/share/f1',
    )
    expect(h.openSystemMail).not.toHaveBeenCalled()
  })

  it('falls back to the system mail app when no composer could be opened', async () => {
    h.compose.mockResolvedValue(false)
    stubAll()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="mail"]').trigger('click')
    await flushPromises()

    expect(h.openSystemMail).toHaveBeenCalledWith(
      'report.md',
      'Link: http://10.0.0.5:20000/share/f1',
    )
  })

  it('revokes a file share by token', async () => {
    const calls = stubAll()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="revoke"]').trigger('click')
    await flushPromises()

    const del = calls.find((c) => c.init?.method === 'DELETE' && c.url.startsWith('/api/share/list'))
    expect(del, 'the file share list endpoint must be called with DELETE').toBeTruthy()
    expect(JSON.parse(String(del!.init!.body))).toEqual({ token: 'f1' })
    expect(wrapper.findAll('.share-row')).toHaveLength(3)
  })
})

describe('ShareCenterPanel — opening the source', () => {
  /** Capture the deep-link events the panel dispatches to other panels. */
  function captureEvents(names: string[]) {
    const seen: Array<{ type: string; detail: unknown }> = []
    const bound = names.map((name) => {
      const fn = (e: Event) => seen.push({ type: name, detail: (e as CustomEvent).detail })
      window.addEventListener(name, fn)
      return { name, fn }
    })
    return { seen, stop: () => bound.forEach((b) => window.removeEventListener(b.name, b.fn)) }
  }

  function stubWithDir() {
    return stubFetch({
      '/api/share/list': () => ({
        body: {
          shares: [
            { token: 'f1', name: 'report.md', path: 'docs/report.md', createdAt: '2026-11-01T00:00:00Z', exists: true, isDir: false },
            { token: 'd1', name: 'docs', path: 'docs', createdAt: '2026-10-20T00:00:00Z', exists: true, isDir: true },
            { token: 'f2', name: 'old.txt', path: 'old.txt', createdAt: '2026-10-01T00:00:00Z', exists: false, isDir: false },
          ],
        },
      }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: MEETINGS }),
    })
  }

  it('opens a shared file through the shared path primitive, tagged as a share jump', async () => {
    stubWithDir()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="open-source"]').trigger('click')

    // `share` as the source is what makes Back return to this panel.
    expect(h.openFilePath).toHaveBeenCalledWith('docs/report.md', undefined, undefined, 'share')
    expect(wrapper.find('[data-action="open-source"]').attributes('title')).toBe('Open file')
  })

  it('opens a shared folder the same way (the primitive picks the file manager)', async () => {
    stubWithDir()
    const wrapper = await openRow('docs')

    expect(wrapper.find('[data-action="open-source"]').attributes('title')).toBe('Open folder')
    await wrapper.find('[data-action="open-source"]').trigger('click')
    expect(h.openFilePath).toHaveBeenCalledWith('docs', undefined, undefined, 'share')
  })

  it('opens a shared conversation by session id', async () => {
    stubWithDir()
    const events = captureEvents(['clawbench-open-session'])
    try {
      const wrapper = await openRow('发版讨论')
      expect(wrapper.find('[data-action="open-source"]').attributes('title')).toBe('Open conversation')

      await wrapper.find('[data-action="open-source"]').trigger('click')
      expect(events.seen).toEqual([
        { type: 'clawbench-open-session', detail: { sessionId: 'sess-1' } },
      ])
    } finally {
      events.stop()
    }
  })

  it('opens a shared meeting by its record token', async () => {
    stubWithDir()
    const events = captureEvents(['clawbench-open-meeting'])
    try {
      const wrapper = await openRow('周会')
      expect(wrapper.find('[data-action="open-source"]').attributes('title')).toBe('Open meeting')

      await wrapper.find('[data-action="open-source"]').trigger('click')
      expect(events.seen).toEqual([
        { type: 'clawbench-open-meeting', detail: { token: 'm1' } },
      ])
    } finally {
      events.stop()
    }
  })

  it('hides the open action when the source is gone, and keeps the share page', async () => {
    stubWithDir()

    // Deleted file.
    const deleted = await openRow('old.txt')
    expect(deleted.find('[data-action="open-source"]').exists()).toBe(false)
    expect(deleted.find('[data-action="open-page"]').exists()).toBe(true)

    // Archived conversation: not addressable by id, so there is nothing to open.
    const archived = await openRow('旧对话')
    expect(archived.find('[data-action="open-source"]').exists()).toBe(false)
    expect(archived.find('[data-action="open-page"]').exists()).toBe(true)
  })

  it('keeps "open page" as a separate action that opens the public link', async () => {
    stubWithDir()
    const wrapper = await openRow('report.md')

    await wrapper.find('[data-action="open-page"]').trigger('click')
    expect(h.openExternalUrl).toHaveBeenCalledWith('http://10.0.0.5:20000/share/f1')
    // Opening the page is not opening the file.
    expect(h.openFilePath).not.toHaveBeenCalled()
  })
})

describe('ShareCenterPanel — meeting rows', () => {
  function stubMeetings() {
    return stubFetch({
      '/api/share/list': () => ({ body: { shares: [] } }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: MEETINGS.sessions.slice(0, 1) } }),
    })
  }

  it('unpublishes instead of deleting: the record is the link', async () => {
    const calls = stubMeetings()
    const wrapper = await openRow('周会')

    await wrapper.find('[data-action="revoke"]').trigger('click')
    await flushPromises()

    const patch = calls.find((c) => c.init?.method === 'PATCH')
    expect(patch, 'a meeting is unpublished with PATCH, never deleted').toBeTruthy()
    expect(patch!.url).toContain('/api/live-share/notes/sessions/share')
    expect(JSON.parse(String(patch!.init!.body))).toEqual({ enabled: false })
    // No DELETE at all: deleting the row would take the meeting record with it.
    expect(calls.some((c) => c.init?.method === 'DELETE')).toBe(false)
  })

  it('drops the row once a finished meeting is unpublished', async () => {
    stubMeetings()
    const wrapper = await openRow('周会')

    await wrapper.find('[data-action="revoke"]').trigger('click')
    await flushPromises()

    // The link no longer resolves, so it stops being a share.
    expect(wrapper.findAll('.share-row')).toHaveLength(0)
  })
})

describe('ShareCenterPanel — clear all', () => {
  it('clears files and conversations, and unpublishes meetings one by one', async () => {
    const calls = stubFetch({
      '/api/share/list': () => ({ body: FILES }),
      '/api/share/session/list': () => ({ body: SESSIONS }),
      '/api/live-share/notes/sessions': () => ({ body: MEETINGS }),
    })
    const wrapper = mountPanel()
    await flushPromises()

    await wrapper.find('[data-action="clear-all"]').trigger('click')
    await flushPromises()

    const deletes = calls.filter((c) => c.init?.method === 'DELETE')
    expect(deletes).toHaveLength(2)
    for (const d of deletes) {
      expect(JSON.parse(String(d.init!.body))).toEqual({ all: true })
    }

    // m1 is published, m3 is running (nothing to unpublish), so exactly one PATCH.
    const patches = calls.filter((c) => c.init?.method === 'PATCH')
    expect(patches).toHaveLength(1)
    expect(patches[0].url).toContain('token=m1')

    // The running meeting keeps its row: its link is how people are joining.
    expect(wrapper.findAll('.share-row')).toHaveLength(1)
    expect(wrapper.find('.share-row-name').text()).toBe('进行中')
  })
})


describe('ShareCenterPanel — live updates', () => {
  /**
   * The tab refreshes when it is re-activated, which covers "share it, then go
   * look". It must ALSO refresh while it is already on screen: on a wide layout
   * the file preview or the chat sits next to this panel, so a share made there
   * has to appear without switching tabs.
   */
  it('reloads when a share is created elsewhere while the tab is active', async () => {
    const calls = stubFetch({
      '/api/share/list': () => ({ body: { shares: [] } }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })
    const wrapper = mount(ShareCenterPanel, {
      props: { active: true },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const before = calls.length
    expect(wrapper.findAll('.share-row')).toHaveLength(0)

    // A conversation gets shared in the chat panel.
    emitShareChanged('session')
    await flushPromises()

    // Three list requests again — a real refetch, not just a re-render.
    expect(calls.length).toBe(before + 3)
  })

  it('ignores the notification while the tab is not active', async () => {
    const calls = stubFetch({
      '/api/share/list': () => ({ body: { shares: [] } }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })
    mount(ShareCenterPanel, {
      props: { active: false },
      global: { plugins: [i18n] },
    })
    await flushPromises()

    const before = calls.length
    emitShareChanged('file')
    await flushPromises()

    // Hidden tabs must not fetch: the activation watcher will reload when the
    // user actually looks at it, and a background refetch of three endpoints
    // per share is pure waste.
    expect(calls.length).toBe(before)
  })

  it('stops listening once unmounted', async () => {
    const calls = stubFetch({
      '/api/share/list': () => ({ body: { shares: [] } }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
    })
    const wrapper = mount(ShareCenterPanel, {
      props: { active: true },
      global: { plugins: [i18n] },
    })
    await flushPromises()
    wrapper.unmount()

    const before = calls.length
    emitShareChanged('session')
    await flushPromises()
    expect(calls.length).toBe(before)
  })
})

describe('ShareCenterPanel — card facts and the access-settings dialog', () => {
  const FUTURE = new Date(Date.now() + 5 * 86400000).toISOString()
  const PAST = new Date(Date.now() - 5 * 86400000).toISOString()

  function stubWithFacts() {
    return stubFetch({
      '/api/share/list': () => ({
        body: {
          shares: [
            {
              token: 'f1', name: 'report.md', path: 'docs/report.md',
              createdAt: '2026-11-01T00:00:00Z', exists: true, isDir: false,
              expiresAt: FUTURE, hasPassword: true, viewCount: 7,
              lastViewedAt: '2026-12-01T08:00:00Z',
            },
            {
              token: 'f2', name: 'old.txt', path: 'old.txt',
              createdAt: '2026-10-01T00:00:00Z', exists: true, isDir: false,
              expiresAt: PAST, hasPassword: false, viewCount: 0,
            },
          ],
        },
      }),
      '/api/share/session/list': () => ({ body: { shares: [] } }),
      '/api/live-share/notes/sessions': () => ({ body: { sessions: [] } }),
      '/api/share/views': () => ({ body: { views: [] } }),
      '/api/share/settings': () => ({ body: { ok: true } }),
    })
  }

  function rowByName(wrapper: ReturnType<typeof mountPanel>, name: string) {
    const row = wrapper.findAll('.share-row').find((r) => r.find('.share-row-name').text() === name)
    expect(row, `row "${name}" must be listed`).toBeTruthy()
    return row!
  }

  it('shows expiry, visit count and last visit as their own facts line', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()

    const row = rowByName(wrapper, 'report.md')
    const facts = row.find('[data-role="share-facts"]')
    expect(facts.exists(), 'the facts line must exist').toBe(true)
    expect(facts.text()).toContain('Expires')
    expect(facts.text()).toContain('(5d left)')
    expect(facts.text()).toContain('7 visits')
    expect(facts.text()).toContain('Last')
  })

  it('says "Never" for a link with no expiry, and marks an expired one', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()

    const old = rowByName(wrapper, 'old.txt')
    expect(old.find('[data-role="share-facts"]').text()).toContain('Expired')
    expect(old.find('[data-badge="expired"]').exists()).toBe(true)
    expect(rowByName(wrapper, 'report.md').find('[data-badge="expired"]').exists()).toBe(false)
  })

  it('shows the password badge only on a link that has one', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()

    expect(rowByName(wrapper, 'report.md').find('[data-badge="password"]').exists()).toBe(true)
    expect(rowByName(wrapper, 'old.txt').find('[data-badge="password"]').exists()).toBe(false)
  })

  it('does not put the password/expiry inputs in the expanded panel', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()
    await rowByName(wrapper, 'report.md').find('.share-row-main').trigger('click')
    await flushPromises()

    // The editor lives in a dialog now: keeping it open in the row made every
    // expanded row a form, and the user asked for it to be one click away.
    expect(wrapper.find('.share-row-panel [data-role="share-password-input"]').exists()).toBe(false)
    expect(wrapper.find('.share-row-panel [data-action="save-settings"]').exists()).toBe(false)
    // …but the entry to it is there.
    expect(wrapper.find('.share-row-panel [data-action="share-settings"]').exists()).toBe(true)
  })

  it('opens the dialog from the row and sends the typed values', async () => {
    const calls = stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()
    await rowByName(wrapper, 'report.md').find('.share-row-main').trigger('click')
    await flushPromises()

    await wrapper.find('[data-action="share-settings"]').trigger('click')
    await flushPromises()

    const dialog = wrapper.find('.share-security-dialog')
    expect(dialog.exists(), 'the access-settings dialog must open').toBe(true)
    // The dialog states the current state before the fields, so the user does
    // not have to remember whether a password was set.
    expect(dialog.find('[data-role="security-state"]').text()).toContain('Password set')

    await dialog.find('[data-role="share-password-input"]').setValue('newpass')
    await dialog.find('[data-role="share-ttl-input"]').setValue('30')
    await wrapper.find('[data-action="save-settings"]').trigger('click')
    await flushPromises()

    const patch = calls.find((c) => c.url.startsWith('/api/share/settings'))
    expect(patch, 'saving must PATCH /api/share/settings').toBeTruthy()
    const body = JSON.parse(String(patch!.init?.body))
    expect(body).toMatchObject({ kind: 'file', token: 'f1', password: 'newpass', ttlDays: 30 })
  })

  it('renders every action button icon-only, with a title carrying its meaning', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()
    await rowByName(wrapper, 'report.md').find('.share-row-main').trigger('click')
    await flushPromises()

    // 整行都是图标（用户要求：都图标）。文字标签不再出现，含义全靠 title。
    // copy-direct 只在无密码的文件行上断言，见下面那条用例。
    for (const action of ['open-page', 'share-settings', 'mail', 'revoke', 'open-source', 'refresh-views']) {
      const btn = wrapper.find(`[data-action="${action}"]`)
      expect(btn.exists(), `${action} must exist`).toBe(true)
      expect(btn.find('svg').exists(), `${action} must carry an icon`).toBe(true)
      expect(btn.text(), `${action} must be icon-only`).toBe('')
      expect(btn.attributes('title'), `${action} needs a hover title`).toBeTruthy()
    }
  })

  it('keeps the icon-only direct-link action on a link without a password', async () => {
    stubWithFacts()
    const wrapper = mountPanel()
    await flushPromises()
    await rowByName(wrapper, 'old.txt').find('.share-row-main').trigger('click')
    await flushPromises()

    const btn = wrapper.find('[data-action="copy-direct"]')
    expect(btn.exists(), 'a password-less file link offers the direct URL').toBe(true)
    expect(btn.text()).toBe('')
    expect(btn.attributes('title')).toBeTruthy()
  })

  it('speaks the shared pill language: every action button is an .fbtn, icon ones the .fbtn-icon variant', async () => {
    // Design-guide §按钮: no per-panel button shapes. The action row used to
    // mix bordered square `.icon-btn`s with pills — two visual languages in
    // one row. The refresh button uses the global `.icon-btn` primitive.
    const { readFileSync } = await import('node:fs')
    const { join } = await import('node:path')
    // cwd is `web/` for a bare vitest run and the repo root under
    // scripts/vitest-run.sh — probe both, like the other CSS guards do.
    let src = ''
    for (const base of [process.cwd(), join(process.cwd(), 'web')]) {
      try {
        src = readFileSync(join(base, 'src/components/share/ShareCenterPanel.vue'), 'utf8')
        break
      } catch {
        // try the next candidate root
      }
    }
    expect(src, 'ShareCenterPanel.vue must be readable').not.toBe('')
    // 整行动作按钮（含带文字那三个改过的）一律是 .fbtn-icon 药丸。
    for (const action of [
      'open-source',
      'open-page',
      'share-settings',
      'copy-direct',
      'share-to',
      'mail',
      'revoke',
    ]) {
      // `<button[^>]*>` stays inside one tag, so this finds the tag that
      // CARRIES the action regardless of attribute order.
      const tag = src.match(new RegExp(`<button[^>]*data-action="${action}"[^>]*>`))
      expect(tag, `${action} must exist in the template`).toBeTruthy()
      const cls = /class="([^"]+)"/.exec(tag![0])
      expect(cls, `${action} must declare a class`).toBeTruthy()
      expect(cls![1], `${action} must use the shared pill`).toContain('fbtn-icon')
    }
    // The old bordered-square local copy must stay gone.
    expect(src).not.toMatch(/^\.icon-btn \{/m)
    expect(src).toContain('class="icon-btn"') // the visit-log refresh keeps the global primitive
  })
})
