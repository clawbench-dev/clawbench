<template>
  <div class="task-form-page">
    <!-- Compact header: breadcrumb -->
    <div class="form-header">
      <TaskBreadcrumb />
    </div>

    <!-- Scrollable form content -->
    <div class="form-scroll">
      <div v-if="saving" class="saving-indicator">
        <LoadingIndicator class="saving-spinner" size="sm" inline />
        {{ t('task.form.saving') }}
      </div>

      <div class="form-section">
        <h3 class="section-title">{{ t('task.form.basicInfo') }}</h3>
        <!-- Task name -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.taskName') }} <span class="required">*</span></label>
          <input type="text" class="form-input" v-model="form.name" :placeholder="t('task.form.taskNamePlaceholder')" />
          <div v-if="errors.name" class="form-error">{{ errors.name }}</div>
        </div>

        <!-- 执行内容：一段提示词 / 一条工作流（规格 12.9）。
             工作流任务不填智能体——由流程里的每个节点自己决定用谁。 -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.targetKindLabel') }}</label>
          <div class="execution-mode-cards">
            <button
              type="button"
              class="execution-mode-card"
              :class="{ active: form.targetKind !== 'workflow' }"
              data-target-kind="prompt"
              @click="usePromptTarget"
            >
              <span class="execution-mode-title">{{ t('task.form.targetKindPrompt') }}</span>
              <span class="execution-mode-desc">{{ t('task.form.targetKindPromptDesc') }}</span>
            </button>
            <button
              type="button"
              class="execution-mode-card"
              :class="{ active: form.targetKind === 'workflow' }"
              data-target-kind="workflow"
              :disabled="!workflowOptions.length"
              @click="useWorkflowTarget"
            >
              <span class="execution-mode-title">{{ t('task.form.targetKindWorkflow') }}</span>
              <span class="execution-mode-desc">{{ workflowOptions.length ? t('task.form.targetKindWorkflowDesc') : t('task.form.targetKindWorkflowEmpty') }}</span>
            </button>
          </div>
          <div v-if="form.targetKind === 'workflow'" class="form-group">
            <label class="form-label">{{ t('task.form.workflowSelect') }} <span class="required">*</span></label>
            <MenuSelect
              :model-value="form.workflowId"
              :options="workflowOptions"
              block
              :placeholder="t('task.form.workflowSelect')"
              @update:model-value="(v) => (form.workflowId = String(v))"
            />
            <div v-if="errors.workflowId" class="form-error">{{ errors.workflowId }}</div>
          </div>
        </div>

        <!-- Agent（工作流任务不需要） -->
        <div v-if="form.targetKind !== 'workflow'" class="form-group">
          <label class="form-label">{{ t('task.form.executeAgent') }} <span class="required">*</span></label>
          <button class="agent-display" :disabled="agentLockedByTarget" @click="openAgentSelector">
            <template v-if="form.agentId && selectedAgent">
              <AgentIcon :backend="selectedAgent.backend" :name="selectedAgent.name" :avatar="selectedAgent.avatar" size="md" />
              <div class="agent-display-detail">
                <span class="agent-display-name">{{ selectedAgent.name }}</span>
                <div class="agent-display-tags">
                  <span class="agent-display-tag backend-tag">{{ selectedAgent.backend }}</span>
                  <span v-if="selectedModelName" class="agent-display-tag model-tag">{{ selectedModelName }}</span>
                </div>
              </div>
            </template>
            <template v-else>
              <span class="agent-display-placeholder">{{ t('task.form.selectAgent') }}</span>
            </template>
            <ChevronDown class="agent-display-icon" :size="14" />
          </button>
          <div v-if="errors.agentId" class="form-error">{{ errors.agentId }}</div>
          <div v-else-if="agentLockedByTarget" class="form-hint">{{ t('task.form.agentLockedByTarget') }}</div>
        </div>
      </div>

      <div class="form-section">
        <h3 class="section-title">{{ t('task.form.executionSection') }}</h3>
        <!-- Where the run happens. Both cards carry their own explanation:
             "a new session each run" reads like a visible conversation in the
             chat area, while it is really a task-only session that never shows
             up in the list. The explanation has to be on the card, not in a
             hint that only appears after selecting. -->
        <div class="form-group">
          <div v-if="form.targetKind === 'workflow'" class="form-hint">{{ t('task.form.workflowExecutionHint') }}</div>
          <div v-else class="execution-mode-cards">
            <button
              type="button"
              class="execution-mode-card"
              :class="{ active: !form.targetSessionId }"
              @click="useStandaloneExecution"
            >
              <span class="execution-mode-title">{{ t('task.form.executionStandalone') }}</span>
              <span class="execution-mode-desc">{{ t('task.form.executionStandaloneDesc') }}</span>
            </button>
            <button
              type="button"
              class="execution-mode-card"
              :class="{ active: !!form.targetSessionId }"
              @click="useInChatExecution"
            >
              <span class="execution-mode-title">{{ t('task.form.executionInChat') }}</span>
              <span class="execution-mode-desc">{{ t('task.form.executionInChatDesc') }}</span>
            </button>
          </div>
        </div>

        <div v-if="form.targetSessionId && form.targetKind !== 'workflow'" class="form-group">
          <label class="form-label">{{ t('task.form.targetSession') }}</label>
          <MenuSelect
            :model-value="form.targetSessionId"
            :options="targetSessionOptions"
            block
            @update:model-value="(v) => handleTargetSessionSelect(String(v))"
          />
          <div v-if="!chatSessions.length && !chatSessionsLoading" class="form-hint">
            {{ t('task.form.targetSessionEmpty') }}
          </div>
          <div v-else class="form-hint">{{ t('task.form.targetSessionAgentHint') }}</div>
        </div>
      </div>

      <div class="form-section">
        <h3 class="section-title">{{ t('task.form.scheduleInfo') }}</h3>
        <!-- Trigger mode: cron schedule or forge event -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.triggerMode') }}</label>
          <div class="preset-buttons">
            <button class="preset-btn" :class="{ active: form.triggerMode === 'cron' }" @click="form.triggerMode = 'cron'">
              {{ t('task.form.triggerCron') }}
            </button>
            <button class="preset-btn" :class="{ active: form.triggerMode === 'event' }" @click="form.triggerMode = 'event'">
              {{ t('task.form.triggerEvent') }}
            </button>
            <button class="preset-btn" :class="{ active: form.triggerMode === 'email' }" @click="form.triggerMode = 'email'">
              {{ t('task.form.triggerEmail') }}
            </button>
            <button class="preset-btn" :class="{ active: form.triggerMode === 'webhook' }" @click="form.triggerMode = 'webhook'">
              {{ t('task.form.triggerWebhook') }}
            </button>
          </div>
        </div>

        <!-- Webhook configuration (webhook mode). The URL is the task's
             address: the server generates the token on create, and the form
             shows the ready-to-paste URL once the task exists. -->
        <template v-if="form.triggerMode === 'webhook'">
          <div class="form-group">
            <label class="form-label">{{ t('task.form.webhookUrl') }}</label>
            <template v-if="form.webhookToken">
              <!-- Every address the server is reachable on, same widget the
                   share dialogs use: copying the browser's own origin (often
                   localhost) gives the sender a URL it cannot reach. -->
              <ShareAddressList :links="webhookLinks">
                <template #trailing>
                  <button
                    type="button"
                    class="webhook-regen-btn"
                    :title="t('task.form.webhookRegenerate')"
                    :aria-label="t('task.form.webhookRegenerate')"
                    :disabled="regenerating"
                    @click="regenerateWebhookToken"
                  >
                    <LoadingIndicator v-if="regenerating" size="sm" inline />
                    <RefreshCw v-else :size="14" />
                  </button>
                </template>
              </ShareAddressList>
              <div class="form-hint">{{ t('task.form.webhookUrlHint') }}</div>
            </template>
            <div v-else class="form-hint">{{ t('task.form.webhookUrlPending') }}</div>
            <div class="form-hint">{{ t('task.form.webhookHint') }}</div>
          </div>
        </template>

        <!-- Email configuration (email mode) -->
        <template v-if="form.triggerMode === 'email'">
          <div class="form-group">
            <label class="form-label">{{ t('task.form.mailAccount') }}</label>
            <MenuSelect
              :model-value="form.mailAccountId"
              :options="mailAccountOptions"
              block
              @update:model-value="(v) => (form.mailAccountId = Number(v))"
            />
            <div v-if="errors.mailAccount" class="form-error">{{ errors.mailAccount }}</div>
            <div v-if="!mailAccounts.length && !mailAccountsLoading" class="form-hint">
              {{ t('task.form.mailAccountEmpty') }}
            </div>
          </div>

          <div class="form-group">
            <label class="form-label">{{ t('task.form.mailFolder') }}</label>
            <MenuSelect
              :model-value="form.mailFolder"
              :options="mailFolderOptions"
              block
              @update:model-value="(v) => (form.mailFolder = String(v))"
            />
          </div>

          <div class="form-group">
            <label class="form-label">{{ t('task.form.mailGates') }}</label>
            <div class="mail-gates">
              <input v-model="form.mailFrom" class="form-input" :placeholder="t('task.form.mailFromPlaceholder')" />
              <input v-model="form.mailSubject" class="form-input" :placeholder="t('task.form.mailSubjectPlaceholder')" />
              <input v-model="form.mailBody" class="form-input" :placeholder="t('task.form.mailBodyPlaceholder')" />
            </div>
            <label class="checkbox-label mail-attach-check">
              <input type="checkbox" class="settings-item__choice" v-model="form.mailHasAttachment" />
              <span>{{ t('task.form.mailHasAttachment') }}</span>
            </label>
            <div class="form-hint">{{ t('task.form.mailGateHint') }}</div>
          </div>
        </template>

        <!-- Event configuration (event mode) -->
        <template v-if="form.triggerMode === 'event'">
          <div class="form-group">
            <label class="form-label">{{ t('task.form.eventTypes') }}</label>
            <!-- Grouped by item kind: "a new issue" and "a new PR" are
                 distinct triggers, so each kind lists its own applicable
                 events. merged / pipeline only exist for PRs. -->
            <div v-for="group in eventTypeGroups" :key="group.kind" class="event-type-group">
              <div class="event-type-group-label">{{ group.label }}</div>
              <div class="event-type-checks">
                <label v-for="et in group.options" :key="et.value" class="checkbox-label">
                  <input type="checkbox" class="settings-item__choice" :value="et.value" v-model="selectedEventTypes" />
                  <span>{{ et.label }}</span>
                </label>
              </div>
            </div>
            <div v-if="errors.eventTypes" class="form-error">{{ errors.eventTypes }}</div>
          </div>

          <!-- The watched repository is not configurable: an event task always
               watches the project's bound repository. Show the resolved binding
               so the user can confirm what it will watch. -->
          <div class="form-group">
            <label class="form-label">{{ t('task.form.eventRepo') }}</label>
            <div class="event-repo-readonly" :class="{ unbound: bindingResolved && !boundRepoLabel }">
              <GitBranch :size="14" />
              <span>{{ repoValueLabel }}</span>
            </div>
            <div v-if="boundRepoLabel" class="form-hint">{{ t('task.form.eventRepoHint') }}</div>
            <!-- Unbound is a soft warning, not a validation error: the task can
                 still be saved, but it can never fire. Suppressed while the
                 lookup is pending — showing it then would accuse the user of a
                 problem that may not exist. -->
            <div v-else-if="!bindingPending" class="form-warning">
              <AlertTriangle :size="13" />
              <span>{{ t('task.form.eventRepoUnboundWarn') }}</span>
            </div>
          </div>

          <!-- Read-only event context block: shows exactly what will be injected.
               Not editable — the variables are filled from the triggering event.
               Hidden until at least one event is selected: with no trigger there
               is no context, and listing every possible variable would document
               a payload that can never arrive. -->
          <div v-if="eventContextTemplate" class="form-group">
            <label class="form-label">{{ t('task.form.eventContext') }}</label>
            <pre class="event-context-block">{{ eventContextTemplate }}</pre>
            <div class="form-hint">{{ t('task.form.eventContextHint') }}</div>
          </div>
        </template>

        <!-- Cron schedule. Explicitly cron-only: this used to be a `v-else`
             attached to the event block, which made every non-event mode fall
             through to it — so an email task rendered a meaningless frequency
             picker and Cron expression below its mailbox settings. -->
        <template v-if="form.triggerMode === 'cron'">
        <!-- Frequency preset -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.frequency') }}</label>
          <div class="preset-buttons">
            <button v-for="p in presets" :key="p.value" class="preset-btn" :class="{ active: preset === p.value }" @click="setPreset(p.value)">
              {{ p.label }}
            </button>
            <button class="preset-btn" :class="{ active: preset === 'custom' }" @click="setPreset('custom')">
              {{ t('task.form.custom') }}
            </button>
          </div>
        </div>

        <!-- Time selectors based on preset -->
        <div v-if="preset !== 'custom'" class="form-group time-selectors">
          <!-- Hourly: minute only -->
          <div v-if="preset === 'hourly'" class="time-row">
            <span class="time-label">{{ t('task.form.minute') }}</span>
            <DateTimeField v-model="runMinute" type="time" :label="t('task.form.minute')" minutes-only :clearable="false" />
          </div>

          <!-- Daily: hour + minute -->
          <div v-if="preset === 'daily'" class="time-row">
            <DateTimeField v-model="runTime" type="time" :label="t('picker.time')" :clearable="false" />
          </div>

          <!-- Weekly: weekday + hour + minute -->
          <div v-if="preset === 'weekly'" class="time-column">
            <div class="weekday-buttons">
              <button v-for="(label, idx) in weekdayLabels" :key="idx" class="weekday-btn" :class="{ active: weekday === idx }" @click="weekday = idx">
                {{ label }}
              </button>
            </div>
            <div class="time-row mt-2">
              <DateTimeField v-model="runTime" type="time" :label="t('picker.time')" :clearable="false" />
            </div>
          </div>

          <!-- Monthly: month day + hour + minute -->
          <div v-if="preset === 'monthly'" class="time-column">
            <div class="time-row">
              <span class="time-label">{{ t('task.form.date') }}</span>
              <MenuSelect v-model="monthDay" :options="monthDayOptions" />
            </div>
            <div v-if="monthDay >= 29" class="form-hint warning">{{ t('task.form.monthDaySkipHint') }}</div>
            <div class="time-row mt-2">
              <DateTimeField v-model="runTime" type="time" :label="t('picker.time')" :clearable="false" />
            </div>
          </div>
        </div>

        <!-- Generated cron expression -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.cronExpression') }}</label>
          <input
            v-if="preset === 'custom'"
            type="text"
            class="form-input font-mono"
            v-model="customCron"
            placeholder="0 9 * * *"
          />
          <div v-else class="cron-display">
            <code>{{ generatedCron }}</code>
            <span class="cron-humanize">{{ humanizeCron(generatedCron) }}</span>
          </div>
          <div v-if="preset === 'custom'" class="form-hint">{{ t('task.form.cronHint') }}</div>
          <div v-if="errors.cronExpr" class="form-error">{{ errors.cronExpr }}</div>
        </div>

        <!-- Repeat mode -->
        <div class="form-group">
          <label class="form-label">{{ t('task.form.repeatMode') }}</label>
          <div class="radio-group">
            <label class="radio-label">
              <input type="radio" class="settings-item__choice" v-model="form.repeatMode" value="once" />
              <span>{{ t('task.form.repeatOnce') }}</span>
            </label>
            <label class="radio-label">
              <input type="radio" class="settings-item__choice" v-model="form.repeatMode" value="limited" />
              <span>{{ t('task.form.repeatLimited') }}</span>
            </label>
            <label class="radio-label">
              <input type="radio" class="settings-item__choice" v-model="form.repeatMode" value="unlimited" />
              <span>{{ t('task.form.repeatUnlimited') }}</span>
            </label>
          </div>
        </div>

        <!-- Max runs (limited mode) -->
        <div v-if="form.repeatMode === 'limited'" class="form-group slide-down">
          <label class="form-label">{{ t('task.form.maxRuns') }}</label>
          <input type="number" class="form-input" v-model.number="form.maxRuns" min="1" />
        </div>

        <!-- Gating script is NOT part of this block: it applies to every
             trigger kind, so it lives in its own section below. -->
        </template>
      </div>

      <!-- Gating script (pre-AI precondition). Cron runs it when the schedule
           fires; an email task runs it after the mailbox conditions pass; an
           event task runs it after the subscription matches. -->
      <div class="form-section">
        <h3 class="section-title">{{ t('task.form.gateSection') }}</h3>
        <div class="form-group">
          <!-- Reuses the global switch primitive (`.settings-item__switch*`,
               shape defined once in css/components.css) — only the row layout
               is local, per the design guide's rule that components keep
               layout while the shared shape stays global. -->
          <label class="script-switch-row">
            <SwitchControl v-model="scriptEnabled" />
            <span class="script-switch-label">{{ t('task.form.scriptEnabled') }}</span>
          </label>
          <div class="form-hint">{{ t('task.form.scriptHint') }}</div>
        </div>

        <template v-if="scriptEnabled">
          <!-- Trigger context (what the script can READ). Collapsed by default:
               an event task exposes ~20 variables, and a permanently open list
               would push the editor and the prompt far down the form. -->
          <div class="script-guide">
            <button type="button" class="script-guide-head script-guide-toggle" @click="scriptVarsOpen = !scriptVarsOpen">
              <Info :size="13" class="script-guide-icon" />
              <span>{{ t('task.form.scriptContextTitle', { n: triggerVars.length }) }}</span>
              <ChevronDown :size="13" class="script-guide-caret" :class="{ 'is-open': scriptVarsOpen }" />
            </button>
            <template v-if="scriptVarsOpen">
              <p class="script-guide-intro">{{ t('task.form.scriptContextIntro') }}</p>
              <ul class="script-guide-vars">
                <li v-for="v in triggerVars" :key="v.name" class="script-guide-var">
                  <code class="script-guide-token">{{ v.name }}</code>
                  <span class="script-guide-label">{{ v.label }}</span>
                </li>
              </ul>
              <p class="script-guide-intro">{{ t('task.form.scriptContextStdin') }}</p>
            </template>
          </div>

          <!-- Prompt template variables (what the script WRITES back). Kept as
               a separate panel: this direction is the opposite of the one
               above, and mixing them would read as one list of variables with
               no indication of which way each flows. -->
          <div class="script-guide">
            <div class="script-guide-head">
              <Info :size="13" class="script-guide-icon" />
              <span>{{ t('task.form.scriptGuideTitle') }}</span>
            </div>
            <p class="script-guide-intro">{{ t('task.form.scriptGuideIntro') }}</p>
            <div class="script-guide-vars-title">{{ t('task.form.scriptGuideVarsTitle') }}</div>
            <ul class="script-guide-vars">
              <li v-for="v in scriptVars" :key="v.token" class="script-guide-var">
                <code class="script-guide-token">{{ v.token }}</code>
                <span class="script-guide-label">{{ v.label }}</span>
              </li>
            </ul>
          </div>

          <div class="form-group">
            <label class="form-label">{{ t('task.form.script') }}</label>
            <TaskScriptEditor
              v-model="form.script"
              language="shell"
              :placeholder="t('task.form.scriptPlaceholder')"
            />
          </div>

          <div class="form-group">
            <label class="form-label">{{ t('task.form.scriptTimeout') }}</label>
            <!-- Left empty by default: the 300s backend default is shown as a
                 placeholder, so an untouched field submits 0 (= "use default")
                 rather than reading as "no timeout". -->
            <input type="number" class="form-input" v-model.number="form.scriptTimeout" min="0" placeholder="300" />
            <div v-if="errors.scriptTimeout" class="form-error">{{ errors.scriptTimeout }}</div>
          </div>
        </template>
      </div>

      <div class="form-section flex-fill">
        <h3 class="section-title">{{ form.targetKind === 'workflow' ? t('task.form.workflowInputTitle') : t('task.form.promptInfo') }}</h3>
        <!-- Prompt -->
        <div class="form-group prompt-group">
          <textarea
            class="form-textarea prompt-textarea"
            v-model="form.prompt"
            :placeholder="form.targetKind === 'workflow' ? t('task.form.workflowInputPlaceholder') : t('task.form.promptPlaceholder')"
          ></textarea>
          <div v-if="errors.prompt" class="form-error">{{ errors.prompt }}</div>
        </div>
      </div>

      <!-- General form error (ISS-012: network/server errors) -->
      <div v-if="formError" class="form-error form-error-general">{{ formError }}</div>
    </div>

    <!-- Fixed bottom bar -->
    <div class="form-footer">
      <button class="fbtn" @click="$emit('close')">{{ t('common.cancel') }}</button>
      <button class="fbtn fbtn-primary" :disabled="saving" @click="submit">
        <Save v-if="!saving" :size="14" />
        <LoadingIndicator v-else class="action-btn-spinner" size="sm" inline />
        {{ mode === 'create' ? t('task.form.create') : t('task.form.save') }}
      </button>
    </div>
  </div>

  <!-- Agent selector drawer -->
  <AgentSelectorDrawer
    ref="agentSelectorRef"
    v-model:open="agentSelectorOpen"
    :model-value="form.agentId"
    :title="t('session.selectAgent')"
    :default-badge="t('chat.sessionSetting.defaultBadge')"
    :set-default-title="t('session.setAsDefaultAgent')"
    :config-title="t('session.configAgent')"
    @select="handleAgentSelect"
  />
</template>

<script setup>
import DateTimeField from '@/components/common/DateTimeField.vue'
import { ref, computed, watch, onMounted } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, ChevronDown, GitBranch, Info, RefreshCw, Save } from 'lucide-vue-next'
import TaskScriptEditor from '@/components/task/TaskScriptEditor.vue'
import TaskBreadcrumb from '@/components/task/TaskBreadcrumb.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import AgentSelectorDrawer from '@/components/common/AgentSelectorDrawer.vue'
import MenuSelect from '@/components/common/MenuSelect.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { apiGet, apiPut } from '@/utils/api'
import { appLog } from '@/utils/appLog'
import { useAgents } from '@/composables/useAgents'
import { useTaskForm } from '@/composables/useTaskForm.ts'
import { listWorkflows } from '@/components/workflow/api'
import { useForgeBinding } from '@/composables/useForgeBinding'
import { FORGE_EVENT_TRANSITIONS, FORGE_REPO_TARGETED_TRANSITIONS, splitEventTypes, offeredEventValues, eventKindLabel, eventTransitionLabel, transitionOfEventKey } from '@/utils/forgeEventLabels' 
import { eventContextTemplateText, isRepoTargetedOnly } from '@/utils/forgeEventContextVars'
import { gateScriptVarsFor } from '@/utils/gateScriptVars'
import { humanizeCron } from '@/utils/format.ts'
import '@/assets/modal-footer-btn.css'
import '@/assets/form-controls.css'
import SwitchControl from '@/components/common/SwitchControl.vue'
import ShareAddressList from '@/components/common/ShareAddressList.vue'
import { buildShareLinks } from '@/composables/useShareLinks'
import { useTaskTab } from '@/composables/useTaskTab'
import { useToast } from '@/composables/useToast'

const { t, locale } = useI18n()
const { loadTasks } = useTaskTab()
const toast = useToast()

const props = defineProps({
  mode: { type: String, default: 'create' },  // 'create' | 'edit'
  task: Object,  // required for edit mode
})

const emit = defineEmits(['close', 'saved'])

const { agents, loadAgents, getAgent, getAgentDefaultModelName } = useAgents()

// Agent selector state
const agentSelectorOpen = ref(false)
const agentSelectorRef = ref(null)

const selectedAgent = computed(() => form.value.agentId ? getAgent(form.value.agentId) : null)
const selectedModelName = computed(() => form.value.agentId ? getAgentDefaultModelName(form.value.agentId) : '')

// ── In-chat execution target ──
// Only plain conversations are offered: a group has its own multi-agent turn
// pipeline, and the backend rejects it as a target anyway.
const chatSessions = ref([])
const chatSessionsLoading = ref(false)
const chatSessionsLoaded = ref(false)

const targetSessionOptions = computed(() => {
  const opts = [
    { value: '', label: t('task.form.targetSessionPlaceholder') },
    ...chatSessions.value.map((s) => ({ value: s.id, label: s.title || s.id })),
  ]
  // An edit can be bound to a conversation that has since been archived; the
  // list only carries live ones, so the picker would otherwise render blank and
  // the binding would look lost. Keep a named placeholder instead.
  if (form.value.targetSessionId && !chatSessions.value.some((s) => s.id === form.value.targetSessionId)) {
    opts.push({ value: form.value.targetSessionId, label: t('task.form.targetSessionArchived') })
  }
  return opts
})

/** force=true re-fetches. The list is cached for the first paint, but a
 *  conversation created while this form is open must be selectable, so entering
 *  in-chat mode always refreshes. */
async function loadChatSessions(force = false) {
  if (chatSessionsLoading.value) return
  if (!force && chatSessionsLoaded.value) return
  chatSessionsLoading.value = true
  try {
    const data = await apiGet('/api/ai/sessions')
    chatSessions.value = (data.sessions || []).filter((s) => (s.sessionType || 'chat') === 'chat')
    chatSessionsLoaded.value = true
  } catch (e) {
    appLog.w('TaskForm', 'load sessions failed', e)
  } finally {
    chatSessionsLoading.value = false
  }
}

// The agent the user had before binding a conversation. Binding overwrites it
// with the conversation's agent (the only one that can resume that history), so
// switching back to standalone must restore the user's own pick instead of
// silently leaving the task on an agent they never chose.
const agentBeforeBinding = ref('')

/** Switching to in-chat picks the first conversation so the field is never
 *  "in-chat mode with no target" — a state the backend would reject. */
function useInChatExecution() {
  void loadChatSessions(true).then(() => {
    if (!form.value.targetSessionId) {
      agentBeforeBinding.value = form.value.agentId
      if (chatSessions.value.length) {
        handleTargetSessionSelect(chatSessions.value[0].id)
      }
    }
  })
}

function useStandaloneExecution() {
  form.value.targetSessionId = ''
  if (agentBeforeBinding.value) {
    form.value.agentId = agentBeforeBinding.value
    agentBeforeBinding.value = ''
  }
}

/** Binding a conversation also binds its agent: only that agent can resume the
 *  conversation's history, so the task form locks the picker to it. */
function handleTargetSessionSelect(sessionId) {
  form.value.targetSessionId = sessionId
  const sess = chatSessions.value.find((s) => s.id === sessionId)
  if (sess && sess.agentId) form.value.agentId = sess.agentId
}

// The agent picker is read-only while a conversation is bound (see above).
const agentLockedByTarget = computed(() => !!form.value.targetSessionId)

async function openAgentSelector() {
  if (agentLockedByTarget.value) return
  await loadAgents()
  agentSelectorOpen.value = true
}

// Task form composable (ISS-011 + ISS-012)

function handleAgentSelect(agentId) {
  form.value.agentId = agentId
  if (errors.value.agentId) {
    const e = { ...errors.value }
    delete e.agentId
    errors.value = e
  }
}

// Task form composable (ISS-011 + ISS-012)
const { form, errors, formError, saving, submit: _submit, init } = useTaskForm({
  mode: computed(() => props.mode),
  onSuccess: (taskId) => emit('saved', taskId),
})

// ── 工作流目标（规格 12.9）──
// 只列同项目的流程：后端在触发时也校验项目归属，这里先挡一层，避免存下一个
// 注定触发失败的任务。
const workflows = ref([])
const workflowOptions = computed(() => workflows.value.map((w) => ({ value: w.id, label: w.name })))

async function loadWorkflows() {
  try {
    workflows.value = await listWorkflows()
  } catch (err) {
    appLog.w('TaskForm', 'load workflows failed', err)
    workflows.value = []
  }
}

onMounted(() => {
  void loadWorkflows()
})

function usePromptTarget() {
  form.value.targetKind = 'prompt'
  form.value.workflowId = ''
}

function useWorkflowTarget() {
  form.value.targetKind = 'workflow'
  if (!form.value.workflowId && workflowOptions.value.length) {
    form.value.workflowId = String(workflowOptions.value[0].value)
  }
}

// ── Email trigger configuration ──
// The mailbox list is global (not project-scoped), so it is loaded lazily the
// first time the user switches to email mode.
const mailAccounts = ref([])
const mailFolders = ref([])
const mailAccountsLoading = ref(false)
const mailAccountsLoaded = ref(false)

const mailAccountOptions = computed(() => [
  { value: 0, label: t('task.form.mailAccountPlaceholder') },
  ...mailAccounts.value.map((a) => ({ value: a.id, label: a.name || a.email })),
])

const mailFolderOptions = computed(() => [
  { value: '', label: t('task.form.mailFolderInbox') },
  ...mailFolders.value.map((f) => ({ value: f.path, label: f.name || f.path })),
])

async function loadMailAccounts() {
  if (mailAccountsLoaded.value || mailAccountsLoading.value) return
  mailAccountsLoading.value = true
  try {
    const data = await apiGet('/api/mail/accounts')
    mailAccounts.value = Array.isArray(data.accounts) ? data.accounts : []
    mailAccountsLoaded.value = true
  } catch (e) {
    appLog.w('TaskForm', 'load mail accounts failed', e)
  } finally {
    mailAccountsLoading.value = false
  }
}

async function loadMailFolders(accountId) {
  mailFolders.value = []
  if (!accountId) return
  try {
    const data = await apiGet(`/api/mail/folders?accountId=${accountId}`)
    mailFolders.value = Array.isArray(data.folders) ? data.folders : []
  } catch (e) {
    appLog.w('TaskForm', 'load mail folders failed', e)
  }
}

watch(
  () => form.value.triggerMode,
  (mode) => {
    if (mode === 'email') void loadMailAccounts()
  },
  { immediate: true },
)

watch(
  () => form.value.mailAccountId,
  (id) => {
    void loadMailFolders(id)
    // A folder belongs to one account; keeping the old path would point the
    // task at a folder the new account does not have.
    form.value.mailFolder = ''
  },
)

// ── Webhook trigger configuration ──
// The token is generated server-side on create. The URL list is built by the
// shared share-address helper (every reachable address, browser origin first),
// so a URL copied on a localhost tab is not the only one offered.
const webhookLinks = ref([])
const regenerating = ref(false)

watch(
  () => form.value.webhookToken,
  async (token) => {
    if (!token) {
      webhookLinks.value = []
      return
    }
    webhookLinks.value = await buildShareLinks(`/api/webhook/tasks/${token}`)
  },
  { immediate: true },
)

async function regenerateWebhookToken() {
  if (!form.value.id || regenerating.value) return
  regenerating.value = true
  try {
    const res = await apiPut(`/api/tasks/${form.value.id}`, { action: 'regenerateWebhookToken' })
    const token = res?.webhookToken
    if (token) {
      form.value.webhookToken = token
      // The detail card reads the task from the store; refresh it so the new
      // URL shows up there too (the old one is dead the moment it rotates).
      await loadTasks()
    }
  } catch (e) {
    appLog.w('TaskForm', 'regenerate webhook token failed', e)
    toast.show(t('task.form.webhookRegenerateFailed'), { icon: 'warning', type: 'error' })
  } finally {
    regenerating.value = false
  }
}

// ── Event trigger configuration ──
// The event-type list mirrors the backend's validForgeEventTypes set.
// Event keys are kind-scoped ("issue.opened" / "pr.opened") so the two are
// independent triggers. merged is PR-only: an issue has no merge, so offering
// it under Issues would create a subscription that can never fire.
//
// A pipeline is a repository-level event: it is triggered by a push, a tag or a
// schedule, none of which belongs to an issue or a PR. It is therefore offered
// in its own group under the BARE key "pipeline_done", which is also how the
// backend matches it.
const eventTypeGroups = computed(() => {
  const groups = Object.entries(FORGE_EVENT_TRANSITIONS).map(([kind, transitions]) => ({
    kind,
    label: eventKindLabel(kind),
    options: transitions.map(tr => ({
      value: `${kind}.${tr}`,
      label: eventTransitionLabel(tr),
    })),
  }))
  if (FORGE_REPO_TARGETED_TRANSITIONS.length > 0) {
    groups.push({
      kind: 'repo',
      label: eventKindLabel('repo'),
      options: FORGE_REPO_TARGETED_TRANSITIONS.map(tr => ({
        value: tr,
        label: eventTransitionLabel(tr),
      })),
    })
  }
  return groups
})

// Every kind-scoped value the checkboxes can represent.
const OFFERED_EVENT_VALUES = computed(() => offeredEventValues())

// Keys with no checkbox (a retired or unknown subscription). They must survive
// an edit untouched, or saving would drop something the user cannot even see.
function unrepresentableEventKeys() {
  return splitEventTypes(form.value.eventTypes)
    .filter(k => !OFFERED_EVENT_VALUES.value.has(k))
}

// selectedEventTypes is a view over form.eventTypes (comma-separated).
const selectedEventTypes = computed({
  get: () => splitEventTypes(form.value.eventTypes)
    .filter(k => OFFERED_EVENT_VALUES.value.has(k)),
  set: (vals) => {
    // Re-append anything the UI cannot represent so it is never lost.
    form.value.eventTypes = [...vals, ...unrepresentableEventKeys()].join(',')
  },
})

// The watched repository is the project's binding, so there is nothing to
// choose — the form only displays it. The shared store coalesces this with the
// other consumers (dock icon, list, event card).
const { slug: boundRepoLabel, resolved: bindingResolved, refresh: refreshBinding } = useForgeBinding()

// A pending lookup must not be presented as "unbound": the warning below says
// the task can never fire, which is a claim we cannot make until the server
// has answered. Only a *resolved* empty binding is genuinely unbound.
const bindingPending = computed(() => !bindingResolved.value)
const repoValueLabel = computed(() => {
  if (boundRepoLabel.value) return boundRepoLabel.value
  return bindingResolved.value ? t('task.form.eventRepoUnbound') : t('common.loading')
})

async function loadBoundRepo() {
  await refreshBinding()
}

// The read-only context block mirrors the backend's EventPromptTemplate: only
// variables relevant to the selected event types are listed. The variable set
// and its gating live in the shared registry so this block, the overview card's
// sample block and the backend cannot drift apart.
const eventContextTemplate = computed(() => {
  const transitions = new Set(selectedEventTypes.value.map(transitionOfEventKey))
  return eventContextTemplateText({
    transitions,
    repoTargetedOnly: isRepoTargetedOnly(transitions),
  })
})

// Frequency preset
const presets = computed(() => [
  { value: 'hourly', label: t('task.form.presets.hourly') },
  { value: 'daily', label: t('task.form.presets.daily') },
  { value: 'weekly', label: t('task.form.presets.weekly') },
  { value: 'monthly', label: t('task.form.presets.monthly') },
])

// Weekday labels are written out here rather than read from the locale table.
// `@intlify/unplugin-vue-i18n` compiles array messages at build time, so
// `tm('task.form.weekdays')` yields node objects in the shipped bundle while
// unit tests (no plugin) see plain strings — the app then renders
// `{"t":0,...}` / `[object Object]` for every button. Same trap recorded in
// `utils/format.ts` (`cron.weekdayNames`). Seven short literals are cheaper
// than a lookup that behaves differently in tests and in production.
const WEEKDAY_LABELS = {
  zh: ['日', '一', '二', '三', '四', '五', '六'],
  en: ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'],
}
const weekdayLabels = computed(() => WEEKDAY_LABELS[locale.value === 'zh' ? 'zh' : 'en'])

const preset = ref('daily')
const minute = ref(0)
const hour = ref(9)
const weekday = ref(1)     // 0=Sun, 1=Mon, ..., 6=Sat
const monthDay = ref(1)
const customCron = ref('')

// ── Gating script switch ──
// The switch gates whether the task carries a script at all. It is a separate
// ref rather than a computed over form.script because an empty script is a
// legitimate intermediate state while the user is about to type — deriving it
// from the content would collapse the editor the moment it is opened.
//
// Turning the switch off clears the script, so a disabled gate can never leave
// a stale script behind to run on the next schedule. The cleared text is stashed
// first and restored if the switch is turned back on: the toggle is a single
// stray click away from the editor, and without the stash an accidental
// off→on would destroy the script with no undo.
const scriptEnabled = ref(false)
const stashedScript = ref('')
watch(scriptEnabled, (on) => {
  if (on) {
    if (!form.value.script && stashedScript.value) form.value.script = stashedScript.value
    return
  }
  stashedScript.value = form.value.script
  form.value.script = ''
})

// The prompt template variables. Tokens are built here rather than written in
// the template: `{{code}}` in a template expression is Vue interpolation and
// would be parsed (and fail) instead of rendered literally.
const scriptVars = computed(() => [
  { token: '{{' + 'code' + '}}', label: t('task.form.scriptVarCode') },
  { token: '{{' + 'stdout' + '}}', label: t('task.form.scriptVarStdout') },
  { token: '{{' + 'stderr' + '}}', label: t('task.form.scriptVarStderr') },
  { token: '{{' + 'output' + '}}', label: t('task.form.scriptVarOutput') },
])

// What the script can READ (environment variables), scoped to the current
// trigger mode. Collapsed by default — an event task exposes ~20 entries.
const scriptVarsOpen = ref(false)
const triggerVars = computed(() =>
  gateScriptVarsFor(form.value.triggerMode).map((v) => ({ name: v.name, label: t(v.labelKey) })),
)

// ── Time option lists ──
// Keep the cron builder numeric; the picker uses local HH:mm or mm strings.
const pad2 = (n) => String(n).padStart(2, '0')
const runTime = computed({
  get: () => `${pad2(hour.value)}:${pad2(minute.value)}`,
  set: value => {
    const [h, m] = value.split(':').map(Number)
    hour.value = h
    minute.value = m
  },
})
const runMinute = computed({
  get: () => pad2(minute.value),
  set: value => { minute.value = Number(value) },
})
const monthDayOptions = Array.from({ length: 31 }, (_, i) => ({ value: i + 1, label: String(i + 1) }))

// Generate cron from preset
const generatedCron = computed(() => {
  const m = String(minute.value).padStart(2, '0')
  const h = String(hour.value).padStart(2, '0')
  switch (preset.value) {
    case 'hourly':  return `${m} * * * *`
    case 'daily':   return `${m} ${h} * * *`
    case 'weekly':  return `${m} ${h} * * ${weekday.value}`
    case 'monthly': return `${m} ${h} ${monthDay.value} * *`
    default:        return customCron.value
  }
})

// Effective cron expression (for submission)
const effectiveCron = computed(() => {
  return preset.value === 'custom' ? customCron.value.trim() : generatedCron.value
})

// Set preset with smart defaults
function setPreset(p) {
  if (preset.value !== 'custom' && p === 'custom') {
    // Switching to custom: pre-fill with current generated cron
    customCron.value = generatedCron.value
  }
  preset.value = p
}

// Detect preset from existing cron expression (for edit mode)
function detectPreset(cron) {
  const parts = cron.trim().split(/\s+/)
  if (parts.length !== 5) return 'custom'

  const [m, h, dom, mon, dow] = parts
  const isNumeric = (s) => /^\d+$/.test(s)

  // Hourly: M * * * * (M must be numeric, not step like */5)
  if (isNumeric(m) && h === '*' && dom === '*' && mon === '*' && dow === '*') {
    minute.value = parseInt(m)
    return 'hourly'
  }
  // Daily: M H * * *
  if (isNumeric(m) && isNumeric(h) && dom === '*' && mon === '*' && dow === '*') {
    minute.value = parseInt(m)
    hour.value = parseInt(h)
    return 'daily'
  }
  // Weekly: M H * * DOW
  if (isNumeric(m) && isNumeric(h) && dom === '*' && mon === '*' && isNumeric(dow)) {
    minute.value = parseInt(m)
    hour.value = parseInt(h)
    weekday.value = parseInt(dow)
    return 'weekly'
  }
  // Monthly: M H DOM * *
  if (isNumeric(m) && isNumeric(h) && isNumeric(dom) && mon === '*' && dow === '*') {
    minute.value = parseInt(m)
    hour.value = parseInt(h)
    monthDay.value = parseInt(dom)
    return 'monthly'
  }

  customCron.value = cron
  return 'custom'
}

// Validate form: the composable owns the shared rules (a workflow task needs
// no agent and no prompt — only a flow), this adds the cron/event/email bits
// that only exist in this page. Previously this function re-checked agent and
// prompt unconditionally, which made a workflow task impossible to create:
// the agent field is hidden in that mode and the click failed silently.
function validateForm() {
  const e = {}
  if (!form.value.name.trim()) e.name = t('task.form.nameRequired')
  if (form.value.targetKind === 'workflow') {
    if (!form.value.workflowId) e.workflowId = t('task.form.workflowRequired')
  } else {
    if (!form.value.agentId) e.agentId = t('task.form.agentRequired')
    if (!form.value.prompt.trim()) e.prompt = t('task.form.promptRequired')
  }
  if (form.value.triggerMode === 'event') {
    // An event task must subscribe to at least one event type.
    if (selectedEventTypes.value.length === 0) e.eventTypes = t('task.form.eventTypesRequired')
  } else if (form.value.triggerMode === 'email') {
    // An email task must name the mailbox it watches.
    if (!form.value.mailAccountId) e.mailAccount = t('task.form.mailAccountRequired')
  } else if (form.value.triggerMode === 'webhook') {
    // A webhook task needs nothing beyond a name / agent / prompt: the server
    // generates the token (the URL) on create.
  } else if (preset.value === 'custom' && !customCron.value.trim()) {
    e.cronExpr = t('task.form.cronRequired')
  }
  errors.value = e
  return Object.keys(e).length === 0
}

// Submit (delegates to composable, but updates cron_expr from preset)
async function submit() {
  if (!validateForm()) return
  form.value.cronExpr = effectiveCron.value
  await _submit()
}

// Initialize form on mount
onMounted(() => {
  init(props.mode === 'edit' ? props.task : null)

  // A stored script implies the gate was on; an edit must never silently drop
  // it (the switch defaults to off, which would clear it on save).
  scriptEnabled.value = !!(props.task?.script || '').trim()

  if (props.mode === 'edit' && props.task) {
    preset.value = detectPreset(props.task.cronExpr)
  } else {
    preset.value = 'daily'
    const now = new Date()
    hour.value = now.getHours()
    minute.value = 0
    weekday.value = 1
    monthDay.value = 1
    customCron.value = ''
  }

  if (agents.value.length === 0) {
    loadAgents()
  }
  // The conversation picker needs the project's conversations; an edit that is
  // already bound needs them to render its title rather than a bare id.
  if (props.mode === 'edit' && props.task?.targetSessionId) {
    void loadChatSessions()
  }
  // Only needed when the user switches to event mode, but loading it eagerly
  // avoids a visible delay on that switch.
  void loadBoundRepo()
})
</script>

<style scoped>
.task-form-page {
  display: flex;
  flex-direction: column;
  height: 100%;
  overflow: hidden;
  background: var(--panel-page-bg);
}

/* Compact header — unified with list/detail/settings/proxy headers */
.form-header {
  display: flex;
  align-items: center;
  height: var(--header-height);
  padding: 0 var(--space-2) 0 var(--space-6);
  flex-shrink: 0;
  gap: var(--space-3);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
}

/* Scrollable form content */
.form-scroll {
  flex: 1;
  overflow-y: auto;
  padding: var(--space-4);
  display: flex;
  flex-direction: column;
  gap: var(--space-4);
}

.saving-indicator {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-3);
  background: rgba(34, 197, 94, 0.1);
  color: #16a34a;
  padding: var(--space-3) var(--space-6);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  margin-bottom: var(--space-2);
}

/* Accent (green) saving strip keeps its own tint; the primary button's
   accent background needs the white arc override instead. */
.saving-indicator .saving-spinner {
  --li-color: #16a34a;
}

.fbtn-primary .action-btn-spinner {
  --li-color: #fff;
}

.form-section {
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  padding: var(--space-5);
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
}

.form-section.flex-fill {
  flex: 1;
  background: var(--bg-secondary, #f8f9fa);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-md);
  padding: var(--space-5);
  gap: var(--space-5);
}

.section-title {
  margin: 0 0 var(--space-1) 0;
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

.prompt-group {
  flex: 1;
}

/* Gating-script switch row. Layout only: the switch's shape (44x26, thumb,
   track colours) lives in css/components.css as `.settings-item__switch*` and
   must not be redeclared here — a scoped geometry rule would outrank it. */
.script-switch-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  cursor: pointer;
}

.script-switch-label {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
}

/* ── Gating script guide ──
   A tinted info panel that documents the gate semantics and the four prompt
   template variables. Replaces the placeholder-only explanation: a
   placeholder vanishes on the first keystroke and cannot be styled. */
.script-guide {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-sm);
  /* Accent-tinted rather than a warning yellow: this is reference material,
     not a problem to fix. */
  background: color-mix(in srgb, var(--accent-color) 6%, var(--bg-secondary));
  border: 1px solid color-mix(in srgb, var(--accent-color) 22%, var(--border-color));
}

.script-guide-head {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary, #1a1a1a);
}

/* Collapsible header for the trigger-context list. A button so it is reachable
   by keyboard; the reset below keeps it visually identical to the static
   header above, so the two panels read as one block. */
.script-guide-toggle {
  width: 100%;
  padding: 0;
  border: 0;
  background: none;
  font: inherit;
  cursor: pointer;
  text-align: left;
}

.script-guide-caret {
  margin-left: auto;
  flex-shrink: 0;
  color: var(--text-muted, #6b7280);
  transition: transform var(--duration-fast, 0.1s) ease;
}

.script-guide-caret.is-open {
  transform: rotate(180deg);
}

.script-guide-icon {
  color: var(--accent-color);
  flex-shrink: 0;
}

.script-guide-intro {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: var(--line-height-normal);
  color: var(--text-secondary, #666);
}

.script-guide-vars-title {
  margin-top: var(--space-1);
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-muted, #6b7280);
}

.script-guide-vars {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  margin: 0;
  padding: 0;
  list-style: none;
}

.script-guide-var {
  display: flex;
  align-items: baseline;
  gap: var(--space-3);
}

/* The token is the thing the user copies, so it gets a distinct chip. */
.script-guide-token {
  flex-shrink: 0;
  min-width: calc(84 * var(--dp));
  padding: 1px var(--space-3);
  border-radius: var(--radius-xs);
  background: var(--bg-primary, #fff);
  border: 1px solid var(--border-color, #e5e5e5);
  color: var(--accent-color);
  font-family: var(--font-mono);
  font-size: var(--font-size-xs);
  text-align: center;
}

.script-guide-label {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
}

/* Agent display button */
.agent-display {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: 1px solid var(--border-color, #d1d5db);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-md);
  background: var(--bg-primary, #fff);
  color: var(--text-primary, #1a1a1a);
  box-sizing: border-box;
  cursor: pointer;
  text-align: left;
  font-family: inherit;
  transition: all var(--duration-slow) ease;
}

.agent-display:focus {
  border-color: var(--accent-color, #0066cc);
  box-shadow: 0 0 0 calc(3 * var(--dp)) rgba(0, 102, 204, 0.1);
  outline: none;
}

@media (hover: hover) {
  .agent-display:hover {
    border-color: var(--accent-color, #0066cc);
  }
}

.agent-display-detail {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.agent-display-name {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  font-weight: var(--font-weight-medium);
}

.agent-display-tags {
  display: flex;
  gap: var(--space-2);
}

.agent-display-tag {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
}

.agent-display-tag.backend-tag {
  background: rgba(0, 102, 204, 0.1);
  color: var(--accent-color, #0066cc);
  text-transform: lowercase;
}

.agent-display-tag.model-tag {
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted, #999);
  max-width: calc(120 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.agent-display-placeholder {
  flex: 1;
  color: var(--text-muted, #9ca3af);
  font-size: var(--font-size-md);
}

.agent-display-icon {
  flex-shrink: 0;
  color: var(--text-muted, #9ca3af);
}

.prompt-textarea {
  height: 100%;
  min-height: calc(280 * var(--dp));
}

.mail-gates {
  display: flex;
  flex-direction: column;
  gap: var(--space-2, 4px);
}
.mail-attach-check {
  margin-top: var(--space-2, 4px);
}
/* Read-only display of the project's bound repository. */
.event-repo-readonly {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary, #f8f9fa);
  color: var(--text-primary, #1a1a1a);
  font-size: var(--font-size-sm);
}
.event-repo-readonly.unbound {
  color: var(--text-muted, #999);
  font-style: italic;
}

/* Soft warning: saving is allowed, but the task can never fire. */
.form-warning {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  margin-top: var(--space-2);
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-yellow, #eab308) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--color-yellow, #eab308) 35%, transparent);
  color: var(--color-yellow, #a16207);
  font-size: var(--font-size-xs);
}

.form-error-general {
  background: rgba(239, 68, 68, 0.1);
  padding: var(--space-4) var(--space-5);
  border-radius: var(--radius-md);
  margin-top: var(--space-3);
}

/* Preset buttons */
.webhook-regen-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-md, 6px);
  background: transparent;
  color: var(--text-secondary, #666);
  cursor: pointer;
}
.webhook-regen-btn:hover:not(:disabled) {
  background: var(--bg-tertiary, #eef1f4);
  color: var(--accent-color, #0066cc);
}
.webhook-regen-btn:disabled {
  opacity: var(--opacity-muted, 0.5);
  cursor: not-allowed;
}

.preset-buttons {
  display: flex;
  gap: var(--space-3);
  flex-wrap: wrap;
}

/* Event trigger configuration */
.event-type-group + .event-type-group {
  margin-top: var(--space-5);
}

.event-type-group-label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted);
  margin-bottom: var(--space-3);
}

.event-type-checks {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-3) calc(14 * var(--dp));
}

.checkbox-label {
  display: inline-flex;
  align-items: center;
  gap: calc(5 * var(--dp));
  font-size: var(--font-size-md);
  color: var(--text-secondary, #4b5563);
  cursor: pointer;
}

/* Read-only event context block: visually distinct from editable inputs so the
   user can tell it will be injected verbatim and cannot be changed. */
.event-context-block {
  margin: 0;
  padding: var(--space-5) var(--space-6);
  background: var(--bg-secondary, #f9fafb);
  border: 1px dashed var(--border-color, #d1d5db);
  border-radius: var(--radius-md);
  font-size: var(--font-size-sm);
  line-height: var(--line-height-relaxed);
  color: var(--text-secondary, #4b5563);
  white-space: pre-wrap;
  overflow-wrap: break-word;
  overflow-x: auto;
}

.preset-btn {
  padding: var(--space-2) var(--space-6);
  border: 1px solid var(--border-color, #d1d5db);
  border-radius: var(--radius-lg);
  background: var(--bg-primary, #fff);
  color: var(--text-secondary, #4b5563);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  transition: all var(--duration-slow) ease;
}

@media (hover: hover) {
  .preset-btn:hover {
    border-color: var(--accent-color, #0066cc);
    color: var(--accent-color, #0066cc);
  }
}

.preset-btn.active {
  background: var(--accent-color, #0066cc);
  color: #fff;
  border-color: var(--accent-color, #0066cc);
}

/* Execution mode: two cards instead of two buttons. The explanation has to sit
   on the card — "a new session each run" was read as a visible conversation in
   the chat area, while it is a task-only session that never appears there. */
.execution-mode-cards {
  display: grid;
  grid-template-columns: 1fr 1fr;
  gap: var(--space-3);
}

.execution-mode-card {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-3) var(--space-4);
  border: 1px solid var(--border-color, #d1d5db);
  border-radius: var(--radius-lg);
  background: var(--bg-primary, #fff);
  text-align: left;
  cursor: pointer;
  transition: border-color var(--duration-slow) ease, background var(--duration-slow) ease;
}

.execution-mode-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, #111827);
}

.execution-mode-desc {
  font-size: var(--font-size-xs);
  line-height: var(--line-height-snug);
  color: var(--text-muted, #6b7280);
}

.execution-mode-card.active {
  border-color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 8%, var(--bg-primary, #fff));
}

.execution-mode-card.active .execution-mode-title {
  color: var(--accent-color, #0066cc);
}

@media (hover: hover) {
  .execution-mode-card:hover {
    border-color: var(--accent-color, #0066cc);
  }
}

@media (max-width: 640px) {
  .execution-mode-cards {
    grid-template-columns: 1fr;
  }
}

/* Time selectors */
.time-selectors {
  background: var(--bg-tertiary, #f3f4f6);
  border-radius: var(--radius-md);
  padding: var(--space-5) var(--space-6);
  border: 1px solid var(--border-color, #e5e7eb);
}

.time-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
}

.mt-2 {
  margin-top: var(--space-3);
}

.time-column {
  display: flex;
  flex-direction: column;
}

.time-label {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-secondary, #4b5563);
  flex-shrink: 0;
}

/* Weekday buttons */
.weekday-buttons {
  display: flex;
  gap: var(--space-2);
  flex-wrap: wrap;
}

.weekday-btn {
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  border: 1px solid var(--border-color, #d1d5db);
  border-radius: var(--radius-sm);
  background: var(--bg-primary, #fff);
  color: var(--text-secondary, #4b5563);
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: all var(--duration-slow) ease;
}

@media (hover: hover) {
  .weekday-btn:hover {
    border-color: var(--accent-color, #0066cc);
    color: var(--accent-color, #0066cc);
  }
}

.weekday-btn.active {
  background: var(--accent-color, #0066cc);
  color: #fff;
  border-color: var(--accent-color, #0066cc);
}

/* Cron display */
.cron-display {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  padding: var(--space-4) var(--space-6);
  background: var(--bg-tertiary, #f3f4f6);
  border: 1px solid var(--border-color, #e5e7eb);
  border-radius: var(--radius-md);
}

.cron-display code {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--accent-color, #0066cc);
  font-family: var(--font-mono);
}

.cron-humanize {
  font-size: var(--font-size-sm);
  color: var(--text-secondary, #6b7280);
}

/* Radio group */
.radio-group {
  display: flex;
  flex-direction: row;
  gap: var(--space-7);
  flex-wrap: wrap;
}

.radio-label {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  cursor: pointer;
}

/* Fixed bottom bar */
.form-footer {
  display: flex;
  flex-wrap: nowrap;
  align-items: center;
  justify-content: flex-end;
  justify-content: safe flex-end;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
  background: var(--bg-primary, #ffffff);
  border-top: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
  overflow-x: auto;
  overflow-y: hidden;
}

/* Animations */
.slide-down {
  animation: slideDown 0.2s ease-out;
}

@keyframes slideDown {
  from { opacity: 0; transform: translateY(-10px); }
  to { opacity: 1; transform: translateY(0); }
}
</style>
