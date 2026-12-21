<template>
  <div class="settings-harnesses-index">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />

    <!-- 实例列表：一行一个 Harness（这台机器上可运行的一套 AI）。 -->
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
              <span class="settings-harnesses-index__vendor">{{ h.vendor }}</span>
            </div>
          </div>
          <div class="settings-harnesses-index__right">
            <span class="settings-harnesses-index__usage">
              {{ t('settings.items.harnessAgentCount', { count: h.agentCount ?? 0 }) }}
            </span>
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

    <!-- 可安装的厂商：装的是厂商 CLI，参数是厂商 id（与 Harness 实例无关）。 -->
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
        <button class="fbtn settings-harnesses-index__install-btn" type="button" @click="startInstall(backend)">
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

    <!-- 新建 Harness：选厂商 + 起名（自定义 ACP 再填一条命令）。 -->
    <Teleport to="body">
      <div
        v-if="addOpen"
        class="harnesses-add-overlay"
        tabindex="-1"
        @click.self="addOpen = false"
        @keydown.escape="addOpen = false"
      >
        <div class="harnesses-add-box">
          <div class="harnesses-add-title">{{ t('settings.items.harnessAddTitle') }}</div>
          <label class="harnesses-add-field">
            <span>{{ t('settings.items.harnessAddVendor') }}</span>
            <select v-model="addForm.vendor" data-field="vendor">
              <option v-for="b in addableVendors" :key="b.id" :value="b.id">{{ b.name }}</option>
              <option :value="customAcpVendor">{{ t('settings.items.harnessAddCustomAcp') }}</option>
            </select>
          </label>
          <label class="harnesses-add-field">
            <span>{{ t('settings.items.harnessAddName') }}</span>
            <input v-model="addForm.name" type="text" data-field="name" :placeholder="t('settings.items.harnessAddNamePlaceholder')" />
          </label>
          <label v-if="addForm.vendor === customAcpVendor" class="harnesses-add-field">
            <span>{{ t('settings.items.agentCreateAcpCommand') }}</span>
            <input
              v-model="addForm.command"
              type="text"
              data-field="command"
              :placeholder="t('settings.items.agentCreateAcpCommandPlaceholder')"
            />
          </label>
          <div v-if="addError" class="harnesses-add-error">{{ addError }}</div>
          <div class="harnesses-add-actions">
            <button class="fbtn" type="button" @click="addOpen = false">{{ t('common.cancel') }}</button>
            <button class="fbtn fbtn--primary" type="button" data-action="harness-add-confirm" @click="handleAdd">
              {{ t('settings.items.harnessAddConfirm') }}
            </button>
          </div>
        </div>
      </div>
    </Teleport>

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
import SettingsCard from './SettingsCard.vue'
import SettingsSearchFilter from './SettingsSearchFilter.vue'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  /** Search filter from the settings search (issue #691). */
  searchKeys?: string[]
  searchQuery?: string
}>()

const emit = defineEmits<{
  /** Open a harness's detail (the parent pushes it on the nav stack). */
  open: [harnessId: string]
  /** "创建智能体" on a row: the parent opens the creation wizard on it. */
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

/** The custom-ACP pseudo-vendor: an instance with no registry entry, whose
 *  command the user types. */
const customAcpVendor = 'custom-acp'

const rescanning = ref(false)
const installDialogBackend = ref<BackendInfo | null>(null)

const addOpen = ref(false)
const addError = ref('')
const addForm = ref({ vendor: '', name: '', command: '' })

function openAdd() {
  addError.value = ''
  addForm.value = { vendor: catalogBackends.value[0]?.id || customAcpVendor, name: '', command: '' }
  addOpen.value = true
}

/** Vendors a new instance can be created for: everything in the catalogue that
 *  has a CLI (the built-in in-process agent is not an installable vendor). */
const addableVendors = computed(() => catalogBackends.value.filter(b => !!b.default_cmd))

async function handleAdd() {
  addError.value = ''
  const name = addForm.value.name.trim()
  if (!name) {
    addError.value = t('settings.items.harnessAddNameRequired')
    return
  }
  try {
    await createHarness({
      vendor: addForm.value.vendor,
      name,
      acp_command: addForm.value.vendor === customAcpVendor ? addForm.value.command.trim() : undefined,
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

/** Display name of a vendor: the catalogue's name when it is a known vendor,
 *  otherwise the id itself (a custom instance has no catalogue entry). */
function vendorName(vendor: string): string {
  return catalogBackends.value.find(b => b.id === vendor)?.name || vendor
}

const listTitle = computed(() => `${t('settings.items.harnessListTitle')} · ${harnesses.value.length}`)

/** Vendors with no harness yet: the "installable" card lists those, so an
 *  installed vendor does not keep offering to install itself. */
const installedVendors = computed(() => new Set(harnesses.value.map(h => h.vendor)))
const installableBackends = computed(() =>
  catalogBackends.value.filter(b => !!b.install_cmd && !installedVendors.value.has(b.id)),
)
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

// `vendorName` is used by the template's vendor line for known vendors; the
// raw id stays visible next to it so two instances of one vendor can be told
// apart.
defineExpose({ vendorName })
</script>

<style scoped>
.settings-harnesses-index__row {
  display: flex;
  align-items: center;
  gap: 10px;
  padding: 10px 12px;
  border-radius: 8px;
}

.settings-harnesses-index__row:hover {
  background: var(--bg-hover);
}

.settings-harnesses-index__drag-handle {
  display: inline-flex;
  align-items: center;
  color: var(--text-muted);
  cursor: grab;
}

.settings-harnesses-index__left {
  display: flex;
  align-items: center;
  gap: 10px;
  flex: 1;
  min-width: 0;
  cursor: pointer;
}

.settings-harnesses-index__text {
  display: flex;
  flex-direction: column;
  gap: 2px;
  min-width: 0;
}

.settings-harnesses-index__name-row {
  display: flex;
  align-items: center;
  gap: 8px;
}

.settings-harnesses-index__name {
  font-weight: 500;
  color: var(--text-primary);
}

.settings-harnesses-index__status {
  font-size: 12px;
  color: var(--text-muted);
}

.settings-harnesses-index__status--missing {
  color: var(--warning);
}

.settings-harnesses-index__vendor,
.settings-harnesses-index__usage {
  font-size: 12px;
  color: var(--text-muted);
}

.settings-harnesses-index__right {
  display: flex;
  align-items: center;
  gap: 10px;
}

.settings-harnesses-index__empty {
  padding: 12px;
  color: var(--text-muted);
}

.settings-harnesses-index__actions {
  display: flex;
  gap: 8px;
  margin-top: 12px;
}

.harnesses-add-overlay {
  position: fixed;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  background: rgba(0, 0, 0, 0.45);
  z-index: 2000;
}

.harnesses-add-box {
  width: min(420px, 92vw);
  padding: 16px;
  border-radius: 12px;
  background: var(--bg-elevated, var(--bg-primary));
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.harnesses-add-field {
  display: flex;
  flex-direction: column;
  gap: 4px;
  font-size: 13px;
}

.harnesses-add-error {
  color: var(--danger);
  font-size: 12px;
}

.harnesses-add-actions {
  display: flex;
  justify-content: flex-end;
  gap: 8px;
}
</style>
