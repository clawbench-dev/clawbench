<template>
  <div class="wf-run-panel">
    <!-- 吸顶状态条（非运行会话不显示，见 enabled）。
         运行级的东西都在这里：状态、进度、无人值守开关、暂停 / 继续 / 取消。
         进节点视图后只剩「返回全景 + 正在与谁对话 + 查看提示词」——整条运行的
         控制不进节点会话。 -->
    <div v-if="enabled" class="wf-run-statusbar" data-role="workflow-statusbar" :data-tone="runStatusTone(status)">
      <template v-if="nodeChat">
        <button class="wf-run-node-back" data-action="workflow-node-back" @click="$emit('close-node')">
          <ArrowLeft :size="13" />
          <span>{{ t('workflow.run.backToOverview') }}</span>
        </button>
        <span class="wf-run-status-text">{{ t('workflow.run.chattingWith', { name: nodeChat.name }) }}</span>
        <!-- 这个节点跑过多次：一次执行一条会话，这里能切到别的几次执行去。 -->
        <MenuSelect
          v-if="execOptions.length > 1"
          class="wf-run-exec-select"
          data-role="workflow-node-exec"
          :model-value="nodeChat.execId || ''"
          :options="execOptions"
          :match-trigger-width="false"
          :placeholder="t('workflow.run.pickExecution')"
          @update:model-value="(v: unknown) => $emit('pick-execution', String(v))"
        />
        <span v-else-if="currentExec" class="wf-run-exec-meta">{{ executionLabel(currentExec) }}</span>
        <button
          v-if="promptRows.length"
          class="wf-run-prompt-toggle"
          data-action="workflow-node-prompt"
          @click="showPrompt = !showPrompt"
        >
          {{ showPrompt ? t('workflow.run.hidePrompt') : t('workflow.run.showPrompt') }}
        </button>
      </template>
      <template v-else>
        <span class="wf-run-dot" :class="{ pulse: isWaiting }"></span>
        <span class="wf-run-status-text">{{ statusLabel }}</span>
        <template v-if="run">
          <span v-if="run.round > 0" class="wf-run-meta">· {{ t('workflow.run.round', { n: run.round + 1 }) }}</span>
          <span v-if="run.currentNode" class="wf-run-meta">· {{ run.currentNode }}</span>
          <span class="wf-run-meta wf-run-breakdown">· {{ breakdownText }}</span>
        </template>
        <span v-else-if="loading" class="wf-run-meta">· {{ t('common.loading') }}</span>
        <!-- 等待 / 暂停 / 中断的说明：卡在哪一步、要怎么办。原来在底部操作栏里的
             那一句，搬到这里（底部整条删掉）。 -->
        <span v-if="waitingHint" class="wf-run-meta wf-run-hint" data-role="workflow-run-hint">{{ waitingHint }}</span>
        <!-- 无人值守 / 交互式：只管这一次运行。交互模式下每次流转前会停下来等
             用户确认；打开无人值守后审批自动通过、不再提问、流转不确认。 -->
        <button
          v-if="run"
          type="button"
          class="wf-run-mode-toggle"
          :class="{ 'is-on': unattended }"
          data-action="workflow-unattended"
          :aria-pressed="unattended"
          :disabled="modeBusy || !canToggleMode"
          :title="unattended ? t('workflow.run.switchToInteractiveHint') : t('workflow.run.switchToUnattendedHint')"
          :aria-label="unattended ? t('workflow.run.unattended') : t('workflow.run.interactive')"
          @click="toggleUnattended"
        >
          {{ unattended ? t('workflow.run.unattended') : t('workflow.run.interactive') }}
        </button>
        <!-- 暂停 / 继续 / 取消：整条运行的控制。三颗都在这里，底部不再有操作栏。 -->
        <span v-if="run" class="wf-run-controls">
          <button
            v-if="showResume"
            type="button"
            class="wf-run-ctl-btn is-primary"
            data-action="workflow-run-resume"
            :disabled="ctlBusy"
            @click="doResume"
          >{{ t('workflow.run.resume') }}</button>
          <button
            v-if="showPause"
            type="button"
            class="wf-run-ctl-btn"
            data-action="workflow-run-pause"
            :disabled="ctlBusy"
            @click="doPause"
          >{{ t('workflow.run.pause') }}</button>
          <button
            v-if="showCancel"
            type="button"
            class="wf-run-ctl-btn is-danger"
            data-action="workflow-run-cancel"
            :disabled="ctlBusy"
            @click="doCancel"
          >{{ t('workflow.run.cancel') }}</button>
        </span>
      </template>
    </div>

    <!-- 节点会话里「系统到底喂了什么」：按轮次列出每轮实际发出的提示词（可复制）。 -->
    <div v-if="enabled && nodeChat && showPrompt && promptRows.length" class="wf-run-prompts" data-role="workflow-node-prompts">
      <div v-for="row in promptRows" :key="row.key" class="wf-run-prompt">
        <div class="wf-run-prompt-head">
          <span class="wf-run-prompt-round">
            {{ t('workflow.run.promptRound', { round: row.iteration + 1, seq: row.execSeq + 1 }) }}
          </span>
          <span class="wf-run-prompt-status">{{ t(`workflow.status.${runStatusKey(row.status)}`) }}</span>
          <button
            v-if="row.inputPrompt"
            class="wf-run-prompt-copy"
            data-action="workflow-node-prompt-copy"
            @click="copyPrompt(row)"
          >
            {{ copiedKey === row.key ? t('workflow.run.promptCopied') : t('workflow.run.promptCopy') }}
          </button>
        </div>
        <pre v-if="row.inputPrompt" class="wf-run-prompt-body">{{ row.inputPrompt }}</pre>
        <div v-else class="wf-run-prompt-empty">{{ t('workflow.run.promptEmpty') }}</div>
      </div>
    </div>

    <!-- 默认视图：节点图全景；点节点后才进入该节点的会话（下面 v-else 的插槽）。 -->
    <template v-if="enabled && !nodeChat">
      <RunStructure
        v-if="run"
        class="wf-run-structure"
        :run="run"
        @refresh="reload"
        @open-node="onOpenNode"
        @open-snapshot="(p) => emit('open-snapshot', p)"
      />
      <div v-else class="wf-run-overview-empty">{{ resolveError ? t('workflow.run.loadFailed') : t('workflow.run.loading') }}</div>
    </template>
    <div v-else class="wf-run-main">
      <slot />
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
 * 本组件只负责两件事：
 *  - 吸顶状态条：状态、进度、轮次、当前节点与成功/跳过/失败/待执行明细的唯一出处
 *  - 结构视图（RunStructure，静默轮询）
 *
 * 底部操作栏（会话列表入口、等待/暂停提示、停止 / 继续 / 取消运行按钮）是
 * 独立的 WorkflowRunFooter，由宿主挂在输入框下面。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft } from 'lucide-vue-next'
import { appLog } from '@/utils/appLog'
import { copyText } from '@/utils/clipboard'
import { store } from '@/stores/app'
import MenuSelect from '@/components/common/MenuSelect.vue'
import RunStructure from './RunStructure.vue'
import { setWorkflowSpeakerRuns } from './speakers'
import { useRunPolling } from './useRunPolling'
import {
  cancelRun,
  computeProgress,
  getRunBySession,
  pauseRun,
  resumeRun,
  runStatusKey,
  runStatusTone,
  setRunUnattended,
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
  /** 当前选中的那次执行（为空表示看整条运行的时序列表）。 */
  nodeChat?: {
    nodeId: string
    name: string
    /** 那次执行那行 workflow_run_nodes 的 id（定位会话与确认卡）。 */
    execId?: string
    /** 那次执行的节点会话 id（消息的 speaker）。 */
    sessionId?: string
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
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  /** 查看这次运行冻结的工作流快照（只读画布页）。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
  'close-node': []
  /** 在节点视图顶部切到该节点的另一次执行。 */
  'pick-execution': [execId: string]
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

/** 提示词面板展开状态（只在节点会话视图里有意义）。 */
const showPrompt = ref(false)
/** 刚复制过的那一行（按钮文字短暂变成「已复制」）。 */
const copiedKey = ref('')

/** 该节点在本运行里的全部执行记录（按实际发生的先后，服务端已排好序）。 */
const promptRows = computed(() => {
  const nodeId = props.nodeChat?.nodeId
  const nodes = run.value?.nodes ?? []
  if (!nodeId) return []
  return nodes
    .filter((n) => n.nodeId === nodeId)
    .map((n) => ({ ...n, key: n.id || `${n.iteration}-${n.execSeq}` }))
})

/** 节点视图顶部那个「第几次执行」下拉的选项：一份节点跑过多次时才有。 */
const execOptions = computed(() =>
  promptRows.value.map((n) => ({ value: n.id, label: executionLabel(n) })),
)

/** 当前正在看的那次执行（按 execId 找；没有就退回最近一次）。 */
const currentExec = computed(() => {
  const rows = promptRows.value
  if (!rows.length) return null
  const want = props.nodeChat?.execId
  if (want) {
    const hit = rows.find((r) => r.id === want)
    if (hit) return hit
  }
  return rows[rows.length - 1] ?? null
})

/** 一次执行的小标题：「第 2 轮 · 第 2 次」/ 重试 / 状态。 */
function executionLabel(n: { iteration: number; execSeq: number; attempt: number; status?: string }): string {
  const round = t('workflow.run.promptRound', { round: n.iteration + 1, seq: n.execSeq + 1 })
  return n.attempt > 0 ? `${round} · ${t('workflow.run.attempt', { n: n.attempt })}` : round
}

function copyPrompt(row: { key: string; inputPrompt: string }) {
  if (!row.inputPrompt) return
  copyText(row.inputPrompt, () => {
    copiedKey.value = row.key
    setTimeout(() => {
      if (copiedKey.value === row.key) copiedKey.value = ''
    }, 1500)
  })
}

/** 正在等用户回答（入口澄清 / 提问）。宿主据此决定是否放出输入框。 */
const waitingInput = computed(() => run.value?.status === 'waiting_input')
watch(waitingInput, (v) => emit('waiting-change', v), { immediate: true })

// ── 运行级控制：无人值守开关 + 暂停 / 继续 / 取消 ──
//
// 全部放在状态条上（运行级的归属地），进节点视图后不显示。无人值守只管
// 这一次运行：下一次手动运行回到交互式，定时触发默认就是无人值守。
const unattended = computed(() => run.value?.unattended === true)
/** 已结束的运行不能再切模式。 */
const canToggleMode = computed(() => !!run.value && !isTerminalStatus(run.value.status))
const modeBusy = ref(false)
const ctlBusy = ref(false)

/** 停/继/取消的可显示性：与服务端状态机一致（终态不再有动作）。 */
const showPause = computed(() => {
  const s = run.value?.status
  // 暂停态下「暂停」是打断节点追问，那归节点视图自己的停止按钮；这里只负责整条运行。
  return s === 'pending' || s === 'running' || s === 'waiting_input' || s === 'waiting_approval' || s === 'interrupted'
})
const showResume = computed(() => {
  const s = run.value?.status
  return s === 'paused' || s === 'interrupted'
})
const showCancel = computed(() => !!run.value && !isTerminalStatus(run.value.status))
/** 运行状态的说明条：卡在哪一步、要怎么办（原来在底部操作栏，现在并进状态条）。 */
const waitingHint = computed(() => {
  const r = run.value
  if (!r) return ''
  if (r.status === 'waiting_input') {
    if (props.nodeChat) {
      return r.currentNode ? t('workflow.run.waitingInputAt', { node: r.currentNode }) : t('workflow.run.waitingInput')
    }
    return r.currentNode
      ? t('workflow.run.waitingInputOverview', { node: r.currentNode })
      : t('workflow.run.waitingInputOverviewNoNode')
  }
  if (r.status === 'waiting_approval') {
    if (props.nodeChat) {
      return r.currentNode ? t('workflow.run.waitingApprovalAt', { node: r.currentNode }) : t('workflow.run.waitingApproval')
    }
    return r.currentNode
      ? t('workflow.run.waitingApprovalOverview', { node: r.currentNode })
      : t('workflow.run.waitingApprovalOverviewNoNode')
  }
  if (r.status === 'paused') return t('workflow.run.pausedHint')
  if (r.status === 'interrupted') return t('workflow.run.interruptedHint')
  return ''
})

function isTerminalStatus(s: string | undefined): boolean {
  return s === 'succeeded' || s === 'failed' || s === 'cancelled'
}

async function toggleUnattended() {
  const r = run.value
  if (!r || modeBusy.value) return
  modeBusy.value = true
  try {
    await setRunUnattended(r.id, !unattended.value)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'toggle unattended failed', err)
  } finally {
    modeBusy.value = false
  }
}

async function doResume() {
  const r = run.value
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await resumeRun(r.id)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'resume run failed', err)
  } finally {
    ctlBusy.value = false
  }
}

async function doPause() {
  const r = run.value
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await pauseRun(r.id)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'pause run failed', err)
  } finally {
    ctlBusy.value = false
  }
}

async function doCancel() {
  const r = run.value
  if (!r || ctlBusy.value) return
  ctlBusy.value = true
  try {
    await cancelRun(r.id)
    await reload(true)
  } catch (err) {
    appLog.w(TAG, 'cancel run failed', err)
  } finally {
    ctlBusy.value = false
  }
}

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
const isWaiting = computed(() => run.value?.status === 'waiting_input' || run.value?.status === 'waiting_approval')

/** 状态栏里的进度明细：成功/跳过/失败/待执行，只在这一处显示。 */
const breakdownText = computed(() =>
  t('workflow.run.breakdown', {
    ok: okCount.value,
    skipped: progress.value.skipped,
    failed: progress.value.failed,
    pending: progress.value.pending,
  }),
)
const okCount = computed(() => Math.max(0, progress.value.done - progress.value.skipped - progress.value.failed))

const statusLabel = computed(() => {
  if (!run.value) return resolveError.value ? t('workflow.run.loadFailed') : t('workflow.run.loading')
  return t(`workflow.status.${runStatusKey(run.value.status)}`)
})

function onOpenNode(payload: { nodeId: string; name: string }) {
  emit('open-node', payload)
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
  flex-wrap: wrap;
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

.wf-run-prompt-toggle {
  margin-left: auto;
  flex: none;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
}

/* 运行级控制：无人值守开关 + 暂停 / 继续 / 取消。都排在状态条右侧，窄屏会
   自动换行（状态条本身是 flex-wrap）。 */
.wf-run-mode-toggle {
  margin-left: auto;
  flex: none;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
}

.wf-run-mode-toggle.is-on {
  border-color: var(--color-warning, #e08a00);
  color: var(--color-warning, #e08a00);
}

.wf-run-mode-toggle:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.wf-run-controls {
  display: inline-flex;
  align-items: center;
  gap: var(--space-2);
  flex: none;
}

.wf-run-ctl-btn {
  flex: none;
  border: 1px solid var(--border-color);
  background: var(--bg-primary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 1px var(--space-2);
  cursor: pointer;
}

.wf-run-ctl-btn.is-primary {
  border-color: var(--color-primary, #458588);
  color: var(--color-primary, #458588);
}

.wf-run-ctl-btn.is-danger {
  border-color: var(--color-danger, #d33);
  color: var(--color-danger, #d33);
}

.wf-run-ctl-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

/* 等待 / 暂停 / 中断的说明条：跟在状态与进度后面，窄屏可折行。 */
.wf-run-hint {
  flex: 1 1 100%;
  color: var(--text-muted);
}

.wf-run-prompts {
  flex: none;
  max-height: 40vh;
  overflow-y: auto;
  padding: var(--space-2) var(--space-4);
  background: var(--bg-primary);
  border-bottom: 1px solid var(--border-color);
}

.wf-run-prompt + .wf-run-prompt {
  margin-top: var(--space-3);
}

.wf-run-prompt-head {
  display: flex;
  align-items: center;
  gap: var(--space-2);
  font-size: var(--font-size-xs);
  color: var(--text-secondary);
}

.wf-run-prompt-round {
  font-weight: 600;
}

.wf-run-prompt-copy {
  margin-left: auto;
  border: 1px solid var(--border-color);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  border-radius: var(--radius-sm);
  font-size: var(--font-size-xs);
  padding: 0 var(--space-2);
  cursor: pointer;
}

.wf-run-prompt-body {
  margin: var(--space-1) 0 0;
  padding: var(--space-2);
  background: var(--bg-secondary);
  border-radius: var(--radius-sm);
  font-family: var(--font-mono, monospace);
  font-size: var(--font-size-xs);
  color: var(--text-primary);
  white-space: pre-wrap;
  word-break: break-word;
  overflow-x: auto;
}

.wf-run-prompt-empty {
  margin-top: var(--space-1);
  font-size: var(--font-size-xs);
  color: var(--text-muted);
}

</style>
