<template>
  <div class="git-history-content">
    <!-- Loading (initial) -->
    <div v-if="loading" class="git-history-loading git-history-loading--skeleton">
      <PanelSkeleton variant="list" :rows="10" :meta="true" :label="t('common.loading')" />
    </div>

    <!-- Error -->
    <div v-else-if="error" class="git-history-error">
      {{ error }}
    </div>

    <!-- View: commit list (shared by both modes) -->
    <GitCommitList
      v-else-if="currentView === 'commits'"
      ref="commitListRef"
      :commits="commits"
      :is-git="isGit"
      :has-more="hasMore"
      :loading-more="loadingMore"
      :search-loading="searchLoading"
      :loading="false"
      :error="''"
      :untracked="untracked"
      :count-label="mode === 'file' ? t('git.history.records') : t('git.history.commitRecords')"
      :selected-s-h-a="selectedSHA"
      :refresh-hint="refreshHint"
      :mode="mode"
      :wt-file-count="workingTreeFileCount"
      :branches="branches"
      :current-branch="currentBranch"
      :view-branch="viewBranch"
      :repos="repos"
      :repo="gitRepo"
      :fetching="fetching"
      :divergence="divergence"
      @select="onCommitSelect"
      @search="onSearch"
      @load-more="loadMoreCommits"
      @refresh="onRefreshAll"
      @fetch="onFetch"
      @manage="navigateToManage"
      @change-branch="onChangeBranch"
      @change-repo="onChangeRepo"
    />

    <!-- View: changed files + diff. In project mode these render side by side
         when this panel is wide enough (see the container query in <style>);
         narrow panels keep the original files → diff drill-down.

         The outer wrapper owns the size container. The inner element must be a
         DESCENDANT of the container to be matched by @container — an element
         cannot query the container it establishes itself, so putting the
         container on .git-history-detail made flex-direction:row never apply. -->
    <div
      v-else-if="currentView === 'files' || currentView === 'diff'"
      class="git-history-detail-container"
    >
      <div
        class="git-history-detail"
        ref="detailRef"
        :style="{ '--ghs-files-ratio': `${(splitRatio * 100).toFixed(2)}%` }"
        :class="[
          mode === 'project' ? 'is-project-mode' : 'is-file-mode',
          currentView === 'diff' ? 'show-diff' : 'show-files',
          // Nothing picked yet: keep the list full-width instead of showing an
          // empty diff column on the right.
          mode === 'project' && !selectedFilePath ? 'no-diff-selected' : '',
        ]"
      >
        <!-- Left pane: changed files (project mode only) -->
        <div v-if="mode === 'project'" class="ghs-files drilldown-page">
          <div class="drilldown-header">
            <GitBreadcrumb
              mode="project"
              :current-view="currentView"
              :selected-commit="selectedCommit"
              @navigate="drillBack"
            />
            <span class="drilldown-count count-badge">{{ t('git.history.fileCount', { count: totalFileCount }) }}</span>
            <!-- One button that swaps the glyph: the two modes are mutually
                 exclusive, so a pair of buttons only said "one of these two is
                 on" — a segmented control in a header that has none elsewhere.
                 The glyph shows the mode you are IN, and the accent tint
                 says the same thing (same convention as the file viewer's
                 preview toggle). Round 2 note: it used to show the mode you
                 would switch TO — a lone icon has no label to contradict it,
                 so a reader takes it for the current state.
                 No `aria-pressed`: this is a two-state cycle, not an on/off
                 switch — "pressed" would announce the tree view as "enabled"
                 and the flat list as "disabled". The accessible name says
                 what pressing it does ("切换到…"), the glyph says what is on. -->
            <button
              type="button"
              class="ghs-view-btn"
              :title="isTreeView ? t('git.history.switchToListView') : t('git.history.switchToTreeView')"
              :aria-label="isTreeView ? t('git.history.switchToListView') : t('git.history.switchToTreeView')"
              :data-view="fileViewMode"
              @click.stop="toggleFileViewMode"
            >
              <FolderTree v-if="isTreeView" :size="14" />
              <List v-else :size="14" />
            </button>
            <RefreshButton
              class="drilldown-refresh-btn"
              :loading="filesLoading || filesRefreshing"
              :disabled="filesLoading || filesRefreshing"
              :title="t('git.history.refresh')"
              @click.stop="onFilesRefresh"
            />
          </div>
          <!-- Inside the scrolling body on purpose — see the same note in
               GitHistoryDrawer: a long commit message must not squeeze the file
               list out of an `overflow: hidden` page. -->
          <div class="drilldown-body">
            <GitCommitMeta :commit="selectedCommit" :is-working-tree="isWorkingTree" :disable-file-actions="isOtherBranch" @open-file="onOpenFile" @reveal-file="onRevealFile" />
            <div v-if="filesLoading" class="git-history-loading git-history-loading--skeleton">
              <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
            </div>
            <div v-else-if="totalFileCount === 0" class="git-history-empty">
              <EmptyState
                :icon="FileText"
                :title="t('git.history.noFileChanges')"
                :desc="t('git.history.noFileChangesDesc')"
                :fill="false"
              />
            </div>
            <!-- Merge commit: grouped by parent branch -->
            <div v-else-if="mergeGroups.length > 0" class="drilldown-list">
              <div v-for="group in mergeGroups" :key="group.label" class="merge-group">
                <div class="file-group-label">{{ t('git.history.mergedFrom', { label: group.label }) }} ({{ group.files.length }})</div>
                <GitFileTree
                  v-if="isTreeView"
                  :files="group.files"
                  :file-type-label="fileTypeLabel"
                  :badge-class="badgeClass"
                  :selected-path="selectedFilePath || ''"
                  @select="drillToFile"
                />
                <template v-else>
                  <GitFileRow
                    v-for="f in group.files"
                    :key="f.path + '-' + f.type"
                    :file="f"
                    :file-type-label="fileTypeLabel"
                    :badge-class="badgeClass"
                    :selected-path="selectedFilePath || ''"
                    @select="drillToFile"
                  />
                </template>
              </div>
            </div>
            <!-- Regular commit or working tree: fold shared directories into a tree -->
            <div v-else class="drilldown-list">
              <template v-if="hasStaged">
                <div class="file-group-label">{{ t('git.history.staged') }}</div>
                <GitFileTree
                  v-if="isTreeView"
                  :files="stagedFiles"
                  :file-type-label="fileTypeLabel"
                  :badge-class="badgeClass"
                  :selected-path="selectedFilePath || ''"
                  @select="drillToFile"
                />
                <template v-else>
                  <GitFileRow
                    v-for="f in stagedFiles"
                    :key="f.path + '-' + f.type + '-s'"
                    :file="f"
                    :file-type-label="fileTypeLabel"
                    :badge-class="badgeClass"
                    :selected-path="selectedFilePath || ''"
                    @select="drillToFile"
                  />
                </template>
              </template>
              <template v-if="hasUnstaged">
                <div v-if="hasStaged" class="file-group-label">{{ t('git.history.unstaged') }}</div>
                <GitFileTree
                  v-if="isTreeView"
                  :files="unstagedFiles"
                  :file-type-label="fileTypeLabel"
                  :badge-class="badgeClass"
                  :selected-path="selectedFilePath || ''"
                  @select="drillToFile"
                />
                <template v-else>
                  <GitFileRow
                    v-for="f in unstagedFiles"
                    :key="f.path + '-' + f.type"
                    :file="f"
                    :file-type-label="fileTypeLabel"
                    :badge-class="badgeClass"
                    :selected-path="selectedFilePath || ''"
                    @select="drillToFile"
                  />
                </template>
              </template>
            </div>
          </div>
        </div>

        <!-- Draggable divider between the list and the diff. Same component
             (SplitDivider) the file manager / mail split uses, so the drag
             feel, hit area and hover highlight are identical. Only mounted
             when there is a right pane to resize; CSS hides it when narrow. -->
        <SplitDivider
          v-if="mode === 'project'"
          class="ghs-divider"
          orientation="horizontal"
          :title="t('common.dragToResize')"
          @dragmove="onSplitMove"
        />

        <!-- Right pane: the selected file's diff -->
        <div class="ghs-diff drilldown-page">
          <div class="drilldown-header">
            <GitBreadcrumb
              :mode="mode"
              :current-view="currentView"
              :selected-commit="selectedCommit"
              :selected-file-path="selectedFilePath"
              @navigate="drillBack"
              @open-file="onOpenFile"
            />
            <div v-if="mode === 'project' && diffNavTotal > 0" class="diff-nav">
              <button
                class="diff-nav-btn"
                :disabled="diffNavIndex <= 0"
                :title="t('git.history.prevFile')"
                @click="diffNav.prev"
              >
                <ChevronUp :size="14" />
              </button>
              <span class="diff-nav-count">{{ diffNavIndex + 1 }}/{{ diffNavTotal }}</span>
              <button
                class="diff-nav-btn"
                :disabled="diffNavIndex < 0 || diffNavIndex >= diffNavTotal - 1"
                :title="t('git.history.nextFile')"
                @click="diffNav.next"
              >
                <ChevronDown :size="14" />
              </button>
            </div>
          </div>
          <div class="drilldown-body">
            <GitCommitMeta :commit="selectedCommit" :is-working-tree="isWorkingTree" :file-path="mode === 'file' ? file?.path : selectedFilePath" :show-commit-info="false" :disable-file-actions="isOtherBranch" @open-file="onOpenFile" @reveal-file="onRevealFile" />
            <GitDiffView
              :loading="diffState.loading"
              :empty="diffState.empty"
              :html="diffState.html"
              :no-wrap="mode === 'project'"
              :file-path="mode === 'project' ? toProjectPath(selectedFilePath) : file?.path"
              :commit-sha="selectedSHA || ''"
            />
          </div>
        </div>
    </div>
      </div>

    <!-- View: worktree & branch management -->
    <div v-else-if="currentView === 'manage'" class="drilldown-page">
      <div class="drilldown-header">
        <GitBreadcrumb mode="project" current-view="manage" @navigate="drillBack" />
      </div>
      <GitManageContent :repo="gitRepo" />
    </div>
  </div>
</template>

<script setup>
import { ChevronUp, ChevronDown, FileText, List, FolderTree } from 'lucide-vue-next'
import GitFileTree from './GitFileTree.vue'
import GitFileRow from './GitFileRow.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import EmptyState from '@/components/common/EmptyState.vue'
import { ref, computed, onMounted, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import GitCommitList from './GitCommitList.vue'
import GitCommitMeta from './GitCommitMeta.vue'
import GitDiffView from './GitDiffView.vue'
import GitBreadcrumb from './GitBreadcrumb.vue'
import GitManageContent from './GitManageContent.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import SplitDivider from '@/components/common/SplitDivider.vue'
import { readAppliedUIScale } from '@/utils/uiScale'
import { store } from '@/stores/app.ts'
import { consumePendingCommitNav, pendingCommitNav, consumePendingManageNavigation, pendingManageView } from '@/composables/useCommitNavigation.ts'
import { useDiffNavigation } from '@/composables/useDiffNavigation.ts'
import { useFeatureBackHandler, PRIORITY_PAGE } from '@/composables/useEdgeSwipeBack'
import { shouldShowFullLoading } from '@/utils/gitFileHistory'
import { useGitHistoryView } from '@/composables/useGitHistoryView'
import { gitFetch, createSeqGuard } from '@/utils/gitApi'
import { useToast } from '@/composables/useToast'
import { revealInFileManager } from '@/composables/useFilePathAnnotation.ts'
import {
  readPanelState, writePanelState, layoutEpoch, DEFAULT_GIT_FILE_VIEW_MODE,
} from '@/utils/panelState'
const { t } = useI18n()

const props = defineProps({
  mode: {
    type: String,
    default: 'project', // 'project' | 'file'
  },
  file: Object, // { path, name } — used when mode === 'file'
  active: {
    type: Boolean,
    default: false,
  },
})

const emit = defineEmits(['open-file'])

function onOpenFile(path) {
  // App.vue's handleSelectFile switches to the file-view tab.
  emit('open-file', toProjectPath(path))
}

/**
 * Reveal the file in the file manager. Routed through the shared directory-jump
 * event (not the navToFileInManager primitive) so the jump records a return
 * origin: this host is a jump-capable surface, and Back must come back here
 * rather than walking up the directory tree.
 */
function onRevealFile(path) {
  void revealInFileManager(toProjectPath(path), 'history')
}

// ─── Shared git-history logic ───────────────────────────────────────────────
// State, loading and drill-down navigation are shared with GitHistoryDrawer —
// see useGitHistoryView. This host contributes only the tab-activation
// trigger, the manage view, diff prev/next, search, and its own chrome.

// Track git state so a tab re-entry can tell whether anything changed.
const lastGitState = ref({ branch: '', head: '', dirty: false, changeCount: 0 })
// Identity tracking for project hot-switches.
const lastProjectRoot = ref(null)
const lastFilePath = ref(null)

// ─── Repository view (which nested git project is on screen) ────────────────
// A project directory may hold several repositories (a workspace folder, a
// repo with submodules). `gitRepo` is the project-relative path of the one
// being read — '' means the project root itself. Every git request made from
// this panel carries it, so the whole panel (history, branches, manage) stays
// on the same repository.
const gitRepo = ref('')
const repos = ref([])

/** The checked-out branch of the repository on screen (not of the project). */
const repoCurrentBranch = ref('')

async function loadRepos() {
  try {
    const resp = await gitFetch('/api/git/repos')
    if (!resp || !resp.ok) return
    const data = await resp.json()
    const list = Array.isArray(data.repos) ? data.repos : []
    repos.value = list
    // The root is not a repository but something below it is: open the first
    // one instead of showing "not a git repo" for a folder that only groups
    // repositories. A root repository always stays the default.
    if (!list.some(r => r.path === '.')) {
      if (!list.some(r => r.path === gitRepo.value)) {
        gitRepo.value = list[0]?.path || ''
      }
    } else if (gitRepo.value && !list.some(r => r.path === gitRepo.value)) {
      // The selected repository disappeared (deleted, or the project changed).
      gitRepo.value = ''
    }
  } catch {
    // No picker; the panel still works against the project root.
  }
}

/** Switch the panel to another repository and reload everything it shows. */
async function onChangeRepo(path) {
  // The picker speaks in listing paths; the requests speak in "empty = root".
  const next = path === '.' ? '' : path
  if (next === gitRepo.value) return
  gitRepo.value = next
  viewBranch.value = ''
  // The previous repository's branch is not this one's — leaving it in place
  // would label the branch picker with another repository's branch until the
  // new list arrives.
  repoCurrentBranch.value = ''
  divergence.value = emptyDivergence()
  currentView.value = 'commits'
  // Clear the previous repository's rows first: loadProjectHistory decides
  // between the full spinner and a background refresh from what is already on
  // screen, and another repository's commits are not something to keep.
  commits.value = []
  error.value = ''
  lastGitState.value = { branch: '', head: '', dirty: false, changeCount: 0 }
  // onRefresh (not loadProjectHistory) so the search text and the "loaded more
  // pages" flag are reset too: they describe the repository that just left the
  // screen, and a leftover query would filter the new repository's history
  // down to nothing.
  await Promise.all([onRefresh(), loadBranches(), loadDivergence()])
}

// ─── Branch view (read-only browsing of other branches) ─────────────────────
// '' means "the checked-out branch". Any other value is a read-only view of
// that branch: the history request carries ?ref=, the working-tree row is
// suppressed (it describes the workspace, not the branch), and the file
// actions are disabled because the workspace does not hold those files.
const viewBranch = ref('')
const branches = ref([])
// The branch of the repository on screen. store.state.gitBranch describes the
// project root, which is a different repository once a nested one is selected,
// so it is only used as the answer for the root itself.
const currentBranch = computed(() =>
  gitRepo.value ? repoCurrentBranch.value : (repoCurrentBranch.value || store.state.gitBranch))
const isOtherBranch = computed(() => !!viewBranch.value && viewBranch.value !== currentBranch.value)

/** Attach the selected repository to a /api/git/* URL. */
function withRepo(url) {
  if (!gitRepo.value) return url
  const sep = url.includes('?') ? '&' : '?'
  return `${url}${sep}repo=${encodeURIComponent(gitRepo.value)}`
}

/**
 * Turn a path inside the repository on screen into a project-relative path.
 *
 * Everything the git panel shows (commit files, diffs) is relative to the
 * repository being read. Opening or revealing a file hands the path to the
 * project-level file viewer, which resolves it against the project root — so
 * a nested repository's path has to be prefixed, or the viewer opens a
 * different file (or nothing) at the same relative path.
 */
function toProjectPath(path) {
  if (!path || !gitRepo.value) return path
  return `${gitRepo.value}/${path}`
}

// Rapid repository switches must not let a slow earlier response overwrite a
// newer one — the history and the comparison have the same guard for the same
// reason. Without it, switching A → B quickly can end with A's branch list (and
// A's "current branch", which drives the read-only-branch check) on screen.
const branchSeq = createSeqGuard()

async function loadBranches() {
  const token = branchSeq.token()
  try {
    const resp = await gitFetch(withRepo('/api/git/branches'), { signal: token.signal })
    if (!branchSeq.isCurrent(token)) return
    if (!resp || !resp.ok) return
    const data = await resp.json()
    repoCurrentBranch.value = data.currentBranch || ''
    // Only offer the picker when the server understands ?ref=. A newer web
    // bundle can be served by an older binary, and a picker that silently
    // returns the current branch's commits would mislabel them.
    branches.value = data.refView ? (data.branches || []) : []
  } catch {
    // The picker simply stays hidden; history still works for the current
    // branch, so a failed branch listing must not surface as a page error.
  }
}

async function onChangeBranch(name) {
  if (name === viewBranch.value) return
  viewBranch.value = name
  // Drop the previous branch's comparison immediately. The request takes a
  // moment, and until it lands the old numbers would be shown next to the new
  // branch's commits — including a strip listing commits that branch does not
  // have.
  divergence.value = emptyDivergence()
  currentView.value = 'commits'
  await Promise.all([loadProjectHistory(), loadDivergence()])
}

// ─── Divergence from the upstream ──────────────────────────────────────────
// Which commits are unpushed, and which the remote has and we do not. The
// branch listing already carries the counts; this carries the commits
// themselves, so the list can mark rows and the strip can name them.
//
// Fetched separately from the history on purpose: /api/git/project-history is
// cached by (path, skip, HEAD sha), and a fetch only moves remote refs — it
// would never invalidate that cache.
function emptyDivergence() {
  return { hasUpstream: false, upstream: '', ahead: [], behind: [], aheadCount: 0, behindCount: 0 }
}

const divergence = ref(emptyDivergence())
// Rapid branch switches must not let a slow earlier response overwrite a newer
// one — the history list has the same guard for the same reason.
const divergenceSeq = createSeqGuard()

async function loadDivergence() {
  const token = divergenceSeq.token()
  try {
    const q = viewBranch.value ? `?ref=${encodeURIComponent(viewBranch.value)}` : ''
    const resp = await gitFetch(withRepo(`/api/git/divergence${q}`), { signal: token.signal })
    if (!divergenceSeq.isCurrent(token)) return false
    if (!resp || !resp.ok) {
      // Reset rather than keep the old value: after a branch switch, stale
      // numbers would describe a branch that is no longer on screen.
      divergence.value = emptyDivergence()
      return false
    }
    const data = await resp.json()
    divergence.value = {
      hasUpstream: !!data.hasUpstream,
      upstream: data.upstream || '',
      ahead: data.ahead || [],
      behind: data.behind || [],
      aheadCount: data.aheadCount || 0,
      behindCount: data.behindCount || 0,
    }
    return true
  } catch {
    // A failed comparison must not break the history itself — but it must not
    // leave the previous branch's comparison on screen either.
    if (divergenceSeq.isCurrent(token)) divergence.value = emptyDivergence()
    return false
  }
}

// ─── Refresh ───────────────────────────────────────────────────────────────
// "Refresh" means re-read git state, which includes the comparison. Without
// this, a commit made in the terminal appears in the list with no "unpushed"
// mark until the tab is left and re-entered.
async function onRefreshAll() {
  await Promise.all([onRefresh(), loadDivergence()])
}

// ─── Fetch from remotes ────────────────────────────────────────────────────
// The server runs `git fetch --all`: remote-tracking refs move, the branch and
// the working tree do not. That is why this is safe to press while reading
// history — nothing on disk changes, only the ahead/behind numbers next to the
// branch.
const fetching = ref(false)
const toast = useToast()

async function onFetch() {
  if (fetching.value) return
  fetching.value = true
  try {
    // A fetch waits on the network, so it gets a much longer budget than the
    // 10s default used by the read-only history requests (the server gives up
    // at 60s).
    const resp = await gitFetch(withRepo('/api/git/fetch'), { method: 'POST', timeoutMs: 90_000 })
    const data = await resp.json().catch(() => ({}))
    const before = { ahead: divergence.value.aheadCount, behind: divergence.value.behindCount }
    // Always refresh: the branch list is where ahead/behind comes from, and a
    // failed fetch may still have updated some remotes.
    const [, , divergenceOk] = await Promise.all([loadBranches(), store.loadGitBranch(), loadDivergence()])
    if (data.success) {
      // Say what changed. "Fetched" alone leaves the user looking at the same
      // numbers and wondering whether anything happened.
      //
      // Only when the comparison actually reloaded: on failure it is reset to
      // 0/0, which would otherwise be reported as "now in sync".
      const changed = divergenceOk
        && (before.ahead !== divergence.value.aheadCount || before.behind !== divergence.value.behindCount)
      toast.show(
        changed
          ? t('git.fetch.changed', { ahead: divergence.value.aheadCount, behind: divergence.value.behindCount })
          : (data.summary || t('git.fetch.success')),
        { type: 'success' },
      )
    } else if (data.error === 'fetch_timeout') {
      toast.show(t('git.fetch.timeout'), { type: 'error', duration: 6000 })
    } else if (data.error === 'git_busy') {
      toast.show(t('git.fetch.busy'), { type: 'error', duration: 6000 })
    } else {
      // git's own wording (auth failure, unreachable host) is more useful than
      // a generic message.
      toast.show(data.errorDetail || t('git.fetch.failed'), { type: 'error', duration: 8000 })
    }
  } catch (err) {
    const timedOut = err instanceof Error && err.name === 'GitTimeoutError'
    toast.show(timedOut ? t('git.fetch.timeout') : t('git.fetch.failed'), { type: 'error', duration: 6000 })
  } finally {
    fetching.value = false
  }
}

/**
 * Jump to a commit that arrived from a chat link. The commit may belong to any
 * branch, so the read-only branch view is left first — otherwise a link to a
 * commit outside the branch on screen would land on "not found".
 */
async function goToCommit(sha, filePath = '') {
  viewBranch.value = ''
  await navigateToCommit(sha, filePath)
}

const {
  loading, error, commits, hasMore, searchLoading, loadingMore, isGit, untracked,
  currentView, selectedSHA, filesLoading, filesRefreshing, files, mergeGroups,
  selectedFilePath, diffState, hasLoadedMore, refreshHint,
  commitListRef,
  selectedCommit, isWorkingTree, mode, stagedFiles, unstagedFiles,
  hasStaged, hasUnstaged, totalFileCount, workingTreeFileCount,
  fileTypeLabel, badgeClass, resetListState,
  loadProjectHistory, loadFileHistory, loadMoreCommits, onSearch, onRefresh,
  loadDiff, onFilesRefresh,
  reloadPreservingDrillDown,
  onCommitSelect, drillBack, drillToFile, navigateToCommit,
} = useGitHistoryView({
  t,
  mode: () => props.mode,
  filePath: () => props.file?.path,
  branchRef: () => viewBranch.value,
  repoRef: () => gitRepo.value,
  useAbortSignal: true,
  // Remote-only commits are listed above the history, not in it, so selecting
  // one has to be resolved from the divergence payload.
  extraCommits: () => divergence.value.behind,
  onProjectHistoryLoaded: () => {
    // Record git state after a successful load so the active watcher can tell
    // whether a later re-entry needs a reload.
    lastGitState.value = {
      branch: store.state.gitBranch,
      head: store.state.gitHead,
      dirty: store.state.gitDirty,
      changeCount: store.state.gitWorkingTreeChangeCount,
    }
    refreshHint.value = false
  },
})

function resetState() {
  resetListState()
  viewBranch.value = ''
  gitRepo.value = ''
  repoCurrentBranch.value = ''
  repos.value = []
  divergence.value = emptyDivergence()
  lastProjectRoot.value = null
  lastFilePath.value = null
}

// Diff prev/next navigation: flat ordered list + prev/next helpers so the
// user can hop between file diffs without returning to the file list.
const diffNav = useDiffNavigation({
    files,
    mergeGroups,
    selectedFilePath,
    loadDiff,
})
const diffNavTotal = diffNav.total
const diffNavIndex = diffNav.index

// ─── Changed-file list view: tree vs flat ───────────────────────────────────
// A device-level view preference (not layout-scoped), persisted via panelState.
// Both modes render the shared GitFileRow so icon/badge/font spacing is identical;
// the tree adds directory folding + indentation, the flat list shows the dir.
const fileViewMode = ref(readPanelState('gitFileViewMode') || DEFAULT_GIT_FILE_VIEW_MODE)

// ─── Split ratio: list | diff ──────────────────────────────────────────────
// The divider between the panes is draggable (shared SplitDivider). The ratio
// is persisted per device like the mail split, and clamped to each pane's
// readable minimum (16rem list / 24rem diff, matching the CSS thresholds).
const detailRef = ref(null)
const GIT_SPLIT_MIN_LIST = 16
const GIT_SPLIT_MIN_DIFF = 24
function clampGitSplitRatio(value) {
  const n = Number(value)
  if (!Number.isFinite(n)) return 0.38
  return Math.min(Math.max(n, 0.2), 0.8)
}
const splitRatio = ref(clampGitSplitRatio(readPanelState('gitSplitRatio')))
function onSplitMove(clientX) {
  const el = detailRef.value
  if (!el) return
  const rect = el.getBoundingClientRect()
  if (rect.width <= 0) return
  const scale = readAppliedUIScale()
  const minLeft = (GIT_SPLIT_MIN_LIST * scale) / rect.width
  const minRight = (GIT_SPLIT_MIN_DIFF * scale) / rect.width
  const ratio = Math.min(Math.max((clientX - rect.left) / rect.width, minLeft), 1 - minRight)
  splitRatio.value = ratio
  writePanelState('gitSplitRatio', ratio)
}

watch(layoutEpoch, () => {
  fileViewMode.value = readPanelState('gitFileViewMode') || DEFAULT_GIT_FILE_VIEW_MODE
})

function setFileViewMode(mode) {
  if (mode !== 'tree' && mode !== 'list') return
  fileViewMode.value = mode
  writePanelState('gitFileViewMode', mode)
}

function toggleFileViewMode() {
  setFileViewMode(fileViewMode.value === 'tree' ? 'list' : 'tree')
}

const isTreeView = computed(() => fileViewMode.value === 'tree')

// ─── Manage view (this host only) ───────────────────────────────────────────

function navigateToManage() {
  currentView.value = 'manage'
}

// Register back handler for git drill-down navigation
// canGoBack: active tab AND not on the commit list (root view)
// goBack: pop one level (diff→files in project mode, otherwise →commits)
useFeatureBackHandler(
    'git-history',
    () => props.active && currentView.value !== 'commits',
    () => {
        if (currentView.value === 'diff' && props.mode === 'project') {
            drillBack('files')
        } else {
            drillBack('commits')
        }
    },
    PRIORITY_PAGE,
)

// GitCommitList manages its own IntersectionObserver lifecycle (created in
// onMounted, disconnected in onUnmounted), so the parent does not need to
// call observeList() when switching back to the commits view.

// Watch for commit navigation requests from chat (handles the case where
// the history tab is already active and a commit hash link is clicked)
watch(pendingCommitNav, async (nav) => {
  if (!nav || !props.active) return
  const consumed = consumePendingCommitNav()
  if (consumed) {
    await goToCommit(consumed.sha, consumed.filePath)
  }
})

// Watch for manage-view navigation requests from branch badge click
// (handles the case where the history tab is already active)
watch(pendingManageView, async (pending) => {
  if (!pending || !props.active) return
  const consumed = consumePendingManageNavigation()
  if (consumed) {
    currentView.value = 'manage'
  }
})

// ─── Lifecycle ──────────────────────────────────────────────────────────────

// When tab becomes active, check if git state changed or pending navigation
watch(() => props.active, async (nowActive) => {
  if (!nowActive || props.mode !== 'project') return

  // Resolve which repository is on screen before anything is read from git —
  // the history, branch and comparison requests all carry it.
  await loadRepos()

  // Check for pending manage-view navigation (from branch badge click)
  if (consumePendingManageNavigation()) {
    currentView.value = 'manage'
    return
  }

  // Check for pending commit navigation (from chat hash links / commit card)
  const pending = consumePendingCommitNav()
  if (pending) {
    await goToCommit(pending.sha, pending.filePath)
    return
  }

  await store.loadGitBranch()
  await loadBranches()
  await loadDivergence()
  const cur = { branch: store.state.gitBranch, head: store.state.gitHead, dirty: store.state.gitDirty, changeCount: store.state.gitWorkingTreeChangeCount }
  // `store` only knows the project root. For a nested repository there is
  // nothing to compare against, and pretending "nothing changed" would leave a
  // list that is stale after a commit made elsewhere — so a nested repository
  // refreshes on every re-entry (still honouring the extra-pages guard below).
  const changed = !!gitRepo.value || (lastGitState.value.branch &&
    (cur.branch !== lastGitState.value.branch ||
     cur.head !== lastGitState.value.head ||
     cur.dirty !== lastGitState.value.dirty ||
     cur.changeCount !== lastGitState.value.changeCount))
  if (changed) {
    if (hasLoadedMore.value) {
      // User has extra data loaded — don't auto-refresh, just hint
      refreshHint.value = true
    } else {
      // Only first page — safe to auto-refresh. reloadPreservingDrillDown
      // restores the drill-down that the reload clears, so re-entering the tab
      // while sitting on the working-tree file list no longer renders blank.
      await reloadPreservingDrillDown()
    }
  }
  lastGitState.value = { ...cur }
})

onMounted(async () => {
  // Refresh git working-tree state (dock badge) on mount. TabPanel conditionally
  // mounts this component the first time history is opened — at that point
  // props.active is already true, so the props.active watch never fires and the
  // dock badge would stay stale (e.g. a session finished while the user was
  // elsewhere, then they open history for the first time). Refreshing on mount
  // guarantees opening history is a reliable badge-refresh trigger.
  // Only refresh when actually active: during a project hot-switch the whole
  // component tree is rebuilt while the history tab is NOT the active tab, so
  // the mount-time refresh would be a redundant duplicate of App.vue's own
  // state sync (the props.active watch picks it up when the user later enters
  // the tab).
  const currentProject = store.state.projectRoot
  const currentFile = props.file?.path
  const identityChanged =
    (lastProjectRoot.value !== currentProject) ||
    (props.mode === 'file' && lastFilePath.value !== currentFile)

  if (identityChanged) {
    resetState()
    lastProjectRoot.value = currentProject
    lastFilePath.value = currentFile
  }

  // The repository list decides which repository the initial history request
  // addresses, so it has to land before anything below.
  await loadRepos()

  if (props.active) {
    store.loadGitBranch().catch(() => {})
    loadBranches()
    loadDivergence()
  }

  // If navigating from branch badge click, go directly to manage view
  if (consumePendingManageNavigation()) {
    currentView.value = 'manage'
    if (shouldShowFullLoading(commits.value, error.value)) {
      await loadProjectHistory()
    }
    return
  }

  // If navigating from a commit hash link, go directly to that commit (and to
  // the clicked file's diff when the request named one)
  const pending = consumePendingCommitNav()
  if (pending) {
    await goToCommit(pending.sha, pending.filePath)
    return
  }

  if (shouldShowFullLoading(commits.value, error.value)) {
    if (props.mode === 'file' && props.file?.path) {
      await loadFileHistory(props.file.path)
    } else {
      await loadProjectHistory()
    }
  }
})
</script>

<style scoped>
.git-history-content {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  overflow: hidden;
  /* Page root surface, shared with every other left-panel tab (see
     `--panel-page-bg`). The drill-down header (global .drilldown-header) is
     transparent, so it reads as the top of this surface rather than as a
     second, contrasting bar — and the row hover tint (--bg-secondary) stays
     visible against it instead of vanishing into a bg-secondary panel
     behind. */
  background: var(--panel-page-bg);
}

.git-history-loading {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
}

/* A skeleton must fill the body and align with the real rows; centring it
   would shrink it to its content and float a narrow column in the middle. */
.git-history-loading--skeleton {
  align-items: stretch;
  justify-content: flex-start;
  min-width: 0;
  /* 14dp is `.drilldown-item`'s inset — the rows this placeholder previews. */
  --panel-skeleton-inset: calc(14 * var(--dp));
}

.git-history-error {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-lg);
}

/* ─── Drill-down shared ──────────────────────────────────────────────────
   The shell (.drilldown-page), header bar (.drilldown-header), count badge
   colour (.drilldown-count) and header icon buttons (.drilldown-refresh-btn)
   are declared GLOBALLY in web/css/components.css ("Git history panel chrome")
   because GitCommitList, GitHistoryDrawer and this component all render them. */

/* ─── Detail: files + diff ─────────────────────────────────────────────
   project mode renders two panes; file mode has no file list, so only the
   diff pane exists. The container query decides whether the file list and
   the diff sit side by side based on THIS PANEL's width — not the viewport:
   in wide-screen layout the history dock is only ~40% of the window, so a
   viewport media query would wrongly claim there is room for two columns. */
/* The size container lives on the OUTER wrapper. An element cannot query the
   container it establishes itself, so the inner .git-history-detail (and its
   panes) must be descendants of the container for @container to match them. */
.git-history-detail-container {
  /* Minimum readable widths (design px) of each pane when they sit side by
     side: the file tree needs room for name + status badge, the diff needs
     room to read a line of code. The split threshold is their SUM plus a
     deliberate slack (16 + 24 + 10 = 50rem): at the bare sum both columns sit
     at their absolute floor and the pair reads cramped, so two columns only
     appear when the panel is genuinely wide.
     @container conditions cannot use var()/calc(), so the threshold is a
     literal below; gitHistorySplit.css.test.ts guards the derivation. */
  --ghs-files-min: 16rem;
  --ghs-diff-min: 24rem;
  --ghs-split-slack: 10rem;
  container-type: inline-size;
  container-name: git-history-detail;
  display: flex;
  flex: 1;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}

.git-history-detail {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
  min-width: 0;
  overflow: hidden;
}

.ghs-files,
.ghs-diff {
  min-height: 0;
  min-width: 0;
}

/* The file-list pane of the in-panel split must NOT reserve the wide-screen
   window-control corner — but only while the diff pane sits beside it.

   `.col-left--chrome .tab-panel .drilldown-header` (css/components.css)
   reserves two control widths on the right of EVERY drilldown header, because
   App.vue overlays the minimise/maximise cluster on the panel's own header.
   That cluster sits at the RIGHT EDGE of the left column:
     - two panes side by side → the cluster lands over the DIFF pane's
       header, so the FILE LIST's header is one column to the left of it and
       needs no reservation. Reserving one left a strip of bare header where
       the eye expects the buttons flush against the divider.
     - the list alone on screen (no file picked yet, or a narrow panel) →
       the cluster lands over the LIST's own header, so the reservation must
       stay, or the buttons render under the translucent cluster.

   The override therefore lives ONLY inside the split's container query (see
   the `@container git-history-detail` block below) and not here: outside the
   query the shared chrome reservation stands.

   Round-2 bug note: an unconditional rule at this point (`.ghs-files >
   .drilldown-header { padding-right: … }`) cancelled the reservation in the
   full-bleed states too, and the refresh button rendered under the cluster.
   Do not re-add one. */

/* Narrow / file mode: exactly one pane visible, the original drill-down. */
.git-history-detail.show-files .ghs-diff,
.git-history-detail.show-diff .ghs-files {
  display: none;
}

/* Wide project mode: both panes visible, side by side. Each pane scrolls
   independently; a hairline separator keeps the two columns legible.
   The file list gets a modest SHARE of the panel (38%) but never less than
   --ghs-files-min, and the diff takes the rest but never less than
   --ghs-diff-min — so on a very wide panel the diff is not starved and on a
   just-over-threshold panel neither column collapses below readable width. */
/* The draggable divider only exists in the wide two-pane layout. */
.ghs-divider {
  display: none;
}

@container git-history-detail (min-width: 50rem) {
  .git-history-detail.is-project-mode {
    flex-direction: row;
  }

  .git-history-detail.is-project-mode .ghs-files,
  .git-history-detail.is-project-mode .ghs-diff {
    display: flex;
    flex-direction: column;
  }

  .git-history-detail.is-project-mode .ghs-files {
    /* Draggable width (set from the shared SplitDivider drag), clamped in JS
       to both panes' readable minimums. */
    flex: 0 0 var(--ghs-files-ratio, 38%);
    min-width: var(--ghs-files-min);
  }

  .git-history-detail.is-project-mode .ghs-diff {
    flex: 1 1 var(--ghs-diff-min);
    min-width: 0;
  }

  .git-history-detail.is-project-mode.show-files .ghs-diff,
  .git-history-detail.is-project-mode.show-diff .ghs-files {
    display: flex; /* override the narrow single-pane rule above */
  }

  /* The draggable line replaces the old static border. */
  .git-history-detail.is-project-mode .ghs-divider {
    display: block;
  }

  /* No file picked yet: the list owns the full width. An empty diff pane would
     just be a blank right column above an empty area. */
  .git-history-detail.is-project-mode.no-diff-selected .ghs-diff,
  .git-history-detail.is-project-mode.no-diff-selected .ghs-divider {
    display: none;
  }

  /* Two panes are side by side here, so the window-control overlay (App.vue
     `.panel-head`) lands over the DIFF pane's header at the panel's right
     edge — NOT over the file list's header one column to the left. The list
     therefore gives back the reservation the shared chrome rule makes on
     every drilldown header (css/components.css); keeping it left a strip of
     bare header before the divider (reported with a screenshot).

     Inside this query, exactly and only when the two panes share the panel:
     the default above keeps the reservation for the full-bleed states (no
     file picked yet, narrow panel), where the cluster DOES sit over the
     list's header.

     Specificity: this selector (0,4,0) beats the shared chrome rule's
     `.col-left--chrome .tab-panel .drilldown-header` (0,3,0), so no
     `!important` is needed — and it must stay that way. */
  .git-history-detail.is-project-mode .ghs-files > .drilldown-header {
    padding-right: var(--panel-header-pad-x);
  }

  .git-history-detail.is-project-mode.no-diff-selected .ghs-files {
    flex: 1 1 auto;
  }
}

/* Tree / flat view toggle button in the file-list header. One button, the same
   shape and glyph scale as the refresh button beside it — the header has no
   segmented controls anywhere else, so a pair of buttons was the odd one out.
   The glyph shows the mode you are IN. */
.ghs-view-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  flex-shrink: 0;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-sm, calc(6 * var(--dp)));
  /* No resting colour/fill difference between the two modes: the glyph IS
     the state, and it changes on click. Tinting one of them (as an "on"
     switch) would imply there is an off state — the list is always one or
     the other. */
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  padding: 0;
  transition: background var(--duration-base), color var(--duration-base);
}

.ghs-view-btn:hover {
  color: var(--text-primary, #212529);
  background: var(--bg-hover, rgb(0 0 0 / 6%));
}

.diff-nav {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  margin-left: var(--space-3);
}

.diff-nav-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-secondary, #555);
  cursor: pointer;
  padding: 0;
  line-height: 1;
  transition: background var(--duration-base), color var(--duration-base);
}

@media (hover: hover) {
  .diff-nav-btn:hover:not(:disabled) {
    background: var(--bg-tertiary, #e9ecef);
    color: var(--accent-color, #4a90d9);
  }
}

.diff-nav-btn:disabled {
  opacity: var(--opacity-disabled);
  cursor: default;
}

.diff-nav-count {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted, #999);
  padding: 0 var(--space-2);
  white-space: nowrap;
}

.drilldown-list {
  padding: var(--space-3) 0;
}

.drilldown-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: calc(11 * var(--dp)) calc(14 * var(--dp));
  cursor: pointer;
  transition: background var(--duration-base);
  border-bottom: 1px solid var(--border-color, #dee2e6);
}

@media (hover: hover) {
  .drilldown-item:hover {
    background: var(--bg-secondary, #f8f9fa);
  }
}

.drilldown-item:active {
  background: var(--bg-tertiary, #e9ecef);
}

.git-history-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-lg);
}

/* ─── File list (project mode) ────────────────────────────────────────── */

.git-file-icon {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  display: flex;
  align-items: center;
}

.git-file-type-badge {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-bold);
  padding: var(--space-1) calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  flex-shrink: 0;
  letter-spacing: 0.02em;
}

.badge-A { background: color-mix(in srgb, var(--color-green, #16a34a) 15%, transparent); color: var(--color-green, #16a34a); }
.badge-M { background: color-mix(in srgb, var(--color-yellow, #a16207) 15%, transparent); color: var(--color-yellow, #a16207); }
.badge-D { background: color-mix(in srgb, var(--color-red, #dc2626) 15%, transparent); color: var(--color-red, #dc2626); }
.badge-R { background: color-mix(in srgb, var(--color-purple, #7c3aed) 15%, transparent); color: var(--color-purple, #7c3aed); }
.badge-U { background: var(--bg-tertiary, #f0f0f0); color: var(--text-muted, #999); }
.badge-staged { border: 1px solid var(--accent-color, #4a90d9); }

.git-file-info {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: 1px;
}

.git-file-name {
  color: var(--text-primary, #212529);
  font-size: var(--font-size-md);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.git-file-dir {
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  opacity: var(--opacity-hover);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.file-group-label {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted, #999);
  padding: var(--space-4) calc(14 * var(--dp)) var(--space-2);
  letter-spacing: 0.03em;
}

.merge-group + .merge-group {
  border-top: 1px solid var(--border-color, #dee2e6);
  margin-top: var(--space-2);
  padding-top: var(--space-2);
}
</style>
