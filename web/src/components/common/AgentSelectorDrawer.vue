<template>
  <BottomSheet :open="open" auto @close="handleClose">
    <template #header>
      <!-- Group-creation mode reads as a group, not a single agent: the header
           glyph is the same Users mark the session list uses for group
           sessions, so the two surfaces stay one system. Workflow mode reads
           as a flow for the same reason. -->
      <Network v-if="workflowMode" :size="16" class="bs-header-icon" />
      <Users v-else-if="groupMode" :size="16" class="bs-header-icon" />
      <Bot v-else :size="16" class="bs-header-icon" />
      <span class="bs-header-title agent-header-title">{{ title }}</span>
      <!-- Single vs group vs workflow creation share this one page; the
           segmented control on the right flips between them. Shown whenever at
           least one agent is selectable: a group needs two MEMBERS, but
           instances of the SAME agent count as separate members
           (allowInstances), so a single installed agent can still form a
           two-instance group via the row's "+" stepper. Only the empty list
           hides the switch — there is nothing to build a group from (workflow
           mode always shows it, so the way back stays reachable). @click.stop is
           required — the whole .bs-header is a close target (BottomSheet's own
           click handler). -->
      <SegmentedTabs
        v-if="showModeSwitch && (workflowMode || selectableAgents.length > 0)"
        class="agent-mode-slot"
        :model-value="workflowMode ? 'workflow' : groupMode ? 'group' : 'single'"
        :options="[
          { value: 'single', label: t('session.singleChat') },
          { value: 'group', label: t('session.groupChat') },
          { value: 'workflow', label: t('session.workflowChat') },
        ]"
        @update:model-value="(v: string) => emit('switch-mode', v as 'single' | 'group' | 'workflow')"
      />
    </template>

    <!-- Workflow mode: pick an existing flow (starts a run) or start a new one.
         A run is just a session, so this sits where "pick an agent" sits. -->
    <div v-if="workflowMode" class="wf-pick">
      <!-- 搜索：和单聊那一页同一条搜索框，按流程名 / 描述过滤。 -->
      <div class="agent-search-row">
        <SearchInput
          v-model="workflowQuery"
          :placeholder="t('workflow.list.searchPlaceholder')"
        />
      </div>
      <div class="wf-pick-list">
      <button class="wf-pick-row wf-pick-create" type="button" data-action="workflow-pick-create" @click="emit('create-workflow')">
        <span class="wf-pick-icon is-create"><Plus :size="15" /></span>
        <span class="wf-pick-main">
          <span class="wf-pick-name">{{ t('workflow.list.pickCreate') }}</span>
          <span class="wf-pick-desc">{{ t('workflow.list.pickCreateDesc') }}</span>
        </span>
      </button>

      <PanelSkeleton v-if="workflowsLoading" variant="list" :rows="4" :meta="true" :label="t('common.loading')" />
      <template v-else>
        <button
          v-for="wf in filteredWorkflows"
          :key="wf.id"
          type="button"
          class="wf-pick-row"
          :data-workflow-id="wf.id"
          :disabled="workflowBusy"
          @click="handlePickWorkflow(wf.id, wf.usesInput === true)"
        >
          <span class="wf-pick-icon"><Network :size="15" /></span>
          <span class="wf-pick-main">
            <span class="wf-pick-name">{{ wf.name }}</span>
            <span class="wf-pick-desc">{{ wf.description || t('workflow.list.noDescription') }}</span>
            <span class="wf-pick-tags">
              <span class="wf-pick-tag wf-pick-tag--node">
                <Square :size="10" />
                {{ t('workflow.list.nodeCount', { n: wf.nodeCount }) }}
              </span>
              <span v-if="wf.edgeCount" class="wf-pick-tag">
                <GitBranch :size="10" />
                {{ t('workflow.list.edgeCount', { n: wf.edgeCount }) }}
              </span>
              <AvatarStack
                v-if="wf.agents.length"
                class="wf-pick-stack"
                :members="workflowStackMembers(wf)"
                size="sm"
                :max="4"
                :tooltip="workflowAgentNames(wf).join(t('common.listSeparator'))"
              />
            </span>
          </span>
        </button>
        <div v-if="workflows.length > 0 && filteredWorkflows.length === 0" class="wf-pick-empty">
          <p class="wf-pick-empty-title">{{ t('workflow.list.searchNoMatch') }}</p>
          <p class="wf-pick-empty-desc">{{ t('workflow.list.searchNoMatchDesc', { query: workflowQuery.trim() }) }}</p>
        </div>
        <div v-if="workflows.length === 0" class="wf-pick-empty">
          <p class="wf-pick-empty-title">{{ t('workflow.list.empty') }}</p>
          <p class="wf-pick-empty-desc">{{ t('workflow.list.emptyDesc') }}</p>
        </div>
      </template>
      </div>
    </div>

    <template v-else>
      <!-- Search: one box for every picker surface (new session, group members,
           fork, task executor). Matches name, specialty, backend and the source
           app's display name — the same fields a row shows. Sticky so it stays
           put while a long list scrolls underneath. -->
      <div class="agent-search-row">
        <SearchInput
          v-model="query"
          :placeholder="t('session.searchAgentPlaceholder')"
        />
      </div>
      <div class="agent-list">
      <PanelSkeleton v-if="agentsLoading" variant="list" :rows="8" :meta="false" :label="t('common.loading')" />
      <div v-else-if="selectableAgents.length === 0" class="agent-list-empty">{{ t('chat.messageList.noAgentsTitle') }}</div>
      <div v-else-if="filteredAgents.length === 0" class="agent-list-empty">{{ t('session.agentNoMatch', { query: query.trim() }) }}</div>
      <div
        v-for="(agent, idx) in filteredAgents"
        :key="agent.id"
        class="agent-option"
        :class="{ selected: isSelected(agent.id), 'agent-option-active': listNav.activeIndex.value === idx }"
        role="button"
        tabindex="0"
        @click="handleSelect(agent.id)"
        @keydown.enter="handleSelect(agent.id)"
        @keydown.space.prevent="handleSelect(agent.id)"
      >
        <span
          v-if="multiple"
          class="agent-option-check"
          :class="{ checked: isSelected(agent.id) }"
          role="checkbox"
          :aria-checked="isSelected(agent.id)"
          @click.stop="handleCheckboxToggle(agent.id)"
        >
          <Check v-if="isSelected(agent.id)" :size="14" />
        </span>
        <span class="agent-option-icon"><AgentIcon :backend="agent.backend" :name="agent.name" :avatar="agent.avatar" size="md" /></span>
        <div class="agent-option-detail">
          <span class="agent-option-name">{{ agent.name }}</span>
          <span class="agent-option-specialty">{{ agent.specialty }}</span>
          <div class="agent-option-tags">
            <span class="agent-tag backend-tag">{{ agent.backend }}</span>
            <span v-if="agent.sourceApp" class="agent-tag app-tag">{{ t('settings.items.agentFromApp', { app: sourceAppName(agent.sourceApp) }) }}</span>
            <span v-if="defaultModelName(agent.id)" class="agent-tag model-tag">{{ defaultModelName(agent.id) }}</span>
          </div>
        </div>
        <!-- Group/instance trailing controls: a full-height column whose two
             ends line up with the row's text — the instance stepper near the top
             (name/description) and the host action at the bottom (model-tag
             row). The plain star/config actions (single chat / task) keep their
             original horizontal slots. -->
        <div v-if="(groupMode || allowInstances) && isSelected(agent.id)" class="agent-row-actions">
          <!-- Instance stepper: − count + . Only the count is shown (no nickname
               preview). "+" is disabled at the group-wide instance limit.
               "−" stays enabled at one instance: that is the only way to
               deselect the row now that a row click always ADDS (it removes the
               agent from the selection). -->
          <div v-if="allowInstances" class="agent-stepper" @click.stop>
            <button
              class="agent-stepper-btn"
              type="button"
              :aria-label="countOf(agent.id) <= 1 ? t('group.removeAgent') : t('group.decreaseInstance')"
              @click.stop="decrement(agent.id)"
            >
              <Minus :size="12" />
            </button>
            <span class="agent-stepper-count">{{ countOf(agent.id) }}</span>
            <button
              class="agent-stepper-btn"
              type="button"
              :aria-label="t('group.increaseInstance')"
              :disabled="atInstanceLimit"
              @click.stop="increment(agent.id)"
            >
              <Plus :size="12" />
            </button>
          </div>
          <!-- Host control sits at the bottom, level with the model-tag row. It
               is a labelled button so it reads as an action. Only selected rows
               can be host (the host must be a member). The label states the
               ACTION ("set as host") until the row IS the host, at which point it
               shows the resulting state badge ("Host"). -->
          <button
            v-if="groupMode"
            class="agent-host-btn"
            :class="{ active: agent.id === hostId }"
            type="button"
            :aria-pressed="agent.id === hostId"
            :title="agent.id === hostId ? hostActiveLabel : hostLabel"
            @click.stop="handleSetHost(agent.id)"
          >
            <Crown :size="12" />
            <span class="agent-host-btn-label">{{ agent.id === hostId ? hostBadge : hostLabel }}</span>
          </button>
        </div>
        <span v-if="!allowInstances && showAgentActions && isDefaultAgent(agent.id)" class="agent-default-badge-pill">{{ defaultBadge }}</span>
        <button v-else-if="!allowInstances && showAgentActions" class="agent-set-default-btn" @click.stop="handleSetDefaultAgent(agent.id)" :title="setDefaultTitle">
          <Star :size="14" />
        </button>
        <button v-if="!allowInstances && showAgentActions" class="agent-config-btn" @click.stop="handleOpenAgentConfig(agent.id)" :title="configTitle">
          <Settings :size="14" />
        </button>
      </div>
      </div>
    </template>
    <!-- Confirm is a plain footer pill (the shared .fbtn language), not a
         full-width bar: .bs-footer already right-aligns its content, so the
         button hugs the trailing edge like every other drawer confirm. -->
    <template v-if="multiple" #footer>
      <!-- Leading group (count hint + mode hint) absorbs the free space via a
           SINGLE margin-right:auto; two separate auto margins would split the
           slack and strand the confirm pill mid-footer. -->
      <div class="agent-footer-lead">
        <!-- Group mode: the chosen host decides the group's mode. The chip, on
             hover / tap, explains how the current mode routes (title + one line
             + tips). Same glyph pairing as the session-list mode chip (crown for
             host, @ for the free relay) so the two surfaces read as one system. -->
        <GroupModeHint v-if="groupMode" :mode="hostId ? 'host' : 'free'" class="agent-mode-hint" />
        <!-- Instance count (group create / add members): the cap counts every
             instance across all agents, so the running total is surfaced here.
             At the limit the line turns into a warning so the disabled "+" is
             explained rather than feeling broken. -->
        <span
          v-if="allowInstances && maxInstances > 0"
          class="agent-count-hint"
          :class="{ 'at-limit': atInstanceLimit }"
        >
          <AlertTriangle v-if="atInstanceLimit" :size="12" />
          {{ atInstanceLimit
            ? t('group.memberLimitReached')
            : t('group.memberCountHint', { count: totalInstances, max: maxInstances }) }}
        </span>
        <!-- Host mode allows a one-member group (the host alone), which the
             backend accepts but the user almost never wants: a "group" with one
             participant routes exactly like a single chat. Confirm stays enabled
             (that is the backend contract), so the consequence is stated here
             instead of silently producing it. The member must BE the host:
             with one non-host member the group is not creatable at all, and a
             warning about its shape would be noise. -->
        <span
          v-if="soloHostGroup"
          class="agent-solo-hint"
        >{{ t('group.soloHostGroupHint') }}</span>
      </div>
      <button class="fbtn fbtn--lg fbtn-primary agent-multi-confirm" :disabled="confirmDisabled" @click="handleConfirmMulti">{{ confirmLabel }}</button>
    </template>
  </BottomSheet>
</template>

<script setup lang="ts">
import { ref, watch, inject, computed } from 'vue'
import { Bot, Star, Settings, Check, Crown, Users, Plus, Minus, AlertTriangle, Network, Square, GitBranch } from 'lucide-vue-next'
import { useI18n } from 'vue-i18n'
import BottomSheet from '@/components/common/BottomSheet.vue'
import AgentIcon from '@/components/common/AgentIcon.vue'
import AvatarStack, { type StackMember } from '@/components/common/AvatarStack.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import GroupModeHint from '@/components/common/GroupModeHint.vue'
import SegmentedTabs from '@/components/common/SegmentedTabs.vue'
import { listWorkflows, type WorkflowSummary } from '@/components/workflow/api'
import { useListNav } from '@/composables/useListNav'
import { useListKeys } from '@/composables/useListKeys'
import { useAgents } from '@/composables/useAgents'
import { useHostApps } from '@/composables/useHostApps'
import { setPendingSettingsCategory } from '@/composables/useSettingsNavigation'
import SearchInput from '@/components/common/SearchInput.vue'
// The confirm button uses the shared .fbtn language; import it directly rather
// than relying on BottomSheet happening to load it (design-guide rule).
import '@/assets/modal-footer-btn.css'

const { t } = useI18n()

const props = withDefaults(defineProps<{
  open: boolean
  modelValue?: string | string[]
  multiple?: boolean
  title?: string
  defaultBadge?: string
  setDefaultTitle?: string
  configTitle?: string
  confirmLabel?: string
  /** Show the per-row default badge / set-default star and the settings button.
   *  False for the group "add members" picker, where those actions are noise. */
  showAgentActions?: boolean
  /** Group-creation mode: each SELECTED row grows a "host" radio dot so the
   *  user picks the host inline, in the same list as the members. */
  groupMode?: boolean
  /** Workflow mode: the body lists flows instead of agents. Picking one starts
   *  a run (a run IS a session), "new flow" hands back to the workflow tab. */
  workflowMode?: boolean
  /** A run is starting: disable the flow rows so a double click cannot start two. */
  workflowBusy?: boolean
  /** The currently chosen host agent id (groupMode only). */
  hostId?: string
  /** Tooltip/label for the host button when the row is NOT the host. */
  hostLabel?: string
  /** Tooltip/label for the host button when the row IS the host (clicking
   *  again clears the host). */
  hostActiveLabel?: string
  /** Short label shown on the host button (groupMode only). */
  hostBadge?: string
  /** Allow the same agent to be selected multiple times (group creation / add
   *  members). A selected row then shows a − count + stepper instead of a plain
   *  toggle; the confirm payload repeats the agent id once per instance. */
  allowInstances?: boolean
  /** Max TOTAL instances across all agents (group member cap). 0 = unlimited.
   *  At the limit the "+" buttons disable and the footer warns. Only meaningful
   *  with allowInstances. */
  maxInstances?: number
  /** Instances ALREADY in the group (add-members flow). The cap is group-wide,
   *  so the picker must count these against maxInstances even though they are
   *  not in the selection buffer. 0 for group creation. */
  usedInstances?: number
  /** Show the single/group segmented switch in the header (create page only).
   *  Hidden only when no agent is selectable; one agent is enough because
   *  repeat instances of the same agent are valid distinct members. */
  showModeSwitch?: boolean
}>(), {
  modelValue: '',
  multiple: false,
  title: 'Select Agent',
  defaultBadge: 'Default',
  setDefaultTitle: 'Set as default',
  configTitle: 'Agent settings',
  confirmLabel: 'OK',
  showAgentActions: true,
  groupMode: false,
  workflowMode: false,
  workflowBusy: false,
  hostId: '',
  hostLabel: 'Host',
  hostActiveLabel: 'Host',
  hostBadge: 'Host',
  allowInstances: false,
  maxInstances: 0,
  usedInstances: 0,
  showModeSwitch: false,
})

const emit = defineEmits<{
  (e: 'update:open', value: boolean): void
  (e: 'update:modelValue', agentId: string | string[]): void
  (e: 'update:hostId', agentId: string): void
  (e: 'select', agentId: string | string[]): void
  /** User flipped the single/group/workflow segmented switch (create page only). */
  (e: 'switch-mode', mode: 'single' | 'group' | 'workflow'): void
  /** A flow was picked: the host starts a run and opens its session.
   *  `usesInput` tells the host whether to ask for the run input first. */
  (e: 'pick-workflow', workflowId: string, usesInput: boolean): void
  /** "New flow" was picked: the host opens the workflow tab's template picker. */
  (e: 'create-workflow'): void
}>()

const { selectableAgents, loadAgents, isDefaultAgent, getAgentDefaultModelName, setDefaultAgent, getAgent, getAgentBackend, getAgentName } = useAgents()
const hostApps = useHostApps()

/** Display name of the app that provides an agent; falls back to its id. */
function sourceAppName(id: string): string {
  return hostApps.apps.value.find(a => a.id === id)?.name || id
}

// Guard against accidental clicks right after opening the agent selector
let openTime = 0
const agentsLoading = ref(false)

// Workflow mode: flows shown instead of agents. Loaded lazily (only when the
// mode is actually shown) so opening the agent picker never waits on it.
const workflows = ref<WorkflowSummary[]>([])
const workflowsLoading = ref(false)
/** 流程列表的搜索关键词（按名字 / 描述过滤，和单聊那一页同一套）。 */
const workflowQuery = ref('')

const filteredWorkflows = computed(() => {
  const q = workflowQuery.value.trim().toLowerCase()
  if (!q) return workflows.value
  return workflows.value.filter(wf =>
    (wf.name || '').toLowerCase().includes(q)
    || (wf.description || '').toLowerCase().includes(q),
  )
})

/** 流程用到的智能体 → 头像堆叠的成员（和流程列表卡片同一套）。 */
const workflowAgentNames = (wf: WorkflowSummary): string[] =>
  wf.agents.map(id => (getAgent(id) ? getAgentName(id) : id))

const workflowStackMembers = (wf: WorkflowSummary): StackMember[] =>
  wf.agents.map(id => ({
    id,
    agentId: id,
    name: getAgent(id) ? getAgentName(id) : id,
    backend: getAgentBackend(id),
  }))

async function loadWorkflowsForPicker() {
  workflowsLoading.value = true
  try {
    workflows.value = await listWorkflows()
  } catch {
    // 列表拉不到时给出空态（下面有「新建流程」入口），不挡创建会话。
    workflows.value = []
  } finally {
    workflowsLoading.value = false
  }
}

function handlePickWorkflow(workflowId: string, usesInput: boolean) {
  if (Date.now() - openTime < 400) return
  // 关抽屉由调用方决定：起运行失败（流程还没配完）时要留在原地让人换一条。
  emit('pick-workflow', workflowId, usesInput)
}

/** Search text for the picker. Filters what is rendered AND what ↑/↓ walks. */
const query = ref('')
const filteredAgents = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return selectableAgents.value
  return selectableAgents.value.filter(a =>
    (a.name || '').toLowerCase().includes(q)
    || (a.specialty || '').toLowerCase().includes(q)
    || (a.backend || '').toLowerCase().includes(q)
    || (a.sourceApp ? sourceAppName(a.sourceApp).toLowerCase().includes(q) : false),
  )
})

// selectedIds is the live multi-select buffer. In single mode it mirrors the
// string modelValue; in multiple mode it is the working array until confirm.
const selectedIds = ref<string[]>([])

function isSelected(agentId: string): boolean {
  if (props.multiple) return selectedIds.value.includes(agentId)
  return agentId === props.modelValue
}

/** countOf reports how many instances of the agent are currently selected. */
function countOf(agentId: string): number {
  return selectedIds.value.filter(id => id === agentId).length
}

/** totalInstances is the instance count across ALL agents — the group member
 *  cap counts every instance, not unique agents. Includes instances already in
 *  the group (usedInstances, add-members flow) plus the current selection. */
const totalInstances = computed(() => props.usedInstances + selectedIds.value.length)

/** atInstanceLimit is true when the group-wide instance cap is reached, so no
 *  further "+" is allowed. maxInstances <= 0 means unlimited. */
const atInstanceLimit = computed(() => props.maxInstances > 0 && totalInstances.value >= props.maxInstances)

/** increment adds one more instance of the agent (used by the stepper's +). */
function increment(agentId: string) {
  if (Date.now() - openTime < 400) return
  if (atInstanceLimit.value) return
  selectedIds.value.push(agentId)
}

/** decrement removes one instance; dropping to 0 deselects the row. Removing
 *  the last instance also clears the host if the host was this agent (the host
 *  must remain a member). */
function decrement(agentId: string) {
  if (Date.now() - openTime < 400) return
  const i = selectedIds.value.lastIndexOf(agentId)
  if (i < 0) return
  selectedIds.value.splice(i, 1)
  if (props.groupMode && props.hostId === agentId && countOf(agentId) === 0) {
    emit('update:hostId', '')
  }
}

function handleClose() {
  emit('update:open', false)
}

/** Checkbox click. In instance mode a selected row can hold several instances,
 *  and a row click always ADDS — so the checkbox is the affordance that CANCELS
 *  the agent outright. Clicking an unchecked box adds one instance. */
function handleCheckboxToggle(agentId: string) {
  if (Date.now() - openTime < 400) return
  if (!props.multiple) return
  if (props.allowInstances) {
    if (countOf(agentId) > 0) {
      selectedIds.value = selectedIds.value.filter(id => id !== agentId)
      if (props.groupMode && props.hostId === agentId) emit('update:hostId', '')
    } else if (!atInstanceLimit.value) {
      selectedIds.value.push(agentId)
    }
    return
  }
  handleSelect(agentId)
}

function handleSelect(agentId: string) {
  // Ignore clicks within 400ms of opening — prevents accidental selection
  // from touch events that propagate to the newly rendered dialog
  if (Date.now() - openTime < 400) return
  if (props.multiple) {
    // Toggle; do not close.
    if (props.allowInstances) {
      // Instance mode: a row click always ADDS one instance (same action as
      // the row's "+"), including on an already-selected row.
      //
      // It used to clear every instance of the agent instead, which read as
      // "click twice = cancel everything": with a single installed agent, the
      // only way to build a two-member group is two clicks on the same row, so
      // the second click silently undid the first with no feedback. Removal
      // belongs to the row's "−" (which deselects at 1), mirroring how the
      // count is adjusted.
      if (atInstanceLimit.value) return
      selectedIds.value.push(agentId)
      return
    }
    const i = selectedIds.value.indexOf(agentId)
    if (i >= 0) {
      selectedIds.value.splice(i, 1)
      // Deselecting the host clears it (the host must be a member). No
      // re-seeding: leaving no host is a valid choice — it means a FREE group
      // (design §13.1), created from the confirm button.
      if (props.groupMode && props.hostId === agentId) emit('update:hostId', '')
    } else {
      selectedIds.value.push(agentId)
    }
    return
  }
  emit('update:modelValue', agentId)
  emit('select', agentId)
  handleClose()
}

// The host button only appears in group mode on SELECTED rows; clicking it
// sets the single host without toggling the row's selection. Clicking the
// ALREADY-active host clears it (toggle off) — leaving no host is a valid
// choice (a FREE group, design §13.1).
function handleSetHost(agentId: string) {
  if (Date.now() - openTime < 400) return
  emit('update:hostId', props.hostId === agentId ? '' : agentId)
}

// Confirm is blocked until there is a valid group. Host mode (a host chosen)
// needs the host among the members; free mode (no host) needs at least two
// members (design §13.1). Non-group multi-select has no such constraint.
const confirmDisabled = computed(() => {
  if (!props.groupMode) return false
  if (props.hostId) return !selectedIds.value.includes(props.hostId)
  return selectedIds.value.length < 2
})

/**
 * True for the one group shape that is creatable but pointless: host mode with
 * the host as its ONLY member.
 *
 * The backend allows it (only free mode requires two members), so confirm stays
 * enabled — blocking it here would disagree with the contract. The footer
 * states the consequence instead.
 */
const soloHostGroup = computed(() =>
  props.groupMode && !!props.hostId && selectedIds.value.length === 1 && selectedIds.value[0] === props.hostId,
)

function handleConfirmMulti() {
  const ids = [...selectedIds.value]
  emit('update:modelValue', ids)
  emit('select', ids)
  handleClose()
}


async function handleSetDefaultAgent(agentId: string) {
  await setDefaultAgent(agentId)
}

// Deep-link into the settings tab at this agent's detail page. Mirrors the
// AppHeader "more appearance options" pattern: a module-level pending settings
// category is set first, then the settings tab is switched to; SettingsPage
// consumes the request whether it was already mounted or is mounted lazily.
// The agent selector is closed so it does not linger over the settings page.
const switchTab = inject<(tab: string) => void>('switchTab', () => {})
function handleOpenAgentConfig(agentId: string) {
  if (!agentId) return
  handleClose()
  setPendingSettingsCategory(`agents:${agentId}`)
  switchTab('settings')
}

function defaultModelName(agentId: string): string {
  return getAgentDefaultModelName(agentId) || ''
}

// ── Keyboard ↑/↓ + Enter navigation over the agent list ──
const listNav = useListNav({
  getCount: () => filteredAgents.value.length,
  onConfirm: (idx) => handleSelect(filteredAgents.value[idx].id),
  scrollSelector: '.agent-list .agent-option',
})
// Document-level keys so navigation works regardless of where focus is inside the drawer
useListKeys({ isOpen: () => props.open, nav: listNav })


watch(selectableAgents, () => listNav.reset())
watch(query, () => listNav.reset())

// Single ↔ group switch on the shared create page: the member buffer and the
// keyboard highlight belong to the OLD mode, so both are cleared. Re-arm the
// touch guard too, otherwise the first tap right after switching is swallowed
// by the same 400ms window that protects the initial open.
watch(() => props.groupMode, () => {
  selectedIds.value = []
  listNav.reset()
  openTime = Date.now()
})

// Entering workflow mode: reload the flow list (it may have changed since the
// drawer was last opened) and re-arm the touch guard.
watch(() => props.workflowMode, (on) => {
  listNav.reset()
  openTime = Date.now()
  if (on) {
    workflowQuery.value = ''
    void loadWorkflowsForPicker()
  }
})

// Auto-reset touch guard and preload agents when drawer opens
watch(() => props.open, async (val) => {
  if (val) {
    openTime = Date.now()
    // A fresh open starts from the full list: a leftover query from the last
    // pick would silently hide rows (and could make the picker look empty).
    query.value = ''
    // Seed the multi-select buffer from the incoming modelValue.
    if (props.multiple) {
      selectedIds.value = Array.isArray(props.modelValue) ? [...props.modelValue] : []
    }
    if (!hostApps.loaded.value) void hostApps.reload()
    agentsLoading.value = true
    try {
      await loadAgents()
    } finally {
      agentsLoading.value = false
    }
    if (props.workflowMode) void loadWorkflowsForPicker()
  }
}, { immediate: true })
</script>

<style scoped>
.agent-search-row {
  /* Same gutter as a row (.agent-option has 8dp horizontal padding) so the
     pill lines up with the text column below it. */
  padding: var(--space-4) var(--space-4);
  flex-shrink: 0;
}

.agent-list {
  display: flex;
  flex-direction: column;
  gap: 0;
  padding: 0;
  overflow-y: auto;
}

.agent-list-empty {
  min-height: 30vh;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted, #999);
  font-size: var(--font-size-md);
}

.agent-option {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: none;
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  border-radius: 0;
  background: none;
  cursor: pointer;
  transition: background var(--duration-base);
  text-align: left;
}

.agent-option:last-child {
  border-bottom: none;
}

@media (hover: hover) {
  .agent-option:hover {
    background: var(--bg-secondary, #f8f9fa);
  }

  .agent-option:hover .agent-option-name {
    color: var(--accent-color, #0066cc);
  }

  .agent-option:hover .agent-option-specialty {
    color: var(--text-secondary, #666);
  }

  .agent-option:hover .agent-tag {
    opacity: 1;
  }
}

.agent-option-active {
  background: var(--bg-secondary, #f8f9fa);
  border-radius: 0;
}

.agent-option:active {
  background: var(--bg-hover, rgba(0,0,0,0.06));
}

.agent-option.selected {
  background: color-mix(in srgb, var(--accent-color) 10%, transparent);
}


.agent-option-icon {
  flex-shrink: 0;
}

.agent-option-detail {
  flex: 1;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
}

.agent-option-name {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  font-weight: var(--font-weight-medium);
}

.agent-set-default-btn {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text-secondary, #666);
  cursor: pointer;
  opacity: var(--opacity-disabled);
  transition: opacity var(--duration-base), background var(--duration-base);
}

.agent-default-badge-pill {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  color: #fff;
  background: var(--accent-color, #0066cc);
  padding: 1px calc(5 * var(--dp));
  border-radius: var(--radius-xs);
  white-space: nowrap;
}

.agent-config-btn {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(28 * var(--dp));
  height: calc(28 * var(--dp));
  border: none;
  border-radius: var(--radius-sm);
  background: none;
  color: var(--text-secondary, #666);
  cursor: pointer;
  opacity: var(--opacity-disabled);
  transition: opacity var(--duration-base), background var(--duration-base);
}

@media (hover: hover) {
  .agent-config-btn:hover {
    opacity: 1;
    background: var(--bg-hover);
  }
}

@media (hover: hover) {
  .agent-set-default-btn:hover {
    opacity: 1;
    background: var(--bg-hover);
  }

  .agent-option:hover .agent-set-default-btn {
    opacity: var(--opacity-soft);
  }
}

.agent-option-specialty {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.agent-option-tags {
  display: flex;
  gap: var(--space-2);
  margin-top: var(--space-1);
}

.agent-tag {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: 0;
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
}

.backend-tag {
  background: rgba(0, 102, 204, 0.1);
  color: var(--accent-color, #0066cc);
  text-transform: lowercase;
}

.app-tag {
  background: rgba(127, 127, 127, 0.12);
  color: var(--text-secondary, #666);
  max-width: calc(150 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.model-tag {
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted, #999);
  max-width: calc(120 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* Multi-select checkbox and confirm button */
.agent-option-check {
  flex-shrink: 0;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  border: 1px solid var(--border-color, #ccc);
  border-radius: var(--radius-sm, 4px);
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--accent-color, #0066cc);
  cursor: pointer;
}

.agent-option-check.checked {
  border-color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
}

/* Instance-mode trailing actions: a full-height column whose two ends line up
   with the row's text — the instance stepper near the top (name/description
   line) and the host action at the bottom (model-tag line). `align-self:
   stretch` + `justify-content: space-between` let the row's own height drive the
   placement, so the two controls read as belonging to different text lines
   instead of one glued block. */
.agent-row-actions {
  flex-shrink: 0;
  align-self: stretch;
  display: flex;
  flex-direction: column;
  align-items: flex-end;
  justify-content: space-between;
}

/* Instance stepper: − count + for a selected row when the same agent may be
   added several times. Compact pill matching the host button's language. */
.agent-stepper {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-1);
  padding: calc(2 * var(--dp)) var(--space-1);
  border: 1px solid var(--border-color, #ccc);
  border-radius: var(--radius-full);
  background: none;
}

.agent-stepper-btn {
  display: flex;
  align-items: center;
  justify-content: center;
  width: calc(20 * var(--dp));
  height: calc(20 * var(--dp));
  border: none;
  border-radius: var(--radius-full);
  background: none;
  color: var(--text-secondary, #666);
  cursor: pointer;
  transition: background var(--duration-base), color var(--duration-base);
}

.agent-stepper-btn:disabled {
  opacity: var(--opacity-disabled, 0.4);
  cursor: default;
}

@media (hover: hover) {
  .agent-stepper-btn:not(:disabled):hover {
    background: var(--bg-hover, rgba(0,0,0,0.06));
    color: var(--accent-color, #0066cc);
  }
}

.agent-stepper-count {
  min-width: calc(14 * var(--dp));
  text-align: center;
  font-size: var(--font-size-xs);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary, #1a1a1a);
  font-variant-numeric: tabular-nums;
}

/* Group mode: the host control sits where the default star normally is, but is
   a labelled button so it reads as an action rather than a decorative dot.
   Only one may be active; clicking it never toggles the row's selection. */
.agent-host-btn {
  flex-shrink: 0;
  display: flex;
  align-items: center;
  gap: var(--space-1);
  padding: calc(3 * var(--dp)) var(--space-2);
  border: 1px solid var(--border-color, #ccc);
  border-radius: var(--radius-full);
  background: none;
  color: var(--text-secondary, #666);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-medium);
  line-height: 1;
  cursor: pointer;
  white-space: nowrap;
  transition: color var(--duration-base), border-color var(--duration-base), background var(--duration-base);
}

.agent-host-btn.active {
  border-color: var(--accent-color, #0066cc);
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  color: var(--accent-color, #0066cc);
}

.agent-host-btn-label {
  line-height: 1;
}

/* Header title: the base .bs-header-title is flex-shrink:0 + nowrap, which
   overflows the narrow drawer header once the segmented switch is added. Let it
   absorb the slack and ellipsize instead of pushing the switch off-screen. */
.agent-header-title {
  flex: 1 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
}

/* Single/group segmented switch (create page). Same connected-tab language as
   SessionScopeSwitch, compacted for the header line. */
/* Layout only — the control itself is SegmentedTabs. Placed on the component
   root (Vue forwards the class), so the switch keeps the trailing edge of the
   header without the shared component knowing about this header. */
.agent-mode-slot {
  flex-shrink: 0;
  margin-left: auto;
}

/* Footer leading group: one auto margin absorbs the slack so the confirm pill
   keeps the trailing edge; the children lay out inline with a small gap. */
.agent-footer-lead {
  margin-right: auto;
  display: inline-flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
}

/* Footer instance count / limit warning. The warning state uses the danger hue
   with an icon. */
.agent-count-hint {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  font-variant-numeric: tabular-nums;
  white-space: nowrap;
}

.agent-count-hint.at-limit {
  color: var(--color-red, #dc2626);
  font-weight: var(--font-weight-medium);
}

/* One-member host group: an advisory, not an error — the group IS creatable
   (the backend allows it), so this is muted rather than red. */
.agent-solo-hint {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  min-width: 0;
}

/* Confirm button: shape/colour come from the shared .fbtn / .fbtn-primary
   language (modal-footer-btn.css). Nothing to declare here — a scoped override
   would out-specify the shared rules and silently re-diverge. */

/* ── Workflow mode: flows instead of agents ── */
/* 搜索框固定在上面，下面这块列表自己滚（和单聊页 .agent-list 一样）。 */
.wf-pick {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
  overflow: hidden;
}

.wf-pick-list {
  display: flex;
  flex-direction: column;
  flex: 1 1 auto;
  min-height: 0;
  overflow-y: auto;
}

/* 行样式照抄单聊的 .agent-option：同样的内边距、分隔线、悬停与激活底色，
   这样在同一张抽屉里切「单聊 / 群聊 / 工作流」看起来是一套。 */
.wf-pick-row {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  padding: var(--space-3) var(--space-4);
  border: none;
  border-bottom: 1px solid var(--border-color, #e5e5e5);
  border-radius: 0;
  background: none;
  cursor: pointer;
  transition: background var(--duration-base);
  text-align: left;
}

.wf-pick-row:last-of-type {
  border-bottom: none;
}

.wf-pick-row:disabled {
  cursor: default;
  opacity: var(--opacity-disabled, 0.5);
}

@media (hover: hover) {
  .wf-pick-row:not(:disabled):hover {
    background: var(--bg-secondary, #f8f9fa);
  }

  .wf-pick-row:not(:disabled):hover .wf-pick-name {
    color: var(--accent-color, #0066cc);
  }

  .wf-pick-row:not(:disabled):hover .wf-pick-tag {
    opacity: 1;
  }
}

.wf-pick-row:not(:disabled):active {
  background: var(--bg-hover, rgba(0,0,0,0.06));
}

/* 图标底是 32dp 的圆角块（单聊那枚 AgentIcon 是 18dp），所以行高跟着对齐。 */
.wf-pick-icon {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(32 * var(--dp));
  height: calc(32 * var(--dp));
  border-radius: calc(8 * var(--dp));
  background: color-mix(in srgb, var(--accent-color) 14%, transparent);
  color: var(--accent-color);
}

.wf-pick-icon.is-create {
  background: var(--bg-secondary, #f8f9fa);
  color: var(--text-secondary, #666);
  border: 1px dashed var(--border-color, #e5e5e5);
}

.wf-pick-main {
  flex: 1;
  min-width: 0;
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
}

/* 名字 13dp 中粗，和单聊行的 .agent-option-name 同一档。 */
.wf-pick-name {
  font-size: var(--font-size-md);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 描述 11dp 灰字，同 .agent-option-specialty。 */
.wf-pick-desc {
  font-size: var(--font-size-xs);
  color: var(--text-secondary, #666);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

/* 元信息标签：节点数用主题色浅底（同 .backend-tag），连线用中性灰底（同 .app-tag）。 */
.wf-pick-tags {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  margin-top: var(--space-1);
  min-width: 0;
}

.wf-pick-tag {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-medium);
  line-height: 1.6;
  padding: 1px var(--space-2);
  background: rgba(127, 127, 127, 0.12);
  color: var(--text-secondary, #666);
  white-space: nowrap;
}

.wf-pick-tag--node {
  background: color-mix(in srgb, var(--accent-color) 12%, transparent);
  color: var(--accent-color, #0066cc);
}

/* 头像堆叠贴着标签行末尾，颜色环用抽屉底色。 */
.wf-pick-stack {
  --avatar-ring: var(--bg-primary);
  flex-shrink: 0;
}

.wf-pick-empty {
  padding: var(--space-4);
  text-align: center;
}

.wf-pick-empty-title {
  margin: 0 0 var(--space-1);
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.wf-pick-empty-desc {
  margin: 0;
  font-size: var(--font-size-xs);
  line-height: 1.5;
  color: var(--text-muted, #999);
}
</style>
