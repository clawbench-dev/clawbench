<template>
  <div class="harness-detail">
    <div v-if="!harness" class="harness-detail__missing">
      {{ t('settings.items.harnessNotFound') }}
    </div>

    <template v-else>
      <!-- 标识：图标 / 名字 / 厂商 / 是否已扫描到 -->
      <SettingsCard :title="t('settings.items.harnessSectionIdentity')">
        <div class="harness-detail__identity-row">
          <AgentIcon :backend="harness.vendor" :name="harness.name" size="xl" />
          <span class="harness-detail__identity-name">{{ harness.name }}</span>
        </div>
        <div class="harness-detail__row">
          <span class="harness-detail__label">{{ t('settings.items.harnessFieldName') }}</span>
          <span class="harness-detail__value">{{ harness.name }}</span>
          <button class="fbtn" type="button" data-action="harness-edit-name" @click="openEdit('name')">
            {{ t('settings.items.harnessEdit') }}
          </button>
        </div>
        <div class="harness-detail__row">
          <span class="harness-detail__label">{{ t('settings.items.harnessFieldVendor') }}</span>
          <span class="harness-detail__value">{{ vendorLabel }}</span>
        </div>
        <div class="harness-detail__row">
          <span class="harness-detail__label">{{ t('settings.items.harnessFieldDetected') }}</span>
          <span class="harness-detail__value">
            {{ harness.detected ? t('settings.items.harnessDetected') : t('settings.items.harnessNotDetected') }}
          </span>
        </div>
      </SettingsCard>

      <!-- ACP 命令：有内置适配器的厂商由扫描维护（只读） -->
      <SettingsCard :title="t('settings.items.harnessSectionCommand')">
        <div class="harness-detail__row">
          <span class="harness-detail__label">{{ t('settings.items.agentAcpCommand') }}</span>
          <span class="harness-detail__value">{{ harness.acpCommand || '—' }}</span>
          <button
            v-if="canEditCommand"
            class="fbtn"
            type="button"
            data-action="harness-edit-command"
            @click="openEdit('command')"
          >
            {{ t('settings.items.harnessEdit') }}
          </button>
        </div>
        <div class="harness-detail__desc">{{ commandDescription }}</div>
      </SettingsCard>

      <!-- 能力快照：模型列表 + 刷新 -->
      <SettingsCard :title="t('settings.items.harnessSectionModels')">
        <div class="harness-detail__row">
          <span class="harness-detail__label">{{ t('settings.items.harnessModelCount') }}</span>
          <span class="harness-detail__value">
            {{ t('settings.items.harnessModelCountValue', { count: harness.models?.length ?? 0 }) }}
          </span>
          <!-- ACP harnesses refresh by asking the AI itself, so a vendor with a
               spawn command but no ModelSource is refreshable too (that is the
               same rule the agent drawer used: supportsACP || canRefreshModels). -->
          <button
            v-if="canRefresh"
            class="fbtn"
            type="button"
            data-action="harness-refresh-models"
            @click="refreshModels()"
          >
            {{ t('settings.items.harnessRefreshModels') }}
          </button>
        </div>
      </SettingsCard>

      <!-- 内置专家（ClawBench Agent）的上下文压缩：只有 builtin 框架有自己
           的引擎会压缩，外部 CLI 自己管压缩，这几项对它没意义，所以只在
           builtinBackend 上显示。字段定义在 settingsFieldMap 的 harnesses
           分类里（唯一来源：文案、搜索索引、重启标签共用同一份）。 -->
      <SettingsCard
        v-if="harness.builtinBackend && compactionFields.length > 0"
        :title="t('settings.items.harnessCompactionSection')"
      >
        <SettingsItem
          v-for="field in compactionFields"
          :key="field.key"
          :setting-key="field.key"
          :label="t(field.labelKey)"
          :description="field.descriptionKey ? t(field.descriptionKey) : ''"
          :type="field.type === 'switch' ? 'switch' : 'number'"
          :min="field.min"
          :model-value="getServerValueWithDefault(field.key)"
          :disabled="!isDependsOnMet(field.disableUnless, resolveCompactionValue)"
          @update:model-value="(v: unknown) => saveCompactionField(field.key, v)"
        />
      </SettingsCard>

      <!-- 内置后端的工具预算（每轮轮数 / 工具调用 / 子任务 / 并发 / 命令超时）。
           预算是「这套 AI 一次能跑多猛」：并发上限是模型端点的限流，命令超时
           是机器的，所以属于框架、同一框架下所有专家共用。能力开关与工作目录
           栅栏（安全边界）仍留在专家的工具授权里。 -->
      <SettingsCard
        v-if="harness.builtinBackend"
        :title="t('settings.items.harnessToolBudgetsSection')"
      >
        <SettingsItem
          v-for="f in budgetFields"
          :key="f.key"
          :setting-key="f.key"
          :label="t(f.labelKey)"
          :description="f.descText"
          type="number"
          :min="0"
          :max="f.max"
          :placeholder="f.placeholder"
          :model-value="harness.toolBudgets?.[f.key] || 0"
          :display-transform="f.display"
          @update:model-value="(v: unknown) => saveBudget(f.key, v)"
        />
      </SettingsCard>

      <!-- 内置专家（ClawBench Agent）的基础提示词：只有内置框架有这段
           写死的基础提示词（外部 CLI 自带提示词）。留空 = 用内置默认。 -->
      <SettingsCard
        v-if="harness.builtinBackend"
        :title="t('settings.items.harnessBasePromptSection')"
      >
        <div class="harness-detail__base-prompt">
          <p class="harness-detail__desc">{{ t('settings.items.harnessBasePromptDesc') }}</p>
          <textarea
            v-model="basePromptDraft"
            class="harness-detail__textarea"
            data-role="harness-base-prompt-input"
            rows="12"
            :placeholder="harness.basePromptDefault || ''"
            :disabled="basePromptSaving"
            :aria-label="t('settings.items.harnessBasePromptSection')"
          ></textarea>
          <p class="harness-detail__desc">{{ t('settings.items.harnessBasePromptHint') }}</p>
          <div class="harness-detail__base-prompt-actions">
            <button
              class="fbtn"
              type="button"
              data-action="harness-base-prompt-reset"
              :disabled="basePromptSaving || basePromptDraft === ''"
              @click="resetBasePrompt"
            >{{ t('settings.items.harnessBasePromptReset') }}</button>
            <button
              class="fbtn fbtn-primary"
              type="button"
              data-action="harness-base-prompt-save"
              :disabled="basePromptSaving || basePromptDraft === (harness.basePrompt || '')"
              @click="saveBasePrompt"
            >{{ t('settings.items.harnessSave') }}</button>
          </div>
        </div>
      </SettingsCard>

      <!-- 在用它的专家 -->
      <SettingsCard :title="t('settings.items.harnessSectionAgents')">
        <div v-if="agentsUsing.length === 0" class="harness-detail__empty">
          {{ t('settings.items.harnessNoAgents') }}
        </div>
        <template v-else>
          <div class="harness-detail__search">
            <SearchInput
              v-model="agentQuery"
              :placeholder="t('settings.items.harnessAgentSearchPlaceholder')"
            />
          </div>
          <div v-if="filteredAgentsUsing.length === 0" class="harness-detail__empty">
            {{ t('settings.items.harnessAgentSearchNoMatch', { query: agentQuery.trim() }) }}
          </div>
          <div
            v-for="a in filteredAgentsUsing"
            :key="a.id"
            class="harness-detail__agent-row"
            :data-agent="a.id"
            @click="emit('openAgent', a.id)"
          >
            <span class="harness-detail__agent-name">{{ a.name }}</span>
            <ChevronRight :size="14" />
          </div>
        </template>
      </SettingsCard>

      <!-- 删除：还有专家在用时置灰。Teleport 到设置页的常驻页脚。 -->
      <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
        <div class="harness-detail__actions">
          <button
            class="fbtn fbtn--lg fbtn-danger harness-detail__delete"
            type="button"
            data-action="harness-delete"
            :disabled="deleteBlocked || deleting"
            :title="deleteBlocked ? t('settings.items.harnessDeleteInUse') : undefined"
            @click="remove"
          >
            {{ t('settings.items.harnessDelete') }}
          </button>
          <span v-if="deleteBlocked" class="harness-detail__hint">
            {{ t('settings.items.harnessDeleteInUse') }}
          </span>
        </div>
      </Teleport>

      <BottomSheet :open="editOpen" :title="editTitle" auto @close="editOpen = false">
        <div class="harness-detail__form">
          <div class="form-group">
            <label class="form-label">{{ editLabel }}</label>
            <input v-model="editValue" class="form-input" type="text" data-field="edit-value" @keydown.enter="saveEdit" />
          </div>
        </div>
        <template #footer>
          <button class="fbtn fbtn--lg" type="button" @click="editOpen = false">{{ t('common.cancel') }}</button>
          <button class="fbtn fbtn--lg fbtn-primary" type="button" data-action="harness-edit-save" @click="saveEdit">
            {{ t('settings.items.harnessSave') }}
          </button>
        </template>
      </BottomSheet>
    </template>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronRight } from 'lucide-vue-next'
import SettingsCard from './SettingsCard.vue'
import SettingsItem from './SettingsItem.vue'
import { categoryItems, isDependsOnMet, type ItemSpec } from './settingsFieldMap'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { DEFAULT_PARALLEL_SUBAGENTS } from '@/utils/agentCapabilities'
import AgentIcon from '@/components/common/AgentIcon.vue'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SearchInput from '@/components/common/SearchInput.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import { useHarnesses } from '@/composables/useHarnesses'
import { useAgents } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'

const props = defineProps<{ harnessId: string }>()

const emit = defineEmits<{
  /** Deleted: the parent pops back to the list. */
  deleted: []
  /** Open one of the agents running on this harness. */
  openAgent: [agentId: string]
}>()

const { t } = useI18n()
const { target: panelFooterTarget } = useSettingsPanelFooter()
const toast = useToast()
const { harnesses, patchHarness, deleteHarness, refreshHarnessModels } = useHarnesses()
const { agents } = useAgents()
const { getServerValueWithDefault, setServerValue } = useSettingsConfig()

const harness = computed(() => harnesses.value.find(h => h.id === props.harnessId) ?? null)

/**
 * 内置专家的上下文压缩那三行：取自 settingsFieldMap 的 harnesses 分类（唯一
 * 数据来源），与列表页的环境变量卡片同一套做法，所以文案、搜索索引、重启字段
 * 标签与这里显示的永远一致。
 */
const compactionFields = computed<ItemSpec[]>(() =>
  (categoryItems['harnesses'] ?? [])
    .filter((e): e is { type: 'item'; spec: ItemSpec } => e.type === 'item')
    .map(e => e.spec)
    .filter(s => s.key.startsWith('chat.compaction.')),
)

/**
 * 工具预算那五行：文案与顺序都来自 i18n，字段名对应 model.ToolBudgets。
 *
 * 0 的含义分两种（与后端一致）：轮数 / 工具调用 / 子任务 0 = 不限；并发 0 =
 * 默认 4 个、命令超时 0 = 默认 120 秒。所以后两项空着时不能显示「不限」，要
 * 显示那个默认值（与搬走之前的专家面板一致）。
 */
type BudgetKey = 'maxRounds' | 'maxToolCalls' | 'maxSubagents' | 'maxParallelSubagents' | 'bashTimeoutSec'
const BASH_TIMEOUT_MAX_SEC = 3600
interface BudgetField {
  key: BudgetKey
  labelKey: string
  descText: string
  placeholder: string
  max?: number
  display: (v: unknown) => unknown
}
const unlimitedDisplay = (v: unknown) => (Number(v) > 0 ? v : t('settings.items.toolPolicyUnlimited'))
const defaultDisplay = (fallback: string) => (v: unknown) => (Number(v) > 0 ? v : fallback)
const budgetFields = computed<BudgetField[]>(() => [
  {
    key: 'maxRounds',
    labelKey: 'settings.items.toolPolicyMaxRounds',
    descText: t('settings.items.toolPolicyMaxRoundsDesc'),
    placeholder: t('settings.items.toolPolicyUnlimited'),
    display: unlimitedDisplay,
  },
  {
    key: 'maxToolCalls',
    labelKey: 'settings.items.toolPolicyMaxToolCalls',
    descText: t('settings.items.toolPolicyMaxToolCallsDesc'),
    placeholder: t('settings.items.toolPolicyUnlimited'),
    display: unlimitedDisplay,
  },
  {
    key: 'maxSubagents',
    labelKey: 'settings.items.toolPolicyMaxSubagents',
    descText: t('settings.items.toolPolicyMaxSubagentsDesc'),
    placeholder: t('settings.items.toolPolicyUnlimited'),
    display: unlimitedDisplay,
  },
  {
    key: 'maxParallelSubagents',
    labelKey: 'settings.items.toolPolicyMaxParallelSubagents',
    descText: t('settings.items.toolPolicyMaxParallelSubagentsDesc', { n: DEFAULT_PARALLEL_SUBAGENTS }),
    placeholder: String(DEFAULT_PARALLEL_SUBAGENTS),
    display: defaultDisplay(String(DEFAULT_PARALLEL_SUBAGENTS)),
  },
  {
    key: 'bashTimeoutSec',
    labelKey: 'settings.items.toolPolicyBashTimeout',
    descText: t('settings.items.toolPolicyBashTimeoutDesc'),
    placeholder: '120',
    max: BASH_TIMEOUT_MAX_SEC,
    display: defaultDisplay('120'),
  },
])

async function saveBudget(key: BudgetKey, value: unknown) {
  const h = harness.value
  if (!h) return
  const num = Number(value)
  let clamped = Number.isFinite(num) && num > 0 ? Math.floor(num) : 0
  // 后端把命令超时限制在 0..3600（超了 400）；在这里先夹住，别让用户填完才
  // 弹一句笼统的「保存失败」。
  if (key === 'bashTimeoutSec' && clamped > BASH_TIMEOUT_MAX_SEC) clamped = BASH_TIMEOUT_MAX_SEC
  try {
    await patchHarness(h.id, {
      toolBudgets: { ...(h.toolBudgets ?? {}), [key]: clamped },
    })
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

/** `disableUnless` 的取值器：这三行的条件只依赖同一张卡片里的开关。 */
function resolveCompactionValue(key: string): unknown {
  return getServerValueWithDefault(key)
}

async function saveCompactionField(key: string, value: unknown) {
  try {
    await setServerValue(key, value)
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

/** Agents that point at this harness. */
const agentsUsing = computed(() => agents.value.filter(a => a.harnessId === props.harnessId))

/** Search box over the agent list (a harness can carry a lot of agents). */
const agentQuery = ref('')
const filteredAgentsUsing = computed(() => {
  const q = agentQuery.value.trim().toLowerCase()
  if (!q) return agentsUsing.value
  return agentsUsing.value.filter(a => (a.name || '').toLowerCase().includes(q))
})

/**
 * Whether the delete button must stay disabled.
 *
 * The server's own `agentCount` is authoritative and UNSCOPED: the roster this
 * page reads (GET /api/agents) only carries the agents visible in the current
 * project, so an agent scoped to another project would not show up here while
 * the server still refuses the delete (409) for it.
 */
const deleteBlocked = computed(() => {
  const h = harness.value
  if (!h) return false
  return (h.agentCount ?? 0) > 0 || agentsUsing.value.length > 0
})

/** The vendor column reads as a name, not the internal marker: a hand-added
 *  harness belongs to no vendor (`custom-acp`). */
const vendorLabel = computed(() => {
  const v = harness.value?.vendor ?? ''
  return v === 'custom-acp' ? t('settings.items.harnessAddCustomAcp') : v
})

/** The ACP command is discovery-owned for a vendor with a registry spec. */
const canEditCommand = computed(() => !!harness.value && !harness.value.backendHasSpec)

/** Refreshable: local model discovery, or an ACP harness (the probe asks the AI). */
const canRefresh = computed(() => !!harness.value && (harness.value.canRefreshModels || !!harness.value.acpCommand))

const commandDescription = computed(() =>
  canEditCommand.value
    ? t('settings.items.harnessCommandEditable')
    : t('settings.items.harnessCommandManaged'),
)

const deleting = ref(false)

// ── Base prompt override (built-in harness only) ──────────────────────────
// The draft follows the saved value when the harness changes or a save
// completes, but never mid-typing (watching the record would wipe the edit).
const basePromptDraft = ref('')
const basePromptSaving = ref(false)

watch(
  () => [harness.value?.id, harness.value?.basePrompt] as const,
  ([, prompt]) => { basePromptDraft.value = prompt || '' },
  { immediate: true },
)

async function saveBasePrompt() {
  const h = harness.value
  if (!h || basePromptSaving.value) return
  basePromptSaving.value = true
  try {
    await patchHarness(h.id, { basePrompt: basePromptDraft.value })
    toast.show(t('settings.items.harnessSaveSuccess'), { icon: 'success', type: 'success', duration: 2000 })
  } catch {
    toast.show(t('settings.items.harnessSaveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    basePromptSaving.value = false
  }
}

/** Clearing the field returns to the built-in default prompt. */
async function resetBasePrompt() {
  basePromptDraft.value = ''
  await saveBasePrompt()
}

type EditField = 'name' | 'command'
const editOpen = ref(false)
const editField = ref<EditField>('name')
const editValue = ref('')

const editTitle = computed(() => {
  switch (editField.value) {
    case 'name': return t('settings.items.harnessFieldName')
    default: return t('settings.items.agentAcpCommand')
  }
})
const editLabel = editTitle

function openEdit(field: EditField) {
  const h = harness.value
  if (!h) return
  editField.value = field
  editValue.value = field === 'name' ? h.name : (h.acpCommand || '')
  editOpen.value = true
}

async function saveEdit() {
  const h = harness.value
  if (!h) return
  try {
    if (editField.value === 'name') await patchHarness(h.id, { name: editValue.value.trim() })
    else await patchHarness(h.id, { acpCommand: editValue.value.trim() })
    editOpen.value = false
  } catch (err) {
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    if (msgKey === 'AcpCommandManagedByDiscovery') {
      toast.show(t('settings.items.harnessCommandManaged'), { icon: 'warning', type: 'error', duration: 3000 })
      return
    }
    if (msgKey === 'HarnessNameTaken') {
      toast.show(t('settings.items.harnessNameTaken'), { icon: 'warning', type: 'error', duration: 3000 })
      return
    }
    toast.show(t('settings.items.harnessSaveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function refreshModels() {
  const h = harness.value
  if (!h) return
  try {
    await refreshHarnessModels(h.id)
    toast.show(t('chat.sessionSetting.refreshSuccess'), { icon: 'success', type: 'success', duration: 2000 })
  } catch {
    toast.show(t('chat.sessionSetting.refreshFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function remove() {
  const h = harness.value
  if (!h || deleteBlocked.value || deleting.value) return
  deleting.value = true
  try {
    await deleteHarness(h.id)
    emit('deleted')
  } catch {
    toast.show(t('settings.items.harnessDeleteFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    deleting.value = false
  }
}
</script>

<style scoped>
/* 详情页的页面根：和专家详情（SettingsAgentDetail）同一档 —— 共享页面底色
   （--panel-page-bg）与同样的 8dp 内缩。 */
.harness-detail {
  display: flex;
  flex-direction: column;
  padding: var(--space-4);
  background: var(--panel-page-bg);
  min-height: 100%;
}

.harness-detail > :deep(.settings-card:last-of-type) {
  margin-bottom: 0;
}

/* 图标行：和专家详情的头像行同一套几何（透明、同一条内缩分隔线），
   让厂商图标坐在卡片第一行、跟名字并排。 */
.harness-detail__identity-row {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  padding: var(--space-4) var(--space-7);
  position: relative;
}

.harness-detail__identity-row::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: var(--space-7);
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.harness-detail__identity-name {
  flex: 1;
  min-width: 0;
  color: var(--text-primary);
  font-size: var(--font-size-lg);
  font-weight: var(--font-weight-semibold);
  overflow-wrap: anywhere;
}

/* Rows read as settings rows: transparent, the card body owns the surface, and
   the divider is inset to the text column (same as SettingsItem). */
.harness-detail__row {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  padding: var(--space-4) var(--space-7);
  min-height: calc(38 * var(--dp));
  position: relative;
}

.harness-detail__row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: var(--space-7);
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.harness-detail__label {
  flex: 0 0 auto;
  color: var(--text-secondary);
  font-size: var(--font-size-md);
}

.harness-detail__value {
  flex: 1;
  min-width: 0;
  overflow-wrap: anywhere;
  color: var(--text-primary);
  font-size: var(--font-size-md);
}

.harness-detail__desc {
  padding: 0 var(--space-7) var(--space-4);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}

/* Base prompt override card */
.harness-detail__base-prompt {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
}

.harness-detail__base-prompt .harness-detail__desc {
  padding: 0;
  margin: 0;
}

.harness-detail__textarea {
  width: 100%;
  min-height: calc(200 * var(--dp));
  padding: var(--space-4) var(--space-6);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  outline: none;
  resize: vertical;
}

.harness-detail__textarea:focus {
  border-color: var(--accent-color);
}

.harness-detail__base-prompt-actions {
  display: flex;
  justify-content: flex-end;
  gap: var(--space-3);
}

.harness-detail__agent-row {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-4);
  padding: var(--space-4) var(--space-7);
  min-height: calc(38 * var(--dp));
  cursor: pointer;
  position: relative;
}

.harness-detail__agent-row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: var(--space-7);
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

@media (hover: hover) {
  .harness-detail__agent-row:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.harness-detail__agent-name {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Page action row: content-sized pills, left-aligned, wrapping (design-guide
   §按钮) — the same row every other settings page ends with. */
.harness-detail__actions {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--space-4);
}

.harness-detail__delete {
  flex: 0 0 auto;
}

.harness-detail__hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.harness-detail__empty {
  padding: calc(24 * var(--dp)) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-lg);
}

/* Search box above the agent list: same gutter as a row (.harness-detail__agent-row
   has var(--space-7) horizontal padding) so the pill lines up with the text. */
.harness-detail__search {
  padding: var(--space-4) var(--space-7);
}

.harness-detail__missing {
  padding: var(--space-8) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-md);
}

/* 编辑弹层的 body 没有内边距（见 BottomSheet），调用方自己补；字段用共享
   form-controls 原语，这里只给弹层内容留白。 */
.harness-detail__form {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
}
</style>
