<template>
  <div class="wf-run-panel">
    <!-- 统一头部（概览与节点视图共用同一个 WorkflowStageHeader）：
         概览 = 运行状态 + 分段进度条 + 流程快照；节点视图 = 返回 + 该节点自己那条轴 + 本步命令。
         运行详情还没到时（节点视图）给一条只有返回按钮的回退条，别把用户困在节点会话里。 -->
    <WorkflowStageHeader
      v-if="enabled && run"
      :run="run"
      :viewed="nodeChat"
      @close-node="$emit('close-node')"
      @open-node="onOpenNode"
      @refresh="$emit('refresh-run')"
      @open-snapshot="$emit('open-snapshot', $event)"
    />
    <div v-else-if="enabled && nodeChat" class="wf-run-statusbar" data-role="workflow-statusbar">
      <button class="wf-run-node-back" data-action="workflow-node-back" @click="$emit('close-node')">
        <ArrowLeft :size="13" />
        <span>{{ t('workflow.run.backToOverview') }}</span>
      </button>
      <span class="wf-run-status-text">{{ nodeChat.name }}</span>
      <span v-if="runLoading" class="wf-run-meta">· {{ t('common.loading') }}</span>
    </div>

    <!-- 默认视图：整条运行的执行时间轴（RunStructure）；点节点后才进入该节点的
         会话（下面 v-else 的插槽）。概览视图不渲染消息列表。
         滑动切换会话的触摸监听挂在概览这层容器上（节点视图的监听仍在消息列表上，
         两处不重叠，不会触发两次）。 -->
    <div
      v-if="enabled && !nodeChat"
      class="wf-run-overview"
      @touchstart.passive="(e) => $emit('swipe-touchstart', e)"
      @touchend="(e) => $emit('swipe-touchend', e)"
    >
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
    </div>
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
 * 本组件只负责「展示」：运行详情（含按会话查 id 与事件驱动的刷新）由宿主
 * ChatPanelContent 统一持有（useRunPolling，同一份还喂给聊天栏里的快照视图），
 * 经 `run` / `runLoading` / `resolveError` 传进来；这里不再自己拉取或订阅。
 *
 * 负责：
 *  - 统一头部 WorkflowStageHeader（概览与节点视图共用）：概览是状态 + 分段进度条 +
 *    流程快照，节点视图是该节点自己那条轴 + 本步命令
 *  - 概览内容 = 执行时间轴（RunStructure）；节点视图才是消息列表（默认插槽）
 *
 * 底部条是独立的 WorkflowRunFooter，由宿主挂在 ChatInputBar 之后
 * （整块面板的最底部）。头部命令组下成功了经 `refresh-run` 让宿主重拉运行详情与消息。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { ArrowLeft } from 'lucide-vue-next'
import PanelSkeleton from '@/components/common/PanelSkeleton.vue'
import WorkflowStageHeader from './WorkflowStageHeader.vue'
import RunStructure from './RunStructure.vue'
import type { WorkflowRun } from './api'

const props = defineProps<{
  /**
   * 这个会话是不是工作流运行。
   *
   * 消息列表是这里的默认插槽，所以组件必须**始终**渲染（不能在外面 v-if），
   * 否则普通单聊/群聊会连消息一起消失。不是运行会话时只透传插槽，状态条、
   * 底部提示全部关掉。
   */
  enabled?: boolean
  /** 运行详情（宿主 ChatPanelContent 持有并刷新；还没拿到时为空）。 */
  run?: WorkflowRun | null
  /** 运行详情正在查 id / 首次拉取（概览页据此显示骨架屏）。 */
  runLoading?: boolean
  /** 按会话查运行 id 失败（概览页空态文案）。 */
  resolveError?: boolean
  /** 当前选中的那次执行（为空表示看整条运行的时序列表）。 */
  nodeChat?: {
    nodeId: string
    name: string
    /** 那次执行那行 workflow_run_nodes 的 id（定位会话）。 */
    execId?: string
    /** 那次执行的节点会话 id（消息的 speaker）。 */
    sessionId?: string
  } | null
}>()

const emit = defineEmits<{
  'open-node': [payload: { nodeId: string; name: string; execId?: string }]
  'close-node': []
  /** 头部命令组点了暂停 / 继续 / 取消：让宿主立刻重拉运行详情与消息。 */
  'refresh-run': []
  /** 头部点了「流程快照」：宿主在聊天栏里展示这次运行的只读快照。 */
  'open-snapshot': [payload: { runId: string; workflowId: string }]
  /** 概览视图的触摸事件：滑动切换会话的判定在宿主（useSwipeSession），这里只转发。 */
  'swipe-touchstart': [event: TouchEvent]
  'swipe-touchend': [event: TouchEvent]
}>()

const { t } = useI18n()

/** 概览页首屏：运行详情还没到（查 id 或拉详情）时显示骨架屏，不显示一行文字。 */
const overviewLoading = computed(() => !props.run && !!props.runLoading)

function onOpenNode(payload: { nodeId: string; name: string; execId?: string }) {
  emit('open-node', payload)
}
</script>

<style scoped>
.wf-run-panel {
  display: flex;
  flex-direction: column;
  min-height: 0;
  flex: 1;
}

/* 概览视图的容器：撑满面板，让时间轴 / 骨架屏 / 空态继续按原样占位。 */
.wf-run-overview {
  display: flex;
  flex-direction: column;
  flex: 1;
  min-height: 0;
}

.wf-run-structure {
  flex: 1;
  min-height: 0;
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
