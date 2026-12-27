<template>
  <BottomSheet ref="bottomSheetRef" :open="open" size="wide" @close="handleClose">
    <template #header>
      <GitBranch :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ mode === 'file' ? t('git.history.fileHistory') : t('git.history.projectHistory') }}</span>
      <div v-if="mode === 'file' && file?.path" class="bs-header-description">
        <HeaderMarquee :text="activeFilePath || file.path">{{ activeFilePath || file.path }}</HeaderMarquee>
      </div>
      <button
        v-if="mode === 'file'"
        class="bs-header-btn"
        :title="t('git.history.browseFiles')"
        @click="openBrowse"
      >
        <FolderSearch :size="16" />
      </button>
    </template>

    <!-- Loading (initial) -->
    <div v-if="loading" class="git-history-loading git-history-loading--skeleton">
      <PanelSkeleton variant="list" :rows="10" :meta="true" :label="t('common.loading')" />
    </div>

    <!-- Error -->
    <div v-else-if="error" class="git-history-error">
      {{ error }}
    </div>

    <!-- Browse: pick any file in the project to see its history -->
    <div v-else-if="currentView === 'browse'" class="drilldown-page">
      <div class="drilldown-header">
        <button class="browse-back" :title="t('git.history.backToFileHistory')" @click="closeBrowse">
          <ChevronLeft :size="16" />
        </button>
        <span class="browse-title">{{ t('git.history.browseFiles') }}</span>
      </div>
      <div class="drilldown-body">
        <div v-if="browseLoading" class="git-history-loading git-history-loading--skeleton">
          <PanelSkeleton variant="list" :rows="10" :meta="true" :label="t('common.loading')" />
        </div>
        <div v-else-if="browseError" class="git-history-error">{{ browseError }}</div>
        <div v-else-if="browseFiles.length === 0" class="git-history-empty">{{ t('git.history.noFiles') }}</div>
        <GitFileBrowseTree v-else :files="browseFiles" :selected-path="activeFilePath" @select="onBrowseSelect" />
      </div>
    </div>

    <!-- View: commit list (shared by both modes) -->
    <GitCommitList
      v-else-if="currentView === 'commits'"
      ref="commitListRef"
      :commits="commits"
      :is-git="isGit"
      :has-more="hasMore"
      :loading-more="loadingMore"
      :load-more-error="loadMoreError"
      :search-loading="searchLoading"
      :loading="false"
      :error="''"
      :untracked="untracked"
      :count-label="mode === 'file' ? t('git.history.records') : t('git.history.commitRecords')"
      :selected-s-h-a="selectedSHA"
      :mode="mode"
      :wt-file-count="workingTreeFileCount"
      @select="onCommitSelect"
      @search="onSearch"
      @load-more="loadMoreCommits"
      @retry-load-more="retryLoadMore"
      @refresh="onRefresh"
    />

    <!-- View: file list for selected commit (project mode only) -->
    <div v-else-if="currentView === 'files'" class="drilldown-page">
      <div class="drilldown-header">
        <GitBreadcrumb
          mode="project"
          :current-view="currentView"
          :selected-commit="selectedCommit"
          @navigate="drillBack"
        />
        <span class="drilldown-count count-badge">{{ t('git.history.fileCount', { count: totalFileCount }) }}</span>
        <RefreshButton
          class="drilldown-refresh-btn"
          :loading="filesLoading || filesRefreshing"
          :disabled="filesLoading || filesRefreshing"
          :title="t('git.history.refresh')"
          @click.stop="onFilesRefresh"
        />
      </div>
      <!-- The meta panel goes INSIDE .drilldown-body, not beside it.
           .drilldown-page is `overflow: hidden` and .diff-meta-panel is
           `flex-shrink: 0`, so a long commit message (the body row) used to
           grow the panel past the page height and squeeze the file list to
           0px — with the page itself unable to scroll, so the list was simply
           unreachable. Inside the scrolling body the two scroll together and
           nothing is clipped. The diff view below has always done this. -->
      <div class="drilldown-body">
        <GitCommitMeta :commit="selectedCommit" :is-working-tree="isWorkingTree" @open-file="onOpenFile" @reveal-file="onRevealFile" />
        <div v-if="filesLoading" class="git-history-loading git-history-loading--skeleton">
          <PanelSkeleton variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
        </div>
        <div v-else-if="totalFileCount === 0" class="git-history-empty">{{ t('git.history.noFileChanges') }}</div>
        <!-- Merge commit: grouped by parent branch, then folded into a tree -->
        <div v-else-if="mergeGroups.length > 0" class="drilldown-list">
          <div v-for="group in mergeGroups" :key="group.label" class="merge-group">
            <div class="file-group-label">{{ t('git.history.mergedFrom', { label: group.label }) }} ({{ group.files.length }})</div>
            <GitFileTree
              :files="group.files"
              :file-type-label="fileTypeLabel"
              :badge-class="badgeClass"
              @select="drillToFile"
            />
          </div>
        </div>
        <!-- Regular commit or working tree: fold shared directories into a tree -->
        <div v-else class="drilldown-list">
          <template v-if="hasStaged">
            <div class="file-group-label">{{ t('git.history.staged') }}</div>
            <GitFileTree
              :files="stagedFiles"
              :file-type-label="fileTypeLabel"
              :badge-class="badgeClass"
              @select="drillToFile"
            />
          </template>
          <template v-if="hasUnstaged">
            <div v-if="hasStaged" class="file-group-label">{{ t('git.history.unstaged') }}</div>
            <GitFileTree
              :files="unstagedFiles"
              :file-type-label="fileTypeLabel"
              :badge-class="badgeClass"
              @select="drillToFile"
            />
          </template>
        </div>
      </div>
    </div>

    <!-- View: diff (shared by both modes) -->
    <div v-else-if="currentView === 'diff'" class="drilldown-page">
      <div class="drilldown-header">
        <GitBreadcrumb
          :mode="mode"
          :current-view="currentView"
          :selected-commit="selectedCommit"
          :selected-file-path="selectedFilePath"
          @navigate="drillBack"
          @open-file="onOpenFile"
        />
      </div>
      <div class="drilldown-body">
        <GitCommitMeta :commit="selectedCommit" :is-working-tree="isWorkingTree" :file-path="mode === 'file' ? file?.path : selectedFilePath" :show-commit-info="false" @open-file="onOpenFile" @reveal-file="onRevealFile" />
        <GitDiffView
          :loading="diffState.loading"
          :empty="diffState.empty"
          :html="diffState.html"
          :no-wrap="mode === 'project'"
          :file-path="mode === 'project' ? selectedFilePath : file?.path"
          :commit-sha="selectedSHA || ''"
        />
      </div>
    </div>
  </BottomSheet>
</template>

<script setup>
import { GitBranch, FolderSearch, ChevronLeft } from 'lucide-vue-next'
import GitFileTree from './GitFileTree.vue'
import GitFileBrowseTree from './GitFileBrowseTree.vue'
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import HeaderMarquee from '@/components/common/HeaderMarquee.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import GitCommitList from './GitCommitList.vue'
import GitCommitMeta from './GitCommitMeta.vue'
import GitDiffView from './GitDiffView.vue'
import GitBreadcrumb from './GitBreadcrumb.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { store } from '@/stores/app.ts'
import { consumePendingCommitNav } from '@/composables/useCommitNavigation.ts'
import { useFeatureBackHandler, PRIORITY_OVERLAY } from '@/composables/useEdgeSwipeBack'
import { useGitHistoryView } from '@/composables/useGitHistoryView'
import { revealInFileManager } from '@/composables/useFilePathAnnotation.ts'
import { gitFetch } from '@/utils/gitApi'
const { t } = useI18n()

const props = defineProps({
  open: Boolean,
  mode: {
    type: String,
    default: 'project', // 'project' | 'file'
  },
  file: Object, // { path, name } — used when mode === 'file'
})

const emit = defineEmits(['close', 'open-file'])

const bottomSheetRef = ref(null)

function onOpenFile(path) {
  emit('open-file', path)
  bottomSheetRef.value?.close()
}

/**
 * Reveal the file in the file manager. The sheet lives inside the file view, so
 * `source: 'file'` makes the coordinator suspend this file visit as a directory
 * excursion — Back then restores the file the user was viewing instead of
 * walking up the directory tree.
 *
 * The host close is emitted synchronously, before the reveal. The reveal closes
 * the file overlay to make room for the manager, which unmounts this sheet — so
 * a deferred close (the sheet's own 250ms animation timer) is dropped before it
 * fires and `open` stays true, making the sheet pop back open over the restored
 * file when the user presses Back. Closing first makes `open` false while the
 * component is still mounted, whatever the reveal goes on to do.
 */
async function onRevealFile(path) {
  emit('close')
  await revealInFileManager(path, 'file')
}

// ─── Shared git-history logic ───────────────────────────────────────────────
// State, loading and drill-down navigation are shared with GitHistoryContent —
// see useGitHistoryView. This host contributes only the open trigger, the
// identity reset, the BottomSheet chrome and its back handler.

// Track previous identity to detect actual changes
const lastProjectRoot = ref(null)
const lastFilePath = ref(null)

// The file whose history is on screen. Differs from props.file after the user
// switches files via the browse view — the host keeps showing the original file
// underneath, but the drawer must load the newly picked file's history.
const activeFilePath = ref(props.file?.path || '')

// Browse state: project-wide file tree for picking another file to inspect.
const browseFiles = ref([])
const browseLoading = ref(false)
const browseError = ref('')

async function openBrowse() {
  activeFilePath.value = activeFilePath.value || props.file?.path || ''
  currentView.value = 'browse'
  browseLoading.value = true
  browseError.value = ''
  browseFiles.value = []
  try {
    const resp = await gitFetch('/api/file/list-tree?path=' + encodeURIComponent(''))
    if (!resp.ok) throw new Error('list-tree failed')
    const data = await resp.json()
    browseFiles.value = Array.isArray(data.files) ? data.files : []
  } catch {
    browseError.value = t('git.history.loadError')
  } finally {
    browseLoading.value = false
  }
}

function closeBrowse() {
  currentView.value = 'commits'
}

async function onBrowseSelect(path) {
  if (!path) return
  if (path === activeFilePath.value) {
    currentView.value = 'commits'
    return
  }
  activeFilePath.value = path
  await loadFileHistory(path)
  currentView.value = 'commits'
}

const {
  loading, error, commits, hasMore, searchLoading, loadingMore, loadMoreError, isGit, untracked,
  currentView, selectedSHA, filesLoading, filesRefreshing, mergeGroups,
  selectedFilePath, diffState,
  commitListRef,
  selectedCommit, isWorkingTree, mode, stagedFiles, unstagedFiles,
  hasStaged, hasUnstaged, totalFileCount, workingTreeFileCount,
  fileTypeLabel, badgeClass, resetListState,
  loadFileHistory, loadMoreCommits, retryLoadMore, onSearch, onRefresh, onFilesRefresh,
  reloadPreservingDrillDown,
  onCommitSelect, drillBack, drillToFile, navigateToCommit,
} = useGitHistoryView({
  t,
  mode: () => props.mode,
  filePath: () => activeFilePath.value || props.file?.path,
})

function resetState() {
  resetListState()
  lastProjectRoot.value = null
  lastFilePath.value = null
}

function handleClose() {
  emit('close')
}

// Register back handler for drill-down navigation inside the drawer.
// Priority: PRIORITY_OVERLAY + 1 so it wins over BottomSheet's own close handler,
// allowing us to pop one view level before the sheet closes on the final back.
useFeatureBackHandler(
    'git-history-drawer',
    () => props.open && currentView.value !== 'commits',
    () => {
        // Browse is a transient picker, not a drill-down level: leaving it must
        // only flip the view back (same as closeBrowse), not run drillBack(),
        // which clears the diff/selection state and fires the commit-nav hook.
        if (currentView.value === 'browse') {
            closeBrowse()
            return
        }
        if (currentView.value === 'diff' && props.mode === 'project') {
            drillBack('files')
        } else {
            drillBack('commits')
        }
    },
    PRIORITY_OVERLAY + 1,
)

watch(() => props.open, async (val) => {
  if (!val) {
    // Stop observing but keep state so reopening resumes where we left off
    commitListRef.value?.unobserveList()
    return
  }

  // Check if identity changed (different project or file)
  const currentProject = store.state.projectRoot
  const currentFile = props.file?.path
  const identityChanged =
    (lastProjectRoot.value !== currentProject) ||
    (props.mode === 'file' && lastFilePath.value !== currentFile)

  if (identityChanged) {
    resetState()
    lastProjectRoot.value = currentProject
    lastFilePath.value = currentFile
    // `activeFilePath` tracks the file whose history is shown, which may have
    // been changed via the browse picker. When the host switches to a different
    // file, it must follow the new prop — otherwise filePath() keeps returning
    // the previously browsed path and we show the WRONG file's history here.
    activeFilePath.value = currentFile || ''
  }

  // Check for pending commit navigation (from chat hash links / commit card)
  const pending = consumePendingCommitNav()
  if (pending) {
    await navigateToCommit(pending.sha, pending.filePath)
    setTimeout(() => commitListRef.value?.observeList(), 100)
    return
  }

  // Refresh on every open, not only when empty: the workspace/file may have
  // changed while the drawer was closed, and re-opening is the user's signal
  // that they want the current state. The existing list stays visible during
  // the background refresh (shouldShowFullLoading keeps the spinner off), and
  // reloadPreservingDrillDown restores the drill-down the reload clears — so
  // re-opening while drilled into the working-tree list no longer renders blank.
  await reloadPreservingDrillDown()

  // Start observing after content loads
  setTimeout(() => commitListRef.value?.observeList(), 100)
})
</script>

<style scoped>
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
   because GitCommitList, GitHistoryContent and this component all render them.
   The header there is transparent, so this sheet's own panel material shows
   through it instead of a second, contrasting bar under the sheet header. */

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

/* ─── File-browse view ─────────────────────────────────────────────────── */

.browse-back {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  background: transparent;
  color: var(--text-primary, #212529);
  cursor: pointer;
  border-radius: var(--radius-sm);
}
@media (hover: hover) {
  .browse-back:hover { background: var(--bg-secondary, #f8f9fa); }
}
.browse-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #212529);
}
</style>
