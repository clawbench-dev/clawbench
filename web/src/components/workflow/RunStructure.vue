<template>
  <div class="wf-structure">
    <div class="wf-structure-head">
      <div class="wf-structure-status">
        <span class="wf-status-dot" :data-tone="runStatusTone(run.status)"></span>
        <span class="wf-structure-status-text">{{ t(`workflow.status.${runStatusKey(run.status)}`) }}</span>
        <span v-if="run.currentNode" class="wf-structure-current">· {{ run.currentNode }}</span>
      </div>
      <div class="wf-structure-actions">
        <button v-if="showCancel" class="wf-structure-btn" data-action="workflow-run-cancel" @click="cancel">
          {{ t('workflow.run.cancel') }}
        </button>
        <button v-if="showResume" class="wf-structure-btn wf-structure-btn-primary" data-action="workflow-run-resume" @click="resume">
          {{ t('workflow.run.resume') }}
        </button>
        <button class="wf-structure-btn" @click="$emit('close')">{{ t('common.back') }}</button>
      </div>
    </div>

    <div class="wf-structure-progress">
      <div class="wf-progress-bar">
        <div
          class="wf-progress-fill"
          :class="{ indeterminate: active }"
          :style="active ? {} : { width: percent + '%' }"
        ></div>
      </div>
      <span class="wf-progress-text">{{ progress.done }}/{{ progress.total }}</span>
    </div>

    <div class="wf-structure-breakdown">
      {{ t('workflow.run.breakdown', { ok: okCount, skipped: progress.skipped, failed: progress.failed, pending: progress.pending }) }}
    </div>

    <div v-if="run.error" class="wf-structure-error">{{ run.error }}</div>

    <div class="wf-structure-list">
      <div v-for="row in rows" :key="row.nodeId" class="wf-structure-row" :data-status="row.status">
        <span class="wf-status-dot" :data-tone="runStatusTone(row.status)"></span>
        <div class="wf-structure-row-main">
          <div class="wf-structure-row-title">
            <span class="wf-structure-row-name">{{ row.name }}</span>
            <span v-if="row.iteration > 0" class="wf-structure-round">{{ t('workflow.run.round', { n: row.iteration }) }}</span>
            <span class="wf-structure-row-status">{{ t(`workflow.status.${runStatusKey(row.status)}`) }}</span>
          </div>
          <div class="wf-structure-row-meta">
            <span v-if="row.agentId">{{ row.agentId }}</span>
            <span v-if="row.durationMs > 0">{{ formatDuration(row.durationMs) }}</span>
            <span v-if="row.attempt > 0">{{ t('workflow.run.attempt', { n: row.attempt }) }}</span>
          </div>
          <div v-if="row.output" class="wf-structure-row-output">{{ truncate(row.output) }}</div>
          <div v-if="row.error" class="wf-structure-row-error">{{ truncate(row.error) }}</div>
        </div>
        <div class="wf-structure-row-actions">
          <button
            v-if="canRetry(row.status)"
            class="wf-structure-btn wf-structure-btn-small"
            :title="t('workflow.run.retryHint')"
            @click="retry(row.nodeId)"
          >
            {{ t('workflow.run.retry') }}
          </button>
        </div>
      </div>
    </div>

    <p v-if="showRetryHint" class="wf-structure-hint">{{ t('workflow.run.retryHint') }}</p>
  </div>
</template>

<script setup lang="ts">
/**
 * 结构视图（辅助）：时间线，每个节点一行。
 *
 * 数据来自 `workflow_runs` 的节点记录，由 useRunPolling 静默刷新——这里不
 * 参与消息流，只看结构。重跑按钮旁必带一句「会重新执行这一步；已写入的文件
 * 不回滚」（spec 12.7 吸收 #8：说明放按钮旁，不弹窗）。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { appLog } from '@/utils/appLog'
import { formatDuration } from '@/utils/format'
import {
  cancelRun,
  computeProgress,
  resumeRun,
  retryNode as apiRetryNode,
  runStatusKey,
  runStatusTone,
  type NodeStatus,
  type RunNode,
  type WorkflowRun,
} from './api'

const props = defineProps<{
  run: WorkflowRun
  /** 运行是否还在动（决定进度条动画与取消按钮）。 */
  active: boolean
}>()

const emit = defineEmits<{
  close: []
  refresh: []
}>()

const { t } = useI18n()
const TAG = 'RunStructure'

interface Row {
  nodeId: string
  name: string
  agentId: string
  status: NodeStatus
  iteration: number
  attempt: number
  durationMs: number
  output: string
  error: string
}

const progress = computed(() => computeProgress(props.run))
const okCount = computed(() => Math.max(0, progress.value.done - progress.value.skipped - progress.value.failed))
const percent = computed(() => (progress.value.total ? Math.round((progress.value.done / progress.value.total) * 100) : 0))

const showCancel = computed(() => props.active)
const showResume = computed(() => props.run.status === 'interrupted')
const showRetryHint = computed(() => rows.value.some((r) => canRetry(r.status)))

/** 每个节点取最新一次执行（iteration 大者优先，其次 execSeq）。 */
const rows = computed<Row[]>(() => {
  const latest = new Map<string, RunNode>()
  for (const n of props.run.nodes ?? []) {
    const prev = latest.get(n.nodeId)
    if (!prev || n.iteration > prev.iteration || (n.iteration === prev.iteration && n.execSeq >= prev.execSeq)) {
      latest.set(n.nodeId, n)
    }
  }
  return [...latest.values()].map((n) => ({
    nodeId: n.nodeId,
    name: n.nodeName || n.nodeId,
    agentId: n.agentId,
    status: n.status,
    iteration: n.iteration,
    attempt: n.attempt,
    durationMs: n.startedAt && n.finishedAt ? new Date(n.finishedAt).getTime() - new Date(n.startedAt).getTime() : 0,
    output: n.output || '',
    error: n.error || '',
  }))
})

function canRetry(status: NodeStatus): boolean {
  return status === 'succeeded' || status === 'failed' || status === 'stale'
}

function truncate(text: string, max = 200): string {
  const oneLine = text.replace(/\s+/g, ' ').trim()
  return oneLine.length > max ? oneLine.slice(0, max) + '…' : oneLine
}

async function cancel() {
  try {
    await cancelRun(props.run.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'cancel failed', err)
  }
}

async function resume() {
  try {
    await resumeRun(props.run.id)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'resume failed', err)
  }
}

async function retry(nodeId: string) {
  try {
    await apiRetryNode(props.run.id, nodeId)
    emit('refresh')
  } catch (err) {
    appLog.w(TAG, 'retry node failed', err)
  }
}
</script>

<style scoped>
.wf-structure {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
  padding: var(--space-3) var(--space-4);
  height: 100%;
  overflow-y: auto;
}

.wf-structure-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-structure-status {
  display: flex;
  align-items: center;
  gap: 5px;
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  min-width: 0;
}

.wf-structure-current {
  color: var(--text-muted);
  font-weight: normal;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-structure-actions {
  display: flex;
  gap: var(--space-2);
  margin-left: auto;
}

.wf-structure-btn {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: 2px var(--space-3);
  cursor: pointer;
}

.wf-structure-btn-primary {
  background: var(--accent-color);
  border-color: var(--accent-color);
  color: #fff;
}

.wf-structure-btn-small {
  font-size: calc(10 * var(--dp));
  padding: 0 5px;
}

.wf-status-dot {
  flex: none;
  width: calc(8 * var(--dp));
  height: calc(8 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
}

.wf-status-dot[data-tone='running'],
.wf-status-dot[data-tone='waiting'] {
  background: var(--color-warning, #e08a00);
}

.wf-status-dot[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-status-dot[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-status-dot[data-tone='muted'] {
  background: var(--border-strong, #999);
}

.wf-structure-progress {
  display: flex;
  align-items: center;
  gap: var(--space-2);
}

.wf-progress-bar {
  flex: 1;
  height: calc(4 * var(--dp));
  border-radius: var(--radius-full);
  background: var(--bg-hover);
  overflow: hidden;
  position: relative;
}

.wf-progress-fill {
  height: 100%;
  background: var(--accent-color);
  transition: width var(--duration-slow);
}

.wf-progress-fill.indeterminate {
  width: 35%;
  animation: wf-indeterminate 1.4s ease-in-out infinite;
}

@keyframes wf-indeterminate {
  0% {
    transform: translateX(-100%);
  }
  100% {
    transform: translateX(300%);
  }
}

@media (prefers-reduced-motion: reduce) {
  .wf-progress-fill.indeterminate {
    animation: none;
    width: 100%;
    opacity: 0.4;
  }
}

.wf-progress-text {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
  flex: none;
}

.wf-structure-breakdown {
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

.wf-structure-error {
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
  background: var(--bg-secondary);
  border: 1px solid var(--color-danger, #d33);
  border-radius: var(--radius-sm);
  padding: var(--space-2) var(--space-3);
}

.wf-structure-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-1);
  margin-top: var(--space-1);
}

.wf-structure-row {
  display: flex;
  gap: var(--space-2);
  padding: var(--space-2);
  border-radius: var(--radius-sm);
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
}

.wf-structure-row[data-status='skipped'] {
  opacity: 0.65;
}

.wf-structure-row[data-status='stale'] {
  opacity: 0.5;
}

.wf-structure-row-main {
  flex: 1;
  min-width: 0;
}

.wf-structure-row-title {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  min-width: 0;
}

.wf-structure-row-name {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
  font-weight: var(--font-weight-medium);
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}

.wf-structure-round,
.wf-structure-row-status {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  flex: none;
}

.wf-structure-row-meta {
  display: flex;
  gap: var(--space-2);
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
  margin-top: 1px;
}

.wf-structure-row-output {
  margin-top: 3px;
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  line-height: 1.45;
}

.wf-structure-row-error {
  margin-top: 3px;
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
}

.wf-structure-row-actions {
  flex: none;
  display: flex;
  align-items: flex-start;
}

.wf-structure-hint {
  margin: 0;
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}
</style>
