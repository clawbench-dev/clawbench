<template>
  <BottomSheet :open="open" auto :title="t('chat.quickSend.title')" @close="$emit('close')">
    <template #header>
      <SendIcon :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ t('chat.quickSend.title') }}</span>
      <span class="bs-header-actions">
        <button class="icon-btn icon-btn--primary" @click.stop="clustersDrawerRef?.open()" :title="t('chat.messageClusters.title')">
          <SparklesIcon :size="16" />
        </button>
        <button class="icon-btn icon-btn--primary" @click.stop="addNewItem" :title="t('chat.quickSend.addItem')">
          <PlusIcon :size="16" />
        </button>
        <button ref="moreBtnRef" class="icon-btn icon-btn--primary" @click.stop="showMoreMenu = !showMoreMenu" :title="t('chat.quickSend.moreActions')">
          <MoreVerticalIcon :size="16" />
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
        <DownloadIcon :size="14" /> {{ t('chat.quickSend.exportJson') }}
      </button>
      <button class="menu-item" @click="importJson">
        <UploadIcon :size="14" /> {{ t('chat.quickSend.importJson') }}
      </button>
    </PopupMenu>

    <div v-if="items.length > 0" class="qs-scope-filter">
      <FilterSelect
        data-role="quick-send-filter-scope"
        :model-value="scopeFilter"
        :options="scopeOptions"
        :caption="t('common.scopeFilterLabel')"
        :all-label="t('chat.quickSend.filterAll')"
        all-value=""
        @update:model-value="(v) => (scopeFilter = String(v) as '' | 'project' | 'global')"
      />
    </div>
    <ItemListShell v-if="filteredItems.length > 0" :items="filteredItems" @update:items="onItemsReorder" @end="onDragEnd">
            <div v-for="item in filteredItems" :key="item.id" class="item-list-shell__item">
              <div class="item-list-shell__row">
                <span class="drag-handle">≡</span>
                <span class="item-list-shell__label">{{ item.label }}</span>
                <span class="item-list-shell__cmd" :title="item.command">{{ item.command }}</span>
                <button class="icon-btn" @click="editItem(item)" :title="t('chat.quickSend.editItem')">
                  <PencilIcon :size="14" />
                </button>
                <button class="icon-btn icon-btn--danger" @click="toggleDeleteConfirm(item.id)" :title="t('chat.quickSend.deleteItem')">
                  <Trash2Icon :size="14" />
                </button>
              </div>
              <!-- Inline delete confirmation -->
              <div v-if="deleteConfirmId === item.id" class="item-list-shell__delete-confirm">
                <span>{{ t('chat.quickSend.deleteConfirm') }}</span>
                <button class="item-list-shell__confirm-btn delete" @click="doDelete(item.id)">{{ t('common.confirm') }}</button>
                <button class="item-list-shell__confirm-btn cancel" @click="deleteConfirmId = null">{{ t('common.cancel') }}</button>
              </div>
            </div>
    </ItemListShell>
    <div v-else-if="items.length > 0" class="item-list-shell__empty">
      <SendIcon class="qs-empty-icon empty-state__icon" />
      <span>{{ t('chat.quickSend.filterEmptyScope') }}</span>
    </div>
    <div v-else class="item-list-shell__empty">
      <SendIcon class="qs-empty-icon empty-state__icon" />
      <span>{{ t('chat.quickSend.emptyHint') }}</span>
    </div>

    <!-- Edit modal (separate, not drill-down) -->
    <QuickSendEditModal
      :open="editOpen"
      :editing-item="editingItem"
      @close="editOpen = false"
      @saved="onItemSaved"
    />

    <!-- Message clusters drawer -->
    <MessageClustersDrawer ref="clustersDrawerRef" />
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import FilterSelect from '@/components/common/FilterSelect.vue'
import ItemListShell from '@/components/common/ItemListShell.vue'
import QuickSendEditModal from './QuickSendEditModal.vue'
import MessageClustersDrawer from './MessageClustersDrawer.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import { Send as SendIcon, PencilIcon, Trash2Icon, PlusIcon, Sparkles as SparklesIcon, MoreVertical as MoreVerticalIcon, Download as DownloadIcon, Upload as UploadIcon } from 'lucide-vue-next'
import { useQuickSend, type QuickSendItem } from '@/composables/useQuickSend'
import { useToast } from '@/composables/useToast'
import { createJsonImporter, buildExportPayload, downloadJson } from '@/composables/useQuickSendIO'

const props = defineProps({
  open: Boolean,
})

defineEmits(['close'])

const { t } = useI18n()
const toast = useToast()
const { items, addItem, reorderItems, deleteItem } = useQuickSend()

const localItems = ref<QuickSendItem[]>([...items.value])
/** 作用域筛选：'' = 不限，project / global。 */
const scopeFilter = ref<'' | 'project' | 'global'>('')
const scopeOptions = computed(() => [
  { value: 'project', label: t('common.scopeProject') },
  { value: 'global', label: t('common.scopeGlobal') },
])
const filteredItems = computed(() =>
  scopeFilter.value
    ? localItems.value.filter((it) => (it.project_only ? 'project' : 'global') === scopeFilter.value)
    : localItems.value,
)
// 筛选时拖拽只改子集顺序，不写回整体重排（会把没显示的条目位置弄乱）。
function onItemsReorder(v: unknown) {
  if (scopeFilter.value) return
  localItems.value = v as QuickSendItem[]
}
const deleteConfirmId = ref<number | null>(null)
const editOpen = ref(false)
const editingItem = ref<QuickSendItem | null>(null)
const clustersDrawerRef = ref<InstanceType<typeof MessageClustersDrawer> | null>(null)
const moreBtnRef = ref<HTMLElement | null>(null)
const showMoreMenu = ref(false)

// Sync local list when items change
watch(items, (val) => {
  localItems.value = [...val]
}, { deep: true })

// Reset state when drawer opens/closes
watch(() => props.open, (isOpen) => {
  if (isOpen) {
    deleteConfirmId.value = null
  } else {
    // The "more actions" menu is a PopupMenu teleported to <body>, so it is not
    // covered by the BottomSheet's own v-show. Left open it would hover over
    // whatever replaced the drawer — including after a tab switch, which closes
    // the drawer via useTabDrawer's effectiveOpen.
    showMoreMenu.value = false
  }
})

function editItem(item: QuickSendItem) {
  editingItem.value = item
  editOpen.value = true
}

function addNewItem() {
  editingItem.value = null
  editOpen.value = true
}

function onItemSaved() {
  editOpen.value = false
  editingItem.value = null
}

function toggleDeleteConfirm(id: number) {
  deleteConfirmId.value = deleteConfirmId.value === id ? null : id
}

// ── Export / Import ──
const importer = createJsonImporter({
  kind: 'chat_quick_send',
  existingLabels: () => new Set(items.value.map(it => it.label)),
  // Import resets project_only to false (global) per design decision.
  addItem: (item) => addItem({ ...item, project_only: false }),
  onError: (reason) => {
    const key = reason === 'parseError'
      ? 'chat.quickSend.importParseError'
      : reason === 'kindMismatch'
        ? 'chat.quickSend.importKindMismatch'
        : 'chat.quickSend.importInvalidFile'
    toast.show(t(key), { type: 'warning' })
  },
  onSummary: ({ imported, skipped }) => {
    toast.show(t('chat.quickSend.importSuccess', { imported, skipped }), { icon: 'success', type: 'success' })
  },
})

function exportJson() {
  showMoreMenu.value = false
  downloadJson(buildExportPayload('chat_quick_send', items.value), 'chat_quick_send.json')
}

function importJson() {
  showMoreMenu.value = false
  importer.trigger()
}

async function doDelete(id: number) {
  deleteConfirmId.value = null
  const ok = await deleteItem(id)
  if (ok) {
    toast.show(t('chat.quickSend.itemDeleted'), { icon: 'success', type: 'success' })
  }
}

async function onDragEnd() {
  if (scopeFilter.value) return
  const ids = localItems.value.map(it => it.id)
  const ok = await reorderItems(ids)
  if (!ok) {
    toast.show(t('chat.quickSend.reorderFailed'), { icon: 'error', type: 'error' })
    localItems.value = [...items.value] // Reset from source of truth
  }
}
</script>

<style>
.qs-empty-icon {
  width: calc(40 * var(--dp));
  height: calc(40 * var(--dp));
  opacity: var(--opacity-muted);
}
</style>
