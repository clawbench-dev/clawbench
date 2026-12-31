<template>
  <BaseEdge
    :id="id"
    :path="path"
    :style="edgeStyle"
    :interaction-width="18"
  />
  <polygon class="wf-edge-arrow" :points="arrowPointsAttr" :fill="edgeStroke" />
  <EdgeLabelRenderer v-if="showLabel">
    <div
      class="wf-edge-label"
      :class="{ 'is-traversed': traversed, 'is-error': hasError, 'is-selected': selected }"
      :style="{ transform: `translate(-50%, -50%) translate(${labelX}px, ${labelY}px)` }"
    >
      {{ data.label || fallbackLabel }}
    </div>
  </EdgeLabelRenderer>
</template>

<script setup lang="ts">
/**
 * Canvas edge. Draws the path with the shared `BaseEdge`, plus a persistent
 * label (name / condition / "总是") so condition edges are readable without
 * clicking them.
 *
 * Run colour is applied by the canvas through `data.traversed`: the engine only
 * writes the edges it actually walked (spec 11.2), so a non-traversed edge stays
 * grey — the canvas must never guess which branch "looks" taken.
 *
 * 回边（指回上游 / 自环）不走标准 S 形：源在下、目标在上，方向相反，
 * 标准曲线只能折回来压在节点上。回边改成从源节点底部出发、绕右侧回到目标
 * 节点顶部的路线，见 edgePath.ts。
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { BaseEdge, EdgeLabelRenderer, getBezierPath, useVueFlow, type EdgeProps } from '@vue-flow/core'
import type { WorkflowEdge } from './api'
import { computeBackEdges, edgeDisplayLabel, isBackEdgeToDraw } from './graphAdapter'
import { arrowPoints, loopPath, type EdgeEndDirection } from './edgePath'

const props = defineProps<EdgeProps<WorkflowEdge & { traversed?: boolean; errorText?: string }>>()

const { t } = useI18n()
const { getEdges, getNodes } = useVueFlow()

const allEdgePairs = computed(() =>
  (getEdges.value ?? []).map((e) => ({ from: e.source, to: e.target })),
)

/**
 * 这条边要不要画成「绕下面回去」的回边：图上算回边 + 目标确实在源上游一侧。
 * 只看图上判据的话，二元互指的两条边都会被绕行、画虚线（往下的普通边也中招）。
 */
const isBackEdge = computed(() => {
  const s = props.sourceNode
  const tn = props.targetNode
  return isBackEdgeToDraw(
    allEdgePairs.value,
    { from: props.source, to: props.target },
    {
      fromX: s?.computedPosition?.x,
      fromY: s?.computedPosition?.y,
      toX: tn?.computedPosition?.x,
      toY: tn?.computedPosition?.y,
    },
  )
})

/** 这条回边在全部回边里的序号（按边 id 排序定死），用来给多条回边分道。
 *  判据与 `isBackEdge` 同口径（收紧后的 DFS 回边），否则环里只画了一条边时
 *  道号却按松口径数出空洞。 */
const laneIndex = computed(() => {
  const pairs = allEdgePairs.value
  const nodeIds = (getNodes.value ?? []).map((n) => n.id)
  const backIdx = computeBackEdges(pairs, nodeIds)
  const back = (getEdges.value ?? [])
    .filter((_, i) => backIdx.has(i))
    .map((e) => e.id)
    .sort()
  const i = back.indexOf(props.id)
  return i < 0 ? 0 : i
})

const pathInfo = computed(() => {
  // 先把 Vue Flow 算好的四个端点读出来：读 props 会让这个 computed 在节点移动
  // 时重新求值（节点坐标/尺寸本身不是普通响应式属性，不能只盯着它）。
  const px = { sourceX: props.sourceX, sourceY: props.sourceY, targetX: props.targetX, targetY: props.targetY }
  if (isBackEdge.value && props.sourceNode && props.targetNode) {
    const s = props.sourceNode
    const tn = props.targetNode
    const sw = s.dimensions?.width ?? 0
    const sh = s.dimensions?.height ?? 0
    const th = tn.dimensions?.height ?? 0
    const tw = tn.dimensions?.width ?? 0
    if (sw > 0 && sh > 0 && th > 0 && tw > 0) {
      // 竖向通道要避开源/目标纵向区间里、比它们更靠右的其它节点，否则分支图
      // 右边的节点会被竖段压住。
      const top = Math.min(s.computedPosition.y, tn.computedPosition.y)
      const bottom = Math.max(s.computedPosition.y + sh, tn.computedPosition.y + th)
      let avoidRight = 0
      for (const n of getNodes.value ?? []) {
        if (n.id === props.source || n.id === props.target) continue
        const ny = n.computedPosition?.y ?? 0
        const nh = n.dimensions?.height ?? 0
        if (ny + nh < top || ny > bottom) continue
        avoidRight = Math.max(avoidRight, (n.computedPosition?.x ?? 0) + (n.dimensions?.width ?? 0))
      }
      return loopPath({
        // 竖向布局：回边从源节点底部中点出发，绕到目标节点正上方进入顶部句柄。
        sourceX: s.computedPosition.x + sw / 2,
        sourceY: s.computedPosition.y + sh,
        sourceBottom: s.computedPosition.y + sh,
        sourceRight: s.computedPosition.x + sw,
        targetX: tn.computedPosition.x + tw / 2,
        targetY: tn.computedPosition.y,
        targetTop: tn.computedPosition.y,
        targetRight: tn.computedPosition.x + tw,
        laneIndex: laneIndex.value,
        avoidRight,
      })
    }
  }
  const [d] = getBezierPath({
    sourceX: px.sourceX,
    sourceY: px.sourceY,
    targetX: px.targetX,
    targetY: px.targetY,
    sourcePosition: props.sourcePosition,
    targetPosition: props.targetPosition,
    curvature: 0.3,
  })
  return {
    path: d,
    // 竖向布局：标签坐在线的中点上（不再往右偏，左右偏在竖排时会压到线上）。
    labelX: (px.sourceX + px.targetX) / 2,
    labelY: (px.sourceY + px.targetY) / 2,
  }
})

const path = computed(() => pathInfo.value.path)

const traversed = computed(() => !!props.data?.traversed)
const hasError = computed(() => !!props.data?.errorText)
const selected = computed(() => !!props.selected)

// 选中必须看得出来:Vue Flow 默认的 .selected 只描一条 #555,还会被这里的行内
// stroke 盖掉,所以选中态由自己画——主题色 + 加粗。
const edgeStroke = computed(() =>
  hasError.value
    ? 'var(--color-danger, #d33)'
    : selected.value || traversed.value
      ? 'var(--accent-color)'
      : 'var(--border-strong, #999)',
)

const edgeStyle = computed(() => ({
  stroke: edgeStroke.value,
  strokeWidth: selected.value ? 2.6 : traversed.value ? 2.2 : 1.4,
  // 失败分支与回边都用虚线：回边靠绕行形状 + 虚线辨认，不再另配色。
  strokeDasharray: props.data?.when === 'failure' || isBackEdge.value ? '5 4' : undefined,
}))

/** 箭头方向 = 连线进入节点时走的方向，由目标句柄的位置决定。 */
const arrowPointsAttr = computed(() =>
  arrowPoints(props.targetX, props.targetY, props.targetPosition as EdgeEndDirection),
)

const fallbackLabel = computed(() => (props.data ? edgeDisplayLabel(props.data, t) : ''))
const showLabel = computed(() => !!fallbackLabel.value || props.selected)

const labelX = computed(() => pathInfo.value.labelX)
const labelY = computed(() => pathInfo.value.labelY)
</script>

<style scoped>
.wf-edge-label {
  position: absolute;
  /* 标签只是显示：不能吃掉点击，否则点连线中点（标签所在处）永远选不中连线。 */
  pointer-events: none;
  padding: 1px 5px;
  border-radius: var(--radius-xs);
  background: var(--bg-secondary);
  border: 1px solid var(--border-color);
  color: var(--text-secondary);
  font-size: calc(10 * var(--dp));
  white-space: nowrap;
  user-select: none;
}

.wf-edge-label.is-traversed {
  border-color: var(--accent-color);
  color: var(--accent-color);
}

.wf-edge-label.is-error {
  border-color: var(--color-danger, #d33);
  color: var(--color-danger, #d33);
}

.wf-edge-label.is-selected {
  border-color: var(--accent-color);
  color: var(--accent-color);
}
</style>
