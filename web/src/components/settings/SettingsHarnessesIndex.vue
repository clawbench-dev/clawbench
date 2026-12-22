<template>
  <div class="settings-harnesses-index">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />

    <!-- 实例列表：一行一个智能体运行框架（这台机器上可运行的一套 AI）。 -->
    <SettingsCard :title="listTitle">
      <VueDraggable
        v-if="localHarnesses.length > 0"
        v-model="localHarnesses"
        handle=".settings-harnesses-index__drag-handle"
        @end="onDragEnd"
      >
        <div
          v-for="h in localHarnesses"
          :key="h.id"
          class="settings-harnesses-index__row"
          :data-harness="h.id"
        >
          <span
            class="settings-harnesses-index__drag-handle"
            :title="t('settings.items.harnessDragHandle')"
            @click.stop
          >
            <GripVertical :size="16" />
          </span>
          <div class="settings-harnesses-index__left" @click="openDetail(h)">
            <span class="settings-harnesses-index__icon">
              <AgentIcon :backend="h.vendor" :name="h.name" size="md" />
            </span>
            <div class="settings-harnesses-index__text">
              <div class="settings-harnesses-index__name-row">
                <span class="settings-harnesses-index__name">{{ h.name }}</span>
                <span
                  class="settings-harnesses-index__status"
                  :class="{ 'settings-harnesses-index__status--missing': !h.detected }"
                >
                  {{ h.detected ? t('settings.items.harnessDetected') : t('settings.items.harnessNotDetected') }}
                </span>
              </div>
              <span class="settings-harnesses-index__vendor">{{ vendorName(h.vendor) }}</span>
            </div>
          </div>
          <div class="settings-harnesses-index__right">
            <span class="settings-harnesses-index__usage">
              {{ t('settings.items.harnessAgentCount', { count: h.agentCount ?? 0 }) }}
            </span>
            <!-- 装/重装厂商 CLI：参数是厂商 id（与实例无关）。扫不到 CLI 的实例
                 按钮是「安装」，扫到的实例是「重装/升级」——装坏了也在这里修。 -->
            <button
              v-if="installableBackendFor(h.vendor)"
              class="fbtn settings-harnesses-index__install-btn"
              type="button"
              :data-install-harness="h.id"
              :title="h.detected ? t('settings.items.agentReinstallHint') : undefined"
              @click.stop="startInstall(installableBackendFor(h.vendor)!)"
            >
              {{ h.detected ? t('settings.items.agentReinstall') : t('settings.items.agentInstall') }}
            </button>
            <button
              class="fbtn settings-harnesses-index__create-agent"
              type="button"
              :data-create-agent="h.id"
              :disabled="!h.detected"
              @click.stop="$emit('createAgent', h.id)"
            >
              <Plus :size="14" class="settings-harnesses-index__action-icon" />
              <span>{{ t('settings.items.harnessCreateAgent') }}</span>
            </button>
          </div>
        </div>
      </VueDraggable>
      <div v-else class="settings-harnesses-index__empty">
        {{ t('settings.items.harnessNoHarnesses') }}
      </div>
    </SettingsCard>

    <!-- 可安装的厂商：只列「连智能体运行框架行都还没有」的厂商（新机器上这里是唯一
         的安装入口）。已经有行的厂商在上面的实例列表里——扫不到 CLI 的显示
         「安装」，扫到的显示「重装/升级」，不再在这里重复一遍。 -->
    <SettingsCard
      v-if="!catalogLoading && installableBackends.length > 0"
      :title="installableTitle"
    >
      <div class="settings-harnesses-index__install-hint">{{ t('settings.items.agentInstallHint') }}</div>
      <div
        v-for="backend in installableBackends"
        :key="backend.id"
        class="settings-harnesses-index__install-row"
        :data-backend="backend.id"
      >
        <span class="settings-harnesses-index__icon">
          <AgentIcon :backend="backend.id" :name="backend.name" size="md" />
        </span>
        <div class="settings-harnesses-index__text">
          <span class="settings-harnesses-index__name">{{ backend.name }}</span>
          <span class="settings-harnesses-index__vendor">{{ backend.specialty }}</span>
        </div>
        <button
          class="fbtn settings-harnesses-index__install-btn"
          type="button"
          @click="startInstall(backend)"
        >
          {{ t('settings.items.agentInstall') }}
        </button>
      </div>
    </SettingsCard>

    <div class="settings-harnesses-index__actions">
      <button
        class="fbtn settings-harnesses-index__action-btn"
        type="button"
        data-action="harness-rescan"
        :class="{ 'refresh-spin--active': rescanning }"
        :disabled="rescanning"
        @click="handleRescan"
      >
        <RefreshCw :size="14" class="settings-harnesses-index__action-icon" />
        <span>{{ rescanning ? t('settings.items.agentRescanning') : t('settings.items.harnessRescan') }}</span>
      </button>
      <button
        class="fbtn settings-harnesses-index__action-btn"
        type="button"
        data-action="harness-add"
        @click="openAdd"
      >
        <Plus :size="14" class="settings-harnesses-index__action-icon" />
        <span>{{ t('settings.items.harnessAdd') }}</span>
      </button>
    </div>

    <!-- 新建智能体运行框架：名称 + 启动命令。没有厂商可选——扫描已经给每个装了的厂商
         建好了一行；这里加的是你自己填命令的那种（custom-acp）。
         外壳用 BottomSheet（配置面板统一用它，宽屏自动变成居中卡片、跟随页签
         隐藏），表单字段用共享的 item-edit-form.css 原语。 -->
    <BottomSheet
      :open="addOpen"
      :title="t('settings.items.harnessAddTitle')"
      auto
      @close="addOpen = false"
    >
      <div class="harnesses-add">
        <div class="form-group">
          <label class="form-label">{{ t('settings.items.harnessAddName') }}</label>
          <input
            v-model="addForm.name"
            class="form-input"
            type="text"
            data-field="name"
            :placeholder="t('settings.items.harnessAddNamePlaceholder')"
            @keydown.enter="handleAdd"
          />
        </div>
        <div class="form-group">
          <label class="form-label">{{ t('settings.items.agentCreateAcpCommand') }}</label>
          <input
            v-model="addForm.command"
            class="form-input harnesses-add__command"
            type="text"
            data-field="command"
            spellcheck="false"
            autocomplete="off"
            :placeholder="t('settings.items.agentCreateAcpCommandPlaceholder')"
            @keydown.enter="handleAdd"
          />
          <div class="harnesses-add__hint">{{ t('settings.items.harnessAddHint') }}</div>
        </div>
        <div v-if="addError" class="form-error">{{ addError }}</div>
      </div>
      <template #footer>
        <button class="fbtn" type="button" @click="addOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn-primary" type="button" data-action="harness-add-confirm" @click="handleAdd">
          {{ t('settings.items.harnessAddConfirm') }}
        </button>
      </template>
    </BottomSheet>

    <AgentInstallDialog
      v-if="installDialogBackend"
      :backend-id="installDialogBackend.id"
      :backend-name="installDialogBackend.name"
      :install-cmd="installDialogBackend.install_cmd || ''"
      @close="installDialogBackend = null"
      @installed="handleInstalled"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import { GripVertical, Plus, RefreshCw } from 'lucide-vue-next'
import { VueDraggable } from 'vue-draggable-plus'
import { useI18n } from 'vue-i18n'
import { useHarnesses, type HarnessRecord } from '@/composables/useHarnesses'
import { useBackendCatalog, type BackendInfo } from '@/composables/useBackendCatalog'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useToast } from '@/composables/useToast'
import AgentInstallDialog from '@/components/AgentInstallDialog.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SettingsCard from './SettingsCard.vue'
import SettingsSearchFilter from './SettingsSearchFilter.vue'
import '@/assets/modal-footer-btn.css'
import '@/assets/item-edit-form.css'

const props = defineProps<{
  /** Search filter from the settings search (issue #691). */
  searchKeys?: string[]
  searchQuery?: string
}>()

const emit = defineEmits<{
  /** Open a harness's detail (the parent pushes it on the nav stack). */
  open: [harnessId: string]
  /** "创建专家" on a row: the parent opens the creation wizard on it. */
  createAgent: [harnessId: string]
  clearSearch: []
  /** A search landed on this page but none of its rows match. */
  searchEmpty: []
}>()
const searchActive = computed(() => props.searchKeys !== undefined)

watch(() => props.searchKeys, (keys) => {
  if (keys !== undefined) emit('searchEmpty')
}, { immediate: true })

const { t } = useI18n()
const toast = useToast()
const {
  harnesses,
  loadHarnesses,
  rescanHarnesses,
  createHarness,
  reorderHarnesses,
} = useHarnesses()
const { backends: catalogBackends, loading: catalogLoading, load: loadCatalog } = useBackendCatalog()

const CUSTOM_ACP_VENDOR = 'custom-acp'

const rescanning = ref(false)
const installDialogBackend = ref<BackendInfo | null>(null)

const addOpen = ref(false)
const addError = ref('')
const addForm = ref({ name: '', command: '' })

function openAdd() {
  addError.value = ''
  addForm.value = { name: '', command: '' }
  addOpen.value = true
}

async function handleAdd() {
  addError.value = ''
  const name = addForm.value.name.trim()
  if (!name) {
    addError.value = t('settings.items.harnessAddNameRequired')
    return
  }
  if (!addForm.value.command.trim()) {
    addError.value = t('settings.items.agentCreateAcpInvalidCommand')
    return
  }
  try {
    await createHarness({
      name,
      acp_command: addForm.value.command.trim(),
    })
    addOpen.value = false
    toast.show(t('settings.items.harnessAddSuccess'), { icon: 'success', type: 'success', duration: 3000 })
  } catch (err) {
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    if (msgKey === 'InvalidAcpCommand') {
      addError.value = t('settings.items.agentCreateAcpInvalidCommand')
      return
    }
    if (msgKey === 'HarnessNameTaken') {
      addError.value = t('settings.items.harnessNameTaken')
      return
    }
    addOpen.value = false
    toast.show(t('settings.items.harnessAddFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

/** Display name of a vendor: the catalogue's name when it is a known vendor.
 *  `custom-acp` is not a vendor at all (a hand-added harness belongs to no
 *  vendor), so it reads as "自定义 ACP" rather than the internal marker. */
function vendorName(vendor: string): string {
  if (vendor === CUSTOM_ACP_VENDOR) return t('settings.items.harnessAddCustomAcp')
  return catalogBackends.value.find(b => b.id === vendor)?.name || vendor
}

const listTitle = computed(() => `${t('settings.items.harnessListTitle')} · ${harnesses.value.length}`)

/** Vendors that already have a harness row: they are not repeated in the
 *  installable card — their install/reinstall button lives on the row itself. */
const installedVendors = computed(() => new Set(harnesses.value.map(h => h.vendor)))
const installableBackends = computed(() =>
  catalogBackends.value.filter(b => !!b.install_cmd && !installedVendors.value.has(b.id)),
)
/** The catalogue entry for a row's vendor when it has an install command, so
 *  the row can offer install / reinstall; undefined for custom-acp rows. */
function installableBackendFor(vendor: string): BackendInfo | undefined {
  const b = catalogBackends.value.find(x => x.id === vendor)
  return b && b.install_cmd ? b : undefined
}
const installableTitle = computed(() =>
  `${t('settings.items.agentInstallable')} · ${installableBackends.value.length}`,
)

function startInstall(backend: BackendInfo) {
  installDialogBackend.value = backend
}

async function handleInstalled() {
  await loadHarnesses(true)
}

const sortedHarnesses = computed(() =>
  [...harnesses.value].sort((a, b) => (a.sortOrder ?? 0) - (b.sortOrder ?? 0)),
)
const localHarnesses = ref<HarnessRecord[]>([...sortedHarnesses.value])
watch(sortedHarnesses, (val) => {
  localHarnesses.value = [...val]
}, { deep: true })

async function onDragEnd() {
  const ids = localHarnesses.value.map(h => h.id)
  try {
    await reorderHarnesses(ids)
  } catch {
    toast.show(t('settings.items.agentReorderFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    localHarnesses.value = [...sortedHarnesses.value]
  }
}

function openDetail(h: HarnessRecord) {
  emit('open', h.id)
}

async function handleRescan() {
  rescanning.value = true
  try {
    await rescanHarnesses()
    toast.show(t('settings.items.agentRescanSuccess'), { icon: 'success', type: 'success', duration: 3000 })
  } catch {
    toast.show(t('settings.items.agentRescanFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    rescanning.value = false
  }
}

onMounted(() => {
  void loadHarnesses(true)
  void loadCatalog()
})

defineExpose({ vendorName })
</script>

<style scoped>
/* Page surface + inset: same as every other settings page (SettingsAgentsIndex /
   SettingsCategory). Without it the cards ran edge to edge. */
.settings-harnesses-index {
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* The trailing gap after the last card is redundant page padding. */
.settings-harnesses-index > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

/* Rows are transparent like every other in-card settings row: the card body
   owns the surface, so hover has to mix against --bg-secondary. */
.settings-harnesses-index__row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
  gap: var(--space-6);
  position: relative;
}

/* Inset to the text start: row padding + drag handle + gap + icon + gap. */
.settings-harnesses-index__row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  right: 0;
  left: calc(var(--space-7) + var(--icon-size-md) + var(--space-6) + var(--icon-size-md) + var(--space-6));
  height: 0.5px;
  background: var(--border-color);
}

@media (hover: hover) {
  .settings-harnesses-index__row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.settings-harnesses-index__drag-handle {
  flex-shrink: 0;
  width: var(--icon-size-md);
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  cursor: grab;
  user-select: none;
}

.settings-harnesses-index__drag-handle:active {
  cursor: grabbing;
}

.settings-harnesses-index__left {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  flex: 1;
  min-width: 0;
  cursor: pointer;
}

.settings-harnesses-index__icon {
  flex-shrink: 0;
  line-height: 1;
}

.settings-harnesses-index__text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.settings-harnesses-index__name-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

/* 0 宽是真实出过的 bug：同一行里的「已检测到」状态、使用数与两个按钮都是
   flex-shrink: 0 的固定项，名字是唯一可收缩的——窄面板（左栏默认宽）下它被
   挤成 0px，只剩省略号（CodeBuddy → C…）。给一个保底宽度，优先压缩的是那
   些非文字项。 */
.settings-harnesses-index__name {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: calc(56 * var(--dp));
}

.settings-harnesses-index__status {
  flex-shrink: 0;
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  white-space: nowrap;
}

.settings-harnesses-index__status--missing {
  color: var(--color-yellow);
}

.settings-harnesses-index__vendor,
/* 已检测到/未检测到 状态与使用数：窄面板下比名字先收缩——它们短，且不是
   打开详情页的唯一线索。 */
.settings-harnesses-index__status {
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-harnesses-index__usage {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

.settings-harnesses-index__right {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  flex-shrink: 0;
}

.settings-harnesses-index__empty {
  padding: calc(24 * var(--dp)) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-lg);
}

/* Page action row: content-sized pills, left-aligned, wrapping (design-guide
   §按钮) — same as SettingsAgentsIndex. */
.settings-harnesses-index__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.settings-harnesses-index__action-btn {
  flex: 0 0 auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
}

.settings-harnesses-index__action-icon {
  flex-shrink: 0;
}

/* ── 可安装的厂商 ──
   Read-only catalogue rows: only the trailing button acts, so the row has no
   hover/press state of its own. The divider starts at the text column, same as
   the installed rows. */
.settings-harnesses-index__install-hint {
  padding: var(--space-4) var(--space-7) var(--space-3);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}

.settings-harnesses-index__install-row {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
}

.settings-harnesses-index__install-row .settings-harnesses-index__text {
  flex: 1;
}

.settings-harnesses-index__install-row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  right: 0;
  left: calc(var(--space-7) + var(--icon-size-md) + var(--space-6));
  height: 0.5px;
  background: var(--border-color);
}

.settings-harnesses-index__install-btn {
  margin-left: auto;
}

/* 添加智能体运行框架抽屉里的表单：BottomSheet 的 body 没有内边距，调用方自己补
   （惯例 var(--space-6) var(--space-7)）。字段、标签、输入框用共享的
   item-edit-form.css 原语，这里只补布局。 */
.harnesses-add {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
}

/* The command is a literal shell command line — monospace so flags are easy
   to count, same as the agent page's ACP command field. */
.harnesses-add__command {
  font-family: var(--font-mono);
}

.harnesses-add__hint {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}
</style>
