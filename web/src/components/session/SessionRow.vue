<template>
  <div
    class="session-row"
    :class="{ running: rowRunning, blocked: rowBlocked, 'is-wf': isWorkflow, 'is-wf-closed': wfClosed }"
    :data-tone="wfTone || undefined"
  >
    <span v-if="rowRunning" class="session-running-line" :class="{ 'is-blocked': rowBlocked }">
      <i v-if="rowBlocked" class="session-running-band"></i>
      <i v-else v-running-sweep class="session-running-band"></i>
    </span>
    <div class="session-row-main">
      <div class="session-item" :class="{ active }" @click="$emit('select', session)">
        <div class="session-item-info">
          <div class="session-item-header">
            <!-- 身份徽章：工作流 / 群聊共用同一枚（普通会话没有这一块），
                 扫一眼能认出这是工作流还是群聊 -->
            <span v-if="isWorkflow || isGroup" class="kind-badge" aria-hidden="true">
              <Network v-if="isWorkflow" :size="11" />
              <Users v-else :size="11" />
            </span>
            <span class="session-item-title">{{ session.title }}</span>
            <span
              v-if="depth > 1"
              class="session-fork-gen"
              :title="t('session.forkGenerationTitle', { n: depth })"
            >{{ t('session.forkGeneration', { n: depth }) }}</span>
            <!-- 工作流状态胶囊：形状（图标）+ 文字为主，颜色为辅 -->
            <span
              v-if="wfPillText"
              class="wf-pill"
              v-tip
              :title="wfPillTip"
              :aria-label="wfPillTip"
            >
              <span v-if="wfPillIcon === 'dot'" class="wf-pill-dot" aria-hidden="true"></span>
              <span v-else-if="wfPillIcon === 'pending'" class="wf-pill-dot is-hollow" aria-hidden="true"></span>
              <Pause v-else-if="wfPillIcon === 'pause'" class="wf-pill-icon" :size="10" aria-hidden="true" />
              <Minus v-else-if="wfPillIcon === 'minus'" class="wf-pill-icon" :size="10" aria-hidden="true" />
              {{ wfPillText }}
            </span>
            <!-- Status slot sits right after the title and before the project
                 tag. Running rows render nothing here (the bottom comet shows
                 progress); pending shield / unread dot carry the two states. -->
            <span
              v-if="status"
              class="session-status"
              :class="`is-${status}`"
              :title="t(status === 'pending' ? 'session.statusPending' : 'session.statusUnread')"
              :aria-label="t(status === 'pending' ? 'session.statusPending' : 'session.statusUnread')"
              role="img"
            >
              <ShieldAlert v-if="status === 'pending'" :size="14" />
            </span>
            <!-- Project tag: only the global view passes showProjectTag; the
                 project view hides it, so both views share this one row. It
                 sits at the right end of the title line. -->
            <span
              v-if="showProjectTag"
              class="session-item-project"
              :class="{ 'is-current': projectCurrent }"
              :style="projectStyle"
              :title="session.projectPath || ''"
            >
              <Folder :size="11" />
              {{ projectLabel }}
            </span>
          </div>
          <div class="session-item-meta">
            <span class="session-item-time">{{ formatRelativeTime(session.updatedAt) }}</span>
            <template v-if="isWorkflow">
              <!-- 只有一个智能体时跟单聊一样用专家胶囊；多个才用群聊那种头像堆叠 -->
              <span v-if="workflowMembers.length > 1" class="session-item-group">
                <AvatarStack
                  class="group-member-stack"
                  :members="workflowMembers"
                  size="sm"
                  :max="4"
                />
              </span>
              <span v-else-if="workflowMembers.length === 1" class="session-item-agent">
                <AgentIcon
                  :backend="workflowMembers[0].backend"
                  :name="workflowMembers[0].name"
                  :avatar="workflowMembers[0].avatar"
                  size="sm"
                />
                {{ workflowMembers[0].name }}
              </span>
              <!-- 有节点胶囊时轮次让位（轮次仍在状态胶囊的悬停提示里）：窄栏里
                   元信息行放不下「时间 + 头像堆叠 + 轮次 + 节点胶囊」四样。 -->
              <span v-if="wfRoundText && !wfNodes.length" class="wf-round">{{ wfRoundText }}</span>
              <span v-if="!wfNodes.length && wfRoundText && wfSourceText" class="wf-meta-sep" aria-hidden="true"></span>
              <!-- 正在跑 / 等你处理的节点做成小胶囊：并行几个并排，超宽截断，时间留在行尾 -->
              <span v-if="wfNodes.length" class="wf-chips" data-role="workflow-active-nodes">
                <button
                  v-for="node in wfNodes"
                  :key="node.id"
                  type="button"
                  class="wf-node-chip"
                  :class="node.status === 'paused' ? 'is-waiting' : 'is-running'"
                  :data-node-id="node.nodeId"
                  v-tip
                  :title="nodeStatusTip(node)"
                  @click.stop="openWorkflowNode(node)"
                >
                  <AgentIcon :backend="getAgentBackend(node.agentId)" :name="getAgentName(node.agentId)" :avatar="getAgentAvatar(node.agentId)" size="sm" />
                  <span class="wf-node-chip-name">{{ node.nodeName || node.nodeId }}</span>
                  <Pause v-if="node.status === 'paused'" class="wf-node-chip-pause" :size="10" aria-hidden="true" />
                  <span v-else class="li-spinner wf-node-chip-ring" aria-hidden="true"></span>
                  <span v-if="node.status === 'paused' && nodeReasonText(node)" class="wf-node-chip-reason">{{ nodeReasonText(node) }}</span>
                </button>
              </span>
              <!-- 没有节点胶囊时，把暂停来源直接写出来（不藏进悬停） -->
              <span v-else-if="wfSourceText" class="wf-source">{{ wfSourceText }}</span>
            </template>
            <span v-if="isGroup" class="session-item-group">
              <GroupMemberStack :members="session.groupMembers || []" />
            </span>
            <span v-else-if="!isWorkflow" class="session-item-agent">
              <AgentIcon
                :backend="agentBackend"
                :name="agentName"
                :avatar="agentAvatar"
                size="sm"
              />
              {{ agentName }}
            </span>
            <span
              v-if="session.sessionType === 'group' && groupModeLabel"
              class="session-item-group-mode"
            >
              <component :is="groupModeIcon" :size="10" />
              {{ groupModeLabel }}
            </span>
            <span
              v-if="modelDisplay && session.sessionType !== 'group' && !isWorkflow"
              class="session-item-model"
            >{{ modelDisplay }}</span>
          </div>
          <button
            v-if="isAnchor"
            class="session-fork-toggle"
            :class="{ collapsed }"
            :aria-expanded="!collapsed"
            :title="t('session.forkGroupTitle')"
            @click.stop="$emit('toggle-fork', session.id)"
          >
            <ChevronDown :size="11" class="fork-toggle-chevron" />
            <Split :size="11" />
            <span>{{ t('session.forkCount', { n: childCount }) }}</span>
          </button>
          <div v-if="session.tags && session.tags.length" class="session-item-tags">
            <span
              v-for="tag in session.tags"
              :key="tag.name"
              class="session-tag"
              :style="tagAccentStyle(tag.name)"
            >{{ tag.name }}</span>
          </div>
        </div>
      </div>
      <button
        class="session-more-btn"
        :title="t('common.moreActions')"
        :aria-label="t('common.moreActions')"
        @click.stop="$emit('menu', $event, session)"
      >
        <MoreVertical :size="15" />
      </button>
    </div>
    <slot name="after" />
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ChevronDown, Split, Users, Crown, AtSign, ShieldAlert, MoreVertical, Network, Folder, Pause, Minus,
} from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import AvatarStack from '@/components/common/AvatarStack.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { RunningSweepDirective } from '@/directives/runningSweep'
import { useAgents } from '@/composables/useAgents'
import { formatRelativeTime } from '@/utils/format.ts'
import { tagAccentStyle } from '@/utils/tagColor.ts'
import { requestOpenWorkflowNode } from '@/components/workflow/nodeRequest'
import { activeWorkflowNodes, isWorkflowSessionType, workflowRowPhase, workflowRowRunState } from '@/utils/workflowRow'
import { pauseReasonText } from '@/utils/workflowPauseReason'

const vRunningSweep = RunningSweepDirective

const props = defineProps({
  session: { type: Object, required: true },
  active: { type: Boolean, default: false },
  running: { type: Boolean, default: false },
  blocked: { type: Boolean, default: false },
  status: { type: String, default: '' },
  depth: { type: Number, default: 0 },
  isAnchor: { type: Boolean, default: false },
  childCount: { type: Number, default: 0 },
  collapsed: { type: Boolean, default: false },
  showProjectTag: { type: Boolean, default: false },
  projectLabel: { type: String, default: '' },
  projectStyle: { type: Object, default: null },
  projectCurrent: { type: Boolean, default: false },
})

const emit = defineEmits(['select', 'menu', 'toggle-fork'])
const { t } = useI18n()
const { getAgentBackend, getAgentName, getAgentAvatar, getAgentModel } = useAgents()

const isWorkflow = computed(() => isWorkflowSessionType(props.session?.sessionType))
const isGroup = computed(() => props.session?.sessionType === 'group')
const wfRun = computed(() => props.session?.workflowRun || null)

/**
 * 行底部的运行态：普通会话看 running 属性；工作流运行会话没有自己的回合
 * （回合都记在隐藏的节点会话上），runningSessionIds 里永远没有它，得看
 * run 自己的状态（running → 扫光，有节点 paused → 琥珀呼吸条）。
 */
const wfRunState = computed(() => (isWorkflow.value ? workflowRowRunState(wfRun.value) : { running: false, waiting: false }))
const rowRunning = computed(() => props.running || wfRunState.value.running)
const rowBlocked = computed(() => props.blocked || wfRunState.value.waiting)

/** 运行行下面挂的「正在执行 / 已暂停」节点子行。 */
const wfNodes = computed(() => (isWorkflow.value ? activeWorkflowNodes(wfRun.value) : []))

/** 点节点胶囊：切到那条运行会话，并把「打开哪个节点」交给聊天面板。 */
function openWorkflowNode(node) {
  requestOpenWorkflowNode({
    sessionId: props.session.id,
    nodeId: node.nodeId,
    name: node.nodeName || node.nodeId,
    execId: node.id || '',
  })
  emit('select', props.session)
}

/** 展示相位：running / waiting / paused / succeeded / cancelled / pending。 */
const wfPhase = computed(() => (isWorkflow.value ? workflowRowPhase(wfRun.value) : ''))

/** 行底色档（data-tone）：运行中 / 等你处理 / 已完成 / 已取消。 */
const wfTone = computed(() => {
  switch (wfPhase.value) {
    case 'running':
      return 'running'
    case 'waiting':
    case 'paused':
      return 'waiting'
    case 'cancelled':
      return 'cancelled'
    default:
      // 已完成不挂色档：跟普通单聊行一致，没有状态胶囊、标题也不压暗。
      return ''
  }
})

/** 已取消：标题压一档（已完成跟普通会话一样，不压）。 */
const wfClosed = computed(() => wfPhase.value === 'cancelled')

/** 状态胶囊里的图标（形状通道）：dot / pending / pause / check / minus。 */
const wfPillIcon = computed(() => {
  switch (wfPhase.value) {
    case 'running':
      return 'dot'
    case 'waiting':
    case 'paused':
      return 'pause'
    case 'succeeded':
      // 已完成不显示状态胶囊（跟普通单聊行一致）。
      return ''
    case 'cancelled':
      return 'minus'
    case 'pending':
      return 'pending'
    default:
      return ''
  }
})

/** 状态胶囊文案：短名（部分暂停 / 已暂停 / 运行中…）。 */
const wfPillText = computed(() => {
  switch (wfPhase.value) {
    case 'waiting':
      return t('workflow.status.waitingShort')
    case 'running':
      return t('workflow.status.running')
    case 'paused':
      return t('workflow.status.paused')
    case 'succeeded':
      // 已完成不显示状态胶囊（跟普通单聊行一致）。
      return ''
    case 'cancelled':
      return t('workflow.status.cancelled')
    case 'pending':
      return t('workflow.status.pending')
    default:
      return ''
  }
})

/** 状态胶囊的悬停说明：完整口径（部分暂停时带「等你处理」）+ 轮次。 */
const wfPillTip = computed(() => {
  const parts = [wfPhase.value === 'waiting' ? t('workflow.status.waiting') : wfPillText.value]
  if (wfNodes.value.length && wfRoundText.value) parts.push(wfRoundText.value)
  return parts.filter(Boolean).join(' · ')
})

/**
 * 暂停来源（没有节点胶囊时直接写出来）：用户手动暂停 / 服务重启中断。
 * 只有整条暂停才有意义（waiting / paused）。
 */
const wfSourceText = computed(() => {
  if (wfPhase.value !== 'paused' && wfPhase.value !== 'waiting') return ''
  if (wfNodes.value.length) return ''
  const reason = wfRun.value?.waitReason || ''
  if (reason === 'restart') return t('workflow.pauseReason.restart')
  if (reason === 'manual') return t('workflow.pauseReason.stopped_by_user')
  return ''
})

/** 节点胶囊里已暂停时的短原因（按当前语言翻译）；没有原因返回空串。 */
function nodeReasonText(node) {
  return pauseReasonText(node.error, t).text
}

/** 节点胶囊的悬停提示：节点名 + 状态，已暂停时带原因。 */
function nodeStatusTip(node) {
  const status = node.status === 'paused' ? t('workflow.status.paused') : t('workflow.status.running')
  const parts = [node.nodeName || node.nodeId, status]
  if (node.status === 'paused') {
    const reason = nodeReasonText(node)
    if (reason) parts.push(reason)
  }
  return parts.join(' · ')
}

const wfRoundText = computed(() => {
  if (!wfRun.value || !(wfRun.value.round > 0)) return ''
  return t('workflow.run.round', { n: wfRun.value.round + 1 })
})

const agentName = computed(() => props.session?.agentName || getAgentName(props.session?.agentId) || '')
const agentBackend = computed(() => getAgentBackend(props.session?.agentId) || props.session?.backend || '')
const agentAvatar = computed(() => getAgentAvatar(props.session?.agentId) || props.session?.agentAvatar || '')

const modelLabel = computed(() => {
  const id = props.session?.model
  if (!id) return ''
  const model = props.session.agentId ? getAgentModel(props.session.agentId, id) : undefined
  return model?.name || id
})
const modelDisplay = computed(() => props.session?.modelName || modelLabel.value)

const workflowMembers = computed(() => {
  // 服务端解析的头像堆叠（本项目列表与全局列表都带 workflowAgents）。
  return props.session?.workflowAgents?.length ? props.session.workflowAgents : []
})

const groupMode = computed(() => {
  const members = props.session?.groupMembers || []
  if (members.length === 0) return ''
  return members.some(m => m.isHost) ? 'host' : 'free'
})
const groupModeLabel = computed(() => {
  if (groupMode.value === 'host') return t('group.hostMode')
  if (groupMode.value === 'free') return t('group.freeMode')
  return ''
})
const groupModeIcon = computed(() => (groupMode.value === 'host' ? Crown : AtSign))
</script>

<style scoped>
.session-row {
  display: flex;
  flex-direction: column;
  align-items: stretch;
  position: relative;
  cursor: pointer;
  border-top: 1px solid var(--border-color, #dee2e6);
  overflow: hidden;
}
.session-row-main {
  display: flex;
  align-items: stretch;
  min-width: 0;
}
.session-row.running {
  overflow: hidden;
}
@media (hover: hover) {
  .session-row:hover {
    background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
  }
}
.session-row.session-row-active {
  background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
}
.session-row.active {
  background-image: linear-gradient(
    color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent),
    color-mix(in srgb, var(--accent-color, #0066cc) 10%, transparent)
  );
  border-right: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  border-top: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  border-bottom: 1px solid color-mix(in srgb, var(--accent-color, #0066cc) 35%, transparent);
  box-shadow: inset 0 0 calc(8 * var(--dp)) color-mix(in srgb, var(--accent-color, #0066cc) 15%, transparent);
}
.session-row.menu-open {
  background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
}
.session-row.pinned::after {
  content: '';
  position: absolute;
  top: 0;
  right: 0;
  width: calc(12 * var(--dp));
  height: calc(12 * var(--dp));
  background: linear-gradient(
    225deg,
    color-mix(in srgb, var(--accent-color, #0066cc) 60%, #fff) 0%,
    var(--accent-color, #0066cc) 55%,
    color-mix(in srgb, var(--accent-color, #0066cc) 78%, #000) 100%
  );
  clip-path: polygon(0 0, 100% 0, 100% 100%);
  filter: drop-shadow(-1px 1px calc(1.5 * var(--dp)) rgba(0, 0, 0, 0.35));
  pointer-events: none;
  z-index: 1;
}
.session-row.is-group-anchor {
  background-color: color-mix(in srgb, var(--text-primary) 4%, transparent);
}
.session-row.is-fork-member {
  --tree-line: color-mix(in srgb, var(--text-primary) 22%, transparent);
  padding-left: calc(var(--space-6) + var(--space-4));
  background-image: linear-gradient(
    to right,
    color-mix(in srgb, var(--text-primary) 5%, transparent) 0 var(--space-6),
    color-mix(in srgb, var(--text-primary) 2%, transparent) var(--space-6) 100%
  );
}
.session-row.is-fork-member::before {
  content: '';
  position: absolute;
  left: var(--space-6);
  top: 0;
  bottom: 0;
  width: var(--space-4);
  pointer-events: none;
  background-image: linear-gradient(var(--tree-line), var(--tree-line)),
    linear-gradient(var(--tree-line), var(--tree-line));
  background-size: 100% 1px, 1px 100%;
  background-position: 0 50%, 0 0;
  background-repeat: no-repeat;
}
.session-row.is-fork-member.is-last-in-group::before {
  background-size: 100% 1px, 1px 50%;
}
.session-row.is-quote-drop {
  background: color-mix(in srgb, var(--accent-color, #0066cc) 12%, transparent);
  box-shadow: inset 0 0 0 1px var(--accent-color, #0066cc);
}
.session-running-line {
  position: absolute;
  bottom: 0;
  left: 0;
  right: 0;
  height: calc(3 * var(--dp));
  overflow: hidden;
  pointer-events: none;
  z-index: 1;
}
.session-running-line::before {
  content: '';
  position: absolute;
  inset: 0;
  background: var(--running-track);
}
.session-running-line.is-blocked::before {
  background: var(--pending-track);
}
.session-running-line.is-blocked .session-running-band {
  left: 0;
  width: 100%;
  background: var(--pending-comet);
  filter: none;
  transform: none;
  animation: session-comet-hold 1.7s ease-in-out infinite;
}
@keyframes session-comet-hold {
  0%, 100% { opacity: 0.35; }
  50% { opacity: 1; }
}
.session-running-band {
  display: block;
  position: absolute;
  top: 0;
  bottom: 0;
  left: 0;
  width: 38%;
  background: linear-gradient(
    90deg,
    transparent,
    var(--running-comet) 72%,
    var(--running-head)
  );
  filter: drop-shadow(0 0 calc(4 * var(--dp)) var(--running-comet));
  transform: translateX(-105.26%);
}
.session-item {
  position: relative;
  display: flex;
  align-items: center;
  flex: 1;
  min-width: 0;
  min-height: calc(44 * var(--dp));
  padding: var(--space-5) var(--space-4) var(--space-5) var(--space-6);
  cursor: pointer;
}
.session-item-info {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  min-width: 0;
  flex: 1;
}
.session-item-header {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  flex: 1;
  min-width: 0;
}
.session-item-meta {
  display: flex;
  align-items: center;
  gap: var(--space-3);
  min-width: 0;
  flex-wrap: nowrap;
  overflow: hidden;
}
.session-item-title {
  font-size: var(--font-size-md);
  color: var(--text-primary, #1a1a1a);
  font-weight: var(--font-weight-medium);
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.session-item.active .session-item-title {
  color: var(--accent-color, #0066cc);
}
.session-item-time {
  font-size: var(--font-size-xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  order: 99;
  margin-left: auto;
  flex: none;
}
.session-item-agent {
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  font-weight: var(--font-weight-medium);
  flex-shrink: 0;
  background: var(--bg-tertiary, #e9ecef);
  color: var(--text-secondary, #495057);
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.session-item-group {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  color: var(--text-muted, #999);
}
.session-item-group-mode {
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  padding: 1px var(--space-2);
  border-radius: var(--radius-xs);
  background: rgba(100, 100, 100, 0.08);
  color: var(--text-muted, #999);
  white-space: nowrap;
}
.session-item-model {
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex-shrink: 1;
  min-width: 3em;
}
/* ── 工作流运行行 ─────────────────────────────────────────────────────────
   与普通会话的区分靠四块：左侧身份徽章、标题右侧状态胶囊、元信息行的
   节点小胶囊、行底边状态带（与普通会话共用一套）。状态不只靠颜色：
   徽章/胶囊/图标（形状）与文字是第一、第二通道，颜色是第三通道
   （36 套主题里有 3 套强调色与橙色完全相同）。 */
/* 身份徽章（工作流 / 群聊共用）：工作流的底色跟状态色走（--wf-tone），
   群聊没有状态色，回落主题强调色。 */
.kind-badge {
  flex: none;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: calc(18 * var(--dp));
  height: calc(18 * var(--dp));
  border-radius: calc(5 * var(--dp));
  background: color-mix(in srgb, var(--wf-tone, var(--accent-color)) 16%, transparent);
  color: var(--wf-tone, var(--accent-color));
}
.wf-pill {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  height: calc(18 * var(--dp));
  padding: 0 var(--space-3);
  border-radius: var(--radius-full);
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-semibold);
  letter-spacing: calc(0.2 * var(--dp));
  color: var(--wf-tone, var(--accent-color));
  background: color-mix(in srgb, var(--wf-tone, var(--accent-color)) 14%, transparent);
  white-space: nowrap;
}
.wf-pill-dot {
  flex: none;
  width: calc(5 * var(--dp));
  height: calc(5 * var(--dp));
  border-radius: 50%;
  background: currentColor;
}
.wf-pill-dot.is-hollow {
  background: transparent;
  box-shadow: inset 0 0 0 1px currentColor;
  opacity: 0.6;
}
.wf-pill-icon { flex: none; }
/* 状态色档：运行中 = 主题强调色，等你处理 / 已暂停 = 橙，已完成 = 绿，已取消 = 灰 */
.session-row.is-wf[data-tone='running']   { --wf-tone: var(--accent-color); }
.session-row.is-wf[data-tone='waiting']   { --wf-tone: var(--color-orange); }
.session-row.is-wf[data-tone='succeeded'] { --wf-tone: var(--color-success); }
.session-row.is-wf[data-tone='cancelled'] { --wf-tone: var(--text-muted); }
.session-row.is-wf-closed .session-item-title { color: var(--text-secondary); }
.wf-round {
  flex: none;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
}
.wf-meta-sep {
  flex: none;
  width: 1px;
  height: calc(10 * var(--dp));
  background: var(--border-color);
}
/* 节点小胶囊装进可收缩槽：并行多 / 原因长时只压这里，时间永远留在行尾。 */
.wf-chips {
  flex: 0 1 auto;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  overflow: hidden;
}
.wf-node-chip {
  flex: 0 1 auto;
  min-width: 0;
  display: inline-flex;
  align-items: center;
  gap: var(--space-1);
  height: calc(20 * var(--dp));
  max-width: 100%;
  padding: 0 var(--space-3) 0 calc(3 * var(--dp));
  border: none;
  border-radius: var(--radius-full);
  font: inherit;
  font-size: var(--font-size-2xs);
  font-weight: var(--font-weight-medium);
  white-space: nowrap;
  cursor: pointer;
  overflow: hidden;
  text-overflow: ellipsis;
  background: color-mix(in srgb, var(--text-primary) 6%, transparent);
  color: var(--text-secondary, #495057);
}
.wf-node-chip.is-running {
  color: var(--accent-color, #4a90d9);
  background: color-mix(in srgb, var(--accent-color, #4a90d9) 10%, transparent);
}
.wf-node-chip.is-waiting {
  color: var(--color-orange, #d9730d);
  background: color-mix(in srgb, var(--color-orange, #d9730d) 12%, transparent);
}
/* 胶囊是药丸形（圆头 + overflow: hidden），方角头像的四角会被圆头裁掉一半。
   把胶囊里的头像改成圆形（与原型一致），正好嵌在圆头里不被裁。 */
.wf-node-chip :deep(.agent-icon-img),
.wf-node-chip :deep(.agent-icon-svg),
.wf-node-chip :deep(.agent-icon-initial) {
  border-radius: var(--radius-full);
}
.wf-node-chip-name {
  flex: 0 1 auto;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  max-width: calc(80 * var(--dp));
}
.wf-node-chip-reason {
  flex: 0 1 auto;
  min-width: 0;
  max-width: calc(90 * var(--dp));
  overflow: hidden;
  text-overflow: ellipsis;
  font-weight: var(--font-weight-normal);
  opacity: 0.85;
}
.wf-node-chip-pause { flex: none; color: currentColor; }
.wf-node-chip-ring {
  --li-size: calc(11 * var(--dp));
  --li-color: currentColor;
}
.wf-source {
  flex: 0 1 auto;
  min-width: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.session-item-project {
  display: inline-flex;
  flex-shrink: 1;
  min-width: 0;
  align-items: center;
  gap: calc(4 * var(--dp));
  max-width: 45%;
  padding: calc(1 * var(--dp)) calc(6 * var(--dp)) calc(1 * var(--dp)) calc(5 * var(--dp));
  border-radius: var(--radius-xs, 5px);
  border: 1px solid transparent;
  font-size: var(--font-size-xs);
  line-height: calc(16 * var(--dp));
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
/* WebView bold compensation — same mechanism as chat markdown bold
 * (web/css/markdown-common.css): font-weight alone renders lighter/softer in
 * Android WebView (bold synthesized by fattening outlines), so thicken glyphs
 * with a thin uniform -webkit-text-stroke under [data-webview-mode] only. */
[data-webview-mode] .session-item-project.is-current {
  -webkit-text-stroke: 0.1px currentColor;
}
.session-item-tags {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
  flex-wrap: wrap;
  margin-top: var(--space-2);
}
.session-tag {
  --tag-accent: var(--tag-accent-light);
  flex-shrink: 1;
  min-width: 0;
  max-width: 100%;
  padding: 0 var(--space-3);
  border-radius: calc(999 * var(--dp));
  font-size: var(--font-size-xs);
  line-height: calc(16 * var(--dp));
  color: var(--tag-accent);
  background: color-mix(in srgb, var(--tag-accent) 12%, transparent);
  border: 1px solid color-mix(in srgb, var(--tag-accent) 30%, transparent);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
:root[data-theme-base='dark'] .session-tag {
  --tag-accent: var(--tag-accent-dark);
}
.session-fork-toggle {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  align-self: flex-start;
  margin-top: 1px;
  padding: 0;
  font: inherit;
  font-size: var(--font-size-xs);
  color: var(--accent-color, #0066cc);
  background: none;
  border: none;
  border-radius: var(--radius-xs);
  cursor: pointer;
}
.session-fork-toggle:hover { text-decoration: underline; }
.session-fork-toggle:focus-visible {
  outline: 2px solid var(--accent-color, #0066cc);
  outline-offset: calc(2 * var(--dp));
}
.session-fork-toggle .fork-toggle-chevron {
  transition: transform var(--duration-slow) ease;
  flex-shrink: 0;
}
.session-fork-toggle.collapsed .fork-toggle-chevron {
  transform: rotate(-90deg);
}
.session-fork-gen {
  flex-shrink: 0;
  font-size: var(--font-size-2xs);
  line-height: calc(16 * var(--dp));
  padding: 0 var(--space-2);
  border-radius: var(--radius-xs);
  color: var(--text-muted, #999);
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
  white-space: nowrap;
}
.session-status {
  flex-shrink: 0;
  width: calc(14 * var(--dp));
  height: calc(14 * var(--dp));
  box-sizing: border-box;
}
.session-status.is-pending {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  color: var(--status-dot-pending);
  animation: session-status-pulse 1.6s ease-in-out infinite;
}
.session-status.is-unread {
  border-radius: 50%;
  background: radial-gradient(circle, var(--status-dot) 4px, transparent 4px);
}
@keyframes session-status-pulse {
  0%, 100% { transform: scale(1); opacity: 1; }
  50% { transform: scale(1.18); opacity: 0.45; }
}
.session-more-btn {
  flex-shrink: 0;
  width: calc(34 * var(--dp));
  margin-right: var(--space-3);
  border: none;
  background: transparent;
  color: var(--text-muted, #999);
  cursor: pointer;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: background var(--duration-base), color var(--duration-base);
}
.session-more-btn:hover,
.session-more-btn:active {
  color: var(--accent-color, #0066cc);
}
</style>
