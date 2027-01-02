<template>
  <div class="create-agent-wizard">
    <!-- 三步：选智能体运行框架 → 起名 → 高级项（可整步跳过，最后只有一个「完成」）。 -->
    <div class="create-agent-wizard__steps">
      <span
        v-for="(label, i) in stepLabels"
        :key="i"
        class="create-agent-wizard__step"
        :class="{
          'create-agent-wizard__step--active': step === i,
          'create-agent-wizard__step--done': step > i,
        }"
      >{{ i + 1 }}. {{ label }}</span>
    </div>

    <!-- 第 1 步：选智能体运行框架 -->
    <div v-if="step === 0" class="create-agent-wizard__body">
      <div v-if="harnesses.length === 0" class="create-agent-wizard__empty">
        {{ t('settings.items.harnessNoHarnesses') }}
      </div>
      <div
        v-for="h in harnesses"
        :key="h.id"
        class="create-agent-wizard__harness"
        :class="{
          'create-agent-wizard__harness--selected': pickedHarnessId === h.id,
          'create-agent-wizard__harness--disabled': !h.detected,
        }"
        :data-harness="h.id"
        @click="pickHarness(h)"
      >
        <AgentIcon :backend="h.vendor" :name="h.name" size="md" />
        <div class="create-agent-wizard__harness-text">
          <span class="create-agent-wizard__harness-name">{{ h.name }}</span>
          <span class="create-agent-wizard__harness-vendor">
            {{ h.vendor }} · {{ h.detected ? t('settings.items.harnessDetected') : t('settings.items.harnessNotDetected') }}
          </span>
        </div>
      </div>
    </div>

    <!-- 第 2 步：起名 / 专长 -->
    <div v-else-if="step === 1" class="create-agent-wizard__body">
      <div class="form-group">
        <label class="form-label">{{ t('settings.items.createAgentName') }}</label>
        <input
          v-model="name"
          class="form-input"
          type="text"
          data-field="name"
          :placeholder="t('settings.items.createAgentNamePlaceholder')"
        />
      </div>
      <div class="form-group">
        <label class="form-label">{{ t('settings.items.createAgentSpecialty') }}</label>
        <input
          v-model="specialty"
          class="form-input"
          type="text"
          data-field="specialty"
          :placeholder="t('settings.items.createAgentSpecialtyPlaceholder')"
        />
      </div>
    </div>

    <!-- 第 3 步：高级项。每项一个摘要行 +「设置」，打开的是专家
         详情页那套抽屉（它们自己 PATCH），所以这一步不是摆设。 -->
    <div v-else class="create-agent-wizard__body">
      <div class="create-agent-wizard__advanced-hint">{{ t('settings.items.createAgentAdvancedHint') }}</div>
      <div class="create-agent-wizard__advanced-list">
        <div
          v-for="row in advancedRows"
          :key="row.key"
          class="create-agent-wizard__advanced-row"
          :data-advanced="row.key"
        >
          <span class="create-agent-wizard__advanced-label">{{ row.label }}</span>
          <span class="create-agent-wizard__advanced-value">{{ row.value }}</span>
          <button
            class="fbtn"
            type="button"
            :data-advanced-open="row.key"
            :disabled="!createdId"
            @click="openAdvanced(row.key)"
          >
            {{ t('settings.items.createAgentAdvancedOpen') }}
          </button>
        </div>
      </div>
    </div>

    <div v-if="error" class="create-agent-wizard__error">{{ error }}</div>

    <div class="create-agent-wizard__actions">
      <button v-if="step > 0" class="fbtn fbtn--lg" type="button" data-action="wizard-back" @click="goBack">
        {{ t('settings.items.createAgentBack') }}
      </button>
      <button
        v-if="step === 1"
        class="fbtn fbtn--lg fbtn-primary"
        type="button"
        data-action="wizard-next"
        :disabled="!canAdvance || submitting"
        @click="next"
      >
        {{ t('settings.items.createAgentNext') }}
      </button>
      <button
        v-else
        class="fbtn fbtn--lg fbtn-primary"
        type="button"
        data-action="wizard-submit"
        :disabled="submitting"
        @click="finish"
      >
        {{ t(step === 2 ? 'settings.items.createAgentDone' : 'settings.items.createAgentCreate') }}
      </button>
    </div>

    <!-- Step 3's drawers: the same four the agent detail page mounts. They PATCH
         by agent id, which is why the row is created when step 3 is entered. -->
    <AgentSystemPromptDrawer
      :open="openDrawer === 'prompt'"
      :agent="createdAgent"
      @close="openDrawer = ''"
    />
    <AgentSkillsDrawer
      :open="openDrawer === 'skills'"
      :builtin="skillBuiltin"
      :others="skillRows"
      :project-path="skillsProjectPath"
      :loaded="skillsLoaded"
      :loading="skillsLoading"
      :saving="skillsSaving"
      :error="skillsError"
      :selected-count="skillsSelectedCount"
      :app-agent="false"
      @close="openDrawer = ''"
      @toggle="toggleSkill"
      @bulk="bulkSkills"
    />
    <AgentMCPDrawer
      :open="openDrawer === 'mcp'"
      :agent="createdAgent"
      @close="openDrawer = ''"
    />
    <AgentKBDrawer
      :open="openDrawer === 'kb'"
      :rows="kbRows"
      :project-path="kbProjectPath"
      :loaded="kbLoaded"
      :loading="kbLoading"
      :saving="kbSaving"
      :error="kbError"
      :selected-count="kbSelectedCount"
      @close="openDrawer = ''"
      @toggle="toggleKb"
      @bulk="bulkKb"
    />
    <AgentToolPolicyDrawer
      :open="openDrawer === 'tools'"
      :agent="createdAgent"
      @close="openDrawer = ''"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { apiPatch, apiPost } from '@/utils/api'
import { useHarnesses, type HarnessRecord } from '@/composables/useHarnesses'
import { useAgents, type AgentRecord } from '@/composables/useAgents'
import { useToast } from '@/composables/useToast'
import { useAgentSkills } from '@/composables/useAgentSkills'
import { useAgentKb } from '@/composables/useAgentKb'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import { useHostApps } from '@/composables/useHostApps'
import { enabledMcpCount, mcpServersWithApps } from '@/utils/agentCapabilities'
import { grantedToolCaps } from '@/utils/agentCapabilities'
import AgentIcon from '@/components/common/AgentIcon.vue'
import AgentSystemPromptDrawer from './AgentSystemPromptDrawer.vue'
import AgentSkillsDrawer from './AgentSkillsDrawer.vue'
import AgentMCPDrawer from './AgentMCPDrawer.vue'
import AgentKBDrawer from './AgentKBDrawer.vue'
import AgentToolPolicyDrawer from './AgentToolPolicyDrawer.vue'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'

const props = defineProps<{
  /** 智能体运行框架 preselected from the "创建专家" row button. */
  harnessId?: string
}>()

const emit = defineEmits<{
  /** The agent was created: the parent navigates to its detail page. */
  created: [agentId: string]
  /** Cancel / leave the wizard. */
  cancel: []
}>()

const { t } = useI18n()
const toast = useToast()
const { harnesses, loadHarnesses } = useHarnesses()
const { loadAgents, getAgent, deleteAgent } = useAgents()

const step = ref(0)
const pickedHarnessId = ref(props.harnessId || '')
const name = ref('')
const specialty = ref('')
const error = ref('')
const submitting = ref(false)

/**
 * The agent row, created on the FIRST advance into step 3.
 *
 * Step 3's four rows open the existing per-agent drawers (skills / MCP /
 * knowledge base / tool grant), and those drawers PATCH `/api/agents` by id —
 * they need a real agent to edit. So the agent is created when the user enters
 * step 3, not when they press "完成": from there every drawer writes straight
 * to the row, and "完成" just closes the wizard.
 */
const createdId = ref('')

/**
 * True once the wizard handed the agent over (emitted `created`).
 *
 * Entering step 3 creates the row so the drawers can PATCH it. A user who then
 * closes the drawer with Esc / X never confirmed anything, so the row must not
 * be left behind in their agent list — `onBeforeUnmount` deletes it when this
 * flag is still false. Deleting hands the (still empty) conversations to the
 * default agent, which is a no-op for a row created seconds ago.
 */
let finished = false

const stepLabels = computed(() => [
  t('settings.items.createAgentStepHarness'),
  t('settings.items.createAgentStepName'),
  t('settings.items.createAgentStepAdvanced'),
])

/** Step 2 needs a name; everything else is optional. */
const canAdvance = computed(() => {
  if (step.value === 1) return name.value.trim().length > 0
  return true
})

function pickHarness(h: HarnessRecord) {
  if (!h.detected) return
  pickedHarnessId.value = h.id
  // The harness is a single choice: picking one is the whole answer, so move
  // straight to the naming step instead of asking for another click.
  step.value = 1
}

const createdAgent = computed<AgentRecord | null>(() =>
  (createdId.value ? getAgent(createdId.value) : undefined) ?? null,
)

/** The four advanced rows, each with its current summary. */
const advancedRows = computed(() => [
  { key: 'prompt' as const, label: t('settings.items.createAgentAdvancedPrompt'), value: promptSummary.value },
  { key: 'skills' as const, label: t('settings.items.createAgentAdvancedSkills'), value: skillsSummary.value },
  { key: 'mcp' as const, label: t('settings.items.createAgentAdvancedMcp'), value: mcpSummary.value },
  { key: 'kb' as const, label: t('settings.items.createAgentAdvancedKb'), value: kbSummary.value },
  { key: 'tools' as const, label: t('settings.items.createAgentAdvancedTools'), value: toolsSummary.value },
])

const openDrawer = ref<'' | 'prompt' | 'skills' | 'mcp' | 'kb' | 'tools'>('')

// The four drawers read the agent's own lists, so the composables are the same
// ones the detail page uses — keyed on the agent created above.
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
  bulk: bulkSkills,
} = useAgentSkills(createdAgent)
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
} = useAgentKb(createdAgent)
const { getServerValue } = useSettingsConfig()
const hostApps = useHostApps()

const mcpServers = computed(() =>
  mcpServersWithApps(getServerValue('mcp.servers'), hostApps.apps.value ?? [], createdAgent.value?.sourceApp),
)

const promptSummary = computed(() => {
  if (!createdId.value) return ''
  const text = createdAgent.value?.customSystemPrompt
  return text
    ? t('settings.items.agentSystemPromptFilled', { chars: text.length })
    : t('settings.items.agentSystemPromptUnset')
})

const skillsSummary = computed(() => {
  if (!createdId.value || !skillsLoaded.value) return ''
  return t('settings.items.agentCapabilitySkills', {
    selected: skillsSelectedCount.value,
    total: skillRows.value.length,
  })
})

const mcpSummary = computed(() => {
  if (!createdId.value) return ''
  if (createdAgent.value?.mcpUnsupportedBackend === true) {
    return t('settings.items.agentCapabilityMcpUnsupported')
  }
  return t('settings.items.mcpAgentCount', {
    enabled: enabledMcpCount(createdAgent.value, mcpServers.value),
    total: mcpServers.value.length,
  })
})

const kbSummary = computed(() => {
  if (!createdId.value || !kbLoaded.value) return ''
  return t('settings.items.kbAgentCount', {
    selected: kbSelectedCount.value,
    total: kbRows.value.length,
  })
})

const toolsSummary = computed(() => {
  if (!createdId.value) return ''
  return t('settings.items.agentToolPolicyCount', {
    count: grantedToolCaps(createdAgent.value?.toolPolicy).length,
  })
})

function openAdvanced(key: 'prompt' | 'skills' | 'mcp' | 'kb' | 'tools') {
  if (!createdId.value) return
  openDrawer.value = key
}

async function goBack() {
  if (step.value > 0) step.value--
}

/**
 * Back from the drawer shell (edge swipe / Android back).
 *
 * A step back while there is one, otherwise let the caller close the wizard.
 * Without this the shell's own close fired on every press, which also deleted
 * the agent row created on entering the last step (see onBeforeUnmount) — the
 * user only meant to go back one step.
 */
defineExpose({ backStep: goBack, currentStep: () => step.value })

/** Step 1 → 2 just advances; 2 → 3 creates the row so the drawers can edit it. */
async function next() {
  if (!canAdvance.value) return
  if (step.value < 1) {
    step.value++
    return
  }
  if (!createdId.value) {
    const id = await submit()
    if (!id) return
    createdId.value = id
  } else {
    // The row already exists (the user came back to fix the name or the
    // harness). Step 3's drawers edit that row, so a change here has to be
    // pushed to it — otherwise the edit is silently discarded on the way in.
    const ok = await patchExisting()
    if (!ok) return
  }
  step.value = 2
}

/**
 * Push the step-2 fields onto the row created on the first pass.
 *
 * Switching the harness goes through the dedicated switch-backend endpoint
 * rather than a plain PATCH: the switch also clears the agent's model / mode /
 * effort picks and restarts its sessions, which a raw harness_id write would
 * skip.
 */
async function patchExisting(): Promise<boolean> {
  const id = createdId.value
  if (!id) return true
  error.value = ''
  submitting.value = true
  try {
    const before = getAgent(id)
    await apiPatch('/api/agents', {
      id,
      name: name.value.trim(),
      specialty: specialty.value.trim(),
    })
    if (before?.harnessId !== pickedHarnessId.value) {
      await apiPost(`/api/agents/${encodeURIComponent(id)}/switch-backend`, {
        harness_id: pickedHarnessId.value,
      })
    }
    await loadAgents(true)
    return true
  } catch (err) {
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    switch (msgKey) {
      case 'AgentNameTaken':
        error.value = t('settings.items.agentCopyNameTaken')
        return false
      case 'AgentNameReserved':
        error.value = t('settings.items.agentNameReserved')
        return false
      case 'InvalidAgentName':
        error.value = t('settings.items.agentCreateAcpInvalidName')
        return false
      default:
        toast.show(t('settings.items.createAgentFailed'), { type: 'warning', duration: 3000 })
        return false
    }
  } finally {
    submitting.value = false
  }
}

/** "完成" (step 3) / "创建": the agent already exists by now (see next). */
function finish() {
  if (createdId.value) {
    finished = true
    emit('created', createdId.value)
    return
  }
  // Reaching step 3 without creating is impossible, but a stray click (or a
  // future step reordering) must not close the wizard without a result.
  void submit().then((id) => {
    if (id) {
      finished = true
      emit('created', id)
    } else {
      emit('cancel')
    }
  })
}

/** Create the agent row; returns its id, or '' on failure (error is shown). */
async function submit(): Promise<string> {
  error.value = ''
  if (!pickedHarnessId.value || !name.value.trim()) return ''
  submitting.value = true
  try {
    const created = await apiPost<{ id?: string }>('/api/agents', {
      harness_id: pickedHarnessId.value,
      name: name.value.trim(),
      specialty: specialty.value.trim(),
    })
    await loadAgents(true)
    return created?.id || ''
  } catch (err) {
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    switch (msgKey) {
      case 'AgentNameTaken':
        error.value = t('settings.items.agentCopyNameTaken')
        return ''
      case 'AgentNameReserved':
        error.value = t('settings.items.agentNameReserved')
        return ''
      case 'InvalidAgentName':
        error.value = t('settings.items.agentCreateAcpInvalidName')
        return ''
      default:
        toast.show(t('settings.items.createAgentFailed'), { type: 'warning', duration: 3000 })
        return ''
    }
  } finally {
    submitting.value = false
  }
}

onMounted(() => {
  void loadHarnesses(true)
  // A preselected harness skips step 1 — the user came here from that row.
  if (props.harnessId) step.value = 1
})

// A wizard that is closed (Esc / X) without pressing 创建 leaves no agent
// behind: the row created on entering step 3 is removed again. Only when the
// user never confirmed — `finished` is set by finish().
onBeforeUnmount(() => {
  const id = createdId.value
  if (!id || finished) return
  void deleteAgent(id).catch(() => { /* the row is gone either way */ })
})
</script>

<style scoped>
/* 抽屉正文：BottomSheet 的 body 没有内边距（见 BottomSheet），这里自己补，
   与 AgentSystemPromptDrawer 同一档留白。 */
.create-agent-wizard {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  padding: var(--space-6) var(--space-7);
}

.create-agent-wizard__steps {
  display: flex;
  gap: var(--space-6);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.create-agent-wizard__step--active {
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.create-agent-wizard__step--done {
  color: var(--accent-color);
}

.create-agent-wizard__body {
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

/* 智能体运行框架选择行：和设置里的行同一套几何（铺满、发丝分隔、hover 混色）。 */
.create-agent-wizard__harness {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) var(--space-7);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  cursor: pointer;
}

@media (hover: hover) {
  .create-agent-wizard__harness:hover {
    background: color-mix(in srgb, var(--text-primary) 5%, var(--bg-secondary));
  }
}

.create-agent-wizard__harness--selected {
  border-color: var(--accent-color);
  background: color-mix(in srgb, var(--accent-color) 8%, transparent);
}

.create-agent-wizard__harness--disabled {
  opacity: var(--opacity-muted);
  cursor: not-allowed;
}

.create-agent-wizard__harness-text {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.create-agent-wizard__harness-name {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
}

.create-agent-wizard__harness-vendor {
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
}

.create-agent-wizard__empty {
  padding: calc(24 * var(--dp)) var(--space-7);
  text-align: center;
  color: var(--text-muted);
  font-size: var(--font-size-lg);
}

.create-agent-wizard__advanced-hint {
  font-size: var(--font-size-sm);
  color: var(--text-muted);
  line-height: var(--line-height-normal);
}

.create-agent-wizard__advanced-list {
  display: flex;
  flex-direction: column;
}

.create-agent-wizard__advanced-row {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  min-height: calc(38 * var(--dp));
  padding: var(--space-4) 0;
  position: relative;
}

.create-agent-wizard__advanced-row:not(:last-child)::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.create-agent-wizard__advanced-label {
  flex: 0 0 auto;
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.create-agent-wizard__advanced-value {
  flex: 1;
  min-width: 0;
  color: var(--text-secondary);
  font-size: var(--font-size-sm);
}

.create-agent-wizard__error {
  color: var(--color-red);
  font-size: var(--font-size-sm);
}

/* Footer action row: right-aligned, cancel on the left, confirm on the right
   (design-guide §按钮 — form footers). */
.create-agent-wizard__actions {
  display: flex;
  flex-wrap: nowrap;
  justify-content: flex-end;
  justify-content: safe flex-end;
  gap: var(--space-4);
  overflow-x: auto;
  overflow-y: hidden;
}
</style>
