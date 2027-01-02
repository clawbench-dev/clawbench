<template>
  <aside class="wf-inspector">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <Bot :size="14" />
        {{ t('workflow.node.typeAgent') }}
      </span>
      <button class="wf-inspector-delete" :title="t('workflow.node.delete')" @click="$emit('delete')">
        <Trash2 :size="14" />
      </button>
    </div>

    <div v-if="runStatus && runStatus !== 'pending'" class="wf-inspector-run" :data-tone="runStatusTone(runStatus)">
      {{ t('workflow.node.runStatusJoin', { label: t('workflow.node.runStatus'), status: t(`workflow.status.${runStatusKey(runStatus)}`) }) }}
    </div>

    <div class="wf-inspector-tabs">
      <SegmentedTabs
        :model-value="activeTab"
        :options="tabs"
        @update:model-value="(v: string) => (tab = v as NodeInspectorTab)"
      />
    </div>

    <template v-if="activeTab === 'exec'">
      <!-- 快照页的执行记录：一次执行一张卡片，正文是这一次的最终交接内容
           （默认收起、点展开看全文），点「进入会话」进那一次执行的节点会话。 -->
      <div class="wf-exec-list" data-role="workflow-node-executions">
        <div v-if="execList.length === 0" class="wf-exec-empty">{{ t('workflow.node.noExecutions') }}</div>
        <div v-for="ex in execList" :key="ex.execId" class="wf-exec-card" :data-exec-id="ex.execId">
          <div class="wf-exec-head">
            <span class="wf-exec-dot" :data-tone="runStatusTone(viewOf(ex).status)"></span>
            <span class="wf-exec-round">
              {{ t('workflow.run.round', { n: viewOf(ex).round }) }}
              <template v-if="viewOf(ex).attempt">· {{ t('workflow.run.roundAttempt', { n: viewOf(ex).attempt }) }}</template>
            </span>
            <span class="wf-exec-status">{{ t(`workflow.status.${runStatusKey(viewOf(ex).status)}`) }}</span>
            <span class="wf-exec-time">{{ formatRelativeTime(ex.startedAt) }}</span>
          </div>
          <div v-if="ex.output" class="wf-exec-output">
            <div
              class="wf-exec-md markdown-body"
              :class="{ 'is-collapsed': isExecCollapsed(ex) }"
              v-html="outputHtml(ex.output)"
            ></div>
          </div>
          <div
            v-if="viewOf(ex).error"
            class="wf-exec-error"
            :class="{ 'is-collapsed': isExecErrorCollapsed(ex) }"
          >{{ pauseReasonText(viewOf(ex).error, t).text }}</div>
          <button
            v-if="isExecFoldable(ex)"
            type="button"
            class="wf-exec-fold"
            data-action="workflow-toggle-exec"
            :aria-expanded="expandedExecs.has(ex.execId)"
            @click="toggleExec(ex.execId)"
          >
            <span>{{ expandedExecs.has(ex.execId) ? t('workflow.run.collapseOutput') : t('workflow.run.expandOutput') }}</span>
            <ChevronUp v-if="expandedExecs.has(ex.execId)" :size="12" />
            <ChevronDown v-else :size="12" />
          </button>
          <button
            type="button"
            class="wf-exec-go"
            data-action="workflow-open-execution"
            :disabled="!ex.sessionId"
            v-tip="ex.sessionId ? t('workflow.node.openExecution') : t('workflow.node.executionNoSession')"
            @click="emit('open-exec', ex)"
          >
            {{ t('workflow.run.openNode') }}
            <ArrowUpRight :size="13" />
          </button>
        </div>
      </div>
    </template>

    <template v-else-if="activeTab === 'basic'">
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.name') }}</label>
        <input v-model="node.name" class="form-input wf-input" :disabled="readonly" :placeholder="t('workflow.node.namePlaceholder')" />
      </div>

      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.agent') }} <span class="wf-required">*</span></label>
        <MenuSelect
          ref="agentSelectRef"
          :model-value="node.agentId || ''"
          :options="agentOptions"
          :match-trigger-width="true"
          :disabled="readonly"
          :placeholder="t('workflow.node.selectAgent')"
          @update:model-value="onAgentChange"
        >
          <template #trigger="{ label }">
            <span class="wf-agent-option">
              <AgentIcon v-if="node.agentId" :backend="getAgentBackend(node.agentId)" :name="label" size="sm" />
              <span class="menu-select-label">{{ label }}</span>
            </span>
          </template>
          <template #options>
            <button
              v-for="a in agentOptions"
              :key="a.value"
              type="button"
              class="menu-select-item"
              :class="{ active: a.value === (node.agentId || '') }"
              :title="a.label"
              @click="onAgentPick(a.value)"
            >
              <span class="wf-agent-option">
                <AgentIcon :backend="getAgentBackend(a.value)" :name="a.label" size="sm" />
                <span class="menu-select-item-label">{{ a.label }}</span>
              </span>
              <Check v-if="a.value === (node.agentId || '')" class="menu-select-item-check" :size="14" />
            </button>
          </template>
        </MenuSelect>
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.prompt') }} <span class="wf-required">*</span></label>
        <!-- 默认渲染 Markdown；点它开抽屉编辑（CodeMirror 的 Markdown 语法高亮）。 -->
        <div
          class="wf-code-preview wf-prompt-preview"
          :class="{ 'is-disabled': readonly }"
          role="button"
          tabindex="0"
          :title="t('workflow.node.promptEditTitle')"
          :aria-label="t('workflow.node.promptEditTitle')"
          data-role="workflow-prompt-preview"
          @click="openPromptEditor"
          @keydown.enter.prevent="openPromptEditor"
          @keydown.space.prevent="openPromptEditor"
        >
          <div v-if="!node.prompt" class="wf-prompt-empty">{{ t('workflow.node.promptClickToEdit') }}</div>
          <!-- eslint-disable-next-line vue/no-v-html -->
          <div v-else class="markdown-body wf-prompt-md" v-html="promptHtml"></div>
        </div>
      </div>

      <!-- 开关行：标签（+ 问号说明）在左、开关在右；说明收进问号里，不占一行。 -->
      <div class="wf-switch-row">
        <span class="wf-switch-label">
          {{ t('workflow.node.allowQuestion') }}
          <FieldHelp :text="t('workflow.node.allowQuestionHint')" />
        </span>
        <SwitchControl
          :model-value="node.allowQuestion !== false"
          :disabled="readonly"
          data-role="workflow-allow-question"
          @update:model-value="(v) => (node.allowQuestion = v)"
        />
      </div>

      <div class="wf-switch-row">
        <span class="wf-switch-label">
          {{ t('workflow.node.confirmBeforeHandoff') }}
          <FieldHelp :text="t('workflow.node.confirmBeforeHandoffHint')" />
        </span>
        <SwitchControl
          :model-value="node.confirmBeforeHandoff === true"
          :disabled="readonly"
          data-role="workflow-confirm-before-handoff"
          @update:model-value="(v) => (node.confirmBeforeHandoff = v)"
        />
      </div>
    </template>

    <template v-else>
      <!-- 能力：一块独立的视觉区域，而不是和别的标签平铺在一堆行里 -->
      <section class="wf-cap-card">
        <div class="wf-cap-card-title">{{ t('workflow.node.capabilities') }}</div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.mcpAgentSection') }}</span>
          <span class="wf-cap-value" :title="mcpSummary">{{ mcpSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="!agentRef" @click="mcpDrawerOpen = true">{{ capActionLabel }}</button>
        </div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.skillsAgentSection') }}</span>
          <span class="wf-cap-value" :title="skillsSummary">{{ skillsSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="!agentRef" @click="skillsDrawerOpen = true">{{ capActionLabel }}</button>
        </div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.kbAgentSection') }}</span>
          <span class="wf-cap-value" :title="kbSummary">{{ kbSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="!agentRef || kbUnsupported" @click="kbDrawerOpen = true">{{ capActionLabel }}</button>
        </div>
      </section>

      <!-- 通用执行设置 -->
      <div class="wf-section-title">{{ t('workflow.node.execSection') }}</div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.model') }}</label>
        <DefaultableSelect
          :model-value="node.model || ''"
          :options="modelOptions"
          :default-label="defaultModelLabel"
          :disabled="readonly || !node.agentId"
          @update:model-value="(v: string) => (node.model = v)"
        />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.thinkingEffort') }}</label>
        <DefaultableSelect
          :model-value="node.thinkingEffort || ''"
          :options="thinkingOptions"
          :default-label="defaultEffortLabel"
          :disabled="readonly || !node.agentId"
          @update:model-value="(v: string) => (node.thinkingEffort = v)"
        />
      </div>
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.mode') }}</label>
        <DefaultableSelect
          :model-value="node.modeId || ''"
          :options="modeOptions"
          :default-label="defaultModeLabel"
          :disabled="readonly || !node.agentId"
          @update:model-value="(v: string) => (node.modeId = v)"
        />
      </div>
      <div class="wf-grid-2">
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.timeoutSec') }}</label>
          <input
            :value="timeoutValue"
            type="number"
            class="form-input wf-input"
            min="60"
            max="7200"
            :placeholder="timeoutPlaceholder"
            :disabled="readonly"
            @input="onTimeoutInput(($event.target as HTMLInputElement).value)"
          />
        </div>
      </div>
    </template>

    <AgentMCPDrawer :open="mcpDrawerOpen" :agent="agentRef as any" :readonly="readonly" @close="mcpDrawerOpen = false" />
    <AgentSkillsDrawer
      :open="skillsDrawerOpen"
      :readonly="readonly"
      :builtin="skillBuiltin"
      :others="skillRows"
      :project-path="skillsProjectPath"
      :loaded="skillsLoaded"
      :loading="skillsLoading"
      :saving="skillsSaving"
      :error="skillsError"
      :selected-count="skillsSelectedCount"
      @close="skillsDrawerOpen = false"
      @toggle="toggleSkill"
    />
    <AgentKBDrawer
      :open="kbDrawerOpen"
      :readonly="readonly"
      :rows="kbRows"
      :project-path="kbProjectPath"
      :loaded="kbLoaded"
      :loading="kbLoading"
      :saving="kbSaving"
      :error="kbError"
      :selected-count="kbSelectedCount"
      @close="kbDrawerOpen = false"
      @toggle="toggleKb"
      @bulk="bulkKb"
    />

    <CodeEditorModal
      ref="promptEditorRef"
      :open="promptEditorOpen"
      :title="t('workflow.node.promptEditTitle')"
      :model-value="node.prompt || ''"
      language="markdown"
      :placeholder="t('workflow.node.promptClickToEdit')"
      @close="promptEditorOpen = false"
      @save="(v: string) => (node.prompt = v)"
    >
      <!-- 抽屉开着时面板被盖住，变量清单跟着进抽屉：贴在编辑区下方，往光标处插。 -->
      <template #below>
        <PromptVarList
          class="wf-var-card-in-drawer"
          :label="t('workflow.node.vars')"
          :rows="promptVars"
          :disabled="readonly"
          @insert="(token: string) => promptEditorRef?.insertText(token)"
          @help="openVarHelp"
        />
      </template>
    </CodeEditorModal>

    <PromptVarHelpDialog :open="varHelpOpen" :row="varHelpRow" @close="varHelpOpen = false" />
  </aside>
</template>

<script setup lang="ts">
/**
 * Right-hand panel for the selected node.
 *
 * Edits the node's `data` object in place (the canvas owns the nodes array and
 * tracks dirtiness from a deep watch), so there is no local copy that can drift
 * from what is drawn.
 */
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowUpRight, Bot, Check, ChevronDown, ChevronUp, Trash2 } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'
import SwitchControl from '@/components/common/SwitchControl.vue'
import DefaultableSelect from './DefaultableSelect.vue'
import FieldHelp from './FieldHelp.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import CodeEditorModal from '@/components/common/CodeEditorModal.vue'
import PromptVarList, { type PromptVarRow } from './PromptVarList.vue'
import PromptVarHelpDialog from './PromptVarHelpDialog.vue'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'
import '@/assets/workflow-inspector.css'
import AgentMCPDrawer from '@/components/settings/AgentMCPDrawer.vue'
import AgentSkillsDrawer from '@/components/settings/AgentSkillsDrawer.vue'
import AgentKBDrawer from '@/components/settings/AgentKBDrawer.vue'
import { useAgents } from '@/composables/useAgents'
import { useAgentSkills } from '@/composables/useAgentSkills'
import { useAgentKb } from '@/composables/useAgentKb'
import { useHostApps } from '@/composables/useHostApps'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { formatRelativeTime } from '@/utils/format'
import { pauseReasonText } from '@/utils/workflowPauseReason'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import { enabledMcpCount, mcpServersWithApps } from '@/utils/agentCapabilities'
import { runStatusKey, runStatusTone } from './api'
import { isLongOutput, outputHtml } from './outputRender'
import { nodeExecutionView, type NodeExecution } from './nodeChat'
import type { WorkflowRun } from './api'
import type { FlowNodeData } from './graphAdapter'

const props = defineProps<{
  node: FlowNodeData
  /** `{{step:id}}` 变量可引用的前序节点。 */
  prevNodes: Array<{ id: string; name: string }>
  readonly: boolean
  runStatus?: string
  /** 流程默认单步超时（秒）；节点留空时用它。0 = 未配，按 1800。 */
  defaultTimeoutSec?: number
  /**
   * 快照页：这一步在打开的那条运行里的全部执行记录（按发生先后）。
   * 传了才出现「执行记录」页签；编辑页不传（undefined）。
   */
  executions?: NodeExecution[]
  /** 快照页：打开的那条运行（已取消运行的残留 paused 行按「已取消」显示）。 */
  execRun?: WorkflowRun | null
}>()

const emit = defineEmits<{ delete: []; 'open-exec': [exec: NodeExecution] }>()

const { t } = useI18n()

// 单步超时：空 = 跟随流程默认（画布头部齿轮里的「默认单步超时」），
// 填了才写进节点自己的 timeoutSec。
const timeoutValue = computed(() => (props.node.timeoutSec && props.node.timeoutSec > 0 ? props.node.timeoutSec : ''))
const timeoutPlaceholder = computed(() => String(props.defaultTimeoutSec || 1800))
function onTimeoutInput(v: string) {
  const n = Number(v)
  props.node.timeoutSec = v.trim() === '' || !Number.isFinite(n) || n <= 0 ? 0 : Math.round(n)
}
const {
  selectableAgents,
  getAgentModels,
  getAgentBackend,
  getAgent,
  getAgentThinkingEffortLevelsIncludingACP,
  getAgentAvailableModes,
  getDefaultModelId,
  getEffectiveThinkingEffortForModel,
  getEffectiveModeId,
} = useAgents()
const { getServerValue } = useSettingsConfig()

type NodeInspectorTab = 'basic' | 'advanced' | 'exec'

/**
 * 页签：基础 / 高级（编辑页与快照页都有），快照页多一个「执行记录（N）」。
 * 快照页点开节点默认停在执行记录——从快照页点节点多半是想看这一步跑了几次。
 * 切换节点时页签保持不动，可以连着看几个节点的执行记录。
 */
const tab = ref<NodeInspectorTab>(props.executions ? 'exec' : 'basic')
/** 实际生效的页签：没有执行记录（编辑页）时即使 tab 是 exec 也退回基础页。 */
const activeTab = computed<NodeInspectorTab>(() => (tab.value === 'exec' && !props.executions ? 'basic' : tab.value))
/** 执行记录列表（模板里用非空数组，省得每处都判空）。 */
const execList = computed(() => props.executions ?? [])
const tabs = computed(() => [
  { value: 'basic', label: t('workflow.node.basicTab') },
  { value: 'advanced', label: t('workflow.node.advancedTab') },
  ...(props.executions
    ? [{ value: 'exec', label: t('workflow.node.executions', { n: props.executions.length }) }]
    : []),
])

/** 执行记录卡片的展开状态（按执行 id 记，切换节点 / 刷新不丢）。 */
const expandedExecs = ref(new Set<string>())

function toggleExec(execId: string) {
  const next = new Set(expandedExecs.value)
  if (next.has(execId)) next.delete(execId)
  else next.add(execId)
  expandedExecs.value = next
}

/** 一次执行的展示口径（已取消归一化 + 同轮多次的「第 N 次」），见 nodeChat.nodeExecutionView。 */
function viewOf(ex: NodeExecution) {
  return nodeExecutionView(props.execRun, ex, execList.value)
}

/** 折叠条在长产出或长错误时出现（同概览时间轴 isFoldable）。 */
function isExecFoldable(ex: NodeExecution): boolean {
  const v = viewOf(ex)
  return isLongOutput(ex.output || '') || isLongOutput(v.error)
}

/** 这次执行的长正文（产出或错误）默认收起；短内容直接平铺，不给「展开」。 */
function isExecCollapsed(ex: NodeExecution): boolean {
  return isExecFoldable(ex) && !expandedExecs.value.has(ex.execId)
}

function isExecErrorCollapsed(ex: NodeExecution): boolean {
  return isLongOutput(viewOf(ex).error) && !expandedExecs.value.has(ex.execId)
}

const agentRef = computed(() => (props.node.agentId ? getAgent(props.node.agentId) ?? null : null))

/**
 * 三个「默认」字段当前实际用的值 —— 追问过「光写默认看不出现在是什么」，
 * 所以默认选项和触发器上都把专家的实际默认值写出来。
 */
const defaultModelLabel = computed(() => {
  if (!props.node.agentId) return ''
  const id = getDefaultModelId(props.node.agentId)
  const m = getAgentModels(props.node.agentId).find((x) => x.id === id)
  return m?.name || id || ''
})
const defaultEffortLabel = computed(() => {
  if (!props.node.agentId) return ''
  const id = getEffectiveThinkingEffortForModel(props.node.agentId)
  return id ? effortDisplayName({ id }) : ''
})
const defaultModeLabel = computed(() => {
  if (!props.node.agentId) return ''
  const id = getEffectiveModeId(props.node.agentId)
  const m = getAgentAvailableModes(props.node.agentId).find((x) => x.id === id)
  return id ? modeDisplayName(m ?? { id }) : ''
})

const thinkingOptions = computed(() => {
  const levels = props.node.agentId ? getAgentThinkingEffortLevelsIncludingACP(props.node.agentId) : []
  return levels.map((l) => ({ value: l, label: effortDisplayName({ id: l }) }))
})
const modeOptions = computed(() => {
  const modes = props.node.agentId ? getAgentAvailableModes(props.node.agentId) : []
  return modes.map((m) => ({ value: m.id, label: modeDisplayName(m) }))
})

const mcpDrawerOpen = ref(false)
const skillsDrawerOpen = ref(false)
const kbDrawerOpen = ref(false)
/** 只读（快照页 / 应用托管流程）时三行能力仍然能点开看，但只能看不能改。 */
const capActionLabel = computed(() =>
  props.readonly ? t('workflow.node.view') : t('workflow.node.configure'),
)
const hostApps = useHostApps()
// 候选服务清单与设置页同一口径：内置 + 全局 + 这个智能体能看到的应用服务。
const mcpServers = computed(() =>
  mcpServersWithApps(getServerValue('mcp.servers'), hostApps.apps.value ?? [], agentRef.value?.sourceApp),
)
const mcpSummary = computed(() => {
  const a = agentRef.value
  if (!a) return ''
  if (a.mcpUnsupportedBackend === true) return t('settings.items.agentCapabilityMcpUnsupported')
  return t('settings.items.mcpAgentCount', {
    enabled: enabledMcpCount(a, mcpServers.value),
    total: mcpServers.value.length,
  })
})

const {
  builtin: skillBuiltin,
  rows: skillRows,
  projectPath: skillsProjectPath,
  loaded: skillsLoaded,
  loading: skillsLoading,
  saving: skillsSaving,
  error: skillsError,
  selectedCount: skillsSelectedCount,
  toggle: toggleSkill,
} = useAgentSkills(agentRef)
const skillsSummary = computed(() => {
  if (skillsLoading.value) return t('settings.items.agentCapabilitySkillsLoading')
  if (!skillsLoaded.value) return ''
  return t('settings.items.agentCapabilitySkills', {
    selected: skillsSelectedCount.value,
    total: skillRows.value.length,
  })
})

// 知识库清单与设置页同一口径：能力行要显示「已启用 N / M」，所以不等抽屉
// 打开就拉（useAgentKb 在 agent 变化时自己会加载）。
const {
  rows: kbRows,
  projectPath: kbProjectPath,
  loaded: kbLoaded,
  loading: kbLoading,
  saving: kbSaving,
  error: kbError,
  selectedCount: kbSelectedCount,
  toggle: toggleKb,
  bulk: bulkKb,
} = useAgentKb(agentRef)

// 知识库走内置 MCP 服务，后端挂不上 MCP 时清单不生效（照设置页一样置灰）。
const kbUnsupported = computed(() => agentRef.value?.mcpUnsupportedBackend === true)

const kbSummary = computed(() => {
  if (kbUnsupported.value) return t('settings.items.kbAgentUnsupported')
  if (kbLoading.value) return t('settings.items.agentCapabilitySkillsLoading')
  if (!kbLoaded.value) return ''
  return t('settings.items.kbAgentCount', {
    selected: kbSelectedCount.value,
    total: kbRows.value.length,
  })
})

const INPUT_VAR_LABEL = '{{input}}'
const PREV_VAR_LABEL = '{{prev}}'
const NOW_VAR_LABEL = '{{now}}'
const ROUND_VAR_LABEL = '{{round}}'
const TRIGGER_VAR_LABEL = '{{trigger}}'
const PROJECT_VAR_LABEL = '{{project.path}}'

// ── 变量说明弹窗（点变量清单任意一行打开） ──
const varHelpOpen = ref(false)
const varHelpRow = ref<PromptVarRow | null>(null)

function openVarHelp(row: PromptVarRow) {
  varHelpRow.value = row
  varHelpOpen.value = true
}

// ── 提示词编辑（独立抽屉：Markdown 语法高亮） ──
const promptEditorOpen = ref(false)
const promptEditorRef = ref<{ insertText: (text: string) => void } | null>(null)

/** 提示词预览：渲染成 Markdown（跳过文件路径等增强，只做展示渲染）。 */
const promptHtml = computed(() =>
  props.node.prompt ? renderMarkdownHtml(props.node.prompt, { skipEnhancements: true }) : '',
)

function openPromptEditor() {
  if (props.readonly) return
  promptEditorOpen.value = true
}

const agentSelectRef = ref<{ close: () => void } | null>(null)

const agentOptions = computed(() =>
  (selectableAgents.value as Array<{ id: string; name: string }>).map((a) => ({ value: a.id, label: a.name })),
)

const modelOptions = computed(() => {
  if (!props.node.agentId) return []
  const models = getAgentModels(props.node.agentId) as Array<{ id: string; name: string }>
  return models.map((m) => ({ value: m.id, label: m.name }))
})

/**
 * 变量清单：本次输入 / 上一步产出 / 每个前序节点 / 当前时间 / 第几轮 / 触发方式，
 * 同一种行。「已用到」直接从提示词里比对，用到的行打勾。
 */
const promptVars = computed((): PromptVarRow[] => {
  const text = props.node.prompt || ''
  const rows: PromptVarRow[] = [
    {
      kind: 'input',
      token: INPUT_VAR_LABEL,
      desc: t('workflow.node.varInputDesc'),
      hint: t('workflow.node.varInputHint'),
      used: text.includes(INPUT_VAR_LABEL),
    },
    {
      kind: 'prev',
      token: PREV_VAR_LABEL,
      desc: t('workflow.node.varPrevDesc'),
      hint: t('workflow.node.varPrevHint'),
      used: text.includes(PREV_VAR_LABEL),
    },
  ]
  for (const n of props.prevNodes) {
    const token = `{{step:${n.id}}}`
    rows.push({
      kind: 'step',
      token,
      name: n.name,
      desc: t('workflow.node.varStepDesc', { name: n.name }),
      hint: t('workflow.node.varStepTitle', { hint: t('workflow.node.varStepHint'), name: n.name }),
      used: text.includes(token),
    })
  }
  rows.push(
    {
      kind: 'now',
      token: NOW_VAR_LABEL,
      desc: t('workflow.node.varNowDesc'),
      hint: t('workflow.node.varNowHint'),
      used: text.includes(NOW_VAR_LABEL),
    },
    {
      kind: 'round',
      token: ROUND_VAR_LABEL,
      desc: t('workflow.node.varRoundDesc'),
      hint: t('workflow.node.varRoundHint'),
      used: text.includes(ROUND_VAR_LABEL),
    },
    {
      kind: 'trigger',
      token: TRIGGER_VAR_LABEL,
      desc: t('workflow.node.varTriggerDesc'),
      hint: t('workflow.node.varTriggerHint'),
      used: text.includes(TRIGGER_VAR_LABEL),
    },
    {
      kind: 'project',
      token: PROJECT_VAR_LABEL,
      desc: t('workflow.node.varProjectDesc'),
      hint: t('workflow.node.varProjectHint'),
      used: text.includes(PROJECT_VAR_LABEL),
    },
  )
  return rows
})

function onAgentPick(v: string) {
  agentSelectRef.value?.close()
  if (v === (props.node.agentId || '')) return
  onAgentChange(v)
}

function onAgentChange(v: unknown) {
  props.node.agentId = String(v)
  // A model / effort / mode belongs to its agent; keeping the old id would
  // silently pin values the new agent does not have.
  props.node.model = ''
  props.node.thinkingEffort = ''
  props.node.modeId = ''
}

</script>

<style scoped>
/* .wf-inspector / -head / -title / -delete / .wf-hint / .wf-switch-row live in
   assets/workflow-inspector.css (global) — shared by all three right-hand panels. */

.wf-inspector-tabs {
  flex: none;
}

.wf-inspector-tabs :deep(.segmented-tabs) {
  display: flex;
}

.wf-inspector-tabs :deep(.segmented-tab) {
  flex: 1;
  font-size: var(--font-size-sm);
}

/* 能力是一块独立的视觉区域：浅底 + 描边 + 内边距，里面的行与表单控件同字号。 */
.wf-cap-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
}

.wf-cap-card-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.wf-cap-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

.wf-cap-text {
  flex: 0 1 auto;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-cap-value {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 与输入框 / 下拉框同一量级：同高、同圆角、同字号 */
.wf-cap-btn {
  flex: none;
  height: auto;
  padding: calc(4 * var(--dp)) var(--space-4);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}

.wf-cap-btn:hover:not(:disabled) {
  color: var(--text-primary);
  border-color: var(--accent-color);
}

.wf-agent-option {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
}

.wf-inspector-run {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-inspector-run[data-tone='running'],
.wf-inspector-run[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
}

.wf-inspector-run[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
}

/* ── 快照页「执行记录」页签：一次执行一张卡片（正文是这次执行的最终交接内容） ── */
.wf-exec-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  flex: none;
}

.wf-exec-empty {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  padding: calc(4 * var(--dp)) 0;
}

.wf-exec-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  min-width: 0;
}

.wf-exec-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  font-size: var(--font-size-xs);
}

.wf-exec-dot {
  flex: none;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
}

.wf-exec-dot[data-tone='running'],
.wf-exec-dot[data-tone='waiting'] {
  background: var(--color-warning, #e08a00);
}

.wf-exec-dot[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-exec-round {
  flex: none;
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-exec-status {
  flex: none;
  color: var(--text-secondary);
}

.wf-exec-time {
  margin-left: auto;
  flex: none;
  color: var(--text-muted);
}

/* 复用全局 .markdown-body 的排版，去掉它作为页面根节点的那套几何；
   长词折行，免得一条长路径把面板撑宽。 */
.wf-exec-md {
  max-width: none;
  width: auto;
  margin: 0;
  padding: 0;
  overflow: visible;
  overflow-wrap: anywhere;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: 1.45;
}

.wf-exec-md > :first-child {
  margin-top: 0;
}

.wf-exec-md > :last-child {
  margin-bottom: 0;
}

/* 折叠态：只露 3 行，点底部「展开」看全文。 */
.wf-exec-md.is-collapsed {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
  overflow: hidden;
}

.wf-exec-error {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  white-space: pre-wrap;
  overflow-wrap: anywhere;
}

/* 长错误同样折叠（同概览时间轴的 .wf-structure-row-error.is-collapsed）。 */
.wf-exec-error.is-collapsed {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 3;
  overflow: hidden;
}

/* 卡片底部的「展开 / 收起」，同概览时间轴那条折叠条的口径。 */
.wf-exec-fold {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  width: 100%;
  padding: var(--space-2) 0;
  border: none;
  border-top: 1px solid color-mix(in srgb, var(--text-muted) 32%, var(--border-color));
  background: none;
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  cursor: pointer;
}

.wf-exec-fold:hover {
  color: var(--text-secondary);
}

.wf-exec-fold:focus-visible {
  outline: 2px solid var(--accent-color);
  outline-offset: -2px;
}

/* 「进入会话」：卡片右下角的描边按钮（图标跟着文字，带小跳转箭头）。 */
.wf-exec-go {
  align-self: flex-end;
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  padding: calc(3 * var(--dp)) var(--space-3);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-secondary);
  font-size: var(--font-size-xs);
  cursor: pointer;
}

.wf-exec-go:hover:not(:disabled) {
  color: var(--accent-color);
  border-color: var(--accent-color);
}

.wf-exec-go:disabled {
  cursor: default;
  opacity: 0.45;
}

/* .wf-field / .wf-label live in assets/workflow-inspector.css (global). */
.wf-grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
}

.wf-required {
  color: var(--color-danger, #d33);
}

/* .wf-input 的外观归全局 form-controls.css（.form-input），这里不留任何外观声明。 */

/* 只读代码预览：点开弹窗编辑。外观与输入框同边同圆角，悬停给出可点的提示。 */
.wf-code-preview {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
  cursor: pointer;
  max-height: calc(360 * var(--dp));
  overflow-y: auto;
}

.wf-code-preview:hover,
.wf-code-preview:focus-visible {
  border-color: var(--accent-color);
  outline: none;
}

/* 只读（运行中 / 应用提供）：仍然是预览，但不给「能点开」的假象。 */
.wf-code-preview.is-disabled {
  cursor: default;
}

.wf-code-preview.is-disabled:hover {
  border-color: var(--border-color);
}

/* 编辑器自己的边框去掉：外层 .wf-code-preview 已经是那个框 */
.wf-code-preview :deep(.cm-editor) {
  max-height: none;
  border: none;
  border-radius: 0;
}

.wf-code-preview :deep(.cm-content) {
  min-height: calc(70 * var(--dp));
}

/* ── 提示词预览：默认渲染成 Markdown，点开抽屉编辑 ── */
.wf-prompt-preview {
  padding: var(--space-3) var(--space-4);
  min-height: calc(180 * var(--dp));
  /* 预览里可以滚，但不要把点击事件吞掉（点任意处都是打开抽屉） */
  cursor: pointer;
}

/* 复用全局 .markdown-body 的排版，但去掉它作为面板根节点的那套几何
   （flex:1 / max-width / 自己的滚动）；这里只是表单里的一个小窗口。 */
.wf-prompt-md {
  flex: none;
  max-width: none;
  margin: 0;
  padding: 0;
  width: auto;
  overflow: visible;
  font-size: var(--font-size-sm);
}

.wf-prompt-md > :first-child {
  margin-top: 0;
}

.wf-prompt-md > :last-child {
  margin-bottom: 0;
}

.wf-var-card-in-drawer {
  margin-top: var(--space-3);
}

.wf-prompt-empty {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.wf-section-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}
</style>
