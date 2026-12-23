<template>
  <aside class="wf-inspector">
    <div class="wf-inspector-head">
      <span class="wf-inspector-title">
        <component :is="node.type === 'script' ? TerminalSquare : Bot" :size="14" />
        {{ node.type === 'script' ? t('workflow.node.typeScript') : t('workflow.node.typeAgent') }}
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
        :model-value="tab"
        :options="[
          { value: 'basic', label: t('workflow.node.basicTab') },
          { value: 'advanced', label: t('workflow.node.advancedTab') },
        ]"
        @update:model-value="(v: string) => (tab = v as 'basic' | 'advanced')"
      />
    </div>

    <template v-if="tab === 'basic'">
      <div class="wf-field">
        <label class="wf-label">{{ t('workflow.node.name') }}</label>
        <input v-model="node.name" class="wf-input" :disabled="readonly" :placeholder="t('workflow.node.namePlaceholder')" />
      </div>

      <template v-if="node.type === 'agent'">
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
          <div v-if="promptVars.length" class="wf-prompt-vars">
            <span
              v-for="v in promptVars"
              :key="v.token"
              class="wf-var-chip"
              :title="v.hint"
            >{{ v.token }}</span>
          </div>
          <div class="wf-var-bar">
            <span class="wf-var-hint">{{ t('workflow.node.vars') }}</span>
            <button
              type="button"
              class="wf-var-btn"
              :disabled="readonly"
              :title="t('workflow.node.varInputHint')"
              @click="insertVar('{{input}}')"
            >{{ INPUT_VAR_LABEL }}</button>
            <button
              type="button"
              class="wf-var-btn"
              :disabled="readonly"
              :title="t('workflow.node.varPrevHint')"
              @click="insertVar('{{prev}}')"
            >{{ PREV_VAR_LABEL }}</button>
            <MenuSelect
              v-if="prevNodeOptions.length"
              :model-value="''"
              :options="prevNodeOptions"
              :match-trigger-width="true"
              :disabled="readonly"
              :placeholder="t('workflow.node.insertStepVar')"
              :trigger-title="t('workflow.node.varStepHint')"
              @update:model-value="(v: unknown) => insertStepVar(String(v))"
            />
            <span class="wf-var-tip" :title="t('workflow.node.varStepHint')">?</span>
          </div>
        </div>

        <label class="wf-switch-row">
          <span class="wf-switch">
            <input v-model="node.allowQuestion" type="checkbox" :disabled="readonly" />
            <span class="wf-switch-track"></span>
          </span>
          <span class="wf-switch-label">{{ t('workflow.node.allowQuestion') }}</span>
        </label>
        <p class="wf-hint">{{ t('workflow.node.allowQuestionHint') }}</p>
      </template>

      <template v-else>
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.scriptLanguage') }} <span class="wf-required">*</span></label>
          <!-- 设置页那套分段控件：选中项实心主题色 + 白字；`align-self` 让它按文字宽收紧，
               不要被 .wf-field 的 column 布局拉成整行（设计指南：.seg 不是页头小页签）。 -->
          <div class="seg wf-seg">
            <button
              type="button"
              class="seg-btn"
              :class="{ active: (node.scriptLanguage || 'shell') === 'shell' }"
              :disabled="readonly"
              data-action="workflow-script-lang-shell"
              @click="node.scriptLanguage = 'shell'"
            >Shell</button>
            <button
              type="button"
              class="seg-btn"
              :class="{ active: node.scriptLanguage === 'python' }"
              :disabled="readonly"
              data-action="workflow-script-lang-python"
              @click="node.scriptLanguage = 'python'"
            >Python</button>
          </div>
        </div>
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.script') }} <span class="wf-required">*</span></label>
          <!-- 只读的代码预览：点它开独立弹窗编辑（复用 TaskScriptEditor / CodeEditorModal）。 -->
          <div
            class="wf-code-preview"
            :class="{ 'is-disabled': readonly }"
            role="button"
            tabindex="0"
            :title="t('workflow.node.scriptEditTitle')"
            :aria-label="t('workflow.node.scriptEditTitle')"
            data-role="workflow-script-preview"
            @click="openScriptEditor"
            @keydown.enter.prevent="openScriptEditor"
            @keydown.space.prevent="openScriptEditor"
          >
            <TaskScriptEditor
              :model-value="node.script || ''"
              :language="scriptEditorLanguage"
              :placeholder="t('workflow.node.scriptClickToEdit')"
              disabled
            />
          </div>
          <p class="wf-hint wf-hint-warn">{{ t('workflow.node.scriptWarning') }}</p>
        </div>
      </template>
    </template>

    <template v-else>
      <!-- 能力：一块独立的视觉区域，而不是和别的标签平铺在一堆行里 -->
      <section v-if="node.type === 'agent'" class="wf-cap-card">
        <div class="wf-cap-card-title">{{ t('workflow.node.capabilities') }}</div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.mcpAgentSection') }}</span>
          <span class="wf-cap-value" :title="mcpSummary">{{ mcpSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="readonly || !agentRef" @click="mcpDrawerOpen = true">{{ t('workflow.node.configure') }}</button>
        </div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.skillsAgentSection') }}</span>
          <span class="wf-cap-value" :title="skillsSummary">{{ skillsSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="readonly || !agentRef" @click="skillsDrawerOpen = true">{{ t('workflow.node.configure') }}</button>
        </div>
        <div class="wf-cap-row">
          <span class="wf-cap-text">{{ t('settings.items.kbAgentSection') }}</span>
          <span class="wf-cap-value" :title="kbSummary">{{ kbSummary || '—' }}</span>
          <button type="button" class="fbtn wf-cap-btn" :disabled="readonly || !agentRef || kbUnsupported" @click="kbDrawerOpen = true">{{ t('workflow.node.configure') }}</button>
        </div>
      </section>

      <!-- 通用执行设置 -->
      <div class="wf-section-title">{{ t('workflow.node.execSection') }}</div>
      <div class="wf-grid-2">
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.timeoutSec') }}</label>
          <input v-model.number="node.timeoutSec" type="number" class="wf-input" min="60" max="7200" :disabled="readonly" />
        </div>
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.maxRetries') }}</label>
          <input v-model.number="node.maxRetries" type="number" class="wf-input" min="0" max="5" :disabled="readonly" />
        </div>
        <div class="wf-field">
          <label class="wf-label">{{ t('workflow.node.retryDelaySec') }}</label>
          <input v-model.number="node.retryDelaySec" type="number" class="wf-input" min="0" max="60" :disabled="readonly" />
        </div>
      </div>

      <!-- 确认点（只对 agent 节点） -->
      <template v-if="node.type === 'agent'">
        <label class="wf-switch-row wf-switch-row-section">
          <span class="wf-switch">
            <input v-model="node.confirm.enabled" type="checkbox" :disabled="readonly" />
            <span class="wf-switch-track"></span>
          </span>
          <span class="wf-switch-label">{{ t('workflow.node.confirm') }}</span>
        </label>
        <template v-if="node.confirm.enabled">
          <div class="wf-field">
            <label class="wf-label">{{ t('workflow.node.rejectTo') }}</label>
            <MenuSelect
              :model-value="node.confirm.rejectTo || ''"
              :options="rejectTargetOptions"
              :match-trigger-width="true"
              :disabled="readonly"
              :placeholder="t('workflow.node.rejectToPlaceholder')"
              @update:model-value="(v: unknown) => (node.confirm.rejectTo = String(v))"
            />          </div>
          <div class="wf-field">
            <label class="wf-label">{{ t('workflow.node.maxReworks') }}</label>
            <input v-model.number="node.confirm.maxReworks" type="number" class="wf-input" min="0" max="5" :disabled="readonly" />
          </div>
        </template>
      </template>
    </template>

    <AgentMCPDrawer :open="mcpDrawerOpen" :agent="agentRef as any" @close="mcpDrawerOpen = false" />
    <AgentSkillsDrawer
      :open="skillsDrawerOpen"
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
      :open="scriptEditorOpen"
      :title="t('workflow.node.scriptEditTitle')"
      :model-value="node.script || ''"
      :language="scriptEditorLanguage"
      @close="scriptEditorOpen = false"
      @save="(v: string) => (node.script = v)"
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
      <!-- 抽屉开着时面板被盖住，变量按钮得跟着进抽屉：往编辑区光标处插。 -->
      <template #toolbar>
        <div class="wf-var-bar wf-var-bar-in-drawer">
          <span class="wf-var-hint">{{ t('workflow.node.vars') }}</span>
          <button type="button" class="wf-var-btn" :title="t('workflow.node.varInputHint')" @click="promptEditorRef?.insertText(INPUT_VAR_LABEL)">{{ INPUT_VAR_LABEL }}</button>
          <button type="button" class="wf-var-btn" :title="t('workflow.node.varPrevHint')" @click="promptEditorRef?.insertText(PREV_VAR_LABEL)">{{ PREV_VAR_LABEL }}</button>
          <button
            v-for="n in prevNodes"
            :key="n.id"
            type="button"
            class="wf-var-btn"
            :title="t('workflow.node.varStepHint')"
            @click="promptEditorRef?.insertText(`{{step:${n.id}}}`)"
          >step: {{ n.name }}</button>
        </div>
      </template>
    </CodeEditorModal>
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
import { Bot, Check, TerminalSquare, Trash2 } from 'lucide-vue-next'
import MenuSelect from '@/components/common/MenuSelect.vue'
import DefaultableSelect from './DefaultableSelect.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import CodeEditorModal from '@/components/common/CodeEditorModal.vue'
import TaskScriptEditor from '@/components/task/TaskScriptEditor.vue'
import '@/assets/modal-footer-btn.css'
import AgentMCPDrawer from '@/components/settings/AgentMCPDrawer.vue'
import AgentSkillsDrawer from '@/components/settings/AgentSkillsDrawer.vue'
import AgentKBDrawer from '@/components/settings/AgentKBDrawer.vue'
import { useAgents } from '@/composables/useAgents'
import { useAgentSkills } from '@/composables/useAgentSkills'
import { useAgentKb } from '@/composables/useAgentKb'
import { useHostApps } from '@/composables/useHostApps'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { renderMarkdownHtml } from '@/composables/useMarkdownRenderer'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import { enabledMcpCount, mcpServersWithApps } from '@/utils/agentCapabilities'
import { runStatusKey, runStatusTone } from './api'
import type { FlowNodeData } from './graphAdapter'

const props = defineProps<{
  node: FlowNodeData
  /** 上游 agent 节点（打回目标只能从这里选）。 */
  upstreamAgents: Array<{ id: string; name: string }>
  /** `{{step:id}}` 变量可引用的前序节点。 */
  prevNodes: Array<{ id: string; name: string }>
  readonly: boolean
  runStatus?: string
}>()

defineEmits<{ delete: [] }>()

const { t } = useI18n()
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

/** 两个页签：基础（名称 / 专家 / 模型 / 思考深度 / 模式 / 提示词 / 允许提问）与高级（能力 / 执行设置 / 确认点）。 */
const tab = ref<'basic' | 'advanced'>('basic')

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

// ── 脚本编辑（独立弹窗） ──
const scriptEditorOpen = ref(false)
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

/**
 * 变量按钮：有抽屉开着就往抽屉的编辑区光标处插，没开就追加到提示词末尾。
 */
function insertText(text: string) {
  if (promptEditorOpen.value) {
    promptEditorRef.value?.insertText(text)
    return
  }
  props.node.prompt = (props.node.prompt ?? '') + text
}

// 预览用的语言名要和定时任务脚本编辑器同一口径（shell / python 都走 CodeMirror 扩展）。
const scriptEditorLanguage = computed(() => (props.node.scriptLanguage === 'python' ? 'python' : 'shell'))

function openScriptEditor() {
  if (props.readonly) return
  scriptEditorOpen.value = true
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

const rejectTargetOptions = computed(() => props.upstreamAgents.map((n) => ({ value: n.id, label: n.name })))
const prevNodeOptions = computed(() => props.prevNodes.map((n) => ({ value: n.id, label: n.name })))

const promptVars = computed(() => {
  const text = props.node.prompt || ''
  const out: Array<{ token: string; hint: string }> = []
  const seen = new Set<string>()
  const push = (token: string, hint: string) => {
    if (seen.has(token)) return
    seen.add(token)
    out.push({ token, hint })
  }
  if (text.includes(INPUT_VAR_LABEL)) push(INPUT_VAR_LABEL, t('workflow.node.varInputHint'))
  if (text.includes(PREV_VAR_LABEL)) push(PREV_VAR_LABEL, t('workflow.node.varPrevHint'))
  for (const m of text.matchAll(/\{\{step:([^}]+)\}\}/g)) {
    const id = m[1].trim()
    const name = props.prevNodes.find((n) => n.id === id)?.name || id
    push(m[0], t('workflow.node.varStepTitle', { hint: t('workflow.node.varStepHint'), name }))
  }
  return out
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

function insertVar(token: string) {
  insertText(token)
}

function insertStepVar(nodeId: string) {
  insertText(`{{step:${nodeId}}}`)
}

</script>

<style scoped>
.wf-inspector {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
  padding: var(--space-4);
  overflow-y: auto;
  height: 100%;
}

.wf-inspector-head {
  display: flex;
  align-items: center;
  justify-content: space-between;
}

.wf-inspector-title {
  display: inline-flex;
  align-items: center;
  gap: 5px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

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

.wf-var-tip {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 16px;
  height: 16px;
  border-radius: 50%;
  border: 1px solid var(--border-color);
  color: var(--text-muted);
  font-size: var(--font-size-2xs);
  cursor: help;
  flex: none;
}

.wf-inspector-delete {
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
}

.wf-inspector-delete:hover {
  color: var(--color-danger, #d33);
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

.wf-inspector-run[data-tone='bad'] {
  color: var(--color-danger, #d33);
}

.wf-field {
  display: flex;
  flex-direction: column;
  gap: 3px;
  min-width: 0;
}

.wf-grid-2 {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
}

.wf-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.wf-required {
  color: var(--color-danger, #d33);
}

/* 与 MenuSelect 同一套尺寸（字号 md、内边距 8/10、圆角 sm），否则同一个
   面板里的输入框和下拉框并排看着像两套控件。 */
.wf-input,
.wf-textarea {
  width: 100%;
  box-sizing: border-box;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-family: inherit;
  font-size: var(--font-size-md);
  padding: calc(8 * var(--dp)) calc(10 * var(--dp));
}

.wf-input {
  line-height: var(--input-line-height);
}

/* 下拉框与输入框同高同圆角（MenuSelect 默认是直角、高度随文字浮动），
   否则同一个面板里并排的两个控件不像一套。 */
.wf-inspector :deep(.menu-select) {
  min-height: calc(36 * var(--dp));
  border-radius: var(--radius-sm);
}

.wf-input:focus-visible,
.wf-textarea:focus-visible {
  outline: none;
  border-color: var(--accent-color);
  box-shadow: 0 0 0 calc(3 * var(--dp)) rgba(0, 102, 204, 0.1);
}

.wf-textarea {
  resize: vertical;
  line-height: var(--line-height-normal);
}

.wf-textarea-script {
  font-family: var(--font-mono, monospace);
}

/* 语言分段控件：按文字宽收紧，不跟着 .wf-field 的 column 布局拉成整行。 */
.wf-seg {
  align-self: flex-start;
}

/* 字段里的下拉框永远是全宽，和输入框、文本域对齐成一条线（无论浮层有没有
   展开，宽度都不变）。长名字由 label 省略号截断。 */
.wf-field > :deep(.menu-select) {
  width: 100%;
  max-width: 100%;
}

/* 只读代码预览：点开弹窗编辑。外观与输入框同边同圆角，悬停给出可点的提示。 */
.wf-code-preview {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  overflow: hidden;
  cursor: pointer;
  max-height: calc(150 * var(--dp));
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
  min-height: calc(70 * var(--dp));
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

.wf-prompt-empty {
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

/* 抽屉里的变量条：贴在编辑区上方一行 */
.wf-var-bar-in-drawer {
  margin: 0 0 var(--space-3);
}

.wf-prompt-vars {
  display: flex;
  flex-wrap: wrap;
  gap: 4px;
  margin-top: 3px;
}

.wf-var-chip {
  display: inline-flex;
  align-items: center;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border-radius: var(--radius-xs);
  font-size: calc(10 * var(--dp));
  font-family: var(--font-mono, monospace);
  padding: 1px 5px;
  cursor: help;
}

.wf-var-bar {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 4px;
  margin-top: 3px;
}

.wf-var-hint {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-var-btn {
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border-radius: var(--radius-xs);
  font-size: calc(10 * var(--dp));
  padding: 1px 5px;
  cursor: pointer;
}

.wf-switch-row {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-switch-row-section {
  margin-top: var(--space-2);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}

.wf-switch {
  position: relative;
  display: inline-flex;
  flex: none;
}

.wf-switch input {
  position: absolute;
  inset: 0;
  opacity: 0;
  margin: 0;
  cursor: pointer;
}

.wf-switch-track {
  width: calc(30 * var(--dp));
  height: calc(17 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--border-color);
  position: relative;
  transition: background var(--duration-base);
}

.wf-switch-track::after {
  content: '';
  position: absolute;
  top: 2px;
  left: 2px;
  width: calc(13 * var(--dp));
  height: calc(13 * var(--dp));
  border-radius: 50%;
  background: #fff;
  transition: transform var(--duration-base);
}

.wf-switch input:checked + .wf-switch-track {
  background: var(--accent-color);
}

.wf-switch input:checked + .wf-switch-track::after {
  transform: translateX(calc(13 * var(--dp)));
}

.wf-switch-label {
  font-size: var(--font-size-xs);
  color: var(--text-primary);
}

.wf-hint {
  margin: 0;
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-hint-warn {
  color: var(--color-warning, #e08a00);
}

.wf-section-title {
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary);
  padding-top: var(--space-3);
  border-top: 1px solid var(--border-color);
}
</style>
