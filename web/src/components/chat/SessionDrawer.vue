<template>
  <!-- `panel-class` gives this sheet a stable hook. There are TWO SessionDrawer
       components in the app (this one, the per-session settings sheet, and
       components/session/SessionDrawer.vue, the session LIST); the list one
       owns `.session-drawer-sheet`, so this one must be distinguishable or a
       test selecting the list drawer would match this one instead. -->
  <BottomSheet :open="open" auto panel-class="session-settings-sheet" @close="handleClose">
    <template #header>
      <Cpu :size="16" class="bs-header-icon" />
      <span class="bs-header-title">{{ agentName }}</span>
      <!-- Refresh-all lives in the header, not on the model tab: it refreshes
           EVERY list this sheet shows (models, thinking levels, modes, slash
           commands), so putting it next to the model search would claim it only
           touches models. Shown for any agent that can refresh at all — an ACP
           agent refreshes by asking the agent itself (models/modes/efforts/
           commands in one probe), a CLI agent by re-running discovery. -->
      <span class="bs-header-actions">
        <RefreshButton
          v-if="canRefresh"
          class="refresh-btn"
          :loading="refreshing"
          :disabled="refreshing"
          :title="t('chat.sessionSetting.refresh')"
          @click.stop="handleRefresh"
        />
      </span>
    </template>

    <!-- Horizontally scrollable tab strip. Five tabs no longer fit a phone
         width, and a squeezed label is worse than a scrollable one. Touch pans
         natively (with momentum); a mouse drags (attachDragScroll, wired below)
         and the wheel scrolls sideways. The scrollbar is hidden — it would be
         taller than the tab row itself on mobile. -->
    <div
      ref="tabStripRef"
      class="session-setting-tabs"
      :class="{ 'is-overflowing': tabStripOverflow }"
      @wheel="onHorizontalWheel"
    >
      <button class="model-tab" :class="{ active: activeTab === 'model' }" @click="activeTab = 'model'">
        <Cpu :size="13" />{{ t('chat.modelSwitcher.title') }}
      </button>
      <button class="model-tab" :class="{ active: activeTab === 'thinking' }" @click="activeTab = 'thinking'">
        <Brain :size="13" />{{ t('chat.thinkingEffortSwitcher.title') }}
      </button>
      <button class="model-tab" :class="{ active: activeTab === 'mode' }" @click="activeTab = 'mode'">
        <ShieldAlert :size="13" />{{ t('chat.modeSwitcher.title') }}
      </button>
      <!-- No transport tab: every agent with an ACP command runs over ACP.
           There is exactly one path per agent, so a picker would offer a
           choice that does not exist. -->
      <!-- Context usage tab. Same body as the session-info popup (they share
           ContextUsageDetail), but reachable from the settings drawer so the
           usage numbers live next to the other per-session settings instead of
           only behind a tiny bar in the info row. The info-row popup stays: it
           is the one-tap path while reading. -->
      <!-- Agent-declared extra options (issue #634). Rendered only when the
           current agent/model actually advertises some: codex's "Fast mode"
           exists only for models with a fast service tier, and an empty tab
           would just be a dead end. -->
      <button
        v-if="effectiveConfigOptions.length > 0"
        class="model-tab"
        :class="{ active: activeTab === 'extra' }"
        @click="activeTab = 'extra'"
      >
        <Gauge :size="13" />{{ t('chat.sessionSetting.advanced') }}
      </button>
      <button v-if="!draft" class="model-tab" :class="{ active: activeTab === 'usage' }" @click="activeTab = 'usage'">
        <Activity :size="13" />{{ t('chat.sessionInfo.contextUsage') }}
      </button>
    </div>

    <!-- Model tab -->
    <div v-if="activeTab === 'model'" class="model-tab-content">
      <!-- Search row (the refresh button lives in the sheet header, because it
           refreshes every list, not just this one) -->
      <div class="model-search-row">
        <SearchInput
          v-model="searchQuery"
          :placeholder="t('chat.sessionSetting.searchPlaceholder')"
          @enter="listNav.confirm"
          @down="listNav.down"
          @up="listNav.up"
        />
      </div>
      <!-- Model list -->
      <div class="model-list">
        <template v-for="row in modelRows" :key="row.m.id">
          <!-- Provider heading. Only rendered when the backend offers models
               from more than one provider (the built-in agent): the group name
               is what tells two same-named models apart. A single-provider
               backend keeps the flat list it always had. -->
          <div v-if="row.head" class="model-group-head">
            <span class="model-group-name">{{ row.head }}</span>
            <span class="model-group-line"></span>
          </div>
          <div class="model-item-wrapper">
            <button
              class="model-item"
              :class="{ current: row.m.id === effectiveModelId, 'is-default': row.m.id === defaultModelId, 'nav-active': listNav.activeIndex.value === row.idx }"
              @click="selectModel(row.m)"
              @contextmenu.prevent="showDefaultMenu(row.m)"
              @touchstart.passive="onTouchStart(row.m, $event)"
              @touchend="onTouchEnd"
              @touchmove.passive="onTouchMove"
            >
              <span class="model-item-indicator" :class="{ active: row.m.id === effectiveModelId }"></span>
              <!-- The id line exists to tell apart models that share a name. Here the
                   provider heading already does that, and the raw form carries the
                   `pN:` scope, which reads as noise — pass the bare name so the line
                   disappears when it adds nothing. -->
              <ModelRow :name="row.m.name" :model-id="bareModelId(row.m.id)" :price="row.m.price" :credits="row.m.credits" :active="row.m.id === effectiveModelId" />
              <span v-if="row.m.id === defaultModelId" class="default-label">
                <span class="default-text">{{ t('chat.sessionSetting.defaultBadge') }}</span>
                <span class="default-star"><Star :size="12" fill="currentColor" /></span>
              </span>
              <button v-if="!draft && row.m.id !== defaultModelId" class="set-default-btn" @click.stop="setDefaultModel(row.m)" :title="t('chat.sessionSetting.setAsDefault')" :aria-label="t('chat.sessionSetting.setAsDefault')" :aria-pressed="false">
                <Star :size="12" />
              </button>
            </button>
            <div v-if="!row.lastInGroup" class="model-divider"></div>
          </div>
        </template>
        <div v-if="filteredModels.length === 0" class="model-empty">
          <!-- No models and not searching: the list is simply unknown yet (a
               fresh CodeBuddy install has no runtime cache until the CLI has
               signed in once). The only useful action is the refresh in the
               header, so the empty state IS that button rather than a sentence
               telling the user to go find it. -->
          <RefreshButton
            v-if="!searchQuery && canRefresh"
            class="model-empty-refresh"
            :loading="refreshing"
            :disabled="refreshing"
            :title="t('chat.sessionSetting.refresh')"
            @click.stop="handleRefresh"
          />
          <span v-if="!searchQuery && canRefresh">{{ t('chat.sessionSetting.noModels') }}</span>
          <template v-if="searchQuery || !canRefresh">
            {{ searchQuery ? t('chat.sessionSetting.noSearchResults') : t('chat.sessionSetting.noModels') }}
          </template>
        </div>
      </div>
    </div>

    <!-- Thinking effort tab -->
    <div v-if="activeTab === 'thinking'" class="model-tab-content">
      <div v-if="thinkingLevels.length === 0" class="tab-empty-hint">
        {{ t('chat.sessionSetting.notAvailable') }}
      </div>
      <div v-else class="model-list">
        <div
          v-for="(level, idx) in thinkingLevels"
          :key="level.id"
          class="model-item-wrapper"
        >
          <button
            class="thinking-item"
            :class="{ current: level.id === effectiveThinkingEffort, 'is-default': level.id === defaultThinkingEffort, 'nav-active': listNav.activeIndex.value === idx }"
            @click="selectThinkingEffort(level.id)"
            @contextmenu.prevent="showThinkingDefaultMenu(level.id)"
            @touchstart.passive="onTouchStartThinking(level.id, $event)"
            @touchend="onTouchEnd"
            @touchmove.passive="onTouchMove"
          >
            <span class="model-item-indicator" :class="{ active: level.id === effectiveThinkingEffort }"></span>
            <!-- 档位名而不是 agent 自己的英文名（xhigh / Extra high），
                 与模式页签、底部信息条用同一套规则；认不出档位的照旧显示原名。
                 id 用灰字附在下面，排查时不用翻库就能看到各家自己叫它什么。 -->
            <ModelRow :name="effortDisplayName(level)" :model-id="level.id" :active="level.id === effectiveThinkingEffort" />
            <span v-if="level.id === defaultThinkingEffort" class="default-label">
              <span class="default-text">{{ t('chat.sessionSetting.defaultBadge') }}</span>
              <span class="default-star"><Star :size="12" fill="currentColor" /></span>
            </span>
            <button v-if="!draft && level.id !== defaultThinkingEffort" class="set-default-btn" @click.stop="setDefaultThinkingEffort(level.id)" :title="t('chat.sessionSetting.setAsDefault')" :aria-label="t('chat.sessionSetting.setAsDefault')" :aria-pressed="false">
              <Star :size="12" />
            </button>
          </button>
          <div v-if="idx < thinkingLevels.length - 1" class="model-divider"></div>
        </div>
      </div>
    </div>

    <!-- Mode tab -->
    <div v-if="activeTab === 'mode'" class="model-tab-content">
      <div v-if="!draft && (effectiveModes.length === 0 || (!isACP && !isBuiltin))" class="tab-empty-hint">
        {{ t('chat.sessionSetting.notAvailable') }}
      </div>
      <template v-else>
      <div class="model-list">
        <template v-for="row in modeRows" :key="row.key">
          <div class="model-item-wrapper">
            <button
              class="thinking-item"
              :class="{ current: row.m.id === effectiveModeId, 'is-default': row.m.id === defaultModeId, 'nav-active': listNav.activeIndex.value === row.idx }"
              @click="selectMode(row.m)"
              @contextmenu.prevent="showModeDefaultMenu(row.m)"
              @touchstart.passive="onTouchStartMode(row.m, $event)"
              @touchend="onTouchEnd"
              @touchmove.passive="onTouchMove"
            >
              <span class="model-item-indicator" :class="{ active: row.m.id === effectiveModeId }"></span>
              <!-- 归入四档的模式显示档位的统一名字，认不出的模式原文显示：
                   档位名说的是权限宽窄，而 "Guarded" / "Auto review" 这类
                   说的不是这件事，翻译过来会凭空声明一个没核实过的权限级别。
                   id 一律用灰字附在下面（复用模型行的两行标签），你排查时
                   不用去翻库就能看到各家自己叫它什么。 -->
              <ModelRow :name="row.name" :model-id="row.m.id" :active="row.m.id === effectiveModeId" />
              <span v-if="row.m.id === defaultModeId" class="default-label">
                <span class="default-text">{{ t('chat.sessionSetting.defaultBadge') }}</span>
                <span class="default-star"><Star :size="12" fill="currentColor" /></span>
              </span>
              <button v-if="!draft && row.m.id !== defaultModeId" class="set-default-btn" @click.stop="setDefaultMode(row.m)" :title="t('chat.sessionSetting.setAsDefault')" :aria-label="t('chat.sessionSetting.setAsDefault')" :aria-pressed="false">
                <Star :size="12" />
              </button>
            </button>
            <div v-if="row.idx < modeRows.length - 1" class="model-divider"></div>
          </div>
        </template>
      </div>
      <!-- Auto-Approve toggle (embedded in Mode tab) -->
      <div class="auto-approve-section">
        <div class="model-divider"></div>
        <div class="auto-approve-toggle">
          <div class="auto-approve-label">
            <span class="auto-approve-title">{{ t('chat.autoApprove.title') }}</span>
            <span class="auto-approve-desc">{{ t(draft?.zone ? 'delegate.memberApproval' : 'chat.autoApprove.description') }}</span>
          </div>
          <label class="toggle-switch">
            <input type="checkbox" :checked="effectiveAutoApprove" @change="applyAutoApprove($event.target.checked)" />
            <span class="toggle-slider"></span>
          </label>
        </div>
        <!-- Auto-cruise sits directly under auto-approve: they are the two
             "run unattended" switches, and cruise FORCES auto-approve on
             (one-directional), so the user sees the link where it happens.
             The session-info chip stays as the quick toggle. -->
        <div v-if="!draft" class="auto-approve-toggle auto-cruise-toggle">
          <div class="auto-approve-label">
            <span class="auto-approve-title">{{ t('chat.cruise.label') }}</span>
            <span class="auto-approve-desc">{{ t('chat.cruise.hint') }}</span>
          </div>
          <label class="toggle-switch">
            <input type="checkbox" :checked="effectiveCruise" @change="onCruiseToggle($event.target.checked)" />
            <span class="toggle-slider"></span>
          </label>
        </div>
      </div>
      </template>
    </div>

    <!-- Extra agent-declared options tab. Values and labels come straight from
         the agent, so nothing here needs translating — the row title is the
         agent's own name (e.g. "Fast mode") and the description is its own
         explanation of the trade-off. -->
    <div v-if="activeTab === 'extra'" class="model-tab-content">
      <div v-if="effectiveConfigOptions.length === 0" class="tab-empty-hint">
        {{ t('chat.sessionSetting.notAvailable') }}
      </div>
      <template v-else>
      <div
        v-for="opt in effectiveConfigOptions"
        :key="opt.configId"
        class="extra-config-section"
      >
        <div class="extra-config-head">
          <span class="extra-config-title">{{ opt.name || opt.configId }}</span>
          <span v-if="opt.description" class="extra-config-desc">{{ opt.description }}</span>
        </div>
        <div v-if="opt.type === 'boolean'" class="model-list">
          <div
            v-for="(v, idx) in booleanChoices"
            :key="v.id"
            class="model-item-wrapper"
          >
            <button
              class="thinking-item"
              :class="{ current: v.id === opt.currentValueId }"
              @click="selectConfigOption(opt, v.id)"
            >
              <span class="model-item-indicator" :class="{ active: v.id === opt.currentValueId }"></span>
              <span class="model-item-name">{{ v.name }}</span>
            </button>
            <div v-if="idx < booleanChoices.length - 1" class="model-divider"></div>
          </div>
        </div>
        <div v-else class="model-list">
          <div
            v-for="(v, idx) in opt.values || []"
            :key="v.id"
            class="model-item-wrapper"
          >
            <button
              class="thinking-item"
              :class="{ current: v.id === opt.currentValueId }"
              @click="selectConfigOption(opt, v.id)"
            >
              <span class="model-item-indicator" :class="{ active: v.id === opt.currentValueId }"></span>
              <span class="model-item-name">{{ v.name || v.id }}</span>
            </button>
            <div v-if="idx < (opt.values || []).length - 1" class="model-divider"></div>
          </div>
        </div>
      </div>
      </template>
    </div>

    <!-- Context usage tab. ContextUsageDetail deliberately carries NO outer
         padding of its own (its single-chat host, `.usage-popup`, supplies it),
         so the padding has to come from this wrapper — otherwise the rows sit
         flush against the sheet edges. -->
    <div v-if="activeTab === 'usage'" class="model-tab-content usage-tab-content">
      <p v-if="!hasUsage" class="tab-empty-hint">{{ t('chat.sessionSetting.noUsage') }}</p>
      <ContextUsageDetail v-else :usage="usageSnapshot" :token-rate="effectiveTokenRate" :show-compact="canCompactHere" :compacting="compacting" @compact="onCompact" />
      <p v-if="compactError" class="usage-error">{{ compactError }}</p>
    </div>

    <!-- Long-press PopupMenu for "Set as Default" (kept for backward compat) -->
    <PopupMenu v-model:show="showDefaultPopupMenu" :target-element="longPressTarget" :max-width="180" :max-height="100" :menu-items-count="1">
      <button class="popup-set-default" @click="setAsDefault">
        {{ t('chat.sessionSetting.setAsDefault') }}
      </button>
    </PopupMenu>
  </BottomSheet>
</template>

<script setup>
import { ref, computed, watch, onMounted, onBeforeUnmount, nextTick } from 'vue'
import { useI18n } from 'vue-i18n'
import { Star, Cpu, Brain, ShieldAlert, Activity, Gauge } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import PopupMenu from '@/components/common/PopupMenu.vue'
import RefreshButton from '@/components/common/RefreshButton.vue'
import ModelRow from '@/components/common/ModelRow.vue'
import { modeDisplayName, effortDisplayName } from '@/utils/optionDisplay'
import SearchInput from '@/components/common/SearchInput.vue'
import ContextUsageDetail from '@/components/chat/ContextUsageDetail.vue'
import { apiGet, apiPatch, apiPost } from '@/utils/api'
import { normalizeTokenRate } from '@/utils/usageDisplay'
import { attachDragScroll, canDragScroll } from '@/utils/dragScroll'
import { onHorizontalWheel } from '@/utils/horizontalWheelScroll'
import { appLog } from '@/utils/appLog'
import { bareModelId } from '@/utils/modelSelection'
import { compactGroupMember } from '@/composables/useGroupChat'
import { useAgents } from '@/composables/useAgents'
import { AGENT_REFRESH_TIMEOUT_MS, useAgentRefresh } from '@/composables/useAgentRefresh'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { formatModelIdForDisplay } from '@/utils/modelDisplay'
import { patchAgentPref } from '@/composables/useSettingsConfig'
import { useToast } from '@/composables/useToast'

const props = defineProps({
  draft: Object,
  open: Boolean,
  agentId: String,
  initialTab: { type: String, default: 'model' },
  /**
   * Session whose settings this drawer edits. Empty means "the current
   * session" — the shared session-identity refs, which is how single chat has
   * always worked.
   *
   * Non-empty is the group-member path: clicking a member in the roster opens
   * this drawer on THAT member's row. A member row is a real session (it owns
   * the agent binding and its own context window) but it is NOT the current
   * session, so every value must come from this prop instead of the singleton
   * refs — otherwise the drawer would show the group's host state while
   * claiming to describe the member.
   */
  targetSessionId: { type: String, default: '' },
  /**
   * Output speed of the latest completed reply for the CURRENT session.
   *
   * The host that owns the message list (ChatInputBar) is the only place that
   * can read per-message metadata, and this drawer does not receive messages.
   * Target mode ignores it in favour of the measurement the settings endpoint
   * returns for THAT row (a group member has no messages of its own to read).
   */
  tokenRate: { type: Object, default: null },
})

const emit = defineEmits(['close', 'switch-model', 'switch-thinking-effort', 'switch-mode', 'switch-config-option', 'changed'])

const { t } = useI18n()
const toast = useToast()
const { getAgentModels, getDefaultModelId, getAgentThinkingEffortLevels, getAgent, updateAgentField, isBuiltinAgent, supportsACP,
  getAgentAvailableModes, getAgentAvailableConfigOptions, getAgentThinkingEffortLevelsIncludingACP } = useAgents()
const identity = useSessionIdentity()
const { currentModelId, currentThinkingEffort, currentModeId, availableThinkingEfforts, availableModes, autoApprove, toggleAutoApprove, cruise, toggleCruise } = identity

// ── Target-session state ──
// When targetSessionId is set (group member), the drawer describes THAT session
// and the singleton refs above describe the CURRENT one. Every read below goes
// through these indirections so a single component serves both cases.
const isTargeted = computed(() => !!props.targetSessionId || !!props.draft)
const sessionTarget = ref(null)
const capabilities = ref(null)
const target = computed({
  get() {
    const d = props.draft
    if (!d) return sessionTarget.value
    const a = getAgent(props.agentId)
    const caps = capabilities.value
    const defaultId = getDefaultModelId(props.agentId)
    const modelId = d.model || caps?.modelId || defaultId
    // The agent cache describes the default model. A different model may
    // have neither its Fast option nor its ACP effort levels.
    const fallbackLevels = modelId === defaultId ? getAgentThinkingEffortLevelsIncludingACP : getAgentThinkingEffortLevels
    const options = caps?.configOptions ?? (modelId === defaultId ? getAgentAvailableConfigOptions(props.agentId) : [])
    const modes = caps?.modeState?.availableModes || getAgentAvailableModes(props.agentId)
    return {
      modelId,
      autoApprove: d.autoApprove ?? a?.autoApprove ?? false,
      modeState: { currentModeId: d.modeId || a?.preferredMode, availableModes: d.zone === 'readonly' ? [] : modes },
      thinkingEffortState: {
        currentId: d.thinkingEffort || a?.preferredThinkingEffort,
        availableLevels: caps?.thinkingEffortState?.availableLevels ?? fallbackLevels(props.agentId).map(id => ({ id })),
      },
      configOptions: options.map(opt => ({ ...opt, currentValueId: d.configOptions?.[opt.configId] ?? opt.currentValueId })),
    }
  },
  set(value) { sessionTarget.value = value },
})
const targetUsage = ref(null)
// The targeted row's latest measured output speed (member row context_state).
const targetTokenRate = ref(null)
const compacting = ref(false)
const compactError = ref('')
// The target session the in-flight compaction belongs to ('' when idle).
const compactingFor = ref('')

const effectiveModelId = computed(() => isTargeted.value ? (target.value?.modelId || '') : currentModelId.value)
const effectiveModeId = computed(() => isTargeted.value ? (target.value?.modeState?.currentModeId || '') : currentModeId.value)
const effectiveThinkingEffort = computed(() => isTargeted.value ? (target.value?.thinkingEffortState?.currentId || '') : currentThinkingEffort.value)
const effectiveAutoApprove = computed(() => isTargeted.value ? target.value?.autoApprove === true : autoApprove.value)
const effectiveCruise = computed(() => isTargeted.value ? target.value?.cruise === true : cruise.value)
const effectiveModes = computed(() => isTargeted.value ? (target.value?.modeState?.availableModes || []) : availableModes.value)
const effectiveEfforts = computed(() => isTargeted.value ? (target.value?.thinkingEffortState?.availableLevels || []) : availableThinkingEfforts.value)
// Agent-declared options (codex "fast-mode"). Same two-source rule as the rest:
// a group member's drawer must describe THAT member, not the current chat.
const effectiveConfigOptions = computed(() => isTargeted.value ? (target.value?.configOptions || []) : identity.configOptions.value)
// Boolean options carry no agent-provided value labels; the two states are
// fixed, so they are localized here instead of coming from the wire.
const booleanChoices = computed(() => [
  { id: 'true', name: t('chat.sessionSetting.on') },
  { id: 'false', name: t('chat.sessionSetting.off') },
])
// Output speed shown in the usage tab. Target mode must use the target row's
// measurement (the host's prop describes the CURRENT session and would be
// another member's number). normalizeTokenRate guards both shapes identically.
const effectiveTokenRate = computed(() => isTargeted.value ? targetTokenRate.value : normalizeTokenRate(props.tokenRate))

// The tab only exists while options are advertised. If they disappear under the
// open drawer (model switch drops them), fall back to the model tab instead of
// leaving an unhighlighted strip with an "unavailable" body.
watch(effectiveConfigOptions, (opts) => {
  if (activeTab.value === 'extra' && (!opts || opts.length === 0)) activeTab.value = 'model'
})

/** Load the targeted session's state. No-op for the single-chat path. */
async function loadTarget() {
  // A compaction belongs to the member it was started for. Opening ANOTHER
  // member's panel while one is still running used to keep the spinner and the
  // disabled button, so the new member looked busy when it was idle (and the
  // button stayed dead until the first member's compaction finished).
  //
  // Guarded on an actual CHANGE: re-opening the SAME member's drawer during its
  // compaction must keep the spinner, or the panel would claim it is idle while
  // the request is still in flight.
  if (props.targetSessionId !== compactingFor.value) {
    compacting.value = false
    compactError.value = ''
  }
  if (props.draft || !props.targetSessionId) {
    target.value = null
    targetUsage.value = null
    targetTokenRate.value = null
    return
  }
  try {
    const data = await apiGet(`/api/ai/session/settings?session_id=${encodeURIComponent(props.targetSessionId)}`)
    target.value = data
    targetUsage.value = data?.usageState || null
    // A group member row has no chat_history of its own, so this field is the
    // only source of its speed; the drawer renders it in the shared panel.
    targetTokenRate.value = normalizeTokenRate(data?.tokenRate)
  } catch (err) {
    target.value = null
    targetUsage.value = null
    targetTokenRate.value = null
    appLog.w('SessionDrawer', 'load target session settings failed', err)
  }
}

watch(() => [props.open, props.targetSessionId, !!props.draft], ([open]) => {
  if (open) loadTarget()
}, { immediate: true })

/** Usage snapshot for the usage tab (shared shape with the info-row popup). */
const usageSnapshot = computed(() => {
  if (isTargeted.value) return targetUsage.value
  return {
    used: identity.contextUsed.value,
    size: identity.contextSize.value,
    inputTokens: identity.contextInputTokens.value,
    outputTokens: identity.contextOutputTokens.value,
    totalTokens: identity.contextTotalTokens.value,
    cachedReadTokens: identity.contextCachedReadTokens.value,
    cachedWriteTokens: identity.contextCachedWriteTokens.value,
    thoughtTokens: identity.contextThoughtTokens.value,
    cost: identity.contextCost.value,
    currency: identity.contextCurrency.value,
    cacheCreationTokens: identity.contextCacheCreationTokens.value,
    cacheHitTokens: identity.contextCacheHitTokens.value,
    cacheMissTokens: identity.contextCacheMissTokens.value,
    credit: identity.contextCredit.value,
    usageByCategory: identity.contextUsageByCategory.value,
  }
})
// "Carries any usage", not "has a context window": a session whose only
// billing was a generation tool has credit with no window, and gating on size
// alone hid the whole panel (the credit row included).
const hasUsage = computed(() => {
  const u = usageSnapshot.value
  return !!u && ((u.size ?? 0) > 0 || (u.used ?? 0) > 0 || (u.credit ?? 0) > 0 ||
    (u.inputTokens ?? 0) > 0 || (u.outputTokens ?? 0) > 0 || (u.totalTokens ?? 0) > 0)
})
// Compaction needs a real window to compress — credit alone is not enough.
const hasWindow = computed(() => (usageSnapshot.value?.size ?? 0) > 0)
// Compaction is offered for a group member (it is a group-only action) and for
// the current single chat. A member that never reported a window has nothing to
// compact. A DISABLED member still can: muting only removes it from the schedule,
// its context window is untouched (and is what most needs compacting).
//
// A member whose agent has no ACP command must NOT offer it either: /compact is
// an ACP slash command, and such an agent has no command channel — sending the
// text would reach the model as prose. The server rejects that case with a 400,
// so showing the button only produced an error after the click.
const canCompactHere = computed(() => {
  if (!hasWindow.value) return false
  // Single chat: the built-in agent handles "/compact" in its own engine
  // (ai.ChatRequest.ForceCompact), so it compacts just like an ACP agent does.
  if (!isTargeted.value) return true
  if (!target.value?.isGroupMember) return false
  // The member row's agent is the authority; its ACP command decides whether a
  // slash-command channel exists at all.
  return supportsACP(props.agentId || '')
})

async function onCompact() {
  if (props.draft || !isTargeted.value || compacting.value) return
  // Record WHICH member is compacting: the panel can be pointed at another one
  // while this request is still running, and the state must not leak across.
  const sid = target.value?.sessionId || props.targetSessionId
  compactingFor.value = props.targetSessionId
  compacting.value = true
  compactError.value = ''
  try {
    const usage = await compactGroupMember(sid, props.targetSessionId)
    if (usage) targetUsage.value = usage
    emit('changed')
  } catch (err) {
    // Only surface the error if the panel still shows this member.
    if (props.targetSessionId === compactingFor.value) {
      compactError.value = err instanceof Error ? err.message : String(err)
    }
  } finally {
    // Same guard: a result for a member the user has navigated away from must
    // not clear (or set) the state of the one now on screen.
    if (props.targetSessionId === compactingFor.value) compacting.value = false
  }
}

/** Auto-cruise toggle. Targeted sessions write through their own endpoint. */
async function onCruiseToggle(enabled) {
  if (props.draft) return
  if (!isTargeted.value) {
    toggleCruise(enabled)
    return
  }
  try {
    await apiPatch(`/api/ai/session/settings`, {
      sessionId: props.targetSessionId,
      cruise: enabled,
    })
    // Cruise forces auto-approve on server-side (one-directional); mirror it
    // locally so the switch next to it does not contradict the state we just
    // read back.
    if (target.value) {
      target.value = { ...target.value, cruise: enabled, autoApprove: enabled ? true : target.value.autoApprove }
    }
    emit('changed')
  } catch (err) {
    appLog.w('SessionDrawer', 'toggle cruise failed', err)
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

const activeTab = ref('model')
const searchQuery = ref('')
const { refreshing, canRefresh, refresh: refreshAgent } = useAgentRefresh(() => props.agentId)
// Applying the shared refresh can reselect the live chat's model. Keep a
// draft's model list local and reload its per-model capabilities below.
const draftModels = ref(null)
let draftRefreshController = null
function resetDraftRefresh() {
  if (draftRefreshController) {
    draftRefreshController.abort()
    draftRefreshController = null
    refreshing.value = false
  }
  draftModels.value = null
}
watch([() => props.open, () => props.agentId, () => props.draft], resetDraftRefresh)
onBeforeUnmount(resetDraftRefresh)

async function handleRefresh() {
  if (!props.draft) return refreshAgent()
  if (!props.open || refreshing.value) return
  const harnessId = getAgent(props.agentId)?.harnessId
  const controller = new AbortController()
  draftRefreshController = controller
  refreshing.value = true
  try {
    if (!harnessId) throw new Error('Missing harness')
    const data = await apiPost(`/api/harnesses/${harnessId}/refresh-models`, {}, {
      timeoutMs: AGENT_REFRESH_TIMEOUT_MS, signal: controller.signal,
    })
    if (controller.signal.aborted) return
    if (Array.isArray(data?.models)) draftModels.value = data.models
    toast.show(t('chat.sessionSetting.refreshSuccess'), { icon: 'success', type: 'success', duration: 2000 })
  } catch (err) {
    if (controller.signal.aborted) return
    appLog.w('SessionDrawer', 'refresh draft models failed', err)
    toast.show(t('chat.sessionSetting.refreshFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  } finally {
    if (draftRefreshController === controller) {
      draftRefreshController = null
      refreshing.value = false
    }
  }
}

// Model changes must take effect even while a slow catalog refresh is running.
watch(() => [props.open, props.agentId, props.draft?.model, draftModels.value], async ([open, id, model], _, cleanup) => {
  if (!props.draft || !open || !id) return
  const controller = new AbortController()
  cleanup(() => controller.abort())
  capabilities.value = null
  try {
    const data = await apiGet(`/api/delegate/capabilities?${new URLSearchParams({ agentId: id, model: model || '' })}`, { signal: controller.signal })
    if (!controller.signal.aborted) capabilities.value = data
  } catch (err) {
    if (!controller.signal.aborted) appLog.w('SessionDrawer', 'load draft options failed', err)
  }
}, { immediate: true })
const showDefaultPopupMenu = ref(false)
const longPressTarget = ref(null)
const pendingDefaultModel = ref(null)
const pendingDefaultThinking = ref(null)
const pendingDefaultMode = ref(null)

// Long-press state
let longPressTimer = null
const longPressTriggered = ref(false)

// Initialize activeTab from initialTab prop
activeTab.value = props.initialTab || 'model'

// Computed data
const models = computed(() => draftModels.value ?? getAgentModels(props.agentId || ''))
// Thinking levels: ACP mode shows ACP-reported levels only; CLI mode shows static levels
const thinkingLevels = computed(() => {
  if (props.draft) return effectiveEfforts.value
  if (isACP.value) {
    const acpLevels = effectiveEfforts.value
    if (acpLevels.length > 0) return acpLevels
    // ACP has not reported levels for this session.
    //
    // Single chat keeps showing an empty tab: its chip comes from the live
    // stream, and inventing a list the agent never advertised would offer
    // choices the agent may reject.
    //
    // A TARGETED session (group member) is different: its connection may not be
    // live at all when the drawer opens, so "no reported levels" is the normal
    // state rather than a signal. Falling back to the agent's static levels is
    // what makes the tab usable there instead of permanently empty — the same
    // list the member's next turn would accept.
    if (isTargeted.value) {
      return getAgentThinkingEffortLevels(props.agentId || '').map(id => ({ id, name: id }))
    }
    return []
  }
  // CLI mode: agent BackendSpec static levels
  return getAgentThinkingEffortLevels(props.agentId || '').map(id => ({ id, name: id }))
})

// The agent's ACP command IS the answer: it decides whether this drawer shows
// the ACP-only tabs (mode, thinking effort, slash-command-driven controls). No
// session row carries a transport any more — the server clears that column and
// derives it from the command, so reading it here could only restate the same
// fact or lag behind it.
const isACP = computed(() => supportsACP(props.agentId || ''))

// The built-in agent has no ACP connection but does define its own modes.
// Without this the mode tab renders "not available" for the one backend whose
// modes this build actually controls.
const isBuiltin = computed(() => isBuiltinAgent(props.agentId || ''))

const agentName = computed(() => {
  const agent = getAgent(props.agentId || '')
  return agent ? agent.name : ''
})

const defaultModelId = computed(() => {
  const agent = getAgent(props.agentId || '')
  return agent?.preferredModel || ''
})

const defaultThinkingEffort = computed(() => {
  const agent = getAgent(props.agentId || '')
  return agent?.preferredThinkingEffort || ''
})

const defaultModeId = computed(() => {
  const agent = getAgent(props.agentId || '')
  return agent?.preferredMode || ''
})

const filteredModels = computed(() => {
  const q = searchQuery.value.toLowerCase().trim()
  if (!q) return models.value
  // Match the formatted id too: the list shows the readable form, so a query
  // typed against what the user sees must hit (the raw id may not contain it).
  // The provider name matches as well: once several providers share one list,
  // typing a provider's name is the fastest way to narrow it down.
  return models.value.filter(m =>
    m.name.toLowerCase().includes(q) ||
    m.id.toLowerCase().includes(q) ||
    (m.provider || '').toLowerCase().includes(q) ||
    formatModelIdForDisplay(m.id).toLowerCase().includes(q),
  )
})

// Flat rows carrying the provider grouping, so the template stays a single
// v-for while the keyboard navigation keeps its plain index. `idx` is the
// position in filteredModels, which is exactly what listNav expects.
//
// `head` is set only on the FIRST row of each provider group (and only when the
// entry names one). Rows without a provider (a backend's own models, or a
// single-provider binding) get no heading — the list then looks exactly as it
// did before.
const modelRows = computed(() => {
  const list = filteredModels.value
  const rows = []
  let lastProvider = null
  list.forEach((m, idx) => {
    const provider = m.provider || ''
    const next = list[idx + 1]
    rows.push({
      m,
      idx,
      head: provider && provider !== lastProvider ? provider : '',
      lastInGroup: !next || (next.provider || '') !== provider,
    })
    lastProvider = provider
  })
  return rows
})

/**
 * 模式列表，平铺一层，不分组。
 *
 * 档位只用来决定每一行叫什么（有档位显示档位名，认不出显示原名），
 * 不再决定顺序，也不画组标题：多数后端一档只有一个模式，标题会和
 * 它下面那行的名字一模一样，等于把三行写成六行。
 *
 * 顺序保持各家 CLI 自己给的先后——那是它们认为最常用的排列，我们
 * 重排反而会让老用户找不到自己习惯的那个。
 *
 * idx 是键盘上下选中的下标，必须对应 effectiveModes 的原始位置，
 * 否则回车会选中错的那一行。
 */
const modeRows = computed(() =>
  effectiveModes.value.map((m, idx) => ({
    key: m.id,
    m,
    idx,
    name: modeDisplayName(m),
  })),
)

// ── Keyboard ↑/↓ + Enter navigation over the active tab's list ──
const listNav = useListNav({
  getCount: () => {
    if (activeTab.value === 'model') return filteredModels.value.length
    if (activeTab.value === 'thinking') return thinkingLevels.value.length
    if (activeTab.value === 'mode') return effectiveModes.value.length
    return 0
  },
  onConfirm: (idx) => {
    if (activeTab.value === 'model') selectModel(filteredModels.value[idx])
    else if (activeTab.value === 'thinking') selectThinkingEffort(thinkingLevels.value[idx].id)
    else if (activeTab.value === 'mode') selectMode(effectiveModes.value[idx])
  },
  scrollSelector: '.model-list .model-item, .model-list .thinking-item',
})

// Document-level keys so navigation works regardless of where focus is inside the drawer
useListKeys({ isOpen: () => props.open, nav: listNav })


// Reset highlight when switching tabs or the model search changes
// (thinkingLevels/availableModes are computed lazily, so we avoid watching them
// directly to prevent eager evaluation in mocked/test contexts.)
watch([activeTab, searchQuery], () => listNav.reset())

// Reset search when tab changes or drawer reopens
watch(() => props.open, (val) => {
  if (val) {
    searchQuery.value = ''
    activeTab.value = props.initialTab || 'model'
  }
})

// ── Write routing ──
// A targeted session (group member) writes through its own endpoint; the
// current session keeps using the shared identity actions, which own the
// optimistic chips in the info bar. Both paths land on the same server code.
async function persistTargeted(payload) {
  const res = await apiPatch('/api/ai/session/settings', { sessionId: props.targetSessionId, ...payload })
  emit('changed')
  await loadTarget()
  return res
}

function applyAutoApprove(checked) {
  if (props.draft) {
    props.draft.autoApprove = checked
    return
  }
  if (isTargeted.value) {
    // toggleAutoApprove() writes the CURRENT session, which would silently
    // change the group's setting while the drawer claims to edit the member.
    persistTargeted({ autoApprove: checked }).catch((err) => {
      appLog.w('SessionDrawer', 'toggle auto-approve failed', err)
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    })
    if (target.value) target.value = { ...target.value, autoApprove: checked }
    return
  }
  toggleAutoApprove(checked)
}

// ── Tab strip scrolling ──
// Five tabs overflow a phone width. Touch already pans natively; this adds the
// two paths a finger cannot use: mouse drag (the scrollbar is hidden) and the
// wheel (which would otherwise scroll the drawer body vertically).
const tabStripRef = ref(null)
const tabStripOverflow = ref(false)
let stopTabDragScroll = null
let tabResizeObserver = null

/** Attach/detach drag-to-scroll to match whether the strip actually overflows. */
function syncTabDragScroll() {
  const el = tabStripRef.value
  if (!el) return
  const shouldAttach = canDragScroll('mouse', 0, el.scrollWidth, el.clientWidth)
  tabStripOverflow.value = shouldAttach
  if (shouldAttach && !stopTabDragScroll) {
    stopTabDragScroll = attachDragScroll(el)
  } else if (!shouldAttach && stopTabDragScroll) {
    stopTabDragScroll()
    stopTabDragScroll = null
  }
}

/** Keep the ACTIVE tab visible: a tab reached by keyboard nav or by the
 *  `initialTab` prop can sit off-screen at the far end of the strip. */
function scrollActiveTabIntoView() {
  const el = tabStripRef.value
  if (!el) return
  const active = el.querySelector('.model-tab.active')
  if (!active || typeof active.scrollIntoView !== 'function') return
  active.scrollIntoView({ behavior: 'auto', block: 'nearest', inline: 'nearest' })
}

onMounted(() => {
  nextTick(() => {
    syncTabDragScroll()
    scrollActiveTabIntoView()
  })
  // The strip's overflow depends on its rendered width (drawer resize, phone
  // rotation, a locale with longer labels). Re-measure instead of assuming the
  // mount-time result holds.
  if (typeof ResizeObserver !== 'undefined') {
    tabResizeObserver = new ResizeObserver(() => syncTabDragScroll())
    if (tabStripRef.value) tabResizeObserver.observe(tabStripRef.value)
  }
})

onBeforeUnmount(() => {
  stopTabDragScroll?.()
  stopTabDragScroll = null
  tabResizeObserver?.disconnect()
  tabResizeObserver = null
})

// The drawer is a keep-alive-ish sheet: it mounts once and toggles `open`, so
// the strip can go from hidden (zero width) to laid out on every open. Re-measure
// when it opens, and bring the active tab back into view.
watch(() => props.open, (open) => {
  if (!open) return
  nextTick(() => {
    syncTabDragScroll()
    scrollActiveTabIntoView()
  })
})

watch(activeTab, () => nextTick(scrollActiveTabIntoView))

// --- Model selection ---

function selectModel(model) {
  if (props.draft) {
    if (model.id !== effectiveModelId.value) {
      props.draft.thinkingEffort = ''
      props.draft.configOptions = {}
    }
    props.draft.model = model.id
    return
  }
  if (longPressTriggered.value) {
    longPressTriggered.value = false
    return
  }
  if (isTargeted.value) {
    persistTargeted({ modelId: model.id }).then((res) => {
      // The member's connection is busy (a group turn is running), so the
      // server stored the choice instead of applying it: the switch lands on
      // that member's next turn, which the group can start without the user
      // sending anything. Say so rather than letting the reloaded panel imply
      // the running turn already changed model (issue #671).
      if (res?.modelSwitchDeferred) {
        toast.show(t('chat.modelSwitcher.deferredMember'), { icon: 'pending', type: 'info' })
      }
    }).catch((err) => {
      appLog.w('SessionDrawer', 'switch model failed', err)
      toast.show(err?.message || t('chat.modelSwitcher.switchFailed'), { icon: 'warning', type: 'error' })
    })
    emit('close')
    return
  }
  emit('switch-model', model)
  emit('close')
}

// --- Thinking effort selection ---

function selectThinkingEffort(level) {
  if (props.draft) {
    props.draft.thinkingEffort = level
    return
  }
  if (longPressTriggered.value) {
    longPressTriggered.value = false
    return
  }
  if (isTargeted.value) {
    persistTargeted({ thinkingEffort: level }).catch((err) => {
      appLog.w('SessionDrawer', 'switch thinking effort failed', err)
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    })
    emit('close')
    return
  }
  emit('switch-thinking-effort', level)
  emit('close')
}

// --- Agent-declared options (codex "fast-mode", issue #634) ---

function selectConfigOption(opt, value) {
  if (!opt?.configId || !value || value === opt.currentValueId) return
  if (props.draft) {
    props.draft.configOptions = { ...props.draft.configOptions, [opt.configId]: value }
    return
  }
  if (isTargeted.value) {
    // A member's drawer must write the MEMBER. The shared identity refs
    // describe the current chat, so going through them would silently change
    // the wrong session's setting while the panel claims to edit this one.
    if (target.value?.configOptions) {
      target.value = {
        ...target.value,
        configOptions: target.value.configOptions.map(o =>
          o.configId === opt.configId ? { ...o, currentValueId: value } : o),
      }
    }
    // NOT persistTargeted(): it reloads the session immediately, and the server
    // forwards this option to the agent asynchronously — the reload would read
    // the OLD value and undo the optimistic update. The next load reconciles.
    apiPatch('/api/ai/session/settings', {
      sessionId: props.targetSessionId,
      configOptions: { [opt.configId]: value },
    }).then(() => emit('changed')).catch((err) => {
      appLog.w('SessionDrawer', 'switch config option failed', err)
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    })
    return
  }
  // Optimistic: the agent echoes its state back over WS, which replaces the
  // list wholesale. Closing keeps the click feeling like the other pickers.
  identity.setConfigOptionValue(opt.configId, value)
  emit('switch-config-option', { configId: opt.configId, value })
  emit('close')
}

// --- Mode selection ---

function selectMode(mode) {
  if (props.draft) {
    if (props.draft.zone !== 'readonly') props.draft.modeId = mode.id
    return
  }
  if (longPressTriggered.value) {
    longPressTriggered.value = false
    return
  }
  if (isTargeted.value) {
    persistTargeted({ modeId: mode.id }).catch((err) => {
      appLog.w('SessionDrawer', 'switch mode failed', err)
      toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
    })
    emit('close')
    return
  }
  emit('switch-mode', mode)
  emit('close')
}

// --- Set default model/thinking directly via set-as-default button ---
// Setting an item as default also selects it as the current session choice.

async function setDefaultModel(model) {
  if (props.draft) return
  try {
    await patchAgentPref(props.agentId, 'preferred_model', model.id)
    updateAgentField(props.agentId, 'preferredModel', model.id)
    emit('switch-model', model)
    toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: model.name || model.id }), { icon: 'star', type: 'success', duration: 2000 })
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function setDefaultThinkingEffort(level) {
  if (props.draft) return
  try {
    await patchAgentPref(props.agentId, 'preferred_thinking_effort', level)
    updateAgentField(props.agentId, 'preferredThinkingEffort', level)
    emit('switch-thinking-effort', level)
    const levelName = effortDisplayName(thinkingLevels.value.find(l => l.id === level) || { id: level })
    toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: levelName }), { icon: 'star', type: 'success', duration: 2000 })
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

async function setDefaultMode(mode) {
  if (props.draft) return
  try {
    await patchAgentPref(props.agentId, 'preferred_mode', mode.id)
    updateAgentField(props.agentId, 'preferredMode', mode.id)
    emit('switch-mode', mode)
    toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: modeDisplayName(mode) }), { icon: 'star', type: 'success', duration: 2000 })
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

// --- Long-press for "Set as Default" (kept for popup menu compat) ---

function onTouchStart(model, event) {
  if (props.draft) return
  longPressTriggered.value = false
  longPressTimer = setTimeout(() => {
    // Resolve element at callback time, not at touchstart time,
    // to avoid stale DOM reference if Vue re-renders during the delay.
    const el = event.target.closest('.model-item, .thinking-item')
    longPressTriggered.value = true
    pendingDefaultModel.value = model.id
    pendingDefaultThinking.value = null
    pendingDefaultMode.value = null
    longPressTarget.value = el
    showDefaultPopupMenu.value = true
  }, 500)
}

function onTouchStartThinking(level, event) {
  if (props.draft) return
  longPressTriggered.value = false
  longPressTimer = setTimeout(() => {
    const el = event.target.closest('.model-item, .thinking-item')
    longPressTriggered.value = true
    pendingDefaultThinking.value = level
    pendingDefaultModel.value = null
    pendingDefaultMode.value = null
    longPressTarget.value = el
    showDefaultPopupMenu.value = true
  }, 500)
}

function onTouchStartMode(mode, event) {
  if (props.draft) return
  longPressTriggered.value = false
  longPressTimer = setTimeout(() => {
    const el = event.target.closest('.model-item, .thinking-item')
    longPressTriggered.value = true
    pendingDefaultMode.value = mode.id
    pendingDefaultModel.value = null
    pendingDefaultThinking.value = null
    longPressTarget.value = el
    showDefaultPopupMenu.value = true
  }, 500)
}

function onTouchEnd() {
  clearTimeout(longPressTimer)
  // Reset longPressTriggered after a tick so the click handler can check it
  if (longPressTriggered.value) {
    setTimeout(() => { longPressTriggered.value = false }, 100)
  }
}

function onTouchMove() {
  clearTimeout(longPressTimer)
}

function showDefaultMenu(model) {
  if (props.draft) return
  pendingDefaultModel.value = model.id
  pendingDefaultThinking.value = null
  pendingDefaultMode.value = null
  // For contextmenu, use the event target as anchor
  longPressTarget.value = null
  showDefaultPopupMenu.value = true
}

function showThinkingDefaultMenu(level) {
  if (props.draft) return
  pendingDefaultThinking.value = level
  pendingDefaultModel.value = null
  pendingDefaultMode.value = null
  longPressTarget.value = null
  showDefaultPopupMenu.value = true
}

function showModeDefaultMenu(mode) {
  if (props.draft) return
  pendingDefaultMode.value = mode.id
  pendingDefaultModel.value = null
  pendingDefaultThinking.value = null
  longPressTarget.value = null
  showDefaultPopupMenu.value = true
}

async function setAsDefault() {
  showDefaultPopupMenu.value = false
  longPressTarget.value = null
  if (props.draft) return
  try {
    if (pendingDefaultModel.value !== null) {
      await patchAgentPref(props.agentId, 'preferred_model', pendingDefaultModel.value)
      updateAgentField(props.agentId, 'preferredModel', pendingDefaultModel.value)
      const model = models.value.find(m => m.id === pendingDefaultModel.value)
      if (model) emit('switch-model', model)
      toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: model?.name || model?.id || pendingDefaultModel.value }), { icon: 'star', type: 'success', duration: 2000 })
    } else if (pendingDefaultThinking.value !== null) {
      await patchAgentPref(props.agentId, 'preferred_thinking_effort', pendingDefaultThinking.value)
      updateAgentField(props.agentId, 'preferredThinkingEffort', pendingDefaultThinking.value)
      emit('switch-thinking-effort', pendingDefaultThinking.value)
      const levelName = effortDisplayName(thinkingLevels.value.find(l => l.id === pendingDefaultThinking.value) || { id: pendingDefaultThinking.value })
      toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: levelName }), { icon: 'star', type: 'success', duration: 2000 })
    } else if (pendingDefaultMode.value !== null) {
      await patchAgentPref(props.agentId, 'preferred_mode', pendingDefaultMode.value)
      updateAgentField(props.agentId, 'preferredMode', pendingDefaultMode.value)
      const mode = effectiveModes.value.find(m => m.id === pendingDefaultMode.value)
      if (mode) emit('switch-mode', mode)
      toast.show(t('chat.sessionSetting.setDefaultSuccess', { name: mode ? modeDisplayName(mode) : pendingDefaultMode.value }), { icon: 'star', type: 'success', duration: 2000 })
    }
  } catch {
    toast.show(t('settings.saveFailed'), { icon: 'warning', type: 'error', duration: 3000 })
  }
}

function handleClose() {
  emit('close')
}

defineExpose({
  activeTab,
  searchQuery,
  showDefaultPopupMenu,
  refreshing,
  setDefaultModel,
  setDefaultThinkingEffort,
  selectMode,
  selectThinkingEffort,
  _setActiveTab(val) { activeTab.value = val },
  _setSearchQuery(val) { searchQuery.value = val },
  // The mode ids in the order the list is drawn (tiered first, then singletons).
  // Exposed so a test can prove keyboard navigation follows the VISUAL order
  // rather than the server's original index.
  _getModeRowsOrder() { return modeRows.value.map(r => r.m.id) },
  _getActiveTab() { return activeTab.value },
  _getFilteredModels() { return filteredModels.value },
  _getSearchQuery() { return searchQuery.value },
})
</script>

<style scoped>
.session-setting-tabs {
  display: flex;
  gap: 0;
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
  /* Five tabs overflow a phone width. Scroll sideways instead of squeezing the
     labels: `overflow-x: auto` + `nowrap` keeps each tab at its natural width,
     touch pans natively with momentum, and the mouse gets drag/wheel below. */
  overflow-x: auto;
  overflow-y: hidden;
  overscroll-behavior-x: contain;
  -webkit-overflow-scrolling: touch;
  /* Hidden scrollbar: it is taller than the tab row on mobile, and a visible
     bar under the labels reads as a second border. */
  scrollbar-width: none;
}

.session-setting-tabs::-webkit-scrollbar {
  display: none;
}

/* Drag-to-scroll affordance, only while the strip actually overflows (the class
   is set from a real overflow measurement, so a strip that fits stays inert). */
.session-setting-tabs.is-overflowing {
  cursor: grab;
}

.session-setting-tabs.is-overflowing.is-dragging {
  cursor: grabbing;
  user-select: none;
  -webkit-user-select: none;
}

.model-tab {
  /* Natural width, not `flex: 1`: equal division is what forced the labels to
     squeeze/ellipsis once there were five. `flex-shrink: 0` keeps a tab from
     being compressed when the strip is narrower than its content. */
  flex: 0 0 auto;
  flex-shrink: 0;
  white-space: nowrap;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: var(--space-2);
  padding: var(--space-5) var(--space-6);
  border: none;
  background: none;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  cursor: pointer;
  border-bottom: 2px solid transparent;
  transition: color var(--duration-base), border-color var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

.model-tab.active {
  color: var(--accent-color, #0066cc);
  border-bottom-color: var(--accent-color, #0066cc);
}

.model-tab-content {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}

/* The row owns the gutter and the divider; the field itself is the shared
   SearchInput pill (same affordance as the session/TOC/file search boxes). */
.model-search-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) var(--space-5);
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  flex-shrink: 0;
}

.model-search-row :deep(.search-pill) {
  flex: 1;
  min-width: 0;
}

/* Header action cluster. `margin-left: auto` pushes it to the right edge, which
   is the shared header language for icon actions (see MessageClustersDrawer).
   The header reserves room for the close button on wide screens, so this never
   collides with it. */
.bs-header-actions {
  margin-left: auto;
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.model-list {
  flex: 1;
  overflow-y: auto;
  padding: 0;
}

.model-item-wrapper {
  /* No extra styling — items are flush */
}

/* Provider heading, shown only when one list spans several providers. It
   sticks to the top of the scrolling list so the group name stays visible
   while its rows scroll under it. */
.model-group-head {
  display: flex;
  align-items: center;
  gap: calc(7 * var(--dp));
  padding: calc(12 * var(--dp)) calc(14 * var(--dp)) calc(6 * var(--dp));
  position: sticky;
  top: 0;
  z-index: 1;
  background: var(--bg-primary, #fff);
}

.model-group-name {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: var(--text-muted, #999);
  letter-spacing: 0.02em;
  white-space: nowrap;
}

.model-group-line {
  flex: 1;
  height: 1px;
  background: var(--border-color, #e5e5e5);
}

.model-divider {
  height: 1px;
  background: var(--border-color, #e5e5e5);
}

.model-item,
.thinking-item {
  display: flex;
  align-items: center;
  gap: var(--space-4);
  width: 100%;
  padding: var(--space-5) calc(14 * var(--dp));
  border: none;
  background: none;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  cursor: pointer;
  text-align: left;
  transition: background var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

@media (hover: hover) {
  .model-item:hover,
  .thinking-item:hover {
    background: var(--bg-tertiary, #f0f0f0);
  }
}

.model-item.nav-active,
.thinking-item.nav-active {
  background: var(--bg-tertiary, #f0f0f0);
  border-radius: 0;
}

.model-item.current,
.thinking-item.current {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 6%, transparent);
}

.model-item-indicator {
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  flex-shrink: 0;
  background: transparent;
  transition: background var(--duration-base);
}

.model-item-indicator.active {
  background: var(--accent-color, #0066cc);
}

.model-item-name {
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.model-item.current .model-item-name,
.thinking-item.current .model-item-name {
  font-weight: var(--font-weight-semibold);
}

.default-label {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex-shrink: 0;
  /* Pin the badge to the row's right edge. The model tab already ends up there
     because its ModelRow (flex: 1) absorbs the free space; the thinking / mode /
     transport tabs render a bare .model-item-name with no growth, so without
     this the badge trails the text instead. */
  margin-left: auto;
  color: var(--accent-color, #0066cc);
}

.default-text {
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  white-space: nowrap;
}

/* Fixed 22×22 slot so the default star stays aligned with the
   set-default star on non-default rows. */
.default-star {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  flex-shrink: 0;
}

.set-default-btn {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(22 * var(--dp));
  height: calc(22 * var(--dp));
  border: none;
  border-radius: var(--radius-xs);
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  flex-shrink: 0;
  /* Same right-edge pin as .default-label, so a row keeps its trailing slot in
     the same place whether or not it is the default. */
  margin-left: auto;
  opacity: var(--opacity-soft);
  transition: opacity var(--duration-base), color var(--duration-base), background var(--duration-base);
}

@media (hover: hover) {
  .model-item:hover .set-default-btn,
  .thinking-item:hover .set-default-btn {
    opacity: var(--opacity-hover);
  }

  .set-default-btn:hover {
    opacity: 1 !important;
    color: var(--accent-color, #0066cc);
    background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  }
}

.model-empty {
  padding: calc(24 * var(--dp)) calc(14 * var(--dp));
  text-align: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

/* The empty state's refresh affordance. Sized as a real target rather than a
   24dp header icon: it is the ONLY way out of an empty picker, so it must be
   comfortable to hit on a phone. */
.model-empty-refresh {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(36 * var(--dp));
  height: calc(36 * var(--dp));
  margin: 0 auto calc(8 * var(--dp));
  border: 1px solid var(--border-color, #e5e5e5);
  border-radius: var(--radius-sm, 6px);
  background: none;
  color: var(--accent-color, #0066cc);
  cursor: pointer;
  transition: background var(--duration-base);
  -webkit-tap-highlight-color: transparent;
}

.model-empty-refresh:hover {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 8%, transparent);
}

.model-empty > span {
  display: block;
}

.tab-empty-hint {
  padding: calc(32 * var(--dp)) calc(14 * var(--dp));
  text-align: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.auto-approve-section {
  flex-shrink: 0;
}

.auto-approve-toggle {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: var(--space-6);
  padding: var(--space-5) calc(14 * var(--dp));
}

/* Auto-cruise sits under auto-approve in the same block; a hairline keeps the
   two "run unattended" switches readable as a pair without a second divider. */
.auto-cruise-toggle {
  border-top: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
}

/* The usage panel body has no padding of its own (see the template comment).
   Match the other tabs' horizontal rhythm — `--space-5` is what the model
   search row and the setting rows use, so the numbers line up with them. */
.usage-tab-content {
  padding: var(--space-4) var(--space-5) var(--space-6);
  overflow-y: auto;
}

.usage-error {
  margin: var(--space-4) 0 0;
  font-size: var(--font-size-sm);
  color: var(--color-red, #dc2626);
  line-height: 1.4;
}

.auto-approve-label {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.auto-approve-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.auto-approve-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.3;
}

/* Agent-declared options (codex "Fast mode"): a titled group above its value
   rows. The title/description are the agent's own words, so they get the same
   hierarchy as the auto-approve block rather than a translated label. */
.extra-config-section + .extra-config-section {
  border-top: 1px solid color-mix(in srgb, var(--border-color) 60%, transparent);
}

.extra-config-head {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  padding: var(--space-5) calc(14 * var(--dp)) var(--space-2);
}

.extra-config-title {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-semibold);
  color: var(--text-primary);
}

.extra-config-desc {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  line-height: 1.3;
}

.toggle-switch {
  position: relative;
  display: inline-block;
  width: calc(36 * var(--dp));
  height: calc(20 * var(--dp));
  flex-shrink: 0;
}

.toggle-switch input {
  opacity: 0;
  width: 0;
  height: 0;
}

.toggle-slider {
  position: absolute;
  cursor: pointer;
  top: 0;
  left: 0;
  right: 0;
  bottom: 0;
  background-color: var(--bg-tertiary, #ccc);
  transition: var(--duration-slow);
  border-radius: calc(20 * var(--dp));
}

.toggle-slider::before {
  position: absolute;
  content: "";
  height: calc(16 * var(--dp));
  width: calc(16 * var(--dp));
  left: calc(2 * var(--dp));
  bottom: calc(2 * var(--dp));
  background-color: white;
  transition: var(--duration-slow);
  border-radius: 50%;
}

.toggle-switch input:checked + .toggle-slider {
  background-color: var(--accent-color, #0066cc);
}

.toggle-switch input:checked + .toggle-slider::before {
  transform: translateX(calc(16 * var(--dp)));
}
</style>

<style>
/* Unscoped for PopupMenu content */
.popup-set-default {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-4) calc(14 * var(--dp));
  width: 100%;
  border: none;
  background: none;
  color: var(--text-primary);
  font-size: var(--font-size-md);
  cursor: pointer;
  text-align: left;
  white-space: nowrap;
}

@media (hover: hover) {
  .popup-set-default:hover {
    background: var(--accent-color, #0066cc);
    color: #fff;
  }
}
</style>
