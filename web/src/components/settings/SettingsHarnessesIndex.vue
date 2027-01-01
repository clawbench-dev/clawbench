<template>
  <div class="settings-harnesses-index">
    <SettingsSearchFilter v-if="searchActive" :query="searchQuery!" @clear="$emit('clearSearch')" />

    <div class="settings-harnesses-index__search">
      <SearchInput v-model="query" :placeholder="t('settings.items.harnessSearchPlaceholder')" />
    </div>

    <!-- 实例列表：一行一个智能体运行框架（这台机器上可运行的一套 AI）。 -->
    <SettingsCard :title="listTitle">
      <template v-if="harnesses.length > 0">
        <div v-if="filteredHarnesses.length === 0" class="settings-harnesses-index__empty">
          {{ t('settings.items.harnessSearchNoMatch', { query: query.trim() }) }}
        </div>
        <div
          v-for="h in filteredHarnesses"
          :key="h.id"
          class="settings-harnesses-index__row"
          :data-harness="h.id"
        >
          <!-- 第一行：图标 + 名称（+ 未找到 CLI 的警示）与「N 个专家在用」共享这一行，
               空间挤时名字先省略；厂商内部名与「已扫描到」不显示——整个分组就是已扫描到。 -->
          <div class="settings-harnesses-index__top">
            <div class="settings-harnesses-index__left" @click="openDetail(h)">
              <span class="settings-harnesses-index__icon">
                <AgentIcon :backend="h.vendor" :name="h.name" size="md" />
              </span>
              <div class="settings-harnesses-index__text">
                <div class="settings-harnesses-index__name-row">
                  <span class="settings-harnesses-index__name">{{ h.name }}</span>
                  <span
                    v-if="!h.detected"
                    class="settings-harnesses-index__status settings-harnesses-index__status--missing"
                  >
                    {{ t('settings.items.harnessNotDetected') }}
                  </span>
                </div>
              </div>
            </div>
            <span class="settings-harnesses-index__usage">
              {{ t('settings.items.harnessAgentCount', { count: h.agentCount ?? 0 }) }}
            </span>
          </div>
          <!-- 第二行：只有两个动作按钮，靠右。 -->
          <div class="settings-harnesses-index__actions-row">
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
      </template>
      <div v-else class="settings-harnesses-index__empty">
        {{ t('settings.items.harnessNoHarnesses') }}
      </div>
    </SettingsCard>

    <!-- 可安装的厂商：只列「连智能体运行框架行都还没有」的厂商（新机器上这里是唯一
         的安装入口）。已经有行的厂商在上面的实例列表里——扫不到 CLI 的显示
         「安装」，扫到的显示「重装/升级」，不再在这里重复一遍。 -->
    <SettingsCard
      v-if="!catalogLoading && filteredInstallableBackends.length > 0"
      :title="installableTitle"
    >
      <div class="settings-harnesses-index__install-hint">{{ t('settings.items.agentInstallHint') }}</div>
      <div
        v-for="backend in filteredInstallableBackends"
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

    <!-- 页面操作行：Teleport 到设置页的常驻页脚（没有页脚时留在原地）。 -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="settings-harnesses-index__actions">
        <button
          class="fbtn fbtn--lg settings-harnesses-index__action-btn"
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
          class="fbtn fbtn--lg settings-harnesses-index__action-btn"
          type="button"
          data-action="harness-add"
          @click="openAdd"
        >
          <Plus :size="14" class="settings-harnesses-index__action-icon" />
          <span>{{ t('settings.items.harnessAdd') }}</span>
        </button>
      </div>
    </Teleport>

    <!-- 智能体运行框架的环境变量：全局一个开关（shell_env.inherit），与具体哪个
         框架无关，所以放在列表页最底部的一张卡片里，而不是每个框架详情各一份。 -->
    <SettingsCard
      v-if="visibleEnvFields.length > 0"
      :title="t('settings.items.agentEnvSection')"
    >
      <SettingsItem
        v-for="field in visibleEnvFields"
        :key="field.key"
        :setting-key="field.key"
        :label="t(field.labelKey)"
        :description="field.descriptionKey ? t(field.descriptionKey) : ''"
        :type="field.type === 'switch' ? 'switch' : 'text'"
        :model-value="getServerValueWithDefault(field.key)"
        @update:model-value="(v: unknown) => saveEnvField(field.key, v)"
      />
    </SettingsCard>

    <!-- 新建智能体运行框架：名称 + 启动命令。没有厂商可选——扫描已经给每个装了的厂商
         建好了一行；这里加的是你自己填命令的那种（custom-acp）。
         外壳用 BottomSheet（配置面板统一用它，宽屏自动变成居中卡片、跟随页签
         隐藏），表单字段用共享的 form-controls.css 原语。 -->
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
        <button class="fbtn fbtn--lg" type="button" @click="addOpen = false">{{ t('common.cancel') }}</button>
        <button class="fbtn fbtn--lg fbtn-primary" type="button" data-action="harness-add-confirm" @click="handleAdd">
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
import { Plus, RefreshCw } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import { useHarnesses, type HarnessRecord } from '@/composables/useHarnesses'
import { useBackendCatalog, type BackendInfo } from '@/composables/useBackendCatalog'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useToast } from '@/composables/useToast'
import AgentInstallDialog from '@/components/AgentInstallDialog.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SettingsCard from './SettingsCard.vue'
import SettingsItem from './SettingsItem.vue'
import SettingsSearchFilter from './SettingsSearchFilter.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import SearchInput from '@/components/common/SearchInput.vue'
import { categoryItems, type ItemSpec } from './settingsFieldMap'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'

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
const { target: panelFooterTarget } = useSettingsPanelFooter()
const toast = useToast()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()

/**
 * 环境变量那几行：直接取自 settingsFieldMap 的 harnesses 分类（唯一数据来源），
 * 所以文案、搜索索引、重启字段标签与这里显示的是同一份定义。
 */
const envFields = computed(() =>
  (categoryItems['harnesses'] ?? [])
    .filter((e): e is { type: 'item'; spec: ItemSpec } => e.type === 'item')
    .map(e => e.spec),
)
/** 搜索过滤时只留命中的字段。 */
const visibleEnvFields = computed(() => {
  if (props.searchKeys === undefined) return envFields.value
  const keys = new Set(props.searchKeys)
  return envFields.value.filter(f => keys.has(f.key))
})
async function saveEnvField(key: string, value: unknown) {
  try {
    await setServerValue(key, value)
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}
const {
  harnesses,
  loadHarnesses,
  rescanHarnesses,
  createHarness,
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
    const res = await createHarness({
      name,
      acp_command: addForm.value.command.trim(),
    })
    addOpen.value = false
    if (res.agent?.name) {
      toast.show(t('settings.items.harnessAddSuccessWithAgent', { name: res.agent.name }), { icon: 'success', type: 'success', duration: 3000 })
    } else {
      toast.show(t('settings.items.harnessAddSuccess'), { icon: 'success', type: 'success', duration: 3000 })
    }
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

const listTitle = computed(() => `${t('settings.items.harnessDetected')} · ${filteredHarnesses.value.length}`)

/** Vendors that already have a harness row: they are not repeated in the
 *  installable card — their install/reinstall button lives on the row itself. */
const installedVendors = computed(() => new Set(harnesses.value.map(h => h.vendor)))
const installableBackends = computed(() =>
  catalogBackends.value.filter(b => !!b.install_cmd && !installedVendors.value.has(b.id)),
)
/** Search box: filters both cards by name and vendor label, matching what the
 *  rows show. */
const query = ref('')
function matches(name: string, extra?: string): boolean {
  const q = query.value.trim().toLowerCase()
  if (!q) return true
  return name.toLowerCase().includes(q) || (extra ?? '').toLowerCase().includes(q)
}
const filteredHarnesses = computed(() =>
  harnesses.value.filter(h => matches(h.name, vendorName(h.vendor))),
)
const filteredInstallableBackends = computed(() =>
  installableBackends.value.filter(b => matches(b.name, b.specialty)),
)
/** The catalogue entry for a row's vendor when it has an install command, so
 *  the row can offer install / reinstall; undefined for custom-acp rows. */
function installableBackendFor(vendor: string): BackendInfo | undefined {
  const b = catalogBackends.value.find(x => x.id === vendor)
  return b && b.install_cmd ? b : undefined
}
const installableTitle = computed(() =>
  `${t('settings.items.agentInstallable')} · ${filteredInstallableBackends.value.length}`,
)

function startInstall(backend: BackendInfo) {
  installDialogBackend.value = backend
}

async function handleInstalled() {
  await loadHarnesses(true)
}

function openDetail(h: HarnessRecord) {
  emit('open', h.id)
}

async function handleRescan() {
  rescanning.value = true
  try {
    const created = await rescanHarnesses()
    if (created.length > 0) {
      toast.show(t('settings.items.harnessRescanCreatedAgents', { names: created.map(a => a.name).join(t('common.listSeparator')) }), { icon: 'success', type: 'success', duration: 3000 })
    } else {
      toast.show(t('settings.items.agentRescanSuccess'), { icon: 'success', type: 'success', duration: 3000 })
    }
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
   SettingsCategory). Without it the cards ran edge to edge.
   Deliberately a plain block (not flex column): as a flex container, a long
   installable-vendor list squeezed its card and button row (default
   flex-shrink: 1) and they overlapped each other. */
.settings-harnesses-index {
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* The trailing gap after the last card is redundant page padding. */
.settings-harnesses-index > :deep(.settings-card:last-child) {
  margin-bottom: 0;
}

.settings-harnesses-index__search {
  margin-bottom: var(--space-4);
}

/* Rows are transparent like every other in-card settings row: the card body
   owns the surface, so hover has to mix against --bg-secondary. */
.settings-harnesses-index__row {
  display: flex;
  flex-direction: column;
  justify-content: center;
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
  gap: var(--space-3);
  position: relative;
}

/* 第一行：名称与使用数共享这一行，挤的时候按内容自由收缩。 */
.settings-harnesses-index__top {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-width: 0;
}

/* Inset to the text start: row padding + icon + gap. */
.settings-harnesses-index__row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  right: 0;
  left: calc(var(--space-7) + var(--icon-size-md) + var(--space-6));
  height: 0.5px;
  background: var(--border-color);
}

@media (hover: hover) {
  .settings-harnesses-index__row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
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

/* 名字与「N 个专家在用」共享第一行、按空间自由收缩：使用数是 flex-shrink: 1
   的短项，名字给一个保底宽度，避免被挤成只剩省略号（CodeBuddy → C…）。 */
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
/* 未找到 CLI 的警示与使用数：窄面板下比名字先收缩。 */
.settings-harnesses-index__status {
  overflow: hidden;
  text-overflow: ellipsis;
}

.settings-harnesses-index__usage {
  margin-left: auto;
  flex: 0 1 auto;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

/* 第二行：只有两个动作按钮，靠右。 */
.settings-harnesses-index__actions-row {
  display: flex;
  align-items: center;
  justify-content: flex-end;
  gap: var(--space-4);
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
  /* 下面紧跟着环境变量卡片，留出和卡片之间同样的间距。 */
  margin-bottom: var(--space-4);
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
   form-controls.css 原语，这里只补布局。 */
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
