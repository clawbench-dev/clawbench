import { describe, expect, it, vi, beforeEach } from 'vitest'
import { mount, shallowMount, flushPromises } from '@vue/test-utils'
import { ref, nextTick } from 'vue'
import GitManageContent from '@/components/git/GitManageContent.vue'
import { PANEL_KEY_PREFIX } from '@/utils/panelState'

// ── Mocks ────────────────────────────────────────────────────
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const mockApiGet = vi.fn()
const mockApiPost = vi.fn()
const mockApiDelete = vi.fn()
vi.mock('@/utils/api', () => ({
  apiGet: (...args: any[]) => mockApiGet(...args),
  apiPost: (...args: any[]) => mockApiPost(...args),
  apiDelete: (...args: any[]) => mockApiDelete(...args),
}))

const mockDialogConfirm = vi.fn().mockResolvedValue(true)
const mockDialogAlert = vi.fn().mockResolvedValue(undefined)
vi.mock('@/composables/useDialog', () => ({
  useDialog: () => ({
    confirm: mockDialogConfirm,
    alert: mockDialogAlert,
  }),
}))

vi.mock('@/composables/useFileRefresh', () => ({
  refreshCurrentFile: vi.fn(),
}))

vi.mock('@/stores/app', () => ({
  store: {
    state: { currentDir: '', projectRoot: '/project' },
    loadGitBranch: vi.fn().mockResolvedValue(undefined),
    loadFiles: vi.fn().mockResolvedValue(undefined),
    setProject: vi.fn().mockResolvedValue(undefined),
  },
}))

// Stub child components
vi.mock('@/components/git/GitWorktreeList.vue', () => ({
  default: { template: '<div class="worktree-list-stub"><slot /></div>' },
}))
vi.mock('@/components/git/GitBranchList.vue', () => ({
  default: { template: '<div class="branch-list-stub"><slot /></div>' },
}))
vi.mock('@/components/git/GitTagList.vue', () => ({
  default: { template: '<div class="tag-list-stub"><slot /></div>' },
}))

function mountContent(props = {}) {
  return shallowMount(GitManageContent, {
    props,
    global: {
      stubs: { Teleport: { template: '<div><slot /></div>' } },
      provide: {
        hotSwitchProject: null,
      },
    },
  })
}

describe('GitManageContent', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    // Panel state is persisted in localStorage, so a test that switches tabs
    // leaves `git-manage-tab` behind for the next mount to restore. Without
    // this, a test asserting "clicking X persists X" passes only when an
    // earlier test happened to leave a DIFFERENT tab stored (the click then
    // differs from the restored value); run in isolation it fails.
    localStorage.clear()
    // `vi.clearAllMocks()` clears the RESOLVED VALUE too (it is
    // mockClear + mockReset for the return-value queue), so the module-level
    // `.mockResolvedValue(true)` below only applies to the first test that
    // runs. Without re-arming it here, every later test's confirm() resolves
    // `undefined` → falsy → the switch is cancelled and the assertions fail
    // depending on execution order.
    mockDialogConfirm.mockResolvedValue(true)
    mockDialogAlert.mockResolvedValue(undefined)
    mockApiGet.mockReset()
    mockApiPost.mockReset()
    mockApiDelete.mockReset()
    // Default: all load endpoints succeed
    mockApiGet.mockImplementation((url: string) => {
      if (url.includes('worktrees')) return Promise.resolve({ isGit: true, worktrees: [] })
      if (url.includes('branches')) return Promise.resolve({ isGit: true, branches: [], stashCount: 0 })
      if (url.includes('tags')) return Promise.resolve({ isGit: true, tags: [] })
      return Promise.resolve({})
    })
  })

  describe('tab switching', () => {
    it('renders branches tab by default', async () => {
      const wrapper = mountContent()
      await flushPromises()
      expect(wrapper.vm.activeTab).toBe('branches')
    })

    it('orders tabs as branches, tags, worktrees', async () => {
      const wrapper = mountContent()
      await flushPromises()
      const keys = wrapper.vm.tabs.map((tab: { key: string }) => tab.key)
      expect(keys).toEqual(['branches', 'tags', 'worktrees'])
    })

    it('switches to branches tab', async () => {
      const wrapper = mountContent()
      await flushPromises()
      wrapper.vm._setActiveTab('branches')
      await nextTick()
      expect(wrapper.vm._getActiveTab()).toBe('branches')
    })

    it('switches to tags tab', async () => {
      const wrapper = mountContent()
      await flushPromises()
      wrapper.vm._setActiveTab('tags')
      await nextTick()
      expect(wrapper.vm._getActiveTab()).toBe('tags')
    })

    it('persists a user tab choice even when it equals the mounted default', async () => {
      // The panel mounts on `branches` with nothing stored. The user clicks
      // `tags`, then clicks back to `branches`. That last click matches the
      // value the mount had applied, and a value-comparison guard swallowed it
      // ("this equals what the load set, so it is not a user choice") — leaving
      // `git-manage-tab` on `tags`, so a reload jumped back to the wrong tab.
      const wrapper = mountContent()
      await flushPromises()
      expect(wrapper.vm._getActiveTab()).toBe('branches')

      wrapper.vm._setActiveTab('tags')
      await nextTick()
      expect(localStorage.getItem(PANEL_KEY_PREFIX + 'git-manage-tab')).toBe('tags')

      const setItemSpy = vi.spyOn(Storage.prototype, 'setItem')
      wrapper.vm._setActiveTab('branches')
      await nextTick()
      expect(setItemSpy).toHaveBeenCalledWith(PANEL_KEY_PREFIX + 'git-manage-tab', 'branches')
      expect(localStorage.getItem(PANEL_KEY_PREFIX + 'git-manage-tab')).toBe('branches')
      setItemSpy.mockRestore()
    })

    it('restores tab from localStorage on mount', async () => {
      vi.spyOn(Storage.prototype, 'getItem').mockReturnValue('tags')
      const wrapper = mountContent()
      await flushPromises()
      expect(wrapper.vm.activeTab).toBe('tags')
      vi.restoreAllMocks()
    })
  })

  describe('tab counts', () => {
    it('populates worktrees, branches, tags from API', async () => {
      mockApiGet.mockImplementation((url: string) => {
        if (url.includes('worktrees')) return Promise.resolve({ isGit: true, worktrees: [{ path: '/w1' }] })
        if (url.includes('branches')) return Promise.resolve({ isGit: true, branches: [{ name: 'main' }, { name: 'dev' }], stashCount: 0 })
        if (url.includes('tags')) return Promise.resolve({ isGit: true, tags: [{ name: 'v1' }] })
        return Promise.resolve({})
      })

      const wrapper = mountContent()
      await flushPromises()
      await nextTick()

      // Verify data loaded via VM (DOM may not render due to stub issues)
      expect(wrapper.vm.worktrees.length).toBe(1)
      expect(wrapper.vm.branches.length).toBe(2)
      expect(wrapper.vm.tags.length).toBe(1)
    })
  })

  describe('onSwitchWorktree', () => {
    it('confirms with a message that reassures current workspace changes are kept', async () => {
      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchWorktree({ path: '/worktree/path' })

      expect(mockDialogConfirm).toHaveBeenCalledWith(
        'git.manage.openWorktreeAsProject',
        expect.objectContaining({ title: 'git.manage.switchWorktree' }),
      )
    })

    it('calls store.setProject when no hotSwitchProject after confirm', async () => {
      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchWorktree({ path: '/worktree/path' })

      const { store } = await import('@/stores/app')
      expect(mockDialogConfirm).toHaveBeenCalled()
      expect(store.setProject).toHaveBeenCalledWith('/worktree/path')
    })

    it('calls hotSwitchProject when injected after confirm', async () => {
      const mockHotSwitch = vi.fn().mockResolvedValue(undefined)
      const wrapper = mount(GitManageContent, {
        global: {
          stubs: { Teleport: { template: '<div><slot /></div>' } },
          provide: {
            hotSwitchProject: mockHotSwitch,
          },
        },
      })
      await flushPromises()

      await wrapper.vm.onSwitchWorktree({ path: '/worktree/path' })

      expect(mockDialogConfirm).toHaveBeenCalled()
      expect(mockHotSwitch).toHaveBeenCalledWith('/worktree/path')
    })

    it('does not switch when confirmation is cancelled', async () => {
      mockDialogConfirm.mockResolvedValue(false)
      const mockHotSwitch = vi.fn().mockResolvedValue(undefined)
      const wrapper = mount(GitManageContent, {
        global: {
          stubs: { Teleport: { template: '<div><slot /></div>' } },
          provide: {
            hotSwitchProject: mockHotSwitch,
          },
        },
      })
      await flushPromises()

      await wrapper.vm.onSwitchWorktree({ path: '/worktree/path' })

      expect(mockDialogConfirm).toHaveBeenCalled()
      expect(mockHotSwitch).not.toHaveBeenCalled()
      const { store } = await import('@/stores/app')
      expect(store.setProject).not.toHaveBeenCalled()
    })
  })

  describe('onSwitchBranch', () => {
    it('calls checkout API and refreshes on success', async () => {
      mockApiPost.mockResolvedValue({ success: true })
      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchBranch({ name: 'feature' })

      expect(mockApiPost).toHaveBeenCalledWith('/api/git/checkout', { branch: 'feature' })
      const { store } = await import('@/stores/app')
      expect(store.loadGitBranch).toHaveBeenCalled()
    })

    it('asks through the shared confirm dialog on dirty_worktree', async () => {
      mockApiPost.mockResolvedValue({ success: false, error: 'dirty_worktree', untrackedCount: 3 })
      mockDialogConfirm.mockResolvedValueOnce(false)

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchBranch({ name: 'feature' })
      await flushPromises()

      expect(mockDialogConfirm).toHaveBeenCalledTimes(1)
      const [message, opts] = mockDialogConfirm.mock.calls[0]
      expect(message).toBe('git.manage.dirty')
      expect(opts).toEqual(expect.objectContaining({ confirmText: 'git.manage.stashSwitch' }))
      expect(opts.extraText).toBe('git.manage.forceSwitch')
      // Cancelled: no second checkout call.
      expect(mockApiPost).toHaveBeenCalledTimes(1)
    })

    it('shows alert on checkout error', async () => {
      mockApiPost.mockResolvedValue({ success: false, error: 'checkout_conflict' })

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchBranch({ name: 'feature' })

      expect(mockDialogAlert).toHaveBeenCalled()
    })
  })

  describe('onSwitchTag', () => {
    it('calls checkout API and refreshes on success', async () => {
      mockApiPost.mockResolvedValue({ success: true })
      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchTag({ name: 'v1.0' })

      expect(mockApiPost).toHaveBeenCalledWith('/api/git/checkout', { branch: 'v1.0' })
    })

    it('asks through the shared confirm dialog on dirty_worktree', async () => {
      mockApiPost.mockResolvedValue({ success: false, error: 'dirty_worktree', untrackedCount: 2 })
      mockDialogConfirm.mockResolvedValueOnce(false)

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchTag({ name: 'v1.0' })
      await flushPromises()

      expect(mockDialogConfirm).toHaveBeenCalledTimes(1)
    })
  })

  describe('onDeleteBranch', () => {
    it('deletes branch after confirmation', async () => {
      mockDialogConfirm.mockResolvedValue(true)
      mockApiDelete.mockResolvedValue({ success: true })

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onDeleteBranch({ name: 'old-branch' })

      expect(mockApiDelete).toHaveBeenCalledWith('/api/git/branch', expect.objectContaining({
        body: { name: 'old-branch' },
      }))
    })

    it('cancels deletion when not confirmed', async () => {
      mockDialogConfirm.mockResolvedValue(false)

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onDeleteBranch({ name: 'old-branch' })

      expect(mockApiDelete).not.toHaveBeenCalled()
    })

    it('shows alert on delete error', async () => {
      mockDialogConfirm.mockResolvedValue(true)
      mockApiDelete.mockResolvedValue({ success: false, error: 'cannot_delete_current' })

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onDeleteBranch({ name: 'main' })

      expect(mockDialogAlert).toHaveBeenCalled()
    })
  })

  describe('onDeleteTag', () => {
    it('deletes tag after confirmation', async () => {
      mockDialogConfirm.mockResolvedValue(true)
      mockApiDelete.mockResolvedValue({ success: true })

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onDeleteTag({ name: 'v0.1' })

      expect(mockApiDelete).toHaveBeenCalledWith('/api/git/tags', expect.objectContaining({
        body: { name: 'v0.1' },
      }))
    })

    it('cancels tag deletion when not confirmed', async () => {
      mockDialogConfirm.mockResolvedValue(false)

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onDeleteTag({ name: 'v0.1' })

      expect(mockApiDelete).not.toHaveBeenCalled()
    })
  })

  describe('doDirtyCheckout', () => {
    it('calls checkout with stash flag', async () => {
      mockApiPost.mockResolvedValue({ success: true })

      const wrapper = mountContent()
      await flushPromises()
      wrapper.vm.pendingRef = 'feature'
      await nextTick()

      await wrapper.vm.doDirtyCheckout('stash')

      expect(mockApiPost).toHaveBeenCalledWith('/api/git/checkout', expect.objectContaining({
        stash: true,
        force: false,
      }))
    })

    it('calls checkout with force flag', async () => {
      mockApiPost.mockResolvedValue({ success: true })

      const wrapper = mountContent()
      await flushPromises()
      wrapper.vm.pendingRef = 'feature'

      await wrapper.vm.doDirtyCheckout('force')

      expect(mockApiPost).toHaveBeenCalledWith('/api/git/checkout', expect.objectContaining({
        stash: false,
        force: true,
      }))
    })

    it('the force path is reached through the dialog\'s two-step extra action', async () => {
      mockApiPost.mockResolvedValueOnce({ success: false, error: 'dirty_worktree', untrackedCount: 2 })
      mockApiPost.mockResolvedValue({ success: true })
      mockDialogConfirm.mockImplementationOnce((_msg: string, opts: any) => {
        opts?.onExtraAction?.()
        return Promise.resolve(null)
      })

      const wrapper = mountContent()
      await flushPromises()

      await wrapper.vm.onSwitchBranch({ name: 'feature' })
      await flushPromises()

      expect(mockApiPost).toHaveBeenLastCalledWith('/api/git/checkout', expect.objectContaining({
        branch: 'feature',
        stash: false,
        force: true,
      }))
    })
  })

  describe('load errors', () => {
    it('sets error flags on load failure', async () => {
      mockApiGet.mockRejectedValue(new Error('fail'))

      const wrapper = mountContent()
      await flushPromises()

      expect(wrapper.vm.worktreesError).toBe(true)
      expect(wrapper.vm.branchesError).toBe(true)
      expect(wrapper.vm.tagsError).toBe(true)
    })
  })

  describe('repository scope', () => {
    it('reads branches, tags and worktrees of the selected repository', async () => {
      mountContent({ repo: 'apps/web' })
      await flushPromises()

      const urls = mockApiGet.mock.calls.map(c => String(c[0]))
      expect(urls).toContain('/api/git/worktrees?repo=apps%2Fweb')
      expect(urls).toContain('/api/git/branches?repo=apps%2Fweb')
      expect(urls).toContain('/api/git/tags?repo=apps%2Fweb')
    })

    it('addresses the project root when no repository is selected', async () => {
      mountContent()
      await flushPromises()

      const urls = mockApiGet.mock.calls.map(c => String(c[0]))
      expect(urls).toContain('/api/git/worktrees')
      expect(urls.some(u => u.includes('repo='))).toBe(false)
    })
  })

})
