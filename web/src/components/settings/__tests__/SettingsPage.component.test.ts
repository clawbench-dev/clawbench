import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { ref, defineComponent } from 'vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (k: string, params?: any) => params ? `${k}:${JSON.stringify(params)}` : k, locale: ref('en') }),
  createI18n: (opts: any) => ({
    global: { t: (k: string) => k, locale: ref(opts?.locale ?? 'en') },
    install() {},
  }),
}))

const { pushNav, popNav, truncateNav, returnToCategory, replaceTopNav, handleRestartNeeded, handleRestart, checkAllGuards, mockNavStack, mockCurrentCategory, mockChangedColdFields, mockNeedsRestart, mockRestarting, mockServerConfig } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const { ref } = require('vue')
  const ns = ref<string[]>([])
  const cc = ref<string | null>(null)
  const ccf = ref<string[]>([])
  const nr = ref(false)
  const rs = ref(false)
  const sc = ref<{ version: string } | null>({ version: '1.2.3' })
  return {
    pushNav: vi.fn((id: string) => { ns.value.push(id) }),
    popNav: vi.fn(() => { ns.value.pop() }),
    truncateNav: vi.fn((depth: number) => { ns.value.splice(depth) }),
    // Mirrors the real implementation: pop the trailing detail entry, else push
    // the list. Kept in sync so the breadcrumb assertions are meaningful.
    returnToCategory: vi.fn((categoryId: string) => {
      const top = ns.value[ns.value.length - 1]
      if (top && top.startsWith(categoryId + ':')) ns.value.pop()
      if (ns.value[ns.value.length - 1] !== categoryId) ns.value.push(categoryId)
      cc.value = ns.value[ns.value.length - 1] ?? null
    }),
    // Mirrors the real implementation: swap the top entry in place (used by the
    // agent copy hand-off). Kept in sync so breadcrumb assertions are meaningful.
    replaceTopNav: vi.fn((categoryId: string) => {
      if (ns.value.length === 0) ns.value.push(categoryId)
      else ns.value[ns.value.length - 1] = categoryId
      cc.value = categoryId
    }),
    handleRestartNeeded: vi.fn(),
    handleRestart: vi.fn(),
    checkAllGuards: vi.fn(() => true),
    mockNavStack: ns,
    mockCurrentCategory: cc,
    mockChangedColdFields: ccf,
    mockNeedsRestart: nr,
    mockRestarting: rs,
    mockServerConfig: sc,
    loadConfig: vi.fn(),
  }
})

// NOTE: the settings-nav deep-link relies on a REAL module-level ref so that
// SettingsPage's `watch(pendingSettingsCategory)` fires when the test mutates
// it (a ref created via require('vue') in vi.hoisted belongs to a different
// Vue copy and cannot trigger the component's watcher). We therefore re-use
// the real module's exports and only stub useSettingsNavigation() itself.
vi.mock('@/composables/useSettingsNavigation', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/composables/useSettingsNavigation')>()
  return {
    ...actual,
    useSettingsNavigation: () => ({
      t: (k: string) => k,
      navStack: mockNavStack,
      currentCategory: mockCurrentCategory,
      pushNav,
      popNav,
      truncateNav,
      returnToCategory,
      replaceTopNav,
      changedColdFields: mockChangedColdFields,
      needsRestart: mockNeedsRestart,
      restarting: mockRestarting,
      handleRestartNeeded,
      handleRestart,
      checkAllGuards,
      loadConfig: vi.fn(),
    }),
  }
})

vi.mock('@/composables/useSettingsConfig', () => ({
  useSettingsConfig: () => ({
    serverConfig: mockServerConfig,
  }),
}))

const mockGetAgent = vi.fn(() => ({ name: 'Agent One' }))
vi.mock('@/composables/useAgents', () => ({
  useAgents: () => ({ getAgent: mockGetAgent, getAgentAvailableModes: () => [], getAgentAvailableConfigOptions: () => [] }),
  // useSessionIdentity (reached transitively via usePortForward) calls this at
  // module-evaluation time, so the mock must provide it or the import throws.
  registerIdentityUpdaters: vi.fn(),
}))

const mockDialogConfirm = vi.fn(() => Promise.resolve(true))
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({ confirm: mockDialogConfirm }),
}))

const { capturedBackHandler } = vi.hoisted(() => ({ capturedBackHandler: { current: null as (() => void) | null } }))
vi.mock('@/composables/useBackHandler', () => ({
  usePanelBack: vi.fn((_id: string, options: { active: () => boolean; canGoBack: () => boolean; goBack: () => void }) => {
    capturedBackHandler.current = () => { if (options.active() && options.canGoBack()) options.goBack() }
  }),
  registerBackHandler: vi.fn(() => () => {}),
}))

vi.mock('@/components/settings/settingsFieldMap', () => ({
  isSubPageRoute: (id: string) => id.includes(':') && !id.startsWith('agents:'),
  getSubPageTitleKey: (id: string) => `settings.sub.${id}`,
  // The restart confirmation names the changed fields, so it needs the label
  // map. A single known field is enough to prove the translation is applied.
  serverFieldToLabelKey: { 'terminal.enabled': 'settings.items.terminalEnabled' },
}))

const SettingsIndexStub = defineComponent({
  name: 'SettingsIndex',
  emits: ['navigate'],
  setup() { return {} },
  template: '<div class="settings-index-stub" @click="$emit(\'navigate\', \'general\')" />',
})

const SettingsCategoryStub = defineComponent({
  name: 'SettingsCategory',
  props: { categoryId: { default: '' } },
  emits: ['navigate', 'back', 'deleted', 'dismiss', 'restart-needed', 'restart-requested'],
  setup() { return {} },
  template: `<div class="settings-category-stub" :data-cat="String(categoryId || '')" @click="$emit('navigate', 'agents:abc')" />`,
})

// Spread the real module: SettingsIndex renders a dock icon through
// utils/meetingIcon (MEETING_ICON = MonitorUp), so a narrow whitelist makes the
// whole page fail to import the moment that icon set changes.
vi.mock('lucide-vue-next', async (importOriginal) => ({
  ...(await importOriginal<typeof import('lucide-vue-next')>()),
  RefreshCw: { template: '<svg />' },
  ChevronLeft: { template: '<svg />' },
  Settings: { template: '<svg />' },
}))

import SettingsPage from '@/components/settings/SettingsPage.vue'

// Real module exports (see the vi.mock factory above — the real module's
// pending ref is used so SettingsPage's module-level watch fires on mutation).
import { pendingSettingsCategory } from '@/composables/useSettingsNavigation'

const i18n = (require('vue-i18n') as any).createI18n({ legacy: false, locale: 'en' })

function mountPage(props: Record<string, unknown> = {}, initialState: Record<string, any> = {}) {
  mockNavStack.value = []
  mockCurrentCategory.value = null
  mockChangedColdFields.value = []
  mockNeedsRestart.value = false
  mockRestarting.value = false

  if ('navStack' in initialState) mockNavStack.value = initialState.navStack
  if ('currentCategory' in initialState) mockCurrentCategory.value = initialState.currentCategory
  if ('changedColdFields' in initialState) mockChangedColdFields.value = initialState.changedColdFields
  if ('needsRestart' in initialState) mockNeedsRestart.value = initialState.needsRestart
  if ('restarting' in initialState) mockRestarting.value = initialState.restarting
  if ('pendingCategory' in initialState) pendingSettingsCategory.value = initialState.pendingCategory
  else pendingSettingsCategory.value = null

  return mount(SettingsPage, {
    props: { ...props },
    global: {
      plugins: [i18n],
      stubs: {
        SettingsIndex: SettingsIndexStub,
        SettingsCategory: SettingsCategoryStub,
      },
    },
  })
}

beforeEach(() => {
  vi.clearAllMocks()
  mockNavStack.value = []
  mockCurrentCategory.value = null
  mockNeedsRestart.value = false
  mockRestarting.value = false
  mockChangedColdFields.value = []
  pendingSettingsCategory.value = null
  capturedBackHandler.current = null
})

describe('SettingsPage — mount', () => {
  it('mounts without errors', () => {
    const wrapper = mountPage()
    expect(wrapper.exists()).toBe(true)
    expect(wrapper.find('.settings-page').exists()).toBe(true)
  })

  it('renders SettingsIndex when navStack is empty', () => {
    const wrapper = mountPage()
    expect(wrapper.find('.settings-index-stub').exists()).toBe(true)
  })

  it('renders SettingsCategory when navStack has entries', () => {
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    expect(wrapper.find('.settings-category-stub').exists()).toBe(true)
  })

  it('pops the current level when a detail drawer is dismissed', async () => {
    const wrapper = mountPage({}, { navStack: ['agents', 'agents:abc'], currentCategory: 'agents:abc' })
    const category = wrapper.findComponent(SettingsCategoryStub)
    category.vm.$emit('dismiss')
    await flushPromises()
    expect(popNav).toHaveBeenCalledTimes(1)
    expect(mockNavStack.value).toEqual(['agents'])
  })
})

describe('SettingsPage — header', () => {
  it('shows default header when navStack empty', () => {
    const wrapper = mountPage()
    expect(wrapper.find('.settings-page__header').exists()).toBe(true)
  })

  it('shows version when serverVersion is set', () => {
    const wrapper = mountPage()
    expect(wrapper.find('.settings-page__version').exists()).toBe(true)
    expect(wrapper.text()).toContain('1.2.3')
  })

  it('shows the breadcrumb (and no back button) when navStack non-empty', () => {
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    expect(wrapper.find('.settings-breadcrumb').exists()).toBe(true)
    // The header has no back button any more — the root crumb is the way back,
    // matching the task panel's header.
    expect(wrapper.find('.settings-page__back').exists()).toBe(false)
  })

  it('clicking the root crumb goes back (no guard violations)', async () => {
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.findAll('.crumb')[0].trigger('click')
    await flushPromises()
    expect(checkAllGuards).toHaveBeenCalled()
    expect(truncateNav).toHaveBeenCalledWith(0)
  })

  it('root crumb cancels if confirm returns false', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(false)
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.findAll('.crumb')[0].trigger('click')
    await flushPromises()
    expect(truncateNav).not.toHaveBeenCalled()
  })

  it('returns to the list (pop) when a detail page reports a deletion', async () => {
    // Regression: after deleting a project the breadcrumb read
    // 设置 › 项目 › 项目详情 › 项目 because the return was wired to pushNav.
    const deletedStub = defineComponent({
      name: 'SettingsCategory',
      props: { categoryId: { default: '' } },
      emits: ['navigate', 'back', 'deleted', 'restart-needed', 'restart-requested'],
      setup() { return {} },
      template: `<div class="deleted-stub" @click="$emit('deleted', 'project')" />`,
    })
    mockNavStack.value = ['project', 'project:42']
    mockCurrentCategory.value = 'project:42'
    const wrapper = mount(SettingsPage, {
      props: { active: true },
      global: {
        plugins: [i18n],
        stubs: {
          SettingsIndex: SettingsIndexStub,
          SettingsCategory: deletedStub,
          },
      },
    })
    await wrapper.vm.$nextTick()

    await wrapper.find('.deleted-stub').trigger('click')
    await flushPromises()

    expect(returnToCategory).toHaveBeenCalledWith('project')
    // The list is on top — not ['project','project:42','project'].
    expect(mockNavStack.value).toEqual(['project'])
    // Deletion bypasses the unsaved-changes guard (the entity is gone).
    expect(checkAllGuards).not.toHaveBeenCalled()
  })

  it('replaces the top entry when an agent copy navigates to the new agent', async () => {
    // Regression: duplicating an agent must show the copy's config page, not
    // leave the user on the source. The hand-off is a REPLACE so the breadcrumb
    // reads 设置 › 副本, not 设置 › 源 › 副本.
    const replaceStub = defineComponent({
      name: 'SettingsCategory',
      props: { categoryId: { default: '' } },
      emits: ['navigate', 'back', 'deleted', 'navigate-replace', 'restart-needed', 'restart-requested'],
      setup() { return {} },
      template: `<div class="replace-stub" @click="$emit('navigate-replace', 'agents:copy')" />`,
    })
    mockNavStack.value = ['agents', 'agents:source']
    mockCurrentCategory.value = 'agents:source'
    const wrapper = mount(SettingsPage, {
      props: { active: true },
      global: {
        plugins: [i18n],
        stubs: {
          SettingsIndex: SettingsIndexStub,
          SettingsCategory: replaceStub,
          },
      },
    })
    await wrapper.vm.$nextTick()

    await wrapper.find('.replace-stub').trigger('click')
    await flushPromises()

    expect(replaceTopNav).toHaveBeenCalledWith('agents:copy')
    expect(mockNavStack.value).toEqual(['agents', 'agents:copy'])
    // No guard: the source page's unsaved edits are irrelevant to a new agent.
    expect(checkAllGuards).not.toHaveBeenCalled()
  })
})

describe('SettingsPage — active toggle and back gesture', () => {
  it('preserves nav stack when becoming active', async () => {
    const wrapper = mountPage({ active: false }, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.setProps({ active: true })
    await flushPromises()
    // Refresh on activation must not reset the navigation stack.
    expect(pushNav).not.toHaveBeenCalled()
    expect(popNav).not.toHaveBeenCalled()
    expect(truncateNav).not.toHaveBeenCalled()
    expect(wrapper.find('.settings-breadcrumb').exists()).toBe(true)
  })

  it('back gesture pops nav immediately when all guards pass', async () => {
    mountPage({ active: true }, { navStack: ['general'], currentCategory: 'general' })
    capturedBackHandler.current!()
    await flushPromises()
    expect(popNav).toHaveBeenCalled()
    expect(mockDialogConfirm).not.toHaveBeenCalled()
  })

  it('back gesture asks for confirmation when guards fail and cancels on dismiss', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(false)
    mountPage({ active: true }, { navStack: ['general'], currentCategory: 'general' })
    capturedBackHandler.current!()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalled()
    expect(popNav).not.toHaveBeenCalled()
  })

  it('back gesture pops nav when the user confirms discarding edits', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(true)
    mountPage({ active: true }, { navStack: ['general'], currentCategory: 'general' })
    capturedBackHandler.current!()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalled()
    expect(popNav).toHaveBeenCalled()
  })
})

describe('SettingsPage — deep link from theme picker (more appearance options)', () => {
  it('opens a detail deep link together with its parent list', async () => {
    // Agent drawer gear → agent detail. The detail page is a child of the
    // agents list, so the trail must read 设置 › 专家 › <名称> — pushing the
    // detail alone dropped the intermediate level entirely.
    const wrapper = mountPage({}, { pendingCategory: 'agents:abc' })
    await flushPromises()
    expect(mockNavStack.value).toEqual(['agents', 'agents:abc'])
    wrapper.unmount()
  })

  it('opens a top-level deep link without inventing a parent', async () => {
    const wrapper = mountPage({}, { pendingCategory: 'about' })
    await flushPromises()
    expect(mockNavStack.value).toEqual(['about'])
    wrapper.unmount()
  })

  it('opens the pending category on first mount (lazy TabPanel mount)', async () => {
    const wrapper = mountPage({}, { pendingCategory: 'appearance' })
    await flushPromises()
    expect(pushNav).toHaveBeenCalledWith('appearance')
    expect(pendingSettingsCategory.value).toBeNull()
    wrapper.unmount()
  })

  it('opens the pending category when the settings tab becomes active', async () => {
    const wrapper = mountPage({}, { active: false })
    pendingSettingsCategory.value = 'appearance'
    await wrapper.setProps({ active: true })
    await flushPromises()
    expect(pushNav).toHaveBeenCalledWith('appearance')
    expect(pendingSettingsCategory.value).toBeNull()
    wrapper.unmount()
  })

  it('opens the pending category when settings is already the active tab (switchTab no-op)', async () => {
    const wrapper = mountPage({ active: true })
    pendingSettingsCategory.value = 'appearance'
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(pushNav).toHaveBeenCalledWith('appearance')
    expect(pendingSettingsCategory.value).toBeNull()
    wrapper.unmount()
  })

  it('replaces the trail instead of nesting under the currently open category', async () => {
    // Logo → About while 外观 is open must read 设置 › 关于, not
    // 设置 › 外观 › 关于: a deep-link from outside the settings tab is a fresh
    // navigation, so the stack is truncated to the root before pushing.
    const wrapper = mountPage({ active: true }, { navStack: ['appearance'], currentCategory: 'appearance' })
    pendingSettingsCategory.value = 'about'
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(truncateNav).toHaveBeenCalledWith(0)
    expect(pushNav).toHaveBeenCalledWith('about')
    expect(mockNavStack.value).toEqual(['about'])
    wrapper.unmount()
  })

  it('does not duplicate a category that is already open', async () => {
    const wrapper = mountPage({ active: true }, { navStack: ['appearance'], currentCategory: 'appearance' })
    pendingSettingsCategory.value = 'appearance'
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(pushNav).not.toHaveBeenCalled()
    expect(pendingSettingsCategory.value).toBeNull()
    wrapper.unmount()
  })

  it('confirms before leaving a category with unsaved changes', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(false) // user keeps editing
    const wrapper = mountPage({ active: true }, { navStack: ['general'], currentCategory: 'general' })
    pendingSettingsCategory.value = 'appearance'
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalled()
    expect(pushNav).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('opens the category after the user confirms discarding unsaved changes', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(true) // discard
    const wrapper = mountPage({ active: true }, { navStack: ['general'], currentCategory: 'general' })
    pendingSettingsCategory.value = 'appearance'
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(pushNav).toHaveBeenCalledWith('appearance')
    expect(pendingSettingsCategory.value).toBeNull()
    wrapper.unmount()
  })

  it('does nothing when no category is pending', async () => {
    const wrapper = mountPage({ active: true })
    await wrapper.vm.$nextTick()
    await flushPromises()
    expect(pushNav).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('SettingsPage — restart confirmation', () => {
  it('asks through the shared confirm dialog, naming the changed fields', async () => {
    mockDialogConfirm.mockResolvedValue(false)
    // The category is only rendered one level down (the root shows the index).
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    wrapper.findComponent(SettingsCategoryStub).vm.$emit('restart-needed', ['terminal.enabled'])
    await flushPromises()

    expect(mockDialogConfirm).toHaveBeenCalledTimes(1)
    const [message, opts] = mockDialogConfirm.mock.calls[0]
    expect(message).toContain('settings.restartConfirmMessage')
    expect(message).toContain('settings.items.terminalEnabled')
    expect(opts).toEqual(expect.objectContaining({
      title: 'settings.restartConfirmTitle',
      confirmText: 'settings.restartNow',
      cancelText: 'settings.restartLater',
    }))
    wrapper.unmount()
  })

  it('shows footer restart button when needsRestart=true', () => {
    const wrapper = mountPage({}, { needsRestart: true })
    expect(wrapper.find('.settings-restart-btn').exists()).toBe(true)
  })

  it('clicking footer restart button calls handleRestart', async () => {
    const wrapper = mountPage({}, { needsRestart: true })
    await wrapper.find('.settings-restart-btn').trigger('click')
    expect(handleRestart).toHaveBeenCalled()
  })
})

describe('SettingsPage — breadcrumbs', () => {
  it('renders a single root crumb when no category is open', () => {
    const wrapper = mountPage()
    // The index view shows the plain title, not the breadcrumb.
    expect(wrapper.find('.settings-breadcrumb').exists()).toBe(false)
    expect(wrapper.find('.settings-page__title').text()).toBe('nav.settings')
  })

  it('renders root + category crumbs for a normal category', () => {
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    const crumbs = wrapper.findAll('.crumb')
    expect(crumbs.map(c => c.text())).toEqual(['nav.settings', 'settings.categories.general'])
  })

  it('renders a three-level trail for a sub-page route', () => {
    const wrapper = mountPage({}, { navStack: ['tts', 'tts:tts_engine'], currentCategory: 'tts:tts_engine' })
    const crumbs = wrapper.findAll('.crumb')
    expect(crumbs.map(c => c.text())).toEqual([
      'nav.settings',
      'settings.categories.tts',
      'settings.sub.tts:tts_engine',
    ])
  })

  it('uses the agent name for agents:{id} routes', () => {
    const wrapper = mountPage({}, { navStack: ['agents', 'agents:abc'], currentCategory: 'agents:abc' })
    const crumbs = wrapper.findAll('.crumb')
    expect(crumbs.map(c => c.text())).toEqual(['nav.settings', 'settings.categories.agents', 'Agent One'])
  })

  it('falls back to a distinct detail label when the agent is not found', () => {
    // The parent crumb already says 专家; repeating it here read
    // 设置 › 专家 › 专家. Same rule as project:<id> → 项目详情.
    mockGetAgent.mockReturnValueOnce(null)
    const wrapper = mountPage({}, { navStack: ['agents', 'agents:unknown'], currentCategory: 'agents:unknown' })
    const crumbs = wrapper.findAll('.crumb')
    expect(crumbs.map(c => c.text())).toEqual([
      'nav.settings',
      'settings.categories.agents',
      'settings.items.agentDetailTitle',
    ])
  })

  it('marks only the last crumb as current', () => {
    const wrapper = mountPage({}, { navStack: ['tts', 'tts:tts_engine'], currentCategory: 'tts:tts_engine' })
    const crumbs = wrapper.findAll('.crumb')
    expect(crumbs[0].classes()).not.toContain('current')
    expect(crumbs[1].classes()).not.toContain('current')
    expect(crumbs[2].classes()).toContain('current')
  })

  it('clicking the root crumb truncates the stack to depth 0', async () => {
    const wrapper = mountPage({}, { navStack: ['tts', 'tts:tts_engine'], currentCategory: 'tts:tts_engine' })
    await wrapper.findAll('.crumb')[0].trigger('click')
    await flushPromises()
    expect(truncateNav).toHaveBeenCalledWith(0)
  })

  it('clicking an intermediate crumb truncates to that depth', async () => {
    const wrapper = mountPage({}, { navStack: ['tts', 'tts:tts_engine'], currentCategory: 'tts:tts_engine' })
    await wrapper.findAll('.crumb')[1].trigger('click')
    await flushPromises()
    expect(truncateNav).toHaveBeenCalledWith(1)
  })

  it('clicking the current crumb does nothing', async () => {
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.findAll('.crumb')[1].trigger('click')
    await flushPromises()
    expect(truncateNav).not.toHaveBeenCalled()
  })

  it('confirms before leaving when a panel has unsaved changes', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(false) // keep editing
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.findAll('.crumb')[0].trigger('click')
    await flushPromises()
    expect(mockDialogConfirm).toHaveBeenCalled()
    expect(truncateNav).not.toHaveBeenCalled()
  })

  it('jumps when the user confirms discarding unsaved changes', async () => {
    checkAllGuards.mockReturnValueOnce(false)
    mockDialogConfirm.mockResolvedValueOnce(true) // discard
    const wrapper = mountPage({}, { navStack: ['general'], currentCategory: 'general' })
    await wrapper.findAll('.crumb')[0].trigger('click')
    await flushPromises()
    expect(truncateNav).toHaveBeenCalledWith(0)
  })
})

describe('SettingsPage — serverVersion computed', () => {
  it('returns version string from serverConfig', () => {
    const wrapper = mountPage()
    const vm = wrapper.vm as any
    expect(vm.serverVersion).toBe('1.2.3')
  })
})