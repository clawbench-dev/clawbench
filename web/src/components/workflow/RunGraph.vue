<template>
  <div ref="rootRef" class="wf-run-graph" data-role="workflow-run-graph">
    <VueFlow
      :nodes="flowNodes"
      :edges="flowEdges"
      :node-types="nodeTypes"
      :edge-types="edgeTypes"
      :nodes-draggable="false"
      :nodes-connectable="false"
      :edges-updatable="false"
      :elements-selectable="false"
      :zoom-on-double-click="false"
      :min-zoom="0.55"
      :max-zoom="2"
      class="wf-run-graph-flow"
      @node-click="onNodeClick"
    >
      <Background :gap="18" :size="1" />
    </VueFlow>
    <button class="wf-run-graph-fit" :title="t('workflow.canvas.fitView')" @click="fitView({ padding: 0.2, minZoom: MIN_FIT_ZOOM })">
      <Maximize :size="13" />
    </button>
  </div>
</template>

<script setup lang="ts">
/**
 * 运行全景图：只读的节点图，节点上带运行状态，点节点进入对应会话。
 * 直接复用画布的节点/连线外观，让「运行中」和「编辑时」看到的是同一张图。
 */
import { computed, markRaw, nextTick, onBeforeUnmount, onMounted, ref, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueFlow, useVueFlow, type Node } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import { Maximize } from 'lucide-vue-next'
import WorkflowNodeView from './WorkflowNode.vue'
import WorkflowEdgeView from './WorkflowEdge.vue'
import { graphToFlow, type FlowNodeData } from './graphAdapter'
import { layoutRunGraph, MIN_READABLE_ZOOM } from './runGraphLayout'
import type { NodeStatus, WorkflowRun } from './api'

const props = defineProps<{
  run: WorkflowRun
  rows: Array<{ nodeId: string; name: string; status: NodeStatus; error?: string; sessionId?: string; execId?: string }>
}>()

const emit = defineEmits<{ 'open-node': [payload: { nodeId: string; name: string; execId?: string }] }>()

const { t } = useI18n()
const nodeTypes = { workflowNode: markRaw(WorkflowNodeView) } as unknown as Record<string, Component>
const edgeTypes = { workflowEdge: markRaw(WorkflowEdgeView) } as unknown as Record<string, Component>

const { fitView, getNodes, onNodesInitialized, setNodes } = useVueFlow()
/** 缩略图里节点已经把多余元素都去掉了，不能再被 fitView 缩成一粒米： */
const MIN_FIT_ZOOM = MIN_READABLE_ZOOM
let pendingFit = true

function tryFit() {
  if (!pendingFit) return
  const measured = getNodes.value.length > 0 && getNodes.value.every((n) => (n.dimensions?.width ?? 0) > 0)
  if (!measured) return
  pendingFit = false
  fitView({ padding: 0.2, minZoom: MIN_FIT_ZOOM })
}
onNodesInitialized(() => tryFit())
onMounted(() => {
  void nextTick(() => {
    window.setTimeout(tryFit, 120)
  })
})

const rowMap = computed(() => new Map(props.rows.map((r) => [r.nodeId, r])))

// 面板尺寸：紧凑排版按「最小可读缩放」折行，列数取决于面板有多宽。
const rootRef = ref<HTMLElement | null>(null)
const viewport = ref<{ width: number; height: number } | undefined>(undefined)
let ro: ResizeObserver | undefined
onMounted(() => {
  if (!rootRef.value) return
  const measure = () => {
    const r = rootRef.value?.getBoundingClientRect()
    if (!r) return
    const next = { width: r.width, height: r.height }
    const prev = viewport.value
    if (!prev || Math.abs(prev.width - next.width) > 1 || Math.abs(prev.height - next.height) > 1) {
      viewport.value = next
    }
  }
  measure()
  if (typeof ResizeObserver !== 'undefined') {
    ro = new ResizeObserver(measure)
    ro.observe(rootRef.value)
  }
})
onBeforeUnmount(() => ro?.disconnect())

type RunFlowData = FlowNodeData & { runStatus?: string; errorText?: string; compact?: boolean }
const flowNodes = computed((): Node<RunFlowData>[] => {
  const graph = props.run.graph
  if (!graph?.nodes?.length) return []
  const flow = graphToFlow(graph)
  // 缩略图按层级紧凑排版（不照搬画布上按大节点拖出来的坐标），按面板宽度折行。
  const positions = layoutRunGraph(graph, viewport.value)
  return flow.nodes.map((n) => {
    const row = rowMap.value.get(n.id)
    const status = row?.status ?? props.run.nodeStatuses?.[n.id] ?? 'pending'
    return {
      ...n,
      position: positions.get(n.id) ?? n.position,
      data: {
        ...(n.data as FlowNodeData),
        runStatus: status,
        errorText: row?.error || '',
        // 缩略图里只留「图标 + 节点名」，节点在 fitView 后缩得很小时也看得清。
        compact: true,
      } as RunFlowData,
    }
  })
})

const flowEdges = computed(() => {
  const graph = props.run.graph
  if (!graph?.edges?.length) return []
  return graphToFlow(graph).edges
})

watch(
  () => flowNodes.value.length,
  () => {
    pendingFit = true
    void nextTick(() => window.setTimeout(tryFit, 80))
  },
)

// 面板变宽/变窄后折行位置会变，重新适配一次。
// Vue Flow 对 nodes prop 的 watch 只看长度，坐标变了不会自己同步，所以显式 setNodes。
watch(viewport, () => {
  setNodes(flowNodes.value)
  pendingFit = true
  void nextTick(() => window.setTimeout(tryFit, 80))
})

function onNodeClick(payload: { node: Node }) {
  const row = rowMap.value.get(payload.node.id)
  if (!row?.sessionId) return
  emit('open-node', { nodeId: row.nodeId, name: row.name, execId: row.execId || '' })
}
</script>

<style scoped>
.wf-run-graph {
  position: relative;
  /* 父容器是 flex 列且可滚动：不写 flex:none 会被下面的明细列表挤成 0 高。
     高度钳在合理区间，下面列表自己滚。 */
  flex: none;
  height: clamp(220px, 34vh, 360px);
  border: 1px solid var(--border-color);
  border-radius: var(--radius-md);
  background: var(--bg-primary);
  overflow: hidden;
}

.wf-run-graph-flow {
  width: 100%;
  height: 100%;
}

.wf-run-graph-fit {
  position: absolute;
  right: 8px;
  bottom: 8px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  width: 26px;
  height: 26px;
  border: 1px solid var(--border-color);
  border-radius: var(--radius-sm);
  background: var(--bg-secondary);
  color: var(--text-secondary);
  cursor: pointer;
}

.wf-run-graph :deep(.wf-node) {
  cursor: pointer;
}
</style>
