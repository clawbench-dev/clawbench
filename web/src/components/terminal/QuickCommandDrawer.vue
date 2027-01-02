<template>
  <BottomSheet :open="open" auto :title="t('terminal.quickCommands')" @close="$emit('close')">
    <template #header>
      <ZapIcon :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('terminal.quickCommands') }}</span>
      <span class="bs-header-actions">
        <template v-if="activeTab === 'saved'">
          <button class="icon-btn icon-btn--primary" @click.stop="addNewCommand" :title="t('terminal.addCommand')">
            <PlusIcon :size="16" />
          </button>
          <button ref="moreBtnRef" class="icon-btn icon-btn--primary" @click.stop="showMoreMenu = !showMoreMenu" :title="t('terminal.moreActions')">
            <MoreVerticalIcon :size="16" />
          </button>
        </template>
        <button
          v-else
          class="icon-btn icon-btn--primary"
          :class="{ 'icon-btn--danger': clearArmed }"
          @click.stop="handleClearHistory"
          :title="t('terminal.historyClear')"
        >
          <Trash2Icon :size="16" />
        </button>
      </span>
    </template>

    <PopupMenu
      v-model:show="showMoreMenu"
      :target-element="moreBtnRef"
      anchor="right"
      :max-width="180"
      :menu-items-count="2"
    >
      <button class="menu-item" @click="exportJson">
        <DownloadIcon :size="14" /> {{ t('terminal.exportJson') }}
      </button>
      <button class="menu-item" @click="importJson">
        <UploadIcon :size="14" /> {{ t('terminal.importJson') }}
      </button>
    </PopupMenu>

    <div class="item-list-shell__content">
      <!-- Two lists in one drawer: saved commands are hand-picked, history is
           collected automatically. Splitting them into two drawers would make
           the user remember which one holds a given command. -->
      <div class="qc-tabs">
        <SegmentedTabs
          :model-value="activeTab"
          :options="[
            { value: 'saved', label: t('terminal.commandsSaved') },
            { value: 'recent', label: t('terminal.commandsRecent') },
          ]"
          @update:model-value="(v: string) => (activeTab = v as 'saved' | 'recent')"
        />
      </div>

      <template v-if="activeTab === 'saved'">
        <div v-if="commands.length > 0" class="qc-scope-filter">
          <FilterSelect
            data-role="quick-command-filter-scope"
            :model-value="scopeFilter"
            :options="scopeOptions"
            :caption="t('common.scopeFilterLabel')"
            :all-label="t('terminal.filterAll')"
            all-value=""
            @update:model-value="(v) => (scopeFilter = String(v) as '' | 'project' | 'global')"
          />
        </div>
        <ItemListShell v-if="filteredCommands.length > 0" :items="filteredCommands" @update:items="onItemsReorder" @end="onDragEnd">
            <div v-for="cmd in filteredCommands" :key="cmd.id" class="item-list-shell__item">
              <div class="item-list-shell__row" :class="{ 'qc-hidden': cmd.hidden }">
                <span class="drag-handle">≡</span>
                <span class="item-list-shell__label">
                  <ZapIcon v-if="cmd.auto_execute" :size="12" class="qc-badge-auto" />
                  <EyeOffIcon v-if="cmd.hidden" :size="12" class="qc-badge-dim" />
                  {{ cmd.label }}
                </span>
                <span class="item-list-shell__cmd" :title="cmd.command">{{ cmd.command }}</span>
                <button class="icon-btn" @click="editCommand(cmd)" :title="t('terminal.editCommand')">
                  <PencilIcon :size="14" />
                </button>
                <button class="icon-btn icon-btn--danger" @click="toggleDeleteConfirm(cmd.id)" :title="t('terminal.deleteCommand')">
                  <Trash2Icon :size="14" />
                </button>
              </div>
              <!-- Inline delete confirmation -->
              <div v-if="deleteConfirmId === cmd.id" class="item-list-shell__delete-confirm">
                <span>{{ t('terminal.deleteConfirm') }}</span>
                <button class="item-list-shell__confirm-btn delete" @click="doDelete(cmd.id)">{{ t('common.confirm') }}</button>
                <button class="item-list-shell__confirm-btn cancel" @click="deleteConfirmId = null">{{ t('common.cancel') }}</button>
              </div>
            </div>
        </ItemListShell>
        <div v-else-if="commands.length > 0" class="item-list-shell__empty">
          <ZapIcon class="qc-empty-icon empty-state__icon" />
          <span>{{ t('terminal.filterEmptyScope') }}</span>
        </div>
        <div v-else class="item-list-shell__empty">
          <ZapIcon class="qc-empty-icon empty-state__icon" />
          <span>{{ t('terminal.quickCommandsEmpty') }}</span>
        </div>
      </template>

      <template v-else>
        <div v-if="!historyEnabled" class="item-list-shell__empty">
          <HistoryIcon class="qc-empty-icon empty-state__icon" />
          <span>{{ t('terminal.historyDisabled') }}</span>
          <span class="item-list-shell__empty-hint">{{ t('terminal.historyDisabledHint') }}</span>
        </div>
        <div v-else-if="historyLoading && history.length === 0" class="item-list-shell__empty">
          <LoadingIndicator size="sm" />
        </div>
        <div v-else-if="history.length > 0" class="item-list-shell__list">
          <div v-for="cmd in history" :key="cmd.id" class="item-list-shell__item">
            <div class="item-list-shell__row qc-history-row" @click="insertCommand(cmd.command)">
              <span class="qc-cmd qc-cmd-lead" :title="cmd.command">{{ cmd.command }}</span>
              <span v-if="cmd.use_count > 1" class="qc-count" :title="t('terminal.historyUseCount', { n: cmd.use_count })">
                {{ cmd.use_count }}
              </span>
              <button
                v-if="!isPinned(cmd.command)"
                class="icon-btn"
                @click.stop="pinCommand(cmd.command)"
                :title="t('terminal.historyPin')"
              >
                <PinIcon :size="14" />
              </button>
              <span v-else class="qc-pinned">{{ t('terminal.historyPinned') }}</span>
              <button class="icon-btn icon-btn--danger" @click.stop="removeHistory(cmd.id)" :title="t('terminal.historyDelete')">
                <Trash2Icon :size="14" />
              </button>
            </div>
          </div>
        </div>
        <div v-else class="item-list-shell__empty">
          <HistoryIcon class="qc-empty-icon empty-state__icon" />
          <span>{{ t('terminal.historyEmpty') }}</span>
          <span class="item-list-shell__empty-hint">{{ t('terminal.historyEmptyHint') }}</span>
        </div>
      </template>
    </div>

    <!-- Edit modal (separate, not drill-down) -->
    <QuickCommandEditModal
      :open="editOpen"
      :editing-command="editingCommand"
      @close="editOpen = false"
      @saved="onCommandSaved"
    />
  </BottomSheet>
</template>

<script setup lang="ts">
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import ItemListShell from '@/components/common/ItemListShell.vue'
import QuickCommandEditModal from './QuickCommandEditModal.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import {
  Zap as ZapIcon,
  Pencil as PencilIcon,
  Trash2 as Trash2Icon,
  Plus as PlusIcon,
  EyeOff as EyeOffIcon,
  Pin as PinIcon,
  History as HistoryIcon,
  MoreVertical as MoreVerticalIcon,
  Download as DownloadIcon,
  Upload as UploadIcon,
} from 'lucide-vue-next'
import { useQuickCommands, type QuickCommand } from '@/composables/useQuickCommands'
import { useCommandHistory } from '@/composables/useCommandHistory'
import { localConfig } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'
import { createJsonImporter, buildExportPayload, downloadJson } from '@/composables/useQuickSendIO'

const props = defineProps({
  open: Boolean,
})

const emit = defineEmits<{
  (e: 'close'): void
  /** Put a remembered command on the terminal's input line (not executed). */
  (e: 'insert', command: string): void
}>()

const { t } = useI18n()
const toast = useToast()
const { commands, addCommand, reorderCommands, deleteCommand } = useQuickCommands()
const {
  items: history,
  loading: historyLoading,
  refresh: refreshHistory,
  remove: removeHistoryEntry,
  clear: clearHistory,
} = useCommandHistory()

const activeTab = ref<'saved' | 'recent'>('saved')
// Reading the setting here (rather than gating capture alone) is what makes the
// switch honest: with recording off, the panel must not quietly import the
// shell's history files behind the user's back either.
const historyEnabled = computed(() => localConfig.terminalHistoryEnabled !== false)
const localCommands = ref<QuickCommand[]>([...commands.value])
/** 作用域筛选：'' = 不限，project / global。 */
const scopeFilter = ref<'' | 'project' | 'global'>('')
const scopeOptions = computed(() => [
  { value: 'project', label: t('common.scopeProject') },
  { value: 'global', label: t('common.scopeGlobal') },
])
const filteredCommands = computed(() =>
  scopeFilter.value
    ? localCommands.value.filter((c) => (c.project_only ? 'project' : 'global') === scopeFilter.value)
    : localCommands.value,
)
const deleteConfirmId = ref<number | null>(null)
const editOpen = ref(false)
const editingCommand = ref<QuickCommand | null>(null)
const moreBtnRef = ref<HTMLElement | null>(null)
const showMoreMenu = ref(false)
const clearArmed = ref(false)
let clearArmTimer: ReturnType<typeof setTimeout> | null = null

// Sync local list when commands change
watch(commands, (val) => {
  localCommands.value = [...val]
}, { deep: true })

// Reset state when drawer opens/closes
watch(() => props.open, (isOpen) => {
  if (isOpen) {
    deleteConfirmId.value = null
    clearArmed.value = false
    // Opening the recent tab is the moment history is worth loading: importing
    // from the shell files is a disk read plus a few hundred UPSERTs.
    if (activeTab.value === 'recent' && historyEnabled.value) void refreshHistory()
  } else {
    // The "more actions" menu is a PopupMenu teleported to <body>, so it is not
    // covered by the BottomSheet's own v-show. Left open it would hover over
    // whatever replaced the drawer — including after a tab switch, which closes
    // the drawer via useTabDrawer's effectiveOpen.
    showMoreMenu.value = false
  }
})

watch(activeTab, (tab) => {
  if (tab === 'recent' && historyEnabled.value) void refreshHistory()
})

function editCommand(cmd: QuickCommand) {
  editingCommand.value = cmd
  editOpen.value = true
}

function addNewCommand() {
  editingCommand.value = null
  editOpen.value = true
}

function onCommandSaved() {
  editOpen.value = false
  editingCommand.value = null
}

function toggleDeleteConfirm(id: number) {
  deleteConfirmId.value = deleteConfirmId.value === id ? null : id
}

// ── History ──

function insertCommand(command: string) {
  emit('insert', command)
  emit('close')
}

function isPinned(command: string): boolean {
  return commands.value.some(c => c.command === command)
}

async function pinCommand(command: string) {
  // Label is the command itself, truncated: a one-tap pin must not require
  // typing a name on a phone keyboard, and the command is what the user
  // recognizes in the list.
  const label = command.length > 24 ? `${command.slice(0, 24)}…` : command
  const ok = await addCommand({
    label,
    command,
    hidden: false,
    auto_execute: false,
    project_only: false,
  })
  if (ok) {
    toast.show(t('terminal.historyPinnedToast'), { icon: 'success', type: 'success' })
  } else {
    toast.show(t('terminal.saveFailed'), { icon: 'error', type: 'error' })
  }
}

async function removeHistory(id: number) {
  await removeHistoryEntry(id)
}

/**
 * Clearing history is destructive and irreversible, so the first tap arms the
 * button and the second one clears — the same "tap twice" pattern the delete
 * confirmation uses, without a second dialog.
 */
function handleClearHistory() {
  if (!clearArmed.value) {
    clearArmed.value = true
    clearArmTimer = setTimeout(() => {
      clearArmed.value = false
      clearArmTimer = null
    }, 4000)
    return
  }
  if (clearArmTimer) {
    clearTimeout(clearArmTimer)
    clearArmTimer = null
  }
  clearArmed.value = false
  void doClearHistory()
}

async function doClearHistory() {
  const ok = await clearHistory()
  toast.show(
    ok ? t('terminal.historyCleared') : t('terminal.saveFailed'),
    { icon: ok ? 'success' : 'error', type: ok ? 'success' : 'error' },
  )
}

// ── Export / Import ──
// Import resets all optional flags to defaults (hidden=false, auto_execute=false,
// project_only=false → global) per design decision.
const importer = createJsonImporter({
  kind: 'terminal_quick_command',
  existingLabels: () => new Set(commands.value.map(c => c.label)),
  addItem: (item) => addCommand({ ...item, hidden: false, auto_execute: false, project_only: false }),
  onError: (reason) => {
    const key = reason === 'parseError'
      ? 'terminal.importParseError'
      : reason === 'kindMismatch'
        ? 'terminal.importKindMismatch'
        : 'terminal.importInvalidFile'
    toast.show(t(key), { type: 'warning' })
  },
  onSummary: ({ imported, skipped }) => {
    toast.show(t('terminal.importSuccess', { imported, skipped }), { icon: 'success', type: 'success' })
  },
})

function exportJson() {
  showMoreMenu.value = false
  downloadJson(buildExportPayload('terminal_quick_command', commands.value), 'terminal_quick_command.json')
}

function importJson() {
  showMoreMenu.value = false
  importer.trigger()
}

async function doDelete(id: number) {
  deleteConfirmId.value = null
  const ok = await deleteCommand(id)
  if (ok) {
    toast.show(t('terminal.commandDeleted'), { icon: 'success', type: 'success' })
  }
}

// 拖拽排序只在「不筛作用域」时生效：筛出来的只是子集，拿它整体重排会把没显示的条目位置弄乱。
function onItemsReorder(items: unknown) {
  if (scopeFilter.value) return
  localCommands.value = items as QuickCommand[]
}

async function onDragEnd() {
  if (scopeFilter.value) return
  const ids = localCommands.value.map(c => c.id)
  const ok = await reorderCommands(ids)
  if (!ok) {
    toast.show(t('terminal.reorderFailed'), { icon: 'error', type: 'error' })
    localCommands.value = [...commands.value] // Reset from source of truth
  }
}
</script>

<style>
.qc-tabs {
  flex-shrink: 0;
  padding: var(--space-3) var(--space-5) 0;
}

.item-list-shell__row.qc-hidden {
  opacity: var(--opacity-muted);
}

/* History rows are tappable as a whole (insert the command), so they get the
   pointer affordance the saved rows deliberately do not have. */
.qc-history-row {
  cursor: pointer;
}

.qc-cmd-lead {
  order: -1;
  flex: 1;
  min-width: 0;
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.qc-count {
  flex-shrink: 0;
  min-width: calc(18 * var(--dp));
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  background: var(--bg-tertiary, #f0f0f0);
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  text-align: center;
}

.qc-pinned {
  flex-shrink: 0;
  color: var(--text-muted, #999);
  font-size: var(--font-size-xs);
  white-space: nowrap;
}

.qc-badge-auto {
  color: var(--accent-color, #0066cc);
  flex-shrink: 0;
}

.qc-badge-dim {
  color: var(--text-muted, #999);
  flex-shrink: 0;
}

.qc-empty-icon {
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  opacity: var(--opacity-muted);
}

</style>
