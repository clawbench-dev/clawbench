import { describe, expect, it, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, nextTick, defineComponent } from 'vue'
import type { AcpSessionInfo } from '@/composables/useAcpSession'

// ── Mocks ──

const mockAcpLoadSession = vi.fn()
const mockLoadAcpSessions = vi.fn()

// Controllable refs for useAcpSession mock
const mockSessions = ref<AcpSessionInfo[]>([])
const mockLoading = ref(false)
const mockNextCursor = ref<string | null>(null)
const mockResuming = ref(false)

vi.mock('@/composables/useAcpSession', () => ({
  useAcpSession: () => ({
    acpSessions: mockSessions,
    acpSessionsLoading: mockLoading,
    acpResuming: mockResuming,
    acpSessionsNotSupported: ref(false),
    nextCursor: mockNextCursor,
    loadAcpSessions: mockLoadAcpSessions,
    acpLoadSession: mockAcpLoadSession,
  }),
}))

// IntersectionObserver mock
const mockObserve = vi.fn()
const mockDisconnect = vi.fn()
let observerCallback: IntersectionObserverCallback | null = null

beforeEach(() => {
  observerCallback = null
  vi.stubGlobal('IntersectionObserver', class {
    constructor(cb: IntersectionObserverCallback) {
      observerCallback = cb
      return { observe: mockObserve, disconnect: mockDisconnect }
    }
  })
})

afterEach(() => {
  vi.unstubAllGlobals()
})

vi.mock('@/composables/useSessionIdentity', () => ({
  currentAgentId: ref('agent-1'),
}))

const mockStoreState = vi.hoisted(() => ({ projectRoot: '/project' }))
const mockAgentBackend = vi.hoisted(() => ({ value: 'claude' }))
/** Per-agent record the drawer reads the session-list quirk from. */
const mockAgentRecord = vi.hoisted(() => ({ value: undefined as Record<string, unknown> | undefined }))
vi.mock('@/stores/app.ts', () => ({
  store: { state: mockStoreState },
}))

vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({
    getAgentBackend: () => mockAgentBackend.value,
    getAgentAvatar: () => '',
    getAgent: () => mockAgentRecord.value,
  }),
}))

vi.mock('@/utils/backendNames', () => ({
  getBackendDisplayName: (id: string) => (id === 'claude' ? 'Claude' : id),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

// formatRelativeTime (used by the drawer for timestamps) resolves through the
// app i18n singleton, so the module must exist even though the component itself
// only uses the vue-i18n composable. Keys are echoed so assertions can target
// the mapping rather than the translated string.
vi.mock('@/i18n', () => ({
  default: {
    global: {
      t: (key: string) => key,
      locale: { value: 'en' },
    },
  },
}))

vi.mock('lucide-vue-next', () => ({
  Eye: { name: 'EyeIcon', render: () => null },
  EyeOff: { name: 'EyeOffIcon', render: () => null },
  Import: { name: 'ImportIcon', render: () => null },
  LoaderCircle: { name: 'LoaderCircleIcon', render: () => null },
}))

vi.mock('@/components/common/BottomSheet.vue', () => ({
  default: defineComponent({
    name: 'BottomSheet',
    props: { open: Boolean, title: String, auto: Boolean, instant: Boolean, compact: Boolean, noHeader: Boolean, handleOnly: Boolean, transparentOverlay: Boolean, fullscreen: Boolean, closeGuard: Boolean },
    emits: ['close'],
    inheritAttrs: true,
    template: `
      <div class="bottom-sheet-overlay">
        <div class="bottom-sheet">
          <div class="bs-header"><slot name="header" /></div>
          <div class="bs-body"><slot /></div>
          <div class="bs-footer"><slot name="footer" /></div>
        </div>
      </div>`,
  }),
}))

vi.mock('@/components/common/AgentIcon.vue', () => ({
  default: defineComponent({
    name: 'AgentIcon',
    props: { backend: String, name: String, size: Number },
    template: '<span class="agent-icon" />',
  }),
}))

vi.mock('@/components/common/SearchInput.vue', () => ({
  default: defineComponent({
    name: 'SearchInput',
    props: { modelValue: String, placeholder: String },
    emits: ['update:modelValue'],
    template: '<input class="search-input-stub" :value="modelValue" />',
  }),
}))

import AcpSessionDrawer from '@/components/chat/AcpSessionDrawer.vue'

function mountDrawer() {
  return mount(AcpSessionDrawer, {
    props: { open: true, agentId: 'agent-1' },
  })
}

const testSession: AcpSessionInfo = { sessionId: 'acp-s1', title: 'Test', cwd: '/project', createdAt: '', updatedAt: '' }

describe('AcpSessionDrawer', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    mockSessions.value = []
    mockLoading.value = false
    mockNextCursor.value = null
    mockResuming.value = false
    mockStoreState.projectRoot = '/project'
    mockAgentBackend.value = 'claude'
    mockAgentRecord.value = undefined
  })

  describe('handleSelect', () => {
    it('emits select and close when acpLoadSession returns a valid sessionId', async () => {
      mockAcpLoadSession.mockResolvedValue('new-session-123')

      const wrapper = mountDrawer()
      await (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)
      await nextTick()

      expect(mockAcpLoadSession).toHaveBeenCalledWith('acp-s1')
      expect(wrapper.emitted('select')).toBeTruthy()
      expect(wrapper.emitted('select')![0]).toEqual(['new-session-123'])
      expect(wrapper.emitted('close')).toBeTruthy()
    })

    it('does not emit select when acpLoadSession returns not-found', async () => {
      mockAcpLoadSession.mockResolvedValue('not-found')

      const wrapper = mountDrawer()
      await (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)
      await nextTick()

      expect(mockAcpLoadSession).toHaveBeenCalledWith('acp-s1')
      expect(wrapper.emitted('select')).toBeFalsy()
      expect(wrapper.emitted('close')).toBeFalsy()
    })

    it('does not emit select when acpLoadSession returns null', async () => {
      mockAcpLoadSession.mockResolvedValue(null)

      const wrapper = mountDrawer()
      await (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)
      await nextTick()

      expect(wrapper.emitted('select')).toBeFalsy()
      expect(wrapper.emitted('close')).toBeFalsy()
    })

    it('does not emit select when acpLoadSession returns empty string', async () => {
      mockAcpLoadSession.mockResolvedValue('')

      const wrapper = mountDrawer()
      await (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)
      await nextTick()

      expect(wrapper.emitted('select')).toBeFalsy()
      expect(wrapper.emitted('close')).toBeFalsy()
    })

    it('returns early without loading when a session is already resuming', async () => {
      mockResuming.value = true

      const wrapper = mountDrawer()
      await (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)

      expect(mockAcpLoadSession).not.toHaveBeenCalled()
      expect(wrapper.emitted('select')).toBeFalsy()
    })

    it('shows a loading indicator on the resume button while that session is resuming', async () => {
      mockSessions.value = [testSession]
      let resolveLoad!: (v: string) => void
      mockAcpLoadSession.mockImplementation(() => new Promise<string>((res) => { resolveLoad = res }))

      const wrapper = mountDrawer()
      await nextTick()

      const btn = wrapper.find('.acp-session-resume-btn')
      expect(btn.exists()).toBe(true)
      expect(wrapper.find('.acp-session-resume-btn .li-spinner').exists()).toBe(false)

      // Trigger resume but keep the acpLoadSession promise pending so resumingId stays set.
      const pending = (wrapper.vm as { handleSelect: (s: AcpSessionInfo) => Promise<void> }).handleSelect(testSession)
      await nextTick()

      // The resumed session's button now shows a loading spinner instead of the icon.
      expect(wrapper.find('.acp-session-resume-btn .li-spinner').exists()).toBe(true)

      // Resolve to finish the resume and clean up the pending state.
      resolveLoad('new-session-123')
      await pending
      await nextTick()
      expect(wrapper.find('.acp-session-resume-btn .li-spinner').exists()).toBe(false)
    })
  })

  describe('loadMore', () => {
    it('returns early when there is no next cursor', async () => {
      mockNextCursor.value = null

      const wrapper = mountDrawer()
      ;(wrapper.vm as any).loadMore()

      expect(mockLoadAcpSessions).not.toHaveBeenCalledWith('agent-1', true)
    })

    it('returns early when already loading', async () => {
      mockNextCursor.value = 'cursor-1'
      mockLoading.value = true

      const wrapper = mountDrawer()
      ;(wrapper.vm as any).loadMore()

      expect(mockLoadAcpSessions).not.toHaveBeenCalledWith('agent-1', true)
    })
  })

  describe('current-project filtering', () => {
    const inProject = (id: string, title: string, cwd: string): AcpSessionInfo =>
      ({ sessionId: id, title, cwd, createdAt: '', updatedAt: '' })

    it('only renders sessions whose cwd exactly matches the current project root', async () => {
      mockSessions.value = [
        inProject('s1', 'Project Session', '/project'),
        inProject('s2', 'Other Project', '/other'),
        inProject('s3', 'Subdir Session', '/project/web/src'),
        inProject('s4', 'No Cwd', ''),
      ]

      const wrapper = mountDrawer()
      await nextTick()
      const text = wrapper.text()
      expect(text).toContain('Project Session')
      expect(text).not.toContain('Other Project')
      expect(text).not.toContain('Subdir Session')
      expect(text).not.toContain('No Cwd')
    })

    it('shows a hint counting hidden other-project sessions', async () => {
      mockSessions.value = [
        inProject('s1', 'Project Session', '/project'),
        inProject('s2', 'Other Project', '/other'),
        inProject('s3', 'Subdir Session', '/project/web/src'),
      ]

      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.text()).toContain('chat.acpSession.hiddenInOtherProjects')
      expect((wrapper.vm as { hiddenOtherProjectCount: number }).hiddenOtherProjectCount).toBe(2)
    })

    it('hides untitled sessions for a backend that lists placeholders', async () => {
      // The quirk is a server-computed flag (from the backend's spec), not a
      // backend id: the drawer no longer knows the name "codex".
      mockAgentBackend.value = 'placeholder-listing-agent'
      mockAgentRecord.value = { listSessionsOmitsEmptyTitle: true }
      mockSessions.value = [
        inProject('s1', 'Main Session', '/project'),
        inProject('s2', '', '/project'),
        inProject('s3', '   ', '/project'),
      ]

      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.text()).toContain('Main Session')
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(1)
    })

    it('matches the current project ignoring a trailing slash on cwd', async () => {
      mockStoreState.projectRoot = '/project/'
      mockSessions.value = [inProject('s1', 'Project Session', '/project')]

      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.text()).toContain('Project Session')
    })

    it('matches Windows paths ignoring drive case, slash style, dot segments, and spaces', async () => {
      mockStoreState.projectRoot = String.raw`C:\Work\Repo With Spaces`
      mockSessions.value = [
        inProject('s1', 'Windows Project Session', 'c:/work/repo with spaces/./'),
        inProject('s2', 'Other Windows Project', 'C:/Work/Other'),
      ]

      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.text()).toContain('Windows Project Session')
      expect(wrapper.text()).not.toContain('Other Windows Project')
    })

    it('matches UNC paths case-insensitively', async () => {
      mockStoreState.projectRoot = String.raw`\\Server\Share\Repo`
      mockSessions.value = [inProject('s1', 'UNC Project Session', '//server/share/repo/')]

      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.text()).toContain('UNC Project Session')
    })
  })

  describe('loading indicator', () => {
    it('shows a placeholder while initial loading with no sessions', async () => {
      mockLoading.value = true
      mockSessions.value = []

      const wrapper = mountDrawer()
      await nextTick()

      // First load previews the session rows; the loading text still reaches
      // assistive tech through the skeleton's live region.
      expect(wrapper.find('.acp-session-skeleton .panel-skeleton').exists()).toBe(true)
      expect(wrapper.find('[role="status"]').text()).toContain('chat.acpSession.loading')
    })

    it('does not show the initial-loading spinner once sessions have loaded', async () => {
      mockLoading.value = false
      mockSessions.value = [testSession]

      const wrapper = mountDrawer()
      await nextTick()

      expect(wrapper.find('.acp-session-empty .li-spinner').exists()).toBe(false)
    })

    it('shows a spinner while loading more sessions with existing list', async () => {
      mockLoading.value = true
      mockSessions.value = [testSession]

      const wrapper = mountDrawer()
      await nextTick()

      expect(wrapper.find('.acp-session-loading-more .li-spinner').exists()).toBe(true)
    })
  })

  describe('infinite scroll', () => {
    it('triggers loadMore when sentinel intersects and nextCursor exists', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = 'cursor-1'

      const wrapper = mountDrawer()
      await nextTick()

      // Manually set sentinelRef to simulate the element being present,
      // then trigger the watcher by setting it again
      const vm = wrapper.vm as any
      const sentinelEl = document.createElement('div')
      vm.sentinelRef = sentinelEl
      await nextTick()

      // IntersectionObserver should have been set up
      expect(mockObserve).toHaveBeenCalledWith(sentinelEl)

      // Simulate sentinel becoming visible
      expect(observerCallback).toBeTruthy()
      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)

      expect(mockLoadAcpSessions).toHaveBeenCalledWith('agent-1', true)
    })

    it('does not load more when loading is in progress', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = 'cursor-1'
      mockLoading.value = true

      const wrapper = mountDrawer()
      await nextTick()

      const vm = wrapper.vm as any
      vm.sentinelRef = document.createElement('div')
      await nextTick()

      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)

      // loadAcpSessions should NOT be called with append=true while loading
      expect(mockLoadAcpSessions).not.toHaveBeenCalledWith('agent-1', true)
    })

    it('does not load more when no nextCursor', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = null

      const wrapper = mountDrawer()
      await nextTick()

      const vm = wrapper.vm as any
      vm.sentinelRef = document.createElement('div')
      await nextTick()

      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)

      // No append call should happen
      expect(mockLoadAcpSessions).not.toHaveBeenCalledWith('agent-1', true)
    })

    it('does not load more when sentinel is not intersecting', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = 'cursor-1'

      const wrapper = mountDrawer()
      await nextTick()

      const vm = wrapper.vm as any
      vm.sentinelRef = document.createElement('div')
      await nextTick()

      observerCallback!([{ isIntersecting: false } as IntersectionObserverEntry], {} as IntersectionObserver)

      expect(mockLoadAcpSessions).not.toHaveBeenCalledWith('agent-1', true)
    })

    it('disconnects observer on unmount', async () => {
      mockSessions.value = [testSession]

      const wrapper = mountDrawer()
      await nextTick()

      const vm = wrapper.vm as any
      vm.sentinelRef = document.createElement('div')
      await nextTick()
      expect(mockObserve).toHaveBeenCalled()

      wrapper.unmount()
      expect(mockDisconnect).toHaveBeenCalled()
    })

    it('re-arms after a page is appended so a second page can load', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = 'cursor-1'

      const wrapper = mountDrawer()
      await nextTick()
      await nextTick()
      expect(observerCallback).toBeTruthy()
      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)
      expect(mockLoadAcpSessions).toHaveBeenCalledWith('agent-1', true)

      // The sentinel node is reused (v-else branch) and `acpSessions.value.push`
      // does not touch sentinelRef, so without a re-arm on the list/cursor the
      // observer stays disconnected and the second page is never requested.
      mockObserve.mockClear()
      mockLoading.value = true
      await nextTick()
      mockSessions.value.push({ sessionId: 'acp-s2', title: 'Second', cwd: '/project', createdAt: '', updatedAt: '' })
      mockNextCursor.value = 'cursor-2'
      mockLoading.value = false
      await nextTick()
      await nextTick()

      expect(mockObserve).toHaveBeenCalled()
      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)
      expect(mockLoadAcpSessions).toHaveBeenCalledTimes(2)
    })

    it('does not re-arm when a page arrives with no new rows and no new cursor', async () => {
      mockSessions.value = [testSession]
      mockNextCursor.value = 'cursor-1'

      const wrapper = mountDrawer()
      await nextTick()
      await nextTick()
      expect(observerCallback).toBeTruthy()
      observerCallback!([{ isIntersecting: true } as IntersectionObserverEntry], {} as IntersectionObserver)

      // Failed / empty page: length and cursor unchanged. Re-arming here would
      // immediately report the still-visible sentinel and loop forever.
      mockObserve.mockClear()
      mockLoading.value = true
      await nextTick()
      mockLoading.value = false
      await nextTick()
      await nextTick()

      expect(mockObserve).not.toHaveBeenCalled()
    })
  })

  describe('open watch', () => {
    it('resets search and loads sessions when opened with an agent', async () => {
      const wrapper = mount(AcpSessionDrawer, { props: { open: false, agentId: 'agent-1' } })
      await nextTick()
      mockLoadAcpSessions.mockClear()

      await wrapper.setProps({ open: true })
      await nextTick()

      expect(mockLoadAcpSessions).toHaveBeenCalledWith('agent-1')
    })
  })

  describe('relative timestamp', () => {
    it('renders through the shared formatter (whose keys the i18n mock echoes)', async () => {
      mockSessions.value = [
        { sessionId: 's1', title: 't', cwd: '/project', createdAt: '', updatedAt: new Date().toISOString() },
      ]
      const wrapper = mountDrawer()
      await nextTick()
      const el = wrapper.find('.acp-session-item-time')
      // Per-range thresholds live in format.test.ts; this pins that the drawer
      // routes the timestamp through the shared formatter rather than a local
      // helper. The i18n mock echoes keys, so a "just now" timestamp surfaces
      // as time.justNow here.
      expect(el.exists()).toBe(true)
      expect(el.text()).toBe('time.justNow')
    })

    it('does not render a timestamp for a session without updatedAt', async () => {
      mockSessions.value = [{ sessionId: 's1', title: 't', cwd: '/project', createdAt: '', updatedAt: '' }]
      const wrapper = mountDrawer()
      await nextTick()
      expect(wrapper.find('.acp-session-item-time').exists()).toBe(false)
    })
  })

  describe('local hide and untitled filter', () => {
    let memStorage: Map<string, string>
    beforeEach(() => {
      memStorage = new Map()
      vi.stubGlobal('localStorage', {
        getItem: (k: string) => memStorage.get(k) ?? null,
        setItem: (k: string, v: string) => { memStorage.set(k, v) },
        removeItem: (k: string) => { memStorage.delete(k) },
        clear: () => { memStorage.clear() },
      })
    })

    it('hides an external session locally, persists to localStorage, and supports restore', async () => {
      mockSessions.value = [
        { sessionId: 's1', title: 'Keep Me', cwd: '/project', createdAt: '', updatedAt: '' },
        { sessionId: 's2', title: 'Hide Me', cwd: '/project', createdAt: '', updatedAt: '' },
      ]
      const wrapper = mountDrawer()
      await nextTick()

      const hideBtns = wrapper.findAll('.acp-session-hide-btn')
      expect(hideBtns).toHaveLength(2)
      await hideBtns[1].trigger('click')
      await nextTick()

      // s2 is hidden; localStorage stores it; hidden actions bar appears
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(1)
      expect(wrapper.text()).toContain('Keep Me')
      expect(wrapper.text()).not.toContain('Hide Me')
      expect(JSON.parse(localStorage.getItem('clawbench_hidden_acp_sessions:agent-1') || '[]')).toEqual(['s2'])

      // Toggle showHidden to reveal it, then restore all
      const actionBtns = wrapper.findAll('.acp-session-hidden-actions .link-btn')
      expect(actionBtns.length).toBeGreaterThanOrEqual(2)
      await actionBtns[0].trigger('click')
      await nextTick()
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(2)

      await wrapper.findAll('.acp-session-hidden-actions .link-btn')[1].trigger('click')
      await nextTick()
      expect(localStorage.getItem('clawbench_hidden_acp_sessions:agent-1')).toBeNull()
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(2)
    })

    it('lets non-codex backends toggle hiding untitled sessions', async () => {
      mockSessions.value = [
        { sessionId: 's1', title: 'Named', cwd: '/project', createdAt: '', updatedAt: '' },
        { sessionId: 's2', title: '', cwd: '/project', createdAt: '', updatedAt: '' },
      ]
      const wrapper = mountDrawer()
      await nextTick()

      const filterBtn = wrapper.find('.acp-session-filter-chip')
      expect(filterBtn.exists()).toBe(true)
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(2)

      await filterBtn.trigger('click')
      await nextTick()
      expect(wrapper.findAll('.acp-session-item')).toHaveLength(1)
      expect(wrapper.text()).toContain('Named')
    })

    it('offers no untitled toggle when the backend already drops untitled rows', async () => {
      // Same capability bit drives both the chip's visibility and the filter,
      // so they cannot drift: a backend that lists placeholders already has
      // them removed upstream and the toggle would be a no-op.
      mockAgentBackend.value = 'placeholder-listing-agent'
      mockAgentRecord.value = { listSessionsOmitsEmptyTitle: true }
      mockSessions.value = [
        { sessionId: 's1', title: 'Named', cwd: '/project', createdAt: '', updatedAt: '' },
        { sessionId: 's2', title: '', cwd: '/project', createdAt: '', updatedAt: '' },
      ]
      const wrapper = mountDrawer()
      await nextTick()

      expect(wrapper.find('.acp-session-filter-chip').exists()).toBe(false)
    })
  })
})
