<template>
  <div class="wf-run-panel">
    <!-- 统一头部（概览与节点视图共用同一个 WorkflowStageHeader）：
         返回（仅节点视图）+ 阶段条 + 整条运行的命令组 + 第二行的运行状态 + 提示横幅。
         运行详情还没到时（节点视图）给一条只有返回按钮的回退条，别把用户困在节点会话里。 -->
    <WorkflowStageHeader
      v-if="enabled && run"
      :run="run"
      :viewed="nodeChat"
      @close-node="$emit('close-node')"
      @open-node="onOpenNode"
      @refresh="$emit('refresh-run')"
    />
    <div v-else-if="enabled && nodeChat" class="wf-run-statusbar" data-role="workflow-statusbar">
      <button class="wf-run-node-back" data-action="workflow-node-back" @click="$emit('close-node')">
        <ArrowLeft :size="13" />
        <span>{{ t('workflow.run.backToOverview') }}</span>
      </button>
      <span class="wf-run-status-text">{{ nodeChat.name }}</span>
      <span v-if="loading" class="wf-run-meta">· {{ t('common.loading') }}</span>
    </div>

    <!-- 默认视图：节点图全景；点节点后才进入该节点的会话（下面 v-else 的插槽）。 -->
    <template v-if="enabled && !nodeChat">
      <!-- 待开始：初始输入卡片在时间轴最上方（概览页不再挂聊天输入栏）。 -->
      <WorkflowRunStartCard
        v-if="run && run.status === 'pending' && !readOnly"
        :run="run"
        @refresh="reload(true)"
      />
      <RunStructure
        v-if="run"
        class="wf-run-structure"
        :run="run"
        @open-node="onOpenNode"
      />
      <div v-else-if="overviewLoading" class="wf-run-loading">
        <PanelSkeleton variant="list" :leading="false" :rows="4" :meta="true" :label="t('workflow.run.loading')" />
      </div>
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
 * 本组件负责：
 *  - 统一头部 WorkflowStageHeader（概览与节点视图共用）：阶段条 + 运行状态 +
 *    整条运行的命令组（继续 / 暂停 / 取消运行）+ 提示横幅
 *  - 结构视图（RunStructure，静默轮询）
 *  - 待开始时的初始输入卡片（WorkflowRunStartCard）
 *
 * 底部条是独立的 WorkflowRunFooter，由宿主挂在 ChatInputBar 之后
 * （整块面板的最底部），运行详情经 `run-change` 交过去；概览页的会话列表
 * 入口也在那里（跟输入栏同一个 SessionListPill 组件）。头部命令组下成功了
 * 经 `refresh-run` 让宿主重拉运行详情与消息。
 */
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft } from 'lucide-vue-next'
import { appLog } from '@/utils/appLog'
import { store } from '@/stores/app'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import RunStructure from './RunStructure.vue'
import WorkflowRunStartCard from './WorkflowRunStartCard.vue'
import WorkflowStageHeader from './WorkflowStageHeader.vue'
import { setWorkflowSpeakerRuns } from './speakers'
import { useRunPolling } from './useRunPolling'
import { waitingNodes } from './runStages'
import {
  getRunBySession,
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
    /** 那次执行那行 workflow_run_nodes 的 id（定位会话）。 */
    execId?: string
    /** 那次执行的节点会话 id（消息的 speaker）。 */
    sessionId?: string
  } | null
  /**
   * 只读壳（归档的工作流运行会话）：不画任何可写控件——待开始的输入卡片
   * （会 POST start）、底部命令栏（由宿主 WorkflowRunFooter 自己按这个 prop
   * 隐藏）。只读信息（状态条、结构视图、消息）照常渲染。
   */
  readOnly?: boolean
}>()

/**
 * 状态变了让宿主重拉一次消息。
 *
 * 工作流的时间线消息（节点气泡、系统行）由后端写库 + WS 广播；刚
 * `switchSession` 过来的那一小段订阅还没建好，事件会被 hub 以 no_subscribers
 * 丢掉。只靠 WS 的话卡片会「有时出现、有时要切走再切回」；状态变化是一次
 * 可靠的轮询结果，用它兜底重放历史。
 */
const emit = defineEmits<{
  'refresh-history': []
  'waiting-change': [boolean]
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  'close-node': []
  'run-change': [run: WorkflowRun | null]
  /** 头部命令组点了暂停 / 继续 / 取消：让宿主立刻重拉运行详情与消息。 */
  'refresh-run': []
}>()

const { t } = useI18n()
const TAG = 'WorkflowRunPanel'

const runId = ref<string | null>(null)
const resolveError = ref(false)
/** 正在按会话查运行 id：这段还没进轮询的 loading，概览页也要显示骨架屏。 */
const resolving = ref(false)

/** 先用 sessionId 换 runId；换到后交给轮询按 runId 拉详情。 */
async function resolveRun(sessionId: string) {
  runId.value = null
  resolveError.value = false
  resolving.value = false
  if (!props.enabled || !sessionId) return
  resolving.value = true
  try {
    const found = await getRunBySession(sessionId)
    runId.value = found?.id ?? null
  } catch (err) {
    appLog.w(TAG, 'resolve run by session failed', err)
    resolveError.value = true
  } finally {
    resolving.value = false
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
/** 概览页首屏：运行详情还没到（查 id 或拉详情）时显示骨架屏，不显示一行文字。 */
const overviewLoading = computed(() => !run.value && (resolving.value || loading.value))

/** 运行已暂停（有节点等你处理）：宿主据此决定是否放出输入框。 */
const pausedRun = computed(() => run.value?.status === 'paused')
watch(pausedRun, (v) => emit('waiting-change', v), { immediate: true })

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
  () => [run.value?.status, run.value?.pausedCount ?? 0] as const,
  ([status], prev) => {
    // 运行一直是 running、只有节点状态在变时 pausedCount 会变：也要 bump，
    // 否则会话列表行看不到「1 个已暂停」。
    if (prev && status === prev[0] && (run.value?.pausedCount ?? 0) === prev[1]) return
    store.state.sessionListVersion++
    // running / pending 不重放：那一小段还在实时流里，重拉会把正在输出的气泡
    // 换成快照。等待态与终态才需要（第一次拿到就已经是等待态也要，这正是
    // 「切过来时订阅还没建好、卡片事件被丢」的那个窗口）。
    if (status === 'running' || status === 'pending') return
    emit('refresh-history')
  },
)

function onOpenNode(payload: { nodeId: string; name: string; execId?: string }) {
  emit('open-node', payload)
}

/**
 * 提问卡片的答案要喂回"正在等回答的那个节点"：组件只知道自己的 run，
 * 对外给出 { runId, nodeId } 即可。不在等待时返回 null（宿主就会走普通发送）。
 *
 * 并行分支同时停在已暂停时有多条 paused 记录：取**最新的一条**
 * （iteration / execSeq 最大），与 ChatPanelContent 的 `workflowWaitingRow`
 * 同一口径——服务端按 started_at 排的第一条可能不是用户正在看的那一步。
 * 哪些节点算「停在等你处理」以账本 nodeStatuses 为准（见 waitingNodes）。
 */
function waitingAnswerTarget(): { runId: string; nodeId: string } | null {
  const r = run.value
  if (!r || r.status !== 'paused') return null
  const waiting = waitingNodes(r)
    .sort((a, b) => b.iteration - a.iteration || b.execSeq - a.execSeq)[0]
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

/* 节点视图但运行详情还没到时的回退条：只有「返回 + 节点名」。 */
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

.wf-run-status-text {
  font-weight: var(--font-weight-medium);
  color: var(--text-primary);
}

.wf-run-meta {
  white-space: nowrap;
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

.wf-run-loading {
  flex: 1;
  min-height: 0;
  overflow: hidden;
  padding: var(--space-3) var(--space-4);
  /* 骨架行文字对齐时间轴卡片里的文字：容器 8 + 轴线 14 + gap 6 + 卡片内边距 6。 */
  --panel-skeleton-inset: calc(14 * var(--dp) + var(--space-3) + var(--space-3));
}

.wf-run-overview-empty {
  flex: 1;
  display: flex;
  align-items: center;
  justify-content: center;
  color: var(--text-muted);
  font-size: var(--font-size-sm);
}

/* 节点视图的返回按钮（运行详情还没到时用这条回退状态条）。 */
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

</style>
