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
    <!-- Disabled state banner: the only other cue was the action button
         flipping to "Enable", which is easy to miss on a long page. -->
    <div
      v-if="agent?.disabled"
      class="settings-agent-detail__disabled-banner"
      data-testid="agent-disabled-banner"
      role="status"
    >
      <Ban :size="18" class="settings-agent-detail__disabled-banner-icon" />
      <div class="settings-agent-detail__disabled-banner-text">
        <div class="settings-agent-detail__disabled-banner-title">
          {{ t('settings.items.agentDisabledBannerTitle') }}
        </div>
        <div class="settings-agent-detail__disabled-banner-desc">
          {{ t('settings.items.agentDisabledBannerDesc') }}
        </div>
      </div>
    </div>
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
        <!-- Drill-down row: the page's one row type for "this is a state, open
             it to change it". A dedicated type (like `avatar`) because the
             generic SettingsItem has no clickable row that also shows a value —
             `action` renders no right-hand text and `info` swallows clicks.
             Every such row renders here, so a new one cannot grow its own
             markup: the icon tile is the row's own, the value is the state, and
             `data-action` is what the tests and the E2E specs click. -->
        <button
          v-else-if="item.type === 'nav'"
          class="settings-agent-detail__nav-row settings-agent-detail__cap-row"
          :class="{ 'settings-agent-detail__cap-row--muted': item.disabled }"
          :data-action="item.action ?? item.key"
          :disabled="item.disabled"
          @click="openRow(item)"
        >
          <span v-if="item.icon" class="settings-agent-detail__cap-icon">
            <component :is="item.icon" :size="15" />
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

    <!-- Per-agent capability drawers. Each is a drill-down row above; the lists
         are long enough that rendering them inline turned this page into several
         screens of checkboxes. -->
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
    <!-- 底部操作行：Teleport 到设置页的常驻页脚（没有页脚时留在原地）。 -->
    <Teleport :to="panelFooterTarget || 'body'" :disabled="!panelFooterTarget">
      <div class="settings-agent-detail__actions">
        <button class="fbtn fbtn--lg settings-agent-detail__action-btn" @click="startCopy">
          <Copy :size="14" class="settings-agent-detail__action-icon" />
          <span>{{ t('settings.items.agentCopy') }}</span>
        </button>
        <!-- One-click install / reinstall. Same command the welcome panel runs
             (the server owns it), so this is the "reinstall or upgrade" path for
             an agent that is already detected but broken or out of date. Hidden
             when the backend ships no installer. -->
        <button
          v-if="agent?.installCmd"
          class="fbtn fbtn--lg settings-agent-detail__action-btn"
          data-action="agent-install"
          @click="installDialogOpen = true"
        >
          <PackagePlus :size="14" class="settings-agent-detail__action-icon" />
          <span>{{ t('settings.items.agentReinstall') }}</span>
        </button>
        <!-- Disable / enable toggle. The default agent cannot be disabled (the
             backend refuses it too), so its button is inert with a tooltip. -->
        <button
          class="fbtn fbtn--lg settings-agent-detail__action-btn"
          :disabled="isDefaultAgentValue"
          :title="isDefaultAgentValue ? t('settings.items.agentCannotDisableDefault') : undefined"
          @click="handleToggleDisabled"
        >
          <component :is="agent?.disabled ? Play : Ban" :size="14" class="settings-agent-detail__action-icon" />
          <span>{{ agent?.disabled ? t('settings.items.agentEnable') : t('settings.items.agentDisable') }}</span>
        </button>
        <button v-if="!isAppAgent" class="fbtn fbtn--lg fbtn-danger settings-agent-detail__delete-btn" @click="handleDelete">
          <Trash2 :size="14" class="settings-agent-detail__delete-icon" />
          <span>{{ t('settings.items.agentDelete') }}</span>
        </button>
      </div>
    </Teleport>
    <div v-if="isAppAgent" class="settings-agent-detail__uninstall-hint">
      {{ t('settings.items.agentAppUninstallHint', { app: sourceAppName }) }}
    </div>
    <SwitchBackendDrawer
      :open="switchBackendOpen"
      :current-harness-id="agent?.harnessId ?? ''"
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
    <!-- The rest of the configuration, one level down: the system prompt, the
         agent-declared session defaults, the tool grant and everything that is
         a fact about the agent rather than a setting. -->
    <AgentSystemPromptDrawer
      :open="systemPromptOpen"
      :agent="agent ?? null"
      @close="systemPromptOpen = false"
    />
    <AgentConfigOptionsDrawer
      :open="configOptionsOpen"
      :options="configOptions"
      :picks="agent?.defaultModelConfigOptions ?? {}"
      :saving="configOptionSaving"
      @close="configOptionsOpen = false"
      @set="setConfigOption"
    />
    <AgentDelegationModelsDrawer
      :open="delegationModelsOpen"
      :agent="agent ?? null"
      @close="delegationModelsOpen = false"
    />
    <AgentToolPolicyDrawer
      :open="toolPolicyOpen"
      :agent="agent ?? null"
      @close="toolPolicyOpen = false"
    />
    <AgentAboutDrawer
      :open="aboutOpen"
      :agent="agent ?? null"
      @close="aboutOpen = false"
      @open-sessions="handleOpenSessions"
    />
  </div>
</template>

<script setup lang="ts">
import { computed, ref, onMounted, type Component } from 'vue'
import { AlertTriangle, AppWindow, ArrowLeft, Ban, BookOpen, ChevronRight, Copy, Cpu, PackagePlus, Play, Plug, ShieldCheck, Sparkles, Trash2, UserX } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import SettingsItem from './SettingsItem.vue'
import { CUSTOM_OPTION_VALUE } from './settingsFieldMap'
import AgentMCPDrawer from './AgentMCPDrawer.vue'
import AgentKBDrawer from './AgentKBDrawer.vue'
import AgentSkillsDrawer from './AgentSkillsDrawer.vue'
import AgentSystemPromptDrawer from './AgentSystemPromptDrawer.vue'
import AgentConfigOptionsDrawer from './AgentConfigOptionsDrawer.vue'
import AgentToolPolicyDrawer from './AgentToolPolicyDrawer.vue'
import AgentDelegationModelsDrawer from './AgentDelegationModelsDrawer.vue'
import AgentAboutDrawer from './AgentAboutDrawer.vue'
import SettingsCard from './SettingsCard.vue'
import { useSettingsPanelFooter } from '@/composables/useSettingsPanelFooter'
import CopyAgentDrawer from './CopyAgentDrawer.vue'
import SwitchBackendDrawer from './SwitchBackendDrawer.vue'
import AgentAvatarDrawer from './AgentAvatarDrawer.vue'
import ModelSourceSheet from './ModelSourceSheet.vue'
import AgentInstallDialog from '@/components/AgentInstallDialog.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import { bareModelId } from '@/utils/modelSelection'
import { getBackendDisplayName } from '@/utils/backendNames'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import { useAgents, populateACPStateFromCache, type AgentRecord } from '@/composables/useAgents'
import { useAgentRefresh } from '@/composables/useAgentRefresh'
import { patchAgentField, patchAgentFields, useSettingsConfig } from '@/composables/useSettingsConfig'
import { useAgentSkills } from '@/composables/useAgentSkills'
import { useAgentKb } from '@/composables/useAgentKb'
import {
  TOOL_CAP_LABEL_KEYS,
  enabledMcpCount,
  grantedToolCaps,
  mcpServersWithApps,
} from '@/utils/agentCapabilities'
import type { AvatarSaveSpec } from '@/utils/avatarPolicy'
import { apiGet, apiPatch, apiPost } from '@/utils/api'
import { useHostApps } from '@/composables/useHostApps'
import type { ModelPrice } from '@/utils/modelPrice'
import { useToast } from '@/composables/useToast'
import { useDialog } from '@/composables/useDialog'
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
const { target: panelFooterTarget } = useSettingsPanelFooter()
const toast = useToast()
const dialog = useDialog()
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

// The four drill-down sheets. Each owns its own data and saving; the page only
// keeps the open flag, so this component is a list of states + a list of
// drawers rather than a form.
const systemPromptOpen = ref(false)
const configOptionsOpen = ref(false)
const toolPolicyOpen = ref(false)
const delegationModelsOpen = ref(false)
const aboutOpen = ref(false)
const configOptionSaving = ref(false)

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

/**
 * Open a drill-down row's sheet. One switch for every row type: the rows used
 * to each carry their own `openX()` because each one was its own template
 * branch, which is exactly how this page grew five copies of the same markup.
 */
function openRow(item: AgentItem) {
  switch (item.key) {
    case 'system_prompt': systemPromptOpen.value = true; break
    case 'model_source': modelSourceOpen.value = true; break
    case 'config_options': configOptionsOpen.value = true; break
    case 'mcp_policy': mcpDrawerOpen.value = true; break
    case 'skills_policy': skillsDrawerOpen.value = true; break
    case 'kb_policy': kbDrawerOpen.value = true; break
    case 'tool_policy': toolPolicyOpen.value = true; break
    case 'delegation_models': delegationModelsOpen.value = true; break
    case 'about': aboutOpen.value = true; break
  }
}

/**
 * Leave for the "conversations using this agent" page.
 *
 * The sessions list is a page of its own (paged, cross-project), so the sheet
 * closes first — otherwise it would sit on top of the page the user just asked
 * for.
 */
function handleOpenSessions() {
  aboutOpen.value = false
  emit('openSessions', props.agentId)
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
 * 「已启用 N / M」，总数必须在抽屉打开前就存在。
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

/** The agent-declared session options the config-options sheet lists. */
const configOptions = computed(() =>
  syncingBackend.value ? [] : getAgentAvailableConfigOptions(props.agentId),
)

/**
 * The tool grant in words — that is the whole answer a user wants from this
 * row ("can it run commands?"), and it reads the same closure the grant editor
 * does, so the row and the sheet cannot disagree.
 */
const toolGrantSummary = computed(() => {
  const caps = grantedToolCaps(agent.value?.toolPolicy)
  if (caps.length === 0) return t('settings.items.agentToolPolicyNoneValue')
  return caps.map((c) => t(TOOL_CAP_LABEL_KEYS[c] ?? 'settings.items.toolPolicyRead')).join(' / ')
})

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

// A user-defined ACP agent (issue #557) and a spec-backed one both need to know
// whether auto-discovery owns `acp_command` — but that question is answered in
// the "about this agent" sheet, where the command is edited, so the two flags
// live there (AgentAboutDrawer) instead of here.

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
  /**
   * `nav` is the page's one drill-down row type: a state on the right, an
   * optional icon tile on the left, and a sheet behind it. Every capability /
   * prompt / info row is a `nav` — the per-feature types this used to have
   * (`capabilities`, `model-source`, `mcp-policy`, …) differed only in markup.
   */
  type: 'switch' | 'select' | 'number' | 'text' | 'info' | 'header' | 'avatar' | 'nav' | 'backend' | 'sync' | 'model-missing'
  options?: { label: string; value: unknown; groupKey?: string }[]
  warning?: string
  value?: unknown
  patchField?: string
  disabled?: boolean
  /** `nav` rows: the icon shown in the row's tile. */
  icon?: Component
  /** `nav` rows: the `data-action` attribute (defaults to `key`). */
  action?: string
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
  //
  // A drill-down row: the prompt is a multi-line text, and once a user wrote a
  // real one into it the inline field alone pushed the rest of this page below
  // the fold. The row states whether anything is set.
  result.push({
    key: 'system_prompt',
    label: t('settings.items.agentSystemPrompt'),
    description: t('settings.items.agentSystemPromptDesc'),
    type: 'nav',
    value: a.customSystemPrompt
      ? t('settings.items.agentSystemPromptFilled', { chars: a.customSystemPrompt.length })
      : t('settings.items.agentSystemPromptUnset'),
  })

  // -- Usage preference: how this agent behaves when it is picked. Three
  // switches — too little to carry a card of its own, so they close the
  // Identity card instead.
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

  // Delegation models: models a sub-task may run on, each with the user's
  // condition for using it. Built-in backend only — an external CLI runs its
  // own sub-agents and has no task tool we control.
  if (isBuiltinBackend.value) {
    const configured = (a.delegationModels ?? []).filter(d => d.model && (d.prompt ?? '').trim() !== '').length
    result.push({
      key: 'delegation_models',
      label: t('settings.items.agentDelegationModels'),
      description: t('settings.items.agentDelegationModelsDesc'),
      type: 'nav',
      action: 'agent-delegation-models',
      value: configured > 0
        ? t('settings.items.agentDelegationModelsCount', { n: configured })
        : t('settings.items.agentDelegationModelsUnset'),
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
      type: 'nav',
      action: 'agent-model-source',
      value: modelSourceLabel(a),
    })
  }

  // Preferred Thinking Effort
  if (!syncingBackend.value && a.thinkingEffortLevels && a.thinkingEffortLevels.length > 0) {
    result.push({
      key: 'preferred_thinking_effort',
      label: t('settings.items.agentPreferredThinkingEffort'),
      // Shown for EVERY agent: the consequence (a model that cannot reason
      // errors out rather than ignoring the level) is not built-in-specific.
      description: t('settings.items.agentPreferredThinkingEffortDesc'),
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
      // Shown for EVERY agent: "a mode only narrows the tool grant" is true of
      // ACP agents' own modes too, and it is the part users get wrong.
      description: t('settings.items.agentPreferredModeDesc'),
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
  // One drill-down row now: the number of options is whatever the agent decides
  // to declare, and a dozen inline pickers turned this page into its own
  // questions. The sheet lists them all.
  //
  // Also backend-reported, so hidden while a switch is being synced.
  const options = syncingBackend.value ? [] : getAgentAvailableConfigOptions(a.id)
  if (options.length > 0) {
    result.push({
      key: 'config_options',
      label: t('settings.items.agentConfigOptionsSection'),
      description: t('settings.items.agentConfigOptionsDesc'),
      type: 'nav',
      action: 'agent-config-options',
      // Only the user's remembered pick counts. The value the agent reported is
      // NOT a default we should display as selected: it is whatever the last
      // session happened to run, and saving it silently would pin the agent's
      // future default (issue #746).
      value: t('settings.items.agentConfigOptionsCount', {
        selected: options.filter((o) => (a.defaultModelConfigOptions?.[o.configId] || '') !== '').length,
        total: options.length,
      }),
    })
  }

  // -- Capability section: the per-agent checklists and the tool grant. Each
  // used to be its own inline card; they are drill-down rows now, so the page
  // states the outcome and the drawer does the picking.
  result.push({ key: 'header-capability', label: t('settings.items.agentSectionCapability'), type: 'header' })

  result.push({
    key: 'mcp_policy',
    label: t('settings.items.mcpAgentSection'),
    description: agent.value?.mcpUnsupportedBackend === true
      ? t('settings.items.mcpAgentUnsupported')
      : t('settings.items.agentCapabilityMcpDesc'),
    type: 'nav',
    icon: Plug,
    value: mcpSummary.value,
    disabled: agent.value?.mcpUnsupportedBackend === true,
  })

  result.push({
    key: 'skills_policy',
    label: t('settings.items.skillsAgentSection'),
    description: t('settings.items.agentCapabilitySkillsDesc'),
    type: 'nav',
    icon: Sparkles,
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
    type: 'nav',
    icon: BookOpen,
    value: kbSummary.value,
    disabled: agent.value?.mcpUnsupportedBackend === true,
  })

  // Tool grant. Only meaningful for the built-in backend, whose tools are
  // ClawBench's own; an external CLI ships its tools and ignores this. The row
  // states the grant in words (that is the whole answer a user wants) and the
  // grant editor itself lives in the sheet — it was a nine-control card here.
  if (isBuiltinBackend.value) {
    result.push({
      key: 'tool_policy',
      label: t('settings.items.toolPolicySection'),
      description: t('settings.items.agentToolPolicyRowDesc'),
      type: 'nav',
      action: 'agent-tool-policy',
      icon: ShieldCheck,
      value: toolGrantSummary.value,
    })
  }

  // -- About section: everything that is a FACT about this agent rather than a
  // setting (usage counts, the ACP command, the capability snapshot and the
  // self-test). Its own card — it is not a capability — and its own sheet, so
  // none of it takes room on a page that is for editing.
  result.push({ key: 'header-about', label: t('settings.items.agentSectionAbout'), type: 'header' })

  result.push({
    key: 'about',
    label: t('settings.items.agentAboutSection'),
    description: t('settings.items.agentAboutDesc'),
    type: 'nav',
    action: 'agent-about',
    value: t('settings.items.agentCapabilitiesView'),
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
      if (!cur) cur = { key: 'header-identity', title: t('settings.items.agentSectionIdentity'), items: [] }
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
    case 'backend':
      return a.backend || ''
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

/**
 * Save one agent-declared config option's default.
 *
 * The request is a FLAT map applied to the agent's default model (issue #746),
 * so the changed id is merged into the current picks instead of replacing them.
 * A whole-map write would clear every other option's default.
 */
async function setConfigOption(configId: string, value: string) {
  if (!configId) return
  const current = { ...(getAgent(props.agentId)?.defaultModelConfigOptions || {}) }
  current[configId] = value
  configOptionSaving.value = true
  try {
    await patchAgentField(props.agentId, 'preferred_config_options', current)
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    configOptionSaving.value = false
  }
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

function openSwitchBackend() {
  switchBackendError.value = ''
  switchBackendOpen.value = true
}

async function handleSwitchBackend(payload: { harnessId: string }) {
  const a = agent.value
  if (!a || switchingBackend.value) return
  switchingBackend.value = true
  switchBackendError.value = ''
  try {
    // The dialog picks a HARNESS INSTANCE (a vendor can have several), so the
    // request names the instance rather than the vendor.
    await apiPost(`/api/agents/${encodeURIComponent(a.id)}/switch-backend`, {
      harness_id: payload.harnessId,
    })
    switchBackendOpen.value = false
    // The switch cleared every list the new backend reports (models, modes,
    // thinking levels, config options). Probe for them right away and keep the
    // backend-dependent rows hidden while that runs — otherwise the panel
    // shows empty pickers (or values that belong to the previous AI) until the
    // user presses refresh by hand.
    syncingBackend.value = true
    await loadAgents(true)
    // The success toast names the instance the user picked (falling back to the
    // vendor's display name when the row is gone).
    const switched = agent.value
    const name = switched?.name || getBackendDisplayName(switched?.backend ?? '')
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

/* Drill-down row.
   A real <button> (it opens a sheet), so the UA button look has to be reset
   completely — background, border, font, text-align, padding. It mirrors the
   avatar row's geometry so it sits flush with the other card rows. */
.settings-agent-detail__nav-row,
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
.settings-agent-detail__model-missing-row::after {
  content: '';
  position: absolute;
  bottom: 0;
  left: calc(16 * var(--dp));
  right: 0;
  height: 0.5px;
  background: var(--border-color);
}

/* Every drill-down row carries an icon tile, so the whole group reads as one
   kind of thing. */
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

.settings-agent-detail__disabled-banner {
  display: flex;
  align-items: flex-start;
  gap: calc(10 * var(--dp));
  margin-bottom: var(--space-4);
  padding: calc(11 * var(--dp)) calc(13 * var(--dp));
  border: 1px solid color-mix(in srgb, var(--color-yellow) 45%, var(--border-color));
  border-radius: var(--radius-md);
  background: color-mix(in srgb, var(--color-yellow) 10%, var(--bg-secondary));
}

.settings-agent-detail__disabled-banner-icon {
  flex-shrink: 0;
  margin-top: 1px;
  color: var(--color-yellow);
}

.settings-agent-detail__disabled-banner-text {
  display: flex;
  flex-direction: column;
  gap: calc(3 * var(--dp));
  min-width: 0;
}

.settings-agent-detail__disabled-banner-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-semibold);
  color: var(--color-yellow);
}

.settings-agent-detail__disabled-banner-desc {
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-secondary);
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

</style>
