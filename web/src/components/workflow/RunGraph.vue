<template>
  <div class="wf-run-graph" data-role="workflow-run-graph">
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
      :min-zoom="0.2"
      :max-zoom="2"
      class="wf-run-graph-flow"
      @node-click="onNodeClick"
    >
      <Background :gap="18" :size="1" />
    </VueFlow>
    <button class="wf-run-graph-fit" :title="t('workflow.canvas.fitView')" @click="fitView({ padding: 0.2 })">
      <Maximize :size="13" />
    </button>
  </div>
</template>

<script setup lang="ts">
/**
 * 运行全景图：只读的节点图，节点上带运行状态，点节点进入对应会话。
 * 直接复用画布的节点/连线外观，让「运行中」和「编辑时」看到的是同一张图。
 */
import { computed, markRaw, nextTick, onMounted, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { VueFlow, useVueFlow, type Node } from '@vue-flow/core'
import { Background } from '@vue-flow/background'
import '@vue-flow/core/dist/style.css'
import '@vue-flow/core/dist/theme-default.css'
import { Maximize } from 'lucide-vue-next'
import WorkflowNodeView from './WorkflowNode.vue'
import WorkflowEdgeView from './WorkflowEdge.vue'
import { graphToFlow, type FlowNodeData } from './graphAdapter'
import type { NodeStatus, WorkflowRun } from './api'

const props = defineProps<{
  run: WorkflowRun
  rows: Array<{ nodeId: string; name: string; status: NodeStatus; error?: string; sessionId?: string }>
}>()

const emit = defineEmits<{ 'open-node': [payload: { nodeId: string; name: string }] }>()

const { t } = useI18n()
const nodeTypes = { workflowNode: markRaw(WorkflowNodeView) } as unknown as Record<string, Component>
const edgeTypes = { workflowEdge: markRaw(WorkflowEdgeView) } as unknown as Record<string, Component>

const { fitView, getNodes, onNodesInitialized } = useVueFlow()
let pendingFit = true

function tryFit() {
  if (!pendingFit) return
  const measured = getNodes.value.length > 0 && getNodes.value.every((n) => (n.dimensions?.width ?? 0) > 0)
  if (!measured) return
  pendingFit = false
  fitView({ padding: 0.2 })
}
onNodesInitialized(() => tryFit())
onMounted(() => {
  void nextTick(() => {
    window.setTimeout(tryFit, 120)
  })
})

const rowMap = computed(() => new Map(props.rows.map((r) => [r.nodeId, r])))

type RunFlowData = FlowNodeData & { runStatus?: string; errorText?: string }
const flowNodes = computed((): Node<RunFlowData>[] => {
  const graph = props.run.graph
  if (!graph?.nodes?.length) return []
  const flow = graphToFlow(graph)
  return flow.nodes.map((n) => {
    const row = rowMap.value.get(n.id)
    const status = row?.status ?? props.run.nodeStatuses?.[n.id] ?? 'pending'
    return {
      ...n,
      data: {
        ...(n.data as FlowNodeData),
        runStatus: status,
        errorText: row?.error || '',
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

function onNodeClick(payload: { node: Node }) {
  const row = rowMap.value.get(payload.node.id)
  if (!row?.sessionId) return
  emit('open-node', { nodeId: row.nodeId, name: row.name })
}
</script>

<style scoped>
.wf-run-graph {
  position: relative;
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
