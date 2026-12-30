<template>
  <aside class="wf-snap-panel" data-role="workflow-snapshot-panel">
    <div class="wf-snap-panel-head">
      <span class="wf-snap-panel-title">{{ t('workflow.snapshot.title') }}</span>
      <button
        type="button"
        class="wf-snap-close"
        :title="t('common.close')"
        :aria-label="t('common.close')"
        data-action="workflow-snapshot-close"
        @click="emit('close')"
      >
        <X :size="14" />
      </button>
    </div>
    <div class="wf-snap-panel-body">
      <PanelSkeleton v-if="loading && snapshots.length === 0" variant="list" :rows="4" :meta="true" :label="t('common.loading')" />
      <div v-else-if="error" class="wf-snap-error">{{ t('workflow.snapshot.loadFailed') }}</div>
      <EmptyState
        v-else-if="snapshots.length === 0"
        :icon="History"
        :title="t('workflow.snapshot.empty')"
        :desc="t('workflow.snapshot.emptyDesc')"
        :fill="false"
      />
      <div v-else class="wf-snap-list">
        <!-- 一条 = 一张图（内容相同的多次运行归到一组）；点开看这张图，展开看跑过它的几次运行。 -->
        <div v-for="snap in snapshots" :key="snap.key" class="wf-snap-item" :data-snapshot-key="snap.key">
          <button
            type="button"
            class="wf-snap-item-main"
            data-action="workflow-open-snapshot"
            @click="openSnapshot(snap, snap.runs[0])"
          >
            <span class="wf-snap-item-time">{{ formatRelativeTime(snap.lastUsedAt) }}</span>
            <span class="wf-snap-item-meta">
              {{ t('workflow.list.nodeCount', { n: snap.nodeCount }) }}
              <template v-if="snap.edgeCount"> · {{ t('workflow.list.edgeCount', { n: snap.edgeCount }) }}</template>
              · {{ t('workflow.snapshot.runCount', { n: snap.runCount }) }}
            </span>
            <span class="wf-snap-item-state">
              <span class="wf-snap-dot" :data-tone="runStatusTone(snap.runs[0]?.status || '')"></span>
              {{ t(`workflow.status.${runStatusKey(snap.runs[0]?.status || '')}`) }}
            </span>
          </button>
          <button
            type="button"
            class="wf-snap-expand"
            :aria-expanded="expanded.has(snap.key)"
            :title="t('workflow.snapshot.runsTitle')"
            :aria-label="t('workflow.snapshot.runsTitle')"
            @click="toggle(snap.key)"
          >
            <ChevronDown v-if="!expanded.has(snap.key)" :size="13" />
            <ChevronUp v-else :size="13" />
          </button>
          <div v-if="expanded.has(snap.key)" class="wf-snap-runs">
            <button
              v-for="run in snap.runs"
              :key="run.id"
              type="button"
              class="wf-snap-run"
              data-action="workflow-open-snapshot-run"
              @click="openSnapshot(snap, run)"
            >
              <span class="wf-snap-dot" :data-tone="runStatusTone(run.status)"></span>
              <span class="wf-snap-run-time">{{ formatRelativeTime(run.startedAt) }}</span>
              <span class="wf-snap-run-trigger">{{ triggerLabel(run.trigger) }}</span>
              <span class="wf-snap-run-status">{{ t(`workflow.status.${runStatusKey(run.status)}`) }}</span>
            </button>
          </div>
        </div>
      </div>
    </div>
  </aside>
</template>

<script setup lang="ts">
/**
 * 「历史快照」侧边面板：按内容去重列出这个流程每次运行冻结下来的图。
 *
 * 一条 = 一张图（内容完全相同的运行归到一组，`GET /api/workflows/{id}/snapshots`
 * 用图内容指纹分的组），下面能展开看跑过这张图的几次运行。点任意一条 / 一次运行
 * 都打开只读快照页（图的来源就是那次运行的冻结快照，流程后来删了也还能看）。
 */
import { ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ChevronDown, ChevronUp, History, X } from 'lucide-vue-next'
import EmptyState from '@/components/common/EmptyState.vue'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import { appLog } from '@/utils/appLog'
import { formatRelativeTime } from '@/utils/format'
import {
  listWorkflowSnapshots,
  runStatusKey,
  runStatusTone,
  type SnapshotRun,
  type WorkflowSnapshot,
} from './api'

const props = defineProps<{ workflowId: string }>()
const emit = defineEmits<{
  close: []
  /** 打开某次运行的只读快照页。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
}>()

const { t } = useI18n()
const TAG = 'WorkflowSnapshotPanel'

const loading = ref(true)
const error = ref(false)
const snapshots = ref<WorkflowSnapshot[]>([])
const expanded = ref(new Set<string>())

async function load() {
  loading.value = true
  error.value = false
  try {
    snapshots.value = props.workflowId ? await listWorkflowSnapshots(props.workflowId) : []
  } catch (err) {
    appLog.w(TAG, 'load workflow snapshots failed', err)
    error.value = true
  } finally {
    loading.value = false
  }
}

watch(() => props.workflowId, () => { void load() }, { immediate: true })

function toggle(key: string) {
  const next = new Set(expanded.value)
  if (next.has(key)) next.delete(key)
  else next.add(key)
  expanded.value = next
}

function openSnapshot(snap: WorkflowSnapshot, run: SnapshotRun | undefined) {
  if (!run?.id) return
  emit('open-snapshot', { runId: run.id, workflowId: props.workflowId })
  void snap
}

function triggerLabel(trigger: string): string {
  return trigger === 'cron' ? t('workflow.snapshot.triggerCron') : t('workflow.snapshot.triggerManual')
}
</script>

<style scoped>
.wf-snap-panel {
  position: absolute;
  top: 0;
  right: 0;
  bottom: 0;
  z-index: 5;
  width: min(calc(300 * var(--dp)), 92%);
  display: flex;
  flex-direction: column;
  background: var(--bg-secondary);
  border-left: 1px solid var(--border-color);
  box-shadow: -4px 0 16px rgba(0, 0, 0, 0.12);
}

.wf-snap-panel-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border-bottom: 1px solid var(--border-color);
  flex: none;
}

.wf-snap-panel-title {
  font-size: var(--font-size-sm);
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
  flex: 1;
  min-width: 0;
}

.wf-snap-close {
  flex: none;
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
  padding: 2px;
  display: inline-flex;
  align-items: center;
}

.wf-snap-panel-body {
  flex: 1;
  min-height: 0;
  overflow-y: auto;
  padding: var(--space-2);
}

.wf-snap-error {
  padding: var(--space-4);
  font-size: var(--font-size-xs);
  color: var(--color-danger, #d33);
}

.wf-snap-list {
  display: flex;
  flex-direction: column;
  gap: var(--space-2);
}

.wf-snap-item {
  display: grid;
  grid-template-columns: 1fr auto;
  align-items: start;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  overflow: hidden;
}

.wf-snap-item-main {
  display: flex;
  flex-direction: column;
  align-items: flex-start;
  gap: 2px;
  padding: var(--space-2) var(--space-3);
  border: none;
  background: none;
  color: inherit;
  text-align: left;
  cursor: pointer;
  min-width: 0;
}

.wf-snap-item-main:hover {
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
}

.wf-snap-item-time {
  font-size: var(--font-size-sm);
  color: var(--text-primary);
}

.wf-snap-item-meta {
  font-size: calc(10 * var(--dp));
  color: var(--text-muted);
}

.wf-snap-item-state {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  font-size: calc(10 * var(--dp));
  color: var(--text-secondary);
}

.wf-snap-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
  flex: none;
}

.wf-snap-dot[data-tone='running'],
.wf-snap-dot[data-tone='waiting'] {
  background: var(--color-warning, #e08a00);
}

.wf-snap-dot[data-tone='ok'] {
  background: var(--color-success, #2f9e44);
}

.wf-snap-dot[data-tone='bad'] {
  background: var(--color-danger, #d33);
}

.wf-snap-expand {
  border: none;
  background: none;
  color: var(--text-muted);
  cursor: pointer;
  padding: var(--space-2);
  display: inline-flex;
  align-items: center;
}

.wf-snap-expand:hover {
  color: var(--text-primary);
}

.wf-snap-runs {
  grid-column: 1 / -1;
  border-top: 1px solid var(--border-color);
  display: flex;
  flex-direction: column;
}

.wf-snap-run {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  padding: var(--space-2) var(--space-3);
  border: none;
  border-top: 1px solid var(--border-color);
  background: none;
  color: inherit;
  text-align: left;
  cursor: pointer;
  font-size: calc(10 * var(--dp));
}

.wf-snap-run:first-child {
  border-top: none;
}

.wf-snap-run:hover {
  background: color-mix(in srgb, var(--text-primary) 8%, transparent);
}

.wf-snap-run-time {
  color: var(--text-secondary);
}

.wf-snap-run-trigger,
.wf-snap-run-status {
  color: var(--text-muted);
}

.wf-snap-run-status {
  margin-left: auto;
}
</style>
