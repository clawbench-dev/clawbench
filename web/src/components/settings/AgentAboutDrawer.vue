<template>
  <!-- "About this agent": everything that is a FACT about the agent rather than
       a setting — usage counts, the ACP command, the capability snapshot and the
       integration self-test. All four used to sit inline on the settings page,
       where they made it several screens long for no editing benefit. -->
  <BottomSheet
    :open="open"
    :title="t('settings.items.agentAboutSection')"
    auto
    @close="emit('close')"
  >
    <div class="agent-about">
      <!-- Usage counts. The session row is a DRILL-DOWN — the number alone cannot
           answer "which conversations?", and the answer spans projects, so it
           closes this sheet and opens the paged session page. The task count has
           no such page and stays a plain row. -->
      <div class="agent-about__list">
        <button
          type="button"
          class="agent-about__row"
          data-action="agent-sessions"
          @click="emit('openSessions')"
        >
          <span class="agent-about__text">
            <span class="agent-about__label">{{ t('settings.items.agentSessionCountLabel') }}</span>
            <span class="agent-about__desc">{{ t('settings.items.agentSessionCountDesc') }}</span>
          </span>
          <span class="agent-about__value">
            {{ t('settings.items.agentSessionCount', { count: agent?.sessionCount ?? 0 }) }}
            <ChevronRight :size="14" class="agent-about__chevron" />
          </span>
        </button>
        <div class="agent-about__row agent-about__row--static" data-role="agent-task-count">
          <span class="agent-about__text">
            <span class="agent-about__label">{{ t('settings.items.agentTaskCountLabel') }}</span>
            <span class="agent-about__desc">{{ t('settings.items.agentTaskCountDesc') }}</span>
          </span>
          <span class="agent-about__value">
            {{ t('settings.items.agentTaskCount', { count: agent?.taskCount ?? 0 }) }}
          </span>
        </div>
      </div>

      <!-- ACP command. Editable only for agents auto-discovery does not own —
           for a spec-backed agent the server rewrites the column on every rescan,
           so an input here would quietly undo itself. The caution is visible
           before typing, not only in an error. -->
      <div v-if="showCommand" class="agent-about__block" data-role="agent-acp-command">
        <div class="agent-about__block-title">{{ t('settings.items.agentAcpCommand') }}</div>
        <p class="agent-about__block-desc">
          {{ t(editableCommand ? 'settings.items.agentAcpCommandDesc' : 'settings.items.agentAcpCommandDescBuiltin') }}
        </p>
        <div v-if="editableCommand" class="agent-about__command-edit">
          <input
            class="agent-about__input"
            data-role="acp-command-input"
            type="text"
            :value="commandDraft"
            :disabled="savingCommand"
            :aria-label="t('settings.items.agentAcpCommand')"
            @input="commandDraft = ($event.target as HTMLInputElement).value"
          />
          <button
            type="button"
            class="fbtn fbtn-primary"
            data-action="acp-command-save"
            :disabled="savingCommand || !commandDirty"
            @click="saveCommand"
          >{{ t('common.save') }}</button>
        </div>
        <code v-else class="agent-about__command">{{ agent?.acpCommand || '—' }}</code>
        <p class="agent-about__note">
          <Info :size="12" class="agent-about__note-icon" />
          <span>{{ t('settings.items.agentAcpCommandWarning') }}</span>
        </p>
        <div v-if="commandError" class="agent-about__error">{{ commandError }}</div>
      </div>

      <!-- Capability snapshot, read from the same cache the mode / effort pickers
           use. Re-read whenever the sheet opens: a probe that ran after this page
           was painted never reaches it otherwise. -->
      <div class="agent-about__block">
        <div class="agent-about__block-title">{{ t('settings.items.agentCapabilitiesTitle') }}</div>
        <AgentCapabilityTable :agent="agent" :state="capState" />
      </div>

      <!-- Integration self-test. Deliberately last inside this sheet: it is a
           diagnostic, not an attribute of the agent. -->
      <div class="agent-about__block">
        <div class="agent-about__block-title">{{ t('settings.items.agentSelfTestSection') }}</div>
        <div class="agent-about__selftest-actions">
          <button
            type="button"
            class="fbtn agent-about__selftest-btn"
            :disabled="selfTest.testing.value"
            @click="handleSelfTest"
          >
            <Activity :size="14" class="agent-about__selftest-icon" />
            <span>{{ selfTest.testing.value ? t('settings.items.agentSelfTestRunning') : t('settings.items.agentSelfTest') }}</span>
          </button>
          <!-- Opt-in real turn. Separate button because it costs tokens: a user
               checking configuration should not pay for a model call. -->
          <button
            type="button"
            class="fbtn agent-about__selftest-btn"
            :disabled="selfTest.testing.value"
            :title="t('settings.items.agentSelfTestDeepHint')"
            @click="handleSelfTestDeep"
          >
            <Zap :size="14" class="agent-about__selftest-icon" />
            <span>{{ t('settings.items.agentSelfTestDeep') }}</span>
          </button>
        </div>

        <!-- Deep run outcome: the model's own words are the proof. -->
        <div v-if="selfTest.deepResult.value" class="agent-about__selftest-deep">
          <div class="agent-about__selftest-deep-line">
            {{ t('settings.items.agentSelfTestDeepReply', { reply: selfTest.deepResult.value.reply ?? '' }) }}
          </div>
          <div class="agent-about__selftest-deep-meta">
            {{ t('settings.items.agentSelfTestDeepMeta', {
              transport: selfTest.deepResult.value.transport ?? '',
              stopReason: selfTest.deepResult.value.stopReason ?? '',
              ms: selfTest.deepResult.value.durationMs ?? 0,
            }) }}
          </div>
        </div>

        <div v-if="selfTest.error.value" class="agent-about__selftest-error">
          {{ selfTest.error.value }}
        </div>

        <!-- NOT an `v-else-if`: when a real-turn run is REFUSED, the error and
             the static checks arrive together, and the rows are the only thing
             that says which check blocked it. -->
        <div
          v-if="selfTest.result.value"
          class="agent-about__selftest-result"
          :class="{ 'agent-about__selftest-result--fail': !selfTest.result.value.ok }"
        >
          <div class="agent-about__selftest-summary">
            {{ t('settings.items.agentSelfTestSummary', {
              passed: selfTest.result.value.passed,
              warned: selfTest.result.value.warned,
              failed: selfTest.result.value.failed,
            }) }}
          </div>
          <ul class="agent-about__selftest-list">
            <li
              v-for="check in selfTest.result.value.checks"
              :key="check.key"
              class="agent-about__selftest-check"
              :class="`agent-about__selftest-check--${check.status}`"
            >
              <span class="agent-about__selftest-status">{{ selfTestStatusLabel(check.status) }}</span>
              <span class="agent-about__selftest-key">{{ t(`settings.items.agentSelfTestCheck.${check.key}`) }}</span>
              <span v-if="check.detail" class="agent-about__selftest-detail">{{ check.detail }}</span>
            </li>
          </ul>
        </div>
      </div>
    </div>

    <template #footer>
      <button type="button" class="fbtn fbtn--lg" data-action="about-done" @click="emit('close')">
        {{ t('common.close') }}
      </button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Activity, ChevronRight, Info, Zap } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import AgentCapabilityTable from './AgentCapabilityTable.vue'
import { useAgents, getAgentAcpState, type AcpState, type AgentRecord } from '@/composables/useAgents'
import { useAgentSelfTest, type AgentSelfTestCheck } from '@/composables/useAgentSelfTest'
import { useSettingsConfig } from '@/composables/useSettingsConfig'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  open: boolean
  agent: AgentRecord | null
}>()

const emit = defineEmits<{
  close: []
  /**
   * Leave this sheet for the "conversations using this agent" page. A
   * NAVIGATION, not a data load: the list is paged and cross-project, so it
   * lives on its own page rather than inside a sheet.
   */
  openSessions: []
}>()

const { t } = useI18n()
const { loadAgents } = useAgents()
const { patchAgentField } = useSettingsConfig()
const selfTest = useAgentSelfTest()

const capState = ref<AcpState | null>(null)

const isAppAgent = computed(() => !!props.agent?.sourceApp)
const isCustomAcpAgent = computed(() => props.agent?.backend === 'custom-acp')
/**
 * Whether auto-discovery owns `acp_command`.
 *
 * The server computes this (`backendHasSpec`, from model.FindSpecByBackend) and
 * applies the same predicate in its PATCH guard, so the UI cannot offer an edit
 * the API rejects — or hide one it would accept.
 */
const hasBackendSpec = computed(() => props.agent?.backendHasSpec === true)

/**
 * A custom ACP agent keeps the row even before its command is set: without it
 * there would be no way to make the agent runnable.
 */
const showCommand = computed(() => !!props.agent?.acpCommand || isCustomAcpAgent.value)
const editableCommand = computed(
  () => showCommand.value && !hasBackendSpec.value && !isAppAgent.value,
)

const commandDraft = ref('')
const commandError = ref('')
const savingCommand = ref(false)
const commandDirty = computed(() => commandDraft.value !== (props.agent?.acpCommand ?? ''))

async function refreshSnapshot() {
  const id = props.agent?.id ?? ''
  capState.value = id ? getAgentAcpState(id) : null
  try {
    // The list carries the capability bits; a probe that ran during a later turn
    // never reaches an already-open page, so re-read instead of making the user
    // reload.
    await loadAgents(true)
  } catch {
    // A failed refresh must not block a read-only view; keep the cached copy.
  }
  capState.value = id ? getAgentAcpState(id) : null
}

watch(
  () => props.open,
  (open) => {
    if (!open) return
    commandDraft.value = props.agent?.acpCommand ?? ''
    commandError.value = ''
    void refreshSnapshot()
  },
  { immediate: true },
)

async function saveCommand() {
  const a = props.agent
  if (!a || savingCommand.value || !commandDirty.value) return
  savingCommand.value = true
  commandError.value = ''
  try {
    await patchAgentField(a.id, 'acp_command', commandDraft.value)
  } catch (err) {
    // The command runs with the server's privileges and the API validates it, so
    // the server's own reason is what the user has to read.
    commandError.value = err instanceof Error && err.message ? err.message : t('settings.saveFailed')
  } finally {
    savingCommand.value = false
  }
}

/** Run the integration self-test for the agent currently on screen. */
async function handleSelfTest() {
  const id = props.agent?.id
  if (!id) return
  await selfTest.run(id)
}

/**
 * Run one REAL turn. Confirms the agent can actually answer, not just that its
 * configuration is self-consistent — but it costs tokens, so it is a separate
 * button the user has to press deliberately.
 */
async function handleSelfTestDeep() {
  const id = props.agent?.id
  if (!id) return
  await selfTest.runDeep(id)
}

/** Short label for a check status (ok / warn / fail). */
function selfTestStatusLabel(status: AgentSelfTestCheck['status']): string {
  switch (status) {
    case 'ok':
      return t('settings.items.agentSelfTestStatusOk')
    case 'warn':
      return t('settings.items.agentSelfTestStatusWarn')
    default:
      return t('settings.items.agentSelfTestStatusFail')
  }
}

// A failure from the previous agent must not follow the user to the next one.
watch(
  () => props.agent?.id,
  () => {
    commandError.value = ''
    commandDraft.value = props.agent?.acpCommand ?? ''
  },
)
</script>

<style scoped>
.agent-about {
  display: flex;
  flex-direction: column;
  gap: var(--space-7);
  padding: var(--space-6) var(--space-7);
}

/* Two plain usage rows in the same bordered box the capability table uses:
   they are one kind of thing (facts about this agent) stated once, not two
   separate cards. */
.agent-about__list {
  overflow: hidden;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
}

.agent-about__row {
  display: flex;
  align-items: center;
  gap: var(--space-5);
  width: 100%;
  padding: var(--space-4) var(--space-5);
  border: none;
  border-radius: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
}

button.agent-about__row {
  cursor: pointer;
}

button.agent-about__row:active {
  background: var(--bg-tertiary);
}

.agent-about__row + .agent-about__row {
  border-top: 1px solid var(--border-color);
}

.agent-about__text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.agent-about__label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.agent-about__desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.agent-about__value {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}

.agent-about__chevron {
  flex-shrink: 0;
  color: var(--text-muted);
}

.agent-about__block {
  display: flex;
  flex-direction: column;
  gap: var(--space-3);
}

.agent-about__block-title {
  font-size: var(--font-size-xs);
  letter-spacing: calc(0.4 * var(--dp));
  color: var(--text-muted);
}

.agent-about__block-desc {
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-normal);
  color: var(--text-secondary);
}

.agent-about__command-edit {
  display: flex;
  align-items: center;
  gap: var(--space-4);
}

.agent-about__input {
  flex: 1;
  min-width: 0;
  padding: var(--space-2) var(--space-4);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-family: var(--font-mono);
  font-size: var(--font-size-lg);
}

.agent-about__input:focus {
  outline: none;
  border-color: var(--accent-color);
}

.agent-about__command {
  padding: var(--space-3) var(--space-4);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  font-family: var(--font-mono);
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  word-break: break-all;
}

.agent-about__note {
  display: flex;
  align-items: flex-start;
  gap: var(--space-2);
  margin: 0;
  font-size: var(--font-size-sm);
  line-height: var(--line-height-snug);
  color: var(--text-muted);
}

.agent-about__note-icon {
  flex-shrink: 0;
  margin-top: 2px;
}

.agent-about__error {
  font-size: var(--font-size-sm);
  color: var(--color-red);
}

/* ── Integration self-test ──────────────────────────────────────────────── */

.agent-about__selftest-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.agent-about__selftest-btn {
  flex: 0 0 auto;
}

.agent-about__selftest-icon {
  flex-shrink: 0;
}

.agent-about__selftest-deep {
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-6);
  background: var(--bg-secondary);
  border-left: 2px solid #22c55e;
}

.agent-about__selftest-deep-line {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  line-height: var(--line-height-snug);
  overflow-wrap: anywhere;
}

.agent-about__selftest-deep-meta {
  margin-top: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.agent-about__selftest-error {
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-6);
  font-size: var(--font-size-md);
  color: #ef4444;
  background: color-mix(in srgb, #ef4444 10%, var(--bg-primary));
}

/* Status colors follow the settings panel's connectivity-test results
   (SettingsGroupPanel: #22c55e / #f59e0b / #ef4444) rather than introducing new
   tokens — there is no --color-warning in variables.css, and a var() with a
   fallback silently resolves to nothing when the token is absent. */
.agent-about__selftest-result {
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-6);
  background: var(--bg-secondary);
  border-left: 2px solid #22c55e;
}

/* A failing run is the case the user must not miss, so it changes the rail. */
.agent-about__selftest-result--fail {
  border-left-color: #ef4444;
}

.agent-about__selftest-summary {
  margin-bottom: var(--space-3);
  font-size: var(--font-size-md);
  color: var(--text-secondary);
}

.agent-about__selftest-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.agent-about__selftest-check {
  display: grid;
  grid-template-columns: 3.5em 1fr;
  gap: 0 var(--space-4);
  font-size: var(--font-size-md);
  line-height: var(--line-height-snug);
}

.agent-about__selftest-status {
  font-weight: 600;
  color: var(--text-muted);
}

.agent-about__selftest-check--ok .agent-about__selftest-status {
  color: #22c55e;
}

.agent-about__selftest-check--warn .agent-about__selftest-status {
  color: #f59e0b;
}

.agent-about__selftest-check--fail .agent-about__selftest-status {
  color: #ef4444;
}

.agent-about__selftest-key {
  color: var(--text-primary);
}

/* Detail spans the full row: it explains WHY a check failed, and wrapping it
   under the status column made long paths unreadable. */
.agent-about__selftest-detail {
  grid-column: 2;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}
</style>
