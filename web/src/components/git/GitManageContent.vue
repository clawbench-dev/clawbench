<template>
  <div class="git-manage-content">
    <!-- Tab bar -->
    <div class="manage-tabs">
      <button
        v-for="tab in tabs"
        :key="tab.key"
        class="manage-tab"
        :class="{ active: activeTab === tab.key }"
        @click="activeTab = tab.key"
      >
        <component :is="tab.icon" :size="14" />
        <span>{{ tab.label }}</span>
        <span v-if="tab.count > 0" class="tab-count count-badge">{{ tab.count }}</span>
      </button>
    </div>

    <!-- Tab content -->
    <div class="manage-tab-body">
      <!-- Branches tab -->
      <div v-if="activeTab === 'branches'" class="tab-pane">
        <GitBranchList
          :branches="branches"
          :stash-count="stashCount"
          :loading="branchesLoading"
          :error="branchesError"
          :checkout-in-progress="checkoutInProgress"
          :initial-collapsed="false"
          hide-header
          @switch-branch="onSwitchBranch"
          @delete-branch="onDeleteBranch"
          @retry="loadBranches"
        />
      </div>

      <!-- Tags tab -->
      <div v-if="activeTab === 'tags'" class="tab-pane">
        <GitTagList
          :tags="tags"
          :loading="tagsLoading"
          :error="tagsError"
          @retry="loadTags"
          @switch-tag="onSwitchTag"
          @delete-tag="onDeleteTag"
        />
      </div>

      <!-- Worktree tab -->
      <div v-if="activeTab === 'worktrees'" class="tab-pane">
        <GitWorktreeList
          :worktrees="worktrees"
          :loading="worktreesLoading"
          :error="worktreesError"
          :initial-collapsed="false"
          hide-header
          @switch-worktree="onSwitchWorktree"
          @delete-worktree="onDeleteWorktree"
          @retry="loadWorktrees"
        />
      </div>
    </div>

    <!-- Dirty worktree modal -->
    <Teleport to="body">
      <div v-if="showDirtyModal" class="modal-overlay" @click.self="showDirtyModal = false">
        <div class="modal-dialog">
          <div class="modal-title">
            <span class="modal-title-icon"><GitBranchIcon :size="16" /></span>
            <span>{{ t('git.manage.switchBranch') }}</span>
          </div>
          <p class="modal-msg">{{ t('git.manage.dirty', { count: dirtyCount }) }}</p>
          <div class="modal-actions">
            <button class="modal-btn fbtn fbtn-primary" @click="doDirtyCheckout('stash')">{{ t('git.manage.stashSwitch') }}</button>
            <button class="modal-btn fbtn fbtn-danger" @click="doDirtyCheckout('force')">{{ t('git.manage.forceSwitch') }}</button>
            <button class="modal-btn fbtn" @click="showDirtyModal = false">{{ t('common.cancel') }}</button>
          </div>
        </div>
      </div>
    </Teleport>
  </div>
</template>

<script setup lang="ts">
import { ref, computed, onMounted, inject, watch, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import { GitBranch as GitBranchIcon, FolderTree, Tag } from 'lucide-vue-next'
import { store } from '@/stores/app.ts'
import { apiGet, apiPost, apiDelete } from '@/utils/api'
import { useDialog } from '@/composables/useDialog.ts'
import { refreshCurrentFile } from '@/composables/useFileRefresh.ts'
import { registerBackHandler, PRIORITY_OVERLAY } from '@/composables/useBackHandler'
import GitWorktreeList from './GitWorktreeList.vue'
import GitBranchList from './GitBranchList.vue'
import GitTagList from './GitTagList.vue'
import { layoutEpoch, readPanelState, writePanelState } from '@/utils/panelState'
import '@/assets/modal-footer-btn.css'

const { t } = useI18n()
const dialog = useDialog()
const hotSwitchProject = inject('hotSwitchProject', null) as ((path: string, pendingSessionId?: string) => Promise<void>) | null

const props = defineProps({
  /** Repository on screen (project-relative, '' = the project root). */
  repo: { type: String, default: '' },
})

/**
 * Attach the selected repository to a /api/git/* URL.
 *
 * The manage panel is reached from the history toolbar, so it must look at the
 * same repository the history is showing — branches, tags and worktrees of a
 * different repository would be the wrong list entirely.
 */
function gitUrl(path: string): string {
  return props.repo ? `${path}?repo=${encodeURIComponent(props.repo)}` : path
}

interface GitWorktree {
  path: string
  branch?: string
}

interface BranchInfo {
  name: string
}

type GitBranchItem = BranchInfo

interface GitTag {
  name: string
}

const worktrees = ref<GitWorktree[]>([])
const branches = ref<BranchInfo[]>([])
const tags = ref<GitTag[]>([])
const stashCount = ref(0)

const worktreesLoading = ref(false)
const worktreesError = ref(false)
const branchesLoading = ref(false)
const branchesError = ref(false)
const tagsLoading = ref(false)
const tagsError = ref(false)

const checkoutInProgress = ref(false)

// Dirty checkout modal state
const showDirtyModal = ref(false)
const pendingRef = ref('')
const dirtyCount = ref(0)
const pendingReload = ref<(() => Promise<void>) | null>(null)
let unregisterDirtyBack: (() => void) | null = null

// Register back handler when dirty modal opens
watch(showDirtyModal, (v) => {
  if (v) {
    unregisterDirtyBack = registerBackHandler({
      id: 'git-dirty-modal',
      canGoBack: () => showDirtyModal.value,
      goBack: () => { showDirtyModal.value = false },
      priority: PRIORITY_OVERLAY,
    })
  } else if (unregisterDirtyBack) {
    unregisterDirtyBack()
    unregisterDirtyBack = null
  }
})

onBeforeUnmount(() => {
  if (unregisterDirtyBack) { unregisterDirtyBack(); unregisterDirtyBack = null }
})

const activeTab = ref<'worktrees' | 'branches' | 'tags'>('branches')

const MANAGED_TABS = ['branches', 'tags', 'worktrees'] as const
type ManagedTab = (typeof MANAGED_TABS)[number]

function isManagedTab(value: unknown): value is ManagedTab {
  return typeof value === 'string' && (MANAGED_TABS as readonly string[]).includes(value)
}

/**
 * Set while `loadActiveTab` applies a stored value, consumed by the persist
 * watcher below. A load is not a user choice: without this, switching the
 * layout-memory scope would immediately write the freshly-loaded (or
 * defaulted) tab back into the new key, turning "this project has no record"
 * into "this project recorded branches" before the user clicked anything.
 *
 * A one-shot flag rather than comparing against the loaded value: comparing
 * values also swallows a REAL user choice that happens to land on the loaded
 * tab (open the panel on `tags`, click `branches`, click back to `tags` — the
 * second click equals the loaded value and was silently not persisted, so a
 * reload jumped back to `tags`).
 *
 * It is cleared in the watcher, not around the assignment, because Vue watchers
 * are async — a flag reset synchronously after `activeTab.value = next` would
 * already be false by the time the callback runs.
 */
let suppressPersist = false

/** Restore the persisted sub-tab (unknown values fall back to the default). */
function loadActiveTab() {
  const stored = readPanelState<string>('gitManageTab')
  const next: ManagedTab = isManagedTab(stored) ? stored : 'branches'
  if (next === activeTab.value) {
    // No change → the watcher never fires, so nothing to suppress.
    return
  }
  suppressPersist = true
  activeTab.value = next
}

onMounted(loadActiveTab)
// Layout-memory scope / project root changed → the stored value now comes from
// a different key.
watch(layoutEpoch, loadActiveTab)

// Watch tab changes to persist
watch(activeTab, (val) => {
  if (suppressPersist) {
    suppressPersist = false
    return
  }
  writePanelState('gitManageTab', val)
})

const tabs = computed(() => [
  {
    key: 'branches' as const,
    label: t('git.manage.tabBranches'),
    icon: GitBranchIcon,
    count: branches.value.length,
  },
  {
    key: 'tags' as const,
    label: t('git.manage.tabTags'),
    icon: Tag,
    count: tags.value.length,
  },
  {
    key: 'worktrees' as const,
    label: t('git.manage.tabWorktrees'),
    icon: FolderTree,
    count: worktrees.value.length,
  },
])

async function loadWorktrees() {
  worktreesLoading.value = true
  worktreesError.value = false
  try {
    const data = await apiGet<{ isGit: boolean; worktrees: GitWorktree[] }>(gitUrl('/api/git/worktrees'))
    worktrees.value = data.worktrees || []
  } catch {
    worktreesError.value = true
  } finally {
    worktreesLoading.value = false
  }
}

async function loadBranches() {
  branchesLoading.value = true
  branchesError.value = false
  try {
    const data = await apiGet<{ isGit: boolean; branches: GitBranchItem[]; stashCount?: number }>(gitUrl('/api/git/branches'))
    branches.value = data.branches || []
    stashCount.value = data.stashCount || 0
  } catch {
    branchesError.value = true
  } finally {
    branchesLoading.value = false
  }
}

async function loadTags() {
  tagsLoading.value = true
  tagsError.value = false
  try {
    const data = await apiGet<{ isGit: boolean; tags: GitTag[] }>(gitUrl('/api/git/tags'))
    tags.value = data.tags || []
  } catch {
    tagsError.value = true
  } finally {
    tagsLoading.value = false
  }
}

onMounted(() => {
  Promise.all([loadWorktrees(), loadBranches(), loadTags()])
})

async function onSwitchWorktree(wt: GitWorktree) {
  const confirmed = await dialog.confirm(
    t('git.manage.openWorktreeAsProject', { name: wt.branch || wt.path }),
    { title: t('git.manage.switchWorktree'), confirmText: t('common.ok') },
  )
  if (!confirmed) return
  if (hotSwitchProject) {
    await hotSwitchProject(wt.path)
  } else {
    await store.setProject(wt.path)
  }
}

function showDirtyCheckoutModal(name: string, count: number, reload: () => Promise<void>) {
  pendingRef.value = name
  dirtyCount.value = count
  pendingReload.value = reload
  showDirtyModal.value = true
}

async function doDirtyCheckout(mode: 'stash' | 'force') {
  showDirtyModal.value = false
  checkoutInProgress.value = true
  try {
    await apiPost(gitUrl('/api/git/checkout'), {
      branch: pendingRef.value,
      stash: mode === 'stash',
      force: mode === 'force',
    })
    await store.loadGitBranch()
    await store.loadFiles(store.state.currentDir, false, 0, true)
    refreshCurrentFile()
    if (pendingReload.value) await pendingReload.value()
  } finally {
    checkoutInProgress.value = false
    pendingRef.value = ''
    pendingReload.value = null
  }
}

async function onSwitchBranch(branch: GitBranchItem) {
  checkoutInProgress.value = true
  try {
    const result = await apiPost<{ success: boolean; error?: string; untrackedCount?: number; errorDetail?: string }>(gitUrl('/api/git/checkout'), { branch: branch.name })
    if (result.success) {
      await store.loadGitBranch()
      await store.loadFiles(store.state.currentDir, false, 0, true)
      refreshCurrentFile()
      await Promise.all([loadBranches(), loadWorktrees()])
    } else if (result.error === 'dirty_worktree') {
      checkoutInProgress.value = false
      showDirtyCheckoutModal(branch.name, result.untrackedCount || 0, async () => { await Promise.all([loadBranches(), loadWorktrees()]) })
    } else if (result.error) {
      const errorMessages: Record<string, string> = {
        checkout_conflict: t('git.manage.checkoutConflict'),
        hook_rejected: t('git.manage.hookRejected'),
        branch_not_found: t('git.manage.branchNotFound'),
        checkout_in_progress: t('git.manage.checkoutInProgress'),
        checkout_failed: result.errorDetail || t('git.manage.checkoutFailed'),
      }
      await dialog.alert(errorMessages[result.error] || t('git.manage.checkoutFailed'))
      if (result.error === 'branch_not_found') {
        await loadBranches()
      }
    }
  } finally {
    checkoutInProgress.value = false
  }
}

async function onSwitchTag(tag: GitTag) {
  checkoutInProgress.value = true
  try {
    const result = await apiPost<{ success: boolean; error?: string; untrackedCount?: number; errorDetail?: string }>(gitUrl('/api/git/checkout'), { branch: tag.name })
    if (result.success) {
      await store.loadGitBranch()
      await store.loadFiles(store.state.currentDir, false, 0, true)
      refreshCurrentFile()
      await Promise.all([loadBranches(), loadWorktrees(), loadTags()])
    } else if (result.error === 'dirty_worktree') {
      checkoutInProgress.value = false
      showDirtyCheckoutModal(tag.name, result.untrackedCount || 0, async () => { await Promise.all([loadBranches(), loadWorktrees(), loadTags()]) })
    } else if (result.error) {
      const errorMessages: Record<string, string> = {
        checkout_conflict: t('git.manage.checkoutConflict'),
        hook_rejected: t('git.manage.hookRejected'),
        branch_not_found: t('git.manage.branchNotFound'),
        checkout_in_progress: t('git.manage.checkoutInProgress'),
        checkout_failed: result.errorDetail || t('git.manage.checkoutFailed'),
      }
      await dialog.alert(errorMessages[result.error] || t('git.manage.checkoutFailed'))
      if (result.error === 'branch_not_found') {
        await loadTags()
      }
    }
  } finally {
    checkoutInProgress.value = false
  }
}

async function onDeleteBranch(branch: GitBranchItem) {
  const confirmed = await dialog.confirm(
    t('git.manage.deleteBranchConfirm', { name: branch.name }),
    { title: t('git.manage.deleteBranch'), dangerous: true },
  )
  if (!confirmed) return
  try {
    const result = await apiDelete<{ success: boolean; error?: string; errorDetail?: string }>(gitUrl('/api/git/branch'), { body: { name: branch.name } })
    if (result.success) {
      await Promise.all([loadBranches(), loadWorktrees()])
    } else if (result.error) {
      const errorMessages: Record<string, string> = {
        cannot_delete_current: t('git.manage.cannotDeleteCurrent'),
        cannot_delete_default: t('git.manage.cannotDeleteDefault'),
        branch_not_found: t('git.manage.branchNotFound'),
      }
      await dialog.alert(errorMessages[result.error] || result.errorDetail || t('git.manage.deleteFailed'))
      await loadBranches()
    }
  } catch {
    await dialog.alert(t('git.manage.deleteFailed'))
  }
}

async function onDeleteWorktree(wt: GitWorktree) {
  const confirmed = await dialog.confirm(
    t('git.manage.deleteWorktreeConfirm', { name: wt.branch || wt.path }),
    { title: t('git.manage.deleteWorktree'), dangerous: true },
  )
  if (!confirmed) return
  try {
    const result = await apiDelete<{ success: boolean; error?: string; errorDetail?: string }>(gitUrl('/api/git/worktrees'), { body: { path: wt.path } })
    if (result.success) {
      await Promise.all([loadWorktrees(), loadBranches()])
    } else if (result.error === 'dirty_worktree') {
      const forceConfirmed = await dialog.confirm(
        t('git.manage.deleteWorktreeDirty'),
        {
          title: t('git.manage.deleteWorktree'),
          confirmText: t('git.manage.deleteWorktreeForce'),
          cancelText: t('common.cancel'),
          dangerous: true,
        },
      )
      if (!forceConfirmed) return
      const forceResult = await apiDelete<{ success: boolean; error?: string; errorDetail?: string }>(gitUrl('/api/git/worktrees'), { body: { path: wt.path, force: true } })
      if (forceResult.success) {
        await Promise.all([loadWorktrees(), loadBranches()])
      } else if (forceResult.error) {
        const errorMessages: Record<string, string> = {
          cannot_delete_current: t('git.manage.cannotDeleteCurrentWorktree'),
        }
        await dialog.alert(errorMessages[forceResult.error] || forceResult.errorDetail || t('git.manage.deleteFailed'))
        await loadWorktrees()
      }
    } else if (result.error) {
      const errorMessages: Record<string, string> = {
        cannot_delete_current: t('git.manage.cannotDeleteCurrentWorktree'),
      }
      await dialog.alert(errorMessages[result.error] || result.errorDetail || t('git.manage.deleteFailed'))
      await loadWorktrees()
    }
  } catch {
    await dialog.alert(t('git.manage.deleteFailed'))
  }
}

async function onDeleteTag(tag: GitTag) {
  const confirmed = await dialog.confirm(
    t('git.manage.deleteTagConfirm', { name: tag.name }),
    { title: t('git.manage.deleteTag'), dangerous: true },
  )
  if (!confirmed) return
  try {
    const result = await apiDelete<{ success: boolean; error?: string; errorDetail?: string }>(gitUrl('/api/git/tags'), { body: { name: tag.name } })
    if (result.success) {
      await loadTags()
    } else if (result.error) {
      await dialog.alert(result.errorDetail || t('git.manage.deleteFailed'))
      await loadTags()
    }
  } catch {
    await dialog.alert(t('git.manage.deleteFailed'))
  }
}

defineExpose({
  activeTab,
  showDirtyModal,
  dirtyCount,
  checkoutInProgress,
  worktrees,
  branches,
  tags,
  doDirtyCheckout,
  _setActiveTab(val: 'branches' | 'worktrees' | 'tags') { activeTab.value = val },
  _setShowDirtyModal(val: boolean) { showDirtyModal.value = val },
  _setDirtyCount(val: number) { dirtyCount.value = val },
  _getActiveTab() { return activeTab.value },
  _getShowDirtyModal() { return showDirtyModal.value },
})
</script>

<style scoped>
.git-manage-content {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
}

/* ─── Tab bar ─────────────────────────────────────────────────────── */

.manage-tabs {
  display: flex;
  border-bottom: 1px solid var(--border-color, #dee2e6);
  background: var(--bg-secondary, #f8f9fa);
  flex-shrink: 0;
}

.manage-tab {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: calc(5 * var(--dp));
  padding: var(--space-5) var(--space-4);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary, #666);
  background: transparent;
  border: none;
  border-bottom: 2px solid transparent;
  cursor: pointer;
  transition: color var(--duration-base), border-color var(--duration-base);
  position: relative;
}

@media (hover: hover) {
  .manage-tab:hover {
    color: var(--text-primary, #1a1a1a);
  }
}

.manage-tab.active {
  color: var(--accent-color, #4a90d9);
  border-bottom-color: var(--accent-color, #4a90d9);
  font-weight: var(--font-weight-semibold);
}

.tab-count {
  font-weight: var(--font-weight-bold);
  background: var(--bg-tertiary, #e9ecef);
  color: var(--text-muted, #999);
}

.manage-tab.active .tab-count {
  background: color-mix(in srgb, var(--accent-color) 18%, transparent);
  color: var(--accent-color, #4a90d9);
}

/* ─── Tab content ─────────────────────────────────────────────────── */

.manage-tab-body {
  flex: 1;
  min-height: 0;
  overflow: hidden;
}

.tab-pane {
  height: 100%;
  overflow: hidden;
  display: flex;
  flex-direction: column;
}

/* ─── Dirty worktree modal ────────────────────────────────────────── */

.modal-overlay {
  position: fixed;
  inset: 0;
  z-index: var(--z-overlay);
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.4);
}

.modal-dialog {
  background: var(--bg-primary, #fff);
  border-radius: var(--radius-lg);
  padding: var(--space-8);
  width: min(calc(320 * var(--dp)), 85vw);
  box-shadow: 0 calc(8 * var(--dp)) calc(32 * var(--dp)) rgba(0, 0, 0, 0.2);
}

.modal-title {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  font-size: var(--font-size-2xl);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
  margin-bottom: var(--space-4);
}

.modal-title-icon {
  flex-shrink: 0;
  width: calc(24 * var(--dp));
  height: calc(24 * var(--dp));
  border-radius: var(--radius-sm);
  color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  display: inline-flex;
  align-items: center;
  justify-content: center;
}

.modal-msg {
  font-size: var(--font-size-md);
  color: var(--text-secondary, #666);
  margin: 0 0 var(--space-7);
  line-height: var(--line-height-normal);
  white-space: pre-line;
  overflow-wrap: break-word;
  max-height: 40vh;
  overflow-y: auto;
}

.modal-actions {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

/* Layout only — visuals come from the shared .fbtn pills. */
.modal-btn {
  width: 100%;
}
</style>
