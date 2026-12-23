<template>
  <div class="wf-run-panel">
    <!-- 吸顶状态条（非运行会话不显示，见 enabled） -->
    <div v-if="enabled" class="wf-run-statusbar" data-role="workflow-statusbar" :data-tone="runStatusTone(status)">
      <template v-if="nodeChat">
        <button class="wf-run-node-back" data-action="workflow-node-back" @click="$emit('close-node')">
          <ArrowLeft :size="13" />
          <span>{{ t('workflow.run.backToOverview') }}</span>
        </button>
        <span class="wf-run-status-text">{{ t('workflow.run.chattingWith', { name: nodeChat.name }) }}</span>
        <select
          v-if="nodeChat.rounds && nodeChat.rounds.length > 1"
          class="wf-run-round-select"
          data-role="workflow-node-round"
          :value="nodeChat.sessionId"
          @change="onRoundChange"
        >
          <option v-for="r in nodeChat.rounds" :key="r.sessionId" :value="r.sessionId">
            {{ t('workflow.run.round', { n: r.iteration + 1 }) }}
          </option>
        </select>
      </template>
      <template v-else>
        <span class="wf-run-dot" :class="{ pulse: isWaiting }"></span>
        <span class="wf-run-status-text">{{ statusLabel }}</span>
        <template v-if="run">
          <span class="wf-run-meta">· {{ t('workflow.run.steps', { done: progress.done, total: progress.total }) }}</span>
          <span v-if="run.round > 0" class="wf-run-meta">· {{ t('workflow.run.round', { n: run.round + 1 }) }}</span>
          <span v-if="progress.skipped > 0" class="wf-run-meta">· {{ t('workflow.run.skippedCount', { n: progress.skipped }) }}</span>
        </template>
        <span v-else-if="loading" class="wf-run-meta">· {{ t('common.loading') }}</span>
      </template>
    </div>

    <!-- 默认视图：节点图全景；点节点后才进入该节点的会话（下面 v-else 的插槽）。 -->
    <template v-if="enabled && !nodeChat">
      <RunStructure
        v-if="run"
        class="wf-run-structure"
        :run="run"
        :active="isActive && run.status !== 'paused'"
        @refresh="reload"
        @open-node="onOpenNode"
      />
      <div v-else class="wf-run-overview-empty">{{ resolveError ? t('workflow.run.loadFailed') : t('workflow.run.loading') }}</div>
    </template>
    <div v-else class="wf-run-main">
      <slot />
    </div>

    <!-- 底部：状态提示 + 始终可用的停止 / 继续入口 -->
    <div v-if="enabled" class="wf-run-footer" data-role="workflow-run-footer">
      <template v-if="waitingHint">
        <MessageCircleQuestion v-if="isWaiting" :size="14" class="wf-run-footer-icon" />
        <span class="wf-run-footer-text">{{ waitingHint }}</span>
      </template>
      <template v-else-if="run && run.status === 'paused'">
        <span class="wf-run-footer-text">{{ t('workflow.run.pausedHint') }}</span>
      </template>
      <template v-else-if="run && isActive">
        <LoadingIndicator size="sm" inline />
        <span class="wf-run-footer-text">{{ t('workflow.run.working') }}</span>
      </template>
      <template v-else-if="run && run.status === 'interrupted'">
        <AlertTriangle :size="14" class="wf-run-footer-icon" />
        <span class="wf-run-footer-text">{{ t('workflow.run.interruptedHint') }}</span>
      </template>
      <template v-else-if="run">
        <span class="wf-run-footer-text">{{ endText }}</span>
      </template>
      <template v-else>
        <span class="wf-run-footer-text">{{ t('workflow.run.noRun') }}</span>
      </template>
      <button
        v-if="showContinue"
        class="wf-run-footer-btn wf-run-footer-btn-primary"
        data-action="workflow-run-resume"
        @click="resume"
      >{{ t('workflow.run.resume') }}</button>
      <button
        v-if="showStop"
        class="wf-run-footer-btn wf-run-footer-btn-stop"
        data-action="workflow-run-pause"
        @click="pause"
      >{{ t('workflow.run.pause') }}</button>
    </div>
  </div>
</template>

<script setup lang="ts">
/**
 * 运行会话面板（规格 12.6）。
 *
 * 挂载位置：ChatPanelContent 在 `session_type === 'workflow'` 时用它包住消息
 * 列表，并通过默认插槽把现有的消息区放进来。节点发言靠 speaker（节点会话
 * id）归属，由 App.vue 注入的 `resolveWorkflowSpeaker` 解析——这里不碰消息渲染。
 *
 * 本组件只负责三件事：
 *  - 吸顶状态条（进度、等待状态、结构视图入口）
 *  - 结构视图（RunStructure，静默轮询）
 *  - 底部「输入框位置」的提示：工作流会话不能打字，能做的交互都在卡片上
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { AlertTriangle, ArrowLeft, MessageCircleQuestion } from 'lucide-vue-next'
import LoadingIndicator from '@/components/common/LoadingIndicator.vue'
import { appLog } from '@/utils/appLog'
import { store } from '@/stores/app'
import RunStructure from './RunStructure.vue'
import { setWorkflowSpeakerRuns } from './speakers'
import { useRunPolling } from './useRunPolling'
import {
  computeProgress,
  getRunBySession,
  isActiveRun,
  pauseRun,
  resumeRun,
  runStatusKey,
  runStatusTone,
  type WorkflowRun,
} from './api'

const props = defineProps<{
  /** 运行会话 id（= 当前会话）。 */
  sessionId: string
  /** 面板是否可见；不可见时不轮询。 */
  active?: boolean
  /**
   * 这个会话是不是工作流运行。
   *
   * 消息列表是这里的默认插槽，所以组件必须**始终**渲染（不能在外面 v-if），
   * 否则普通单聊/群聊会连消息一起消失。不是运行会话时只透传插槽，状态条、
   * 底部提示、轮询全部关掉。
   */
  enabled?: boolean
  /** 当前选中的节点会话（为空表示看整条运行）。 */
  nodeChat?: {
    nodeId: string
    name: string
    sessionId: string
    iteration: number
    rounds: Array<{ iteration: number; sessionId: string; status?: string }>
  } | null
}>()

/**
 * 状态变了让宿主重拉一次消息。
 *
 * 工作流的时间线消息（节点气泡、确认卡、系统行）由后端写库 + WS 广播；刚
 * `switchSession` 过来的那一小段订阅还没建好，事件会被 hub 以 no_subscribers
 * 丢掉。只靠 WS 的话卡片会「有时出现、有时要切走再切回」；状态变化是一次
 * 可靠的轮询结果，用它兜底重放历史。
 */
const emit = defineEmits<{
  'refresh-history': []
  'waiting-change': [boolean]
  'open-node': [payload: { nodeId: string; name: string }]
  'select-round': [sessionId: string]
  'close-node': []
  'run-change': [run: WorkflowRun | null]
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunPanel'

const runId = ref<string | null>(null)
const resolveError = ref(false)

/** 先用 sessionId 换 runId；换到后交给轮询按 runId 拉详情。 */
async function resolveRun(sessionId: string) {
  runId.value = null
  resolveError.value = false
  if (!props.enabled || !sessionId) return
  try {
    const found = await getRunBySession(sessionId)
    runId.value = found?.id ?? null
  } catch (err) {
    appLog.w(TAG, 'resolve run by session failed', err)
    resolveError.value = true
  }
}

watch(
  [() => props.sessionId, () => props.enabled],
  ([sid]) => {
    void resolveRun(sid)
  },
  { immediate: true },
)

// 轮询只在「面板可见 + 拿到 runId」时跑；结构视图也要它，所以不按视图切换 gate。
const pollEnabled = computed(() => props.active !== false && !!runId.value)
const { run, loading, reload } = useRunPolling(runId, pollEnabled)

/** 正在等用户回答（入口澄清 / 提问）。宿主据此决定是否放出输入框。 */
const waitingInput = computed(() => run.value?.status === 'waiting_input')
watch(waitingInput, (v) => emit('waiting-change', v), { immediate: true })

// 把 run 详情里的节点记录交给发言人缓存：运行会话里所有消息的 speaker 都是
// 节点会话 id，只有这张表能把它们翻成节点名 + 智能体（见 speakers.ts）。
watch(
  run,
  (r) => {
    if (r && props.sessionId) setWorkflowSpeakerRuns(props.sessionId, r)
    emit('run-change', r ?? null)
  },
  { immediate: true },
)

// 运行状态一变就让会话列表行刷新进度。列表只在 store.sessionListVersion
// 变化时重拉（WS 生命周期事件走的就是这条路），工作流的进度变化没有对应的
// WS 事件，这里补一个同式的信号，不另起一套事件通道。
watch(
  () => run.value?.status,
  (status, prev) => {
    if (status === prev) return
    store.state.sessionListVersion++
    // running / pending 不重放：那一小段还在实时流里，重拉会把正在输出的气泡
    // 换成快照。等待态与终态才需要（第一次拿到就已经是等待态也要，这正是
    // 「切过来时订阅还没建好、卡片事件被丢」的那个窗口）。
    if (status === 'running' || status === 'pending') return
    emit('refresh-history')
  },
)

const status = computed(() => run.value?.status ?? 'pending')
const progress = computed(() => (run.value ? computeProgress(run.value) : { total: 0, done: 0, skipped: 0, failed: 0, pending: 0 }))
const isActive = computed(() => (run.value ? isActiveRun(run.value.status) : false))
const isWaiting = computed(() => run.value?.status === 'waiting_input' || run.value?.status === 'waiting_approval')
const showContinue = computed(() => run.value?.status === 'paused' || run.value?.status === 'interrupted')
const showStop = computed(() => !!run.value && (['pending', 'running', 'waiting_input', 'waiting_approval'].includes(run.value.status) || (run.value.status === 'paused' && !!props.nodeChat)))

const statusLabel = computed(() => {
  if (!run.value) return resolveError.value ? t('workflow.run.loadFailed') : t('workflow.run.loading')
  return t(`workflow.status.${runStatusKey(run.value.status)}`)
})

/**
 * 等待提示：说明卡在哪一步、要怎么继续。
 * 提问/确认卡片本身由消息内容渲染（P3/P5 再接交互），这里只说明入口。
 */
const waitingHint = computed(() => {
  const r = run.value
  if (!r) return ''
  if (r.status === 'waiting_input') {
    if (!props.nodeChat) {
      return r.currentNode
        ? t('workflow.run.waitingInputOverview', { node: r.currentNode })
        : t('workflow.run.waitingInputOverviewNoNode')
    }
    return r.currentNode
      ? t('workflow.run.waitingInputAt', { node: r.currentNode })
      : t('workflow.run.waitingInput')
  }
  if (r.status === 'waiting_approval') {
    if (!props.nodeChat) {
      return r.currentNode
        ? t('workflow.run.waitingApprovalOverview', { node: r.currentNode })
        : t('workflow.run.waitingApprovalOverviewNoNode')
    }
    return r.currentNode
      ? t('workflow.run.waitingApprovalAt', { node: r.currentNode })
      : t('workflow.run.waitingApproval')
  }
  return ''
})

const endText = computed(() => {
  const r = run.value
  if (!r) return ''
  switch (r.status) {
    case 'succeeded':
      return t('workflow.run.finished', { done: r.doneNodes, skipped: r.skippedNodes })
    case 'failed':
      return r.error ? t('workflow.run.failedWith', { error: r.error }) : t('workflow.run.failed')
    case 'cancelled':
      return t('workflow.run.cancelled')
    default:
      return ''
  }
})

async function resume() {
  const r = run.value
  if (!r) return
  try {
    await resumeRun(r.id)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'resume failed', err)
  }
}

async function pause() {
  const r = run.value
  if (!r) return
  try {
    await pauseRun(r.id)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'pause failed', err)
  }
}

function onOpenNode(payload: { nodeId: string; name: string }) {
  emit('open-node', payload)
}

function onRoundChange(e: Event) {
  emit('select-round', (e.target as HTMLSelectElement).value)
}

/**
 * 提问卡片的答案要喂回"正在等回答的那个节点"：组件只知道自己的 run，
 * 对外给出 { runId, nodeId } 即可。不在等待时返回 null（宿主就会走普通发送）。
 */
function waitingAnswerTarget(): { runId: string; nodeId: string } | null {
  const r = run.value
  if (!r || r.status !== 'waiting_input') return null
  const waiting = (r.nodes ?? []).find((n) => n.status === 'waiting_input')
  if (!waiting) return null
  return { runId: r.id, nodeId: waiting.nodeId }
}

defineExpose({ run, reload, waitingAnswerTarget })
</script>

<style scoped>
.wf-run-panel {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}

.wf-run-statusbar {
  position: sticky;
  top: 0;
  z-index: 4;
  display: flex;
  align-items: center;
  gap: 5px;
  flex: none;
  padding: var(--space-2) var(--space-4);
  background: var(--bg-secondary);
  border-bottom: 1px solid var(--border-color);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
  min-width: 0;
}

.wf-run-dot {
  width: calc(7 * var(--dp));
  height: calc(7 * var(--dp));
  border-radius: 50%;
  background: var(--text-muted);
  flex: none;
}

.wf-run-statusbar[data-tone='running'] .wf-run-dot,
.wf-run-statusbar[data-tone='waiting'] .wf-run-dot {
  background: var(--color-warning, #e08a00);
}

.wf-run-statusbar[data-tone='waiting'] .wf-run-dot.pulse {
  animation: wf-pulse 1.2s ease-in-out infinite;
}

.wf-run-statusbar[data-tone='ok'] .wf-run-dot {
  background: var(--color-success, #2f9e44);
}

.wf-run-statusbar[data-tone='bad'] .wf-run-dot {
  background: var(--color-danger, #d33);
}

@keyframes wf-pulse {
  50% {
    opacity: 0.35;
  }
}

@media (prefers-reduced-motion: reduce) {
  .wf-run-statusbar[data-tone='waiting'] .wf-run-dot.pulse {
    animation: none;
  }
}

.wf-run-status-text {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-run-statusbar[data-tone='running'] .wf-run-status-text,
.wf-run-statusbar[data-tone='waiting'] .wf-run-status-text {
  color: var(--color-warning, #e08a00);
}

.wf-run-statusbar[data-tone='ok'] .wf-run-status-text {
  color: var(--color-success, #2f9e44);
}

.wf-run-statusbar[data-tone='bad'] .wf-run-status-text {
  color: var(--color-danger, #d33);
}

.wf-run-meta {
  white-space: nowrap;
}

.wf-run-structure-btn {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  margin-left: auto;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
  flex: none;
}

.wf-run-main {
  flex: 1;
  min-height: 0;
  display: flex;
  flex-direction: column;
}

.wf-run-structure {
  flex: 1;
  min-height: 0;
}

.wf-run-overview-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

.wf-run-footer {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
  /* The footer occupies the composer's slot in run sessions (the overview has
     no input box), so its content must share the composer's gutter: on a wide
     pane the message column and the composer island are centred on the reading
     measure, and a full-bleed strip put its hint text at the pane's left edge
     and the stop button at the right edge — both floating outside the content
     column (reported as a wide-screen mismatch). The token floors at
     --space-4, the inset this footer always had, so narrow panes are
     unchanged. Guarded by chatContentMeasure.css.test.ts. */
  padding: var(--space-3) var(--chat-content-gutter);
  border-top: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-muted);
  font-size: var(--font-size-xs);
  min-height: calc(30 * var(--dp));
}

.wf-run-footer-icon {
  flex: none;
  color: var(--color-warning, #e08a00);
}

.wf-run-footer-text {
  color: var(--text-secondary);
}

.wf-run-round-select {
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-primary);
  color: var(--text-primary);
  font-size: var(--font-size-xs);
  padding: 1px 4px;
}

.wf-run-node-back {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
  flex: none;
}

.wf-run-footer-btn-stop {
  margin-left: auto;
  border-color: var(--color-danger, #d33);
  background: transparent;
  color: var(--color-danger, #d33);
}

.wf-run-footer-btn-primary {
  margin-left: auto;
  border-color: var(--accent-color);
  background: var(--accent-color);
  color: #fff;
}

.wf-run-footer-btn {
  margin-left: auto;
  border: 1px solid var(--accent-color);
  background: var(--accent-color);
  color: #fff;
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 2px var(--space-3);
  cursor: pointer;
}
</style>
