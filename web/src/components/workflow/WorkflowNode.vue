<template>
  <!-- 竖向布局：上游从顶部进、往下从底部出；自环另用右侧句柄，免得和主出口抢位置。 -->
  <Handle type="target" :position="Position.Top" class="wf-handle wf-handle-in" />
  <div class="wf-node" :class="[`is-${status || 'idle'}`, { 'is-selected': selected, 'has-error': hasError, 'wf-running-surface': status === 'running', 'wf-waiting-surface': isWaiting }]">
    <i v-if="status === 'running'" class="wf-running-sheen" aria-hidden="true"></i>
    <div class="wf-node-head">
      <span class="wf-node-name">{{ data.name || t('workflow.node.untitled') }}</span>
      <span v-if="hasError" class="wf-node-error" :title="errorMessage">!</span>
    </div>
    <div class="wf-node-meta">
      <span class="wf-node-agent">
        <AgentIcon v-if="data.agentId" class="wf-node-agent-icon" :backend="backendOf(data.agentId)" :name="agentNameOf(data.agentId)" :avatar="avatarOf(data.agentId)" size="sm" />
        <span class="wf-node-agent-name">{{ data.agentId ? agentNameOf(data.agentId) : t('workflow.node.noAgent') }}</span>
      </span>
      <span v-if="status && status !== 'pending'" class="wf-node-status" :data-tone="runStatusTone(status)">
        <CheckCircle2 v-if="status === 'succeeded'" class="wf-status-icon" :data-tone="runStatusTone(status)" :size="12" />
        <CircleMinus v-else-if="status === 'skipped'" class="wf-status-icon" :data-tone="runStatusTone(status)" :size="12" />
        {{ t(`workflow.status.${runStatusKey(status)}`) }}
      </span>
    </div>
  </div>
  <Handle type="source" :position="Position.Bottom" class="wf-handle wf-handle-out" />
  <Handle
    type="source"
    :position="Position.Right"
    :id="SELF_LOOP_CONDITION_HANDLE"
    class="wf-handle wf-handle-loop"
  />
</template>

<script setup lang="ts">
/**
 * Canvas node. Visual only: selection, run colour and the error dot are
 * derived from props; the inspector owns editing.
 *
 * A separate source handle on the right (`loop`) exists so a self-loop can be
 * drawn without covering the outgoing line; Vue Flow requires an explicit
 * handle pair for from === to.
 *
 * Handles follow the vertical layout: target on top, source at the bottom.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Handle, Position } from '@vue-flow/core'
import '@/assets/workflow-running.css'
import '@/assets/workflow-status.css'
import { CheckCircle2, CircleMinus } from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useAgents } from '@/composables/useAgents'
import { runStatusKey, runStatusTone } from './api'
import type { FlowNodeData } from './graphAdapter'
import { SELF_LOOP_CONDITION_HANDLE } from './graphAdapter'

const props = defineProps<{
  data: FlowNodeData
  type?: string
  selected?: boolean
  runStatus?: string
  errorText?: string
}>()

const { t } = useI18n()
const { getAgent, getAgentBackend, getAgentName, getAgentAvatar } = useAgents()

// 状态/错误也挂在 data 上（Vue Flow 只透传 data/type/selected 等固定 props）。
const status = computed(() => props.runStatus || ((props.data as FlowNodeData & { runStatus?: string })?.runStatus ?? ''))
/** 「已暂停」：整张节点卡片缓慢呼吸闪烁（.wf-waiting-surface）。 */
const isWaiting = computed(() => status.value === 'paused')
const errorMessage = computed(() => props.errorText || ((props.data as FlowNodeData & { errorText?: string })?.errorText ?? ''))
const hasError = computed(() => !!errorMessage.value)
function backendOf(id: string) {
  return getAgent(id) ? getAgentBackend(id) : ''
}
function agentNameOf(id: string) {
  return getAgent(id) ? getAgentName(id) : id
}
function avatarOf(id: string) {
  return getAgent(id) ? getAgentAvatar(id) : ''
}
</script>

<style scoped>
.wf-node {
  /* Width comes from the CONTENT (name + agent row); a fixed min-width would
     leave an empty gap whose invisible overflow paints the node huge while the
     border keeps its box size. */
  box-sizing: border-box;
  min-width: 0;
  max-width: calc(220 * var(--dp));
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-secondary);
  color: var(--text-primary);
  padding: calc(6 * var(--dp)) calc(8 * var(--dp));
  box-shadow: var(--shadow-sm);
  font-size: var(--font-size-xs);
}

.wf-node.is-selected {
  border-color: var(--accent-color);
  box-shadow: 0 0 0 1px var(--accent-color);
}

.wf-node.is-running {
  border-color: var(--color-warning, #e08a00);
}

.wf-node.is-succeeded {
  border-color: var(--color-success, #2f9e44);
}

/* 失败态与带错误的节点外形（淡红描边 / 淡红底）在全局 workflow-status.css
   里声明一次；这里不能再写 border-color，否则简写会把它重置回中性色。 */

.wf-node.is-skipped {
  border-style: dashed;
  opacity: 0.7;
}

.wf-node-head {
  display: flex;
  align-items: center;
  gap: 5px;
  min-width: 0;
}

.wf-node-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
}

.wf-node-error {
  flex: none;
  width: calc(13 * var(--dp));
  height: calc(13 * var(--dp));
  line-height: calc(13 * var(--dp));
  text-align: center;
  border-radius: 50%;
  background: var(--color-danger, #d33);
  color: #fff;
  font-size: calc(9 * var(--dp));
  font-weight: 700;
}

.wf-node-meta {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 3px;
  color: var(--text-muted);
  min-width: 0;
}

.wf-node-agent {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  min-width: 0;
  font-size: var(--font-size-2xs);
}

.wf-node-agent .wf-node-agent-icon {
  /* 专家图标与专家名同字号（1em），整行比节点名小一档。
     选择器写成两级，压过 AgentIcon 自己的 .agent-icon--sm 尺寸档。 */
  --ai-size: 1em;
  flex: none;
}

.wf-node-agent-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  color: var(--text-hint);
}

.wf-node-status {
  flex: none;
  display: inline-flex;
  align-items: center;
  gap: calc(3 * var(--dp));
  padding: 0 4px;
  border-radius: var(--radius-xs);
  background: var(--bg-hover);
}

.wf-node-status[data-tone='running'],
.wf-node-status[data-tone='waiting'] {
  color: var(--color-warning, #e08a00);
}

.wf-node-status[data-tone='ok'] {
  color: var(--color-success, #2f9e44);
}

.wf-node-badge {
  flex: none;
}

.wf-handle {
  /* 视觉上缩小淡化，但用透明伪元素把可点范围撑回原来 9dp，触发灵敏度不变 */
  width: calc(6 * var(--dp));
  height: calc(6 * var(--dp));
  background: var(--bg-secondary);
  border: 1px solid var(--text-muted);
  opacity: 0.6;
  transition: opacity 0.15s;
}

.wf-handle::before {
  content: '';
  position: absolute;
  inset: calc(-1.5 * var(--dp));
}

.wf-handle:hover {
  opacity: 1;
}
</style>
