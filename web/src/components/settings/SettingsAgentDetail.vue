<template>
  <!-- Fallback for a stale reference: the deep link (or a lingering nav-stack
       entry) can point at an agent that no longer exists — it was deleted, or
       dropped by a rescan. Without this branch the page rendered an empty shell
       (no cards) with only a copy/delete pair, and delete silently no-opped.
       Gated on agentsLoaded so a valid agent does not flash this before the
       list has been fetched. -->
  <div v-if="agentMissing" class="settings-agent-detail settings-agent-detail--missing">
    <UserX :size="32" class="settings-agent-detail__missing-icon" />
    <span class="settings-agent-detail__missing-title">{{ t('settings.items.agentNotFound') }}</span>
    <span class="settings-agent-detail__missing-hint">{{ t('settings.items.agentNotFoundHint') }}</span>
    <button class="fbtn fbtn-primary" @click="emit('back')">
      <ArrowLeft :size="14" />
      <span>{{ t('settings.items.agentBackToList') }}</span>
    </button>
  </div>
  <div v-else class="settings-agent-detail">
    <!-- App-provided agent: its persona is owned by the app, so the page says
         where it comes from. Skills and MCP are editable like any other agent
         (the app manifest overwrites them on upgrade). -->
    <div v-if="isAppAgent" class="settings-agent-detail__app-banner">
      <AppWindow :size="18" class="settings-agent-detail__app-banner-icon" />
      <div class="settings-agent-detail__app-banner-text">
        <div class="settings-agent-detail__app-banner-title">
          {{ t('settings.items.agentAppManaged', { app: sourceAppName }) }}
        </div>
        <div class="settings-agent-detail__app-banner-desc">
          {{ t('settings.items.agentAppManagedDesc') }}
        </div>
      </div>
    </div>
    <SettingsCard
      v-for="group in groups"
      :key="group.key"
      :title="group.title"
    >
      <!-- Refresh-all for the lists this card picks from (models, thinking
           levels, modes, agent config options). It sits on the AI backend
           card's header because every one of those lists is reported by that
           backend — the same place and behaviour as the chat session sheet's
           refresh. -->
      <template v-if="group.key === 'header-backend'" #actions>
        <RefreshButton
          v-if="canRefresh"
          class="refresh-btn"
          :loading="refreshing"
          :disabled="refreshing"
          :title="t('chat.sessionSetting.refresh')"
          @click.stop="refresh()"
        />
      </template>
      <template v-for="item in group.items" :key="item.key">
        <!-- Custom avatar: a dedicated row (SettingsItem has no image control).
             It leads the Identity card so the avatar sits with the name. -->
        <div v-if="item.type === 'avatar'" class="settings-agent-detail__avatar-row">
          <AgentIcon :backend="agent?.backend || ''" :name="agent?.name" :avatar="agent?.avatar" size="xl" />
          <button v-if="!isAppAgent" class="fbtn settings-agent-detail__avatar-btn" @click="avatarPickerOpen = true">
            {{ t('settings.items.agentAvatarChange') }}
          </button>
        </div>
        <!-- Drill-down row: a dedicated type (like `avatar`) because the generic
             SettingsItem has no clickable row that also shows a value — `action`
             renders no right-hand text and `info` swallows clicks. -->
        <button
          v-else-if="item.type === 'nav'"
          class="settings-agent-detail__nav-row"
          data-action="agent-sessions"
          @click="emit('openSessions', agentId)"
        >
          <span class="settings-agent-detail__nav-text">
            <span class="settings-agent-detail__nav-label">{{ item.label }}</span>
            <span v-if="item.description" class="settings-agent-detail__nav-desc">{{ item.description }}</span>
          </span>
          <span class="settings-agent-detail__nav-value">
            {{ item.value }}
            <ChevronRight :size="14" class="settings-agent-detail__nav-chevron" />
          </span>
        </button>
        <!-- Model source: one row, opens the three-way picker. The sheet owns
             the inline provider/token forms, so this row stays a plain
             drill-down with the current value. -->
        <button
          v-else-if="item.type === 'model-source'"
          class="settings-agent-detail__model-source-row"
          data-action="agent-model-source"
          @click="modelSourceOpen = true"
        >
          <span class="settings-agent-detail__nav-text">
            <span class="settings-agent-detail__nav-label">{{ item.label }}</span>
            <span v-if="item.description" class="settings-agent-detail__nav-desc">{{ item.description }}</span>
          </span>
          <span class="settings-agent-detail__nav-value">
            {{ item.value }}
            <ChevronRight :size="14" class="settings-agent-detail__nav-chevron" />
          </span>
        </button>
        <!-- Capability snapshot: read-only, so it opens a dialog. Same
             drill-down language as `nav` (which is hardwired to sessions). -->
        <button
          v-else-if="item.type === 'capabilities'"
          class="settings-agent-detail__nav-row"
          data-action="agent-capabilities"
          @click="openCapabilities"
        >
          <span class="settings-agent-detail__nav-text">
            <span class="settings-agent-detail__nav-label">{{ item.label }}</span>
            <span v-if="item.description" class="settings-agent-detail__nav-desc">{{ item.description }}</span>
          </span>
          <span class="settings-agent-detail__nav-value">
            {{ item.value }}
            <ChevronRight :size="14" class="settings-agent-detail__nav-chevron" />
          </span>
        </button>
        <!-- Capability rows: MCP policy and the skill whitelist. The checklists
             used to sit inline in their own cards and made this page very long;
             the row now carries the state and opens the drawer. -->
        <button
          v-else-if="item.type === 'mcp-policy' || item.type === 'skills-policy' || item.type === 'kb-policy'"
          class="settings-agent-detail__nav-row settings-agent-detail__cap-row"
          :class="{ 'settings-agent-detail__cap-row--muted': item.disabled }"
          :data-action="item.key"
          :disabled="item.disabled"
          @click="openCapabilityRow(item.key)"
        >
          <span class="settings-agent-detail__cap-icon">
            <Plug v-if="item.type === 'mcp-policy'" :size="15" />
            <Sparkles v-else-if="item.type === 'skills-policy'" :size="15" />
            <BookOpen v-else :size="15" />
          </span>
          <span class="settings-agent-detail__nav-text">
            <span class="settings-agent-detail__nav-label">{{ item.label }}</span>
            <span v-if="item.description" class="settings-agent-detail__nav-desc">{{ item.description }}</span>
          </span>
          <span class="settings-agent-detail__nav-value">
            {{ item.value }}
            <ChevronRight v-if="!item.disabled" :size="14" class="settings-agent-detail__nav-chevron" />
          </span>
        </button>
        <!-- Which AI this agent runs on, with the agent's own mark. The switch
             action lives on this row rather than in the page's bottom action
             row: changing the AI is an edit of this card, not an operation on
             the agent. -->
        <div v-else-if="item.type === 'backend'" class="settings-agent-detail__backend-row">
          <AgentIcon :backend="agent?.backend || ''" size="lg" />
          <span class="settings-agent-detail__backend-name">{{ backendDisplayName }}</span>
          <button
            class="fbtn settings-agent-detail__backend-change"
            data-action="agent-switch-backend"
            :disabled="switchingBackend || syncingBackend"
            @click="openSwitchBackend"
          >
            <Cpu :size="14" class="settings-agent-detail__action-icon" />
            <span>{{ t('settings.items.agentBackendChange') }}</span>
          </button>
        </div>
        <!-- Post-switch placeholder: the new backend's lists are being fetched,
             so the rows that show them stay hidden until the probe answers. -->
        <div v-else-if="item.type === 'sync'" class="settings-agent-detail__sync-row">
          <LoadingIndicator size="sm" inline />
          <span class="settings-agent-detail__sync-text">{{ t('settings.items.agentBackendSyncing') }}</span>
        </div>
        <!-- Preferred model with nothing to pick (built-in agent and no model
             provider configured). A dedicated row because it has to carry a
             warning mark AND lead somewhere: the generic SettingsItem row has
             no clickable warning. -->
        <button
          v-else-if="item.type === 'model-missing'"
          class="settings-agent-detail__model-missing-row"
          data-action="agent-model-missing"
          @click="emit('navigate', 'providers')"
        >
          <AlertTriangle :size="16" class="settings-agent-detail__model-missing-icon" />
          <span class="settings-agent-detail__nav-text">
            <span class="settings-agent-detail__nav-label">{{ item.label }}</span>
            <span v-if="item.description" class="settings-agent-detail__nav-desc">{{ item.description }}</span>
          </span>
          <span class="settings-agent-detail__nav-value settings-agent-detail__model-missing-action">
            {{ item.value }}
            <ChevronRight :size="14" class="settings-agent-detail__nav-chevron" />
          </span>
        </button>
        <SettingsItem
          v-else
          :label="item.label || ''"
          :description="item.description"
          :note="item.note"
          :type="item.type"
          :model-value="getItemValue(item)"
          :options="item.options"
          :warning="item.warning"
          :disabled="item.disabled"
          :force-close="activeKey !== null && activeKey !== item.key"
          @update:model-value="(v: unknown) => handleUpdate(item, v)"
          @edit-toggle="(open: boolean) => handleEditToggle(item.key, open)"
        />
      </template>
    </SettingsCard>
    <!-- Tool grant. Only meaningful for the built-in backend, whose tools are
         ClawBench's own; an external CLI ships its tools and ignores this. -->
    <SettingsCard v-if="isBuiltinBackend" :title="t('settings.items.toolPolicySection')">
      <AgentToolPolicySection :agent="agent ?? null" />
    </SettingsCard>

    <!-- MCP policy and the per-agent skill whitelist are drill-down rows in the
         capability card: both lists are long and were crowding the page. Each
         opens a drawer built on the same shell (AgentCapabilityDrawer). -->
    <AgentMCPDrawer :open="mcpDrawerOpen" :agent="agent ?? null" @close="mcpDrawerOpen = false" />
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
      :app-agent="isAppAgent"
      @close="skillsDrawerOpen = false"
      @toggle="toggleSkill"
      @bulk="bulkSkills"
    />

    <!-- Copy / install / disable / delete on the same row. This page only ever
         shows an agent that IS installed, so the install button is always the
         "reinstall / upgrade" path here — the first-install entry is the welcome
         panel. Labelled accordingly, and the hint underneath says what pressing
         it does, because "Install" on a page full of installed agents reads as a
         bug. -->
    <div v-if="agent?.installCmd" class="settings-agent-detail__install-hint">
      {{ t('settings.items.agentReinstallHint') }}
    </div>
    <div class="settings-agent-detail__actions">
      <button class="fbtn settings-agent-detail__action-btn" @click="startCopy">
        <Copy :size="14" class="settings-agent-detail__action-icon" />
        <span>{{ t('settings.items.agentCopy') }}</span>
      </button>
      <!-- One-click install / reinstall. Same command the welcome panel runs
           (the server owns it), so this is the "reinstall or upgrade" path for
           an agent that is already detected but broken or out of date. Hidden
           when the backend ships no installer. -->
      <button
        v-if="agent?.installCmd"
        class="fbtn settings-agent-detail__action-btn"
        data-action="agent-install"
        @click="installDialogOpen = true"
      >
        <PackagePlus :size="14" class="settings-agent-detail__action-icon" />
        <span>{{ t('settings.items.agentReinstall') }}</span>
      </button>
      <!-- Disable / enable toggle. The default agent cannot be disabled (the
           backend refuses it too), so its button is inert with a tooltip. -->
      <button
        class="fbtn settings-agent-detail__action-btn"
        :disabled="isDefaultAgentValue"
        :title="isDefaultAgentValue ? t('settings.items.agentCannotDisableDefault') : undefined"
        @click="handleToggleDisabled"
      >
        <component :is="agent?.disabled ? Play : Ban" :size="14" class="settings-agent-detail__action-icon" />
        <span>{{ agent?.disabled ? t('settings.items.agentEnable') : t('settings.items.agentDisable') }}</span>
      </button>
      <button v-if="!isAppAgent" class="fbtn fbtn-danger settings-agent-detail__delete-btn" @click="handleDelete">
        <Trash2 :size="14" class="settings-agent-detail__delete-icon" />
        <span>{{ t('settings.items.agentDelete') }}</span>
      </button>
    </div>
    <div v-if="isAppAgent" class="settings-agent-detail__uninstall-hint">
      {{ t('settings.items.agentAppUninstallHint', { app: sourceAppName }) }}
    </div>
    <!-- Integration self-test. Runs the backend's checks against this agent's
         real configuration and prints one row per check, so a broken setup is
         diagnosable without reading server logs. Deliberately last: it is a
         diagnostic, not a configuration group, and sitting above the tool /
         MCP cards made it read as their heading. -->
    <div class="settings-agent-detail__selftest">
      <div class="settings-agent-detail__selftest-actions">
        <button
          class="fbtn settings-agent-detail__selftest-btn"
          :disabled="selfTest.testing.value"
          @click="handleSelfTest"
        >
          <Activity :size="14" class="settings-agent-detail__action-icon" />
          <span>{{ selfTest.testing.value ? t('settings.items.agentSelfTestRunning') : t('settings.items.agentSelfTest') }}</span>
        </button>
        <!-- Opt-in real turn. Separate button because it costs tokens: a user
             checking configuration should not pay for a model call. -->
        <button
          class="fbtn settings-agent-detail__selftest-btn"
          :disabled="selfTest.testing.value"
          :title="t('settings.items.agentSelfTestDeepHint')"
          @click="handleSelfTestDeep"
        >
          <Zap :size="14" class="settings-agent-detail__action-icon" />
          <span>{{ t('settings.items.agentSelfTestDeep') }}</span>
        </button>
      </div>

      <!-- Deep run outcome: the model's own words are the proof. -->
      <div v-if="selfTest.deepResult.value" class="settings-agent-detail__selftest-deep">
        <div class="settings-agent-detail__selftest-deep-line">
          {{ t('settings.items.agentSelfTestDeepReply', { reply: selfTest.deepResult.value.reply ?? '' }) }}
        </div>
        <div class="settings-agent-detail__selftest-deep-meta">
          {{ t('settings.items.agentSelfTestDeepMeta', {
            transport: selfTest.deepResult.value.transport ?? '',
            stopReason: selfTest.deepResult.value.stopReason ?? '',
            ms: selfTest.deepResult.value.durationMs ?? 0,
          }) }}
        </div>
      </div>

      <div v-if="selfTest.error.value" class="settings-agent-detail__selftest-error">
        {{ selfTest.error.value }}
      </div>

      <!-- NOT an `v-else-if`: when a real-turn run is REFUSED, the error and
           the static checks arrive together, and the rows are the only thing
           that says which check blocked it. (A successful turn sets no
           `result`, so the rows never appear for the cheap/deep mix-up that
           made the two buttons look identical.) -->
      <div
        v-if="selfTest.result.value"
        class="settings-agent-detail__selftest-result"
        :class="{ 'settings-agent-detail__selftest-result--fail': !selfTest.result.value.ok }"
      >
        <div class="settings-agent-detail__selftest-summary">
          {{ t('settings.items.agentSelfTestSummary', {
            passed: selfTest.result.value.passed,
            warned: selfTest.result.value.warned,
            failed: selfTest.result.value.failed,
          }) }}
        </div>
        <ul class="settings-agent-detail__selftest-list">
          <li
            v-for="check in selfTest.result.value.checks"
            :key="check.key"
            class="settings-agent-detail__selftest-check"
            :class="`settings-agent-detail__selftest-check--${check.status}`"
          >
            <span class="settings-agent-detail__selftest-status">{{ selfTestStatusLabel(check.status) }}</span>
            <span class="settings-agent-detail__selftest-key">{{ t(`settings.items.agentSelfTestCheck.${check.key}`) }}</span>
            <span v-if="check.detail" class="settings-agent-detail__selftest-detail">{{ check.detail }}</span>
          </li>
        </ul>
      </div>
    </div>
    <SwitchBackendDrawer
      :open="switchBackendOpen"
      :current-backend="agent?.backend ?? ''"
      :error-message="switchBackendError"
      @close="switchBackendOpen = false"
      @confirmed="handleSwitchBackend"
    />
    <CopyAgentDrawer
      :open="copying"
      :source-name="agent?.name ?? ''"
      :error-message="copyError"
      @close="copying = false"
      @confirmed="handleCopyConfirmed"
    />
    <AgentAvatarDrawer
      :open="avatarPickerOpen"
      :agent-name="agent?.name ?? ''"
      :current-avatar="agent?.avatar ?? ''"
      :current-style="agent?.avatarStyle ?? ''"
      :current-seed="agent?.avatarSeed ?? ''"
      @close="avatarPickerOpen = false"
      @saved="handleAvatarSaved"
    />
    <!-- Same dialog the welcome panel uses: command, run button, and the
         installer's own output on failure. -->
    <AgentInstallDialog
      v-if="installDialogOpen && agent?.installCmd"
      :backend-id="agent.backend"
      :backend-name="agent.name"
      :install-cmd="agent.installCmd"
      @close="installDialogOpen = false"
      @installed="handleInstalled"
    />
    <ModelSourceSheet
      :open="modelSourceOpen"
      :agent="agent ?? null"
      :providers="providers"
      :bind-provider="bindProvider"
      @close="modelSourceOpen = false"
      @changed="handleModelSourceChanged"
    />
    <!-- Read-only capability snapshot. The state is read from the same
         acpStates cache the mode/effort pickers use. -->
    <AgentCapabilitiesDrawer
      :open="capabilitiesOpen"
      :agent="agent ?? null"
      :state="capabilitiesState"
      @close="capabilitiesOpen = false"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, onMounted } from 'vue'
import { Activity, AlertTriangle, AppWindow, ArrowLeft, Ban, BookOpen, ChevronRight, Copy, Cpu, PackagePlus, Play, Plug, Sparkles, Trash2, UserX, Zap } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import SettingsItem from './SettingsItem.vue'
import { CUSTOM_OPTION_VALUE } from './settingsFieldMap'
import AgentMCPDrawer from './AgentMCPDrawer.vue'
import AgentKBDrawer from './AgentKBDrawer.vue'
import AgentSkillsDrawer from './AgentSkillsDrawer.vue'
import AgentToolPolicySection from './AgentToolPolicySection.vue'
import SettingsCard from './SettingsCard.vue'
import CopyAgentDrawer from './CopyAgentDrawer.vue'
import SwitchBackendDrawer from './SwitchBackendDrawer.vue'
import AgentAvatarDrawer from './AgentAvatarDrawer.vue'
import ModelSourceSheet from './ModelSourceSheet.vue'
import AgentCapabilitiesDrawer from './AgentCapabilitiesDrawer.vue'
import AgentInstallDialog from '@/components/AgentInstallDialog.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { bareModelId } from '@/utils/modelSelection'
import { getBackendDisplayName } from '@/utils/backendNames'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import { useAgents, populateACPStateFromCache, getAgentAcpState, type AgentRecord, type AcpState } from '@/composables/useAgents'
import { useAgentRefresh } from '@/composables/useAgentRefresh'
import { patchAgentField, patchAgentFields, useSettingsConfig } from '@/composables/useSettingsConfig'
import { useAgentSkills } from '@/composables/useAgentSkills'
import { useAgentKb } from '@/composables/useAgentKb'
import {
  enabledMcpCount,
  mcpServersWithApps,
} from '@/utils/agentCapabilities'
import type { AvatarSaveSpec } from '@/utils/avatarPolicy'
import { apiGet, apiPatch, apiPost } from '@/utils/api'
import { useHostApps } from '@/composables/useHostApps'
import type { ModelPrice } from '@/utils/modelPrice'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
import { useAgentSelfTest, type AgentSelfTestCheck } from '@/composables/useAgentSelfTest'
import '@/assets/modal-footer-btn.css'

const props = defineProps<{
  agentId: string
}>()

const emit = defineEmits<{
  deleted: []
  /** Leave the detail page without deleting anything (stale-reference fallback). */
  back: []
  /**
   * Switch to another agent's detail page in place — fired after a successful
   * copy so the panel shows the new agent's config rather than staying on the
   * source. Carries the full category id (`agents:<id>`); the parent REPLACES
   * the current stack entry (a push would grow the breadcrumb).
   */
  navigateReplace: [categoryId: string]
  /**
   * Open the "conversations using this agent" sub-page. A NAVIGATION, not a
   * data load: the list is paged and cross-project, so it lives on its own page
   * rather than inside a card.
   */
  openSessions: [agentId: string]
  /**
   * Go to another settings category (a push on the nav stack). Used by the
   * "no model configured" warning on the preferred-model row, which leads to
   * the model providers page.
   */
  navigate: [categoryId: string]
}>()

const { t } = useI18n()
const toast = useToast()
const dialog = useDialog()
const selfTest = useAgentSelfTest()
// Same refresh action the chat session sheet uses: the agent is asked for its
// current models / thinking levels / modes, and the answer is written into the
// shared agent cache this page's pickers read.
const { refreshing, canRefresh, refresh } = useAgentRefresh(() => props.agentId)
const { loadAgents, getAgent, agentsLoaded, deleteAgent, duplicateAgent, defaultAgentId, setDefaultAgent, getAgentAvailableModes, getAgentAvailableConfigOptions } = useAgents()
const activeKey = ref<string | null>(null)
const copying = ref(false)

// Server-side copy failure (e.g. the name is already taken) shown inside the
// dialog; the dialog stays open so the user can pick another name.
const copyError = ref('')
const avatarPickerOpen = ref(false)
const installDialogOpen = ref(false)
// Read-only capability snapshot; the dialog itself owns no state.
const capabilitiesOpen = ref(false)
const capabilitiesState = ref<AcpState | null>(null)

/**
 * Open the capability view with a fresh snapshot.
 *
 * The agent list (which carries the capability bits) is loaded once when
 * settings opens; a probe that runs during a later turn never reaches the open
 * page. Force a re-read on open so the user does not have to reload the page.
 */
async function openCapabilities() {
  capabilitiesOpen.value = true
  capabilitiesState.value = getAgentAcpState(props.agentId)
  try {
    await loadAgents(true)
  } catch {
    // A failed refresh must not block a read-only view; keep the cached copy.
  }
  capabilitiesState.value = getAgentAcpState(props.agentId)
}

/**
 * Model providers the user configured in Settings → Model Providers. Fetched
 * here (not from a global store) because only this page and the provider page
 * use them, and a stale list would offer a provider that was just deleted.
 */
interface ProviderOption {
  id: number
  name: string
  protocol: string
  /** Backend whose own service a private-protocol row belongs to. */
  backend?: string
  /** Empty for a key-only provider, which only injects the credential. */
  baseUrl: string
  /** False when no secret is stored. The binding is still allowed (a user may
   *  bind first and paste the key later), but every turn fails until it is
   *  filled in, so the option has to say so. */
  hasKey?: boolean
  /** 'custom' (default) or 'official' (the backend's own token). */
  kind?: string
}
const providers = ref<ProviderOption[]>([])
const modelSourceOpen = ref(false)
/** True once a provider list has actually loaded. Before that (or after a
 *  failed load) an absent binding row means "not known yet", not "deleted". */
const providersLoaded = ref(false)

async function loadProviders() {
  try {
    const data = await apiGet<{ providers: ProviderOption[] }>('/api/providers')
    providers.value = data.providers ?? []
  } catch {
    // The provider picker is optional; the rest of the page still works.
    providers.value = []
  } finally {
    providersLoaded.value = true
  }
}

onMounted(async () => {
  await loadAgents(true)
  if (agent.value?.sourceApp && !hostApps.loaded.value) void hostApps.reload()
  // Merge ACP-reported models into agent.models so the preferred-model selector
  // shows the same stable list as the chat model drawer (Issue #404). Without
  // this, /api/agents now returns the pure CLI list and ACP-only models would
  // be missing when this agent isn't the current session's agent.
  await populateACPStateFromCache(props.agentId)
  await loadProviders()
})

const agent = computed(() => getAgent(props.agentId))

const hostApps = useHostApps()
const isAppAgent = computed(() => !!agent.value?.sourceApp)
const sourceAppName = computed(() => {
  const id = agent.value?.sourceApp
  if (!id) return ''
  return hostApps.apps.value.find(a => a.id === id)?.name || id
})

// The two capability rows are drill-downs; the checklists live in drawers.
const mcpDrawerOpen = ref(false)
const skillsDrawerOpen = ref(false)
const kbDrawerOpen = ref(false)
const { getServerValue } = useSettingsConfig()

function openCapabilityRow(key: string) {
  if (key === 'mcp_policy') mcpDrawerOpen.value = true
  else if (key === 'skills_policy') skillsDrawerOpen.value = true
  else if (key === 'kb_policy') kbDrawerOpen.value = true
}

const mcpServers = computed(() =>
  mcpServersWithApps(
    getServerValue('mcp.servers'),
    hostApps.apps.value ?? [],
    agent.value?.sourceApp,
  ),
)

/** One line that answers "what is on" without opening the drawer. */
const mcpSummary = computed(() => {
  const a = agent.value
  if (!a) return ''
  if (a.mcpUnsupportedBackend === true) return t('settings.items.agentCapabilityMcpUnsupported')
  return t('settings.items.mcpAgentCount', {
    enabled: enabledMcpCount(a, mcpServers.value),
    total: mcpServers.value.length,
  })
})

/**
 * The skill catalogue is loaded here rather than inside the drawer: the row
 * shows "已启用 N / M", so the total has to exist before the drawer is opened.
 */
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
} = useAgentSkills(agent)

const skillsSummary = computed(() => {
  if (skillsLoading.value) return t('settings.items.agentCapabilitySkillsLoading')
  if (!skillsLoaded.value) return ''
  return t('settings.items.agentCapabilitySkills', {
    selected: skillsSelectedCount.value,
    total: skillRows.value.length,
  })
})

/**
 * 知识库清单也在这里加载（不是等抽屉打开才拉）：能力那一行要显示
 * 「已勾选 N / M」，总数必须在抽屉打开前就存在。
 */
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
} = useAgentKb(agent)

const kbSummary = computed(() => {
  if (kbLoading.value) return t('settings.items.agentCapabilitySkillsLoading')
  if (!kbLoaded.value) return ''
  return t('settings.items.kbAgentCount', {
    selected: kbSelectedCount.value,
    total: kbRows.value.length,
  })
})

const switchBackendOpen = ref(false)
const switchBackendError = ref('')
const switchingBackend = ref(false)

/**
 * True from the moment a switch succeeds until the new backend has reported
 * its lists. The model / mode / thinking rows are hidden during that window:
 * they belong to the previous AI (the switch cleared them server-side), and
 * an empty picker reads as "this agent has no models" rather than "still
 * loading".
 */
const syncingBackend = ref(false)

/** The AI this agent runs on, as a product name rather than the wire id. */
const backendDisplayName = computed(() => getBackendDisplayName(agent.value?.backend || ''))

// Whether this is the global default agent. The default agent can neither be
// deleted nor disabled (the backend refuses both), so the disable button is
// inert for it.
const isDefaultAgentValue = computed(() => agent.value?.id === defaultAgentId.value)

// The requested agent is gone (deleted, or dropped by a rescan). Requiring
// agentsLoaded keeps the first paint of a valid agent from being reported as
// missing — the list starts empty, so before the fetch lands every id is absent.
const agentMissing = computed(() => !agent.value && agentsLoaded.value)

// A user-defined ACP agent (issue #557). Its backend has no registry entry, so
// every capability comes from the agent at runtime, which is why it needs no
// special handling beyond keeping the command field editable when it is empty.
const isCustomAcpAgent = computed(() => agent.value?.backend === 'custom-acp')

/**
 * Whether auto-discovery owns this agent's `acp_command`.
 *
 * The server computes this (`backendHasSpec`, from model.FindSpecByBackend) and
 * applies the exact same predicate in its PATCH guard, so the UI cannot offer
 * an edit the API rejects — or hide one it would accept.
 */
const hasBackendSpec = computed(() => agent.value?.backendHasSpec === true)

/**
 * Whether this agent's tools are ClawBench's own (the built-in backend).
 *
 * The server computes the flag so this page never matches on a backend id: a
 * built-in agent has no CLI command and no install command, so those fields
 * would be inert controls that look editable. (MCP is different: the built-in
 * agent has its own MCP client, so that section is shown for every backend.)
 */
const isBuiltinBackend = computed(() => agent.value?.builtinBackend === true)

interface AgentItem {
  key: string
  /** Unset on rows that render their own content (the backend row). */
  label?: string
  description?: string
  /** Caveat about when an edit takes effect (see SettingsItem's `note`). */
  note?: string
  type: 'switch' | 'select' | 'number' | 'text' | 'slider' | 'action' | 'info' | 'header' | 'password' | 'textarea' | 'avatar' | 'nav' | 'backend' | 'sync' | 'model-source' | 'model-missing' | 'capabilities' | 'mcp-policy' | 'skills-policy' | 'kb-policy'
  options?: { label: string; value: unknown; groupKey?: string }[]
  warning?: string
  value?: unknown
  patchField?: string
  disabled?: boolean
}

/** Current model source: login, a custom provider, the vendor token, or none
 *  (custom ACP, whose model service lives in its own configuration). */
function modelSourceOf(a: AgentRecord | undefined): 'login' | 'custom' | 'official' | 'none' {
  if (!a) return 'none'
  const s = a.modelSources
  if (!s || (!s.login && !s.custom && !s.official)) return 'none'
  if (a.providerId == null) {
    // The default is login; a backend without it (built-in) falls to custom,
    // then official. This is the same order the picker uses.
    return s.login ? 'login' : s.custom ? 'custom' : 'official'
  }
  const bound = providers.value.find((p) => p.id === a.providerId)
  return bound?.kind === 'official' ? 'official' : 'custom'
}

function modelSourceLabel(a: AgentRecord | undefined): string {
  switch (modelSourceOf(a)) {
    case 'login': return t('settings.items.agentModelSourceLogin')
    case 'custom': return t('settings.items.agentModelSourceCustom')
    case 'official':
      return t('settings.items.agentModelSourceOfficial', {
        name: a?.officialTokenName || a?.backend || '',
      })
    default: return t('settings.items.agentModelSourceAcp')
  }
}

function modelSourceDescription(a: AgentRecord | undefined): string {
  const bound = a?.providerId != null
    ? providers.value.find((p) => p.id === a.providerId)
    : undefined
  // A binding into a provider whose row is not in the list (the list failed to
  // load, or it was deleted elsewhere) must not be described as "use a provider
  // from settings" — the page would be hiding the very thing that is bound.
  if (a?.providerId != null && !bound && providersLoaded.value) {
    return t('settings.items.agentModelSourceBindingUnavailable')
  }
  switch (modelSourceOf(a)) {
    case 'login': return t('settings.items.agentModelSourceLoginDesc')
    case 'custom':
      return bound
        ? t('settings.items.agentModelSourceCustomBound', { name: bound.name })
        : t('settings.items.agentModelSourceCustomDesc')
    case 'official':
      return t('settings.items.agentModelSourceOfficialDesc', {
        name: a?.officialTokenName || a?.backend || '',
      })
    default: return t('settings.items.agentModelSourceAcpNote')
  }
}

const items = computed<AgentItem[]>(() => {
  const a = agent.value
  if (!a) return []

  const result: AgentItem[] = []

  // -- Identity section (leading card): avatar + name + specialty + system prompt.
  // Avatar, identity and the system prompt used to be three separate groups;
  // they now form the single leading "Identity" card.
  result.push({ key: 'header-identity', label: t('settings.items.agentSectionIdentity'), type: 'header' })

  // Custom avatar: a dedicated row type — SettingsItem has no image control.
  result.push({ key: 'avatar', label: t('settings.items.agentAvatar'), type: 'avatar' })

  result.push({
    key: 'name',
    label: t('settings.items.agentName'),
    type: isAppAgent.value ? 'info' : 'text',
    patchField: isAppAgent.value ? undefined : 'name',
  })

  result.push({
    key: 'specialty',
    label: t('settings.items.agentSpecialty'),
    type: isAppAgent.value ? 'info' : 'text',
    patchField: isAppAgent.value ? undefined : 'specialty',
  })

  // System Prompt: editable for every agent. An ACP agent has its own prompt,
  // but ClawBench still injects this text into the first user turn as
  // `[System Instructions: …]` (and again after a compaction), so the field is
  // live for ACP agents too — it appends to what the agent already carries.
  result.push({
    key: 'custom_system_prompt',
    label: t('settings.items.agentSystemPrompt'),
    description: t('settings.items.agentSystemPromptDesc'),
    note: isAppAgent.value ? t('settings.items.agentAppManagedDesc') : t('settings.items.agentSystemPromptNote'),
    type: isAppAgent.value ? 'info' : 'textarea',
    warning: isAppAgent.value ? undefined : t('settings.items.agentSystemPromptWarning'),
    patchField: isAppAgent.value ? undefined : 'custom_system_prompt',
  })

  // -- AI backend section: everything that describes the AI this agent runs
  // on. These fields all change together when the backend is switched, and the
  // card's header refresh reloads exactly the lists shown here, so they share
  // one card instead of being split across "preference" and "information".
  result.push({ key: 'header-backend', label: t('settings.items.agentSectionBackend'), type: 'header' })

  // Which AI: its mark and product name, with the switch action on the row.
  result.push({ key: 'backend', type: 'backend' })

  // After a switch the lists below are being fetched from the new backend, so
  // they are hidden until it answers; this row says why they are gone.
  if (syncingBackend.value) {
    result.push({ key: 'backend_syncing', type: 'sync' })
  }

  // Preferred Model. Before an ACP agent reports its list there is nothing to
  // pick from, so the authoritative catalogue stands in — clearly marked, since
  // the ids are not confirmed to run until the agent connects.
  const reportedModels = a.models && a.models.length > 0 ? a.models : (a.catalogModels ?? [])
  // Models that come from the bound provider are grouped under their own
  // heading: the list mixes two sources, and "where does this model come from"
  // is exactly what a user needs to answer before picking one (issue #651).
  //
  // Provider models are UNIONED in rather than assumed to be a subset: the
  // server merges them today, but the picker must not silently hide the very
  // models the user just configured if a list ever arrives without them (that
  // mismatch was the reported symptom).
  const providerModelIds = new Set((a.providerModels ?? []).map((m: { id: string }) => m.id))
  const hasProviderModels = providerModelIds.size > 0
  const modelChoices = hasProviderModels
    ? [
        ...(a.providerModels ?? []),
        ...reportedModels.filter((m: { id: string }) => !providerModelIds.has(m.id)),
      ]
    : reportedModels
  // The "from the catalogue, not yet confirmed" caveat only applies to a list
  // that is ENTIRELY the catalogue. A provider's models are confirmed by the
  // user's own configuration, so showing that note about them would be wrong.
  const usingCatalogModels = modelChoices.length > 0 && !hasProviderModels
    && (!a.models || a.models.length === 0)
  // Hidden while a switch is being synced: the list belongs to the previous
  // backend, and an empty picker would read as "no models" instead of "loading".
  if (!syncingBackend.value && modelChoices.length > 0) {
    result.push({
      key: 'preferred_model',
      label: t('settings.items.agentPreferredModel'),
      description: usingCatalogModels
        ? t('settings.items.agentCatalogModelsDesc')
        : t('settings.items.agentPreferredModelDesc'),
      note: usingCatalogModels ? t('settings.items.agentCatalogModelsNote') : undefined,
      type: 'select',
      options: modelChoices.map((m: { name: string; id: string; price?: ModelPrice; credits?: string; provider?: string; providerId?: number }) => ({
        // One heading per provider (the built-in agent lists models from all of
        // them), so the row itself carries only the model's own name. A
        // single-provider backend keeps a flat list, where the id line below the
        // name is what separates two models sharing a display name.
        label: m.name || m.id,
        value: m.id,
        modelName: m.name || m.id,
        modelPrice: m.price,
        modelCredits: m.credits,
        // CodeBuddy ships models that share a display name (deepseek-v4-pro and
        // deepseek-v4-pro-exclusive are both "Deepseek-V4-Pro"), so the id is
        // the only way to tell them apart in the picker. Some ACP agents carry
        // a JSON-shaped wire id; the shared ModelRow shows it readably on a
        // second line (the value stays untouched).
        modelId: bareModelId(m.id),
        // Grouped rendering requires the key on every option: SettingsItem only
        // switches to grouped mode when at least one option carries it.
        //
        // A named provider becomes its own heading (a literal label — it is not
        // an i18n key). Without one, the old two-bucket split (provider vs the
        // agent's own models) still applies.
        ...(m.provider
          ? { groupKey: `provider:${m.providerId ?? m.provider}`, groupLabel: m.provider }
          : hasProviderModels
            ? { groupKey: providerModelIds.has(m.id) ? 'settings.items.agentModelsGroupProvider' : 'settings.items.agentModelsGroupAgent' }
            : {}),
      })),
      // A provider-backed agent may serve an id neither list knows about, so
      // the picker always keeps a free-form escape.
      ...(a.providerId != null ? [{ label: t('settings.items.customModelOption'), value: CUSTOM_OPTION_VALUE }] : []),
      patchField: 'preferred_model',
    })
  }

  // Built-in agent with nothing to pick: its models come from the model
  // providers the user configured, so an empty list means "no provider set up
  // yet", not "still loading". The row stays in place with a warning that leads
  // to the provider settings page — otherwise the whole row vanishes and the
  // page gives no clue about what is missing.
  //
  // Not for an ACP agent: an empty list there means the agent has not reported
  // its models yet, and sending the user to model providers would be wrong.
  if (!syncingBackend.value && modelChoices.length === 0 && a.builtinBackend) {
    result.push({
      key: 'preferred_model',
      label: t('settings.items.agentPreferredModel'),
      description: t('settings.items.agentPreferredModelMissingDesc'),
      type: 'model-missing',
      value: t('settings.items.agentPreferredModelMissingAction'),
    })
  }

  // Model source: one row, three ways to get model credentials. The sheet owns
  // the choice and the inline forms; this row only shows the current one.
  //
  // Not for the built-in agent: its model picker already lists every configured
  // provider's models (a scoped id), so a separate binding would look like a
  // restriction that does not exist (issue #753).
  if (!a.builtinBackend) {
    result.push({
      key: 'model_source',
      label: t('settings.items.agentModelSource'),
      description: modelSourceDescription(a),
      type: 'model-source',
      value: modelSourceLabel(a),
    })
  }

  // Preferred Thinking Effort
  if (!syncingBackend.value && a.thinkingEffortLevels && a.thinkingEffortLevels.length > 0) {
    result.push({
      key: 'preferred_thinking_effort',
      label: t('settings.items.agentPreferredThinkingEffort'),
      // The built-in agent's levels are translated by our own client, and a
      // model that cannot reason rejects the parameter instead of ignoring it.
      description: a.builtinBackend ? t('settings.items.agentPreferredThinkingEffortDesc') : undefined,
      type: 'select',
      // 档位名而不是 agent 自己的英文名（xhigh / Extra high），与抽屉、
      // 底部信息条用同一份规则；认不出档位的照旧显示原名。
      options: a.thinkingEffortLevels.map((l: string) => ({ label: effortDisplayName({ id: l }), value: l })),
      patchField: 'preferred_thinking_effort',
    })
  }

  // Preferred Mode. ACP agents advertise their modes at session/new; the
  // built-in agent's modes are fixed by the build. Both arrive through the same
  // acpStates cache, so the picker is driven by "what the server reported",
  // not by "does this agent have an acp_command".
  const availableModes = getAgentAvailableModes(a.id)
  if (!syncingBackend.value && availableModes.length > 0) {
    result.push({
      key: 'preferred_mode',
      label: t('settings.items.agentPreferredMode'),
      description: a.builtinBackend ? t('settings.items.agentPreferredModeDesc') : undefined,
      type: 'select',
      // 档位名而不是 agent 自己的英文名（Accept Edits / Bypass permissions），
      // 与抽屉、输入栏小标签用同一份规则；认不出档位的照旧显示原名。
      options: availableModes.map((m: { name?: string; id: string; level?: string }) => ({ label: modeDisplayName(m), value: m.id })),
      patchField: 'preferred_mode',
    })
  }

  // Agent-declared config options (issue #746): the defaults new sessions on
  // this agent's default model start with. Labels and choices come straight
  // from the agent, so only the boolean pair is translated.
  //
  // Also backend-reported, so hidden while a switch is being synced.
  for (const opt of (syncingBackend.value ? [] : getAgentAvailableConfigOptions(a.id))) {
    // Only the user's remembered pick counts. The value the agent reported is
    // NOT a default we should display as selected: it is whatever the last
    // session happened to run, and saving it silently would pin the agent's
    // future default (issue #746).
    const picked = a.defaultModelConfigOptions?.[opt.configId] || ''
    if (opt.type === 'boolean') {
      // A switch cannot express "no default configured": it would have to show
      // false, and saving it would pin the agent's OFF forever, with no way back
      // to "follow the agent". Three explicit choices keep the tri-state honest.
      result.push({
        key: `config_option:${opt.configId}`,
        label: opt.name || opt.configId,
        description: opt.description,
        type: 'select',
        options: [
          { label: t('settings.items.agentConfigOptionUnset'), value: '' },
          { label: t('chat.sessionSetting.on'), value: 'true' },
          { label: t('chat.sessionSetting.off'), value: 'false' },
        ],
        value: picked,
        patchField: 'preferred_config_options',
      })
      continue
    }
    result.push({
      key: `config_option:${opt.configId}`,
      label: opt.name || opt.configId,
      description: opt.description,
      type: 'select',
      // The empty option is "no default configured": picking it clears the
      // stored entry, so the agent's own default applies again.
      options: [
        { label: t('settings.items.agentConfigOptionUnset'), value: '' },
        ...(opt.values || []).map((v) => ({ label: v.name || v.id, value: v.id })),
      ],
      value: picked,
      patchField: 'preferred_config_options',
    })
  }

  // ACP command. Editable for any agent whose command is NOT owned by
  // auto-discovery.
  //
  // For a spec-backed agent the field is read-only on purpose. Discovery owns
  // `acp_command` there — model.RefreshAgents' syncAgentInfrastructure does
  // `UPDATE agents SET acp_command = <spec> WHERE backend = ?`
  // — so any edit a user made would be silently reverted on the next startup or
  // "Rescan", including a deliberate clear. Offering an input that quietly
  // undoes itself is worse than showing the effective value.
  //
  // Agents with no registry spec (a YAML-defined one like the E2E acp-mock, or
  // a custom ACP agent) are not touched by that sync, and the API accepts the
  // PATCH for them, so the field stays editable there.
  if (a.acpCommand || isCustomAcpAgent.value) {
    const editable = !hasBackendSpec.value && !isAppAgent.value
    result.push({
      key: 'acp_command',
      label: t('settings.items.agentAcpCommand'),
      description: t(
        editable
          ? 'settings.items.agentAcpCommandDesc'
          : 'settings.items.agentAcpCommandDescBuiltin'
      ),
      // `note` (not `warning`): the latter only renders inside the textarea
      // editor, and this caution must be visible before the user opens the
      // field — the command runs with the server's privileges.
      note: t('settings.items.agentAcpCommandWarning'),
      type: editable ? 'text' : 'info',
      patchField: editable ? 'acp_command' : undefined,
    })
  }

  // Capability snapshot: which session/transport capabilities the backend
  // actually has. Read-only, so it opens a dialog instead of an inline control;
  // the row uses the same drill-down language as the session count.
  result.push({
    key: 'capabilities',
    label: t('settings.items.agentCapabilities'),
    description: t('settings.items.agentCapabilitiesDesc'),
    type: 'capabilities',
    value: t('settings.items.agentCapabilitiesView'),
  })

  // -- Capability section: the two per-agent checklists. They used to be their
  // own cards with the full lists inline; both are now drill-down rows, so the
  // page states the outcome and the drawer does the picking.
  result.push({ key: 'header-capability', label: t('settings.items.agentSectionCapability'), type: 'header' })

  result.push({
    key: 'mcp_policy',
    label: t('settings.items.mcpAgentSection'),
    description: agent.value?.mcpUnsupportedBackend === true
      ? t('settings.items.mcpAgentUnsupported')
      : t('settings.items.agentCapabilityMcpDesc'),
    type: 'mcp-policy',
    value: mcpSummary.value,
    disabled: agent.value?.mcpUnsupportedBackend === true,
  })

  result.push({
    key: 'skills_policy',
    label: t('settings.items.skillsAgentSection'),
    description: t('settings.items.agentCapabilitySkillsDesc'),
    type: 'skills-policy',
    value: skillsSummary.value,
  })

  result.push({
    key: 'kb_policy',
    label: t('settings.items.kbAgentSection'),
    // 知识库是通过内置 MCP 服务访问的：后端挂不上 MCP 时这份清单不生效，
    // 照 mcp_policy 那一行一样置灰并说明原因，否则用户会以为勾了就管用。
    description: agent.value?.mcpUnsupportedBackend === true
      ? t('settings.items.kbAgentUnsupported')
      : t('settings.items.kbAgentDrawerDesc'),
    type: 'kb-policy',
    value: kbSummary.value,
    disabled: agent.value?.mcpUnsupportedBackend === true,
  })

  // -- Usage preference section: how this agent behaves when it is picked,
  // nothing about the AI that runs it.
  result.push({ key: 'header-preference', label: t('settings.items.agentSectionPreference'), type: 'header' })

  // Set as Default Agent
  result.push({
    key: 'is_default_agent',
    label: t('settings.items.agentIsDefault'),
    description: t('settings.items.agentIsDefaultDesc'),
    type: 'switch',
  })

  // New-session auto-approve default
  result.push({
    key: 'auto_approve',
    label: t('settings.items.agentAutoApprove'),
    description: t('settings.items.agentAutoApproveDesc'),
    type: 'switch',
    patchField: 'auto_approve',
  })

  // Scope: 仅当前项目 (only visible in the current project). The default agent
  // cannot be scoped (the backend refuses it too), so its switch is disabled
  // with a tooltip — mirroring the disable-default rule.
  result.push({
    key: 'project_scope',
    label: t('settings.items.agentProjectOnly'),
    description: t('settings.items.agentProjectOnlyDesc'),
    type: 'switch',
    patchField: 'project_scope',
    warning: isDefaultAgentValue.value ? t('settings.items.agentCannotScopeDefault') : undefined,
    disabled: isDefaultAgentValue.value,
  })

  // -- Information section --
  result.push({ key: 'header-info', label: t('settings.items.agentSectionInfo'), type: 'header' })

  // Usage counts: interactive sessions (archived included) and tasks bound to
  // this agent. Both are derived server-side and gate the delete button.
  //
  // The session row is a DRILL-DOWN: the number alone cannot answer "which
  // conversations?", and the answer spans projects, so it opens a paged page.
  result.push({
    key: 'session_count',
    label: t('settings.items.agentSessionCountLabel'),
    description: t('settings.items.agentSessionCountDesc'),
    type: 'nav',
    value: t('settings.items.agentSessionCount', { count: a.sessionCount ?? 0 }),
  })

  result.push({
    key: 'task_count',
    label: t('settings.items.agentTaskCountLabel'),
    description: t('settings.items.agentTaskCountDesc'),
    type: 'info',
    value: t('settings.items.agentTaskCount', { count: a.taskCount ?? 0 }),
  })

  return result
})

// Group the agent items into cards by header items.
const groups = computed<{ key: string; title: string; items: AgentItem[] }[]>(() => {
  const out: { key: string; title: string; items: AgentItem[] }[] = []
  let cur: { key: string; title: string; items: AgentItem[] } | null = null
  for (const item of items.value) {
    if (item.type === 'header') {
      if (cur) out.push(cur)
      cur = { key: item.key, title: item.label || '', items: [] }
    } else {
      if (!cur) cur = { key: 'header-preference', title: t('settings.items.agentSectionPreference'), items: [] }
      cur.items.push(item)
    }
  }
  if (cur) out.push(cur)
  return out
})

function getItemValue(item: AgentItem): unknown {
  if (item.type === 'header') return undefined
  if (item.value !== undefined) return item.value

  const a = agent.value
  if (!a) return ''

  switch (item.key) {
    case 'is_default_agent':
      return a.id === defaultAgentId.value
    case 'preferred_model':
      return a.preferredModel || (a.models?.length ? a.models.find((m: { default: boolean }) => m.default)?.id || a.models[0]?.id : '')
    case 'preferred_thinking_effort':
      return a.preferredThinkingEffort || ''
    case 'provider_id':
      return a.providerId ?? ''
    case 'preferred_mode':
      return a.preferredMode || ''
    case 'auto_approve':
      return !!a.autoApprove
    case 'project_scope':
      // Scoped iff the agent carries a project id. The list is already filtered
      // to this project, so a truthy projectId means "only this project".
      return a.projectId != null
    case 'name':
      return a.name || ''
    case 'specialty':
      return a.specialty || ''
    case 'custom_system_prompt':
      // The user's own text is the only prompt value stored; the shared prefix is
      // composed at runtime and never round-trips through the client.
      return a.customSystemPrompt || ''
    case 'backend':
      return a.backend || ''
    case 'acp_command':
      return a.acpCommand || ''
    default:
      return ''
  }
}

/**
 * Bind an agent to a provider (or clear it). Shared by the model-source sheet:
 * a config-file backend needs explicit consent, and the request must carry
 * confirm_config_write in the same call.
 */
async function bindProvider(providerId: number | null): Promise<boolean> {
  const a = getAgent(props.agentId)
  const selected = providerId === null ? undefined : providers.value.find((p) => p.id === providerId)
  // The private protocol never writes a config file: the backend injects the
  // credential through the environment, so the consent prompt would describe a
  // file that never appears.
  const writesConfigDir = a?.providerConfigDirBackend && selected?.protocol !== 'private'
  let confirmWrite = false
  if (providerId !== null && (a?.providerConfigBackend || writesConfigDir)) {
    const key = a?.providerConfigDirBackend
      ? 'settings.items.agentProviderConsentDir'
      : 'settings.items.agentProviderConsent'
    const ok = await dialog.confirm(t(key, { files: a?.providerConfigPath ?? '' }), { dangerous: true })
    if (!ok) return false
    confirmWrite = true
  }
  try {
    await apiPatch('/api/agents', {
      id: props.agentId,
      provider_id: providerId,
      ...(confirmWrite ? { confirm_config_write: true } : {}),
    })
    await loadAgents(true)
    await loadProviders()
    return true
  } catch (err) {
    // Actionable, localized reason: which agents conflict on the protocol, why
    // the provider is invalid, or that the summary model already uses it.
    const reason = err instanceof Error && err.message ? err.message : t('settings.saveFailed')
    toast.show(reason, { icon: 'warning', type: 'error', duration: 3000 })
    return false
  }
}

async function handleModelSourceChanged() {
  await loadAgents(true)
  await loadProviders()
}

async function handleUpdate(item: AgentItem, value: unknown) {
  // Handle set-as-default toggle
  if (item.key === 'is_default_agent') {
    if (value) {
      try {
        await setDefaultAgent(props.agentId)
      } catch {
        toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
      }
    }
    return
  }

  if (!item.patchField) return

  // Free-form model id: ask for it, then save it like any other pick. Only
  // offered when a provider is bound (the backend accepts unlisted ids then).
  if (item.patchField === 'preferred_model' && value === CUSTOM_OPTION_VALUE) {
    const typed = await dialog.prompt(t('settings.items.customModelPrompt'), {
      value: getAgent(props.agentId)?.preferredModel || '',
      title: t('settings.items.customModelTitle'),
      singleLine: true,
    })
    if (typed === null || typed.trim() === '') return
    try {
      await patchAgentField(props.agentId, 'preferred_model', typed.trim())
    } catch {
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    }
    return
  }

  // Agent-declared config options: the request is a FLAT map applied to the
  // agent's default model (issue #746), so the changed id is merged into the
  // current picks instead of replacing them. A whole-map write would clear
  // every other option's default.
  if (item.patchField === 'preferred_config_options') {
    const configId = item.key.startsWith('config_option:') ? item.key.slice('config_option:'.length) : ''
    if (!configId) return
    const current = { ...(getAgent(props.agentId)?.defaultModelConfigOptions || {}) }
    current[configId] = String(value ?? '')
    try {
      await patchAgentField(props.agentId, 'preferred_config_options', current)
    } catch {
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    }
    return
  }

  try {
    await patchAgentField(props.agentId, item.patchField, value as string | number | boolean | null)
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function handleAvatarSaved(spec: AvatarSaveSpec) {
  try {
    await patchAgentFields(props.agentId, {
      avatar: spec.avatar,
      avatar_style: spec.style,
      avatar_seed: spec.seed,
    })
    avatarPickerOpen.value = false
    toast.show(t('settings.items.agentAvatarSaved'), { icon: 'success', duration: 2000 })
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

/**
 * After a successful install: re-read the agent list.
 *
 * The server already ran its own rescan and broadcast `agents_updated`, so this
 * is only about the page in front of the user — its model list, transport and
 * capability snapshot may all have changed under it.
 */
async function handleInstalled() {
  await loadAgents(true)
}

function handleEditToggle(key: string, open: boolean) {
  if (open) {
    activeKey.value = key
  } else if (activeKey.value === key) {
    activeKey.value = null
  }
}

function startCopy() {
  copyError.value = ''
  copying.value = true
}

async function handleCopyConfirmed(newName: string) {
  // Clear any previous collision before the new attempt so a repeated failure
  // re-triggers the dialog's error watcher (an unchanged prop would not).
  copyError.value = ''
  try {
    const newId = await duplicateAgent(props.agentId, newName)
    copying.value = false
    toast.show(t('settings.items.agentCopied'), { icon: 'success', type: 'success', duration: 3000 })
    // Switch the panel to the freshly created agent's config page. Guard on a
    // non-empty id: an older backend that does not return the created agent
    // would otherwise navigate to `agents:` (a bogus, empty-id route).
    if (newId) emit('navigateReplace', `agents:${newId}`)
  } catch (err) {
    // A name collision is recoverable: keep the dialog open and show the
    // reason inline so the user can correct it, instead of a bare toast.
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    if (msgKey === 'AgentNameTaken') {
      copyError.value = t('settings.items.agentCopyNameTaken')
      return
    }
    copying.value = false
    toast.show(t('settings.items.agentCopyFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

// Toggle the disabled flag. The default agent is guarded client-side (the
// backend also refuses it). patchAgentField updates the reactive record, so the
// button label/icon flip immediately.
async function handleToggleDisabled() {
  const a = agent.value
  if (!a) return
  if (a.id === defaultAgentId.value) {
    toast.show(t('settings.items.agentCannotDisableDefault'), { icon: 'warning', type: 'error', duration: 3000 })
    return
  }
  const next = !a.disabled
  try {
    await patchAgentField(a.id, 'disabled', next)
    toast.show(
      next ? t('settings.items.agentDisabledToast') : t('settings.items.agentEnabledToast'),
      { icon: 'success', type: 'success', duration: 3000 },
    )
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

/** Run the integration self-test for the agent currently on screen. */
async function handleSelfTest() {
  const id = agent.value?.id
  if (!id) return
  await selfTest.run(id)
}

/**
 * Run one REAL turn. Confirms the agent can actually answer, not just that its
 * configuration is self-consistent — but it costs tokens, so it is a separate
 * button the user has to press deliberately.
 */
async function handleSelfTestDeep() {
  const id = agent.value?.id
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

function openSwitchBackend() {
  switchBackendError.value = ''
  switchBackendOpen.value = true
}

async function handleSwitchBackend(payload: { backend: string }) {
  const a = agent.value
  if (!a || switchingBackend.value) return
  switchingBackend.value = true
  switchBackendError.value = ''
  try {
    await apiPost(`/api/agents/${encodeURIComponent(a.id)}/switch-backend`, {
      backend: payload.backend,
    })
    switchBackendOpen.value = false
    // The switch cleared every list the new backend reports (models, modes,
    // thinking levels, config options). Probe for them right away and keep the
    // backend-dependent rows hidden while that runs — otherwise the panel
    // shows empty pickers (or values that belong to the previous AI) until the
    // user presses refresh by hand.
    syncingBackend.value = true
    await loadAgents(true)
    const name = getBackendDisplayName(payload.backend)
    toast.show(t('settings.items.agentSwitchBackendSuccess', { backend: name }), {
      icon: 'success',
      type: 'success',
      duration: 3000,
    })
    // Silent: the switch toast above already confirmed the action, and this
    // probe can take minutes for a slow CLI. Failures still surface.
    if (canRefresh.value) await refresh({ silent: true })
  } catch (err) {
    const e = err as { msgKey?: string; message?: string } | null
    if (e?.msgKey === 'AgentHasRunningSessions') {
      switchBackendError.value = t('settings.items.agentSwitchBackendRunning')
    } else {
      switchBackendError.value = t('settings.items.agentSwitchBackendFailed', {
        error: e?.message || '',
      })
    }
  } finally {
    syncingBackend.value = false
    switchingBackend.value = false
  }
}

async function handleDelete() {
  const a = agent.value
  if (!a) return
  if (a.id === defaultAgentId.value) {
    toast.show(t('settings.items.agentDeleteDefault'), { icon: 'warning', type: 'error', duration: 3000 })
    return
  }
  // Deletion is always allowed (the only backend refusal is a live turn), so the
  // confirm must carry the consequence instead of blocking locally: everything
  // this agent owns is handed to the DEFAULT agent, history included. The counts
  // are the locally cached ones (GET /api/agents); the response reports the
  // authoritative numbers and those are what the toast uses.
  const sessions = a.sessionCount ?? 0
  const tasks = a.taskCount ?? 0
  const replacement = getAgent(defaultAgentId.value)?.name || defaultAgentId.value
  const confirmed = await dialog.confirm(
    t('settings.items.agentDeleteTakeoverConfirm', { name: a.name, sessions, tasks, replacement }),
    { title: t('settings.items.agentDelete'), dangerous: true }
  )
  if (!confirmed) return
  try {
    const res = await deleteAgent(a.id)
    if ((res?.sessions ?? 0) > 0 || (res?.tasks ?? 0) > 0) {
      toast.show(
        t('settings.items.agentDeletedTakeover', {
          name: a.name,
          sessions: res.sessions,
          tasks: res.tasks,
          replacement: res.replacementName || replacement,
        }),
        { icon: 'success', type: 'success', duration: 4000 },
      )
    } else {
      toast.show(t('settings.items.agentDeleted'), { icon: 'success', type: 'success', duration: 3000 })
    }
    emit('deleted')
  } catch (err) {
    // The backend is authoritative: it re-checks for a live turn under the write
    // lock, so a 409 here means a session started after the local snapshot.
    const msgKey = (err as { msgKey?: string } | null)?.msgKey
    if (msgKey === 'AgentHasRunningSessions') {
      toast.show(t('settings.items.agentDeleteRunning'), { icon: 'warning', type: 'error', duration: 4000 })
      return
    }
    toast.show(t('settings.items.agentDeleteFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}
</script>

<style scoped>
.settings-agent-detail {
  padding: var(--space-4);
  /* Shared page surface (see --panel-page-bg). */
  background: var(--panel-page-bg);
  min-height: 100%;
}

/* Avatar row inside the Identity card: transparent like a settings row, with
   the same inset divider so it reads as the card's first item. */
.settings-agent-detail__avatar-row {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  padding: var(--space-4) var(--space-7);
  background: transparent;
  position: relative;
}

.settings-agent-detail__avatar-row::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

/* Drill-down row ("conversations using this agent").
   A real <button> (it navigates), so the UA button look has to be reset
   completely — background, border, font, text-align, padding. It mirrors the
   avatar row's geometry so it sits flush with the other card rows. */
.settings-agent-detail__nav-row,
.settings-agent-detail__model-source-row,
.settings-agent-detail__model-missing-row {
  display: flex;
  align-items: center;
  gap: var(--space-6);
  width: 100%;
  padding: var(--space-4) var(--space-7);
  border: none;
  border-radius: 0;
  background: transparent;
  color: inherit;
  font: inherit;
  text-align: left;
  cursor: pointer;
  position: relative;
}

.settings-agent-detail__nav-row::after,
.settings-agent-detail__model-source-row::after,
.settings-agent-detail__model-missing-row::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

/* Capability drill-down rows (MCP policy / skills). Same geometry as the other
   nav rows, plus a small icon tile so the pair reads as one group. */
.settings-agent-detail__cap-row {
  gap: var(--space-4);
}
.settings-agent-detail__cap-icon {
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  flex: none;
  display: flex;
  align-items: center;
  justify-content: center;
  border-radius: calc(7 * var(--dp));
  background: var(--bg-tertiary);
  color: var(--text-secondary);
}
.settings-agent-detail__cap-row--muted .settings-agent-detail__cap-icon {
  opacity: 0.6;
}
.settings-agent-detail__cap-row--muted .settings-agent-detail__nav-label {
  color: var(--text-muted);
}
.settings-agent-detail__cap-row:disabled {
  cursor: default;
}
.settings-agent-detail__cap-row:disabled:active {
  background: transparent;
}

/* Which AI this agent runs on. Same geometry, surface and hairline as the
   SettingsItem rows it sits between, plus a mark and a button the generic row
   cannot express.
   Transparent, not --bg-primary: inside a settings card every row drops its own
   surface (see SettingsCard.vue's `.settings-card__body :deep(.settings-item)`),
   and this hand-written row sits between those. Painting --bg-primary here made
   it the one row in the card with a different shade. */
.settings-agent-detail__backend-row {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  padding: var(--space-6) var(--space-7);
  background: transparent;
  position: relative;
}

.settings-agent-detail__backend-row::after,
.settings-agent-detail__sync-row::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

.settings-agent-detail__backend-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-md);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.settings-agent-detail__backend-change {
  flex: 0 0 auto;
}

/* Stand-in for the backend-reported rows while a switch is being synced.
   Transparent for the same reason as the row above. */
.settings-agent-detail__sync-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-6) var(--space-7);
  background: transparent;
  font-size: var(--font-size-sm);
  color: var(--text-secondary);
  position: relative;
}

.settings-agent-detail__nav-row:active,
.settings-agent-detail__model-source-row:active,
.settings-agent-detail__model-missing-row:active {
  background: var(--bg-tertiary);
}

.settings-agent-detail__nav-text {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

.settings-agent-detail__nav-label {
  font-size: var(--font-size-md);
  color: var(--text-primary);
}

.settings-agent-detail__nav-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.settings-agent-detail__nav-value {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  max-width: calc(200 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.settings-agent-detail__nav-chevron {
  flex-shrink: 0;
  color: var(--text-muted);
}

/* "No model configured" row: the warning mark and the action both carry the
   theme's yellow, matching the settings panel's other not-configured pills. */
.settings-agent-detail__model-missing-icon {
  flex-shrink: 0;
  color: var(--color-yellow);
}

.settings-agent-detail__model-missing-row .settings-agent-detail__nav-label {
  color: var(--color-yellow);
}

.settings-agent-detail__model-missing-action {
  color: var(--color-yellow);
}

.settings-agent-detail__avatar-btn {
  flex-shrink: 0;
  margin-left: auto;
}

/* Stale-reference fallback: centred block, matching the task panel's missing
   state so a dead link reads as part of the settings surface, not a dead end. */
.settings-agent-detail--missing {
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: var(--space-6);
  height: 100%;
  min-height: 100%;
  color: var(--text-muted);
}

.settings-agent-detail__missing-icon {
  color: var(--text-muted);
  opacity: var(--opacity-muted);
}

.settings-agent-detail__missing-title {
  font-size: var(--font-size-lg);
  color: var(--text-muted);
}

.settings-agent-detail__missing-hint {
  font-size: var(--font-size-sm);
  color: var(--text-hint);
  text-align: center;
  max-width: 32em;
}

.settings-agent-detail__install-hint {
  margin-bottom: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-hint);
}

.settings-agent-detail__app-banner {
  display: flex;
  align-items: flex-start;
  gap: calc(10 * var(--dp));
  margin-bottom: var(--space-4);
  padding: calc(11 * var(--dp)) calc(13 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
}

.settings-agent-detail__app-banner-icon {
  flex-shrink: 0;
  margin-top: 1px;
  color: var(--text-secondary);
}

.settings-agent-detail__app-banner-text {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
  min-width: 0;
}

.settings-agent-detail__app-banner-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.settings-agent-detail__app-banner-desc {
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-secondary);
}

.settings-agent-detail__uninstall-hint {
  margin-top: calc(-1 * var(--space-2));
  margin-bottom: var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.settings-agent-detail__actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
  margin-bottom: var(--space-4);
}

/* Natural width, like every other settings action row (the app detail page's
   start/stop/delete row is the reference). Equal-width stretching used to make
   five labels share one line and overflow on phones. */
.settings-agent-detail__action-btn,
.settings-agent-detail__delete-btn {
  flex: 0 0 auto;
}

.settings-agent-detail__action-icon,
.settings-agent-detail__delete-icon {
  flex-shrink: 0;
}

/* ── Integration self-test ──────────────────────────────────────────────── */

.settings-agent-detail__selftest {
  margin-bottom: var(--space-4);
}

.settings-agent-detail__selftest-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--space-4);
}

.settings-agent-detail__selftest-btn {
  flex: 0 0 auto;
}

.settings-agent-detail__selftest-deep {
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-6);
  background: var(--bg-secondary);
  border-left: 2px solid #22c55e;
}

.settings-agent-detail__selftest-deep-line {
  font-size: var(--font-size-md);
  color: var(--text-primary);
  line-height: var(--line-height-snug);
  overflow-wrap: anywhere;
}

.settings-agent-detail__selftest-deep-meta {
  margin-top: var(--space-2);
  font-size: var(--font-size-sm);
  color: var(--text-muted);
}

.settings-agent-detail__selftest-error {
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
.settings-agent-detail__selftest-result {
  margin-top: var(--space-4);
  padding: var(--space-4) var(--space-6);
  background: var(--bg-secondary);
  border-left: 2px solid #22c55e;
}

/* A failing run is the case the user must not miss, so it changes the rail. */
.settings-agent-detail__selftest-result--fail {
  border-left-color: #ef4444;
}

.settings-agent-detail__selftest-summary {
  font-size: var(--font-size-md);
  color: var(--text-secondary);
  margin-bottom: var(--space-3);
}

.settings-agent-detail__selftest-list {
  list-style: none;
  margin: 0;
  padding: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.settings-agent-detail__selftest-check {
  display: grid;
  grid-template-columns: 3.5em 1fr;
  gap: 0 var(--space-4);
  font-size: var(--font-size-md);
  line-height: var(--line-height-snug);
}

.settings-agent-detail__selftest-status {
  font-weight: 600;
  color: var(--text-muted);
}

.settings-agent-detail__selftest-check--ok .settings-agent-detail__selftest-status {
  color: #22c55e;
}

.settings-agent-detail__selftest-check--warn .settings-agent-detail__selftest-status {
  color: #f59e0b;
}

.settings-agent-detail__selftest-check--fail .settings-agent-detail__selftest-status {
  color: #ef4444;
}

.settings-agent-detail__selftest-key {
  color: var(--text-primary);
}

/* Detail spans the full row: it explains WHY a check failed, and wrapping it
   under the status column made long paths unreadable. */
.settings-agent-detail__selftest-detail {
  grid-column: 2;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

</style>
