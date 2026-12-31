<template>
  <div class="session-row" :class="{ running: rowRunning, blocked: rowBlocked }">
    <span v-if="rowRunning" class="session-running-line" :class="{ 'is-blocked': rowBlocked }">
      <i v-if="rowBlocked" class="session-running-band"></i>
      <i v-else v-running-sweep class="session-running-band"></i>
    </span>
    <div class="session-row-main">
      <div class="session-item" :class="{ active }" @click="$emit('select', session)">
        <div class="session-item-info">
          <div class="session-item-header">
            <span class="session-item-title">{{ session.title }}</span>
            <span
              v-if="depth > 1"
              class="session-fork-gen"
              :title="t('session.forkGenerationTitle', { n: depth })"
            >{{ t('session.forkGeneration', { n: depth }) }}</span>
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
            <span
              v-if="isWorkflow"
              class="session-item-group"
            >
              <Network :size="12" />
              <AvatarStack
                v-if="workflowMembers.length"
                class="group-member-stack"
                :members="workflowMembers"
                size="sm"
                :max="4"
              />
            </span>
            <span
              v-if="workflowTone || wfStatusText || wfRoundText"
              class="session-item-workflow-meta"
              :data-tone="workflowTone"
              v-tip
              :title="wfMetaTip"
            >
              <template v-if="wfStatusText">
                <span class="session-wf-dot"></span>
                {{ wfStatusText }}
              </template>
              <template v-if="wfRoundText">
                <span v-if="wfStatusText" class="session-wf-meta-sep">·</span>
                {{ wfRoundText }}
              </template>
            </span>
            <span v-if="session.sessionType === 'group'" class="session-item-group">
              <Users :size="12" />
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
    <!-- 工作流运行会话：正在执行的节点子行。只列「正在跑 / 等你回答
         （含交接卡等你确认）」的节点，已结束与未开始的一律不列；并行
         跑几个就列几行。点一行直接进那个节点那一次执行的会话页。
         运行状态来自行上的 session.workflowRun（会话列表接口带的），
         本项目列表与全局列表共用这一处渲染。 -->
    <div
      v-if="wfNodes.length"
      class="session-wf-nodes"
      data-role="workflow-active-nodes"
    >
      <button
        v-for="node in wfNodes"
        :key="node.id"
        type="button"
        class="session-wf-child"
        :class="{ 'is-running': node.status === 'running', 'is-waiting': node.status === 'paused' }"
        :data-node-id="node.nodeId"
        v-tip
        :title="nodeStatusTip(node)"
        @click.stop="openWorkflowNode(node)"
      >
        <span class="session-wf-child-avatar">
          <AgentIcon :backend="getAgentBackend(node.agentId)" :name="getAgentName(node.agentId)" :avatar="getAgentAvatar(node.agentId)" size="sm" />
        </span>
        <span class="session-wf-child-name">{{ node.nodeName || node.nodeId }}</span>
        <span class="session-wf-child-status">
          <Pause v-if="node.status === 'paused'" class="session-wf-child-pause" :size="11" aria-hidden="true" />
          <span
            v-else
            class="li-spinner session-wf-child-ring"
            aria-hidden="true"
          ></span>
          {{ nodeStatusText(node) }}
        </span>
      </button>
    </div>
    <slot name="after" />
  </div>
</template>

<script setup>
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import {
  ChevronDown, Split, Users, Crown, AtSign, ShieldAlert, MoreVertical, Network, Folder, Pause,
} from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import AvatarStack from '@/components/common/AvatarStack.vue'
import GroupMemberStack from '@/components/session/GroupMemberStack.vue'
import { RunningSweepDirective } from '@/directives/runningSweep'
import { useAgents } from '@/composables/useAgents'
import { formatRelativeTime } from '@/utils/format.ts'
import { tagAccentStyle } from '@/utils/tagColor.ts'
import { runStatusKey, runStatusTone } from '@/components/workflow/api'
import { requestOpenWorkflowNode } from '@/components/workflow/nodeRequest'
import { activeWorkflowNodes, isWorkflowSessionType, workflowRowRunState, workflowRowStatusText } from '@/utils/workflowRow'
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

/** 点节点子行：切到那条运行会话，并把「打开哪个节点」交给聊天面板。 */
function openWorkflowNode(node) {
  requestOpenWorkflowNode({
    sessionId: props.session.id,
    nodeId: node.nodeId,
    name: node.nodeName || node.nodeId,
    execId: node.id || '',
  })
  emit('select', props.session)
}

/**
 * 行上的状态/轮次信息。有节点子行时不重复写「运行中」（子行自己写了），只留
 * 轮次；没有子行时整体状态是唯一说明这条运行怎么了的信息，照常显示。
 */
const wfShowsStatus = computed(() => !wfNodes.value.length)
const wfStatusText = computed(() => {
  if (!wfRun.value || !wfShowsStatus.value) return ''
  return workflowRowStatusText(wfRun.value, t)
})

/**
 * 节点子行文案：「已暂停」/「运行中」。具体原因不写在行里（会把行撑长），
 * 放悬停提示（见 nodeStatusTip）。
 */
function nodeStatusText(node) {
  return t(`workflow.status.${runStatusKey(node.status)}`)
}

/** 节点子行的悬停提示：阶段名 + 状态，已暂停时带原因（按当前语言翻译）。 */
function nodeStatusTip(node) {
  const parts = [node.nodeName || node.nodeId, nodeStatusText(node)]
  if (node.status === 'paused') {
    const reason = pauseReasonText(node.error, t).text
    if (reason) parts.push(reason)
  }
  return parts.join(' · ')
}
const wfRoundText = computed(() => {
  if (!wfRun.value || !(wfRun.value.round > 0)) return ''
  return t('workflow.run.round', { n: wfRun.value.round + 1 })
})
const wfMetaVisible = computed(() => wfShowsStatus.value || wfRun.value?.round > 0)
/** 行状态文字的悬停详情（含被省略号截掉的完整内容）。 */
const wfMetaTip = computed(() => [wfStatusText.value, wfRoundText.value].filter(Boolean).join(' · '))
const workflowTone = computed(() => (wfRun.value && wfMetaVisible.value ? runStatusTone(wfRun.value.status) : ''))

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
.session-item-workflow-meta {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  min-width: 0;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  flex-shrink: 1;
}
.session-item-workflow-meta[data-tone='running'] {
  color: var(--accent-color, #4a90d9);
}
.session-item-workflow-meta[data-tone='waiting'] {
  color: var(--color-orange, #d9730d);
}
.session-item-workflow-meta[data-tone='ok'] {
  color: var(--color-success, #16a34a);
}
.session-wf-dot {
  width: 6px;
  height: 6px;
  border-radius: 50%;
  background: currentColor;
  flex-shrink: 0;
}
.session-wf-meta-sep {
  color: var(--text-muted, #b6bdc9);
  margin: 0 2px;
}

/* 工作流运行行下面的「正在执行的节点」子行（只在有节点在跑 / 等你回答时出现）。
   作为 .session-row 的第二层挂在行内，不新增排序项——拖拽索引仍与
   visibleRows 一一对应。 */
.session-wf-nodes {
  display: flex;
  flex-direction: column;
  gap: 2px;
  /* 缩进写在 padding 里（不是 margin）：外框要正好贴着行宽。 */
  padding: 0 var(--space-4) var(--space-3) calc(var(--space-5) + var(--space-6) + var(--space-4));
  border-left: 2px solid var(--border-color, #dee2e6);
  box-sizing: border-box;
}
.session-wf-child {
  position: relative;
  display: flex;
  align-items: center;
  gap: var(--space-2);
  width: 100%;
  min-width: 0;
  padding: var(--space-1) var(--space-2);
  border: none;
  background: transparent;
  font: inherit;
  text-align: left;
  cursor: pointer;
  border-radius: var(--radius-xs);
}
@media (hover: hover) {
  .session-wf-child:hover {
    background-color: color-mix(in srgb, var(--text-primary) 6%, transparent);
  }
}
.session-wf-child-avatar {
  flex: none;
  display: inline-flex;
  align-items: center;
}
.session-wf-child-name {
  flex: 1;
  min-width: 0;
  font-size: var(--font-size-sm);
  color: var(--text-primary, #1a1a1a);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.session-wf-child-status {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: var(--font-size-2xs);
  color: var(--text-muted, #999);
  white-space: nowrap;
}
/* 两种状态用不同颜色（与列表行底边的口径一致）：运行中 = 主题强调色（跟底部
   彗星同色），已暂停 = 等你处理的橙色（跟底边琥珀呼吸条同色）。 */
.session-wf-child.is-running .session-wf-child-status {
  color: var(--accent-color, #4a90d9);
}
.session-wf-child.is-waiting .session-wf-child-status {
  color: var(--color-orange, #d9730d);
}
/* 子行的状态指示器：运行中 = 转动的环（.li-spinner，见 css/components.css），
   已暂停 = 暂停图标（两条竖杠）；颜色跟各自的状态文字走。 */
.session-wf-child-ring {
  --li-size: calc(12 * var(--dp));
  --li-color: var(--accent-color, #4a90d9);
}
.session-wf-child-pause {
  flex: none;
  color: currentColor;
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
