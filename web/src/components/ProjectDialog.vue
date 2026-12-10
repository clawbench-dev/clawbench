<template>
  <ModalDialog :open="open" :title="t(titleKey)" :z-index="2500" full-height @close="$emit('close')">
    <template #header>
      <Folder :size="16" class="modal-header-icon" />
      <span class="modal-title">{{ t(titleKey) }}</span>
    </template>
    <!-- Browse nav -->
    <div class="dialog-nav">
      <div class="dialog-toolbar-row">
        <button v-if="!isRootLevel" class="toolbar-btn" @click="doNewFolder" :title="t('projectDialog.newFolder')">
          <FolderPlus :size="16" />
        </button>
        <button class="toolbar-btn" @click="showHidden = !showHidden" :title="showHidden ? t('projectDialog.hideHiddenFiles') : t('projectDialog.showHiddenFiles')">
          <EyeOff v-if="!showHidden" :size="16" />
          <Eye v-else :size="16" />
        </button>
        <RefreshButton icon="RotateCw" :size="16" class="toolbar-btn" :loading="refreshing" :disabled="refreshing" :title="t('nav.refresh')" @click="doRefresh" />
        <SearchInput v-model="searchQuery" :placeholder="t('projectDialog.search')" />
      </div>
      <!-- The breadcrumb row owns the location, so "go to a path" belongs beside
           it rather than among the actions above: same placement and same icon as
           the file manager's button (see FileManagerContent.vue). -->
      <div class="dialog-nav-row">
        <!-- No project concept here: the picker browses the whole filesystem, so
             "" already means the filesystem top level. Home must not be
             repurposed as "project root", nor a filesystem-root crumb added. -->
        <DirBreadcrumb :path="browsePath === '/' ? '' : browsePath" :project-scoped="false" @navigate="onBreadcrumbNavigate" />
        <button class="dir-jump-btn jump-btn" @click="jumpOpen = true" :title="t('jump.button')">
          <CornerUpRight :size="14" />
        </button>
      </div>
    </div>

    <!-- Content -->
    <div class="dialog-content" ref="contentRef">
      <PanelSkeleton v-if="loading" variant="list" :rows="8" :meta="true" :label="t('common.loading')" />
      <div v-else-if="displayItems.length === 0" class="dialog-empty">{{ searchQuery ? t('projectDialog.noMatchDirs') : t('projectDialog.emptyDir') }}</div>
      <div
        v-else
        v-for="item in displayItems"
        :key="item.path"
        class="dialog-item"
        :class="{ selected: selectedPath === item.path }"
        :data-path="item.path"
        @click="enterDir(item)"
      >
        <FileIcon :path="item.name" :is-dir="true" :size="28" class="item-icon" />
        <span class="item-name">{{ item.name }}</span>
        <template v-if="!isRootLevel">
          <button class="item-action-btn" @click.stop="doRename(item)" :title="t('common.rename')">
            <Pencil :size="14" />
          </button>
          <button class="item-action-btn danger" @click.stop="doDelete(item)" :title="t('common.delete')">
            <Trash2 :size="14" />
          </button>
        </template>
      </div>
    </div>

    <JumpDirDialog :open="jumpOpen" :placeholder="t('jump.placeholderBrowse')" @close="jumpOpen = false" @confirm="handleJumpConfirm" />

    <template #footer>
      <button class="fbtn" @click="$emit('close')">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn-primary" @click="confirm">
        <span>{{ t('common.confirm') }}</span>
      </button>
    </template>
  </ModalDialog>
</template>

<script setup>
import { Folder, FolderPlus, Eye, EyeOff, Pencil, Trash2, CornerUpRight } from 'lucide-vue-next'
import { ref, computed, watch, inject, nextTick, onBeforeUnmount } from 'vue'
import { useI18n } from 'vue-i18n'
import ModalDialog from './common/ModalDialog.vue'
import PanelSkeleton from './common/PanelSkeleton.vue'
import SearchInput from './common/SearchInput.vue'
import RefreshButton from './common/RefreshButton.vue'
import DirBreadcrumb from './file/DirBreadcrumb.vue'
import FileIcon from './common/FileIcon.vue'
import JumpDirDialog from './file/JumpDirDialog.vue'
import { useDialog } from '@/composables/useDialog.ts'
import { store } from '@/stores/app.ts'
import { isWindowsAbsolutePath, isUNCPath } from '@/utils/path'

const { t } = useI18n()
const dialog = useDialog()

const props = defineProps({
  open: Boolean,
  /**
   * 'switch' (default) picks a directory and opens it as the current project.
   * 'pick' only emits the chosen directory, for callers that repoint an
   * existing project (settings → project detail → change path).
   */
  mode: { type: String, default: 'switch' },
  /** Directory to browse from when the dialog opens (defaults to home/root). */
  initialPath: { type: String, default: '' },
  /** i18n key for the dialog title. */
  titleKey: { type: String, default: 'projectDialog.title' },
})
const emit = defineEmits(['close', 'pick'])
const toast = inject('toast', null)
const hotSwitchProject = inject('hotSwitchProject', null)

const jumpOpen = ref(false)
async function handleJumpConfirm(path) {
  jumpOpen.value = false
  browseNavigate(path)
}

const loading = ref(false)
const selectedPath = ref('')
const searchQuery = ref('')
const showHidden = ref(false)

// Refresh-button spin feedback with a 600ms minimum-visible window
const refreshing = ref(false)
let refreshTimer = null
async function doRefresh() {
  if (refreshing.value) return
  refreshing.value = true
  clearTimeout(refreshTimer)
  try {
    await loadBrowse()
  } finally {
    refreshTimer = setTimeout(() => { refreshing.value = false }, 600)
  }
}

// Browse state
// Default to homeDir on non-Windows; on Windows (multi-root) stay at root level
const isWindows = computed(() => store.state.rootPaths.length > 1)
const browsePath = ref(isWindows.value ? '/' : (store.state.homeDir || '/'))
const browseItems = ref([])
const currentBrowseAbs = ref('')
const contentRef = ref(null)

// Detect the separator used by the current base path (backslash on Windows, forward slash on Unix)
function pathSep(base) {
    return base && base.includes('\\') ? '\\' : '/'
}

// Join a base path and a name using the same separator as the base
function pathJoin(base, name) {
    if (!base) return name
    const sep = pathSep(base)
    return base.replace(/[/\\]$/, '') + sep + name
}

// Reload data when dialog opens
watch(() => props.open, (isOpen) => {
    if (isOpen) {
        searchQuery.value = ''
        selectedPath.value = ''
        // Callers repointing an existing project pass the directory it came
        // from, so the user does not have to navigate from home again.
        browsePath.value = props.initialPath ||
            (isWindows.value ? '/' : (store.state.homeDir || '/'))
        loadBrowse()
    }
})

function onBreadcrumbNavigate(path) {
  if (!path) {
    // Navigate to root
    browseNavigate('')
  } else if (isUNCPath(path)) {
    // UNC path from breadcrumb — passed through unchanged. The backend accepts
    // either separator (filepath.IsAbs handles both), and the breadcrumb keeps
    // whichever form the listing used, so rewriting it would be lossy.
    browseNavigate(path)
  } else if (isWindowsAbsolutePath(path)) {
    // Windows path from breadcrumb — normalize forward slashes to backslashes
    browseNavigate(path.replace(/\//g, '\\'))
  } else {
    // Unix: reconstruct absolute path by prepending "/" (guard against double slash)
    browseNavigate(path.startsWith('/') ? path : '/' + path)
  }
}

// Whether we're at the root/drive-list level (no parent directory above).
// On Windows this is the drive letter listing; on Unix this is "/".
const isRootLevel = computed(() => !currentBrowseAbs.value)

const displayItems = computed(() => {
    const q = searchQuery.value.trim().toLowerCase()
    let dirs = browseItems.value.filter(d => !q || d.name.toLowerCase().includes(q))
    if (!showHidden.value) dirs = dirs.filter(d => !d.name.startsWith('.'))
    return dirs.map(d => {
        const name = d.name
        // Build absolute path for the directory entry using correct separator
        const absBase = currentBrowseAbs.value || ''
        const path = absBase ? pathJoin(absBase, name) : name
        return { name, path }
    })
})

function enterDir(item) {
    browseNavigate(item.path)
}

function browseNavigate(path) {
    browsePath.value = path
    selectedPath.value = path
    loadBrowse()
}

async function loadBrowse() {
    loading.value = true
    searchQuery.value = ''
    try {
        const rawPath = browsePath.value
        const apiPath = (!rawPath || rawPath === '/') ? '' : rawPath
        const resp = await fetch('/api/projects?path=' + encodeURIComponent(apiPath))
        const data = await resp.json()
        // data.path is "" at the Windows drive-list level, or an absolute path otherwise.
        // Preserve "" as-is so displayItems knows we're at root level (no pathJoin).
        currentBrowseAbs.value = data.path ?? ''
        browsePath.value = currentBrowseAbs.value || '/'
        browseItems.value = (data.items || []).filter(i => i.type === 'dir')
    } catch {
        browseItems.value = []
        if (toast) toast.show(t('projectDialog.loadFailed'), { icon: 'warning', type: 'error', duration: 5000 })
    } finally {
        loading.value = false
    }
}

/**
 * Select `path` and scroll its row into view.
 *
 * Called right after a create-folder reload: the new directory lands wherever
 * the listing puts it (alphabetical, so usually far from where the user is
 * looking), and without this it is selected-but-invisible. The row only exists
 * once the refreshed listing has rendered, hence the post-flush wait.
 */
async function selectAndReveal(path) {
    selectedPath.value = path
    await nextTick()
    const row = contentRef.value
        ? [...contentRef.value.querySelectorAll('.dialog-item')].find(el => el.dataset.path === path)
        : null
    // jsdom (tests) may not implement scrollIntoView — guard it
    if (row && typeof row.scrollIntoView === 'function') {
        row.scrollIntoView({ block: 'center', behavior: 'smooth' })
    }
}

async function doNewFolder() {
    const name = await dialog.prompt(t('projectDialog.promptFolderName'), { singleLine: true })
    if (!name || !name.trim()) return
    const dir = browsePath.value
    try {
        const resp = await fetch('/api/projects', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: dir, name: name.trim() })
        })
        if (resp.ok) {
            // A dot-prefixed directory is filtered out while hidden files are
            // hidden, so revealing it would silently do nothing.
            if (name.trim().startsWith('.')) showHidden.value = true
            await loadBrowse()
            // Build the path the same way displayItems does (from the listing's
            // own base), so separators match the rendered rows on Windows too.
            await selectAndReveal(pathJoin(currentBrowseAbs.value, name.trim()))
        }
        else await dialog.alert(t('projectDialog.createFailed'))
    } catch { await dialog.alert(t('projectDialog.createFailed')) }
}

async function doRename(item) {
    const newName = await dialog.prompt(t('projectDialog.promptNewName'), { value: item.name, singleLine: true })
    if (!newName || newName === item.name) return
    try {
        const resp = await fetch('/api/file/rename', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: pathJoin(currentBrowseAbs.value, item.name), name: newName })
        })
        if (resp.ok) await loadBrowse()
        else {
            const err = await resp.json()
            await dialog.alert(t('projectDialog.renameFailedDetail', { error: err.error || '' }))
        }
    } catch { await dialog.alert(t('projectDialog.renameFailed')) }
}

async function doDelete(item) {
    if (!await dialog.confirm(t('projectDialog.confirmDelete', { name: item.name }), { dangerous: true })) return
    try {
        const resp = await fetch('/api/file/delete', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ path: pathJoin(currentBrowseAbs.value, item.name) })
        })
        if (resp.ok) {
            selectedPath.value = ''
            await loadBrowse()
        } else {
            const err = await resp.json()
            await dialog.alert(t('projectDialog.deleteFailedDetail', { error: err.error || '' }))
        }
    } catch { await dialog.alert(t('projectDialog.deleteFailed')) }
}

async function confirm() {
    let path = selectedPath.value
    if (!path && currentBrowseAbs.value) {
        path = currentBrowseAbs.value
    }
    if (!path) return
    if (props.mode === 'pick') {
        emit('pick', path)
        emit('close')
        return
    }
    try {
        if (hotSwitchProject) {
            emit('close')
            await hotSwitchProject(path)
        } else {
            // Fallback: legacy full reload
            const resp = await fetch('/api/project', {
                method: 'POST',
                headers: { 'Content-Type': 'application/json' },
                body: JSON.stringify({ path })
            })
            if (resp.ok) {
                window.location.reload()
            } else {
                const text = await resp.text()
                let msg = text
                try { msg = JSON.parse(text).error || msg } catch {}
                await dialog.alert(t('projectDialog.setProjectFailedDetail', { error: msg }))
            }
        }
    } catch (err) {
        await dialog.alert(t('projectDialog.setProjectFailedDetail', { error: err.message }))
    }
}

onBeforeUnmount(() => {
    if (refreshTimer) { clearTimeout(refreshTimer); refreshTimer = null }
})
</script>

<style scoped>
/* Browse nav */
.dialog-nav {
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  background: var(--bg-tertiary, #f5f5f5);
}

.dialog-toolbar-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: calc(3 * var(--dp)) var(--space-5) calc(3 * var(--dp));
}

.dialog-toolbar-row :deep(.search-pill) {
    margin-left: auto;
    min-width: calc(80 * var(--dp));
    max-width: calc(200 * var(--dp));
}

.dialog-nav :deep(.dir-breadcrumb) {
  flex: 1;
  min-width: 0;
  padding: 0 0 calc(3 * var(--dp)) var(--space-5);
}

/* The row beneath the toolbar: breadcrumb on the left, "go to a path" pinned to
   the right edge. `margin-left: auto` keeps it off the breadcrumb's horizontal
   scroll — the crumb list only scrolls itself, the button stays put. */
.dialog-nav-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding-right: var(--space-5);
  min-width: 0;
}

.dir-jump-btn {
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  width: var(--toolbar-btn-size, calc(26 * var(--dp)));
  height: var(--toolbar-btn-size, calc(26 * var(--dp)));
  margin-left: auto;
  padding: 0;
  border: none;
  border-radius: var(--radius-sm, 6px);
  background: transparent;
  color: var(--text-secondary, #666);
  cursor: pointer;
}

.dir-jump-btn:hover {
  background: var(--bg-secondary, #eee);
  color: var(--text-primary);
}

/* Toolbar buttons */
.toolbar-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(26 * var(--dp));
  height: calc(26 * var(--dp));
  padding: 0;
  border: none;
  border-radius: 50%;
  background: var(--bg-tertiary, #f0f0f0);
  color: var(--text-secondary, #666);
  cursor: pointer;
  transition: all var(--duration-base);
  flex-shrink: 0;
}
.toolbar-btn svg {
  width: calc(16 * var(--dp));
  height: calc(16 * var(--dp));
  flex-shrink: 0;
}
@media (hover: hover) {
  .toolbar-btn:hover {
    background: var(--bg-secondary, #e0e0e0);
    color: var(--accent-color, #0066cc);
  }
}
.toolbar-btn:disabled { opacity: var(--opacity-disabled); cursor: not-allowed; }

/* Content */
.dialog-content {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-2) 0;
  min-height: calc(200 * var(--dp));
}

.dialog-item {
  display: flex;
  align-items: center;
  padding: var(--space-3) var(--space-4);
  min-height: calc(44 * var(--dp));
  cursor: pointer;
  gap: var(--space-4);
  transition: background var(--duration-fast);
}
.dialog-item + .dialog-item {
  border-top: 1px solid var(--border-color, #e5e5e5);
}
@media (hover: hover) {
  .dialog-item:hover { background: var(--bg-tertiary, #f0f0f0); }
}
.dialog-item.selected { background: var(--accent-color, #0066cc); color: #fff; }
.dialog-item.selected .item-name { color: #fff; }

.item-icon { flex-shrink: 0; width: 28px; height: 28px; }
.item-name { flex: 1; font-size: var(--font-size-md); font-weight: var(--font-weight-medium); color: var(--text-primary, #1a1a1a); white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }

/* Item action buttons */
.item-action-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  padding: 0;
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  flex-shrink: 0;
  transition: background var(--duration-base), color var(--duration-base);
}
@media (hover: hover) {
  .item-action-btn:hover {
    background: var(--bg-tertiary, #f0f0f0);
    color: var(--text-primary, #1a1a1a);
  }
  .item-action-btn.danger:hover {
    color: #dc2626;
  }
}
.dialog-item.selected .item-action-btn {
  color: rgba(255,255,255,0.7);
}
@media (hover: hover) {
  .dialog-item.selected .item-action-btn:hover {
    background: rgba(255,255,255,0.15);
    color: #fff;
  }
}

.dialog-empty {
  text-align: center;
  padding: calc(40 * var(--dp)) var(--space-8);
  color: var(--text-muted, #999);
  font-size: var(--font-size-lg);
}
</style>
