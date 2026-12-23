<template>
  <Handle type="target" :position="Position.Left" class="wf-handle wf-handle-in" />
  <div class="wf-node" :class="[`wf-node--${type}`, `is-${status || 'idle'}`, { 'is-selected': selected, 'has-error': hasError, 'wf-running-surface': status === 'running', 'wf-node--compact': compact }]">
    <i v-if="status === 'running'" class="wf-running-sheen" aria-hidden="true"></i>
    <!-- 紧凑模式（运行全景图）：只留「图标 + 节点名」，其余元素一律不渲染，
         缩到很小也能一眼看清每个节点。状态靠边框色/淡色底/扫光表达。 -->
    <template v-if="compact">
      <div class="wf-node-head">
        <AgentIcon
          v-if="type === 'agent' && data.agentId"
          class="wf-node-compact-icon"
          :backend="backendOf(data.agentId)"
          :name="agentNameOf(data.agentId)"
          :avatar="avatarOf(data.agentId)"
          size="sm"
        />
        <component :is="type === 'script' ? TerminalSquare : Bot" v-else class="wf-node-compact-icon wf-node-icon" :size="13" />
        <span class="wf-node-name">{{ data.name || t('workflow.node.untitled') }}</span>
      </div>
    </template>
    <template v-else>
    <div class="wf-node-head">
      <component :is="type === 'script' ? TerminalSquare : Bot" class="wf-node-icon" :size="13" />
      <span class="wf-node-name">{{ data.name || t('workflow.node.untitled') }}</span>
      <span v-if="hasError" class="wf-node-error" :title="errorMessage">!</span>
    </div>
    <div class="wf-node-meta">
      <span v-if="type === 'agent'" class="wf-node-agent">
        <AgentIcon v-if="data.agentId" :backend="backendOf(data.agentId)" :name="agentNameOf(data.agentId)" :avatar="avatarOf(data.agentId)" size="sm" />
        <span class="wf-node-agent-name">{{ data.agentId ? agentNameOf(data.agentId) : t('workflow.node.noAgent') }}</span>
      </span>
      <span v-else class="wf-node-agent">
        <span class="wf-node-agent-name">{{ data.scriptLanguage === 'python' ? 'Python' : 'Shell' }}</span>
      </span>
      <span v-if="status && status !== 'pending'" class="wf-node-status" :data-tone="runStatusTone(status)">
        <CheckCircle2 v-if="status === 'succeeded'" class="wf-status-icon" :data-tone="runStatusTone(status)" :size="12" />
        <XCircle v-else-if="status === 'failed'" class="wf-status-icon" :data-tone="runStatusTone(status)" :size="12" />
        <CircleMinus v-else-if="status === 'skipped'" class="wf-status-icon" :data-tone="runStatusTone(status)" :size="12" />
        {{ t(`workflow.status.${runStatusKey(status)}`) }}
      </span>
      <Lock v-if="data.confirm?.enabled" class="wf-node-badge" :size="11" :title="t('workflow.node.confirmEnabled')" />
      <MessageCircleQuestion v-if="data.allowQuestion" class="wf-node-badge" :size="11" :title="t('workflow.node.allowQuestion')" />
    </div>
    </template>
  </div>
  <Handle type="source" :position="Position.Right" class="wf-handle wf-handle-out" />
  <Handle
    type="source"
    :position="Position.Bottom"
    :id="SELF_LOOP_CONDITION_HANDLE"
    class="wf-handle wf-handle-loop"
  />
</template>

<script setup lang="ts">
/**
 * Canvas node. Visual only: selection, run colour and the error dot are
 * derived from props; the inspector owns editing.
 *
 * A separate source handle at the bottom (`loop`) exists so a self-loop can be
 * drawn without covering the outgoing line; Vue Flow requires an explicit
 * handle pair for from === to.
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Handle, Position } from '@vue-flow/core'
import '@/assets/workflow-running.css'
import '@/assets/workflow-status.css'
import { Bot, CheckCircle2, CircleMinus, Lock, MessageCircleQuestion, TerminalSquare, XCircle } from 'lucide-vue-next'
import AgentIcon from '@/components/common/AgentIcon.vue'
import { useAgents } from '@/composables/useAgents'
import { runStatusKey, runStatusTone } from './api'
import type { FlowNodeData } from './graphAdapter'
import { SELF_LOOP_CONDITION_HANDLE } from './graphAdapter'

const props = defineProps<{
  data: FlowNodeData & { compact?: boolean }
  type?: string
  selected?: boolean
  runStatus?: string
  errorText?: string
}>()

const { t } = useI18n()
const { getAgent, getAgentBackend, getAgentName, getAgentAvatar } = useAgents()

const type = computed(() => (props.type === 'workflowNode' ? props.data.type : props.type ?? props.data.type))
// 运行全景图把状态/错误挂在 data 上（Vue Flow 只透传 data/type/selected）。
const status = computed(() => props.runStatus || ((props.data as FlowNodeData & { runStatus?: string })?.runStatus ?? ''))
const errorMessage = computed(() => props.errorText || ((props.data as FlowNodeData & { errorText?: string })?.errorText ?? ''))
const hasError = computed(() => !!errorMessage.value)
// 紧凑模式也挂在 data 上（Vue Flow 只透传 data/type/selected 等固定 props）：
// 运行全景图用它，编辑画布不传，保持原样。
const compact = computed(() => !!props.data?.compact)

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

.wf-node.has-error {
  border-color: var(--color-danger, #d33);
}

.wf-node.is-running {
  border-color: var(--color-warning, #e08a00);
}

.wf-node.is-succeeded {
  border-color: var(--color-success, #2f9e44);
}

.wf-node.is-failed {
  border-color: var(--color-danger, #d33);
}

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

/* 紧凑模式：内边距更小、宽度上限更窄，节点在 fitView 后的缩略尺寸里
   也看得清（不留第二行，也不留空行高度）。宽度上限与 runGraphLayout.ts
   的 RUN_NODE_MAX_WIDTH 对应：列距只有 140，节点再宽就会和下一列叠上。 */
.wf-node--compact {
  max-width: calc(110 * var(--dp));
  padding: calc(4 * var(--dp)) calc(6 * var(--dp));
}

.wf-node-compact-icon {
  flex: none;
}

.wf-node-icon {
  flex: none;
  color: var(--text-muted);
}

.wf-node--script .wf-node-icon {
  color: var(--accent-color);
}

.wf-node-name {
  flex: 1;
  min-width: 0;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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
}

.wf-node-agent-name {
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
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

.wf-node-status[data-tone='bad'] {
  color: var(--color-danger, #d33);
}

.wf-node-badge {
  flex: none;
}

.wf-handle {
  width: calc(9 * var(--dp));
  height: calc(9 * var(--dp));
  background: var(--bg-secondary);
  border: 2px solid var(--accent-color);
}
</style>
