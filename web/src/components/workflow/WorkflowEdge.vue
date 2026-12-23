<template>
  <BaseEdge
    :id="id"
    :path="path"
    :style="edgeStyle"
    :marker-end="markerEnd"
    :interaction-width="18"
  />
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
 */
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { BaseEdge, EdgeLabelRenderer, getBezierPath, type EdgeProps } from '@vue-flow/core'
import type { WorkflowEdge } from './api'
import { edgeDisplayLabel } from './graphAdapter'

const props = defineProps<EdgeProps<WorkflowEdge & { traversed?: boolean; errorText?: string }>>()

const { t } = useI18n()

const path = computed(() => {
  const [d] = getBezierPath({
    sourceX: props.sourceX,
    sourceY: props.sourceY,
    targetX: props.targetX,
    targetY: props.targetY,
    sourcePosition: props.sourcePosition,
    targetPosition: props.targetPosition,
    curvature: 0.3,
  })
  return d
})

const traversed = computed(() => !!props.data?.traversed)
const hasError = computed(() => !!props.data?.errorText)
const selected = computed(() => !!props.selected)

// 选中必须看得出来:Vue Flow 默认的 .selected 只描一条 #555,还会被这里的行内
// stroke 盖掉,所以选中态由自己画——主题色 + 加粗。
const edgeStyle = computed(() => ({
  stroke: hasError.value
    ? 'var(--color-danger, #d33)'
    : selected.value || traversed.value
      ? 'var(--accent-color)'
      : 'var(--border-strong, #999)',
  strokeWidth: selected.value ? 2.6 : traversed.value ? 2.2 : 1.4,
  strokeDasharray: props.data?.when === 'failure' ? '5 4' : undefined,
}))

const fallbackLabel = computed(() => (props.data ? edgeDisplayLabel(props.data, t) : ''))
const showLabel = computed(() => !!fallbackLabel.value || props.selected)

const labelX = computed(() => props.sourceX + (props.targetX - props.sourceX) / 2 + 16)
const labelY = computed(() => props.sourceY + (props.targetY - props.sourceY) / 2)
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
