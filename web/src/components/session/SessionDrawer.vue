<template>
  <!-- Single root wrapper. Every child here is an overlay that Teleports to
       <body> (BottomSheet, AgentSelectorDrawer), so this
       wrapper is empty in the DOM and `display: contents` keeps it
       layout-transparent. Without it the template is a FRAGMENT, and a fragment
       root cannot receive fallthrough attributes: a host binding `v-show` (which
       compiles to a `style` fallthrough) gets "Extraneous non-props attributes
       (style)" and the attribute is silently dropped, so the drawer would never
       hide. No host does that today (they all use the :open prop), but the trap
       is one attribute away — SessionSidebar hit exactly this when a sibling
       drawer was added beside its root div. -->
  <div class="session-drawer-roots">
    <!-- panel-class is a stable hook: the e2e helpers locate this drawer by
         `.bs-panel.session-drawer-sheet`. -->
    <BottomSheet
      ref="bottomSheetRef"
      :open="open"
      auto
      panel-class="session-drawer-sheet"
      :title="t('session.title')"
      @close="$emit('close')"
    >
      <template #header>
        <SessionListHeader
          @open-search="$emit('open-session-search')"
          @create="handleCreateClick"
        >
          <!-- Pin sits in the trailing slot so it is the right-most control in
               the header, after create/search. -->
          <template #actions-end>
            <button v-if="isWideScreen" data-action="pin" @click.stop="$emit('pin')" :title="t('session.pinToSidebar')">
              <PanelRight :size="16" />
            </button>
          </template>
        </SessionListHeader>
      </template>

      <SessionList
        ref="listRef"
        :current-session-id="currentSessionId"
        :running-session-ids="runningSessionIds"
        :is-active="open"
        :global-scope="globalScope"
        @select="handleSelect"
        @archive="handleArchive"
        @destroy="$emit('destroy', $event)"
      />
      <template #footer>
        <div class="session-scope-footer">
          <SessionListFooter :model-value="globalScope ? 'global' : 'project'" @update:model-value="setScope" />
        </div>
      </template>
    </BottomSheet>

    <!-- Agent selector drawer — the shared create page. The single/group
         segmented switch lives in its header; flipping it toggles creatingGroup,
         which turns the picker into multi-select with an inline "host" button so
         members and host are chosen in one pass (design #25/#33). -->
    <AgentSelectorDrawer
      ref="agentSelectorRef"
      :open="agentSelectorDrawer.effectiveOpen.value"
      :multiple="creatingGroup"
      :group-mode="creatingGroup"
      :workflow-mode="creatingWorkflow"
      :workflow-busy="startingWorkflow"
      :allow-instances="creatingGroup"
      :max-instances="creatingGroup ? store.state.groupMaxMembers : 0"
      :show-mode-switch="true"
      :host-id="groupHostId"
      :host-label="t('group.hostLabel')"
      :host-active-label="t('group.hostActiveLabel')"
      :host-badge="t('group.host')"
      :confirm-label="t('group.createGroup')"
      :title="pickerTitle"
      :show-agent-actions="!creatingGroup"
      :default-badge="t('chat.sessionSetting.defaultBadge')"
      :set-default-title="t('session.setAsDefaultAgent')"
      :config-title="t('session.configAgent')"
      @update:open="handleAgentSelectorOpen"
      @switch-mode="handleSwitchMode"
      @update:host-id="v => groupHostId = v"
      @select="handleAgentPicked"
      @pick-workflow="handleWorkflowPicked"
      @create-workflow="handleCreateWorkflow"
    />
  </div>
</template>

<script setup>
import { ref, watch, computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { PanelRight } from 'lucide-vue-next'
import BottomSheet from '@/components/common/BottomSheet.vue'
import SessionList from '@/components/session/SessionList.vue'
import SessionListHeader from '@/components/session/SessionListHeader.vue'
import SessionListFooter from '@/components/session/SessionListFooter.vue'
import AgentSelectorDrawer from '@/components/common/AgentSelectorDrawer.vue'
import { useAgents } from '@/composables/useAgents'
import { useSessionIdentity } from '@/composables/useSessionIdentity'
import { useToast } from '@/composables/useToast'
import { startRun as startWorkflowRun } from '@/components/workflow/api'
import { askWorkflowRunInput } from '@/components/workflow/startRunDialog'
import { useTabDrawer } from '@/composables/useTabDrawer'
import { useWideScreenLayout } from '@/composables/useWideScreenLayout'
import { store } from '@/stores/app.ts'
import { localConfig, setLocalConfig } from '@/composables/useSettingsConfig'

const { t } = useI18n()
const props = defineProps({
  open: Boolean,
  currentSessionId: String,
  runningSessionIds: { type: Set, default: () => new Set() },
  currentAgentId: String,
})

const emit = defineEmits([
  'close', 'select', 'create', 'create-group', 'archive', 'destroy', 'open-session-search', 'pin',
  /** 想新建流程：宿主打开「工作流」页签的模板选择。 */
  'create-workflow',
])

const { isWideScreen } = useWideScreenLayout()
const globalScope = computed(() => localConfig.sessionGlobalScope === 'global')
function setScope(scope) {
  setLocalConfig('sessionGlobalScope', scope === 'global' ? 'global' : 'project')
}

const bottomSheetRef = ref(null)
const agentSelectorRef = ref(null)
const listRef = ref(null)
const { loadAgents } = useAgents()
const sessionIdentity = useSessionIdentity()
const toast = useToast()
const agentSelectorDrawer = useTabDrawer('chat', { autoRestore: false })

defineExpose({ openAgentSelector, addSessionLocally })

async function openAgentSelector() {
  await loadAgents()
  // Always open the selector, even with a single agent — a direct create
  // is a one-tap action easily mis-tapped on mobile, creating an empty
  // session. Requiring an explicit selection prevents accidental creation.
  // 始终打开选择器（哪怕只有一个专家）——直接创建是一键动作，
  // 移动端容易误触生成空会话；强制选择可避免误建。
  // Start on the single-chat tab (defensive: a stale group flag must not leak
  // into this open).
  creatingGroup.value = false
  creatingWorkflow.value = false
  groupHostId.value = ''
  agentSelectorDrawer.open()
}

async function handleCreateClick() {
  await loadAgents()
  creatingGroup.value = false
  creatingWorkflow.value = false
  groupHostId.value = ''
  agentSelectorDrawer.open()
}

function createSession(agentId) {
  agentSelectorDrawer.close()
  emit('create', agentId)
  bottomSheetRef.value?.close()
}

// creatingGroup distinguishes the "create a group" flow (multi-select members +
// inline host dot) from the ordinary "pick an agent for a new session" flow,
// since both reuse the same AgentSelectorDrawer. It is driven by the picker's
// own single/group segmented switch.
const creatingGroup = ref(false)
// The host agent id chosen inline via the row dot (group mode only).
const groupHostId = ref('')
// 工作流模式：抽屉里列流程而不是智能体。与 creatingGroup 互斥（同一个分段开关）。
const creatingWorkflow = ref(false)
// 起运行的那几百毫秒里禁掉列表，避免连点起两次。
const startingWorkflow = ref(false)

const pickerTitle = computed(() => {
  if (creatingWorkflow.value) return t('workflow.list.pickTitle')
  return creatingGroup.value ? t('group.selectMembers') : t('session.selectAgent')
})

// The user flipped the segmented switch inside the picker. Leaving group mode
// must also drop the host (a host only exists for a group), and entering it
// starts fresh. The picker clears its own member buffer on the mode change.
function handleSwitchMode(mode) {
  creatingGroup.value = mode === 'group'
  creatingWorkflow.value = mode === 'workflow'
  groupHostId.value = ''
}

/**
 * 选中一条流程：流程里有节点用到 {{input}} 时先弹窗填本次输入（留空 = 不填），
 * 填好带进创建请求直接开跑；没用到 input 的不弹窗直接开始。
 *
 * 运行本身就是一条普通会话，所以和新建单聊一样只是切会话；失败（比如流程
 * 里还有没选智能体的节点）时抽屉留着不动，用 toast 说清原因，用户能换一条
 * 或者去「新建流程」里补配置。
 */
async function handleWorkflowPicked(workflowId, usesInput = false) {
  if (!workflowId || startingWorkflow.value) return
  const input = await askWorkflowRunInput(usesInput === true)
  if (input === null) return
  startingWorkflow.value = true
  try {
    const { sessionId } = await startWorkflowRun(workflowId, input)
    if (!sessionId) return
    creatingWorkflow.value = false
    agentSelectorDrawer.close()
    bottomSheetRef.value?.close()
    await sessionIdentity.switchSession(sessionId)
    sessionIdentity.openChatPanel()
  } catch (e) {
    // 服务端会把「哪个节点没配好」放在 details 里；优先说那条，别只报
    // 「graph validation failed」。
    const details = e && typeof e === 'object' ? e.details : undefined
    const first = Array.isArray(details) ? details.find((d) => d && d.message)?.message : ''
    toast.show(first || (e instanceof Error ? e.message : String(e)), { type: 'error', icon: 'warning', duration: 6000 })
  } finally {
    startingWorkflow.value = false
  }
}

/** 「新建流程」：关掉抽屉，宿主打开工作流页签并直接弹模板选择。 */
function handleCreateWorkflow() {
  creatingWorkflow.value = false
  agentSelectorDrawer.close()
  bottomSheetRef.value?.close()
  emit('create-workflow')
}

// Closing the picker (cancel or confirm) must also leave group mode, otherwise
// the next single-select open would be treated as a group creation.
function handleAgentSelectorOpen(v) {
  if (v) {
    agentSelectorDrawer.open()
    return
  }
  creatingGroup.value = false
  creatingWorkflow.value = false
  groupHostId.value = ''
  agentSelectorDrawer.close()
}

function handleAgentPicked(agentId) {
  if (creatingGroup.value) {
    const memberIds = Array.isArray(agentId) ? agentId : [agentId]
    const hostId = groupHostId.value
    creatingGroup.value = false
    groupHostId.value = ''
    agentSelectorDrawer.close()
    // The host is OPTIONAL (design §13.1): with no host the group is created in
    // FREE mode, which needs at least two members. With a host, it must be one
    // of the members.
    if (memberIds.length === 0) return
    if (hostId && !memberIds.includes(hostId)) return
    if (!hostId && memberIds.length < 2) return
    emit('create-group', { hostId, memberIds })
    bottomSheetRef.value?.close()
    return
  }
  createSession(agentId)
}

function handleSelect(sessionId, backend, projectPath) {
  emit('select', sessionId, backend, projectPath)
  bottomSheetRef.value?.close()
}

function handleArchive(sessionId, backend) {
  emit('archive', sessionId, backend)
}

function addSessionLocally(session) {
  listRef.value?.addSessionLocally(session)
}

watch(() => props.open, async (val) => {
  if (val) {
    await Promise.all([loadAgents(), listRef.value?.loadSessions()])
  }
})
watch(() => store.state.sessionCount, async () => {
  if (props.open) listRef.value?.loadSessions()
})
</script>

<style scoped>
.session-scope-footer {
  width: 100%;
  display: flex;
  container-type: inline-size;
  container-name: session-sidebar;
}
/* The single-root wrapper exists only to keep this component out of FRAGMENT
   territory (see the template comment). All of its children teleport to <body>,
   so it holds nothing — `display: contents` removes it from the layout box tree
   entirely, guaranteeing it cannot introduce a flex/grid item in either host
   (.app-container and .chat-input-wrapper are both flex columns). */
.session-drawer-roots {
  display: contents;
}
</style>

<style>
/* Zero out BottomSheet's default footer padding/border so the tab bar spans
   the full panel width edge-to-edge. */
.bs-panel.session-drawer-sheet > .bs-footer {
  padding: 0;
  border-top: none;
  gap: 0;
  justify-content: flex-start;
}
</style>
